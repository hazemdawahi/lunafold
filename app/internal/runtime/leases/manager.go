// Package leases is the device side of modes.md §5: grants, renewals, self-fencing, suspension
// after a wake or reconnect, confirmation by welcome, loss and release. Manager implements
// contract.LeaseOracle.
package leases

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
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
	routerExp int64 // expiresAt from the router (renew result or welcome), 0 unknown
	suspended bool
	// suspendedAt is Manager.suspends when this lease was last suspended. A renew sent before then
	// answers for a time before the disconnect or the sleep, so its ok does not confirm the lease.
	suspendedAt uint64
	fenced      bool
	// announced is closed once the watchers have heard of the self-fence (nil while not fenced).
	announced chan struct{}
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
	nextW     int
	kick      chan struct{}
	suspends  uint64 // SuspendAll calls so far (entry.suspendedAt)
}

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
	m := &Manager{cfg: cfg, leases: map[string]*entry{}, last: map[string]int64{}, registrar: map[string]bool{}, lastAck: map[string]time.Time{}, watchers: map[int]func(contract.LeaseChange){}, kick: make(chan struct{}, 1)}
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
		if err := os.Rename(tmp, p); err != nil {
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
	for _, ch := range changes {
		for _, fn := range fns {
			fn(ch)
		}
	}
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

// Lease returns the local record (including fenced and suspended ones).
func (m *Manager) Lease(sid string) (contract.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.leases[sid]
	if !ok {
		return contract.Lease{}, false
	}
	return e.lease, true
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
	m.lastAck[e.lease.SessionID] = sentWall
}

// Grant records a grant this device is about to ack (or a lease.request reply); the ack time is
// the fencing sentAt (modes.md §5.5). A grant older than the held epoch is refused.
func (m *Manager) Grant(l contract.Lease) bool {
	now, mono := m.cfg.Clock.Now(), m.cfg.Mono()
	m.mu.Lock()
	if cur, ok := m.leases[l.SessionID]; ok && cur.lease.Epoch > l.Epoch {
		m.mu.Unlock()
		return false
	}
	if last, ok := m.last[l.SessionID]; ok && last >= l.Epoch {
		m.mu.Unlock()
		return false
	}
	e := &entry{lease: l}
	if e.lease.Status == contract.LeaseGranted || e.lease.Status == "" {
		e.lease.Status = contract.LeaseActive
	}
	m.setFenceLocked(e, now, mono)
	m.leases[l.SessionID] = e
	delete(m.registrar, l.SessionID)
	delete(m.last, l.SessionID)
	m.saveLocked()
	m.mu.Unlock()
	m.emit([]contract.LeaseChange{m.change(l.SessionID, l.Epoch, contract.LeaseChangeGranted)})
	m.poke()
	return true
}

// Rekey moves a lease granted under a session.create requestId to the agent's session id.
func (m *Manager) Rekey(from, to string) {
	m.mu.Lock()
	e, ok := m.leases[from]
	if ok {
		delete(m.leases, from)
		e.lease.SessionID = to
		m.leases[to] = e
		m.saveLocked()
	}
	m.mu.Unlock()
	if ok {
		m.emit([]contract.LeaseChange{m.change(to, e.lease.Epoch, contract.LeaseChangeGranted)})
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
	e, ok := m.leases[sid]
	if !ok || (epoch != 0 && e.lease.Epoch != epoch) {
		m.mu.Unlock()
		return false
	}
	delete(m.leases, sid)
	m.last[sid] = e.lease.Epoch
	m.saveLocked()
	m.mu.Unlock()
	if kind == contract.LeaseChangeLost {
		// Logged before the change stops the session, as at a self-fence.
		m.cfg.Logger.Info("lease lost", "sessionId", sid, "epoch", e.lease.Epoch)
	}
	m.emit([]contract.LeaseChange{m.change(sid, e.lease.Epoch, kind)})
	return true
}

// Released records an acked lease.release.
func (m *Manager) Released(sid string, epoch int64) bool {
	return m.end(sid, epoch, contract.LeaseChangeReleased)
}

// Lost records an involuntary loss (lease.lost, renew ok:false, missing from welcome).
func (m *Manager) Lost(sid string, epoch int64) bool {
	return m.end(sid, epoch, contract.LeaseChangeLost)
}

// LoseAll loses every lease this process holds (another instance's hello ended them, CR-4).
func (m *Manager) LoseAll() {
	m.mu.Lock()
	held := make(map[string]int64, len(m.leases))
	for sid, e := range m.leases {
		held[sid] = e.lease.Epoch
	}
	m.mu.Unlock()
	sids := slices.Sorted(maps.Keys(held))
	for _, sid := range sids {
		m.Lost(sid, held[sid])
	}
}

// Fence self-fences sid now, whatever its deadline.
func (m *Manager) Fence(sid string) bool {
	m.mu.Lock()
	e, ok := m.leases[sid]
	if !ok || e.fenced {
		m.mu.Unlock()
		return false
	}
	f := markFencedLocked(sid, e)
	m.mu.Unlock()
	m.announce(f)
	return true
}

// fence is a self-fence the watchers have not heard of yet.
type fence struct {
	sid   string
	epoch int64
	done  chan struct{}
}

// markFencedLocked marks e fenced; m.mu is held. announce tells the watchers.
func markFencedLocked(sid string, e *entry) fence {
	e.fenced = true
	e.announced = make(chan struct{})
	return fence{sid: sid, epoch: e.lease.Epoch, done: e.announced}
}

// announce logs a self-fence, then tells the watchers (the change stops the session).
func (m *Manager) announce(f fence) {
	m.cfg.Logger.Warn("lease self-fenced", "sessionId", f.sid, "epoch", f.epoch)
	m.emit([]contract.LeaseChange{m.change(f.sid, f.epoch, contract.LeaseChangeFenced)})
	close(f.done)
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

// HeldForHello lists every lease the device believes it holds, fenced ones included (IM-10).
func (m *Manager) HeldForHello() []contract.HeldLease {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]contract.HeldLease, 0, len(m.leases))
	for sid, e := range m.leases {
		out = append(out, contract.HeldLease{SessionID: sid, Epoch: e.lease.Epoch})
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
	// FencedListed were self-fenced here but are still listed: release them at once (IM-10).
	FencedListed []contract.Lease
	// Unknown leases are listed but unknown locally (process restart).
	Unknown []contract.Lease
}

// Reconcile applies welcome.leases (authoritative, handoff.md §9). serverTime maps the router's
// expiresAt to the local clock for fencing.
func (m *Manager) Reconcile(listed []contract.Lease, serverTime int64) Reconciled {
	now, mono := m.cfg.Clock.Now(), m.cfg.Mono()
	byID := map[string]contract.Lease{}
	for _, l := range listed {
		byID[l.SessionID] = l
	}
	var out Reconciled
	var changes []contract.LeaseChange
	m.mu.Lock()
	for sid, e := range m.leases {
		l, ok := byID[sid]
		if !ok || l.Epoch != e.lease.Epoch {
			out.Lost = append(out.Lost, e.lease)
			continue
		}
		delete(byID, sid)
		if e.fenced {
			out.FencedListed = append(out.FencedListed, e.lease)
			continue
		}
		if l.ExpiresAt > 0 && serverTime > 0 {
			left := time.Duration(l.ExpiresAt-serverTime)*time.Millisecond - m.cfg.Margin
			e.fenceWall = now.Round(0).Add(left)
			e.fenceMono = mono + left
			e.routerExp = l.ExpiresAt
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
	m.mu.Unlock()
	m.emit(changes)
	for _, l := range out.Lost {
		m.Lost(l.SessionID, l.Epoch)
	}
	m.poke()
	return out
}

func (m *Manager) poke() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// RenewNow asks the loop for an immediate renew (after a welcome or wake).
func (m *Manager) RenewNow() { m.poke() }

// Confirm reports whether this device may still commit work as the holder of sid's lease at epoch
// (a release's space flush, handoff.md §2.1 R4). The router ends a lease that is not released
// within revokeDeadlineMs of a revoke (modes.md §5.6), so a process that stalled (stopped, a paused
// VM) can read that revoke after the deadline while its own fence (§5.5) is still ahead. When the
// latest ok renew was sent more than RenewEvery ago by either clock, or the lease is suspended,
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
	fresh := !e.suspended && now.Sub(m.lastAck[sid]) <= m.cfg.RenewEvery && mono-ackMono <= m.cfg.RenewEvery
	m.mu.Unlock()
	if fresh {
		return true
	}
	m.renewOnce(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok = m.leases[sid]
	return ok && e.lease.Epoch == epoch && !e.fenced && !e.suspended && !m.lastAck[sid].Before(now)
}

// Run renews every RenewEvery while any lease is held and checks fencing deadlines every
// CheckEvery until ctx ends. The checks run on a goroutine of their own: a renew waits for its ack
// up to ackTimeoutMs, as long as the fence margin, and a fenceAt that passes meanwhile fences at
// once (modes.md §5.5), not when the renew returns.
func (m *Manager) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	renew := m.cfg.Clock.NewTicker(m.cfg.RenewEvery)
	defer renew.Stop()
	check := m.cfg.Clock.NewTicker(m.cfg.CheckEvery)
	defer check.Stop()
	checking := make(chan struct{})
	go func() {
		defer close(checking)
		for {
			select {
			case <-ctx.Done():
				return
			case <-check.C():
				m.fenceDue(false)
			}
		}
	}()
	// The deadline goroutine ends before Run returns. A panic here (a watcher renewOnce runs) ends
	// it too, so the panic leaves Run at once instead of waiting for ctx to end.
	defer func() {
		cancel()
		<-checking
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-renew.C():
			m.renewOnce(ctx)
		case <-m.kick:
			m.renewOnce(ctx)
		}
	}
}

// CheckDeadlines fences every lease whose fenceAt passed by the wall or the monotonic clock. It
// returns once the watchers have heard of every self-fence, those another goroutine (Run's
// deadline check) is still announcing included: A1 commits space changes only then
// (architecture.md §5.6). Neither a watcher nor a goroutine a fence watcher waits for may call
// it: it would wait for itself.
func (m *Manager) CheckDeadlines() { m.fenceDue(true) }

// fenceDue fences the leases past their deadline. A lease is found due and marked fenced in one
// hold of the lock, so an ok renew applied on another goroutine (Run's renews, Confirm) either
// moved its fenceAt before or finds it fenced and leaves it so: no lease is fenced on a deadline an
// applied ok renew had replaced. wait: also wait for the announcements of earlier self-fences.
func (m *Manager) fenceDue(wait bool) {
	now, mono := m.cfg.Clock.Now(), m.cfg.Mono()
	var due []fence
	var heard []chan struct{}
	m.mu.Lock()
	for sid, e := range m.leases {
		switch {
		case !e.fenced && (!now.Before(e.fenceWall) || mono >= e.fenceMono):
			due = append(due, markFencedLocked(sid, e))
		case e.fenced && wait && e.announced != nil:
			heard = append(heard, e.announced)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(due, func(a, b fence) int { return strings.Compare(a.sid, b.sid) })
	for _, f := range due {
		m.announce(f)
	}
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
	for sid, e := range m.leases {
		if e.fenced {
			continue
		}
		held = append(held, contract.HeldLease{SessionID: sid, Epoch: e.lease.Epoch})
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
	var lost []contract.LeaseRenewal
	m.mu.Lock()
	for _, r := range res.Leases {
		e, ok := m.leases[r.SessionID]
		if !ok || e.lease.Epoch != r.Epoch || e.fenced {
			continue
		}
		if !r.OK {
			lost = append(lost, r)
			continue
		}
		m.setFenceLocked(e, sentWall, sentMono)
		if r.ExpiresAt != nil {
			e.routerExp = *r.ExpiresAt
		}
		// Only a renew sent after the latest suspension confirms the lease: one sent before the
		// socket dropped or the Mac slept answers for a time before that (modes.md §5.5).
		if e.suspended && e.suspendedAt <= sentAfter {
			e.suspended = false
			changes = append(changes, m.change(r.SessionID, r.Epoch, contract.LeaseChangeResumed))
		}
	}
	m.mu.Unlock()
	m.emit(changes)
	for _, r := range lost {
		m.Lost(r.SessionID, r.Epoch)
	}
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
