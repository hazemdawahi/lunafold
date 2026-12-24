// Package leases is the device side of modes.md §5: grants, renewals, self-fencing, suspension
// after a wake or reconnect, confirmation by welcome, loss and release. Manager implements
// contract.LeaseOracle.
package leases

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

// Config configures a Manager. Zero durations use the contract defaults.
type Config struct {
	Router contract.RouterClient
	Clock  contract.Clock
	// Mono is a monotonic elapsed time used as the sanity check of wall-clock deadlines.
	Mono func() time.Duration
	// StateDir keeps leases.json (last-holder epochs and registrations); empty = memory only.
	StateDir string
	Logger   *slog.Logger

	TTL        time.Duration
	Margin     time.Duration
	RenewEvery time.Duration
	// CheckEvery is how often deadlines are checked (default 1 s).
	CheckEvery time.Duration
}

// entry is one lease this device believes it holds.
type entry struct {
	lease contract.Lease
	// fenceWall is a wall reading only (as lastAck): time.Now() also carries a monotonic reading,
	// which Before and Sub use alone when both times have one, and on a Mac that clock (Go's, like
	// Mono) stops while it sleeps, so a deadline kept with it would pass by time awake only, not
	// by a clock that keeps running during system sleep (modes.md §5.5).
	fenceWall time.Time
	fenceMono time.Duration
	// sentMono is the Mono reading at the send of the latest ok renew or grant ack (lastAck is its
	// wall reading, which can step back with the clock).
	sentMono  time.Duration
	routerExp int64 // expiresAt from the router (renew result or welcome), 0 unknown
	suspended bool
	// suspendedAt is Manager.suspends when this lease was last suspended. A renew sent before then
	// answers for a time before the disconnect or the sleep, so its ok does not confirm the lease.
	suspendedAt uint64
	fenced      bool
	// confirmed: the router has answered for this epoch (an ok renew, the reply to lease.request, a
	// welcome). A pushed grant alone says nothing: the router may have withdrawn it since (modes.md
	// §5.2 item 10, D-404).
	confirmed bool
	// request is the session.create request this lease was granted for, until the router knows the
	// session it made (Registered). Until then the router may name the lease by either id (Rekey).
	request string
}

// Manager tracks leases held by this device.
type Manager struct {
	cfg Config

	mu        sync.Mutex
	leases    map[string]*entry
	last      map[string]int64
	registrar map[string]bool
	lastAck   map[string]time.Time
	watchers  map[int]func(contract.LeaseChange)
	hooks     map[int]func(Loss)
	nextW     int
	kick      chan struct{}
	suspends  uint64 // SuspendAll calls so far (entry.suspendedAt)
	// losing holds the self-fences and losses whose loss hooks have not all returned yet, whether
	// their lease is still here or not (CheckDeadlines waits for them).
	losing map[*loss]struct{}
	hello  Sent // when the last hello was sent (HelloSent)
}

// Sent is when a message went to the router, by the wall and the monotonic clock. The time a lease has
// left counts from there: the answer can take ackTimeoutMs, as long as the fence margin.
type Sent struct {
	wall time.Time
	mono time.Duration
}

// Now is the time of a message that is about to be sent.
func (m *Manager) Now() Sent { return Sent{m.cfg.Clock.Now(), m.cfg.Mono()} }

var _ contract.LeaseOracle = (*Manager)(nil)

type persisted struct {
	LastHolder map[string]int64 `json:"lastHolder"`
	Registrar  []string         `json:"registrar"`
	// Held lists the epochs this process held. A process that died holding them (crash, power
	// loss) never ended them here; the next process treats them as last-holder records, since its
	// own hello ends them at the router (modes.md §2 Instances), so the A3 rule of handoff.md §2.2
	// can commit the unsynced transcript tail instead of branching it (handoff.md §9).
	Held map[string]int64 `json:"held,omitempty"`
}

