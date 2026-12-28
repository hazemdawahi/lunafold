package engine

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var (
	_ contract.LeaseRequester  = (*Engine)(nil)
	_ contract.PermissionRelay = (*Engine)(nil)
)

// hookInput is a terminal permission prompt relayed to viewers.
type hookInput struct {
	id         string
	sid        string
	epoch      int64
	toolCallID string // the toolCall.toolCallId the hook handler gave Ask
	answer     chan json.RawMessage
	done       chan struct{}
	once       sync.Once
	out        bool          // its request was sent, or is on its way; Engine.mu guards it
	sent       chan struct{} // closed when that sending ended
}

// toolCallIDOf reads toolCall.toolCallId ("" when the update has none).
func toolCallIDOf(tc contract.AcpToolCallUpdate) string {
	var v struct {
		ToolCallID string `json:"toolCallId"`
	}
	_ = json.Unmarshal(tc, &v)
	return v.ToolCallID
}

// RequestLease implements contract.LeaseRequester (modes.md §6). A lease the device already
// holds comes back with the requested kind; the device then stops its ACP agent for the session
// (handoff.md §10).
func (e *Engine) RequestLease(ctx context.Context, sid string, kind contract.RunnerKind, reason string) (contract.Lease, error) {
	res, err := e.AskLease(ctx, sid, kind, reason, false)
	return res.Lease, err
}

// AskLease implements contract.LeaseRequester.
func (e *Engine) AskLease(ctx context.Context, sid string, kind contract.RunnerKind, reason string, anyway bool) (contract.LeaseRequestResult, error) {
	if e.d.BackgroundOnly {
		return e.askOn(ctx, leaseQuestion{sid, kind, reason, anyway})
	}
	return e.askRouter(ctx, leaseQuestion{sid, kind, reason, anyway})
}

// leaseQuestion is a lease.request.
type leaseQuestion struct {
	sid    string
	kind   contract.RunnerKind
	reason string
	anyway bool
}

// askRouter asks q, takes the lease of the answer, and returns what it says.
func (e *Engine) askRouter(ctx context.Context, q leaseQuestion) (contract.LeaseRequestResult, error) {
	sid, kind, reason := q.sid, q.kind, q.reason
	at := e.d.Leases.Now()
	known := e.hasOther(sid)
	ask, cancel := ctx, context.CancelFunc(func() {})
	if end, ok := ctx.Deadline(); ok && known != nil { // the answer is here when the router gives none
		ask, cancel = context.WithTimeout(ctx, time.Until(end)*3/4)
	}
	res, err := contract.CallResult[contract.LeaseRequestResult](ask, e.d.Router, &contract.LeaseRequestMsg{SessionID: sid, Kind: kind, Reason: reason, Anyway: q.anyway})
	if contract.HeldByAgent(err, "") != "" {
		e.goesOnWith(sid, err)
	} else if err != nil && known != nil && (ask.Err() != nil || contract.IsCode(err, contract.CodeUnavailable)) {
		err = known
	}
	cancel()
	if err != nil {
		if ctx.Err() != nil || contract.IsCode(err, contract.CodeUnavailable) {
			e.beginsUnanswered(q)
		}
		return contract.LeaseRequestResult{}, err
	}
	l := res.Lease
	if kind == contract.RunnerTUI {
		if s := e.session(sid); s != nil {
			s.stopDriving(false)
		}
	}
	if cur, ok := e.d.Leases.Lease(sid); !ok || cur.Epoch != l.Epoch {
		e.d.Leases.GrantSince(l, at)
	}
	e.settleBy(sid, l.Epoch, false)
	if kind == contract.RunnerTUI {
		if known := e.setTerminal(sid, place{}, reason == "tui_prompt"); !known {
			e.kickRegistrations() // they name the session's folder, which a lost lease needs (terminalLoss)
		}
		e.LookForOwner()
		// The terminal goes on once this returns: the daemon's agent is gone first, as long as the
		// caller can wait for it.
		var end time.Time
		if at, ok := ctx.Deadline(); ok {
			end = e.now().Add(time.Until(at) * 3 / 4)
		}
		e.agentsGone(sid, nil, end)
	}
	e.kickStatus()
	return res, nil
}

// beginsUnanswered notes the reply of a prompt that nobody answered: it begins all the same, under the lease that waits
// for the connection.
func (e *Engine) beginsUnanswered(q leaseQuestion) {
	if l, ok := e.d.Leases.Lease(q.sid); ok && l.Kind == contract.RunnerTUI && q.reason == "tui_prompt" {
		e.setTerminal(q.sid, place{}, true)
	}
}

