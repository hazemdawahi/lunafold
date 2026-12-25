package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// setModeWait bounds one session/set_mode to the agent (setModeWaitMs): the router holds the next
// prompt until a mode change is answered.
const setModeWait = contract.SetModeWaitMs * time.Millisecond

// planMode is the mode that Claude enters and leaves by itself: going there ends no pick (modes.md §6.1).
const planMode = "plan"

// onSetMode applies the owner's mode change to a running session (stream.md §5, D-143). The ack
// goes out once the agent's own session/set_mode returned. A session that is not running here
// under that lease answers invalid_state: the router then keeps the wish for the next holder. So does
// one whose agent was not opened for the mode, or has a question open (pick), and it goes back for that
// (giveBack). Any other error refuses the mode, and a canonical notice says why.
func (e *Engine) onSetMode(_ context.Context, m *contract.SessionSetModeMsg) (any, error) {
	s := e.session(m.SessionID)
	if s == nil || s.currentEpoch() != m.Epoch {
		if l, ok := e.d.Leases.Lease(m.SessionID); ok && l.Epoch == m.Epoch && l.Kind == contract.RunnerTUI {
			return nil, contract.NewError(contract.CodeOpenInTerminal, "the session is open in a terminal, which keeps its own mode")
		}
		return nil, contract.NewError(contract.CodeInvalidState, "the session does not run here under that lease")
	}
	d := wsclient.NewDeferred()
	before, done := s.modeTurn()
	go func() {
		<-before
		d.Resolve(nil, s.setMode(m.ID, m.AgentModeID))
		done()
		s.giveBack()
	}()
	return d, nil
}

// modeTurn queues a mode change behind the ones that arrived before it: before closes once those
// ended, done ends this one. So two changes in flight (two taps, two viewers) take effect in the
// order the router sent them, and their records reach it in that order; side by side the agent
// could end in the first mode while the router shows the second.
func (s *session) modeTurn() (before <-chan struct{}, done func()) {
	next := make(chan struct{})
	s.mu.Lock()
	prev := s.modeTail
	s.modeTail = next
	s.mu.Unlock()
	if prev == nil {
		prev = make(chan struct{})
		close(prev)
	}
	return prev, func() { close(next) }
}

// setMode changes the agent's mode and reports it; reqID is the id of the session.set_mode message,
// which keys the events of this change (a repeated message repeats them, the router keeps one).
func (s *session) setMode(reqID, mode string) error {
	s.mu.Lock()
	epoch, ready := s.epoch, s.phase == phaseReady
	s.mu.Unlock()
	if !ready || s.ctx.Err() != nil {
		return contract.NewError(contract.CodeInvalidState, "the session is leaving this device")
	}
	var err error = contract.NewError(contract.CodeModeNotAllowed, s.e.modeRefusal(s.ag, mode))
	picked := s.pick(mode)
	if picked {
		err = s.applyMode(reqID, mode)
		if err == nil || contract.IsCode(err, contract.CodeInvalidState) || s.ctx.Err() != nil {
			return err
		}
	}
	s.mu.Lock()
	ready = s.phase == phaseReady
	if picked && s.picked == mode {
		s.picked = "" // the agent did not go: a refused pick is none (modes.md §6.1)
	}
	s.mu.Unlock()
	if !ready {
		return contract.NewError(contract.CodeInvalidState, "the session is leaving this device")
	}
	// Refused: the owner reads why in the session (modes.md §6).
	body := asContractError(err).Body()
	notice, _ := contract.Marshal(map[string]string{"sessionUpdate": "notice", "severity": "warning",
		"title": contract.ModeNotChangedTitle, "description": body.Message})
	_ = s.e.emit(s.ctx, s.id, epoch, s.e.event("notice:"+reqID, &contract.AcpUpdateData{Update: notice, Source: "runner"}))
	return err
}