// New returns a Manager and loads persisted last-holder data.
func New(cfg Config) *Manager {
	if cfg.Clock == nil {
		cfg.Clock = contract.SystemClock
	}
	if cfg.Mono == nil {
		start := time.Now()
		cfg.Mono = func() time.Duration { return time.Since(start) }
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	def := func(p *time.Duration, v int64) {
		if *p <= 0 {
			*p = time.Duration(v) * time.Millisecond
		}
	}
	def(&cfg.TTL, contract.LeaseTtlMs)
	def(&cfg.Margin, contract.SelfFenceMarginMs)
	def(&cfg.RenewEvery, contract.LeaseRenewIntervalMs)
	if cfg.CheckEvery <= 0 {
		cfg.CheckEvery = time.Second
	}
	m := &Manager{cfg: cfg, leases: map[string]*entry{}, last: map[string]int64{}, registrar: map[string]bool{}, lastAck: map[string]time.Time{}, watchers: map[int]func(contract.LeaseChange){},
		hooks: map[int]func(Loss){}, kick: make(chan struct{}, 1), losing: map[*loss]struct{}{}}
	m.load()
	return m
}

func (m *Manager) statePath() string {
	if m.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(m.cfg.StateDir, "leases.json")
}

func (m *Manager) load() {
	p := m.statePath()
	if p == "" {
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var st persisted
	if json.Unmarshal(data, &st) != nil {
		return
	}
	for k, v := range st.LastHolder {
		m.last[k] = v
	}
	for k, v := range st.Held {
		if v > m.last[k] {
			m.last[k] = v
		}
	}
	for _, s := range st.Registrar {
		m.registrar[s] = true
	}
}

// saveLocked writes leases.json; m.mu is held.
func (m *Manager) saveLocked() {
	p := m.statePath()
	if p == "" {
		return
	}
	st := persisted{LastHolder: m.last}
	for s := range m.registrar {
		st.Registrar = append(st.Registrar, s)
	}
	for s, e := range m.leases {
		if st.Held == nil {
			st.Held = map[string]int64{}
		}
		st.Held[s] = e.lease.Epoch
	}
	slices.Sort(st.Registrar)
	data, err := json.Marshal(st)
	if err != nil {
		return
	}
	if err := os.MkdirAll(m.cfg.StateDir, 0o700); err != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		if err := ownfile.Replace(tmp, p); err != nil {
			m.cfg.Logger.Warn("leases: save failed", "err", logsafe.Err(err))
		}
	}
}

// Watch implements contract.LeaseOracle.
func (m *Manager) Watch(fn func(contract.LeaseChange)) (cancel func()) {
	m.mu.Lock()
	id := m.nextW
	m.nextW++
	m.watchers[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.watchers, id)
		m.mu.Unlock()
	}
}

// Loss is a self-fence or an involuntary loss (lease.lost, a renew's ok:false, a welcome without
// the lease, LoseAll) as the loss hooks hear of it. A release is none.
type Loss struct {
	SessionID string
	Epoch     int64
	Kind      contract.LeaseChangeKind // LeaseChangeFenced or LeaseChangeLost
	// Runner is what the lease was for: this device's agent or a terminal.
	Runner contract.RunnerKind
	// LastAck is the wall time of the lease's last ok renew or grant ack (Syncer.OnLeaseLost).
	LastAck time.Time
	// Replaced: by LoseAll. The router's word on who had the session since does not count (D-450).
	Replaced bool
}

// OnLoss calls fn for every self-fence and every involuntary loss before any watcher hears of it
// or of the others decided with it (in one check, renew, welcome or LoseAll), until cancel is
// called. CheckDeadlines returns only once fn has returned for every one in progress, so fn must
// neither block nor call CheckDeadlines, also not through a watcher of a fence or loss fn causes
// (it runs within fn): fn is where Syncer.OnLeaseLost is queued, which a space commit must not
// overtake (modes.md §5.5), while a watcher stopping the session can wait on the agent.
func (m *Manager) OnLoss(fn func(Loss)) (cancel func()) {
	m.mu.Lock()
	id := m.nextW
	m.nextW++
	m.hooks[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.hooks, id)
		m.mu.Unlock()
	}
}

// loss is a self-fence or loss whose hooks have not all returned yet.
type loss struct {
	Loss
	done chan struct{} // closed once they have
}

// lossLocked records a self-fence or loss whose hooks are about to run; m.mu is held.
func (m *Manager) lossLocked(sid string, e *entry, kind contract.LeaseChangeKind) *loss {
	l := &loss{Loss: Loss{SessionID: sid, Epoch: e.lease.Epoch, Kind: kind, Runner: e.lease.Kind, LastAck: m.lastAck[sid]}, done: make(chan struct{})}
	m.losing[l] = struct{}{}
	return l
}