// goesOnWith keeps why no terminal of sid gets it any more; nil: it is back.
func (e *Engine) goesOnWith(sid string, why error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if why == nil {
		delete(e.handedOver, sid)
		return
	}
	e.handedOver[sid] = why
}

func (e *Engine) hasOther(sid string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.handedOver[sid]
}

// ReleaseLease implements contract.LeaseRequester: an idle terminal gives its lease back.
func (e *Engine) ReleaseLease(ctx context.Context, sid string, epoch int64) error {
	l, ok := e.d.Leases.Lease(sid)
	if !ok || l.Epoch != epoch {
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if e.d.BackgroundOnly {
			e.giveBack(l)
			return
		}
		if s := e.session(sid); s != nil {
			s.release(contract.ContinuationNone, 0, false)
			return
		}
		at := e.placeOf(sid) // the terminal is forgotten before the release
		cont := e.terminalRests(sid, contract.ContinuationNone)
		e.forgetTUI(sid)
		e.releaseBare(l, cont, contract.ContinuationNone, at, 0)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// terminalClosed gives back the terminal lease of sid once the last wrapper that had it open is gone
// and no terminal turn runs: terminals hold no lease while idle (modes.md §5.7), and prompts queued
// next reach only an acp holder (§7), so a lease kept here would hold them back. The session is
// registered first, so the router knows no terminal has it before it grants it again. While a tui
// grant is bringing the session back, that grant handles the closed terminal (onTUIGrant). A lease
// suspended when its terminal closed (offline) is checked again once confirmed (onLeaseChange). It
// gives back each epoch once: a wrapper's close and its claude's SessionEnd hook can both get here.
func (e *Engine) terminalClosed(sid string) {
	if e.d.BackgroundOnly {
		return // its lease goes back when its reply rests, open or not (typed.go)
	}
	l, ok := e.d.Leases.Lease(sid)
	if _, held := e.d.Leases.Held(sid); !ok || !held || l.Kind != contract.RunnerTUI || l.Status != contract.LeaseActive {
		return
	}
	if e.session(sid) != nil || e.wrappers.returning(sid) || e.wrappers.attached(sid) || e.tuiBusy(sid) {
		return
	}
	e.mu.Lock()
	ep, again := e.tuiClosed[sid]
	again = again && ep == l.Epoch
	e.tuiClosed[sid] = l.Epoch
	e.mu.Unlock()
	if again {
		return
	}
	e.registerSession(context.WithoutCancel(e.runCtx()), sid)
	if !e.releaseTUI(l, contract.ContinuationNone, 0) {
		e.mu.Lock()
		delete(e.tuiClosed, sid) // it was opened again, and closes again
		e.mu.Unlock()
	}
}

// TerminalExited gives back the terminal lease of sid at epoch after an unwrapped claude that had the
// session exited while online and no process has it open any more (its SessionEnd hook, D-128), as
// at a wrapped terminal's close: a lease of another epoch, or one a wrapper, an ACP agent, a terminal
// turn or a return still has, stays; a suspended one goes back once confirmed (onLeaseChange). Without sessions of our own
// the lease is back already, and the agent state looks at the session at once: the file is closed, so that a newer
// conversation can take its place.
func (e *Engine) TerminalExited(sid string, epoch int64) {
	if e.d.BackgroundOnly {
		if ag := e.agentOf(sid); ag.State != nil {
			ag.State.OnHead(contract.AgentNamespace(ag.Kind()), 0)
		}
		return
	}
	if l, ok := e.d.Leases.Lease(sid); !ok || l.Epoch != epoch {
		return
	}
	e.terminalClosed(sid)
}

// wrapperWait is how long a tui grant waits for a wrapper to have the session: after a daemon
// restart the wrappers register again within about a second (they retry every second).
const wrapperWait = 5 * time.Second

// readyWait bounds how long a check that needs the router waits for its connection.
const readyWait = 30 * time.Second

// waitReady reports whether the router connection is ready, waiting up to max for it: a welcome is
// handled before its socket is ready (wsclient), and a call sent before fails.
func (e *Engine) waitReady(ctx context.Context, max time.Duration) bool {
	end := e.now().Add(max)
	for e.d.Router.State() != contract.ConnReady {
		if !e.now().Before(end) || e.sleep(ctx, 50*time.Millisecond) != nil {
			return false
		}
	}
	return true
}

// waitWrapper reports whether a wrapper has sid open, waiting up to wrapperWait for one.
func (e *Engine) waitWrapper(ctx context.Context, sid string) bool {
	end := e.now().Add(wrapperWait)
	for !e.wrappers.attached(sid) {
		if !e.now().Before(end) || e.sleep(ctx, 250*time.Millisecond) != nil {
			return false
		}
	}
	return true
}

func (e *Engine) forgetTUI(sid string) {
	e.mu.Lock()
	delete(e.terminals, sid)
	e.mu.Unlock()
}

// tuiBusy reports whether a terminal turn runs: set by a tui_prompt lease request, cleared once
// the transcript shows the turn ended (agents.md §3.4).
func (e *Engine) tuiBusy(sid string) bool {
	e.mu.Lock()
	t := e.terminals[sid]
	busy := t != nil && t.busy
	e.mu.Unlock()
	if !busy || e.turnState(sid) != contract.TurnIdle {
		return busy
	}
	e.mu.Lock()
	if t := e.terminals[sid]; t != nil {
		t.busy = false
	}
	e.mu.Unlock()
	return false
}

// terminalRests is the continuation of a terminal's session in which no turn runs: the cut reply that its terminal was
// started with and has not begun yet, as it was granted, or none.
func (e *Engine) terminalRests(sid string, reason contract.ContinuationReason) contract.Continuation {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t := e.terminals[sid]; t != nil && t.granted != nil {
		return *t.granted
	}
	me := e.deviceID()
	return contract.Continuation{Needed: false, Reason: reason, TurnState: contract.TurnIdle, FromDeviceID: &me}
}

// tuiContinuation cuts a terminal turn for a release (handoff.md §10, §11 rule 10): a wrapped
// TUI is interrupted and given acpCancelWaitMs to end the turn, at most half of a budget; an unwrapped one cannot be
// interrupted and reports turnState unknown.
func (e *Engine) tuiContinuation(sid string, reason contract.ContinuationReason, budget time.Duration) contract.Continuation {
	if !e.tuiBusy(sid) {
		return e.terminalRests(sid, reason)
	}
	me := e.deviceID()
	c := contract.Continuation{Needed: true, Reason: reason, FromDeviceID: &me}
	cutAt := e.now().UnixMilli()
	if e.wrappers.interrupt(sid) == 0 {
		c.TurnState, c.CutAt = contract.TurnUnknown, &cutAt
		return c
	}
	wait := e.d.Timing.AcpCancelWait
	if budget > 0 {
		wait = min(wait, budget/2)
	}
	end := e.now().Add(wait)
	for e.now().Before(end) && e.tuiBusy(sid) {
		if e.sleep(context.WithoutCancel(e.runCtx()), 250*time.Millisecond) != nil {
			break
		}
	}
	c.TurnState, c.CutAt = contract.TurnMidTurn, &cutAt
	return c
}

// releaseTUI releases a terminal lease and tells attached wrappers when the session left or its reply was cut. False: the
// terminal keeps the lease (releaseBare).
func (e *Engine) releaseTUI(l contract.Lease, reason contract.ContinuationReason, budget time.Duration) bool {
	start := e.now()
	cont := e.tuiContinuation(l.SessionID, reason, budget)
	at := e.placeOf(l.SessionID)
	if budget > 0 {
		budget = max(budget-e.now().Sub(start), time.Millisecond) // what the end of the reply took is gone
	}
	if !e.releaseBare(l, cont, reason, at, budget) {
		return false
	}
	e.forgetTUI(l.SessionID)
	e.wrappers.onLeaseLost(l.SessionID, string(reason), cont.Needed)
	return true
}

// waitTUITurn waits until the terminal turn ended; false when the revoke was cancelled or the
// lease changed meanwhile (revoke turn_end).
func (e *Engine) waitTUITurn(l contract.Lease) bool {
	for e.tuiBusy(l.SessionID) {
		if cur, ok := e.d.Leases.Lease(l.SessionID); !ok || cur.Epoch != l.Epoch || cur.Status != contract.LeaseRevoking {
			return false
		}
		if e.sleep(e.runCtx(), time.Second) != nil {
			return false
		}
	}
	cur, ok := e.d.Leases.Lease(l.SessionID)
	return ok && cur.Epoch == l.Epoch && cur.Status == contract.LeaseRevoking
}

// Ask implements contract.PermissionRelay: permission.requested {source: tui_hook} goes out and Ask waits for a viewer's
// answer. While the lease is only suspended it waits on, and a question asked in that time goes out once the router has
// confirmed the lease (modes.md §5.5, D-685). At the real end of the lease it fails with not_lease_holder, and with
// unavailable when this computer goes to sleep or shuts down: the hook then asks for no other lease.
func (e *Engine) Ask(ctx context.Context, sid string, epoch int64, toolCall contract.AcpToolCallUpdate, options []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
	in := &hookInput{id: contract.NewID(contract.IDPrefixPermissionRequest, e.now()), sid: sid, epoch: epoch, toolCallID: toolCallIDOf(toolCall),
		answer: make(chan json.RawMessage, 1), done: make(chan struct{}), sent: make(chan struct{})}
	changed := make(chan struct{}, 1)
	defer e.d.Leases.Watch(func(c contract.LeaseChange) {
		if c.SessionID == sid {
			select {
			case changed <- struct{}{}:
			default:
			}
		}
	})()
	e.mu.Lock()
	e.hookIns[in.id] = in
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.hookIns, in.id)
		e.mu.Unlock()
	}()
	if options == nil {
		options = []contract.AcpPermissionOption{}
	}
	sending, stop := context.WithCancel(ctx)
	defer stop()
	refused := make(chan error, 1)
	for {
		if l, ok := e.d.Leases.Lease(sid); !ok || l.Epoch != epoch || e.d.Leases.Fenced(sid) {
			return e.askEnded(in)
		}
		if cur, ok := e.d.Leases.Held(sid); ok && cur == epoch && e.goesOut(in) {
			go func() {
				defer close(in.sent)
				if err := e.emit(sending, sid, epoch, e.event(contract.PermissionEventKey(in.id), &contract.PermissionRequestedData{RequestID: in.id, ToolCall: toolCall, Options: options, Source: "tui_hook"})); err != nil {
					refused <- err
				}
			}()
		}
		select {
		case ans := <-in.answer:
			return contract.AcpRequestPermissionOutcome(ans), nil
		case <-in.done:
			return nil, context.Canceled
		case <-changed:
		case err := <-refused:
			if ctx.Err() == nil {
				return nil, err
			}
		case <-ctx.Done():
			// No answer reaches the hook any more: its claude ended it (a "no" or Esc in the terminal does) or it waited
			// long enough. An open request would go on asking, and ring (push.md §1).
			by := contract.ResolvedByTerminal
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				by = contract.ResolvedByRunner
			}
			if _, held := e.d.Leases.Held(sid); held {
				_ = e.closeAsk(in, by)
			} else {
				go func() { _ = e.closeAsk(in, by) }() // the router hears of it once it has confirmed the lease
			}
			return nil, ctx.Err()
		}
	}
}

