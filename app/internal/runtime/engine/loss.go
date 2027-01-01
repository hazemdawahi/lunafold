package engine

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/leases"
)

// ---- agents that run (one per session, D-402) ----

// agentsOf are the agents that run now for the session, or session.create request, id ("": for any), also
// one that starts or is being stopped; with s only those of this lease, not of an earlier or later one.
func (e *Engine) agentsOf(id string, s *session) []*agentProc {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []*agentProc
	for ap := range e.agents {
		if (id == "" || ap.id == id) && (s == nil || ap.s == s) {
			out = append(out, ap)
		}
	}
	return out
}

// stopAgents is R3 (handoff.md §2.1) for each of list; it returns once they ended.
func (e *Engine) stopAgents(list []*agentProc) {
	var wg sync.WaitGroup
	for _, ap := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.stopAgent(ap)
		}()
	}
	wg.Wait()
}

// agentsGone waits until agentsOf(id, s) are none, at most until end; a zero end is the longest stop.
func (e *Engine) agentsGone(id string, s *session, end time.Time) bool {
	if end.IsZero() {
		end = e.now().Add(e.agentStopMax())
	}
	for {
		list := e.agentsOf(id, s)
		if len(list) == 0 {
			return true
		}
		if !e.waitUntil(list[0].exited, end) {
			return false
		}
	}
}

// StopForGood ends what runs here once the router will not serve this device again (modes.md §5.5, D-406):
// every lease is lost at once, so every turn is cancelled, also one an agent began by itself, wrapped
// terminals are interrupted and the agents end. It returns once the last agent is gone and the file sync
// knows since when, at most a second after the longest stop; the lease clock must run until then.
func (e *Engine) StopForGood() {
	e.mu.Lock()
	e.stopped = true // an agent that is just being started ends too (spawnAgent)
	e.mu.Unlock()
	e.d.Leases.LoseAll()
	e.d.Leases.CheckDeadlines() // the losses another goroutine is telling: their reports count below
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.stopAgents(e.agentsOf("", nil))
		e.reports.Wait()
	}()
	if !e.waitUntil(done, e.now().Add(e.agentStopMax()+time.Second)) {
		e.log.Warn("an agent still runs after its longest stop")
	}
}

// ---- lost leases (modes.md §5.5) ----

// place is a session's folder as the file sync names it.
type place struct{ spaceID, cwd string }

// terminal is what the engine knows of a session whose lease a terminal of this device has.
type terminal struct {
	at   place // its folder; empty until the registrations name it (registrations)
	busy bool  // a turn runs: set by a tui_prompt lease request, cleared once the transcript shows its end
	ran  bool  // a turn ran under this lease
	// cut is the continuation of the reply that the self-fence interrupted: the release that follows carries it.
	// told: the terminal heard that the reply stopped (replyCut).
	cut  *contract.Continuation
	told bool
	// granted is the cut reply that the terminal was started with, until a turn runs in it (tuiContinuation).
	granted *contract.Continuation
}

// onLeaseLoss stops a session whose lease was self-fenced or lost, before the lease manager's watchers
// hear of it or of the others decided with it: a watcher can wait on the router (the terminal's banner),
// and no other session's agent may run on meanwhile. The file sync hears of the loss first: CheckDeadlines,
// which A1 calls before a space commit, waits for this hook, so no late edit goes up as the holder's. The
// lease may be gone already (a lease.lost that raced the fence): the session of that epoch counts.
func (e *Engine) onLeaseLoss(l leases.Loss) {
	// A fence and the loss that follows it are one loss for the file sync, and one interrupt.
	e.mu.Lock()
	again := e.lossTold[l.SessionID] == l.Epoch
	e.lossTold[l.SessionID] = l.Epoch
	e.mu.Unlock()
	if s := e.session(l.SessionID); s != nil && s.currentEpoch() == l.Epoch {
		if !again {
			s.mu.Lock()
			at, working, ended := place{s.spaceID, s.cwdRel}, s.workingLocked(), s.turnEnd
			s.mu.Unlock()
			e.tellLoss(at, l, working, ended, func() { e.agentsGone(s.id, s, time.Time{}) })
		}
		s.stopDriving(l.Kind == contract.LeaseChangeFenced)
		return
	}
	if l.Runner == contract.RunnerTUI && !again {
		e.terminalLoss(l)
	}
}

