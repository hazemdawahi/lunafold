package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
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
// also a session that stays there with no lease, D-129). It says "on", not "running": the machine may
// be stopped.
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

// GuardCloudMode is the text in cloud mode.
const GuardCloudMode = "Lunafold is in cloud mode, so sessions run on the cloud machine. Use the web page, or run \"lunafold mode auto\"."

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

// startTurn emits turn.started {source: terminal} and state running (after the reply, in order).
func (h *HookHandler) startTurn(in *hookInput, epoch int64) {
	now := h.d.Clock.Now()
	turnID := contract.NewID("trn_", now)
	if s := h.session(in.SessionID, true); s != nil {
		h.mu.Lock()
		s.turnID, s.turnEpoch = turnID, epoch
		h.mu.Unlock()
	}
	sid := in.SessionID
	h.enqueue(sid, func(ctx context.Context) {
		ev, err := contract.NewEvent(contract.TurnStartEventKey(turnID), now.UnixMilli(),
			contract.TurnStartedData{TurnID: turnID, Source: "terminal"})
		if err == nil {
			_, _ = h.d.Events.Canonical(ctx, sid, epoch, []contract.CanonicalEventInput{ev})
		}
		h.stateMsg(ctx, sid, epoch, contract.HolderRunning, &turnID)
	})
}

