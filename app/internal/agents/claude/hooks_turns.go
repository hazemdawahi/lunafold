package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// turnEndWaitMax caps the wait for the transcript after Stop, StopFailure and Interrupt
// ("at most 5 s", agents.md §3.4).
const turnEndWaitMax = 5 * time.Second

// Guard texts (agents.md §4.4).

// GuardElsewhere is the text when the session runs on another device.
func GuardElsewhere(device, sessionID string) string {
	return "Lunafold: this session is running on " + device + ". Exit, then run \"lunafold claude --resume " +
		sessionID + "\" to continue here."
}

// GuardCloud is the text when the cloud machine has the session (lease_held with holderKind machine,
// also with no lease held, modes.md §1). It says "on", not "running": the machine may be stopped.
func GuardCloud(sessionID string) string {
	return "Lunafold: this session is on the cloud machine. To switch it to this laptop, use \"Switch to laptop\" on the web page, or exit and run \"lunafold claude --resume " +
		sessionID + "\"."
}

// GuardStale is the text for a terminal whose copy is out of date.
func GuardStale(device, sessionID string) string {
	return "Lunafold: this session continued on " + device +
		" while this terminal was open, so this copy is out of date. Exit, then run \"lunafold claude --resume " +
		sessionID + "\"."
}

// GuardReturning replaces GuardStale while the session comes back into the wrapped terminal: the
// wrapper restarts claude with the session's latest work by itself.
func GuardReturning(device string) string {
	return "Lunafold: this session continued on " + device + "; continuing here with its work."
}

// GuardCloudMode is the text for mode_forbids, which only a router older than D-451 sends.
const GuardCloudMode = "Lunafold is in cloud mode, so sessions run on the cloud machine. Use the web page, or run \"lunafold mode laptop\"."

func replyJSON(v any) contract.HookReply {
	raw, err := contract.Marshal(v)
	if err != nil {
		return contract.HookReply{}
	}
	s := string(raw)
	return contract.HookReply{Stdout: &s}
}

