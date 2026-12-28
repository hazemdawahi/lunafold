package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// spaceRoot returns the local root of spaceID.
func (e *Engine) spaceRoot(spaceID string) (string, bool) {
	for _, sp := range e.spaces() {
		if sp.SpaceID == spaceID {
			return sp.Path, true
		}
	}
	return "", false
}

// ---- acquire (handoff.md §2.2) ----

// acquire runs A2–A6 for a grant already acked (A1).
func (s *session) acquire(from contract.ResumeFrom, cont *contract.Continuation) {
	ctx := s.ctx
	e := s.e
	me := e.deviceID()
	granted := contract.Continuation{Needed: false, Reason: contract.ContinuationNone, TurnState: contract.TurnIdle, FromDeviceID: &me}
	if cont != nil {
		granted = *cont
	}
	fail := func(err error) {
		s.mu.Lock()
		epoch, acquiring := s.epoch, s.phase == phaseAcquiring
		s.mu.Unlock()
		if ctx.Err() != nil || !acquiring || contract.IsCode(err, contract.CodeNotLeaseHolder) {
			return // released, lost or fenced meanwhile
		}
		e.log.Warn("acquire failed", "sessionId", s.id, "code", string(contract.CodeOf(err)))
		if contract.IsCode(err, contract.CodeOpenInTerminal) {
			// CR-5 (agents.md §4.4): an unwrapped terminal has the session open here. Register it as
			// attached first, then release with the granted continuation and no session.error: the
			// router pauses it (open_in_stale_terminal, modes.md §3.2).
			e.registerSession(ctx, s.id)
			s.releaseWithFrom(granted, &from)
			return
		}
		e.startFailed(ctx, s.id, epoch, err)
		// A holder that never reported state releases with what it was granted (modes.md §5.2 item 8).
		s.releaseWithFrom(granted, &from)
	}
	if e.d.SpaceCheck != nil && s.spaceID != "" {
		if err := e.d.SpaceCheck(s.spaceID); err != nil {
			fail(err)
			return
		}
	}
	if err := e.syncTo(ctx, s.ag, from); err != nil {
		fail(err)
		return
	}
	e.catchUp(ctx, s.ag, s.spaceID, nil)
	if err := e.gitWhole(ctx, s.spaceID, s.cwdRel); err != nil {
		fail(err)
		return
	}
	// One local writer (CR-5): a wrapped terminal with the session open ends its child first, and an agent
	// that an earlier epoch left stopping here is gone before the session's files are touched (D-402).
	e.wrappers.stopChildren(s.id, "kind_switch", nil)
	if e.session(s.id) != s {
		return // a newer grant took over
	}
	e.stopAgents(e.agentsOf(s.id, nil))
	s.mu.Lock()
	epoch, last := s.epoch, s.lastHolder
	s.mu.Unlock()
	if s.ag.State != nil {
		if err := s.ag.State.PrepareSession(ctx, s.id, epoch, from, last); err != nil {
			fail(err)
			return
		}
	}
	if err := s.partsArrive(ctx, &granted); err != nil {
		fail(err)
		return
	}
	if err := e.prepare(ctx, s.ag, s.spaceID, s.cwdRel); err != nil {
		fail(err)
		return
	}
	// D-348: when no cut reply goes on, the agent starts on the folder's files as they are now, as a new session's does: what
	// nobody trusted waits for the owner. So does a reply that was cut for another agent and not for a move (agent_restarted:
	// the owner's pick at a question, above all): nothing ran those files yet. One look comes before any agent, and one when
	// the agent has read the files, for a file that came in between.
	trusted := func() bool {
		if granted.Needed && granted.Reason != contract.ContinuationAgentRestarted {
			return true
		}
		ft, err := s.folderTrust(ctx)
		if err == nil && e.trustStarts(ft, s.grantTrust) {
			return true
		}
		s.dropAgent()
		if err == nil {
			err = s.waitForTrust(ctx, ft)
		}
		if err != nil {
			fail(err)
			return false
		}
		s.releaseWithFrom(granted, &from)
		return false
	}
	if !trusted() {
		return
	}
	if granted.Needed && s.ready(ctx, fmt.Sprintf("e%d", epoch), granted.PendingPaths, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.phase != phaseAcquiring || s.stopped || s.leavesLocked() != nil
	}, nil) {
		s.mu.Lock()
		leaves := s.phase == phaseAcquiring
		if s.stopped {
			granted = contract.Continuation{Reason: contract.ContinuationNone, TurnState: contract.TurnIdle, FromDeviceID: &me}
		}
		s.mu.Unlock()
		if leaves { // else what ended the lease ends the session
			s.releaseWithFrom(granted, &from)
		}
		return
	}
	if err := s.findHanding(ctx); err != nil {
		fail(err)
		return
	}
	if _, err := s.resumeAgent(ctx); err != nil {
		fail(err)
		return
	}
	if !trusted() {
		return
	}
	s.mu.Lock()
	ready := s.phase == phaseAcquiring
	if ready {
		s.phase = phaseReady
	}
	leaves := s.leavesLocked() != nil
	s.mu.Unlock()
	if !ready {
		return
	}
	s.takesWork()
	if leaves {
		// While acquiring, lease.revoke {turn_end} arrived, or the owner's yes ended, for which the agent is open: hand the
		// granted continuation on.
		s.releaseWithFrom(granted, &from)
		return
	}
	go s.noteMissing(ctx)
	if granted.Needed {
		// Beside the start, not before it: reading the folder never delays a reply that moves.
		go s.noteTrust(ctx)
	}
	s.continueAfter(granted)
}