// tell runs the loss hooks of each loss of ls, a batch decided in one hold of m.mu, then tells the
// watchers of changes and of the changes of ls, in that order. Each loss leaves m.losing once its
// own hooks have returned, before any watcher runs: CheckDeadlines waits for no watcher, and the
// later losses of a batch for none of an earlier one (stopping a session can wait on its agent or
// the router). A hook or watcher that panics skips none of the others: the panic goes on after.
func (m *Manager) tell(ls []*loss, changes []contract.LeaseChange) {
	if len(ls) == 0 {
		m.emit(changes)
		return
	}
	m.mu.Lock()
	hooks := make([]func(Loss), 0, len(m.hooks))
	for _, id := range slices.Sorted(maps.Keys(m.hooks)) {
		hooks = append(hooks, m.hooks[id])
	}
	m.mu.Unlock()
	all := make([]contract.LeaseChange, 0, len(changes)+len(ls))
	all = append(all, changes...)
	for _, l := range ls {
		all = append(all, m.change(l.SessionID, l.Epoch, l.Kind))
	}
	defer m.emit(all)
	each(ls, func(l *loss) {
		defer func() {
			m.mu.Lock()
			delete(m.losing, l)
			m.mu.Unlock()
			close(l.done)
		}()
		// Logged before the change stops the session.
		if l.Kind == contract.LeaseChangeFenced {
			m.cfg.Logger.Warn("lease self-fenced", "sessionId", l.SessionID, "epoch", l.Epoch)
		} else {
			m.cfg.Logger.Info("lease lost", "sessionId", l.SessionID, "epoch", l.Epoch)
		}
		each(hooks, func(fn func(Loss)) { fn(l.Loss) })
	})
}

// each calls fn with each x of xs in order; a panic in one call goes on once the rest have run.
func each[T any](xs []T, fn func(T)) {
	if len(xs) == 0 {
		return
	}
	defer each(xs[1:], fn)
	fn(xs[0])
}

// emit tells the watchers of changes, in order. A watcher that panics skips none of the others.
func (m *Manager) emit(changes []contract.LeaseChange) {
	if len(changes) == 0 {
		return
	}
	m.mu.Lock()
	fns := make([]func(contract.LeaseChange), 0, len(m.watchers))
	ids := make([]int, 0, len(m.watchers))
	for id := range m.watchers {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		fns = append(fns, m.watchers[id])
	}
	m.mu.Unlock()
	each(changes, func(ch contract.LeaseChange) {
		each(fns, func(fn func(contract.LeaseChange)) { fn(ch) })
	})
}

func (m *Manager) change(sid string, epoch int64, kind contract.LeaseChangeKind) contract.LeaseChange {
	return contract.LeaseChange{SessionID: sid, Epoch: epoch, Kind: kind, At: m.cfg.Clock.Now()}
}

// Held implements contract.LeaseOracle: ok while granted/active here, not fenced, not suspended.
func (m *Manager) Held(sid string) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.leases[sid]
	if !ok || e.fenced || e.suspended {
		return 0, false
	}
	return e.lease.Epoch, true
}

// Lease returns the local record (including fenced and suspended ones); sid may be the request of a
// session the router does not know yet (Rekey), whose lease then has the session's id.
func (m *Manager) Lease(sid string) (contract.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.findLocked(sid)
	if !ok {
		return contract.Lease{}, false
	}
	return e.lease, true
}

// findLocked is the lease of session id, or of the session.create request id; m.mu is held.
func (m *Manager) findLocked(id string) (*entry, bool) {
	if e, ok := m.leases[id]; ok {
		return e, true
	}
	for _, e := range m.leases {
		if e.request != "" && e.request == id {
			return e, true
		}
	}
	return nil, false
}

// namesLocked are the ids under which the router may know e's lease; m.mu is held.
func (e *entry) namesLocked() []contract.HeldLease {
	names := []contract.HeldLease{{SessionID: e.lease.SessionID, Epoch: e.lease.Epoch}}
	if e.request != "" {
		names = append(names, contract.HeldLease{SessionID: e.request, Epoch: e.lease.Epoch})
	}
	return names
}

// LastHolder implements contract.LeaseOracle.
func (m *Manager) LastHolder(sid string) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, held := m.leases[sid]; held {
		return 0, false
	}
	e, ok := m.last[sid]
	return e, ok
}

// Registrar implements contract.LeaseOracle.
func (m *Manager) Registrar(sid string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.registrar[sid]
}