// endTurn emits turn.ended and state idle once the transcript is quiet (agents.md §3.4).
func (h *HookHandler) endTurn(in *hookInput, reason contract.TurnEndReason, errBody *contract.ErrorBody) {
	sid := in.SessionID
	h.resolveAsk(sid)
	s := h.session(sid, false)
	if s == nil {
		return
	}
	h.mu.Lock()
	turnID, epoch := s.turnID, s.turnEpoch
	s.turnID, s.turnEpoch = "", 0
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
		if e, ok := h.d.Oracle.Held(sid); ok {
			h.stateMsg(ctx, sid, e, contract.HolderIdle, nil)
		}
		if errBody != nil && errBody.Code == contract.CodeAgentAuthFailed && h.d.OnAuthFailed != nil {
			h.d.OnAuthFailed(sid)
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

// sendState sends session.state with the current turn.
func (h *HookHandler) sendState(ctx context.Context, sessionID string, epoch int64, state contract.HolderState) {
	var turn *string
	if s := h.session(sessionID, false); s != nil {
		h.mu.Lock()
		if s.turnID != "" {
			t := s.turnID
			turn = &t
		}
		h.mu.Unlock()
	}
	h.stateMsg(ctx, sessionID, epoch, state, turn)
}

func (h *HookHandler) stateMsg(ctx context.Context, sessionID string, epoch int64, state contract.HolderState, turn *string) {
	_ = h.d.Events.State(ctx, contract.SessionStateMsg{SessionID: sessionID, Epoch: epoch, State: state, TurnID: turn})
}

// turnError builds the turn.ended error of StopFailure; authentication failures get
// agent_auth_failed (CR-18).
func turnError(errRaw, details json.RawMessage) *contract.ErrorBody {
	msg := rawString(errRaw)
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
	low := strings.ToLower(msg)
	body := &contract.ErrorBody{Code: contract.CodeInternal, Message: msg}
	switch {
	case strings.Contains(low, "auth") || strings.Contains(low, "401") || strings.Contains(low, "403") ||
		strings.Contains(low, "billing"):
		body.Code = contract.CodeAgentAuthFailed
	case strings.Contains(low, "rate") || strings.Contains(low, "overload") || strings.Contains(low, "529") ||
		strings.Contains(low, "server") || strings.Contains(low, "500"):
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
	if in.ToolName == "ExitPlanMode" || in.ToolName == "AskUserQuestion" || h.d.Permissions == nil {
		return contract.HookReply{}
	}
	if !h.managed(ctx, in) {
		return contract.HookReply{}
	}
	sid := in.SessionID
	epoch, ok := h.d.Oracle.Held(sid)
	if !ok {
		return contract.HookReply{}
	}
	s := h.session(sid, true)
	id, real := h.toolCallID(in)
	always := nonEmptyArray(in.PermissionSuggestions)
	askCtx, cancel := context.WithTimeout(ctx, contract.HookPermissionTimeoutS*time.Second)
	defer cancel()
	ask := &pendingAsk{toolCallID: id, epoch: epoch, cancel: cancel}
	h.mu.Lock()
	prev := s.ask
	s.ask = ask
	h.mu.Unlock()
	if prev != nil {
		h.finishAsk(sid, prev)
	}
	h.enqueue(sid, func(ctx context.Context) {
		h.sendState(ctx, sid, epoch, contract.HolderAwaitingPermission)
	})
	if real {
		h.watchToolResult(askCtx, sid, in.TranscriptPath, id, ask)
	}
	outcome, err := h.d.Permissions.Ask(askCtx, sid, epoch, permissionToolCall(id, in.ToolName, in.ToolInput),
		permissionOptions(always))
	h.mu.Lock()
	byTerminal, leaseEnded := ask.byTerminal, ask.leaseEnded
	if s.ask == ask {
		s.ask = nil
	}
	h.mu.Unlock()
	if !byTerminal && !leaseEnded {
		// the lease may have ended before the ask was registered
		e, held := h.d.Oracle.Held(sid)
		leaseEnded = !held || e != epoch
	}
	if leaseEnded {
		return permissionReply(permissionDecn{Behavior: "deny", Message: "Denied in Lunafold"})
	}
	if byTerminal || err != nil {
		return contract.HookReply{}
	}
	h.enqueue(sid, func(ctx context.Context) {
		if e, ok := h.d.Oracle.Held(sid); ok {
			h.sendState(ctx, sid, e, contract.HolderRunning)
		}
	})
	var sel struct {
		Outcome  string `json:"outcome"`
		OptionID string `json:"optionId"`
	}
	if json.Unmarshal(outcome, &sel) != nil || sel.Outcome != "selected" {
		return contract.HookReply{}
	}
	switch sel.OptionID {
	case "allow-once":
		return permissionReply(permissionDecn{Behavior: "allow"})
	case "allow-always":
		d := permissionDecn{Behavior: "allow"}
		if always {
			d.UpdatedPermissions = in.PermissionSuggestions
		}
		return permissionReply(d)
	case "reject":
		return permissionReply(permissionDecn{Behavior: "deny", Message: "Denied in Lunafold"})
	}
	return contract.HookReply{}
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

// toolCallID is the id of the latest matching PreToolUse (real = true), else a generated one.
func (h *HookHandler) toolCallID(in *hookInput) (string, bool) {
	fp := toolFingerprint(in.ToolName, in.ToolInput)
	if s := h.session(in.SessionID, false); s != nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i := len(s.tools) - 1; i >= 0; i-- {
			if s.tools[i].fingerprint == fp {
				id := s.tools[i].id
				s.tools = append(s.tools[:i], s.tools[i+1:]...)
				return id, true
			}
		}
	}
	return contract.NewID("lf_perm_", h.d.Clock.Now()), false
}

// resolveAsk ends a pending relayed permission: the terminal (or the end of the turn) answered it.
func (h *HookHandler) resolveAsk(sessionID string) {
	s := h.session(sessionID, false)
	if s == nil {
		return
	}
	h.mu.Lock()
	ask := s.ask
	s.ask = nil
	h.mu.Unlock()
	if ask != nil {
		h.finishAsk(sessionID, ask)
	}
}

func (h *HookHandler) finishAsk(sessionID string, ask *pendingAsk) {
	h.mu.Lock()
	already := ask.byTerminal
	ask.byTerminal = true
	h.mu.Unlock()
	if already {
		return
	}
	ask.cancel()
	_ = h.d.Permissions.Resolve(sessionID, ask.toolCallID, "terminal")
}

// endAsk stops waiting for viewers when the lease a prompt was asked under ends; the hook then
// denies it (modes.md §5.5 CR-30). The router closes the relayed request itself.
func (h *HookHandler) endAsk(sessionID string, epoch int64) {
	h.mu.Lock()
	var ask *pendingAsk
	if s := h.sessions[sessionID]; s != nil && s.ask != nil && s.ask.epoch == epoch && !s.ask.byTerminal {
		ask = s.ask
		ask.leaseEnded = true
	}
	h.mu.Unlock()
	if ask != nil {
		ask.cancel()
	}
}

// watchToolResult resolves the ask by the terminal when the tool's result shows up in the
// transcript (the terminal dialog answered first).
func (h *HookHandler) watchToolResult(ctx context.Context, sessionID, transcript, toolUseID string, ask *pendingAsk) {
	if transcript == "" {
		return
	}
	from := int64(0)
	if st, err := os.Stat(transcript); err == nil {
		from = st.Size()
	}
	needle := []byte(`"tool_use_id":"` + toolUseID + `"`)
	base := h.base
	h.watchers.Add(1)
	go func() {
		defer h.watchers.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-base.Done():
				return
			case <-time.After(h.pollEvery):
			}
			f, err := os.Open(transcript)
			if err != nil {
				continue
			}
			data, err := io.ReadAll(io.NewSectionReader(f, from, 1<<62))
			_ = f.Close()
			if err == nil && bytes.Contains(data, needle) {
				h.mu.Lock()
				s := h.sessions[sessionID]
				if s != nil && s.ask == ask {
					s.ask = nil
				}
				h.mu.Unlock()
				h.finishAsk(sessionID, ask)
				return
			}
		}
	}()
}