// syncTo is A2 for a session of ag: pull until its agent namespace and every space reached from, failing with
// sync_timeout after handoffSyncStallMs without progress.
func (e *Engine) syncTo(ctx context.Context, ag Agent, from contract.ResumeFrom) error {
	stall := e.d.Timing.HandoffSyncStall
	if ag.State != nil && from.AgentSeq > 0 {
		last, lastProgress := int64(-1), e.now()
		for {
			seq, err := ag.State.Apply(ctx)
			if err != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			if seq >= from.AgentSeq {
				break
			}
			if seq > last {
				last, lastProgress = seq, e.now()
			} else if e.now().Sub(lastProgress) >= stall {
				return contract.Errorf(contract.CodeSyncTimeout, "agent state stuck at %d, need %d", last, from.AgentSeq)
			}
			if err := e.sleep(ctx, time.Second); err != nil {
				return err
			}
		}
	}
	for ns, seq := range from.SpaceSeqs {
		if err := e.waitSpace(ctx, ns, seq, stall); err != nil {
			return err
		}
	}
	return nil
}

// gitWhole is the part of A2 for big files: it waits for those without which git is not whole in the project of cwd, and for no
// other.
func (e *Engine) gitWhole(ctx context.Context, spaceID, cwd string) error {
	if e.d.BigFiles == nil || spaceID == "" {
		return nil
	}
	return e.d.BigFiles.Needed(ctx, spaceID, cwd)
}

// comingText is the sentence that names the big files which are on their way to the project of cwd (handoff.md §11 rule 8).
func (e *Engine) comingText(spaceID, cwd string) string {
	if e.d.BigFiles == nil || spaceID == "" {
		return ""
	}
	return contract.ComingFilesText(e.d.BigFiles.Coming(spaceID, cwd))
}

// catchUp lets go what the gate holds back of the space ns and of the state of ag, and waits until both are as new as the
// router said last: a session never starts on what waits (stream.md §7.6). It fails nothing: after handoffSyncStallMs the
// session starts with what is there. Where whole says so by then, only a wait without any progress ends at that time.
func (e *Engine) catchUp(ctx context.Context, ag Agent, ns string, whole func() bool) {
	if e.d.Hints == nil {
		return
	}
	newest := contract.ResumeFrom{AgentSeq: e.d.Hints.Release(ag.namespace()), SpaceSeqs: map[string]int64{ns: e.d.Hints.Release(ns)}}
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		if e.sleep(wait, e.d.Timing.HandoffSyncStall) == nil && (whole == nil || !whole()) {
			cancel()
		}
	}()
	if err := e.syncTo(wait, ag, newest); err != nil && ctx.Err() == nil {
		e.log.Warn("a session starts before the newest files are here", "spaceId", ns, "code", string(contract.CodeOf(err)))
	}
}

// waitSpace waits until ns reached seq. Progress is a newer applied seq or a changed download
// byte count (a large blob moves no seq for a long time); a full disk fails at once.
func (e *Engine) waitSpace(ctx context.Context, ns string, seq int64, stall time.Duration) error {
	if e.d.Syncer == nil || seq <= 0 {
		return nil
	}
	last, lastBytes, lastProgress := e.d.Syncer.AppliedSeq(ns), e.d.Syncer.DownloadedBytes(ns), e.now()
	for {
		if last >= seq {
			return nil
		}
		wctx, cancel := e.withTimeout(ctx, time.Second)
		err := e.d.Syncer.WaitApplied(wctx, ns, seq)
		cancel()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if contract.IsRouterFull(err) { // it holds back what goes up, not what comes down (D-811)
			if err := e.sleep(ctx, time.Second); err != nil {
				return err
			}
		} else if contract.IsCode(err, contract.CodeInsufficientStorage) {
			return SpaceTooLarge(ns)
		}
		// A1 may decide only now (its first listing) that the space is too large to materialize.
		if e.d.SpaceCheck != nil {
			if err := e.d.SpaceCheck(ns); err != nil {
				return err
			}
		}
		cur, bytes := e.d.Syncer.AppliedSeq(ns), e.d.Syncer.DownloadedBytes(ns)
		if cur > last || bytes != lastBytes {
			last, lastBytes, lastProgress = max(cur, last), bytes, e.now()
		} else if e.now().Sub(lastProgress) >= stall {
			return contract.Errorf(contract.CodeSyncTimeout, "space %s stuck at %d, need %d", ns, last, seq)
		}
	}
}

// SpaceTooLarge is the session.error of a space the machine cannot hold (modes.md §3.2
// space_too_large): the router pauses the session instead of retrying it.
func SpaceTooLarge(spaceID string) *contract.Error {
	return contract.NewError(contract.CodeInsufficientStorage, "the space is larger than machineSpaceMaxPercent of the machine volume").
		WithDetails(map[string]any{"limitName": "machineSpaceMaxPercent", "spaceId": spaceID})
}

// movesOn reports whether a release for reason gives the session to another device.
func movesOn(reason contract.ContinuationReason) bool {
	switch reason {
	case contract.ContinuationOwner, contract.ContinuationBringBack, contract.ContinuationReturnToLaptop, contract.ContinuationModeChange:
		return true
	}
	return false
}

