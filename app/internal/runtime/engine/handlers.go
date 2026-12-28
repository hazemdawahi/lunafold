package engine

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func handle[T contract.Message](e *Engine, t string, fn func(ctx context.Context, m T) (any, error)) {
	e.d.Router.Handle(t, func(ctx context.Context, msg contract.Message) (any, error) {
		m, ok := msg.(T)
		if !ok {
			return nil, contract.NewError(contract.CodeInvalidMessage, "unexpected message shape")
		}
		return fn(ctx, m)
	})
}

// RefuseOrder answers an order for a session of our own on a device that runs none (stream.md §5.1). It has to answer: a
// message without a handler is acked, and an ack says that the work was accepted.
func RefuseOrder(context.Context, contract.Message) (any, error) {
	return nil, contract.NewError(contract.CodeNotSupported, "this device runs no sessions of its own")
}

// registerOrders installs the handlers of the orders for sessions. Without sessions of our own each is refused before
// anything here changes, whatever router sends it: also a grant for a terminal, which would stop and start its agent.
func (e *Engine) registerOrders() {
	if e.d.BackgroundOnly {
		for _, t := range []string{contract.TypeLeaseGranted, contract.TypeSessionPrompt, contract.TypeSessionCancel, contract.TypeSessionSetMode,
			contract.TypeSessionPermissionResponse, contract.TypeSessionElicitationResponse, contract.TypeSessionCreate} {
			e.d.Router.Handle(t, RefuseOrder)
		}
		return
	}
	handle(e, contract.TypeLeaseGranted, e.onGranted)
	handle(e, contract.TypeSessionPrompt, e.onPrompt)
	handle(e, contract.TypeSessionCancel, e.onCancel)
	handle(e, contract.TypeSessionSetMode, e.onSetMode)
	handle(e, contract.TypeSessionPermissionResponse, e.onPermissionResponse)
	handle(e, contract.TypeSessionElicitationResponse, e.onElicitationResponse)
	handle(e, contract.TypeSessionCreate, e.onCreate)
}

// register installs the router→device handlers (stream.md §5).
func (e *Engine) register() {
	e.registerOrders()
	handle(e, contract.TypeLeaseRevoke, e.onRevoke)
	handle(e, contract.TypeLeaseRevokeCancel, e.onRevokeCancel)
	handle(e, contract.TypeLeaseLost, e.onLost)
	handle(e, contract.TypeSessionUploadRequest, e.onUploadRequest)
	handle(e, contract.TypeDeviceDrain, e.onDrain)
	handle(e, contract.TypeGuardResolved, func(_ context.Context, m *contract.GuardResolvedMsg) (any, error) {
		if e.d.Syncer != nil {
			e.d.Syncer.OnGuardResolved(*m)
		}
		return nil, nil
	})
	handle(e, contract.TypeLockChanged, func(_ context.Context, m *contract.LockChangedMsg) (any, error) {
		if e.d.Syncer != nil {
			e.d.Syncer.OnLockChanged(*m)
		}
		return nil, nil
	})
	handle(e, contract.TypeSyncHead, func(_ context.Context, m *contract.SyncHeadMsg) (any, error) {
		e.onHead(m.Namespace, m.Seq)
		return nil, nil
	})
}

func (e *Engine) onHead(ns string, seq int64) {
	if e.d.Hints == nil {
		e.deliverHead(ns, seq)
		return
	}
	e.d.Hints.Head(ns, seq, e.isState(ns), e.worksIn(ns), e.deliverHead)
}

// isState reports whether ns is the namespace of an agent's state.
func (e *Engine) isState(ns string) bool {
	_, ok := e.agentOfNamespace(ns)
	return ok
}

