package engine

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// WrapperEvent is one SSE event for a PTY wrapper (config.md §3).
type WrapperEvent struct {
	Name contract.WrapperEventName
	Data any
}

// maxWrapperQueue bounds the events kept for a wrapper between SSE reconnects (oldest dropped).
const maxWrapperQueue = 64

type wrapper struct {
	id      string
	hello   contract.WrapperHello
	since   time.Time // when it registered, by the system's clock: its pid can be another program's later (D-867)
	sid     string
	child   int64
	running bool
	queue   []WrapperEvent
	notify  chan struct{} // has room for one pending signal
	exited  chan struct{} // closed when the current child reported "exited"
	gone    chan struct{} // closed on DELETE
	// rejoining: registered again with its claude stopped by a return's stop (the daemon restarted
	// before the restart), and no stop, restart or started child came since (rejoin).
	rejoining bool
	// inCloud: its claude was stopped by stop {reason: in_cloud} (or it registered again after one):
	// the session stays on the cloud machine, and the terminal asks whether to switch it to this
	// laptop, then waits for it (OfferSwitches). It keeps the session open meanwhile: registrations
	// carry it as a wrapped terminal, so a switch grants it tui, and the stops of a return or a kind
	// switch reach it (stopChildren). A later stop, restart or started child ends it.
	inCloud bool
}

// Wrappers tracks the `lunafold claude` PTY wrappers attached through the control socket
// (agents.md §4.4–§4.5).
type Wrappers struct {
	e    *Engine
	mu   sync.Mutex
	byID map[string]*wrapper
	// returns are the leases (session, epoch) a tui grant is bringing back to their wrappers (onTUIGrant).
	returns map[string]map[int64]int
}

func newWrappers(e *Engine) *Wrappers {
	return &Wrappers{e: e, byID: map[string]*wrapper{}, returns: map[string]map[int64]int{}}
}

// prune unregisters wrappers whose process is gone without its DELETE (killed, crashed): a dead
// wrapper must not keep its session open in a terminal, or tui grants would go to nobody.
func (w *Wrappers) prune() {
	w.mu.Lock()
	var dead []string
	for id, wr := range w.byID {
		if !proc.AliveSince(int(wr.hello.PID), wr.since) {
			dead = append(dead, id)
		}
	}
	w.mu.Unlock()
	for _, id := range dead {
		w.e.log.Info("wrapper process gone", "wrapperId", id)
		_ = w.Unregister(id)
	}
}

// setReturning marks the lease of sid at epoch while a tui grant brings sid back to its wrappers: a
// terminal that closes meanwhile is handled by that grant, not by terminalClosed.
func (w *Wrappers) setReturning(sid string, epoch int64, on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if on {
		if w.returns[sid] == nil {
			w.returns[sid] = map[int64]int{}
		}
		w.returns[sid][epoch]++
		return
	}
	if w.returns[sid][epoch]--; w.returns[sid][epoch] <= 0 {
		delete(w.returns[sid], epoch)
	}
	if len(w.returns[sid]) == 0 {
		delete(w.returns, sid)
	}
}

// returning reports whether a tui grant is bringing sid back to its wrappers now, at any epoch.
func (w *Wrappers) returning(sid string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.returns[sid]) > 0
}

// Returning reports whether the lease of sid at epoch is the one a tui grant is bringing back to
// the session's wrappers now: that grant owns it (it restarts their claude with the session's
// latest work, or gives the lease back), so the hooks of a stale claude neither release nor keep
// it, and a wrapped one gives the returning text (agents.md §4.4). A lease of another epoch (one
// the hooks got after a failed return gave its lease back) is not the return's.
func (w *Wrappers) Returning(sid string, epoch int64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.returns[sid][epoch] > 0
}