type hookSpecific struct {
	HookEventName            string          `json:"hookEventName"`
	SuppressOriginalPrompt   bool            `json:"suppressOriginalPrompt,omitempty"`
	PermissionDecision       string          `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string          `json:"permissionDecisionReason,omitempty"`
	Decision                 *permissionDecn `json:"decision,omitempty"`
}

type permissionDecn struct {
	Behavior           string          `json:"behavior"`
	UpdatedPermissions json.RawMessage `json:"updatedPermissions,omitempty"`
	Message            string          `json:"message,omitempty"`
}

func promptBlocked(guard string) contract.HookReply {
	return replyJSON(struct {
		Decision string       `json:"decision"`
		Reason   string       `json:"reason"`
		Specific hookSpecific `json:"hookSpecificOutput"`
	}{"block", guard, hookSpecific{HookEventName: "UserPromptSubmit", SuppressOriginalPrompt: true}})
}

func toolDenied(guard string) contract.HookReply {
	return replyJSON(struct {
		Continue   bool         `json:"continue"`
		StopReason string       `json:"stopReason"`
		Specific   hookSpecific `json:"hookSpecificOutput"`
	}{false, guard, hookSpecific{HookEventName: "PreToolUse", PermissionDecision: "deny", PermissionDecisionReason: guard}})
}

func permissionReply(d permissionDecn) contract.HookReply {
	return replyJSON(struct {
		Specific hookSpecific `json:"hookSpecificOutput"`
	}{hookSpecific{HookEventName: "PermissionRequest", Decision: &d}})
}

func systemMessage(text string) contract.HookReply {
	return replyJSON(struct {
		SystemMessage string `json:"systemMessage"`
	}{text})
}

// scheduledPrompt are the UserPromptSubmit sources of a prompt that a schedule or a loop sent, not the owner (push.md §1).
var scheduledPrompt = map[string]bool{"loop_wakeup": true, "schedule_wakeup": true, "poll_event": true, "system": true}

// startTurn emits turn.started {source: terminal} and state running (after the reply, in order). Epoch 0: no lease yet, so
// they wait for one (typedGoesOn).
func (h *HookHandler) startTurn(in *hookInput, epoch int64) {
	now := h.d.Clock.Now()
	turnID := contract.NewID("trn_", now)
	scheduled := scheduledPrompt[in.Source]
	if s := h.session(in.SessionID, true); s != nil {
		h.mu.Lock()
		s.turnID, s.turnEpoch, s.turnBegan, s.rests, s.scheduled = turnID, epoch, now, false, scheduled
		h.mu.Unlock()
	}
	if epoch > 0 {
		h.sayStarted(in.SessionID, turnID, now, scheduled, epoch)
	}
}

func (h *HookHandler) sayStarted(sid, turnID string, now time.Time, scheduled bool, epoch int64) {
	h.enqueue(sid, func(ctx context.Context) {
		ev, err := contract.NewEvent(contract.TurnStartEventKey(turnID), now.UnixMilli(),
			contract.TurnStartedData{TurnID: turnID, Source: "terminal", Scheduled: scheduled})
		if err == nil {
			_, _ = h.d.Events.Canonical(ctx, sid, epoch, []contract.CanonicalEventInput{ev})
		}
		h.stateMsg(ctx, sid, epoch, contract.HolderRunning, &turnID)
	})
}

// turnGoesOn moves the running turn to the lease granted in its middle, after a sleep took the one before: the router
// learns that the reply runs again, or what its terminal still asks, and takes its end.
func (h *HookHandler) turnGoesOn(sessionID string, epoch int64) {
	h.mu.Lock()
	s := h.sessions[sessionID]
	runs := s != nil && s.turnID != ""
	if runs {
		s.turnEpoch = epoch
	}
	if s != nil && len(s.asks) > 0 {
		h.sayAskedLocked(sessionID, s, epoch)
		runs = false
	}
	h.mu.Unlock()
	if runs {
		h.enqueue(sessionID, func(ctx context.Context) { h.sendState(ctx, sessionID, epoch, contract.HolderRunning) })
	}
}

// endTurn emits turn.ended and state idle once the transcript is quiet (agents.md §3.4).
func (h *HookHandler) endTurn(ctx context.Context, in *hookInput, reason contract.TurnEndReason, errBody *contract.ErrorBody) {
	if h.backgroundOnly() {
		h.typedEnd(ctx, in, reason, errBody)
		return
	}
	sid := in.SessionID
	h.resolveAsks(sid)
	s := h.session(sid, false)
	if s == nil {
		return
	}
	h.mu.Lock()
	turnID, epoch, began := s.turnID, s.turnEpoch, s.turnBegan
	s.turnID, s.turnEpoch, s.rests = "", 0, true
	if turnID == "" {
		epoch = s.attachEpoch // nobody here saw it begin: its prompt came without a connection, or before this daemon
	}
	h.mu.Unlock()
	transcript := in.TranscriptPath
	h.enqueue(sid, func(ctx context.Context) {
		if transcript == "" {
			if f, err := h.d.Adapter.Locate(ctx, sid); err == nil {
				transcript = f.Transcript
			}
		}
		h.waitQuiet(ctx, transcript)
		if turnID != "" {
			ev, err := contract.NewEvent(contract.TurnEndEventKey(turnID), h.d.Clock.Now().UnixMilli(),
				contract.TurnEndedData{TurnID: turnID, StopReason: reason, Error: errBody})
			if err == nil {
				_, _ = h.d.Events.Canonical(ctx, sid, epoch, []contract.CanonicalEventInput{ev})
			}
		}
		if e := h.stateEpoch(sid, epoch); e > 0 {
			h.stateMsg(ctx, sid, e, contract.HolderIdle, nil)
		}
		if errBody != nil && errBody.Code == contract.CodeAgentAuthFailed && h.d.OnAuthFailed != nil {
			h.d.OnAuthFailed(sid)
		}
		if turnID != "" && reason == contract.TurnEndEndTurn && h.d.OnReply != nil {
			h.d.OnReply(began)
		}
	})
}

// waitQuiet waits until the file's size and mtime stay unchanged for h.quiet, at most h.quietMax.
func (h *HookHandler) waitQuiet(ctx context.Context, p string) {
	if p == "" {
		return
	}
	stamp := func() (int64, int64) {
		st, err := os.Stat(p)
		if err != nil {
			return -1, 0
		}
		return st.Size(), st.ModTime().UnixNano()
	}
	start := time.Now()
	size, mt := stamp()
	since := time.Now()
	for time.Since(start) < h.quietMax {
		select {
		case <-ctx.Done():
			return
		case <-time.After(h.pollEvery):
		}
		s2, m2 := stamp()
		if s2 != size || m2 != mt {
			size, mt, since = s2, m2, time.Now()
			continue
		}
		if time.Since(since) >= h.quiet {
			return
		}
	}
}

// stateEpoch is the epoch to send a session's state under: that of the lease held here. While the connection is gone the
// lease is only suspended (modes.md §5.5), and it is under, the one that the turn or the ask had: Events holds the state
// back until the router has confirmed the lease, and drops it with a lease that ends. 0: no lease, so nothing to send.
func (h *HookHandler) stateEpoch(sessionID string, under int64) int64 {
	if e, ok := h.d.Oracle.Held(sessionID); ok {
		return e
	}
	if _, ended := h.d.Oracle.LastHolder(sessionID); ended {
		return 0
	}
	return under
}

// epochNow is stateEpoch with the lease that the session's terminal had last.
func (h *HookHandler) epochNow(sessionID string) int64 {
	h.mu.Lock()
	var last int64
	if s := h.sessions[sessionID]; s != nil {
		last = s.attachEpoch
	}
	h.mu.Unlock()
	return h.stateEpoch(sessionID, last)
}

// sendState sends session.state with the current turn.
func (h *HookHandler) sendState(ctx context.Context, sessionID string, epoch int64, state contract.HolderState) {
	h.stateMsg(ctx, sessionID, epoch, state, h.turn(sessionID))
}

// Turn is the reply that runs in the session's terminal, "" when the last one was seen to end. known: false when neither was
// seen here, as after a start of the daemon in the middle of a reply.
func (h *HookHandler) Turn(sessionID string) (turnID string, known bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sessionID]
	if s == nil {
		return "", false
	}
	return s.turnID, s.turnID != "" || s.rests
}

// turn is the id of the session's terminal turn, nil when none runs.
func (h *HookHandler) turn(sessionID string) *string {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sessionID]
	if s == nil || s.turnID == "" {
		return nil
	}
	t := s.turnID
	return &t
}

func (h *HookHandler) stateMsg(ctx context.Context, sessionID string, epoch int64, state contract.HolderState, turn *string) {
	_ = h.d.Events.State(ctx, contract.SessionStateMsg{SessionID: sessionID, Epoch: epoch, State: state, TurnID: turn})
}

// turnError builds the turn.ended error of StopFailure. Claude Code names the error's type (agents.md §4.1); only for a
// type this version does not know the words decide. Authentication failures get agent_auth_failed (CR-18): signing in
// helps with those, and not with a bill.
func turnError(errRaw, details json.RawMessage) *contract.ErrorBody {
	typ := rawString(errRaw)
	msg := typ
	if msg == "" && len(errRaw) > 0 && string(errRaw) != "null" {
		var obj struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		if json.Unmarshal(errRaw, &obj) == nil {
			msg = strings.TrimSpace(obj.Type + " " + obj.Message)
		}
	}
	if d := rawString(details); d != "" {
		msg = strings.TrimSpace(msg + ": " + d)
	} else if len(details) > 0 && string(details) != "null" {
		msg = strings.TrimSpace(msg + ": " + string(details))
	}
	if msg == "" {
		msg = "the turn failed"
	}
	var auth, busy bool
	switch typ {
	case "authentication_failed", "oauth_org_not_allowed", "account_on_hold", "cloud_credential_error":
		auth = true
	case "rate_limit", "server_error":
		busy = true
	case "billing_error", "invalid_request", "model_not_found", "max_output_tokens", "unknown":
	default:
		low := strings.ToLower(msg)
		auth = strings.Contains(low, "auth") || strings.Contains(low, "401") || strings.Contains(low, "403")
		busy = strings.Contains(low, "rate") || strings.Contains(low, "overload") || strings.Contains(low, "529") ||
			strings.Contains(low, "server") || strings.Contains(low, "500")
	}
	body := &contract.ErrorBody{Code: contract.CodeInternal, Message: msg}
	switch {
	case auth:
		body.Code = contract.CodeAgentAuthFailed
	case busy:
		body.Code, body.Retryable = contract.CodeUnavailable, true
	}
	return body
}

// Permission relay (agents.md §4.1, SHOULD).

var permissionOptionsAll = []json.RawMessage{
	json.RawMessage(`{"optionId":"allow-once","name":"Allow once","kind":"allow_once"}`),
	json.RawMessage(`{"optionId":"allow-always","name":"Allow always","kind":"allow_always"}`),
	json.RawMessage(`{"optionId":"reject","name":"Reject","kind":"reject_once"}`),
}

func permissionOptions(always bool) []contract.AcpPermissionOption {
	if always {
		return []contract.AcpPermissionOption{permissionOptionsAll[0], permissionOptionsAll[1], permissionOptionsAll[2]}
	}
	return []contract.AcpPermissionOption{permissionOptionsAll[0], permissionOptionsAll[2]}
}

type permToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	Locations  []location      `json:"locations"`
	Content    []any           `json:"content"`
}

func permissionToolCall(id, name string, input json.RawMessage) contract.AcpToolCallUpdate {
	u := toolCall(block{ID: id, Name: name, Input: input})
	raw, _ := contract.Marshal(permToolCall{ToolCallID: u.ToolCallID, Title: u.Title, Kind: u.Kind, Status: "pending",
		RawInput: u.RawInput, Locations: u.Locations, Content: u.Content})
	return raw
}

func nonEmptyArray(raw json.RawMessage) bool {
	var arr []json.RawMessage
	return json.Unmarshal(raw, &arr) == nil && len(arr) > 0
}

func (h *HookHandler) permissionRequest(ctx context.Context, in *hookInput) contract.HookReply {
	if !h.managed(ctx, in) {
		return contract.HookReply{}
	}
	sid := in.SessionID
	id, real := h.toolCallID(in)
	switch in.ToolName {
	case "AskUserQuestion":
		h.askInTerminal(ctx, in, contract.TerminalAskQuestion, id, real)
		return contract.HookReply{}
	case "ExitPlanMode":
		h.askInTerminal(ctx, in, contract.TerminalAskPlan, id, real)
		return contract.HookReply{}
	}
	epoch := h.epochNow(sid)
	if epoch == 0 || h.d.Permissions == nil {
		h.askInTerminal(ctx, in, contract.TerminalAskPermission, id, real)
		return contract.HookReply{}
	}
	s := h.session(sid, true)
	always := nonEmptyArray(in.PermissionSuggestions)
	askCtx, cancel := context.WithTimeout(ctx, contract.HookPermissionTimeoutS*time.Second)
	defer cancel()
	watch, unwatch := context.WithCancel(h.exits)
	ask := &pendingAsk{toolCallID: id, under: epoch, cancel: func() { cancel(); unwatch() }}
	h.mu.Lock()
	h.openLocked(sid, s, ask)
	h.mu.Unlock()
	result := "" // no id to look for: another tool's result says nothing about this ask
	if real {
		result = toolResultKey + id + `"`
	}
	h.watchAnswer(watch, in, h.listedPID(ctx, sid), result, ask)
	outcome, err := h.d.Permissions.Ask(askCtx, sid, epoch, permissionToolCall(id, in.ToolName, in.ToolInput),
		permissionOptions(always))
	if err == nil {
		if d := decision(outcome, in.PermissionSuggestions, always); d != nil {
			if !h.answered(sid, ask, contract.HolderRunning, false) {
				return contract.HookReply{} // the terminal was first
			}
			return permissionReply(*d)
		}
	}
	if ctx.Err() != nil {
		h.hookGone(sid, ask)
		return contract.HookReply{}
	}
	ended := contract.IsCode(err, contract.CodeNotLeaseHolder) || contract.IsCode(err, contract.CodeStaleEpoch)
	if !h.leftToTerminal(sid, ask, !ended) || !ended {
		return contract.HookReply{}
	}
	if guard, refused := h.leaseAgain(ctx, s, sid); refused {
		h.drop(sid, ask)
		return permissionReply(permissionDecn{Behavior: "deny", Message: guard})
	}
	return contract.HookReply{}
}