// worksIn reports whether a session that reads ns has its lease here or is being created: for the state of an agent any
// session of that agent.
func (e *Engine) worksIn(ns string) bool {
	ag, state := e.agentOfNamespace(ns)
	e.mu.Lock()
	creating := slices.ContainsFunc(slices.Collect(maps.Values(e.creating)), func(c creation) bool {
		return c.space == ns || state && c.agent == ag.Kind()
	})
	var ids []string
	for id, s := range e.sessions {
		if s.spaceID == ns || state && s.ag.Kind() == ag.Kind() {
			ids = append(ids, id)
		}
	}
	e.mu.Unlock()
	return creating || slices.ContainsFunc(ids, func(id string) bool {
		_, held := e.d.Leases.Lease(id)
		return held
	})
}

func (e *Engine) deliverHead(ns string, seq int64) {
	if ag, ok := e.agentOfNamespace(ns); ok {
		if ag.State != nil {
			ag.State.OnHead(ns, seq)
		}
		return
	}
	if e.d.Syncer != nil {
		e.d.Syncer.OnHead(ns, seq)
	}
}

// onGranted is A1: ack at once (before syncing), then acquire in the background. The ack says that this
// device has the lease, so a grant of an epoch it has ended or passed is answered with an error (modes.md
// §5.4, D-404): the router withdraws it, where an ack would leave the session to nobody until it ran out.
func (e *Engine) onGranted(_ context.Context, m *contract.LeaseGrantedMsg) (any, error) {
	l := m.Lease
	e.createMu.Lock() // so releaseAll lists nothing of this grant, or its session, which knows what it was granted
	defer e.createMu.Unlock()
	cur, held := e.d.Leases.Lease(l.SessionID)
	if held && cur.Epoch == l.Epoch {
		return nil, nil // sent again
	}
	lastEpoch, wasLast := e.d.Leases.LastHolder(l.SessionID)
	if own, ok := e.d.Leases.Lease(l.SessionID); ok && own.Epoch < l.Epoch {
		lastEpoch, wasLast = own.Epoch, true // the grant came before the ack of this device's own release
	}
	if !e.d.Leases.Grant(l) {
		return nil, e.endedLease(l.SessionID)
	}
	if !e.takesSessions() {
		// It was on its way while the lid closed: the computer would sleep with the agent at work, which
		// goes on at the wake beside the next holder's (D-185).
		e.d.Leases.Released(l.SessionID, l.Epoch)
		go e.refuseGrant(l, m, nil)
		return nil, nil
	}
	last := heldLast(m.Session, e.deviceID())
	e.settleBy(l.SessionID, l.Epoch, last)
	if !last {
		e.d.Events.SetTurnPrompt(l.SessionID, "", "") // the conversation is another device's by now
	}
	if l.Kind == contract.RunnerTUI {
		e.onTUIGrant(m, wasLast && lastEpoch > 0)
		return nil, nil
	}
	root, ok := e.spaceRoot(m.Session.SpaceID)
	if !ok {
		go e.refuseGrant(l, m, contract.Errorf(contract.CodeSessionNotFound, "space %s is not on this device", m.Session.SpaceID))
		return nil, nil
	}
	if !insideSpace(m.Session.Cwd) {
		go e.refuseGrant(l, m, contract.Errorf(contract.CodeInvalidRequest, "the folder %q is not in its space", m.Session.Cwd))
		return nil, nil
	}
	ag, ok := e.agentToStart(m.Session.Agent)
	if !ok {
		go e.refuseGrant(l, m, contract.Errorf(contract.CodeNotSupported, "agent %q is not available on this device", m.Session.Agent))
		return nil, nil
	}
	s := e.newSession(ag, l.SessionID, l.Epoch, m.Session.SpaceID, m.Session.Cwd, cwdAbs(root, m.Session.Cwd))
	s.lastHolder = wasLast && lastEpoch > 0
	s.moved.Store(!s.lastHolder)
	if m.ResumeFrom != nil {
		s.resumeFrom = *m.ResumeFrom
	}
	s.grantCont = m.Continuation
	s.grantTrust = m.Trust
	if m.Session.AgentModeID != nil {
		s.grantMode = *m.Session.AgentModeID
	}
	if e.covers(ag, m.PickedModeID) { // else it goes on in a mode that needs no yes (ensureMode)
		s.picked, s.modeWanted = m.PickedModeID, m.PickedModeID
	}
	// A mode in which the agent asks first, when the owner waits for it, is set before a reply goes on: the router sends
	// its session.set_mode only after the first state (auth.md §4.4, D-378). Under a pick Plan counts alone: the agent is
	// opened for the pick and stays in Plan, which it leaves by a question (D-376).
	now := cmp.Or(m.Session.WantedAgentModeID, s.grantMode)
	s.planned = s.picked != "" && now == planMode
	if s.planned || slices.Contains(contract.AskFirstAgentModes, m.Session.WantedAgentModeID) {
		s.modeWanted = now
	}
	if old := e.addSession(s); old != nil {
		go old.stopDriving(false)
	}
	e.kickStatus()
	go s.acquire(s.resumeFrom, m.Continuation)
	return nil, nil
}

