package fakes

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ---------------------------------------------------------------------------------------------
// ACP agent
// ---------------------------------------------------------------------------------------------

// ACPAgent is an in-process ACP v1 agent for ACP client tests (agents.md §6, IM-9). It serves
// newline-delimited JSON-RPC 2.0 on the agent side of a Process (AgentIn/AgentOut) and behaves
// like the fake-acp-agent binary without transcripts:
//   - requests initialize, session/new, session/resume, session/load (no replay), session/list,
//     session/set_mode (default, acceptEdits, plan), session/close and session/prompt; the
//     session/cancel notification ends the running turn with stopReason "cancelled";
//   - a session/resume or session/load of a session it does not know fails with -32002; AddSession
//     stands in for an existing transcript; other methods fail with -32601;
//   - prompt lines starting with "fake:" run in order (agents.md §6 table); other lines are
//     ignored. fake:truncate is a no-op and fake:compact sends only compaction_update;
//     continuation on resume needs transcripts and is binary-only.
//
// Closing the client's Stdin ends the process with exit 0; fake:crash ends it with an
// agent_crashed error; fake:hang drops all later input and output.
type ACPAgent struct {
	proc *Process
	wmu  sync.Mutex // serializes writes to AgentOut

	mu       sync.Mutex
	sessions map[string]*acpSession
	pending  map[int64]chan acpMessage
	nextID   int64
	hung     bool
	received []string
	answers  []json.RawMessage
}

type acpSession struct {
	cwd    string
	mode   string
	live   bool
	cancel context.CancelFunc // the running turn; nil while idle
}

type acpMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *acpError       `json:"error"`
}