// decision is what a viewer's outcome tells Claude; nil: nothing was chosen.
func decision(outcome contract.AcpRequestPermissionOutcome, suggestions json.RawMessage, always bool) *permissionDecn {
	var sel struct {
		Outcome  string `json:"outcome"`
		OptionID string `json:"optionId"`
	}
	if json.Unmarshal(outcome, &sel) != nil || sel.Outcome != "selected" {
		return nil
	}
	switch sel.OptionID {
	case "allow-once":
		return &permissionDecn{Behavior: "allow"}
	case "allow-always":
		d := &permissionDecn{Behavior: "allow"}
		if always {
			d.UpdatedPermissions = suggestions
		}
		return d
	case "reject":
		return &permissionDecn{Behavior: "deny", Message: "Denied in Lunafold"}
	}
	return nil
}

// rememberTool keeps recent PreToolUse ids so a PermissionRequest (which has no tool_use_id) gets
// the tool call's id.
func (h *HookHandler) rememberTool(in *hookInput) {
	if in.ToolUseID == "" {
		return
	}
	s := h.session(in.SessionID, true)
	h.mu.Lock()
	defer h.mu.Unlock()
	s.tools = append(s.tools, toolSeen{fingerprint: toolFingerprint(in.ToolName, in.ToolInput), id: in.ToolUseID})
	if len(s.tools) > toolsKept {
		s.tools = s.tools[len(s.tools)-toolsKept:]
	}
}