// endedLease is the answer to a lease of an epoch this device has ended or passed (modes.md §5.4).
func (e *Engine) endedLease(sid string) error {
	cur, _ := e.d.Leases.Lease(sid)
	last, _ := e.d.Leases.LastHolder(sid)
	return contract.NewError(contract.CodeStaleEpoch, "this device has ended that lease").
		WithDetails(map[string]any{"sessionId": sid, "currentEpoch": max(cur.Epoch, last), "holderDeviceId": nil})
}

// refuseGrant releases a grant that this device does not run with what it was granted, and reports err,
// if there is one.
func (e *Engine) refuseGrant(l contract.Lease, m *contract.LeaseGrantedMsg, err error) {
	if err != nil {
		e.sessionError(context.WithoutCancel(e.runCtx()), l.SessionID, l.Epoch, err)
	}
	me := e.deviceID()
	cont := contract.Continuation{Needed: false, Reason: contract.ContinuationNone, TurnState: contract.TurnIdle, FromDeviceID: &me}
	if m.Continuation != nil {
		cont = *m.Continuation
	}
	rf := e.appliedFrom(e.agentOf(l.SessionID), "")
	if m.ResumeFrom != nil {
		rf = *m.ResumeFrom
	}
	e.sendRelease(l.SessionID, l.Epoch, cont, rf, e.now(), 0)
	e.d.Leases.Released(l.SessionID, l.Epoch)
}

func revokeContinuation(r contract.RevokeReason) contract.ContinuationReason {
	switch string(r) {
	case "mode_change":
		return contract.ContinuationModeChange
	case "bring_back":
		return contract.ContinuationBringBack
	case "return_to_laptop":
		return contract.ContinuationReturnToLaptop
	case "resize":
		return contract.ContinuationResize
	case "stop":
		return contract.ContinuationShutdown
	}
	return contract.ContinuationOwner
}

// onRevoke acks at once; now cuts the turn within deadlineMs, turn_end waits for it (§5.6).
func (e *Engine) onRevoke(_ context.Context, m *contract.LeaseRevokeMsg) (any, error) {
	l, held := e.d.Leases.Lease(m.SessionID)
	if !held || l.Epoch != m.Epoch {
		return nil, nil // CR-29: another epoch, no effect
	}
	e.d.Leases.MarkRevoking(l.SessionID, m.Epoch)
	if m.Agent != "" {
		e.goesOnWith(l.SessionID, contract.NewError(contract.CodeLeaseHeld, "another agent goes on with this conversation").WithDetails(map[string]any{"agent": m.Agent}))
	}
	reason := revokeContinuation(m.Reason)
	s := e.session(l.SessionID)
	if s == nil {
		go e.revokeBare(l, m, reason)
		return nil, nil
	}
	if m.When == "now" {
		go s.release(reason, e.revokeBudget(m), true)
		return nil, nil
	}
	s.mu.Lock()
	s.revokeEnd = &reason
	idle := s.restsLocked()
	here := s.phase == phaseReady || s.phase == phaseAcquiring // else it is on its way off already
	s.mu.Unlock()
	if here {
		s.partsAsked(true)
	}
	if idle {
		go s.release(reason, 0, false)
	}
	return nil, nil
}

