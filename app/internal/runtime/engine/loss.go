package engine

import (
	"context"
	"os"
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
	cut *contract.Continuation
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
	tell := func(until time.Time) { e.d.Syncer.OnLeaseLost(at.spaceID, at.cwd, l.LastAck, until) }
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

// workingLocked reports whether the session's agent may be working: a turn runs, or a cut reply that the
// agent can go on with by itself since the resume (handoff.md §11 rule 2), here or in the place of one that
// crashed. s.mu is held.
func (s *session) workingLocked() bool {
	return s.turn != nil || s.detect != nil ||
		s.agent != nil && (s.replacing || s.phase == phaseAcquiring && s.grantCont != nil && s.grantCont.Needed)
}

// terminalLoss is onLeaseLoss for a session that a terminal runs (D-408). The reply of a wrapped terminal
// is interrupted, at the self-fence already (D-402): another machine may run the session once the lease
// ends. An unwrapped one cannot be: the hook guard holds it.
func (e *Engine) terminalLoss(l leases.Loss) {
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
	}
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
	if f, err := e.d.Adapter.Locate(ctx, sid); err == nil {
		if st, err := os.Stat(f.Transcript); err == nil {
			ended = st.ModTime()
		}
	}
	return false, ended
}

// turnState is what sid's transcript says of its last turn; unknown when it says nothing.
func (e *Engine) turnState(sid string) contract.TurnState {
	if e.d.Adapter == nil {
		return contract.TurnUnknown
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.runCtx()), 5*time.Second)
	defer cancel()
	ts, err := e.d.Adapter.TurnState(ctx, sid)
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
	t.busy, t.ran, t.cut = t.busy || busy, t.ran || busy, nil
	return t.at.spaceID != ""
}

// registrations are A2's registrations of this device's sessions; they name the folders of the terminals'.
func (e *Engine) registrations(ctx context.Context) ([]contract.SessionRegistration, error) {
	if e.d.Agent == nil {
		return nil, nil
	}
	regs, err := e.d.Agent.Registrations(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range regs {
		if t := e.terminals[r.SessionID]; t != nil {
			t.at = place{r.SpaceID, r.Cwd}
		}
	}
	return regs, err
}