// goesOut reports whether the request of in is to be sent now, once.
func (e *Engine) goesOut(in *hookInput) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, over := e.answered[in.id]; in.out || over {
		return false
	}
	in.out = true
	return true
}

// askEnded is the result of an Ask whose lease ended. The router closes the request with the lease. An answer that this
// device took before counts, and it takes none after.
func (e *Engine) askEnded(in *hookInput) (contract.AcpRequestPermissionOutcome, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.hookIns, in.id)
	select {
	case ans := <-in.answer:
		return contract.AcpRequestPermissionOutcome(ans), nil
	default:
	}
	if !e.awake {
		return nil, contract.NewError(contract.CodeUnavailable, "the computer goes to sleep")
	}
	return nil, contract.NewError(contract.CodeNotLeaseHolder, "the lease ended while the terminal asked")
}

// closeAsk ends the request of in, once: its Ask returns, and the router hears of the end after the question. One that
// never went out needs no end. A viewer's answer that comes now is refused: the terminal may have said the opposite.
func (e *Engine) closeAsk(in *hookInput, by contract.ResolvedBy) error {
	e.mu.Lock()
	_, over := e.answered[in.id]
	if !over {
		e.answered[in.id] = contract.NewError(contract.CodeAlreadyResolved, "the terminal's question is over: "+string(by))
	}
	out := in.out
	e.mu.Unlock()
	in.once.Do(func() { close(in.done) })
	if over || !out {
		return nil
	}
	<-in.sent // a question that is still on its way goes no further once its Ask returned
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.runCtx()), contract.LeaseTtlMs*time.Millisecond)
	defer cancel()
	return e.emit(ctx, in.sid, in.epoch, e.event(contract.PermissionResolvedEventKey(in.id), &contract.PermissionResolvedData{
		RequestID: in.id, Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"cancelled"}`), By: by}))
}

// Resolve implements contract.PermissionRelay: the terminal answered first. It resolves the
// open Ask whose toolCall.toolCallId is toolCallID ("" = every open terminal request of the
// session). The terminal's choice is not known here, so the outcome is reported as cancelled
// with by: terminal (stream.md §8.3).
func (e *Engine) Resolve(sid, toolCallID, by string) error {
	e.mu.Lock()
	var ins []*hookInput
	for _, h := range e.hookIns {
		if _, over := e.answered[h.id]; h.sid == sid && !over && (toolCallID == "" || h.toolCallID == toolCallID) {
			ins = append(ins, h)
		}
	}
	e.mu.Unlock()
	if len(ins) == 0 {
		return contract.NewError(contract.CodeUnknownRequest, "no open terminal permission request")
	}
	if by == "" {
		by = string(contract.ResolvedByTerminal)
	}
	var first error
	for _, in := range ins {
		if err := e.closeAsk(in, contract.ResolvedBy(by)); first == nil {
			first = err
		}
	}
	return first
}

// answerHook delivers a viewer's answer to a waiting terminal permission prompt. What it took reaches the hook.
func (e *Engine) answerHook(sid string, epoch int64, requestID string, answer []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if told, over := e.answered[requestID]; over {
		return told
	}
	in, ok := e.hookIns[requestID]
	if !ok || in.sid != sid || in.epoch != epoch {
		return contract.NewError(contract.CodeUnknownRequest, "no open request "+requestID)
	}
	e.answered[requestID] = nil
	in.answer <- json.RawMessage(answer) // the first and only one: there is room
	return nil
}

// heldMeanwhile is the holderName of a return's stops (agents.md §4.4): "" when this device held the
// session last, so no other device ran it since (after a sleep) and the texts name none;
// nil when another did, so the wrapper names the device of its last lease_lost.
func heldMeanwhile(m *contract.LeaseGrantedMsg, me string) *string {
	if heldLast(m.Session, me) {
		none := ""
		return &none
	}
	return nil
}

// onTUIGrant handles a tui-kind grant (a wrapper is attached here): sync, stop the wrapper's
// stale child, materialize, then restart it with the continuation prompt (handoff.md §10,
// §11 rule 3; agents.md §4.4 CR-5).
func (e *Engine) onTUIGrant(m *contract.LeaseGrantedMsg, lastHolder bool) {
	l := m.Lease
	from := contract.ResumeFrom{}
	if m.ResumeFrom != nil {
		from = *m.ResumeFrom
	}
	e.forgetTUI(l.SessionID)
	e.setTerminal(l.SessionID, place{m.Session.SpaceID, m.Session.Cwd}, false)
	me := e.deviceID()
	granted := contract.Continuation{Needed: false, Reason: contract.ContinuationNone, TurnState: contract.TurnIdle, FromDeviceID: &me}
	if m.Continuation != nil {
		granted = *m.Continuation
	}
	if granted.Needed {
		e.mu.Lock()
		e.terminals[l.SessionID].granted = &granted
		e.mu.Unlock()
	}
	e.wrappers.setReturning(l.SessionID, l.Epoch, true)
	go func() {
		defer func() {
			e.wrappers.setReturning(l.SessionID, l.Epoch, false)
			e.terminalClosed(l.SessionID) // the terminal closed just before its restart
		}()
		ctx := context.WithoutCancel(e.runCtx())
		release := func() {
			e.sendRelease(l.SessionID, l.Epoch, granted, from, e.now(), 0)
			e.d.Leases.Released(l.SessionID, l.Epoch)
			e.forgetTUI(l.SessionID)
		}
		fail := func(err error) {
			if contract.IsCode(err, contract.CodeOpenInTerminal) { // CR-5: see session.acquire
				e.registerSession(ctx, l.SessionID)
			} else {
				e.sessionError(ctx, l.SessionID, l.Epoch, err)
			}
			release()
		}
		// No terminal has the session here: register it so first (the router then grants no tui), then release
		// with the granted continuation (no state was sent in this epoch). Its next grant is acp: this daemon
		// runs it like a session no terminal has open (modes.md §5.7).
		noTerminal := func() {
			e.registerSession(ctx, l.SessionID)
			release()
		}
		if !e.waitWrapper(ctx, l.SessionID) {
			if held, ok := e.d.Leases.Held(l.SessionID); !ok || held != l.Epoch {
				return // released meanwhile (sleep, revoke, shutdown)
			}
			// The terminal is gone, e.g. closed while this laptop was offline: the router could not know it
			// when it granted the return at this laptop's hello, before the registration that says so.
			noTerminal()
			return
		}
		ag := e.agentOf(l.SessionID)
		err := e.syncTo(ctx, ag, from)
		if err == nil {
			err = e.gitWhole(ctx, m.Session.SpaceID, m.Session.Cwd)
		}
		if err != nil {
			fail(err)
			return
		}
		// A restart follows, so the terminal says the session continues there (agents.md §4.4).
		holder := heldMeanwhile(m, me)
		e.wrappers.stopChildren(l.SessionID, "return", holder)
		e.stopAgents(e.agentsOf(l.SessionID, nil)) // one that an earlier epoch left stopping (D-402)
		if ag.State != nil {
			if err := ag.State.PrepareSession(ctx, l.SessionID, l.Epoch, from, lastHolder); err != nil {
				e.wrappers.stale(l.SessionID, holder) // no restart follows after all
				fail(err)
				return
			}
		}
		if !e.wrappers.attached(l.SessionID) {
			noTerminal() // the terminal closed meanwhile
			return
		}
		prompt, err := e.terminalPrompt(ctx, l, granted)
		if err != nil && !e.wrappers.attached(l.SessionID) {
			noTerminal()
			return
		}
		if err != nil {
			e.wrappers.stale(l.SessionID, holder) // what ended the lease meanwhile handed the cut reply on
			return
		}
		if prompt != nil {
			*prompt += e.comingText(m.Session.SpaceID, m.Session.Cwd)
		}
		if !e.confirmed(ctx, l.SessionID, l.Epoch) {
			e.wrappers.stale(l.SessionID, holder) // the lease is gone: no restart follows (D-404)
			return
		}
		e.wrappers.restart(l.SessionID, prompt)
		// A cut reply waits on for the running that the terminal's hook says; only the word done ends it here (handoff.md
		// §11 rule 5).
		state := contract.SessionStateMsg{SessionID: l.SessionID, Epoch: l.Epoch, State: contract.HolderIdle}
		if granted.Needed && prompt == nil {
			state.CutReply = contract.CutReplyDone
		}
		if err := e.d.Events.State(ctx, state); err != nil {
			e.log.Info("session.state not sent", "sessionId", l.SessionID, "code", string(contract.CodeOf(err)))
			return
		}
		if state.CutReply != "" {
			e.mu.Lock()
			if t := e.terminals[l.SessionID]; t != nil && t.granted == &granted {
				t.granted = nil
			}
			e.mu.Unlock()
		}
	}()
}

// terminalPrompt is what the terminal's claude is started with to go on with the cut reply c: nothing when there is none
// or it ended here, its message when the conversation does not have it (handoff.md §11 rule 3), else the Lunafold prompt.
// An error: the lease or the terminal went while the conversation was searched.
func (e *Engine) terminalPrompt(ctx context.Context, l contract.Lease, c contract.Continuation) (*string, error) {
	if !c.Needed {
		return nil, nil
	}
	missing := false
	if c.Prompt != nil {
		from := ""
		if c.TurnID != nil {
			from = *c.TurnID
		}
		found, cut, err := e.findMessage(ctx, l.SessionID, *c.Prompt, from, nil, func() bool {
			cur, ok := e.d.Leases.Lease(l.SessionID)
			return ok && cur.Epoch == l.Epoch && cur.Status != contract.LeaseRevoking && !e.d.Leases.Fenced(l.SessionID) && e.wrappers.attached(l.SessionID)
		})
		if err != nil {
			return nil, err
		}
		if found && !cut {
			return nil, nil
		}
		missing = !found
	}
	text := ""
	if missing {
		text = terminalText(c.Prompt.Content, c.PendingPaths)
	} else {
		text = e.agentOf(l.SessionID).Adapter.ContinuationPrompt(ctx, l.SessionID, c)
	}
	if c.Prompt != nil {
		e.d.Events.SetTurnPrompt(l.SessionID, c.Prompt.PromptID, text)
	}
	return &text, nil
}