// flushFor marks the flush of a release: a session that goes to another device takes its project along, also one that
// waits for room, and any other release sends nothing that waits (state.md §2.5).
func flushFor(ctx context.Context, reason contract.ContinuationReason, folder string) context.Context {
	if movesOn(reason) {
		return contract.WithFlushFolder(ctx, folder)
	}
	return contract.WithFlushChanges(ctx)
}

// cannotMove is the session.error of a release that gives the session to another device while the router has no room for
// what that one needs, or no more of its free day (D-811); nil for any other release. The session then goes on nowhere
// but here, where all of it is, and not half saved elsewhere.
func cannotMove(reason contract.ContinuationReason, flushes ...error) error {
	if !movesOn(reason) {
		return nil
	}
	for _, err := range flushes {
		why := "the hub is full"
		if contract.IsCode(err, contract.CodePlatformQuotaExceeded) {
			why = "the hub's free day is used up"
		} else if !contract.IsRouterFull(err) {
			continue
		}
		ce := asContractError(err)
		return contract.NewError(ce.Code, why+": the session cannot move now, and all of it is still where it ran").WithDetails(ce.Details)
	}
	return nil
}

// tellOnlyHere says before the release of a session what its flushes did not bring up: why it cannot move now
// (cannotMove), and in a new registration that a part of it is only here, or the next device would go on without it
// (stream.md §7.5). The flushes can have used all of their time, until end, so it has half of what is left for the release,
// until over.
func (e *Engine) tellOnlyHere(ctx context.Context, end, over time.Time, sid string, epoch int64, reason contract.ContinuationReason, flushes ...error) {
	if !end.IsZero() {
		end = end.Add(over.Sub(end) / 2)
	}
	ctx, cancel := e.withDeadline(ctx, end)
	defer cancel()
	if err := cannotMove(reason, flushes...); err != nil {
		e.sessionError(ctx, sid, epoch, err)
	}
	e.registerAgain(ctx, sid, false)
}

// ---- release (handoff.md §2.1) ----

// release cuts the running turn when cut is set; budget 0 means no budget.
func (s *session) release(reason contract.ContinuationReason, budget time.Duration, cut bool) {
	me := s.e.deviceID()
	c := contract.Continuation{Needed: false, Reason: reason, TurnState: contract.TurnIdle, FromDeviceID: &me}
	s.releaseWith(c, budget, cut)
}

// releaseWith runs R1–R6 once per epoch. base is the continuation when no turn is cut.
func (s *session) releaseWith(base contract.Continuation, budget time.Duration, cut bool) {
	s.relOnce.Do(func() { s.doRelease(base, budget, cut, nil) })
	<-s.done
}

// releaseWithFrom releases a session that never reached session.state, with the granted
// resumeFrom (modes.md §5.2 item 8).
func (s *session) releaseWithFrom(c contract.Continuation, from *contract.ResumeFrom) {
	s.relOnce.Do(func() { s.doRelease(c, 0, false, from) })
	<-s.done
}

