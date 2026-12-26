package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

const maxCrashRestarts = 3

func (e *Engine) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := e.d.Clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
		return nil
	}
}

func promptText(content []contract.PromptContentBlock) string {
	var parts []string
	for _, b := range content {
		var v struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(b, &v) == nil && v.Type == "text" {
			parts = append(parts, v.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// maxPromptImageBytes bounds one image fetched for a prompt.
const maxPromptImageBytes = 32 << 20

// inlineImages fetches image blocks offloaded to blobs (uri lunafold-blob:<sha256>, data "") and
// sends them with base64 data (agents.md §2.4).
func (e *Engine) inlineImages(ctx context.Context, content []contract.PromptContentBlock) ([]contract.PromptContentBlock, error) {
	out := make([]contract.PromptContentBlock, 0, len(content))
	for _, b := range content {
		var img struct {
			Type     string `json:"type"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
			URI      string `json:"uri"`
		}
		if json.Unmarshal(b, &img) != nil || img.Type != "image" || img.Data != "" || !strings.HasPrefix(img.URI, contract.BlobURIScheme) {
			out = append(out, b)
			continue
		}
		if e.d.Storage == nil {
			return nil, contract.NewError(contract.CodeNotSupported, "image prompts need blob storage")
		}
		rc, err := e.d.Storage.GetBlob(ctx, strings.TrimPrefix(img.URI, contract.BlobURIScheme), nil)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxPromptImageBytes+1))
		rc.Close()
		if err != nil {
			return nil, contract.Errorf(contract.CodeInternal, "image blob: %v", err)
		}
		if len(data) > maxPromptImageBytes {
			return nil, contract.NewError(contract.CodeTooLarge, "image blob too large")
		}
		raw, _ := contract.Marshal(map[string]string{"type": "image", "data": base64.StdEncoding.EncodeToString(data), "mimeType": img.MimeType})
		out = append(out, raw)
	}
	return out, nil
}

// deliver starts a turn for a router prompt; the returned Deferred resolves once session/prompt
// was written (the ack point of session.prompt).
func (s *session) deliver(p contract.QueuedPrompt, source string) (*wsclient.Deferred, error) {
	d := wsclient.NewDeferred()
	s.mu.Lock()
	if s.started[p.PromptID] {
		s.mu.Unlock()
		d.Resolve(nil, nil)
		return d, nil
	}
	if s.phase != phaseReady || s.leavesLocked() != nil {
		s.mu.Unlock()
		return nil, contract.NewError(contract.CodeInvalidState, "session is not taking prompts")
	}
	if s.turn != nil {
		s.mu.Unlock()
		return nil, contract.NewError(contract.CodeInvalidState, "a turn is running")
	}
	if s.cutReplyWaitsLocked() {
		s.mu.Unlock()
		return nil, contract.NewError(contract.CodeInvalidState, "a reply that was cut goes first")
	}
	if lv := s.e.d.Leases; lv.Suspended(s.id) || lv.Fenced(s.id) {
		s.mu.Unlock()
		return nil, contract.NewError(contract.CodeInvalidState, "lease not confirmed")
	}
	s.started[p.PromptID] = true
	id := contract.NewID(contract.IDPrefixTurn, s.e.now())
	t := &turn{id: id, message: &p, first: id, source: source, opens: s.opensLocked(), done: make(chan struct{})}
	s.turn = t
	s.unprompted = false
	s.touched = nil
	s.lastUsage = nil
	s.stopIdleLocked()
	epoch := s.epoch
	rerun := p.DeliveredEpoch != nil && *p.DeliveredEpoch < epoch
	s.mu.Unlock()
	if !rerun {
		go s.runTurn(t, p.Content, func(err error) { d.Resolve(nil, err) }, nil)
		return d, nil
	}
	go func() {
		ran, cut, err := s.alreadyRan(p)
		if err != nil {
			d.Resolve(nil, err)
			s.drop(t) // the message stays in the queue
			s.mu.Lock()
			leaves := s.leavesLocked()
			s.mu.Unlock()
			if leaves != nil {
				s.release(*leaves, 0, false)
			}
			return
		}
		if !ran {
			s.runTurn(t, p.Content, func(err error) { d.Resolve(nil, err) }, nil)
			return
		}
		goesOn := &contract.Continuation{Needed: true, Reason: contract.ContinuationAgentRestarted, TurnState: contract.TurnMidTurn}
		if cut && s.e.d.Ready != nil && !s.goesOnByItself() {
			t.first = ""
			s.runTurn(t, p.Content, func(err error) { d.Resolve(nil, err) }, goesOn) // it waits for its project
			return
		}
		// CR-3: the prompt reached the transcript in an earlier epoch: announce it so the router
		// drops it, and treat the rest as a continuation instead of sending it again.
		if !s.announce(t, p.Content) { // it goes back to the queue, and the next holder looks for it in the transcript again
			d.Resolve(nil, errLeaving)
			s.drop(t)
			return
		}
		d.Resolve(nil, nil)
		if !cut {
			s.endTurn(t, string(contract.TurnEndEndTurn), nil) // its turn ended: nothing to continue (§11 rule 1)
			return
		}
		t.first = ""
		s.runTurn(t, nil, func(error) {}, goesOn)
	}()
	return d, nil
}

var errLeaving = contract.NewError(contract.CodeInvalidState, "the session is leaving this device")

// drop ends a turn that never got to the agent; it reports whether the session is still ready.
func (s *session) drop(t *turn) (ready bool) {
	s.mu.Lock()
	if s.turn == t {
		s.turn = nil
	}
	ready = s.phase == phaseReady
	s.mu.Unlock()
	close(t.done)
	return ready
}

// runTurn runs one turn with content, or, with cont, with the Lunafold prompt that goes on with a cut reply; content is then
// what its turn.started shows (nil: that prompt). A turn that did not begin yet begins here (mayRun), once the machine's
// setup, the agent and the pictures are there.
func (s *session) runTurn(t *turn, content []contract.PromptContentBlock, written func(error), cont *contract.Continuation) {
	ctx := s.ctx
	s.e.takeSetup(ctx, s.ag)
	ap, err := s.ensureAgent(ctx)
	var blocks []contract.PromptContentBlock
	var noImage error
	told := content // what the agent gets
	if err == nil {
		if cont != nil {
			told = []contract.PromptContentBlock{contract.TextBlock(s.ag.Adapter.ContinuationPrompt(ctx, s.id, *cont) + s.e.comingText(s.spaceID, s.cwdRel))}
			if content == nil {
				content = told
			}
		} else if s.moved.Load() {
			told = withComing(content, s.e.comingText(s.spaceID, s.cwdRel))
		}
		// Before turn.started, for a picture can take a while to come: a cut until then leaves the message in the queue.
		blocks, noImage = s.pictures(ctx, t, told)
		// A cut reply waited before its agent started, and a message in the middle of its reply goes on at once (deliver).
		if s.e.d.Ready != nil && (t.source != "continuation" || t.opens) && !s.begun(t) && noImage == nil {
			ap, err = s.awaitReady(t, ap, content, blocks, written)
		}
	}
	if err == nil && !s.mayRun(t, content) {
		err = errLeaving // the message is another holder's
	}
	if err != nil {
		written(err)
		ready := s.drop(t)
		if ready && !t.cut.Load() && ctx.Err() == nil && !contract.IsCode(err, contract.CodeNotLeaseHolder) {
			s.e.startFailed(ctx, s.id, s.currentEpoch(), err)
			go s.release(contract.ContinuationNone, 0, false)
		}
		return // else what cut the turn, or ended the lease, ends the session
	}
	go s.sendState()
	given := blocks
	if cont == nil {
		given = s.withHanding(blocks)
	}
	given, had := s.partsFirst(ctx, t, cont, given) // before the last look at a cut and a Stop: it can take a moment
	cut, stopped := s.gives(t)
	switch {
	case cut:
		written(errLeaving)
		s.endTurn(t, "", nil)
		return
	case stopped && (!t.opens || noImage != nil): // the owner stopped it before its agent had it
		written(nil)
		s.endTurn(t, string(contract.TurnEndCancelled), nil)
		return
	case noImage != nil:
		written(nil) // the message was taken (turn.started is out): the turn fails with the reason
		s.endTurn(t, "", noImage)
		return
	}
	s.moved.Store(false)
	s.tellPrompt(t, told) // the agent gets it now: a copy comes
	stopTimer := s.turnLimit(t, ap)
	t.began = s.e.now()
	ap.told.CompareAndSwap(0, t.began.UnixMilli())
	stop, err := ap.acp.PromptNotify(ctx, s.id, given, func(err error) {
		written(err)
		if err == nil {
			had()
		}
		if stopped && err == nil {
			go s.cancelFiled(t, ap, blocks)
		}
	})
	stopTimer()
	if err == nil || cont != nil {
		s.handed()
	}
	s.endTurn(t, stop, err)
}

// pictures is content as the agent gets it for the turn t, with the bytes of its pictures (inlineImages). One that cannot
// be read at the moment is asked for again, until the session leaves or the owner stops t.
func (s *session) pictures(ctx context.Context, t *turn, content []contract.PromptContentBlock) (out []contract.PromptContentBlock, err error) {
	err = s.e.askAgain(ctx, s.id, func() bool { return !t.cut.Load() && !t.cancelled.Load() }, sendAgain, func() (err error) {
		out, err = s.e.inlineImages(ctx, content)
		return err
	})
	return out, err
}

// mayRun begins the turn t unless it began already (deliver); false when the session is leaving.
func (s *session) mayRun(t *turn, prompt []contract.PromptContentBlock) bool {
	if s.begun(t) {
		return !t.cut.Load()
	}
	if t.again {
		prompt = nil // viewers have the message since it first ran
	}
	return s.announce(t, prompt)
}

func (s *session) begun(t *turn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return t.begun
}

// announce tells the router that t began, which takes its message out of the queue. It is false when the session was on its
// way off this device by then: the message is another holder's. A turn that the router knows of, or that runs here, is one to
// go on with once it is cut. One whose turn.started waited for the connection until the lease went is not, and nobody hears
// of it (handoff.md §2.1 R2). sendMu keeps every state back until turn.started is out. A question that is open stays open.
func (s *session) announce(t *turn, prompt []contract.PromptContentBlock) bool {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	s.mu.Lock()
	if s.phase != phaseReady || t.cut.Load() {
		s.mu.Unlock()
		return false
	}
	s.began = append(s.began, t.id)
	s.state = contract.HolderRunning
	if len(s.inputs) > 0 {
		s.state = contract.HolderAwaitingPermission
	}
	epoch := s.epoch
	s.mu.Unlock()
	ev := s.e.event(contract.TurnStartEventKey(t.id), &contract.TurnStartedData{TurnID: t.id, PromptID: t.promptID(), Source: t.source, Prompt: prompt})
	if t.since != 0 {
		ev.TS = t.since // the chat has the reply since its wait
	}
	err := s.e.emit(s.ctx, s.id, epoch, ev)
	s.mu.Lock()
	defer s.mu.Unlock()
	if contract.IsCode(err, contract.CodeNotLeaseHolder) || err != nil && s.ctx.Err() != nil {
		t.cut.Store(true) // the lease went, and stopDriving may come a moment later, or this device stops
	}
	cut := t.cut.Load()
	if t.begun = err == nil || !cut; t.begun && s.owed == nil {
		s.crashCont = nil // it goes on here, or a prompt runs; a message that is still owed goes along with it
	}
	return !cut
}

// tellPrompt tells the event sink what goes to the agent under the message that t names, block by block, as the
// transcript has it: each copy gets the message's id, and the page shows no second bubble (stream.md §8.5).
func (s *session) tellPrompt(t *turn, content []contract.PromptContentBlock) {
	if t.message == nil {
		return
	}
	if recorded := s.e.recorded(s.ag, content); recorded != nil {
		content = recorded
	}
	for _, block := range content {
		if text := promptText([]contract.PromptContentBlock{block}); text != "" {
			s.e.d.Events.SetTurnPrompt(s.id, t.message.PromptID, text)
		}
	}
}

// turnLimit cancels cloud turns longer than turnMaxDurationS (modes.md §11).
func (s *session) turnLimit(t *turn, ap *agentProc) func() {
	if s.e.d.Role != contract.DeviceMachine {
		return func() {}
	}
	limit := time.Duration(s.e.d.Settings().TurnMaxDurationS) * time.Second
	if limit <= 0 {
		limit = time.Duration(contract.TurnMaxDurationS) * time.Second
	}
	stop := make(chan struct{})
	timer := s.e.d.Clock.NewTimer(limit)
	go func() {
		defer timer.Stop()
		select {
		case <-stop:
		case <-t.done:
		case <-timer.C():
			t.timedOut.Store(true)
			t.cancelled.Store(true)
			s.tellStop(t, ap)
		}
	}()
	return func() { close(stop) }
}

func mapStop(stop string) contract.TurnEndReason {
	switch contract.TurnEndReason(stop) {
	case contract.TurnEndEndTurn, contract.TurnEndMaxTokens, contract.TurnEndMaxTurnRequests, contract.TurnEndRefusal, contract.TurnEndCancelled:
		return contract.TurnEndReason(stop)
	}
	return contract.TurnEndUnknown
}

// endTurn finishes a turn that ended by itself (not cut by a release or fence).
func (s *session) endTurn(t *turn, stop string, err error) {
	crashed := err != nil && contract.IsCode(err, contract.CodeAgentCrashed) && !isAuthFailure(err)
	s.mu.Lock()
	if s.turn == t {
		s.turn, s.turnEnd = nil, s.e.now()
	}
	epoch := s.epoch
	usage := s.lastUsage
	ph := s.phase
	cancelled := t.cancelled.Load()
	if cancelled && !t.timedOut.Load() {
		s.owed = nil // the owner stopped the reply before the cut one's message: that one goes no more (handoff.md §11 rule 2)
	}
	// The agent crashed or stopped reading once session/cancel was on its way for this turn (its
	// write got stuck, or the agent crashed after reading it, agents.md §2.3): the turn ends
	// cancelled, as the cancel asked, and a new agent replaces it without a continuation, at most
	// maxCrashRestarts times in a row; then the session goes idle with no agent. Decided here, as
	// s.turn is cleared, so a lease.revoke {turn_end} from now on waits for replaceAgent (onRevoke).
	cancelCrash := crashed && cancelled && ph == phaseReady && !t.cut.Load() && s.ctx.Err() == nil
	replace := false
	if cancelCrash {
		s.restarts++
		if s.owed == nil {
			s.settleCutLocked()
		}
		replace = s.restarts <= maxCrashRestarts
	}
	if crashed {
		s.replacing = replace || !cancelled // not at rest: the reply goes on under a new agent (crashed), or replaceAgent decides
	}
	s.mu.Unlock()
	defer close(t.done)
	if t.cut.Load() || ph == phaseDone || ph == phaseFenced || s.ctx.Err() != nil {
		return // cut by a release, or the engine stopped: nothing to report, restart or release
	}
	ctx := s.ctx
	if err != nil && isAuthFailure(err) {
		s.authFailed(t, err)
		return
	}
	if crashed && ph == phaseReady {
		if !cancelled {
			s.crashed(t)
			return
		}
		stop, err = string(contract.TurnEndCancelled), nil
	}
	var evs []contract.CanonicalEventInput
	if usage != nil {
		evs = append(evs, s.e.event(contract.UsageEventKey(t.id), &contract.AcpUpdateData{Update: contract.AcpSessionUpdate(usage), Source: "runner"}))
	}
	ended := &contract.TurnEndedData{TurnID: t.id, StopReason: mapStop(stop)}
	if err != nil {
		b := asContractError(err).Body()
		ended.StopReason, ended.Error = contract.TurnEndError, &b
	}
	if t.timedOut.Load() {
		ended.StopReason = contract.TurnEndCancelled
		notice, _ := contract.Marshal(map[string]string{"sessionUpdate": "notice", "severity": "warning", "title": "Turn time limit reached"})
		evs = append(evs, s.e.event("notice:"+t.id, &contract.AcpUpdateData{Update: notice, Source: "runner"}))
	}
	evs = append(evs, s.e.event(contract.TurnEndEventKey(t.id), ended))
	_ = s.e.emit(ctx, s.id, epoch, evs...)
	s.e.deliverHead(s.ag.namespace(), 0) // a pass of the agent state now: until the conversation is stored, the message is only here
	s.partsEnded(ctx, t, ended.StopReason)
	s.e.d.Events.DropEphemeral(s.id)
	if ended.StopReason == contract.TurnEndEndTurn {
		s.e.authWorked(s.ag.Kind(), t.began)
		s.noteAnswer()
	}
	if replace {
		go s.replaceAgent(epoch)
		return
	}
	if cancelCrash {
		// maxCrashRestarts replacements in a row: no more; the next prompt starts an agent.
		s.e.log.Warn("the agent keeps ending once cancelled: not replaced", "sessionId", s.id)
		s.dropAgent()
	}
	s.mu.Lock()
	s.restarts = 0
	s.mu.Unlock()
	s.rests() // a turn ran to its end: the granted continuation is done (CR-18 release)
}

// replaceAgent ends the agent of a turn that ended cancelled after it crashed or stopped reading
// (endTurn) and starts a new one, with no continuation prompt. The new agent resumes with
// CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1, so it may continue the cancelled turn by itself (handoff.md
// §11 rule 2): a turn it starts within continuationDetectMs is reported as a continuation, gets
// session/cancel once its turn.started is out and is watched to its end. Then the session reports
// idle as a turn's end does.
func (s *session) replaceAgent(epoch int64) {
	me := s.e.deviceID()
	if !s.restartAgent(epoch, contract.Continuation{Needed: false, Reason: contract.ContinuationNone, TurnState: contract.TurnIdle, FromDeviceID: &me}) {
		return
	}
	detected, ok := s.awaitBuiltIn()
	if !ok {
		return // the engine stopped
	}
	s.mu.Lock()
	ready := s.phase == phaseReady && s.turn == nil
	var t *turn
	if ready && detected {
		s.detect, s.replacing = nil, false
		t = s.continuationLocked()
	}
	s.mu.Unlock()
	if !ready {
		return // a release or a new turn took over meanwhile
	}
	if t != nil {
		t.cancelled.Store(true) // it ends cancelled even when its agent ends before session/cancel goes out
		s.runBuiltIn(t, true)
		return
	}
	s.rests()
}

// restartAgent replaces a crashed or stuck agent: the old process is gone first, then a new one
// resumes the session. When that fails it reports session.error, unless a release or a fence took
// the session over meanwhile (a session.error after their lease.release would hold the router's
// next grant), and releases with cont; false then, and when the engine stopped.
func (s *session) restartAgent(epoch int64, cont contract.Continuation) bool {
	s.dropAgent()
	_, err := s.ensureAgent(s.ctx)
	if err == nil {
		return true
	}
	if s.ctx.Err() != nil || contract.IsCode(err, contract.CodeNotLeaseHolder) {
		return false // the engine stopped during the restart, or the lease is gone: that ends the session
	}
	s.mu.Lock()
	ready := s.phase == phaseReady
	s.mu.Unlock()
	if ready {
		s.e.startFailed(s.ctx, s.id, epoch, err)
	}
	s.releaseWith(cont, 0, false)
	return false
}

// dropAgent stops the session's agent, if any, and forgets it: the next ensureAgent starts one.
func (s *session) dropAgent() {
	s.mu.Lock()
	dead := s.agent
	s.mu.Unlock()
	if dead == nil {
		return
	}
	s.e.stopAgent(dead)
	s.mu.Lock()
	if s.agent == dead {
		s.agent = nil
	}
	s.mu.Unlock()
}

// authFailed handles a credential rejected inside a turn (modes.md §7 CR-18).
func (s *session) authFailed(t *turn, err error) {
	s.mu.Lock()
	epoch := s.epoch
	cont := s.grantCont
	var started time.Time
	if s.agent != nil {
		started = s.agent.started
	}
	s.mu.Unlock()
	b := contract.NewError(contract.CodeAgentAuthFailed, asContractError(err).Message).Body()
	_ = s.e.emit(s.ctx, s.id, epoch, s.e.event(contract.TurnEndEventKey(t.id), &contract.TurnEndedData{TurnID: t.id, StopReason: contract.TurnEndError, Error: &b}))
	s.e.markAuthFailed(s.ag.Kind(), started)
	c := contract.Continuation{Needed: false, Reason: contract.ContinuationNone, TurnState: contract.TurnIdle}
	if cont != nil {
		c = *cont
	}
	go s.releaseWith(c, 0, false)
}

// crashed restarts the agent mid-turn and continues (CR-24, continuation agent_restarted).
func (s *session) crashed(t *turn) {
	me, cut, tid := s.e.deviceID(), s.e.now().UnixMilli(), t.id
	cont := contract.Continuation{Needed: true, Reason: contract.ContinuationAgentRestarted, TurnState: contract.TurnMidTurn, TurnID: &tid, CutAt: &cut, FromDeviceID: &me}
	s.mu.Lock()
	s.restarts++
	n := s.restarts
	epoch := s.epoch
	s.crashCont = &cont
	s.mu.Unlock()
	b := contract.NewError(contract.CodeAgentCrashed, "the agent process ended during the turn").Body()
	_ = s.e.emit(s.ctx, s.id, epoch, s.e.event(contract.TurnEndEventKey(t.id), &contract.TurnEndedData{TurnID: t.id, StopReason: contract.TurnEndError, Error: &b}))
	if n > maxCrashRestarts {
		s.e.sessionError(s.ctx, s.id, epoch, contract.NewError(contract.CodeAgentCrashed, "the agent keeps crashing"))
		go s.releaseWith(cont, 0, false)
		return
	}
	go func() {
		if s.restartAgent(epoch, cont) {
			s.goesOnWith(cont, t.message, t.first) // the agent may have ended before it wrote the message down
		}
	}()
}

// armIdle schedules the idle release (modes.md §5.7).
func (s *session) armIdle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopIdleLocked()
	stop := make(chan struct{})
	s.idleStop = stop
	timer := s.e.d.Clock.NewTimer(s.e.d.Timing.LeaseIdleRelease)
	go func() {
		defer timer.Stop()
		select {
		case <-stop:
			return
		case <-s.ctx.Done():
			return
		case <-timer.C():
		}
		s.mu.Lock()
		ok := s.idleStop == stop && s.turn == nil && len(s.inputs) == 0 && s.phase == phaseReady
		s.mu.Unlock()
		if ok {
			s.release(contract.ContinuationNone, 0, false)
		}
	}()
}

func (s *session) stopIdleLocked() {
	if s.idleStop != nil {
		close(s.idleStop)
		s.idleStop = nil
	}
}

// ---- permissions and elicitations (stream.md §10) ----

func (e *Engine) inputLimit() time.Duration {
	if v := e.d.Settings().AwaitingInputMaxS; v > 0 {
		return time.Duration(v) * time.Second
	}
	return time.Duration(contract.AwaitingInputMaxS) * time.Second
}

// errOtherAgent: a permission question does not open, since the reply is cut there and goes on under an agent that is
// opened for the owner's pick (modes.md §6.1).
var errOtherAgent = errors.New("the owner picked a mode that this agent was not opened for")

func (s *session) openInput(kind, id string, offered ...string) (*input, int64, error) {
	in := &input{id: id, kind: kind, answer: make(chan json.RawMessage, 1), done: make(chan struct{}), offered: offered}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != phaseReady {
		return nil, 0, contract.NewError(contract.CodeInvalidState, "session not running")
	}
	if kind == "permission" && s.cutsLocked() {
		return nil, 0, errOtherAgent
	}
	s.inputs[id] = in
	s.agentGoesOnLocked()
	s.state = contract.HolderAwaitingPermission
	return in, s.epoch, nil
}

func (s *session) closeInput(id string) {
	s.mu.Lock()
	delete(s.inputs, id)
	if len(s.inputs) == 0 && s.turn != nil {
		s.state = contract.HolderRunning
	}
	s.mu.Unlock()
}

// answerInput delivers a viewer's answer; false when the request is unknown. A permission answer that names an option
// the owner's question did not offer (askPermission left it out, or the agent never had it) is refused, and the question
// stays open; so is one that switches to a mode of the owner's yes, when that ended while the question was open. The
// agent gets an answer built from the option that was checked, never the viewer's text: with a key twice, or in another
// case, its parser would read another option than this one did.
func (s *session) answerInput(id string, answer json.RawMessage) (bool, error) {
	s.mu.Lock()
	in, ok := s.inputs[id]
	s.mu.Unlock()
	if !ok {
		return false, nil
	}
	if in.kind == "permission" {
		var a map[string]json.RawMessage // exact keys only
		var outcome, chosen string
		_ = json.Unmarshal(answer, &a)
		_ = json.Unmarshal(a["outcome"], &outcome)
		_ = json.Unmarshal(a["optionId"], &chosen)
		mode := s.ag.optionMode("", chosen)
		s.mu.Lock()
		taken := mode == "" || s.takesLocked(mode)
		s.mu.Unlock()
		switch {
		case outcome == "cancelled":
			answer = json.RawMessage(`{"outcome":"cancelled"}`)
		case outcome != "selected":
			return false, contract.NewError(contract.CodeInvalidRequest, "the answer is neither selected nor cancelled")
		case !taken || !slices.Contains(in.offered, chosen):
			return false, contract.Errorf(contract.CodeModeNotAllowed, "the question does not offer the option %q: it is not the agent's, or it switches to a mode this %s does not take from the web", chosen, s.e.deviceWord())
		default:
			if mode != "" { // his answer leads out of Plan
				s.mu.Lock()
				s.planned = false
				s.mu.Unlock()
			}
			answer, _ = contract.Marshal(map[string]string{"outcome": "selected", "optionId": chosen})
		}
	}
	select {
	case in.answer <- answer:
	default:
	}
	return true, nil
}

// waitInput waits for an answer, a cancellation (ctx) or the awaitingInputMaxS limit.
func (s *session) waitInput(ctx context.Context, in *input, epoch int64) (json.RawMessage, bool) {
	defer close(in.done)
	timer := s.e.d.Clock.NewTimer(s.e.inputLimit())
	defer timer.Stop()
	select {
	case ans := <-in.answer:
		s.closeInput(in.id)
		go s.sendState()
		return ans, true
	case <-ctx.Done():
		s.closeInput(in.id)
		s.resolvedCancelled(in, epoch)
		return nil, false
	case <-timer.C():
		// The turn is cut before its agent hears of it: an agent that then ends its reply at once would leave nothing to
		// hand on, and the session would stay here.
		s.mu.Lock()
		t := s.turn
		first := t != nil && !t.cut.Swap(true) // else a release, or the limit of another question, ends it
		s.mu.Unlock()
		s.closeInput(in.id)
		s.resolvedCancelled(in, epoch)
		if first {
			go s.inputTimeout(t)
		}
		return nil, false
	}
}

// resolvedCancelled emits *.resolved {by: runner, outcome cancelled} for an input the holder
// cancelled itself (modes.md §5.5 CR-30).
func (s *session) resolvedCancelled(in *input, epoch int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 10*time.Second)
	defer cancel()
	if in.kind == "permission" {
		_ = s.e.emit(ctx, s.id, epoch, s.e.event(contract.PermissionResolvedEventKey(in.id), &contract.PermissionResolvedData{
			RequestID: in.id, Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"cancelled"}`), By: contract.ResolvedByRunner}))
		return
	}
	_ = s.e.emit(ctx, s.id, epoch, s.e.event(contract.ElicitationResolvedEventKey(in.id), &contract.ElicitationResolvedData{
		RequestID: in.id, Response: contract.AcpCreateElicitationResponse(`{"action":"cancel"}`), By: contract.ResolvedByRunner}))
}

// Option ids of claude-agent-acp 0.118.1 (permissions/options/shared.js and effects.js).
const (
	planExitDefault     = "exit-plan-default"
	planExitAcceptEdits = "exit-plan-accept-edits"
	allowWithUpdates    = "allow-with-updates"
)

// planExitModes are the options of Claude's plan-exit question that switch the session's mode, with that mode.
var planExitModes = map[string]string{"exit-plan-auto": "auto", "exit-plan-bypass": "bypassPermissions",
	planExitAcceptEdits: contract.AcceptEditsMode, planExitDefault: contract.DefaultSessionMode}

// optionMode is the mode that the option id of a question about a tool call of toolKind switches to, "" for none. Another
// agent's option of the same id is its own.
func (a Agent) optionMode(toolKind, id string) string {
	if _, own := a.ownModes(); own {
		return ""
	}
	if id == allowWithUpdates && toolKind == "edit" {
		return contract.AcceptEditsMode
	}
	return planExitModes[id]
}

// question is a permission question as the owner gets it.
type question struct {
	opts   []contract.AcpPermissionOption // without those that switch to a mode this device does not take from the web
	always map[string]bool                // the options that make the agent keep an allow rule
	// acceptEdits: the runner put planExitAcceptEdits there, which this agent did not offer.
	acceptEdits bool
}

// offered makes the owner's question of the agent's (D-342): without the options that switch to a mode this device does
// not take from the web, "allow all edits" of an edit question among them where it does not take Accept edits. In the
// place of the ones left out, the plan-exit question gets "Yes, and accept edits", which the adapter offers only when it
// has neither Auto nor Bypass permissions. The option back into the owner's pick for the session stays (D-376). Lunafold
// answers nothing itself: the owner picks.
func (s *session) offered(tc contract.AcpToolCallUpdate, opts []contract.AcpPermissionOption) question {
	var call struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(tc, &call)
	q := question{opts: make([]contract.AcpPermissionOption, 0, len(opts)), always: map[string]bool{}}
	gap, asksPlan := -1, false
	for _, o := range opts {
		var head struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		}
		_ = json.Unmarshal(o, &head)
		mode := s.ag.optionMode(call.Kind, head.OptionID)
		exit := mode != "" && head.OptionID != allowWithUpdates
		if mode != "" && !s.takes(mode) {
			if exit && gap < 0 {
				gap = len(q.opts)
			}
			continue
		}
		asksPlan = asksPlan || head.OptionID == planExitDefault
		q.always[head.OptionID] = head.Kind == "allow_always" && !exit
		q.opts = append(q.opts, o)
	}
	if gap >= 0 && asksPlan && s.takes(contract.AcceptEditsMode) && !slices.ContainsFunc(opts, func(o contract.AcpPermissionOption) bool { return optionID(o) == planExitAcceptEdits }) {
		o, _ := contract.Marshal(map[string]string{"optionId": planExitAcceptEdits, "name": "Yes, and accept edits", "kind": "allow_always"})
		q.opts, q.acceptEdits = slices.Insert(q.opts, gap, contract.AcpPermissionOption(o)), true
	}
	return q
}