func toolFingerprint(name string, input json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, input) != nil {
		b.Reset()
		b.Write(input)
	}
	return name + "\x00" + b.String()
}

// toolCallID is the id of the matching PreToolUse (real = true), else a generated one. Of the same call twice at once the
// older one asks first: with the newer id, the result of the first would close the question of the second.
func (h *HookHandler) toolCallID(in *hookInput) (string, bool) {
	fp := toolFingerprint(in.ToolName, in.ToolInput)
	s := h.session(in.SessionID, false)
	if s == nil {
		return contract.NewID("lf_perm_", h.d.Clock.Now()), false
	}
	var ids []string
	h.mu.Lock()
	for _, t := range s.tools {
		if t.fingerprint == fp {
			ids = append(ids, t.id)
		}
	}
	h.mu.Unlock()
	if len(ids) == 0 {
		return contract.NewID("lf_perm_", h.d.Clock.Now()), false
	}
	for len(ids) > 1 && addedSince(in.TranscriptPath, 0, toolResultKey+ids[0]+`"`) {
		ids = ids[1:] // that one ran without a question
	}
	h.mu.Lock()
	s.tools = slices.DeleteFunc(s.tools, func(t toolSeen) bool { return t.id == ids[0] })
	h.mu.Unlock()
	return ids[0], true
}