func (s *session) doRelease(base contract.Continuation, budget time.Duration, cut bool, fixedFrom *contract.ResumeFrom) {
	e := s.e
	start := e.now()
	// R1: stop taking work.
	s.mu.Lock()
	switch s.phase {
	case phaseDone:
		s.mu.Unlock()
		return
	case phaseFenced:
		s.mu.Unlock()
		s.doReleaseFenced()
		return
	}
	wasAcquiring := s.phase == phaseAcquiring
	s.phase = phaseReleasing
	s.stopIdleLocked()
	t, ap := s.turn, s.agent
	inputs := s.openInputsLocked()
	epoch, spaceID, folder := s.epoch, s.spaceID, s.cwdRel
	touched := append([]string(nil), s.touched...)
	granted, grantedFrom, crashed := s.handsOnLocked(), s.resumeFrom, s.crashCont
	cutTurn, cutAt := t != nil && cut, start.UnixMilli()
	if cutTurn {
		t.cut.Store(true)
	}
	s.mu.Unlock()
	// A turn that is cut while its turn.started is on its way says only at its end whether the router knows of it. One that
	// nobody heard of is none to go on with: the router still has its message in the queue. Nor is one that the owner stopped,
	// or one of an agent whose conversation moves between replies alone (simple).
	begun := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return cutTurn && t.begun
	}
	stopped := cutTurn && (t.stopped() || s.ag.simple())
	neverReady := wasAcquiring && ap == nil && len(e.agentsOf(s.id, s)) == 0 // an agent starts only after PrepareSession
	s.takesWork()                                                            // a question waiting for the start ends
	me := e.deviceID()
	cont := base
	waits := granted != nil
	if waits {
		// The continuation was never consumed (modes.md §5.2 item 8): hand it on unchanged.
		cont = *granted
	} else if crashed != nil {
		cont = *crashed // the reply was about to go on here, under a new agent
		if base.Reason != contract.ContinuationNone {
			cont.Reason = base.Reason
		}
	}
	if wasAcquiring && fixedFrom == nil {
		fixedFrom = &grantedFrom
	}
	if cont.FromDeviceID == nil {
		cont.FromDeviceID = &me
	}
	bg := context.WithoutCancel(s.ctx)
	var flushDeadline time.Time
	margin := e.d.Timing.margin(budget)
	short := budget > 0 && margin < e.d.Timing.R6Margin // half of the budget: Windows gives no more
	if short {
		margin /= 2 // the agent is killed at half, and what it said until then needs time after that
	}
	if budget > 0 {
		flushDeadline = start.Add(budget - margin)
	}
	kill := func() {
		for _, ap := range e.agentsOf(s.id, s) {
			ap.stopping.Store(true)
			_ = ap.proc.Kill()
		}
	}
	withDeadline := func(at time.Time) (context.Context, context.CancelFunc) { return e.withDeadline(bg, at) }
	// R2 + R3, in parallel with the space part of R4.
	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		if cutTurn {
			if ap != nil && !s.waits(t) {
				s.cancelAgent(ap, t)
			}
			s.waitTurn(t, inputs, ap, e.d.Timing.AcpCancelWait)
			if ap != nil {
				s.leaveWords(t, ap)
			}
		}
		if begun() {
			end := contract.TurnEndHandoff
			if stopped {
				end = contract.TurnEndCancelled
			}
			ctx, cancel := withDeadline(flushDeadline)
			_ = e.emit(ctx, s.id, epoch, e.event(contract.TurnEndEventKey(t.id), &contract.TurnEndedData{TurnID: t.id, StopReason: end}))
			cancel()
		}
		e.stopAgents(e.agentsOf(s.id, s)) // also one that is just being started, or stopped
		s.mu.Lock()
		if s.agent == ap {
			s.agent = nil
		}
		s.mu.Unlock()
		s.partsGone(flushDeadline)
	}()
	flushes := e.flushSpace(flushFor(bg, base.Reason, folder), flushDeadline, s.id, epoch, spaceID, touched, stopDone)
	valuesSent := e.sendValues(flushDeadline)
	if budget > 0 {
		half := e.d.Clock.NewTimer(budget / 2)
		select {
		case <-stopDone:
		case <-half.C():
			e.log.Warn("agent stop exceeded half the release budget", "sessionId", s.id)
			if short {
				kill()
				e.waitUntil(stopDone, start.Add(budget*5/8)) // the conversation goes up as the agent left it
			}
		}
		half.Stop()
	} else {
		<-stopDone
	}
	goesOn := false // cont is the reply that this release cut
	switch {
	case !begun():
	case !stopped:
		goesOn = true
		ts := contract.TurnMidTurn
		if len(inputs) > 0 {
			ts = contract.TurnAwaitingPermission
		}
		tid := t.id
		cont = contract.Continuation{Needed: true, Reason: base.Reason, TurnState: ts, TurnID: &tid, CutAt: &cutAt, FromDeviceID: &me}
	case waits: // the message behind the reply that the owner stopped goes no more either: in so many words (modes.md §5.2 item 8)
		cont = contract.Continuation{Needed: false, Reason: contract.ContinuationNone, TurnState: contract.TurnIdle, FromDeviceID: &me}
	}
	// R4 (2)+(3): resume set, transcript tail and its canonical events. Not of a session that never got ready here: no
	// agent of this lease ran, so the copy here has nothing new and can be an old one (§2.1 R5).
	var flush contract.FlushResult
	var flushErr error
	if s.ag.State != nil && !neverReady {
		ctx, cancel := withDeadline(flushDeadline)
		flush, flushErr = s.ag.State.FlushSession(ctx, s.id, epoch)
		if flushErr == nil {
			s.flushed()
			// The flush uploaded the resume set. The router learns the new stateSync before the
			// release: a session it still holds as metadata would otherwise wait for an upload
			// request this device, going to sleep, may never answer (modes.md §4).
			e.registerSession(ctx, s.id)
		}
		cancel()
		if flushErr != nil {
			e.log.Warn("session flush failed", "sessionId", s.id, "code", string(contract.CodeOf(flushErr)))
		}
	}
	s.partsLeave(flushDeadline, goesOn, &cont)
	space := e.flushedSpace(flushes, flushDeadline)
	<-valuesSent
	// R5.
	rf := contract.ResumeFrom{AgentSeq: flush.AgentSeq, SpaceSeqs: map[string]int64{}, Transcript: flush.Transcript}
	if flushErr != nil || flush.AgentSeq == 0 {
		rf.AgentSeq = agentApplied(s.ag)
	}
	e.nameSpace(&rf, &cont, spaceID, space, touched)
	refused := []error{flushErr, space.err}
	if fixedFrom != nil {
		rf, refused = *fixedFrom, nil // it never got ready here, so nothing of it is only here
	}
	e.tellOnlyHere(bg, flushDeadline, start.Add(budget), s.id, epoch, base.Reason, refused...)
	// R6: send until acked or the budget ends, whatever the release is for only once R2 and R3 ended: a
	// release sent while the agent still runs lets the next holder start beside it (D-185, D-402). A budget
	// shorter than the agent's whole stop (logind's 4.5 s) ends that stop at the flush deadline with
	// SIGKILL: a computer that sleeps when the budget ends would freeze the agent mid-stop, to run on after
	// the wake beside the next holder. When the budget still ends first, nothing is sent and the lease runs
	// out at the router (handoff.md §2.1).
	if budget > 0 && budget < e.agentStopMax() && !e.waitUntil(stopDone, flushDeadline) {
		e.log.Warn("the release budget ends before the agent's stop can; killing it now", "sessionId", s.id)
		kill()
	}
	if budget > 0 && !e.waitUntil(stopDone, start.Add(budget)) {
		e.log.Warn("the agent was still stopping when the release budget ended; no lease.release sent", "sessionId", s.id)
	} else {
		e.sendRelease(s.id, epoch, cont, rf, start, budget)
	}
	e.d.Leases.Released(s.id, epoch)
	s.finish()
}