// tellLoss tells the file sync of a lost lease (D-407). working: the session's agent may still write, so
// the file sync hears that at once, and the end once gone returned. Else it hears when the last turn
// ended, unless that was before the last acknowledged renew: every change since is a person's then.
func (e *Engine) tellLoss(at place, l leases.Loss, working bool, ended time.Time, gone func()) {
	if e.d.Syncer == nil || !working && !ended.After(l.LastAck) {
		return
	}
	tell := func(until time.Time) {
		e.d.Syncer.OnLeaseLost(contract.LostLease{SessionID: l.SessionID, Epoch: l.Epoch, SpaceID: at.spaceID, Cwd: at.cwd, LastAck: l.LastAck, Until: until})
		cur, _ := e.d.Leases.Lease(l.SessionID)
		last, _ := e.d.Leases.LastHolder(l.SessionID)
		switch newest := max(cur.Epoch, last); {
		case l.Replaced:
			e.settleReplaced()
		case newest > l.Epoch: // told late: a newer lease came first
			e.settleBy(l.SessionID, newest, false)
		case e.d.Router.State() == contract.ConnReady:
			go e.settleLosses()
		}
	}
	known := at.spaceID != ""
	switch {
	case known && working:
		tell(time.Time{})
	case known:
		tell(ended)
		return
	}
	e.reports.Add(1)
	go func() {
		defer e.reports.Done()
		if !known { // a terminal's session that no registration named yet
			regs, _ := e.registrations(context.WithoutCancel(e.runCtx()))
			for _, r := range regs {
				if r.SessionID == l.SessionID {
					at = place{r.SpaceID, r.Cwd}
				}
			}
			if at.spaceID == "" {
				return
			}
			if working {
				tell(time.Time{})
			}
		}
		if working {
			gone()
			ended = e.now()
		}
		tell(ended)
	}()
}

// settleLosses asks the router who had the lost sessions since (D-450), until it answers: at a welcome, at a loss while
// connected, and once the file sync runs. A new lease of the session that comes first settles its loss (settleBy).
func (e *Engine) settleLosses() {
	if e.d.Syncer == nil || e.d.Session == nil {
		return
	}
	ctx := e.runCtx()
	for {
		open := e.d.Syncer.OpenLosses()
		if len(open) == 0 {
			return
		}
		for _, l := range open {
			lctx, cancel := context.WithTimeout(ctx, offerWait)
			s, err := e.d.Session(lctx, l.SessionID)
			cancel()
			// A router without sessions (launch.md §6) says so for good: the folder syncs again, and an edit of another device keeps both versions.
			asleep := contract.IsCode(err, contract.CodeNotSupported)
			if err != nil && !asleep && !contract.IsCode(err, contract.CodeSessionNotFound) {
				e.log.Info("session unavailable: the edits after its lost lease wait", "sessionId", l.SessionID, "code", string(contract.CodeOf(err)))
				if e.sleep(ctx, e.d.Timing.ReleaseRetry) != nil || e.d.Router.State() != contract.ConnReady {
					return // the next welcome asks again
				}
				break
			}
			e.d.Syncer.SettleLoss(l.SessionID, l.Epoch, asleep || err == nil && keptSince(s.SessionSummary, l.Epoch, e.deviceID()))
		}
	}
}

// SyncStarted runs once the file sync runs, which knows the losses of an earlier start only then. Without a connection
// the next welcome settles them.
func (e *Engine) SyncStarted() {
	if e.d.Router.State() == contract.ConnReady {
		go e.settleLosses()
	}
}

