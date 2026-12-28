package engine

import (
	"context"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The lease of a terminal while Lunafold has no sessions of its own (BackgroundOnly; modes.md §5.5, §5.7, D-1097 to
// D-1099): it means that a reply runs. The hook handler says when that is; here it goes back, with no wait for a file.

var (
	_ contract.SessionResting = (*Engine)(nil)
	_ contract.WakeTeller     = (*Engine)(nil)
)

// typedAsk is a question that is on its way.
type typedAsk struct {
	done chan struct{}
	res  contract.LeaseRequestResult
	err  error
}

// askOn is askRouter for a hook that waits only a moment. The question goes on without it, for at most leaseTtlMs: the
// router may grant it late, and a lease that nobody here knows of would tell every other computer that a reply runs. The
// hook handler hears of the grant as of any other. Whoever asks the same meanwhile waits for the same answer.
func (e *Engine) askOn(ctx context.Context, q leaseQuestion) (contract.LeaseRequestResult, error) {
	e.mu.Lock()
	ask := e.asks[q]
	if ask == nil {
		ask = &typedAsk{done: make(chan struct{})}
		e.asks[q] = ask
		go func() {
			call, cancel := e.withTimeout(e.runCtx(), contract.LeaseTtlMs*time.Millisecond)
			defer cancel()
			ask.res, ask.err = e.askRouter(call, q)
			e.mu.Lock()
			delete(e.asks, q)
			e.mu.Unlock()
			close(ask.done)
		}()
	}
	e.mu.Unlock()
	select {
	case <-ask.done:
		return ask.res, ask.err
	case <-ctx.Done():
		e.beginsUnanswered(q)
		return contract.LeaseRequestResult{}, contract.Errorf(contract.CodeUnavailable, "lease request: %v", ctx.Err())
	}
}

// WokeAt implements contract.WakeTeller.
func (e *Engine) WokeAt() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.wokeAt
}

// rested is the last upload of a conversation at the rest of its terminal.
type rested struct {
	epoch  int64
	flush  contract.FlushResult
	failed bool // the router lacks words of it
}

// FlushConversation implements contract.SessionResting for a terminal's session, in at most terminalFlushMs. When it fails
// the session is registered as behind before anything else is said of it, and the release that follows says so too.
func (e *Engine) FlushConversation(ctx context.Context, sid string, epoch int64) (contract.FlushResult, error) {
	up, ok := e.agentOf(sid).State.(contract.SessionResting)
	if !ok {
		return contract.FlushResult{}, contract.NewError(contract.CodeNotSupported, "this agent's conversations do not go up alone")
	}
	upload, cancel := e.withTimeout(ctx, contract.TerminalFlushMs*time.Millisecond)
	flush, err := up.FlushConversation(upload, sid, epoch)
	cancel()
	failed := err != nil && !contract.IsCode(err, contract.CodeNotFound) // no file: nobody said anything
	e.mu.Lock()
	e.rests[sid] = rested{epoch, flush, failed}
	e.mu.Unlock()
	if failed {
		e.log.Info("a conversation is not up at the end of its reply", "sessionId", sid, "code", string(contract.CodeOf(err)))
		e.registerSession(ctx, sid)
	}
	return flush, err
}

// giveBack releases l, whose reply rests. One try: the hook handler calls again while the session still rests, and not when
// a prompt came meanwhile.
func (e *Engine) giveBack(l contract.Lease) {
	sid, me := l.SessionID, e.deviceID()
	e.mu.Lock()
	r := e.rests[sid]
	if t := e.terminals[sid]; t != nil { // its folder stays known, for the next reply
		t.busy, t.ran = false, false
	}
	e.mu.Unlock()
	if r.epoch != l.Epoch {
		r = rested{}
	}
	cont := contract.Continuation{Needed: r.failed, Reason: contract.ContinuationNone, TurnState: contract.TurnIdle, FromDeviceID: &me}
	from := e.appliedFrom(e.agentOf(sid), "")
	if r.flush.AgentSeq > 0 {
		from.AgentSeq, from.Transcript = r.flush.AgentSeq, r.flush.Transcript
	}
	if e.sendRelease(sid, l.Epoch, cont, from, e.now(), contract.AckTimeoutMs*time.Millisecond) != nil {
		return
	}
	e.mu.Lock()
	delete(e.rests, sid)
	if !r.failed {
		e.clean[sid] = l.Epoch
	}
	e.mu.Unlock()
	e.d.Leases.Released(sid, l.Epoch)
}

// typedLeaseEnds has a session registered once more after its lease ended in any other way than at the rest of its reply:
// the router may have noted that this computer is behind, and only a registration that comes later ends that.
func (e *Engine) typedLeaseEnds(c contract.LeaseChange) {
	if c.Kind != contract.LeaseChangeLost && c.Kind != contract.LeaseChangeReleased {
		return
	}
	e.mu.Lock()
	clean := c.Kind == contract.LeaseChangeReleased && e.clean[c.SessionID] == c.Epoch
	delete(e.clean, c.SessionID)
	if !clean {
		delete(e.regSent, c.SessionID)
		e.regForgot++
	}
	awake := e.awake
	e.mu.Unlock()
	if !clean && awake { // after a sleep the next welcome does it: until then the mark is true
		e.kickRegistrations()
	}
}