// optionID is the optionId of a permission option or of an answer.
func optionID(raw []byte) string {
	var o struct {
		OptionID string `json:"optionId"`
	}
	_ = json.Unmarshal(raw, &o)
	return o.OptionID
}

func (s *session) askPermission(ctx context.Context, tc contract.AcpToolCallUpdate, opts []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
	id := contract.NewID(contract.IDPrefixPermissionRequest, s.e.now())
	s.awaitStart(ctx)
	q := s.offered(tc, opts)
	ids := make([]string, len(q.opts))
	for i, o := range q.opts {
		ids[i] = optionID(o)
	}
	in, epoch, err := s.openInput("permission", id, ids...)
	if errors.Is(err, errOtherAgent) {
		go s.release(contract.ContinuationAgentRestarted, 0, true)
		<-ctx.Done() // the release answers the question cancelled, once it marked the reply as cut
	}
	if err != nil {
		return nil, err
	}
	_ = s.e.emit(s.ctx, s.id, epoch, s.e.event(contract.PermissionEventKey(id), &contract.PermissionRequestedData{RequestID: id, ToolCall: tc, Options: q.opts, Source: "acp"}))
	go s.sendState()
	ans, ok := s.waitInput(ctx, in, epoch)
	if !ok {
		return nil, context.Canceled
	}
	switch chosen := optionID(ans); {
	case q.acceptEdits && chosen == planExitAcceptEdits:
		s.mu.Lock()
		seen := s.modes
		s.mu.Unlock()
		go s.acceptEditsAfterPlan(id, seen)
		return contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"` + planExitDefault + `"}`), nil
	case q.always[chosen]:
		if before := s.rules(ctx); before != nil {
			go s.learnRules(before)
		}
	}
	return contract.AcpRequestPermissionOutcome(ans), nil
}

// awaitStart waits until the session takes work or ends: a reply that the agent goes on with by itself can ask while the
// session still starts, and only the owner answers.
func (s *session) awaitStart(ctx context.Context) {
	select {
	case <-s.taking:
	case <-ctx.Done():
	}
}

// agentFollowUp bounds the wait for what the agent does right after an answer: its report that it left Plan mode, or the
// allow rule it writes (learnRules).
const agentFollowUp = contract.AgentFollowUpMs * time.Millisecond

// acceptEditsAfterPlan carries out the answer "Yes, and accept edits" (question reqID): the agent got its own "Yes", which
// takes it to the mode that asks, and goes to Accept edits once it reported that mode.
func (s *session) acceptEditsAfterPlan(reqID string, seen modeSeen) {
	const step = 50 * time.Millisecond
	for range agentFollowUp / step {
		s.mu.Lock()
		named := s.modes.named
		s.mu.Unlock()
		if named != seen.named || s.e.sleep(s.ctx, step) != nil {
			break
		}
	}
	before, done := s.modeTurn()
	<-before
	if err := s.setMode(reqID, contract.AcceptEditsMode); err != nil {
		s.e.log.Info("Accept edits not set after the plan", "sessionId", s.id, "code", string(contract.CodeOf(err)))
	}
	done()
	s.giveBack()
}

func (s *session) askElicitation(ctx context.Context, params json.RawMessage) (contract.AcpCreateElicitationResponse, error) {
	var p struct {
		Mode            string          `json:"mode"`
		Message         string          `json:"message"`
		RequestedSchema json.RawMessage `json:"requestedSchema"`
		ToolCallID      *string         `json:"toolCallId"`
	}
	if json.Unmarshal(params, &p) != nil || (p.Mode != "" && p.Mode != "form") {
		return contract.AcpCreateElicitationResponse(`{"action":"decline"}`), nil
	}
	id := contract.NewID(contract.IDPrefixElicitationRequest, s.e.now())
	s.awaitStart(ctx)
	in, epoch, err := s.openInput("elicitation", id)
	if err != nil {
		return nil, err
	}
	if len(p.RequestedSchema) == 0 {
		p.RequestedSchema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	_ = s.e.emit(s.ctx, s.id, epoch, s.e.event(contract.ElicitationEventKey(id), &contract.ElicitationRequestedData{RequestID: id, Message: p.Message, RequestedSchema: p.RequestedSchema, ToolCallID: p.ToolCallID}))
	go s.sendState()
	ans, ok := s.waitInput(ctx, in, epoch)
	if !ok {
		return nil, context.Canceled
	}
	return contract.AcpCreateElicitationResponse(ans), nil
}

// inputTimeout ends t, which waitInput cut, and releases with continuation input_timeout (modes.md §11).
func (s *session) inputTimeout(t *turn) {
	s.mu.Lock()
	ap := s.agent
	inputs := s.openInputsLocked()
	s.mu.Unlock()
	if ap != nil {
		s.cancelAgent(ap, t)
	}
	s.waitTurn(t, inputs, ap, s.e.d.Timing.AcpCancelWait)
	s.mu.Lock()
	epoch := s.epoch
	if s.turn == t {
		s.turn = nil
	}
	s.turnEnd = s.e.now()
	s.mu.Unlock()
	_ = s.e.emit(s.ctx, s.id, epoch, s.e.event(contract.TurnEndEventKey(t.id), &contract.TurnEndedData{TurnID: t.id, StopReason: contract.TurnEndCancelled}))
	me := s.e.deviceID()
	cut := s.e.now().UnixMilli()
	tid := t.id
	s.releaseWith(contract.Continuation{Needed: true, Reason: contract.ContinuationInputTimeout, TurnState: contract.TurnAwaitingPermission, TurnID: &tid, CutAt: &cut, FromDeviceID: &me}, 0, false)
}

// waitTurn waits at most d for a cancelled turn to end and for the inputs it had open to send
// their *.resolved (CR-30), so those go out before turn.ended and lease.release. A turn whose agent ap
// is gone is over.
func (s *session) waitTurn(t *turn, inputs []*input, ap *agentProc, d time.Duration) bool {
	timer := s.e.d.Clock.NewTimer(d)
	defer timer.Stop()
	var gone <-chan struct{}
	if ap != nil {
		gone = ap.exited
	}
	for _, in := range inputs {
		select {
		case <-in.done:
		case <-timer.C():
			return false
		}
	}
	select {
	case <-t.done:
		return true
	case <-gone:
		return true
	case <-timer.C():
		return false
	}
}

// openInputsLocked lists the open inputs; s.mu is held.
func (s *session) openInputsLocked() []*input {
	out := make([]*input, 0, len(s.inputs))
	for _, in := range s.inputs {
		out = append(out, in)
	}
	return out
}

// cancelTurn handles session.cancel: ACP session/cancel; open inputs are answered cancelled. The
// turn counts as cancelled even when its agent already ended: it then ends cancelled (endTurn).
func (s *session) cancelTurn() {
	s.mu.Lock()
	t, ap := s.turn, s.agent
	if t == nil {
		s.stopped = s.stopped || s.cutReplyWaitsLocked() // one that did not go on here yet does not (goesOnWith)
		s.mu.Unlock()
		return
	}
	t.cancelled.Store(true)
	waits := t.waits
	s.mu.Unlock()
	if ap != nil && !waits { // else its agent has nothing of it yet (gives)
		s.tellStop(t, ap)
	}
}

// cancelAgent tells the agent ap to end the reply t, nil when none is known here. Every session/cancel of the engine is this
// one, but for that of acp.Client when a prompt's context ends. t.stopped says whether the owner wanted it. ap.cancelling can
// be held here (stopDriving), so nothing here stops ap.
func (s *session) cancelAgent(ap *agentProc, t *turn) {
	_ = ap.acp.Cancel(s.id)
}

// tellStop tells the agent to end the reply t. A simple one that does not end it within acpCancelWaitMs loses its process:
// the reply ends cancelled, and a new one serves the session (endTurn). Another one gets the time that it needs, since the
// commands that it keeps for later replies would end with it.
func (s *session) tellStop(t *turn, ap *agentProc) {
	s.cancelAgent(ap, t)
	if !s.ag.simple() {
		return
	}
	timer := s.e.d.Clock.NewTimer(s.e.d.Timing.AcpCancelWait)
	go func() {
		defer timer.Stop()
		select {
		case <-t.done:
		case <-ap.exited:
		case <-timer.C():
			s.e.log.Warn("the agent did not end the reply that was stopped; ending it", "sessionId", s.id)
			s.e.killAgent(ap)
		}
	}()
}

// ---- continuation (handoff.md §11) ----

// continueAfter runs A6 (handoff.md §11 rules 1 and 2) with the cut reply c of a grant, which names the reply that first
// began with its message.
func (s *session) continueAfter(c contract.Continuation) {
	first := ""
	if c.TurnID != nil {
		first = *c.TurnID
	}
	s.goesOnWith(c, c.Prompt, first)
}

// goesOnWith is continueAfter for the reply c to the message p, which first began with the reply first. With no cut reply
// it reports idle. The agent goes on by itself within continuationDetectMs, or gets the Lunafold prompt. With a message,
// the conversation says first whether that one is there: a reply that ended there is dealt with, and a message that is not
// there goes to the agent, once an older reply that the agent goes on with has ended. A reply that ended since this agent
// started is one that it went on with.
func (s *session) goesOnWith(c contract.Continuation, p *contract.QueuedPrompt, first string) {
	c.Prompt = nil // the router has it
	s.mu.Lock()
	ended := s.ended
	s.mu.Unlock()
	// §11 rule 1: with turnState unknown the transcript tail decides; an ended turn needs none.
	if !c.Needed || p == nil && c.TurnState == contract.TurnUnknown && ended {
		s.rests()
		return
	}
	detect, timer := s.watchForBuiltIn()
	defer timer.Stop()
	missing, over := false, false
	if p != nil {
		found, cut, err := s.findMessage(*p, first)
		if err != nil {
			s.releaseWith(c, 0, false)
			return
		}
		if missing, over = !found, found && !cut; over && ended {
			s.rests()
			return
		}
	}
	detected, ok := s.awaitDetect(detect, timer)
	if !ok {
		return
	}
	s.mu.Lock()
	s.detect, s.replacing = nil, false
	if s.phase != phaseReady || s.turn != nil {
		s.mu.Unlock()
		return
	}
	stopped := s.stopped
	s.stopped = false
	if (over || stopped) && !detected {
		s.mu.Unlock()
		s.rests()
		return
	}
	if missing && !stopped {
		s.owed = &contract.Continuation{Prompt: p, TurnID: &first, PendingPaths: c.PendingPaths}
	}
	if missing && !detected {
		s.mu.Unlock()
		s.sendAgain()
		return
	}
	t := s.continuationLocked()
	if !missing {
		t.message, t.first = p, first
	}
	s.mu.Unlock()
	if detected {
		s.runBuiltIn(t, stopped)
		return
	}
	s.runTurn(t, nil, func(error) {}, &c)
}

// sendAgain sends the cut reply's message, which the conversation here does not have, with its pictures and with the
// sentence that asks for a look first (handoff.md §11 rule 7, D-604).
func (s *session) sendAgain() {
	s.mu.Lock()
	c := s.owed
	if c == nil || s.phase != phaseReady || s.turn != nil {
		s.mu.Unlock()
		return // a release took over, and hands the cut reply on
	}
	s.owed = nil
	t := s.continuationLocked()
	t.message, t.first, t.again = c.Prompt, *c.TurnID, true
	s.started[c.Prompt.PromptID] = true
	s.mu.Unlock()
	s.runTurn(t, sentAgain(c.Prompt.Content, c.PendingPaths), func(error) {}, nil)
}

// awaitBuiltIn waits up to continuationDetectMs after session/resume for the agent to start a turn
// by itself (handoff.md §11 rule 2); ok is false when the engine stopped. s.detect stays set, so a
// lease.revoke {turn_end} leaves the release to the caller, which clears it under s.mu.
func (s *session) awaitBuiltIn() (detected, ok bool) {
	detect, timer := s.watchForBuiltIn()
	defer timer.Stop()
	return s.awaitDetect(detect, timer)
}

// watchForBuiltIn starts the wait of awaitBuiltIn, and awaitDetect is the rest of it.
func (s *session) watchForBuiltIn() (<-chan struct{}, contract.Timer) {
	detect := make(chan struct{}, 1)
	s.mu.Lock()
	s.detect = detect
	if s.wentOn { // right after the resume, before this
		s.agentGoesOnLocked()
	}
	s.mu.Unlock()
	return detect, s.e.d.Clock.NewTimer(s.e.d.Timing.ContinuationDetect)
}

func (s *session) awaitDetect(detect <-chan struct{}, timer contract.Timer) (detected, ok bool) {
	if !s.ag.caps().BuiltInContinuation {
		return false, s.ctx.Err() == nil // this kind goes on with nothing by itself
	}
	select {
	case <-detect:
		return true, true
	default: // the time may be over since the search for the message began
	}
	select {
	case <-detect:
		return true, true
	case <-timer.C():
		return false, true
	case <-s.ctx.Done():
		return false, false
	}
}

// continuationLocked makes a new continuation turn the session's turn; s.mu is held.
func (s *session) continuationLocked() *turn {
	t := &turn{id: contract.NewID(contract.IDPrefixTurn, s.e.now()), source: "continuation", done: make(chan struct{})}
	s.turn = t
	s.stopIdleLocked()
	return t
}

// runBuiltIn reports a continuation the agent started by itself and watches it to its end; with
// cancel it sends session/cancel once turn.started is out, so a cut names a turn the router knows.
func (s *session) runBuiltIn(t *turn, cancel bool) {
	if !s.announce(t, nil) {
		s.drop(t)
		return
	}
	s.sendState()
	if cancel {
		s.cancelTurn()
	}
	s.mu.Lock()
	if ap := s.agent; ap != nil {
		ap.told.CompareAndSwap(0, s.e.now().UnixMilli())
	}
	s.mu.Unlock()
	s.watchBuiltIn(t)
}

// builtInStop is the stop reason of a built-in continuation whose transcript shows its end.
func builtInStop(t *turn) string {
	if t.cancelled.Load() {
		return string(contract.TurnEndCancelled)
	}
	return string(contract.TurnEndEndTurn)
}

// watchBuiltIn ends a built-in continuation turn once updates are quiet and the transcript
// shows the turn ended (agents.md §3.4): cancelled when session/cancel went to it. When its agent
// ends first (a crash, or endStuck ended it), the turn ends at once: as above when the transcript
// already shows its end (the next prompt starts an agent), else as one whose agent crashed
// (endTurn): cancelled with a new agent when it was cancelled, else restarted and continued (CR-24).
func (s *session) watchBuiltIn(t *turn) {
	s.mu.Lock()
	ap := s.agent
	s.mu.Unlock()
	gone := make(chan struct{})
	if ap != nil {
		gone = ap.exited
	} else {
		close(gone) // the agent ended already (onAgentExit)
	}
	for {
		tick := s.e.d.Clock.NewTimer(time.Second)
		select {
		case <-s.ctx.Done():
			tick.Stop()
			return
		case <-gone:
			tick.Stop()
			if t.cut.Load() {
				return
			}
			if ts, err := s.ag.Adapter.TurnState(s.ctx, s.id); err == nil && ts == contract.TurnIdle {
				s.dropAgent() // the turn ended before its agent did: nothing to continue or replace
				s.endTurn(t, builtInStop(t), nil)
				return
			}
			s.endTurn(t, "", contract.NewError(contract.CodeAgentCrashed, "the agent process ended during the turn"))
			return
		case <-tick.C():
		}
		s.mu.Lock()
		quiet := s.e.now().Sub(s.lastUpdate) >= 2*time.Second
		cut := t.cut.Load()
		s.mu.Unlock()
		if cut {
			return
		}
		if !quiet {
			continue
		}
		if ts, err := s.ag.Adapter.TurnState(s.ctx, s.id); err == nil && ts == contract.TurnIdle {
			s.endTurn(t, builtInStop(t), nil)
			return
		}
	}
}