// revokeBare releases a lease with no ACP session here: a terminal (TUI) lease or one left after
// a restart.
func (e *Engine) revokeBare(l contract.Lease, m *contract.LeaseRevokeMsg, reason contract.ContinuationReason) {
	if l.Kind == contract.RunnerTUI {
		if m.When == "now" {
			e.releaseTUI(l, reason, e.revokeBudget(m))
			return
		}
		if e.waitTUITurn(l) {
			e.releaseTUI(l, reason, 0)
		}
		return
	}
	budget := time.Duration(0)
	if m.When == "now" {
		budget = e.revokeBudget(m)
	}
	me := e.deviceID()
	e.releaseBare(l, contract.Continuation{Needed: false, Reason: reason, TurnState: contract.TurnIdle, FromDeviceID: &me}, reason, place{}, budget)
}

func (e *Engine) revokeBudget(m *contract.LeaseRevokeMsg) time.Duration {
	if m.DeadlineMs != nil && *m.DeadlineMs > 0 {
		return time.Duration(*m.DeadlineMs) * time.Millisecond
	}
	return e.d.Timing.RevokeDeadline
}

func (e *Engine) onRevokeCancel(_ context.Context, m *contract.LeaseRevokeCancelMsg) (any, error) {
	e.d.Leases.ClearRevoking(m.SessionID, m.Epoch)
	e.goesOnWith(m.SessionID, nil)
	s := e.session(m.SessionID)
	if s == nil || s.currentEpoch() != m.Epoch {
		return nil, nil
	}
	s.mu.Lock()
	had := s.revokeEnd != nil && s.phase == phaseReady
	stays := had || s.revokeEnd != nil && s.phase == phaseAcquiring // it starts here all the same
	s.revokeEnd = nil
	idle := s.turn == nil
	s.mu.Unlock()
	if stays {
		s.partsAsked(false)
	}
	if had && idle {
		s.armIdle()
	}
	return nil, nil
}

func (e *Engine) onLost(_ context.Context, m *contract.LeaseLostMsg) (any, error) {
	e.d.Leases.Lost(m.SessionID, m.Epoch)
	return nil, nil
}

// OnConnError handles a router error frame that answers no request of this device. A late
// lease.granted ack gets error stale_epoch {sessionId, currentEpoch, holderDeviceId}: the device
// drops that grant (modes.md §5.4, handoff.md §12).
func (e *Engine) OnConnError(err *contract.Error) {
	if err == nil || err.Code != contract.CodeStaleEpoch {
		return
	}
	sid, _ := err.Details["sessionId"].(string)
	cur, ok := currentEpoch(err)
	if sid == "" || !ok {
		return
	}
	l, held := e.d.Leases.Lease(sid)
	if !held || l.Epoch > cur {
		return
	}
	if holder, _ := err.Details["holderDeviceId"].(string); l.Epoch == cur && holder != "" && holder == e.deviceID() {
		return // the router holds this very lease for this device: the error was about an older grant
	}
	e.log.Warn("grant refused as stale; dropping it", "sessionId", sid, "epoch", l.Epoch, "currentEpoch", cur)
	e.d.Leases.Lost(sid, l.Epoch)
}

// onLeaseChange reacts to lease transitions; onLeaseLoss stopped the session of a loss or a self-fence
// before, so only the terminal's banner, which can wait on the router, is left for them.
func (e *Engine) onLeaseChange(c contract.LeaseChange) {
	switch c.Kind {
	case contract.LeaseChangeGranted:
		e.goesOnWith(c.SessionID, nil)
		e.kickStatus()
	case contract.LeaseChangeLost:
		cut := e.replyCut(c.SessionID)
		e.forgetTUI(c.SessionID)
		e.wrappers.onLeaseLost(c.SessionID, "lease_lost", cut)
		e.kickStatus()
	case contract.LeaseChangeFenced:
		if e.d.Leases.Fenced(c.SessionID) {
			e.wrappers.onLeaseLost(c.SessionID, "self_fence", e.replyCut(c.SessionID))
		}
		e.kickStatus()
	case contract.LeaseChangeResumed:
		// A terminal that closed while its lease was suspended (a network loss without sleep) could not give
		// the lease back then (terminalClosed needs it held): with no terminal left it does so now, as at a
		// close while held. A welcome confirms leases before its socket is ready, so the check waits for
		// that: its registration must reach the router before the release.
		go func() {
			if e.waitReady(e.runCtx(), readyWait) {
				e.terminalClosed(c.SessionID)
			}
		}()
		e.kickStatus()
	default:
		e.kickStatus()
	}
}