type acpOut struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Method  string    `json:"method,omitempty"`
	Params  any       `json:"params,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *acpError `json:"error,omitempty"`
}

type acpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ACP error codes used by the fake (vendored ACP schema ErrorCode).
const (
	acpParseError     = -32700
	acpMethodNotFound = -32601
	acpInvalidParams  = -32602
	acpInternalError  = -32603
	acpNotFound       = -32002
)

var acpModeIDs = []string{"default", "acceptEdits", "plan"}

// NewACPAgent starts serving ACP on p.
func NewACPAgent(p *Process) *ACPAgent {
	a := &ACPAgent{proc: p, sessions: map[string]*acpSession{}, pending: map[int64]chan acpMessage{}}
	go a.serve()
	return a
}

// AddSession makes sessionID resumable in cwd, as if its transcript existed.
func (a *ACPAgent) AddSession(sessionID, cwd string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.sessions[sessionID]; !ok {
		a.sessions[sessionID] = &acpSession{cwd: cwd, mode: "default"}
	}
}

// Received returns the methods of the requests and notifications received so far, in order.
func (a *ACPAgent) Received() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.received...)
}

// Answers returns the results the client sent for session/request_permission and
// elicitation/create, in order.
func (a *ACPAgent) Answers() []json.RawMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]json.RawMessage(nil), a.answers...)
}

func (a *ACPAgent) serve() {
	r := bufio.NewReader(a.proc.AgentIn())
	for {
		line, err := r.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			a.handle(line)
		}
		if err != nil {
			a.mu.Lock()
			for _, s := range a.sessions {
				if s.cancel != nil {
					s.cancel()
				}
			}
			a.mu.Unlock()
			a.proc.Exit(nil)
			return
		}
	}
}

func (a *ACPAgent) handle(line []byte) {
	var m acpMessage
	if err := json.Unmarshal(line, &m); err != nil {
		a.send(acpOut{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &acpError{Code: acpParseError, Message: "Parse error"}})
		return
	}
	isRequest := len(m.ID) > 0 && string(m.ID) != "null"
	a.mu.Lock()
	if a.hung {
		a.mu.Unlock()
		return
	}
	if m.Method == "" {
		id, _ := strconv.ParseInt(string(m.ID), 10, 64)
		ch := a.pending[id]
		delete(a.pending, id)
		if ch != nil && m.Error == nil {
			a.answers = append(a.answers, m.Result)
		}
		a.mu.Unlock()
		if ch != nil {
			ch <- m
		}
		return
	}
	a.received = append(a.received, m.Method)
	a.mu.Unlock()
	if !isRequest {
		if m.Method == "session/cancel" {
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(m.Params, &p)
			a.cancelTurn(p.SessionID)
		}
		return
	}
	if m.Method == "session/prompt" {
		if rpcErr := a.startTurn(m); rpcErr != nil {
			a.send(acpOut{JSONRPC: "2.0", ID: m.ID, Error: rpcErr})
		}
		return
	}
	result, rpcErr := a.call(m)
	if rpcErr != nil {
		a.send(acpOut{JSONRPC: "2.0", ID: m.ID, Error: rpcErr})
		return
	}
	a.send(acpOut{JSONRPC: "2.0", ID: m.ID, Result: result})
}

func (a *ACPAgent) call(m acpMessage) (any, *acpError) {
	var p struct {
		SessionID string  `json:"sessionId"`
		Cwd       *string `json:"cwd"`
		ModeID    string  `json:"modeId"`
	}
	if len(m.Params) > 0 {
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, &acpError{Code: acpInvalidParams, Message: err.Error()}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch m.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": contract.AcpProtocolVersion,
			"agentCapabilities": map[string]any{
				"loadSession":         true,
				"sessionCapabilities": map[string]any{"resume": map[string]any{}, "list": map[string]any{}, "close": map[string]any{}},
				"promptCapabilities":  map[string]any{"image": true, "embeddedContext": true},
			},
			"agentInfo": map[string]any{"name": "fake-acp-agent", "version": "in-process"},
		}, nil
	case "session/new":
		if p.Cwd == nil || !filepath.IsAbs(*p.Cwd) {
			return nil, &acpError{Code: acpInvalidParams, Message: "cwd must be an absolute path"}
		}
		id := uuidV4()
		a.sessions[id] = &acpSession{cwd: *p.Cwd, mode: "default", live: true}
		return map[string]any{"sessionId": id, "modes": acpModes("default")}, nil
	case "session/resume", "session/load":
		if p.Cwd == nil || !filepath.IsAbs(*p.Cwd) {
			return nil, &acpError{Code: acpInvalidParams, Message: "cwd must be an absolute path"}
		}
		s := a.sessions[p.SessionID]
		if s == nil {
			return nil, &acpError{Code: acpNotFound, Message: "Resource not found: " + p.SessionID}
		}
		s.cwd, s.live = *p.Cwd, true
		return map[string]any{"modes": acpModes(s.mode)}, nil
	case "session/list":
		ids := make([]string, 0, len(a.sessions))
		for id, s := range a.sessions {
			if p.Cwd == nil || *p.Cwd == s.cwd {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		list := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			list = append(list, map[string]any{"sessionId": id, "cwd": a.sessions[id].cwd})
		}
		return map[string]any{"sessions": list}, nil
	case "session/set_mode":
		s := a.sessions[p.SessionID]
		if s == nil || !s.live {
			return nil, &acpError{Code: acpNotFound, Message: "Resource not found: " + p.SessionID}
		}
		for _, id := range acpModeIDs {
			if id == p.ModeID {
				s.mode = id
				return map[string]any{}, nil
			}
		}
		return nil, &acpError{Code: acpInvalidParams, Message: "unknown mode " + p.ModeID}
	case "session/close":
		s := a.sessions[p.SessionID]
		if s == nil {
			return nil, &acpError{Code: acpNotFound, Message: "Resource not found: " + p.SessionID}
		}
		if s.cancel != nil {
			s.cancel()
		}
		s.live = false
		return map[string]any{}, nil
	}
	return nil, &acpError{Code: acpMethodNotFound, Message: "Method not found"}
}

func acpModes(current string) map[string]any {
	names := map[string]string{"default": "Default", "acceptEdits": "Accept Edits", "plan": "Plan Mode"}
	modes := make([]map[string]any, 0, len(acpModeIDs))
	for _, id := range acpModeIDs {
		modes = append(modes, map[string]any{"id": id, "name": names[id]})
	}
	return map[string]any{"currentModeId": current, "availableModes": modes}
}

func (a *ACPAgent) cancelTurn(sessionID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[sessionID]; s != nil && s.cancel != nil {
		s.cancel()
	}
}

func (a *ACPAgent) startTurn(m acpMessage) *acpError {
	var p struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return &acpError{Code: acpInvalidParams, Message: err.Error()}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[p.SessionID]
	if s == nil || !s.live {
		return &acpError{Code: acpNotFound, Message: "Resource not found: " + p.SessionID}
	}
	if s.cancel != nil {
		return &acpError{Code: acpInternalError, Message: "a turn is already running"}
	}
	var lines []string
	for _, b := range p.Prompt {
		if b.Type == "text" {
			lines = append(lines, strings.Split(b.Text, "\n")...)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	go a.turn(ctx, cancel, m.ID, p.SessionID, s.cwd, lines)
	return nil
}

func (a *ACPAgent) turn(ctx context.Context, cancel context.CancelFunc, id json.RawMessage, sid, cwd string, lines []string) {
	defer cancel()
	for _, line := range lines {
		cmd, ok := strings.CutPrefix(strings.TrimSpace(line), "fake:")
		if !ok {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if !a.run(ctx, sid, cwd, cmd) {
			return // crash or hang: no response
		}
	}
	stop := "end_turn"
	if ctx.Err() != nil {
		stop = "cancelled"
	}
	a.mu.Lock()
	if s := a.sessions[sid]; s != nil {
		s.cancel = nil
	}
	a.mu.Unlock()
	a.send(acpOut{JSONRPC: "2.0", ID: id, Result: map[string]any{"stopReason": stop}})
}

// run executes one fake: command; it returns false when the turn must not be answered.
func (a *ACPAgent) run(ctx context.Context, sid, cwd, cmd string) bool {
	name, arg, _ := strings.Cut(cmd, " ")
	arg = strings.TrimSpace(arg)
	switch name {
	case "echo":
		msgID := uuidV4()
		for _, w := range strings.SplitAfter(arg, " ") {
			a.chunk(sid, msgID, w)
		}
	case "stream":
		f := strings.Fields(arg)
		n, ms := 0, 0
		if len(f) == 2 {
			n, _ = strconv.Atoi(f[0])
			ms, _ = strconv.Atoi(f[1])
		}
		msgID := uuidV4()
		for i := 1; i <= n; i++ {
			a.chunk(sid, msgID, fmt.Sprintf("chunk %d ", i))
			if i < n && !acpSleep(ctx, ms) {
				break
			}
		}
	case "tool":
		tool, input, _ := strings.Cut(arg, " ")
		a.tool(sid, tool, input, "completed")
	case "write":
		rel, text, _ := strings.Cut(arg, " ")
		path := filepath.Join(cwd, filepath.FromSlash(rel))
		input, _ := json.Marshal(map[string]string{"file_path": path, "content": text})
		status := "completed"
		if !filepath.IsLocal(filepath.FromSlash(rel)) || os.MkdirAll(filepath.Dir(path), 0o755) != nil ||
			os.WriteFile(path, []byte(text), 0o644) != nil {
			status = "failed"
		}
		a.tool(sid, "Write", string(input), status)
	case "permission":
		a.permission(ctx, sid)
	case "elicit":
		schema := json.RawMessage(arg)
		if !json.Valid(schema) {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		res, ok := a.request(ctx, "elicitation/create", map[string]any{"sessionId": sid, "mode": "form",
			"message": "fake elicitation", "requestedSchema": schema})
		text := "elicitation: no answer"
		if ok {
			text = "elicitation: " + string(res)
		}
		a.chunk(sid, uuidV4(), text)
	case "plan":
		var todos, entries []map[string]any
		for _, item := range strings.Split(arg, ";") {
			if item = strings.TrimSpace(item); item != "" {
				todos = append(todos, map[string]any{"content": item, "status": "pending", "activeForm": item})
				entries = append(entries, map[string]any{"content": item, "priority": "medium", "status": "pending"})
			}
		}
		input, _ := json.Marshal(map[string]any{"todos": todos})
		a.tool(sid, "TodoWrite", string(input), "completed")
		a.update(sid, map[string]any{"sessionUpdate": "plan", "entries": entries})
	case "sleep":
		ms, _ := strconv.Atoi(arg)
		acpSleep(ctx, ms)
	case "compact":
		cid := uuidV4()
		a.update(sid, map[string]any{"sessionUpdate": "compaction_update", "compactionId": cid, "status": "in_progress"})
		a.update(sid, map[string]any{"sessionUpdate": "compaction_update", "compactionId": cid, "status": "completed"})
	case "title":
		a.update(sid, map[string]any{"sessionUpdate": "session_info_update", "title": arg})
	case "truncate":
		// Transcript only (binary).
	case "crash":
		a.proc.Exit(contract.NewError(contract.CodeAgentCrashed, "exit status 1"))
		return false
	case "hang":
		a.mu.Lock()
		a.hung = true
		a.mu.Unlock()
		return false
	default:
		a.chunk(sid, uuidV4(), "unknown fake command: "+name)
	}
	return true
}

func (a *ACPAgent) permission(ctx context.Context, sid string) {
	tcID := acpToolCallID()
	input := map[string]any{"command": "echo fake"}
	a.update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": tcID, "title": "echo fake", "kind": "execute",
		"status": "pending", "rawInput": input})
	res, ok := a.request(ctx, "session/request_permission", map[string]any{
		"sessionId": sid,
		"toolCall":  map[string]any{"toolCallId": tcID, "title": "echo fake", "kind": "execute", "status": "pending", "rawInput": input},
		"options": []map[string]any{
			{"optionId": "allow-once", "name": "Allow", "kind": "allow_once"},
			{"optionId": "allow-with-updates", "name": "Always allow", "kind": "allow_always"},
			{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
		},
	})
	var answer struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	status := "failed"
	if ok && json.Unmarshal(res, &answer) == nil && answer.Outcome.Outcome == "selected" &&
		strings.HasPrefix(answer.Outcome.OptionID, "allow") {
		status = "completed"
	}
	update := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": tcID, "status": status}
	if ok {
		update["rawOutput"] = res
	}
	a.update(sid, update)
}

// tool sends tool_call (in_progress) and tool_call_update with status; kinds and titles follow
// agents.md §3.3.
func (a *ACPAgent) tool(sid, name, input, status string) {
	raw := json.RawMessage(input)
	if !json.Valid(raw) {
		raw = json.RawMessage("{}")
	}
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	str := func(k string) string { s, _ := in[k].(string); return s }
	title := name
	switch name {
	case "Bash":
		title, _, _ = strings.Cut(str("command"), "\n")
	case "Read", "Write", "Edit":
		title = name + " " + str("file_path")
	case "Glob", "Grep":
		title = str("pattern")
	case "WebFetch":
		title = str("url")
	case "WebSearch":
		title = str("query")
	case "Agent", "Task":
		title = str("description")
	case "TodoWrite":
		title = "Update plan"
	}
	if r := []rune(title); len(r) > 200 {
		title = string(r[:200])
	}
	call := map[string]any{"sessionUpdate": "tool_call", "toolCallId": acpToolCallID(), "title": title,
		"kind": acpToolKind(name), "status": "in_progress", "rawInput": raw}
	for _, k := range []string{"file_path", "notebook_path"} {
		if p := str(k); p != "" {
			call["locations"] = []map[string]any{{"path": p}}
			break
		}
	}
	a.update(sid, call)
	a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call["toolCallId"], "status": status})
}

func acpToolKind(name string) string {
	switch name {
	case "Agent", "Task", "TodoWrite":
		return "think"
	case "Bash", "PowerShell":
		return "execute"
	case "Read":
		return "read"
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		return "edit"
	case "Glob", "Grep":
		return "search"
	case "WebFetch", "WebSearch":
		return "fetch"
	}
	if strings.HasPrefix(name, "Task") {
		return "think"
	}
	return "other"
}

func acpToolCallID() string { return "toolu_" + strings.ReplaceAll(uuidV4(), "-", "")[:24] }

func acpSleep(ctx context.Context, ms int) bool {
	t := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (a *ACPAgent) chunk(sid, msgID, text string) {
	a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": msgID,
		"content": map[string]any{"type": "text", "text": text}})
}

func (a *ACPAgent) update(sid string, update map[string]any) {
	a.send(acpOut{JSONRPC: "2.0", Method: "session/update", Params: map[string]any{"sessionId": sid, "update": update}})
}

// request sends an agent→client request and waits for the answer, the end of the turn or the
// end of the process.
func (a *ACPAgent) request(ctx context.Context, method string, params any) (json.RawMessage, bool) {
	a.mu.Lock()
	a.nextID++
	id := a.nextID
	ch := make(chan acpMessage, 1)
	a.pending[id] = ch
	a.mu.Unlock()
	a.send(acpOut{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	select {
	case m := <-ch:
		return m.Result, m.Error == nil
	case <-ctx.Done():
		return nil, false
	case <-a.proc.done:
		return nil, false
	}
}

func (a *ACPAgent) send(m acpOut) {
	a.mu.Lock()
	hung := a.hung
	a.mu.Unlock()
	if hung {
		return
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	a.wmu.Lock()
	defer a.wmu.Unlock()
	_, _ = a.proc.AgentOut().Write(append(b, '\n'))
}