// Register handles POST /v1/wrapper. With a sessionId (`lunafold claude --resume <id>`) it first
// asks for the terminal lease (local_resume, agents.md §4.5): lease_held and mode_forbids go back to
// the wrapper, which offers bring-back. A session the router does not know yet is let through: its
// SessionStart hook registers it. A wrapper registering again with its claude stopped (stopped, after
// a daemon restart) asks no lease: it still has the session open, and after a return's stop rejoin
// brings it to a correct state.
func (w *Wrappers) Register(ctx context.Context, h contract.WrapperHello) (contract.WrapperRegistered, error) {
	if h.PID <= 0 || !filepath.IsAbs(h.Cwd) {
		return contract.WrapperRegistered{}, contract.NewError(contract.CodeBadRequest, "pid must be positive and cwd absolute")
	}
	if h.SessionID != nil && *h.SessionID != "" && h.Stopped == "" {
		_, err := w.e.RequestLease(ctx, *h.SessionID, contract.RunnerTUI, "local_resume")
		if err != nil && !contract.IsCode(err, contract.CodeSessionNotFound) {
			return contract.WrapperRegistered{}, err
		}
	}
	wr := &wrapper{id: contract.NewID(contract.IDPrefixWrapper, w.e.now()), hello: h, since: time.Now(), notify: make(chan struct{}, 1),
		exited: make(chan struct{}), gone: make(chan struct{})}
	close(wr.exited) // no child yet
	if h.SessionID != nil {
		wr.sid = *h.SessionID
	}
	wr.rejoining = h.Stopped == "return" && wr.sid != ""
	wr.inCloud = h.Stopped == "in_cloud" && wr.sid != ""
	w.mu.Lock()
	w.byID[wr.id] = wr
	w.mu.Unlock()
	if wr.rejoining {
		go w.rejoin(wr.id, wr.sid)
	}
	return contract.WrapperRegistered{WrapperID: wr.id}, nil
}

// rejoin brings a terminal whose return a daemon restart cut short (registered again with its claude
// stopped by stop "return") to a correct state (agents.md §4.4): a tui grant that brings the session
// here restarts it (onTUIGrant finds the wrapper); when none came once the router could send one (it
// sends the grants of a welcome and of a registration at once) the terminal gets the stale text.
// Offline it waits readyWait for the connection, then wrapperWait; a tui grant that comes after the
// stale stop still restarts the terminal.
func (w *Wrappers) rejoin(id, sid string) {
	ctx := w.e.runCtx()
	if !w.e.waitReady(ctx, readyWait) && ctx.Err() != nil {
		return
	}
	if w.e.sleep(ctx, wrapperWait) != nil {
		return
	}
	for w.returning(sid) { // that grant restarts the terminal or sends the stale text itself
		if w.e.sleep(ctx, 250*time.Millisecond) != nil {
			return
		}
	}
	w.mu.Lock()
	wr, ok := w.byID[id]
	stale := ok && wr.rejoining
	if stale {
		w.enqueueLocked(wr, WrapperEvent{Name: contract.WrapperEventStop, Data: contract.WrapperStopEvent{SessionID: sid, Reason: "stale"}})
	}
	w.mu.Unlock()
	if stale {
		w.e.kickRegistrations() // the router learns no terminal runs the session (web prompts, grants)
	}
}

func (w *Wrappers) get(id string) (*wrapper, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	wr, ok := w.byID[id]
	if !ok {
		return nil, contract.NewError(contract.CodeNotFound, "unknown wrapper "+id)
	}
	return wr, nil
}

// Unregister handles DELETE /v1/wrapper/{id}.
func (w *Wrappers) Unregister(id string) error {
	w.mu.Lock()
	wr, ok := w.byID[id]
	delete(w.byID, id)
	var sid string
	if ok {
		sid = wr.sid
	}
	w.mu.Unlock()
	if !ok {
		return contract.NewError(contract.CodeNotFound, "unknown wrapper "+id)
	}
	close(wr.gone)
	w.e.kickRegistrations()
	if sid != "" {
		go w.e.terminalClosed(sid)
	}
	return nil
}

