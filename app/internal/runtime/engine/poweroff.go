package engine

import (
	"context"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// EndSessions gives every session of this device back, for a stop of the whole server (power.md §10.3). A reply that
// still runs is cut: the router waited for it, or the owner said now. It returns when no agent of a session runs any
// more and every lease went back, after about budget at the latest. From its begin on this device takes no session and
// no session.create, until TakeWork. Once ctx has ended it begins nothing: whoever takes a stop back ends ctx, then calls
// TakeWork.
func (e *Engine) EndSessions(ctx context.Context, reason contract.ContinuationReason, budget time.Duration) {
	e.createMu.Lock() // a grant that is just taken is one of those that end here
	e.mu.Lock()
	begins := ctx.Err() == nil // under mu, so that no TakeWork gets in between
	e.resting = e.resting || begins
	e.mu.Unlock()
	e.createMu.Unlock()
	if begins {
		e.releaseAll(reason, budget)
	}
}

// TakeWork takes sessions again after EndSessions, once a stop is taken back.
func (e *Engine) TakeWork() {
	e.mu.Lock()
	e.resting = false
	e.mu.Unlock()
}

// TellRest tells the router what it can ask nobody any more once this server is off: which sessions have a part that it
// lacks (SessionRegistration.Behind), and what waits here, for its room or its day too (power.md §11.3).
func (e *Engine) TellRest(ctx context.Context) {
	e.syncRegistrations(ctx)
	e.sendDeviceStatus(ctx, func() bool {
		news, counts := e.unsaid()
		return news || counts || e.statusDue(ctx)
	})
}

// Resting reports whether EndSessions was called, and TakeWork not since.
func (e *Engine) Resting() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.resting
}

// takesSessions reports whether a grant or a session.create may start something here now.
func (e *Engine) takesSessions() bool { return e.Awake() && !e.Resting() }

// Replies has the begin of each reply that runs here, by the process of its agent; the zero time where nobody knows it. One
// whose message waits for its project does not run: its agent has nothing of it.
func (e *Engine) Replies() map[int]time.Time {
	out := map[int]time.Time{}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range e.sessions {
		s.mu.Lock()
		if s.turn != nil && !s.turn.waits && s.agent != nil {
			out[s.agent.proc.Pid()] = s.turn.began
		}
		s.mu.Unlock()
	}
	return out
}

// Quiet reports whether nothing of a session is under way here: no reply, also none that goes on by itself or waits for an
// answer, and no session that comes, goes or starts. An agent that only waits for its next message is quiet: whoever ends
// it loses nothing (machine.md §7.9).
func (e *Engine) Quiet() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.draining || e.resting || len(e.starting) > 0 {
		return false
	}
	for _, s := range e.sessions {
		s.mu.Lock()
		quiet := s.restsLocked() && s.state == contract.HolderIdle && s.owed == nil && s.modeCalls == 0 && !s.unprompted
		s.mu.Unlock()
		if !quiet {
			return false
		}
	}
	return true
}