// spaceFlush is what the flushes of a release brought up of its folder.
type spaceFlush struct {
	seq      int64 // of the last one that worked, 0 when it named none
	worked   bool  // one worked
	complete bool  // the last one did
	err      error // why the last one that ended did not
}

// flushSpace is R4 (1): a flush of the folder, the paths touched by the cut turn first (CR-7), and once gone is closed a
// short one of what changed since: what a program wrote while its agent stopped (D-608). A nil gone: the first one is all.
// The channel gets the result of each and is closed after the last; before that the router confirms the lease, since a
// device that stalled past its revoke deadline reads the revoke late: its edits are no holder's commits then but
// Syncer.OnLeaseLost's conflict copies (state.md §8.2). Which projects that wait go along says ctx (flushFor), to both.
func (e *Engine) flushSpace(ctx context.Context, end time.Time, sid string, epoch int64, spaceID string, touched []string, gone <-chan struct{}) <-chan spaceFlush {
	out := make(chan spaceFlush, 2)
	if e.d.Syncer == nil || spaceID == "" {
		out <- spaceFlush{complete: true}
		close(out)
		return out
	}
	go func() {
		defer close(out)
		ctx, cancel := e.withDeadline(ctx, end)
		defer cancel()
		flush := func(run func() (int64, error)) bool {
			var f spaceFlush
			err := error(contract.NewError(contract.CodeNotLeaseHolder, "the lease is not confirmed"))
			if e.d.Leases.Confirm(ctx, sid, epoch) {
				f.seq, err = run()
			}
			if f.complete, f.err = err == nil, err; err != nil {
				f.seq = 0
				e.log.Warn("space flush failed", "sessionId", sid, "spaceId", spaceID, "code", string(contract.CodeOf(err)))
			}
			f.worked = f.complete
			out <- f
			return f.worked
		}
		whole := func() (int64, error) { return e.d.Syncer.Flush(ctx, spaceID, touched...) }
		worked := flush(whole)
		if gone == nil {
			return
		}
		select {
		case <-gone:
		case <-ctx.Done():
			out <- spaceFlush{} // nobody looked at what came after the first one
			return
		}
		if worked {
			flush(func() (int64, error) { return e.d.Syncer.FlushRest(ctx, spaceID) })
		} else {
			flush(whole)
		}
	}()
	return out
}

// flushedSpace waits for flushes, until end when it is set, and adds them up.
func (e *Engine) flushedSpace(flushes <-chan spaceFlush, end time.Time) (all spaceFlush) {
	add := func(f spaceFlush) {
		all.complete, all.worked = f.complete, all.worked || f.worked
		if f.complete || f.err != nil {
			all.err = f.err
		}
		if f.seq > 0 {
			all.seq = f.seq
		}
	}
	var late <-chan time.Time
	if !end.IsZero() {
		timer := e.d.Clock.NewTimer(max(end.Sub(e.now()), 0))
		defer timer.Stop()
		late = timer.C()
	}
	for {
		select {
		case f, more := <-flushes:
			if !more {
				return all
			}
			add(f)
		case <-late:
			for { // what is there already
				select {
				case f, more := <-flushes:
					if !more {
						return all
					}
					add(f)
				default:
					all.complete = false
					return all
				}
			}
		}
	}
}

// nameSpace says in a release what its flushes brought up of the folder: the seq in rf, and in cont the touched paths when
// none worked, and what is still only here (nameUnsent).
func (e *Engine) nameSpace(rf *contract.ResumeFrom, cont *contract.Continuation, spaceID string, space spaceFlush, touched []string) {
	if spaceID == "" || e.d.Syncer == nil {
		return
	}
	if rf.SpaceSeqs[spaceID] = space.seq; space.seq == 0 {
		rf.SpaceSeqs[spaceID] = e.d.Syncer.AppliedSeq(spaceID)
	}
	if !space.worked {
		cont.PendingPaths = append(slices.Clone(cont.PendingPaths), touched...)
	}
	e.nameUnsent(cont, spaceID, space.complete)
}

// nameUnsent names in cont what of the folder is nowhere but here (handoff.md §2.1 R4), also in a release that sends no
// files: conflict copies and paths behind a lock in any case, and what was not sent, which makes the space incomplete, as
// a flush that did not end does. A continuation that is handed on keeps the paths it came with.
func (e *Engine) nameUnsent(cont *contract.Continuation, spaceID string, complete bool) {
	if spaceID == "" || e.d.Syncer == nil {
		return
	}
	if !complete || len(e.d.Syncer.UnsentPaths(spaceID)) > 0 {
		incomplete := false
		cont.SpaceComplete = &incomplete
	}
	cont.PendingPaths = pendingPathsOf(append(slices.Clone(cont.PendingPaths), e.d.Syncer.PendingPaths(spaceID)...))
}