// SetRegistrar records that this device's session.register created sid (created: true).
func (m *Manager) SetRegistrar(sid string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, leased := m.last[sid]; leased {
		return
	}
	if _, held := m.leases[sid]; held {
		return
	}
	m.registrar[sid] = true
	m.saveLocked()
}

// SeenEpoch tells the manager that sid has been leased (epoch > 0) somewhere: registrar rights end
// and a last-holder record older than epoch is dropped.
func (m *Manager) SeenEpoch(sid string, epoch int64) {
	if epoch <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	dirty := false
	if m.registrar[sid] {
		delete(m.registrar, sid)
		dirty = true
	}
	if last, ok := m.last[sid]; ok && epoch > last {
		delete(m.last, sid)
		dirty = true
	}
	if dirty {
		m.saveLocked()
	}
}

func (m *Manager) setFenceLocked(e *entry, sentWall time.Time, sentMono time.Duration) {
	d := m.cfg.TTL - m.cfg.Margin
	sentWall = sentWall.Round(0) // the wall reading (entry.fenceWall)
	e.fenceWall = sentWall.Add(d)
	e.fenceMono = sentMono + d
	e.sentMono = sentMono
	m.lastAck[e.lease.SessionID] = sentWall
}

// Grant records a grant this device is about to ack; the ack time is the fencing sentAt (modes.md
// §5.5). A grant older than the held epoch, or of an epoch this device ended, is refused.
func (m *Manager) Grant(l contract.Lease) bool { return m.GrantSince(l, m.Now()) }

// GrantSince is Grant for the reply to a lease.request sent at at: its lease is active already, which
// confirms it, and its time runs since the router answered.
func (m *Manager) GrantSince(l contract.Lease, at Sent) bool {
	m.mu.Lock()
	if cur, ok := m.leases[l.SessionID]; ok && cur.lease.Epoch > l.Epoch {
		m.mu.Unlock()
		return false
	}
	if last, ok := m.last[l.SessionID]; ok && last >= l.Epoch {
		m.mu.Unlock()
		return false
	}
	e := &entry{lease: l, confirmed: l.Status == contract.LeaseActive || l.Status == contract.LeaseRevoking}
	if !e.confirmed {
		e.lease.Status = contract.LeaseActive
	}
	m.setFenceLocked(e, at.wall, at.mono)
	m.leases[l.SessionID] = e
	delete(m.registrar, l.SessionID)
	delete(m.last, l.SessionID)
	m.saveLocked()
	m.mu.Unlock()
	m.emit([]contract.LeaseChange{m.change(l.SessionID, l.Epoch, contract.LeaseChangeGranted)})
	m.poke()
	return true
}

// Rekey moves a lease granted under a session.create requestId to the agent's session id and returns
// it; false when the lease is gone or fenced. The router moves it only once session.register reached
// it, which a dropped connection can delay: until Registered, renews and hello.held name both ids,
// and an answer to either counts.
func (m *Manager) Rekey(from, to string) (contract.Lease, bool) {
	m.mu.Lock()
	e, ok := m.leases[from]
	if !ok || e.fenced {
		m.mu.Unlock()
		return contract.Lease{}, false
	}
	delete(m.leases, from)
	e.lease.SessionID, e.request = to, from
	m.leases[to] = e
	m.lastAck[to] = m.lastAck[from]
	delete(m.lastAck, from)
	m.saveLocked()
	l := e.lease
	m.mu.Unlock()
	m.emit([]contract.LeaseChange{m.change(to, l.Epoch, contract.LeaseChangeGranted)})
	return l, true
}

// Registered: the router knows the session of a session.create now, so it names the lease by sid.
func (m *Manager) Registered(sid string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.leases[sid]; ok {
		e.request = ""
	}
}

// MarkRevoking sets status revoking after lease.revoke.
func (m *Manager) MarkRevoking(sid string, epoch int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.leases[sid]; ok && e.lease.Epoch == epoch {
		e.lease.Status = contract.LeaseRevoking
	}
}

// ClearRevoking undoes MarkRevoking (lease.revoke_cancel).
func (m *Manager) ClearRevoking(sid string, epoch int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.leases[sid]; ok && e.lease.Epoch == epoch {
		e.lease.Status = contract.LeaseActive
	}
}