// onPrompt acks after session/prompt was written; another epoch is acked with no effect.
func (e *Engine) onPrompt(_ context.Context, m *contract.SessionPromptMsg) (any, error) {
	s := e.session(m.SessionID)
	if s == nil || s.currentEpoch() != m.Epoch {
		if l, ok := e.d.Leases.Lease(m.SessionID); ok && l.Epoch == m.Epoch && l.Kind == contract.RunnerTUI {
			return nil, contract.NewError(contract.CodeOpenInTerminal, "the session is open in a terminal")
		}
		return nil, nil
	}
	s.endPick() // no prompt starts under a pick that this device takes no more: a laptop's own list is read again here
	source := "viewer"
	d, err := s.deliver(m.Prompt, source)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (e *Engine) onCancel(_ context.Context, m *contract.SessionCancelMsg) (any, error) {
	if s := e.session(m.SessionID); s != nil && s.currentEpoch() == m.Epoch {
		if !s.runsAnother(m.TurnID) {
			s.cancelTurn()
		}
		return nil, nil
	}
	if l, ok := e.d.Leases.Lease(m.SessionID); ok && l.Epoch == m.Epoch && l.Kind == contract.RunnerTUI && !e.terminalRunsAnother(m.SessionID, m.TurnID) {
		e.wrappers.interrupt(m.SessionID)
	}
	return nil, nil
}

// runsAnother reports whether another reply than turnID ("": any is meant) runs: a Stop that comes late ends nothing (D-684).
func (s *session) runsAnother(turnID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return turnID != "" && s.turn != nil && s.turn.id != turnID
}

// terminalRunsAnother is runsAnother for the terminal of sid. Its Esc would also reach a terminal that rests, so a reply that
// ended there is another one too.
func (e *Engine) terminalRunsAnother(sid, turnID string) bool {
	if turnID == "" || e.d.TerminalTurn == nil {
		return false
	}
	runs, known := e.d.TerminalTurn(sid)
	return known && runs != turnID
}

// answer gives a viewer's answer to the question it is for, once. An error: it did not count, and the router takes it back
// (stream.md §10 item 6).
func (e *Engine) answer(sid string, epoch int64, requestID string, answer []byte) (any, error) {
	e.mu.Lock()
	told, over := e.answered[requestID]
	e.mu.Unlock()
	if over {
		return nil, told // idempotent on requestId
	}
	e.d.Leases.CheckDeadlines() // of a computer that stood still for a while, nothing has fenced the lease yet
	if e.d.Leases.Fenced(sid) {
		return nil, contract.NewError(contract.CodeUnknownRequest, "the lease ran out before the answer to "+requestID)
	}
	if s := e.session(sid); s != nil && s.currentEpoch() == epoch {
		ok, err := s.answerInput(requestID, answer)
		if err != nil {
			return nil, err
		}
		if ok {
			e.mu.Lock()
			e.answered[requestID] = nil
			e.mu.Unlock()
			return nil, nil
		}
	}
	return nil, e.answerHook(sid, epoch, requestID, answer)
}

func (e *Engine) onPermissionResponse(_ context.Context, m *contract.SessionPermissionResponseMsg) (any, error) {
	return e.answer(m.SessionID, m.Epoch, m.RequestID, m.Outcome)
}

func (e *Engine) onElicitationResponse(_ context.Context, m *contract.SessionElicitationResponseMsg) (any, error) {
	return e.answer(m.SessionID, m.Epoch, m.RequestID, m.Response)
}

func (e *Engine) onUploadRequest(ctx context.Context, m *contract.SessionUploadRequestMsg) (any, error) {
	ag := e.agentOf(m.SessionID)
	if ag.State == nil {
		return nil, contract.NewError(contract.CodeNotSupported, "no agent state sync")
	}
	if m.Scope != "resume" && m.Scope != "full" {
		return nil, contract.NewError(contract.CodeInvalidMessage, "scope must be resume or full")
	}
	if ag.Adapter != nil {
		// An ack would let the router wait for a conversation that this device does not have (modes.md §4, D-605).
		if _, err := ag.Adapter.Locate(ctx, m.SessionID); contract.IsCode(err, contract.CodeNotFound) {
			return nil, contract.NewError(contract.CodeSessionNotFound, "this device has no conversation of the session")
		}
	}
	go func() {
		ctx := context.WithoutCancel(e.runCtx())
		err := ag.State.Upload(ctx, m.SessionID, m.Scope)
		if err == nil {
			at := e.placeOf(m.SessionID)
			if e.behind(at) {
				// The project can take longer than the router waits for a conversation. It waits on once it hears that a part
				// is only here (modes.md §4).
				e.registerAgain(ctx, m.SessionID, false)
			}
			if err = e.sendFolder(ctx, at); err != nil && !contract.IsNoRoom(err) {
				e.log.Warn("the session's folder did not go up", "sessionId", m.SessionID, "code", string(contract.CodeOf(err)))
				err = nil // a device that then lacks files says so itself
			}
		}
		if refused := cannotMove(contract.ContinuationOwner, err); refused != nil {
			epoch, _ := e.d.Leases.LastHolder(m.SessionID) // 0: this device registered it, and nobody ran it
			e.sessionError(ctx, m.SessionID, epoch, refused)
		} else if err != nil {
			e.log.Warn("upload request failed", "sessionId", m.SessionID, "code", string(contract.CodeOf(err)))
			return
		}
		// The registration is the answer to the request (stream.md §5), so it goes out also when it says what the last one did.
		e.mu.Lock()
		delete(e.regSent, m.SessionID)
		e.regForgot++
		e.mu.Unlock()
		e.kickRegistrations()
	}()
	return nil, nil
}

// onDrain finishes turns (until half the deadline), then releases every lease (machine.md).
func (e *Engine) onDrain(_ context.Context, m *contract.DeviceDrainMsg) (any, error) {
	e.mu.Lock()
	if e.draining {
		e.mu.Unlock()
		return nil, nil
	}
	e.draining = true
	e.mu.Unlock()
	reason := contract.ContinuationShutdown
	if m.Reason == "resize" {
		reason = contract.ContinuationResize
	}
	deadline := time.Duration(m.DeadlineMs) * time.Millisecond
	if deadline <= 0 {
		deadline = e.d.Timing.RevokeDeadline
	}
	go func() {
		defer func() {
			e.mu.Lock()
			e.draining = false
			e.mu.Unlock()
		}()
		e.waitTurns(deadline / 2)
		e.releaseAll(reason, deadline/2)
	}()
	return nil, nil
}

// waitTurns waits until no turn runs or d passed.
func (e *Engine) waitTurns(d time.Duration) {
	end := e.now().Add(d)
	for e.now().Before(end) {
		busy := false
		e.mu.Lock()
		for _, s := range e.sessions {
			s.mu.Lock()
			if s.turn != nil {
				busy = true
			}
			s.mu.Unlock()
		}
		e.mu.Unlock()
		if !busy {
			return
		}
		if e.sleep(e.runCtx(), 200*time.Millisecond) != nil {
			return
		}
	}
}

// deviceWord names this device in what the owner reads: "laptop" or "server".
func (e *Engine) deviceWord() string {
	if e.d.Role == contract.DeviceMachine {
		return "server"
	}
	return "laptop"
}