// terminalAsk is what waits in the session for its terminal alone; "": nothing. Handler.mu is held.
func (s *hookSession) terminalAsk() contract.TerminalAsk {
	for _, a := range s.asks {
		if a.kind != "" && a.hookGone.IsZero() {
			return a.kind
		}
	}
	return ""
}

// take takes ask out of what waits in the session; false: it is over already. Handler.mu is held.
func (s *hookSession) take(ask *pendingAsk) bool {
	if s == nil {
		return false
	}
	i := slices.Index(s.asks, ask)
	if i >= 0 {
		s.asks = slices.Delete(s.asks, i, i+1)
	}
	return i >= 0
}

// openLocked adds ask to what waits in the session, and says so. h.mu is held. It takes the place of what may be over
// already: a prompt that only a notification told of, and a question whose hook is gone.
func (h *HookHandler) openLocked(sessionID string, s *hookSession, ask *pendingAsk) {
	s.asks = slices.DeleteFunc(s.asks, func(a *pendingAsk) bool {
		over := !a.hookGone.IsZero() || a.toolCallID == "" && a.kind == contract.TerminalAskPermission
		if over {
			a.cancel()
		}
		return over
	})
	s.asks = append(s.asks, ask)
	s.askedUnder = 0
	h.sayAskedLocked(sessionID, s, ask.under)
}