// Report handles POST /v1/wrapper/{id}/state (child claude started or exited). A claude started for a
// session this laptop does not hold may run one that stays on the cloud machine (a daemon restart, a
// resume the router could not check): OfferSwitches asks about it.
func (w *Wrappers) Report(id string, r contract.WrapperStateReport) error {
	if r.State != "started" && r.State != "exited" {
		return contract.NewError(contract.CodeBadRequest, `state must be "started" or "exited"`)
	}
	w.mu.Lock()
	wr, ok := w.byID[id]
	if !ok {
		w.mu.Unlock()
		return contract.NewError(contract.CodeNotFound, "unknown wrapper "+id)
	}
	if r.SessionID != nil && *r.SessionID != "" {
		wr.sid = *r.SessionID
	}
	if r.State == "started" {
		if r.ChildPID <= 0 {
			w.mu.Unlock()
			return contract.NewError(contract.CodeBadRequest, "childPid must be positive")
		}
		wr.child, wr.running, wr.rejoining, wr.inCloud = r.ChildPID, true, false, false
		wr.exited = make(chan struct{})
	} else if wr.running {
		wr.running = false
		close(wr.exited)
	}
	sid := wr.sid
	w.mu.Unlock()
	w.e.kickRegistrations()
	if r.State == "started" && sid != "" {
		w.e.offerSwitchesLater()
	}
	return nil
}

// Next blocks until the wrapper has an event (GET /v1/wrapper/{id}/events); not_found once the
// wrapper is gone.
func (w *Wrappers) Next(ctx context.Context, id string) (WrapperEvent, error) {
	wr, err := w.get(id)
	if err != nil {
		return WrapperEvent{}, err
	}
	for {
		w.mu.Lock()
		if len(wr.queue) > 0 {
			ev := wr.queue[0]
			wr.queue = wr.queue[1:]
			w.mu.Unlock()
			return ev, nil
		}
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return WrapperEvent{}, ctx.Err()
		case <-wr.gone:
			return WrapperEvent{}, contract.NewError(contract.CodeNotFound, "wrapper unregistered")
		case <-wr.notify:
		}
	}
}

// Exists reports whether id is a registered wrapper.
func (w *Wrappers) Exists(id string) bool {
	_, err := w.get(id)
	return err == nil
}

// Unread puts an event taken by Next back at the head of the queue (stream ended before it was
// written).
func (w *Wrappers) Unread(id string, ev WrapperEvent) {
	w.mu.Lock()
	defer w.mu.Unlock()
	wr, ok := w.byID[id]
	if !ok {
		return
	}
	wr.queue = append([]WrapperEvent{ev}, wr.queue...)
	if len(wr.queue) > maxWrapperQueue {
		wr.queue = wr.queue[:maxWrapperQueue]
	}
	select {
	case wr.notify <- struct{}{}:
	default:
	}
}

// Attachment is the wrapped terminal that runs sid now, nil when none does.
func (w *Wrappers) Attachment(sid string) *contract.RegistrationAttached {
	return w.attachment(sid, nil)
}