// applyMode sets the agent's mode to one the session takes; invalid_state when the agent was not opened for it.
func (s *session) applyMode(reqID, mode string) error {
	e := s.e
	ap, err := s.ensureAgent(s.ctx)
	if err != nil {
		return err
	}
	if !ap.serves(mode) {
		s.mu.Lock()
		s.modeWanted = mode // an agent that starts again before the session goes back is opened for it
		s.mu.Unlock()
		return contract.NewError(contract.CodeInvalidState, "the agent here was not opened for that mode; the next one is")
	}
	seen := s.modeCall(1)
	defer s.modeCall(-1)
	ctx, cancel := e.withTimeout(s.ctx, setModeWait)
	err = ap.acp.SetMode(ctx, s.id, mode)
	timedOut := ctx.Err() != nil && s.ctx.Err() == nil
	cancel()
	var refused *contract.ACPError
	switch {
	case err == nil:
	case errors.As(err, &refused):
		return contract.Errorf(contract.CodeInvalidRequest, "The agent does not offer the mode %s.", s.ag.modeName(mode))
	case timedOut:
		return contract.Errorf(contract.CodeUnavailable, "The agent did not answer the change to the mode %s.", s.ag.modeName(mode))
	default:
		return err
	}
	inEffect, recorded := s.modeAfter(seen, mode)
	if inEffect != mode {
		// The adapter reports a mode only when it is not the one asked for (claude-agent-acp 0.118.1
		// setSessionMode: a fallback, or the mode Claude Code names in its answer). The agent's own
		// update is the record of the mode in effect; the change the owner asked for did not happen.
		return contract.Errorf(contract.CodeInvalidRequest, "The agent went to the mode %s, not %s.", s.ag.modeName(inEffect), s.ag.modeName(mode))
	}
	if !recorded {
		// The adapter said nothing, so the device records the change itself.
		s.recordMode(mode, contract.ModeEventKey([]byte(reqID+":"+mode)))
	}
	return nil
}

// modeRefusal is why this device does not take mode from the web for a session of ag, for the owner. A yes of a passkey that the device does
// not know is his own after a new phone, or that of someone who took the router over: the text says both, and what the
// way out costs (auth.md §6).
func (e *Engine) modeRefusal(ag Agent, mode string) string {
	name := ag.modeName(mode)
	if list, own := ag.ownModes(); own {
		if list != nil && len(list) == 0 {
			return ag.name() + " does not start from the web app on your " + e.deviceWord() + ": it has no mode in which it asks you first."
		}
		return "Your " + e.deviceWord() + " does not take " + name + " for " + ag.name() + " from the web app."
	}
	if slices.Contains(contract.OwnerYesModes, mode) && e.d.YesUnknown != nil && e.d.YesUnknown(mode) {
		return "Your " + e.deviceWord() + " does not know the phone or computer you confirmed with, so it does not take " + name +
			". If you did not just confirm, someone else may control your hub. To make it known here, run npx lunafold init --recover on your computer: that signs out every machine, browser and file app."
	}
	return "Your " + e.deviceWord() + " does not take " + name + " from the web app."
}

// ---- the owner's pick of Auto mode or Bypass permissions (modes.md §6.1, D-374, D-375) ----

// pick makes mode the owner's pick for the session, false when this device does not take it from the web. The yes is
// checked under the session's lock: one that ends meanwhile finds the pick (EndYes). Plan ends no pick that the agent
// here is opened for, as when the agent goes to Plan by itself: it comes back to the pick by its own question (D-376).
func (s *session) pick(mode string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.e.covers(s.ag, mode):
		if s.agent != nil && mode != s.modeWanted && slices.ContainsFunc(s.openInputsLocked(), func(in *input) bool { return in.kind == "permission" }) {
			s.agent.opened = "" // no change of the mode answers the open question: this agent counts as closed, so the reply is cut there
		}
		s.picked, s.planned = mode, false
	case !s.e.modeAllowed(s.ag, mode):
		return false
	case mode == planMode && (s.agent == nil || s.agent.opened == s.picked):
		s.planned = true
	default:
		s.picked = ""
	}
	return true
}

// takes reports whether the session may be in mode: this device takes it from the web, or the owner picked it here.
func (s *session) takes(mode string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.takesLocked(mode)
}

func (s *session) takesLocked(mode string) bool {
	return s.e.modeAllowed(s.ag, mode) || mode != "" && mode == s.picked
}

// straysLocked reports whether an agent that went to mode by itself is put back: the session may not be in it, or the
// owner put the session into Plan and nobody but him leads it back into his pick. s.mu is held.
func (s *session) straysLocked(mode string) bool {
	if list, own := s.ag.ownModes(); own && list == nil {
		return false // no mode is asked of it, so there is none to put it back into
	}
	return !s.takesLocked(mode) || s.planned && mode == s.picked
}