// sayAskedLocked queues that the session waits for an answer, and for what in its terminal; once for each epoch, unless
// what waits has changed. h.mu is held, so that the turn's end has the last word.
func (h *HookHandler) sayAskedLocked(sessionID string, s *hookSession, epoch int64) {
	if s.askedUnder == epoch {
		return
	}
	s.askedUnder = epoch
	kind := s.terminalAsk()
	h.enqueue(sessionID, func(ctx context.Context) {
		_ = h.d.Events.State(ctx, contract.SessionStateMsg{SessionID: sessionID, Epoch: epoch, State: contract.HolderAwaitingPermission,
			TurnID: h.turn(sessionID), TerminalAsk: kind})
	})
}

// resolveAsks ends all that is asked in the session: the terminal (or the end of the turn) answered it.
func (h *HookHandler) resolveAsks(sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[sessionID]; s != nil {
		for _, ask := range s.asks {
			h.finishAsk(sessionID, ask)
		}
		s.asks = nil
	}
}

// finishAsk closes ask, which the terminal took. A relayed request closes before the session goes on: the session's queue
// waits until the router has its end, and nobody else does.
func (h *HookHandler) finishAsk(sessionID string, ask *pendingAsk) {
	if ask.kind != "" {
		ask.cancel()
		return
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		defer ask.cancel()
		_ = h.d.Permissions.Resolve(sessionID, ask.toolCallID, "terminal")
	}()
	h.enqueue(sessionID, func(ctx context.Context) {
		select {
		case <-closed:
		case <-ctx.Done():
		}
	})
}

// drop ends ask without a word: another device has the session.
func (h *HookHandler) drop(sessionID string, ask *pendingAsk) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessions[sessionID].take(ask) {
		ask.cancel()
	}
}

// hookGone notes that the hook of ask ended without an answer of it, which closed its request: the terminal took the
// answer, or Claude Code ended a hook that waited too long. While more is asked, nothing tells which of them it was.
func (h *HookHandler) hookGone(sessionID string, ask *pendingAsk) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sessionID]
	if !s.take(ask) {
		return
	}
	if len(s.asks) > 0 {
		ask.cancel()
		return
	}
	s.asks = append(s.asks, ask)
	ask.kind, ask.hookGone = contract.TerminalAskPermission, time.Now()
}

// leftToTerminal makes ask one that only the terminal can answer, since its hook gives no decision (modes.md §5.5, D-685);
// say: the session's lease is still the one it was asked under, so the router hears of it now. False: ask is over.
func (h *HookHandler) leftToTerminal(sessionID string, ask *pendingAsk, say bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sessionID]
	if s == nil || !slices.Contains(s.asks, ask) {
		return false
	}
	ask.kind = contract.TerminalAskPermission
	s.askedUnder = 0
	if e := h.stateEpoch(sessionID, ask.under); say && e > 0 {
		h.sayAskedLocked(sessionID, s, e)
	}
	return true
}

// askInTerminal reports what only the terminal can answer (agents.md §4.1, D-367): the session waits, with kind, until the
// terminal took the answer. toolCallID is the tool that asks, real when its result will carry that id; "" for a
// notification, which counts only while nothing else is asked: Claude Code also sends one for a prompt that its
// PermissionRequest hook reported. Such a notification can also come after the answer, which Claude Code's list of live
// sessions tells: its terminal waits no more. Without a lease the router hears of it with the next one.
func (h *HookHandler) askInTerminal(ctx context.Context, in *hookInput, kind contract.TerminalAsk, toolCallID string, real bool) {
	sid := in.SessionID
	epoch := h.epochNow(sid)
	pid := h.listedPID(ctx, sid)
	if st := h.d.Adapter.terminalStatus(pid); toolCallID == "" && kind == contract.TerminalAskPermission && (st == "busy" || st == "idle") {
		return
	}
	s := h.session(sid, true)
	watch, unwatch := context.WithCancel(h.exits)
	ask := &pendingAsk{kind: kind, toolCallID: toolCallID, under: epoch, cancel: unwatch}
	h.mu.Lock()
	if toolCallID == "" && slices.ContainsFunc(s.asks, func(a *pendingAsk) bool { return a.hookGone.IsZero() }) {
		h.mu.Unlock()
		unwatch()
		return
	}
	h.openLocked(sid, s, ask)
	h.mu.Unlock()
	result := toolResultKey // no id to look for: the next result of any tool
	if real {
		result += toolCallID + `"`
	}
	h.watchAnswer(watch, in, pid, result, ask)
}