// end removes a lease after release or loss and records the last-holder epoch.
func (m *Manager) end(sid string, epoch int64, kind contract.LeaseChangeKind) bool {
	m.mu.Lock()
	e, ok := m.findLocked(sid)
	if !ok || (epoch != 0 && e.lease.Epoch != epoch) {
		m.mu.Unlock()
		return false
	}
	sid = e.lease.SessionID
	l := m.endLocked(sid, e, kind)
	m.saveLocked()
	m.mu.Unlock()
	if l == nil {
		m.emit([]contract.LeaseChange{m.change(sid, e.lease.Epoch, kind)})
		return true
	}
	m.tell([]*loss{l}, nil)
	return true
}

// endLocked removes e, the lease of sid, and records its epoch as the last holder's; m.mu is held
// and the caller saves. An involuntary loss (kind lost) is returned for tell; a release is none.
func (m *Manager) endLocked(sid string, e *entry, kind contract.LeaseChangeKind) *loss {
	delete(m.leases, sid)
	m.last[sid] = e.lease.Epoch
	if kind != contract.LeaseChangeLost {
		return nil
	}
	return m.lossLocked(sid, e, kind)
}

// Released records an acked lease.release; epoch 0 is any.
func (m *Manager) Released(sid string, epoch int64) bool {
	return m.end(sid, epoch, contract.LeaseChangeReleased)
}

// Lost records an involuntary loss (lease.lost, renew ok:false, missing from welcome).
func (m *Manager) Lost(sid string, epoch int64) bool {
	return m.end(sid, epoch, contract.LeaseChangeLost)
}

// LoseAll loses every lease this process holds (another instance's hello ended them, CR-4), all in
// one hold of m.mu: none is held any more, and CheckDeadlines waits for the loss hooks of each.
func (m *Manager) LoseAll() {
	var lost []*loss
	m.mu.Lock()
	for sid, e := range m.leases {
		l := m.endLocked(sid, e, contract.LeaseChangeLost)
		l.Replaced = true
		lost = append(lost, l)
	}
	if len(lost) > 0 {
		m.saveLocked()
	}
	m.mu.Unlock()
	m.tell(bySession(lost), nil)
}

// Fence self-fences sid now, whatever its deadline.
func (m *Manager) Fence(sid string) bool {
	m.mu.Lock()
	e, ok := m.leases[sid]
	if !ok || e.fenced {
		m.mu.Unlock()
		return false
	}
	f := m.markFencedLocked(sid, e)
	m.mu.Unlock()
	m.tell([]*loss{f}, nil)
	return true
}

// markFencedLocked marks e fenced; m.mu is held. tell runs the loss hooks and tells the watchers.
func (m *Manager) markFencedLocked(sid string, e *entry) *loss {
	e.fenced = true
	return m.lossLocked(sid, e, contract.LeaseChangeFenced)
}

// bySession sorts losses into the order they are told in.
func bySession(fs []*loss) []*loss {
	slices.SortFunc(fs, func(a, b *loss) int { return strings.Compare(a.SessionID, b.SessionID) })
	return fs
}

// Fenced reports whether sid is held but self-fenced.
func (m *Manager) Fenced(sid string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.leases[sid]
	return ok && e.fenced
}

// Suspended reports whether sid waits for confirmation after a wake or reconnect.
func (m *Manager) Suspended(sid string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.leases[sid]
	return ok && e.suspended
}

// SuspendAll suspends every lease (did-wake, socket lost) until welcome or an ok renew sent after
// this call confirms it (modes.md §5.5).
func (m *Manager) SuspendAll() {
	m.mu.Lock()
	m.suspends++
	var changes []contract.LeaseChange
	for sid, e := range m.leases {
		if e.fenced {
			continue
		}
		e.suspendedAt = m.suspends
		if !e.suspended {
			e.suspended = true
			changes = append(changes, m.change(sid, e.lease.Epoch, contract.LeaseChangeFenced))
		}
	}
	m.mu.Unlock()
	m.emit(changes)
}

// HelloSent notes that a hello goes out now: what its welcome says of the leases counts from here.
func (m *Manager) HelloSent() {
	at := m.Now()
	m.mu.Lock()
	m.hello = at
	m.mu.Unlock()
}