// agentStopMax is the longest R2 and R3 take: the cancel, the exit, then SIGKILL after the kill
// grace (handoff.md §2.1).
func (e *Engine) agentStopMax() time.Duration {
	t := e.d.Timing
	return t.AcpCancelWait + t.AgentExitWait + t.KillGrace
}

// private reports whether a session works in a folder that is kept on one computer, or worked in one (keep-here.md §2).
func (e *Engine) private(sid string) bool {
	e.mu.Lock()
	var at place
	if t := e.terminals[sid]; t != nil {
		at = t.at
	}
	s := e.sessions[sid]
	e.mu.Unlock()
	if at == (place{}) && s != nil {
		s.mu.Lock()
		at = place{s.spaceID, s.cwdRel}
		s.mu.Unlock()
	}
	return slices.ContainsFunc(e.spaces(), func(sp contract.LocalSpace) bool {
		return sp.Kept != nil && (sp.Kept.Private(sid, nil) || sp.SpaceID == at.spaceID && sp.Outside(at.cwd))
	})
}

// waitUntil waits until ch is closed (true) or the engine's clock reaches end (false).
func (e *Engine) waitUntil(ch <-chan struct{}, end time.Time) bool {
	select {
	case <-ch:
		return true
	default:
	}
	d := end.Sub(e.now())
	if d <= 0 {
		return false
	}
	t := e.d.Clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C():
		return false
	}
}

// pendingPathsOf is continuation.pendingPaths: the first maxPendingPaths of the sorted set.
func pendingPathsOf(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	out := slices.Clone(paths)
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > maxPendingPaths {
		out = out[:maxPendingPaths]
	}
	return out
}

// agentApplied is the applied seq of the namespace of ag (R5 fallback).
func agentApplied(ag Agent) int64 {
	if ag.State == nil || ag.Adapter == nil {
		return 0
	}
	for _, st := range ag.State.Status() {
		if st.Namespace == ag.namespace() {
			return st.AppliedSeq
		}
	}
	return 0
}

// sendRelease is R6: lease.release, resent until acked; with a budget it gives up at its end
// (the lease then expires and the next holder starts from what was committed). It returns nil
// once the router acked the release. A release says that no agent of the session runs here any more
// (D-402): none goes out while one does, and the lease expires.
func (e *Engine) sendRelease(sid string, epoch int64, cont contract.Continuation, rf contract.ResumeFrom, start time.Time, budget time.Duration) error {
	ctx := context.WithoutCancel(e.runCtx())
	var end time.Time
	if budget > 0 {
		end = start.Add(budget)
	}
	if !e.agentsGone(sid, nil, end) {
		e.log.Warn("the session's agent still runs; no lease.release sent", "sessionId", sid)
		return contract.NewError(contract.CodeInvalidState, "the agent still runs")
	}
	if e.private(sid) { // the lease goes back, and nothing of the conversation with it
		cont.PendingPaths, cont.CutText, cont.Prompt = nil, "", nil
	}
	for {
		cctx, cancel := e.withDeadline(ctx, end)
		res, err := e.callRelease(cctx, &contract.LeaseReleaseMsg{SessionID: sid, Epoch: epoch, Continuation: cont, ResumeFrom: rf})
		cancel()
		if err == nil {
			if res.Stale {
				e.log.Info("release was stale", "sessionId", sid, "epoch", epoch)
			}
			return nil
		}
		if !sendAgain(err) {
			e.log.Warn("release refused", "sessionId", sid, "code", string(contract.CodeOf(err)))
			return err
		}
		if budget > 0 && !e.now().Before(start.Add(budget)) {
			e.log.Warn("release budget ended before the ack; the lease will expire", "sessionId", sid)
			return err
		}
		if err := e.sleep(ctx, e.d.Timing.ReleaseRetry); err != nil {
			return err
		}
	}
}

// sendAgain reports whether the router may take a message that failed with err when it comes again.
func sendAgain(err error) bool {
	return contract.IsCode(err, contract.CodeUnavailable) || contract.IsCode(err, contract.CodeInternal) || asContractError(err).Retryable
}

// callRelease sends lease.release; an ack whose result is missing, null or {} is a normal
// release, {stale: true} a stale one (stream.md §5).
func (e *Engine) callRelease(ctx context.Context, m *contract.LeaseReleaseMsg) (contract.LeaseReleaseResult, error) {
	var res contract.LeaseReleaseResult
	raw, err := e.d.Router.Call(ctx, m)
	if err != nil || contract.RawIsNull(raw) {
		return res, err
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return res, contract.NewError(contract.CodeInvalidMessage, "lease.release: "+err.Error())
	}
	return res, nil
}

// ---- loss, fencing ----

// stopDriving reacts to a lost or self-fenced lease (modes.md §5.5): cancel the turn, answer open
// inputs cancelled, stop the agent; it waits for none of it. A fenced session stays known until the
// welcome decides: its lease is released, or lost, which ends the session.
func (s *session) stopDriving(fenced bool) {
	s.mu.Lock()
	switch {
	case s.phase == phaseDone, s.phase == phaseReleasing, s.phase == phaseFenced && fenced:
		// A running release ends by itself: its lease.release is refused and it finishes.
		s.mu.Unlock()
		return
	case s.phase == phaseFenced:
		s.mu.Unlock()
		s.finish()
		return
	}
	t, ap := s.turn, s.agent
	if t != nil {
		t.cut.Store(true)
	}
	waits := t != nil && t.waits
	s.stopIdleLocked()
	if fenced {
		s.phase, s.fenceCut = phaseFenced, s.fenceCutLocked()
	} else {
		s.phase = phaseDone
	}
	s.mu.Unlock()
	s.takesWork()
	if ap != nil {
		ap.cancelling.Lock()
	}
	go func() {
		if ap != nil {
			if waits {
				s.leaveWords(t, ap)
			} else {
				s.cancelAgent(ap, t) // before finish ends the turn's context, which would cancel it once more
			}
			ap.cancelling.Unlock()
		}
		if !fenced {
			s.finish()
		}
		s.e.stopAgents(s.e.agentsOf(s.id, s))
	}()
}