// waitsLocked reports whether the pick waits for another agent, since the running one was not opened for it; s.mu is held.
func (s *session) waitsLocked() bool { return s.agent != nil && !s.agent.serves(s.picked) }

// cutsLocked reports whether the running reply is cut at a permission question, since the owner's pick waits; not while
// an elicitation is open, which is never cut. s.mu is held.
func (s *session) cutsLocked() bool {
	for _, in := range s.inputs {
		if in.kind == "elicitation" {
			return false
		}
	}
	return s.phase == phaseReady && s.turn != nil && s.waitsLocked()
}

// leavesLocked is the reason for which the session goes back once no reply runs, nil when it stays: a lease.revoke
// {turn_end}, or an agent that was not opened for exactly the owner's pick, so that the next one is. A session in which
// no prompt ran keeps its agent: no other could resume it. One whose next prompt asks (asksNext) goes back too, once nothing
// waits of the cut reply that it came with. s.mu is held.
func (s *session) leavesLocked() *contract.ContinuationReason {
	asks := s.asks && (s.cutDone || !s.cutReplyWaitsLocked())
	if s.revokeEnd == nil && (asks || s.agent != nil && s.agent.opened != s.picked && !s.unprompted) {
		none := contract.ContinuationNone
		return &none
	}
	return s.revokeEnd
}

// giveBack returns the session to the router when its agent is not the one that the owner's pick needs: at once when
// it rests; in a reply at the permission question that is open, with the reply cut, which goes on under the next agent.
// Else askPermission does it at the next question, or endTurn.
func (s *session) giveBack() {
	s.mu.Lock()
	leaves, cuts := s.leavesLocked(), s.cutsLocked() && len(s.inputs) > 0
	rests := s.restsLocked()
	s.mu.Unlock()
	switch {
	case rests && leaves != nil:
		s.release(*leaves, 0, false)
	case cuts:
		s.release(contract.ContinuationAgentRestarted, 0, true)
	}
}

// EndYes ends every pick of Auto mode and Bypass permissions that this device takes no more: the owner took his yes back,
// it counts here no more (auth.md §4.5), or the laptop's own list leaves the mode out now (config.md §1). The sessions
// leave these modes at once, also during a reply; it does not wait for their agents.
func (e *Engine) EndYes() {
	e.mu.Lock()
	sessions := make([]*session, 0, len(e.sessions))
	for _, s := range e.sessions {
		sessions = append(sessions, s)
	}
	e.mu.Unlock()
	for _, s := range sessions {
		s.endPick()
	}
}

// endPick ends the session's pick, if it has one that this device takes no more. One that still starts leaves the mode at
// the end of its start (acquire, create).
func (s *session) endPick() {
	s.mu.Lock()
	ends := s.picked != "" && !s.e.covers(s.ag, s.picked)
	leaves := ends && s.phase == phaseReady
	if ends {
		s.picked = ""
	}
	s.mu.Unlock()
	if leaves {
		go s.leaveYes()
	}
}

// leaveYes puts the agent into the mode that asks, as a change the device made, and gives the session back, so that its
// next agent is closed. An agent that does not go is stopped, and its reply goes on under that next one.
func (s *session) leaveYes() {
	before, done := s.modeTurn()
	<-before
	err := s.applyMode("resume:"+contract.NewULID(s.e.now()), contract.DefaultSessionMode)
	done()
	if err != nil && s.ctx.Err() == nil {
		s.e.log.Warn("the agent did not leave the mode of the owner's yes; it is stopped", "sessionId", s.id, "code", string(contract.CodeOf(err)))
		s.release(contract.ContinuationAgentRestarted, 0, true)
		return
	}
	s.giveBack()
}

// modeCall counts the session/set_mode calls under way, so that the agent's own updates during one are not taken for a
// change it made by itself (leaveMode), and returns the updates seen so far.
func (s *session) modeCall(n int) (seen modeSeen) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.modeCalls += n
	return s.modes
}