// IsChild reports whether pid is the running claude child of a registered wrapper.
func (w *Wrappers) IsChild(pid int64) bool {
	if pid <= 0 {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, wr := range w.byID {
		if wr.running && wr.child == pid {
			return true
		}
	}
	return false
}

// MatchChild links a terminal claude process (the SessionStart hook's parent) to the wrapper
// whose child it is and sends the wrapper a "session" event. A session the terminal resumed may stay
// on the cloud machine: OfferSwitches asks about it.
func (w *Wrappers) MatchChild(pid int64, sid string) bool {
	if pid <= 0 || sid == "" {
		return false
	}
	w.mu.Lock()
	var hit *wrapper
	for _, wr := range w.byID {
		if wr.running && wr.child == pid {
			wr.sid, hit = sid, wr
		}
	}
	if hit != nil {
		w.enqueueLocked(hit, WrapperEvent{Name: contract.WrapperEventSession, Data: contract.WrapperSessionEvent{SessionID: sid}})
	}
	w.mu.Unlock()
	if hit != nil {
		w.e.kickRegistrations()
		w.e.offerSwitchesLater()
	}
	return hit != nil
}

// Banner prints text above every wrapper's TUI.
func (w *Wrappers) Banner(text, level string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, wr := range w.byID {
		w.enqueueLocked(wr, WrapperEvent{Name: contract.WrapperEventBanner, Data: contract.WrapperBannerEvent{Text: text, Level: level}})
	}
}

func (w *Wrappers) enqueueLocked(wr *wrapper, ev WrapperEvent) {
	if ev.Name == contract.WrapperEventStop || ev.Name == contract.WrapperEventRestart {
		wr.rejoining, wr.inCloud = false, false
	}
	if len(wr.queue) >= maxWrapperQueue {
		wr.queue = wr.queue[1:]
	}
	wr.queue = append(wr.queue, ev)
	select {
	case wr.notify <- struct{}{}:
	default:
	}
}

// push queues ev for every wrapper attached to sid; it returns how many got it.
func (w *Wrappers) push(sid string, ev WrapperEvent) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, wr := range w.byID {
		if wr.sid == sid {
			w.enqueueLocked(wr, ev)
			n++
		}
	}
	return n
}

func (w *Wrappers) attached(sid string) bool {
	w.prune()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, wr := range w.byID {
		if wr.sid == sid {
			return true
		}
	}
	return false
}

// interrupt asks wrapped TUIs of sid to interrupt their running turn.
func (w *Wrappers) interrupt(sid string) int {
	return w.push(sid, WrapperEvent{Name: contract.WrapperEventInterrupt, Data: contract.WrapperInterruptEvent{SessionID: sid}})
}

// onLeaseLost shows the lease_lost banner in wrapped TUIs of sid (D-454): it names the agent that has the
// session now, or the other device that has it (HolderOf). When none has, the session goes on here by
// itself, so the terminal is told only when a reply was cut.
func (w *Wrappers) onLeaseLost(sid, reason string, cut bool) {
	if !w.attached(sid) {
		return
	}
	ev := contract.WrapperLeaseLostEvent{SessionID: sid, Reason: reason}
	if e, ok := errors.AsType[*contract.Error](w.e.hasOther(sid)); ok {
		ev.Agent, _ = e.Details["agent"].(string)
	}
	if f := w.e.d.HolderOf; f != nil && ev.Agent == "" {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(w.e.runCtx()), 5*time.Second)
		ev.Holder, ev.HolderName = f(ctx, sid)
		cancel()
	}
	if ev.Holder != "" || ev.Agent != "" || cut {
		w.push(sid, WrapperEvent{Name: contract.WrapperEventLeaseLost, Data: ev})
	}
}

// stopChildren ends the claude child of every wrapper that has sid open and waits up to
// agentExitWaitMs for them (agents.md §4.4 CR-5). holder is the stop's holderName (nil: none). A
// terminal that asks about switching sid to this laptop (inCloud, no claude running) gets the stop
// too: it ends the question and says where the session went.
func (w *Wrappers) stopChildren(sid, reason string, holder *string) {
	w.mu.Lock()
	var waits []chan struct{}
	for _, wr := range w.byID {
		if wr.sid != sid || (!wr.running && !wr.inCloud) {
			continue
		}
		if wr.running {
			waits = append(waits, wr.exited)
		}
		w.enqueueLocked(wr, WrapperEvent{Name: contract.WrapperEventStop, Data: contract.WrapperStopEvent{SessionID: sid, Reason: reason, HolderName: holder}})
	}
	w.mu.Unlock()
	if len(waits) == 0 {
		return
	}
	t := w.e.d.Clock.NewTimer(w.e.d.Timing.AgentExitWait)
	defer t.Stop()
	for _, ch := range waits {
		select {
		case <-ch:
		case <-t.C():
			w.e.log.Warn("wrapped terminal did not stop in time", "sessionId", sid)
			return
		}
	}
}