// HeldForHello lists every lease the device believes it holds, fenced ones included (IM-10).
func (m *Manager) HeldForHello() []contract.HeldLease {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]contract.HeldLease, 0, len(m.leases))
	for _, e := range m.leases {
		out = append(out, e.namesLocked()...)
	}
	slices.SortFunc(out, func(a, b contract.HeldLease) int {
		if a.SessionID < b.SessionID {
			return -1
		}
		if a.SessionID > b.SessionID {
			return 1
		}
		return 0
	})
	return out
}

// Reconciled is the outcome of a welcome.
type Reconciled struct {
	// Confirmed leases keep running (suspended ones resumed).
	Confirmed []contract.Lease
	// Lost leases were not listed: the device stops driving them.
	Lost []contract.Lease
	// FencedListed were self-fenced here, before the welcome or by it (the fenceAt its expiresAt
	// gives had passed), but are still listed: release them at once (IM-10).
	FencedListed []contract.Lease
	// Unknown leases are listed but unknown locally (process restart).
	Unknown []contract.Lease
}

// Reconcile applies welcome.leases (authoritative, handoff.md §9). serverTime maps the router's
// expiresAt to the local clock for fencing.
func (m *Manager) Reconcile(listed []contract.Lease, serverTime int64) Reconciled {
	now := m.Now()
	at := now
	byID := map[string]contract.Lease{}
	for _, l := range listed {
		byID[l.SessionID] = l
	}
	var out Reconciled
	var changes []contract.LeaseChange
	var fenced, lost []*loss
	m.mu.Lock()
	if !m.hello.wall.IsZero() {
		at, m.hello = m.hello, Sent{}
	}
	for sid, e := range m.leases {
		l, ok := byID[sid]
		if !ok && e.request != "" {
			l, ok = byID[e.request] // the session's registration did not reach the router yet
		}
		if !ok || l.Epoch != e.lease.Epoch {
			out.Lost = append(out.Lost, e.lease)
			lost = append(lost, m.endLocked(sid, e, contract.LeaseChangeLost))
			continue
		}
		delete(byID, l.SessionID)
		e.confirmed = true
		if e.fenced {
			out.FencedListed = append(out.FencedListed, e.lease)
			continue
		}
		if l.ExpiresAt > 0 && serverTime > 0 {
			left := time.Duration(l.ExpiresAt-serverTime)*time.Millisecond - m.cfg.Margin
			e.routerExp = l.ExpiresAt
			e.fenceWall = at.wall.Round(0).Add(left)
			e.fenceMono = at.mono + left
			if now.mono >= e.fenceMono || !now.wall.Before(e.fenceWall) {
				// Its fenceAt has passed: the welcome confirms nothing, the lease self-fences now
				// instead of driving until the next check (modes.md §5.5).
				fenced = append(fenced, m.markFencedLocked(sid, e))
				out.FencedListed = append(out.FencedListed, e.lease)
				continue
			}
		}
		if l.Status == contract.LeaseRevoking {
			e.lease.Status = contract.LeaseRevoking
		}
		if e.suspended {
			e.suspended = false
			changes = append(changes, m.change(sid, e.lease.Epoch, contract.LeaseChangeResumed))
		}
		out.Confirmed = append(out.Confirmed, e.lease)
	}
	for _, l := range byID {
		out.Unknown = append(out.Unknown, l)
	}
	if len(lost) > 0 {
		m.saveLocked()
	}
	m.mu.Unlock()
	// The loss hooks of the fences and losses first; then the watchers hear of the resumed leases,
	// the fences and the losses.
	m.tell(append(bySession(fenced), bySession(lost)...), changes)
	m.poke()
	return out
}

func (m *Manager) poke() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// RenewNow asks the loop for an immediate renew (after a wake or a reconnect).
func (m *Manager) RenewNow() { m.poke() }