// settleBy settles the losses that a new lease of sid on this device answers: nobody had the session in between when its
// epoch follows the lost one, or when last says so.
func (e *Engine) settleBy(sid string, epoch int64, last bool) {
	if e.d.Syncer == nil {
		return
	}
	for _, l := range e.d.Syncer.OpenLosses() {
		if l.SessionID == sid && l.Epoch < epoch {
			e.d.Syncer.SettleLoss(sid, l.Epoch, last || epoch == l.Epoch+1)
		}
	}
}

// settleReplaced settles every loss as not kept: another process that connected as this device may have had the sessions
// since, and the router cannot tell the two apart.
func (e *Engine) settleReplaced() {
	if e.d.Syncer == nil {
		return
	}
	for _, l := range e.d.Syncer.OpenLosses() {
		e.d.Syncer.SettleLoss(l.SessionID, l.Epoch, false)
	}
}

// heldLast reports whether the device me was the last to hold s.
func heldLast(s contract.SessionSummary, me string) bool {
	return s.LastHolderDeviceID != nil && *s.LastHolderDeviceID == me
}

// keptSince reports whether no other device had s since me lost its lease of epoch. A lease of me that is newer than the
// next one, and that me has not heard of yet, does not tell who had the session before it.
func keptSince(s contract.SessionSummary, epoch int64, me string) bool {
	return heldLast(s, me) && (s.Lease == nil || s.Lease.HolderDeviceID == me && s.Lease.Epoch <= epoch+1)
}

// workingLocked reports whether the session's agent may be working: a turn runs, or a cut reply that the
// agent can go on with by itself since the resume (handoff.md §11 rule 2), here or in the place of one that
// crashed. s.mu is held.
func (s *session) workingLocked() bool {
	return s.turn != nil || s.detect != nil ||
		s.agent != nil && (s.replacing || s.phase == phaseAcquiring && s.grantCont != nil && s.grantCont.Needed)
}

// terminalLoss is onLeaseLoss for a session that a terminal runs (D-408). The reply of a wrapped terminal
// is interrupted, at the self-fence already (D-402): another machine may run the session once the lease
// ends. An unwrapped one cannot be: the hook guard holds it. Without sessions of our own a person's
// terminal is never stopped, and its edits are ordinary work (D-1099).
func (e *Engine) terminalLoss(l leases.Loss) {
	if e.d.BackgroundOnly {
		return
	}
	sid := l.SessionID
	running, ended := e.terminalTurn(sid)
	e.mu.Lock()
	var at place
	if t := e.terminals[sid]; t != nil {
		at = t.at
	}
	e.mu.Unlock()
	e.tellLoss(at, l, running, ended, func() { e.replyEnds(sid) })
	if !running || e.wrappers.interrupt(sid) == 0 { // config.md §3 lease_lost
		return
	}
	me, cutAt := e.deviceID(), e.now().UnixMilli()
	e.mu.Lock()
	defer e.mu.Unlock()
	if t := e.terminals[sid]; t != nil {
		t.busy = false
		t.cut = &contract.Continuation{Needed: true, Reason: contract.ContinuationSelfFence, TurnState: contract.TurnMidTurn, CutAt: &cutAt, FromDeviceID: &me}
		if t.granted != nil {
			t.cut = t.granted // the terminal had not begun to go on with it
		}
	}
}

// replyCut reports, once per loss, whether the loss of sid's lease stopped the reply of its terminal.
func (e *Engine) replyCut(sid string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.terminals[sid]
	if t == nil || t.cut == nil || t.told {
		return false
	}
	t.told = true
	return true
}

// terminalTurn reports whether a turn runs in the terminal that has sid's lease, and else when the last one
// under this lease ended: the terminal wrote its transcript last then.
func (e *Engine) terminalTurn(sid string) (running bool, ended time.Time) {
	e.mu.Lock()
	var t terminal
	if p := e.terminals[sid]; p != nil {
		t = *p
	}
	e.mu.Unlock()
	switch ts := e.turnState(sid); {
	case ts == contract.TurnMidTurn, ts == contract.TurnAwaitingPermission, ts == contract.TurnUnknown && t.busy:
		return true, time.Time{}
	case !t.ran:
		return false, time.Time{}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.runCtx()), 5*time.Second)
	defer cancel()
	if f, err := e.agentOf(sid).Adapter.Locate(ctx, sid); err == nil {
		if st, err := os.Stat(f.Transcript); err == nil {
			ended = st.ModTime()
		}
	}
	return false, ended
}