// modeAfter is the mode the agent is in after it answered a session/set_mode to asked, and whether an update of its own
// recorded that mode during the call; the mode becomes the lease's. The agent names a mode in a current_mode_update (one
// it went to instead, or a late report of an earlier one) and in the config option of every change it makes: the last
// one named counts.
func (s *session) modeAfter(seen modeSeen, asked string) (inEffect string, recorded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inEffect = asked
	if s.modes.named != seen.named {
		inEffect = s.modes.now
	}
	s.modeWanted = inEffect
	return inEffect, s.modes.updates != seen.updates && s.modes.recorded == inEffect
}

// recordMode makes the canonical current_mode_update of a mode the device set (agents.md §2.4).
func (s *session) recordMode(mode, key string) {
	u, _ := contract.Marshal(map[string]string{"sessionUpdate": "current_mode_update", "currentModeId": mode})
	s.update(u, key)
}

// askMode sends session/set_mode, and once more when the agent did not answer in time: it is busy starting.
func (e *Engine) askMode(ctx context.Context, ap *agentProc, sid, mode string) error {
	for again := false; ; again = true {
		cctx, cancel := e.withTimeout(ctx, setModeWait)
		err := ap.acp.SetMode(cctx, sid, mode)
		late := cctx.Err() != nil && ctx.Err() == nil
		cancel()
		if err == nil || !late || again {
			return err
		}
		e.log.Info("the agent did not answer session/set_mode; asking once more", "sessionId", sid)
	}
}

// ensureMode puts an agent that resumed the session, or went to a mode by itself, into the session's mode before any
// prompt runs in another (D-343): pick, the mode of this lease; else the mode the agent reports when this device takes it
// from the web; else fallbackMode. An adapter resumes in the mode of the transcript's last reply, not in one set after it
// (adapter issue #1842), so a chat last used in Auto in a terminal comes back in Auto. An agent that reports another
// mode, or none, is set to it; the set is recorded as a session.set_mode's is (applyMode), unless the router knows the
// mode as this lease's. A failed set is resume_failed: no prompt runs in a mode this device does not take. A mode of the
// owner's yes stops nothing: when the yes ended meanwhile the session goes to the mode that asks, and where the agent
// does not go to it (a settings file can turn it off) it goes on as without a pick.
func (s *session) ensureMode(ctx context.Context, ap *agentProc, pick, reported string, known bool) error {
	e := s.e
	wanted := pick
	list, own := s.ag.ownModes()
	switch taken := s.takes(wanted); {
	case own && list == nil:
		return nil // an agent without modes
	case own:
		if !taken || wanted == "" {
			wanted, known = s.ownMode(ctx, reported)
		}
	case !taken && (slices.Contains(contract.OwnerYesModes, wanted) || slices.Contains(contract.AskFirstAgentModes, wanted)):
		// The owner's pick until his yes ended, or his Plan, which this device's own list leaves out: neither leads into the
		// mode that a transcript names, or back into the pick under that Plan.
		wanted, known = contract.DefaultSessionMode, false
	case !taken:
		wanted, known = reported, false
		if !s.takes(reported) {
			wanted = s.fallbackMode(ctx)
		}
	}
	record := func() {
		s.recordMode(wanted, contract.ModeEventKey([]byte("resume:"+contract.NewULID(e.now())+":"+wanted)))
	}
	if reported == wanted {
		if !known && wanted != s.grantMode && slices.Contains(contract.OwnerYesModes, s.grantMode) {
			record() // the router shows a mode that the session is not in here (stream.md §5, pickedModeId)
		}
		return nil
	}
	ofTheYes := slices.Contains(contract.OwnerYesModes, wanted)
	seen := s.modeCall(1)
	defer s.modeCall(-1)
	if err := e.askMode(ctx, ap, s.id, wanted); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		e.log.Warn("session/set_mode failed", "sessionId", s.id, "mode", wanted, "error", err.Error())
		var refused *contract.ACPError
		if ofTheYes && errors.As(err, &refused) {
			return s.ensureMode(ctx, ap, "", reported, false)
		}
		return modeNotTaken(s.ag, contract.CodeResumeFailed, wanted)
	}
	inEffect, recorded := s.modeAfter(seen, wanted)
	switch {
	case !s.takes(inEffect):
		if inEffect != wanted {
			pick = "" // the agent went elsewhere by itself; else the yes ended while it went there
		}
		if ofTheYes {
			return s.ensureMode(ctx, ap, pick, inEffect, false)
		}
		return modeNotTaken(s.ag, contract.CodeResumeFailed, wanted)
	case recorded || inEffect != wanted:
	case known:
		// The session was in this mode under this lease before, or the grant named it as the owner's pick: only the
		// snapshot changes.
		s.mu.Lock()
		s.snapshot.AgentModes = contract.Some(withCurrentMode(s.snapshot.AgentModes, wanted))
		s.mu.Unlock()
	default:
		record()
	}
	return nil
}