// stale tells the wrappers of sid that the claude a return stopped is not restarted after all: the
// terminal shows the stale text (agents.md §4.4), naming holder as the return's stop did.
func (w *Wrappers) stale(sid string, holder *string) {
	w.push(sid, WrapperEvent{Name: contract.WrapperEventStop, Data: contract.WrapperStopEvent{SessionID: sid, Reason: "stale", HolderName: holder}})
}

// restart starts `claude -r <id> ["<prompt>"]` in every wrapper attached to sid.
func (w *Wrappers) restart(sid string, prompt *string) {
	argv := w.e.agentOf(sid).Adapter.TUIResumeArgv(sid, "")
	args := []string{}
	if len(argv) > 1 {
		args = append(args, argv[1:]...)
	}
	w.push(sid, WrapperEvent{Name: contract.WrapperEventRestart, Data: contract.WrapperRestartEvent{SessionID: sid, Args: args, Prompt: prompt}})
}

// attachment marks a registration as wrapped while a wrapper's child runs the session, or while a
// terminal waits for the session to come back from the cloud machine (inCloud, no claude: pid null).
// A wrapped attachment the hooks recorded is stale once no wrapper has the session any more (the
// terminal closed before claude's SessionEnd hook ran): the registration then carries none.
func (w *Wrappers) attachment(sid string, cur *contract.RegistrationAttached) *contract.RegistrationAttached {
	w.prune()
	w.mu.Lock()
	defer w.mu.Unlock()
	open, waiting := false, false
	for _, wr := range w.byID {
		if wr.sid != sid {
			continue
		}
		open, waiting = true, waiting || wr.inCloud
		if wr.running {
			pid := wr.child
			return &contract.RegistrationAttached{Kind: "tui", Wrapped: true, PID: &pid}
		}
	}
	if waiting {
		return &contract.RegistrationAttached{Kind: "tui", Wrapped: true}
	}
	if cur != nil && cur.Wrapped && !open {
		return nil
	}
	return cur
}

// Waiting is the attachment of a terminal that waits for sid to come back from the cloud machine
// (stopped by stop {reason: in_cloud}: it asks whether to switch the session to this laptop, then
// waits for it): a wrapped terminal with no claude running. nil when none does. The SessionEnd hook
// of the claude that stop ended registers it, not "no terminal", so the router keeps granting the
// session to that terminal.
func (w *Wrappers) Waiting(sid string) *contract.RegistrationAttached {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, wr := range w.byID {
		if wr.sid == sid && wr.inCloud {
			return &contract.RegistrationAttached{Kind: "tui", Wrapped: true}
		}
	}
	return nil
}

// offerTo sends stop {reason: in_cloud, busy} to the wrappers whose claude runs sid, which stays on
// the cloud machine, and marks them inCloud; it returns how many got it. A wrapper that asks already
// has no claude running and gets nothing.
func (w *Wrappers) offerTo(sid string, busy bool) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, wr := range w.byID {
		if wr.sid != sid || !wr.running || wr.inCloud {
			continue
		}
		w.enqueueLocked(wr, WrapperEvent{Name: contract.WrapperEventStop, Data: contract.WrapperStopEvent{SessionID: sid, Reason: "in_cloud", Busy: busy}})
		wr.inCloud = true
		n++
	}
	return n
}

// runningSessions are the sessions a wrapper's claude runs (not one that asks already).
func (w *Wrappers) runningSessions() map[string]bool {
	w.prune()
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[string]bool{}
	for _, wr := range w.byID {
		if wr.running && wr.sid != "" && !wr.inCloud {
			out[wr.sid] = true
		}
	}
	return out
}