// turnState is what sid's transcript says of its last turn; unknown when it says nothing.
func (e *Engine) turnState(sid string) contract.TurnState {
	ag := e.agentOf(sid)
	if ag.Adapter == nil {
		return contract.TurnUnknown
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.runCtx()), 5*time.Second)
	defer cancel()
	ts, err := ag.Adapter.TurnState(ctx, sid)
	if err != nil {
		return contract.TurnUnknown
	}
	return ts
}

// replyEnds waits until the reply of sid's terminal ended, at most acpCancelWaitMs.
func (e *Engine) replyEnds(sid string) {
	for end := e.now().Add(e.d.Timing.AcpCancelWait); e.now().Before(end) && e.turnState(sid) != contract.TurnIdle; {
		if e.sleep(context.WithoutCancel(e.runCtx()), 250*time.Millisecond) != nil {
			return
		}
	}
}

// setTerminal records that a terminal of this device has sid's lease; busy: a turn starts in it. known:
// its folder is known.
func (e *Engine) setTerminal(sid string, at place, busy bool) (known bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.terminals[sid]
	if t == nil {
		t = &terminal{}
		e.terminals[sid] = t
	}
	if at.spaceID != "" {
		t.at = at
	}
	t.busy, t.ran, t.cut, t.told = t.busy || busy, t.ran || busy, nil, false
	if busy {
		t.granted = nil // the reply goes on: the hook says running (handoff.md §11 rule 5)
	}
	return t.at.spaceID != ""
}

// placeOf is the folder of the session sid that this device has no agent for, "" when it is not known: the one that its
// terminal has open, else the one that the registrations name.
func (e *Engine) placeOf(sid string) place {
	e.mu.Lock()
	t := e.terminals[sid]
	if t != nil && t.at.spaceID != "" {
		defer e.mu.Unlock()
		return t.at
	}
	e.mu.Unlock()
	regs, _ := e.registrations(context.WithoutCancel(e.runCtx()))
	for _, r := range regs {
		if r.SessionID == sid {
			return place{r.SpaceID, r.Cwd}
		}
	}
	return place{}
}

// behind reports whether something of the project around at is only here (contract.BehindTeller).
func (e *Engine) behind(at place) bool {
	t, ok := e.d.Syncer.(contract.BehindTeller)
	return ok && at.spaceID != "" && t.Behind(at.spaceID, at.cwd)
}

// registrations are A2's registrations of this device's sessions, of every agent, with what A1 says of their projects; they
// name the folders of the terminals'. An error is one of an agent whose sessions are missing in them.
func (e *Engine) registrations(ctx context.Context) ([]contract.SessionRegistration, error) {
	var regs []contract.SessionRegistration
	var err error
	for _, a := range e.Agents() {
		if a.State != nil {
			of, failed := a.State.Registrations(ctx)
			regs, err = append(regs, of...), errors.Join(err, failed)
		}
	}
	waits := map[place]bool{}
	for i, r := range regs {
		at := place{r.SpaceID, r.Cwd}
		if _, asked := waits[at]; !asked {
			waits[at] = e.behind(at)
		}
		if r.StateSync == contract.StateSyncMetadata { // it says more
			regs[i].Behind = false
			continue
		}
		regs[i].Behind, regs[i].FilesOnly = r.Behind || waits[at], !r.Behind && waits[at]
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range regs {
		if t := e.terminals[r.SessionID]; t != nil {
			t.at = place{r.SpaceID, r.Cwd}
		}
	}
	return slices.DeleteFunc(regs, func(r contract.SessionRegistration) bool { return e.unnamed[r.SessionID] }), err
}