// Confirm reports whether this device may still commit work as the holder of sid's lease at epoch (a
// release's space flush, handoff.md §2.1 R4) or start an agent under it (modes.md §5.2 item 10,
// D-404). The router ends a lease that is not released within revokeDeadlineMs of a revoke (§5.6)
// and withdraws a grant whose ack it did not get (§5.4), so a process that stalled (stopped, a
// paused VM), or a grant, can count on nothing but an answer. When there was none yet, when the
// latest ok renew was sent more than RenewEvery ago by either clock, or when the lease is suspended,
// Confirm renews now and waits for the answer: ok confirms the lease, ok:false loses it (state.md
// §8.2 then turns the edits into conflict copies). Fenced, lost, offline or no answer: false.
func (m *Manager) Confirm(ctx context.Context, sid string, epoch int64) bool {
	now, mono := m.cfg.Clock.Now(), m.cfg.Mono()
	m.mu.Lock()
	e, ok := m.leases[sid]
	if !ok || e.lease.Epoch != epoch || e.fenced {
		m.mu.Unlock()
		return false
	}
	ackMono := e.fenceMono - (m.cfg.TTL - m.cfg.Margin)
	fresh := e.confirmed && !e.suspended && now.Sub(m.lastAck[sid]) <= m.cfg.RenewEvery && mono-ackMono <= m.cfg.RenewEvery
	m.mu.Unlock()
	if fresh {
		return true
	}
	m.renewOnce(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok = m.leases[sid]
	// By the monotonic clock: a wall clock set back since Confirm began (timed after a wake) would
	// put the wall reading of the ok renew Confirm sent before Confirm.
	return ok && e.lease.Epoch == epoch && e.confirmed && !e.fenced && !e.suspended && e.sentMono >= mono
}

// checkPanic is a panic of Run's deadline goroutine, raised again on Run's; its text keeps the
// stack where it began.
type checkPanic struct {
	value any
	stack []byte
}

func (p checkPanic) Error() string {
	return fmt.Sprintf("%v [lease deadline check]\n\n%s", p.value, p.stack)
}

// Run renews every RenewEvery while any lease is held and checks fencing deadlines every
// CheckEvery until ctx ends. The checks run on a goroutine of their own: a renew waits for its ack
// up to ackTimeoutMs, as long as the fence margin, and a fenceAt that passes meanwhile fences at
// once (modes.md §5.5), not when the renew returns. Run returns once that goroutine has ended. A
// panic on Run's goroutine (in a hook or watcher a renew runs) leaves Run at once; that goroutine
// then ends once its check returns. A panic of a check leaves Run as a checkPanic once Run's
// goroutine is back in its loop (a renew waiting for its ack ends at once), and the checks go on
// until then: Run's goroutine can be held meanwhile in a watcher that waits on an agent.
func (m *Manager) Run(ctx context.Context) {
	// The checks end when Run returns or ctx ends, not when a panic of theirs cancels the renews.
	checks, endChecks := context.WithCancel(ctx)
	defer endChecks()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	renew := m.cfg.Clock.NewTicker(m.cfg.RenewEvery)
	defer renew.Stop()
	check := m.cfg.Clock.NewTicker(m.cfg.CheckEvery)
	defer check.Stop()
	checking := make(chan struct{})
	failed := make(chan checkPanic, 1)
	go func() {
		defer close(checking)
		for {
			select {
			case <-checks.Done():
				return
			case <-check.C():
				m.checkOnce(failed, cancel)
			}
		}
	}()
	for {
		select {
		case p := <-failed:
			panic(p)
		case <-ctx.Done():
			select {
			case p := <-failed: // a check's panic cancelled ctx
				panic(p)
			default:
			}
			<-checking
			select {
			case p := <-failed:
				panic(p)
			default:
			}
			return
		case <-renew.C():
			m.renewOnce(ctx)
		case <-m.kick:
			m.renewOnce(ctx)
		}
	}
}

// checkOnce is a check of Run's deadline goroutine. A panic in a hook or watcher it runs goes to
// failed (the first one), for Run's goroutine to raise, and cancel ends a renew that one waits for.
func (m *Manager) checkOnce(failed chan<- checkPanic, cancel context.CancelFunc) {
	defer func() {
		if p := recover(); p != nil {
			select {
			case failed <- checkPanic{value: p, stack: debug.Stack()}:
			default:
			}
			cancel()
		}
	}()
	m.fenceDue(false)
}

// CheckDeadlines fences every lease whose fenceAt passed by the wall or the monotonic clock. It
// returns once the loss hooks have run for those and for every self-fence and loss another
// goroutine is telling (Run's deadline check, a renew's ok:false, lease.lost, a welcome,
// LoseAll), whether its lease is still held or not: Syncer.OnLeaseLost is queued for each then,
// and A1 commits space changes only after that (architecture.md §5.6, modes.md §5.5). The
// watchers of the fences it makes run before it returns; it waits for no watcher another
// goroutine runs, since every loss hook of a batch returns before any of its watchers runs. So a
// watcher may call it; a loss hook must not, also not through a watcher of a loss the hook
// causes: it would wait for itself.
func (m *Manager) CheckDeadlines() { m.fenceDue(true) }

// fenceDue fences the leases past their deadline. A lease is found due and marked fenced in one
// hold of the lock, so an ok renew applied on another goroutine (Run's renews, Confirm) either
// moved its fenceAt before or finds it fenced and leaves it so: no lease is fenced on a deadline an
// applied ok renew had replaced. wait: also wait for the loss hooks other goroutines run.
func (m *Manager) fenceDue(wait bool) {
	now, mono := m.cfg.Clock.Now(), m.cfg.Mono()
	var heard []chan struct{}
	var due []*loss
	m.mu.Lock()
	if wait {
		for l := range m.losing {
			heard = append(heard, l.done)
		}
	}
	for sid, e := range m.leases {
		// Either clock fences (modes.md §5.5: fence if either says the deadline passed), so a wall
		// clock set forward past fenceAt fences at once.
		if !e.fenced && (!now.Before(e.fenceWall) || mono >= e.fenceMono) {
			due = append(due, m.markFencedLocked(sid, e))
		}
	}
	m.mu.Unlock()
	m.tell(bySession(due), nil)
	for _, ch := range heard {
		<-ch
	}
}

func (m *Manager) renewOnce(ctx context.Context) {
	m.fenceDue(false)
	if m.cfg.Router == nil || m.cfg.Router.State() != contract.ConnReady {
		return
	}
	m.mu.Lock()
	var held []contract.HeldLease
	for _, e := range m.leases {
		if e.fenced {
			continue
		}
		held = append(held, e.namesLocked()...)
	}
	sentAfter := m.suspends
	m.mu.Unlock()
	if len(held) == 0 {
		return
	}
	sentWall, sentMono := m.cfg.Clock.Now(), m.cfg.Mono()
	res, err := contract.CallResult[contract.LeaseRenewResult](ctx, m.cfg.Router, &contract.LeaseRenewMsg{Leases: held})
	if err != nil {
		m.cfg.Logger.Info("lease renew failed", "code", string(contract.CodeOf(err)))
		return
	}
	var changes []contract.LeaseChange
	var lost []*loss
	m.mu.Lock()
	okd := map[*entry]bool{}
	for _, r := range res.Leases {
		if e, ok := m.findLocked(r.SessionID); ok && r.OK && e.lease.Epoch == r.Epoch {
			okd[e] = true
		}
	}
	for _, r := range res.Leases {
		e, ok := m.findLocked(r.SessionID)
		if !ok || e.lease.Epoch != r.Epoch || e.fenced {
			continue
		}
		if !r.OK {
			if !okd[e] { // else the router knows it by the lease's other name
				lost = append(lost, m.endLocked(e.lease.SessionID, e, contract.LeaseChangeLost))
			}
			continue
		}
		e.confirmed = true
		m.setFenceLocked(e, sentWall, sentMono)
		if r.ExpiresAt != nil {
			e.routerExp = *r.ExpiresAt
		}
		// Only a renew sent after the latest suspension confirms the lease: one sent before the
		// socket dropped or the Mac slept answers for a time before that (modes.md §5.5).
		if e.suspended && e.suspendedAt <= sentAfter {
			e.suspended = false
			changes = append(changes, m.change(e.lease.SessionID, r.Epoch, contract.LeaseChangeResumed))
		}
	}
	if len(lost) > 0 {
		m.saveLocked()
	}
	m.mu.Unlock()
	m.tell(bySession(lost), changes)
}

// Status lists held leases for DaemonStatus.
func (m *Manager) Status() []contract.DaemonLease {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]contract.DaemonLease, 0, len(m.leases))
	for sid, e := range m.leases {
		exp := e.routerExp
		if exp == 0 {
			exp = e.fenceWall.Add(m.cfg.Margin).UnixMilli()
		}
		out = append(out, contract.DaemonLease{SessionID: sid, Epoch: e.lease.Epoch, ExpiresAt: exp})
	}
	slices.SortFunc(out, func(a, b contract.DaemonLease) int {
		if a.SessionID < b.SessionID {
			return -1
		}
		return 1
	})
	return out
}

// Count is the number of held leases (fenced included).
func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.leases)
}

// LastAck is the wall time of the last ok renew or grant ack of sid, kept after a loss
// (Syncer.OnLeaseLost, state.md §8.2).
func (m *Manager) LastAck(sid string) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastAck[sid]
}