// fenceCutLocked is what the release after a self-fence hands on: the reply that runs, else the one that was about to go on
// here, as it was granted or under a new agent. nil: none was cut (handoff.md §2.1). s.mu is held.
func (s *session) fenceCutLocked() *contract.Continuation {
	t := s.turn
	switch {
	case t != nil && t.begun && t.stopped():
	case t != nil && t.begun:
		ts := contract.TurnMidTurn
		if len(s.inputs) > 0 {
			ts = contract.TurnAwaitingPermission
		}
		me, cutAt, tid := s.e.deviceID(), s.e.now().UnixMilli(), t.id
		return &contract.Continuation{Needed: true, Reason: contract.ContinuationSelfFence, TurnState: ts, TurnID: &tid, CutAt: &cutAt, FromDeviceID: &me}
	case s.handsOnLocked() != nil:
		return s.grantCont
	case s.crashCont != nil:
		c := *s.crashCont
		c.Reason = contract.ContinuationSelfFence
		return &c
	}
	return nil
}

// releaseFenced releases a self-fenced lease still listed in welcome (IM-10), once the agent that the
// fence stops is gone (D-402).
func (s *session) releaseFenced() {
	s.relOnce.Do(s.doReleaseFenced)
	<-s.done
}

func (s *session) doReleaseFenced() {
	// The welcome can come in the moment of the fence, before the session heard of it: its reply counts as cut first.
	s.stopDriving(true)
	s.mu.Lock()
	epoch := s.epoch
	c := s.fenceCut
	s.mu.Unlock()
	me := s.e.deviceID()
	cont := contract.Continuation{Needed: false, Reason: contract.ContinuationSelfFence, TurnState: contract.TurnIdle, FromDeviceID: &me}
	if c != nil {
		cont = *c
	}
	rf := s.e.appliedFrom(s.ag, s.spaceID)
	s.e.nameUnsent(&cont, s.spaceID, true)
	if s.e.agentsGone(s.id, nil, time.Time{}) && s.ag.State != nil {
		// What the agent said since the last answer of the router goes up first: the next holder gets the
		// session the moment the release is there, and refuses it from this device then.
		flush, err := s.ag.State.FlushSession(context.WithoutCancel(s.e.runCtx()), s.id, epoch)
		if err != nil {
			s.e.log.Warn("session flush failed", "sessionId", s.id, "code", string(contract.CodeOf(err)))
		} else {
			s.flushed()
		}
		s.e.registerAgain(context.WithoutCancel(s.e.runCtx()), s.id, false) // as before every release
		if err == nil && flush.AgentSeq > 0 {
			rf.AgentSeq, rf.Transcript = flush.AgentSeq, flush.Transcript
		}
	}
	s.e.sendRelease(s.id, epoch, cont, rf, s.e.now(), 0)
	s.e.d.Leases.Released(s.id, epoch)
	s.finish()
}

// appliedFrom builds a ResumeFrom of a session of ag from what this device applied (no new commits).
func (e *Engine) appliedFrom(ag Agent, spaceID string) contract.ResumeFrom {
	rf := contract.ResumeFrom{AgentSeq: agentApplied(ag), SpaceSeqs: map[string]int64{}}
	if spaceID != "" && e.d.Syncer != nil {
		rf.SpaceSeqs[spaceID] = e.d.Syncer.AppliedSeq(spaceID)
	}
	return rf
}