// answered ends ask with the answer that a viewer gave or, with byTerminal, its terminal took. The session goes on in
// state once nothing else is asked, queued under the lock so that the turn's end has the last word. False: ask was over
// before, with the turn or by the other side, and says nothing any more.
func (h *HookHandler) answered(sessionID string, ask *pendingAsk, state contract.HolderState, byTerminal bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sessionID]
	if !s.take(ask) {
		return false
	}
	if byTerminal {
		h.finishAsk(sessionID, ask)
	} else {
		ask.cancel()
	}
	if len(s.asks) > 0 {
		if ask.kind != "" { // it is no longer what the terminal waits for
			s.askedUnder = 0
			if e := h.stateEpoch(sessionID, ask.under); e > 0 {
				h.sayAskedLocked(sessionID, s, e)
			}
		}
		return true
	}
	h.enqueue(sessionID, func(ctx context.Context) {
		if e := h.stateEpoch(sessionID, ask.under); e > 0 {
			h.sendState(ctx, sessionID, e, state)
		}
	})
	return true
}

// toolResultKey begins the id of a tool's result in the transcript.
const toolResultKey = `"tool_use_id":"`

// watchAnswer ends ask once its terminal took the answer (agents.md §3.4). Claude Code's list of live sessions says so at
// once: its process pid (0: unknown) waited for its user and no longer does. The transcript says it with a tool's result,
// which starts with result ("": none tells), but only after that tool ran: much later for a long command. Between two
// dialogs the list can say "busy" for a moment, so it counts when it says so twice. A terminal that waits on for a while
// after the hook of ask is gone asks alone, and the session says so.
func (h *HookHandler) watchAnswer(ctx context.Context, in *hookInput, pid int64, result string, ask *pendingAsk) {
	sid, transcript := in.SessionID, in.TranscriptPath
	if pid == 0 && (result == "" || transcript == "") {
		return // nothing to look at: the end of the turn ends it
	}
	from := int64(0)
	if st, err := os.Stat(transcript); err == nil {
		from = st.Size()
	}
	noted := time.Now()
	h.watchers.Add(1)
	go func() {
		defer h.watchers.Done()
		waited, rests := false, 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-h.exits.Done():
				return
			case <-time.After(h.pollEvery):
			}
			over, next := false, contract.HolderRunning
			switch h.d.Adapter.terminalStatus(pid) {
			case "waiting":
				waited, rests = true, 0
				h.stillAsked(sid, ask)
			case "busy":
				rests++
				over = waited && rests > 1
			case "idle":
				rests++
				over, next = waited && rests > 1, contract.HolderIdle
			}
			if pid > 0 && !proc.AliveSince(int(pid), noted) { // closed or killed: nobody can answer there any more
				over, next = true, contract.HolderIdle
			}
			if over || result != "" && addedSince(transcript, from, result) {
				h.answered(sid, ask, next, true)
				return
			}
		}
	}()
}

// stillAsked says that the terminal asks alone, when the hook of ask is gone for longer than an answer takes to show.
func (h *HookHandler) stillAsked(sessionID string, ask *pendingAsk) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[sessionID]
	if s == nil || !slices.Contains(s.asks, ask) || ask.hookGone.IsZero() || time.Since(ask.hookGone) < h.goneMax {
		return
	}
	ask.hookGone, s.askedUnder = time.Time{}, 0
	if e := h.stateEpoch(sessionID, ask.under); e > 0 {
		h.sayAskedLocked(sessionID, s, e)
	}
}

// addedSince reports whether text was added to the file p after its first from bytes.
func addedSince(p string, from int64, text string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.NewSectionReader(f, from, 1<<62))
	return err == nil && bytes.Contains(data, []byte(text))
}