// modeNotTaken is the error of an agent that did not go to a mode before its first prompt.
func modeNotTaken(ag Agent, code contract.ErrorCode, mode string) error {
	return contract.Errorf(code, "The agent did not go to the mode %s, so nothing ran.", ag.modeName(mode))
}

// fallbackMode is the mode of a session whose agent resumed in one this device does not take, or named none: the
// session's last mode when this device ran it last, which a transcript does not hold until a prompt ran in it; on a
// machine Accept edits after Auto or Bypass permissions, where its edits needed no question either, so that a session
// goes on when a lid closes (on a laptop that mode needs the owner's passkey); else the mode that asks (D-343).
func (s *session) fallbackMode(ctx context.Context) string {
	e := s.e
	if s.lastHolder && s.grantMode != "" && e.modeAllowed(s.ag, s.grantMode) {
		return s.grantMode
	}
	if e.d.Role == contract.DeviceMachine && slices.Contains(contract.OwnerYesModes, s.ag.Adapter.SessionMode(ctx, s.id)) {
		return contract.AcceptEditsMode
	}
	return contract.DefaultSessionMode
}

// leaveMode puts an agent that went by itself to a mode this device does not take (a hook's answer can ask for one) back
// into the lease's. One that does not go is stopped with the reply it runs.
func (s *session) leaveMode() {
	before, done := s.modeTurn()
	<-before
	defer done()
	s.mu.Lock()
	ap, now, pick, ready := s.agent, s.modes.now, s.modeWanted, s.phase == phaseReady
	strays := s.straysLocked(now)
	s.mu.Unlock()
	if !ready || ap == nil || !strays {
		return
	}
	s.e.log.Warn("the agent went to a mode this device does not take from the web", "sessionId", s.id, "mode", now)
	if err := s.ensureMode(s.ctx, ap, pick, now, false); err != nil && s.ctx.Err() == nil {
		s.e.sessionError(s.ctx, s.id, s.currentEpoch(), err)
		s.release(contract.ContinuationNone, 0, true)
	}
}

// noteStart records the modes ({currentModeId, availableModes}) and the config options of a
// session/new or session/resume result in the snapshot, so viewers and the router know what the
// agent offers, and returns the agent's current mode ("" when it named none).
func (s *session) noteStart(result json.RawMessage) string {
	var r struct {
		Modes         json.RawMessage                   `json:"modes"`
		ConfigOptions []contract.AcpSessionConfigOption `json:"configOptions"`
	}
	_ = json.Unmarshal(result, &r) // options of another shape count as none
	mode := currentMode(result)
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.ConfigOptions != nil {
		s.noteOptionsLocked(r.ConfigOptions)
	}
	if mode != "" {
		s.snapshot.AgentModes = contract.Some(contract.AcpSessionModeState(r.Modes))
	}
	return mode
}

// currentMode is the mode that a session/new or session/resume result names; "" when it names none.
func currentMode(result json.RawMessage) string {
	var r struct {
		Modes struct {
			CurrentModeID string `json:"currentModeId"`
		} `json:"modes"`
	}
	if json.Unmarshal(result, &r) != nil {
		return ""
	}
	return r.Modes.CurrentModeID
}

// modeOption is the session's mode in the config options of an agent (ACP category "mode"); "" when they hold none.
func modeOption(options json.RawMessage) string {
	var list []struct {
		Category     string `json:"category"`
		CurrentValue any    `json:"currentValue"`
	}
	if json.Unmarshal(options, &list) != nil {
		return ""
	}
	for _, o := range list {
		if mode, ok := o.CurrentValue.(string); ok && o.Category == "mode" {
			return mode
		}
	}
	return ""
}