// releaseBare releases a lease this device holds without a running session (unknown after a
// restart, TUI leases, a session.create whose agent is not there yet or just starts). reason is why: a cont that is only
// handed on can name another one. at is the folder of a terminal's session, which is flushed as doRelease does; without it
// only a session that goes to another device has its folder flushed, since nothing runs there without that. False: an idle
// terminal gave the lease back, but works again since, and keeps it.
func (e *Engine) releaseBare(l contract.Lease, cont contract.Continuation, reason contract.ContinuationReason, at place, budget time.Duration) bool {
	start := e.now()
	e.d.Leases.MarkRevoking(l.SessionID, l.Epoch) // the end of a new session's agent is no failure (createFailed)
	e.stopAgents(e.agentsOf(l.SessionID, nil))
	var flushEnd time.Time
	if budget > 0 {
		flushEnd = start.Add(budget - e.d.Timing.margin(budget))
	}
	if at.spaceID == "" && movesOn(reason) {
		at = e.placeOf(l.SessionID)
	}
	bg := context.WithoutCancel(e.runCtx())
	flushes := e.flushSpace(flushFor(bg, reason, at.cwd), flushEnd, l.SessionID, l.Epoch, at.spaceID, nil, nil)
	valuesSent := e.sendValues(flushEnd)
	ag := e.agentOf(l.SessionID)
	rf := e.appliedFrom(ag, "")
	var flushErr error
	if ag.State != nil {
		ctx, cancel := e.withDeadline(bg, flushEnd)
		var flush contract.FlushResult
		flush, flushErr = ag.State.FlushSession(ctx, l.SessionID, l.Epoch)
		if flushErr != nil {
			e.log.Warn("session flush failed", "sessionId", l.SessionID, "code", string(contract.CodeOf(flushErr)))
		} else {
			e.registerSession(ctx, l.SessionID) // as in doRelease
			if flush.AgentSeq > 0 {
				rf.AgentSeq, rf.Transcript = flush.AgentSeq, flush.Transcript
			}
		}
		cancel()
	}
	space := e.flushedSpace(flushes, flushEnd)
	e.nameSpace(&rf, &cont, at.spaceID, space, nil)
	<-valuesSent
	if cont.Reason == contract.ContinuationNone && !cont.Needed && e.tuiBusy(l.SessionID) {
		e.d.Leases.ClearRevoking(l.SessionID, l.Epoch)
		return false
	}
	e.tellOnlyHere(bg, flushEnd, start.Add(budget), l.SessionID, l.Epoch, reason, flushErr, space.err)
	e.sendRelease(l.SessionID, l.Epoch, cont, rf, start, budget)
	e.d.Leases.Released(l.SessionID, l.Epoch)
	return true
}

// sendFolder sends the project around at, the folder of a session that rests here and that another device is to go on with,
// also when the project waits for room (state.md §2.5).
func (e *Engine) sendFolder(ctx context.Context, at place) error {
	if at.spaceID == "" || e.d.Syncer == nil {
		return nil
	}
	_, err := e.d.Syncer.Flush(contract.WithFlushFolder(ctx, at.cwd), at.spaceID)
	return err
}

// ReleaseSpaces releases every session this device runs in one of spaceIDs as a handoff does
// (handoff.md §2.1, R1-R6): a running turn is cut, the agent stops, what it wrote is committed and
// the lease goes back with a continuation of reason, which the next grant goes on with. The machine
// runner calls it before its file sync moves to new space folders (D-337), so that no agent keeps
// working in the old folder. A session.create that read its folder before the move is waited for
// (within budget) until its session is registered, and released with the others. It returns the
// released sessions once every release has ended or budget has passed.
func (e *Engine) ReleaseSpaces(spaceIDs []string, reason contract.ContinuationReason, budget time.Duration) []string {
	e.mu.Lock()
	var creates []*createStart
	for _, c := range e.starting {
		if slices.Contains(spaceIDs, c.spaceID) {
			c.moved = true
			creates = append(creates, c)
		}
	}
	e.mu.Unlock()
	if len(creates) > 0 {
		limit := e.d.Clock.NewTimer(budget)
	wait:
		for _, c := range creates {
			select {
			case <-c.done:
			case <-limit.C():
				// A create not registered by now goes on as if no move had come.
				e.mu.Lock()
				for _, c := range creates {
					c.moved = false
				}
				e.mu.Unlock()
				e.log.Warn("a session being created when its space folder moved was not registered in time", "spaces", len(spaceIDs))
				break wait
			}
		}
		limit.Stop()
	}
	e.mu.Lock()
	var sessions []*session
	for _, s := range e.sessions {
		if slices.Contains(spaceIDs, s.spaceID) {
			sessions = append(sessions, s)
		}
	}
	e.mu.Unlock()
	var wg sync.WaitGroup
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.id)
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.release(reason, budget, true)
		}()
	}
	wg.Wait()
	slices.Sort(ids)
	return ids
}

// releaseAll releases every held lease in parallel (sleep, shutdown, drain).
func (e *Engine) releaseAll(reason contract.ContinuationReason, budget time.Duration) {
	e.createMu.Lock() // a create that finds its session now moves the lease to it: it is listed once, with its agent
	e.mu.Lock()
	sessions := make([]*session, 0, len(e.sessions))
	for _, s := range e.sessions {
		sessions = append(sessions, s)
	}
	e.mu.Unlock()
	leases := e.d.Leases.Status()
	e.createMu.Unlock()
	var wg sync.WaitGroup
	held := map[string]bool{}
	for _, s := range sessions {
		held[s.id] = true
		wg.Add(1)
		go func(s *session) {
			defer wg.Done()
			s.release(reason, budget, true)
		}(s)
	}
	me := e.deviceID()
	for _, h := range leases {
		if held[h.SessionID] {
			continue
		}
		l, ok := e.d.Leases.Lease(h.SessionID)
		if !ok {
			continue
		}
		wg.Add(1)
		go func(l contract.Lease) {
			defer wg.Done()
			if l.Kind == contract.RunnerTUI {
				e.releaseTUI(l, reason, budget)
				return
			}
			e.releaseBare(l, contract.Continuation{Needed: false, Reason: reason, TurnState: contract.TurnIdle, FromDeviceID: &me}, reason, place{}, budget)
		}(l)
	}
	wg.Wait()
}

func cwdAbs(root, rel string) string {
	if rel == "" {
		return root
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

// insideSpace reports whether a session folder the router names is the space's folder or one below it: "../x" and an
// absolute path would start an agent outside what the owner linked.
func insideSpace(rel string) bool { return rel == "" || filepath.IsLocal(filepath.FromSlash(rel)) }
