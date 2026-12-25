package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// turnRun is one turn. Transcript records and live updates share ids: messageId = message.id,
// toolCallId = tool_use.id, compactionId = the compact_boundary uuid.
type turnRun struct {
	a       *agent
	ctx     context.Context
	sid     string
	cwd     string
	tr      *transcript
	msgID   string         // id of the current assistant message ("" → a new one)
	pending map[string]any // last assistant block, written once its stop_reason is known
	refused *rpcError      // the model refused the request: the turn ends with this error (fake:limit)
}

func (a *agent) turn(ctx context.Context, cancel context.CancelFunc, id json.RawMessage, s *session, texts []string,
	prompted bool) {
	defer a.turns.Done()
	defer cancel()
	a.mu.Lock()
	t := &turnRun{a: a, ctx: ctx, sid: s.id, cwd: s.cwd, tr: s.tr}
	mode := s.mode
	a.mu.Unlock()
	prompt := strings.Join(texts, "\n")
	if prompted {
		var said any = prompt
		if len(texts) > 1 { // as Claude Code writes them: each block for itself
			var blocks []map[string]any
			for _, text := range texts {
				blocks = append(blocks, map[string]any{"type": "text", "text": text})
			}
			said = blocks
		}
		t.record("user", map[string]any{"permissionMode": mode, "message": map[string]any{"role": "user", "content": said}})
		t.check(t.tr.meta("last-prompt", map[string]any{"lastPrompt": prompt}))
	} else if prompt == "" {
		t.say("Continuing the interrupted turn.")
	} else {
		t.say(prompt) // the news that made the agent start a turn by itself
	}
	for _, line := range promptLines(prompt) {
		cmd, ok := strings.CutPrefix(strings.TrimSpace(line), "fake:")
		if !ok {
			continue
		}
		if ctx.Err() != nil || t.refused != nil {
			break
		}
		if !t.run(cmd) {
			return // crash or hang: the turn is never answered
		}
	}
	stop, cut := "end_turn", ctx.Err() != nil
	if !cut && t.pending == nil {
		t.say("Done.")
	}
	// The end is written and the turn over in one step: whoever reads that it ended may start the next one at once.
	a.mu.Lock()
	if cut {
		stop = "cancelled"
		t.flush(nil)
		t.record("user", map[string]any{"message": map[string]any{"role": "user",
			"content": []map[string]any{{"type": "text", "text": "[Request interrupted by user]"}}}})
	} else {
		t.flush(&stop)
	}
	s.cancel = nil
	a.mu.Unlock()
	if t.refused != nil {
		a.send(rpcOut{JSONRPC: "2.0", ID: id, Error: t.refused})
	} else if prompted {
		a.send(rpcOut{JSONRPC: "2.0", ID: id, Result: map[string]any{"stopReason": stop}})
	}
	a.tellEnds(s)
}

// run executes one fake: command; false means the turn must not be answered.
func (t *turnRun) run(cmd string) bool {
	name, arg, _ := strings.Cut(cmd, " ")
	arg = strings.TrimSpace(arg)
	switch name {
	case "echo":
		t.say(arg)
	case "stream":
		f := strings.Fields(arg)
		n, ms := 0, 0
		if len(f) == 2 {
			n, _ = strconv.Atoi(f[0])
			ms, _ = strconv.Atoi(f[1])
		}
		t.ensureMessage()
		var full strings.Builder
		for i := 1; i <= n; i++ {
			c := fmt.Sprintf("chunk %d ", i)
			t.chunk(c)
			full.WriteString(c)
			if i < n && !sleep(t.ctx, ms) {
				break
			}
		}
		t.assistant(map[string]any{"type": "text", "text": full.String()})
	case "tool":
		tool, input, _ := strings.Cut(arg, " ")
		t.tool(tool, parseInput(input), "in_progress", func(string) (string, bool, any) { return "ok", false, nil })
	case "write":
		rel, text, _ := strings.Cut(arg, " ")
		path := filepath.Join(t.cwd, filepath.FromSlash(rel))
		t.tool("Write", map[string]any{"file_path": path, "content": text}, "in_progress", func(string) (string, bool, any) {
			if !filepath.IsLocal(filepath.FromSlash(rel)) {
				return "path is outside the working directory", true, nil
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err.Error(), true, nil
			}
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				return err.Error(), true, nil
			}
			return "File created successfully at: " + path, false, nil
		})
	case "append":
		t.append(arg)
	case "work":
		t.work(arg)
	case "rm":
		// rm <rel>...: removes files or whole folders below the working directory, like `rm -rf`.
		rels := strings.Fields(arg)
		t.tool("Bash", map[string]any{"command": "rm -rf " + arg}, "in_progress", func(string) (string, bool, any) {
			for _, rel := range rels {
				if !filepath.IsLocal(filepath.FromSlash(rel)) {
					return rel + ": path is outside the working directory", true, nil
				}
			}
			for _, rel := range rels {
				if err := os.RemoveAll(filepath.Join(t.cwd, filepath.FromSlash(rel))); err != nil {
					return err.Error(), true, nil
				}
			}
			return "removed " + strings.Join(rels, " "), false, nil
		})
	case "permission":
		t.permission("echo fake", false)
	case "bash":
		t.permission(arg, true)
	case "elicit":
		schema := json.RawMessage(arg)
		if !json.Valid(schema) {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		res, ok := t.a.request(t.ctx, "elicitation/create", map[string]any{"sessionId": t.sid, "mode": "form",
			"message": "fake elicitation", "requestedSchema": schema})
		if ok {
			t.say("elicitation: " + string(res))
		} else {
			t.say("elicitation: no answer")
		}
	case "plan":
		t.plan(arg)
	case "sleep":
		ms, _ := strconv.Atoi(arg)
		sleep(t.ctx, ms)
	case "compact":
		ms, _ := strconv.Atoi(arg)
		t.compact(ms)
	case "read":
		t.readFile(arg)
	case "quote":
		t.quote(arg)
	case "ls":
		t.list(arg)
	case "context":
		t.context()
	case "title":
		t.check(t.tr.meta("ai-title", map[string]any{"aiTitle": arg}))
		t.a.notify(t.sid, map[string]any{"sessionUpdate": "session_info_update", "title": arg})
	case "truncate":
		n, _ := strconv.Atoi(arg)
		t.flush(nil)
		t.check(t.tr.truncate(n))
	case "run":
		t.runCommand(arg)
	case "mcp":
		t.callTool(arg)
	case "limit":
		t.limit()
	case "crash":
		t.flush(nil)
		t.a.exit <- 1
		return false
	case "hang":
		t.a.mu.Lock()
		t.a.hung = true
		t.a.mu.Unlock()
		return false
	default:
		t.say("unknown fake command: " + name)
	}
	return true
}

// append is a program that needs a moment to end: `append <rel> <everyMs> <afterCancelMs>` adds a row to the file every
// everyMs and, once the turn is cut, goes on for afterCancelMs and closes the file with END. Like Claude Code's, a command
// that was interrupted has an error result, and the turn ends after it.
func (t *turnRun) append(arg string) {
	f := strings.Fields(arg)
	if len(f) != 3 || !filepath.IsLocal(filepath.FromSlash(f[0])) {
		t.say("append needs a file below the working directory, everyMs and afterCancelMs")
		return
	}
	every, _ := strconv.Atoi(f[1])
	after, _ := strconv.Atoi(f[2])
	t.tool("Bash", map[string]any{"command": "./export " + f[0]}, "in_progress", func(string) (string, bool, any) {
		path := filepath.Join(t.cwd, filepath.FromSlash(f[0]))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err.Error(), true, nil
		}
		out, err := os.Create(path)
		if err != nil {
			return err.Error(), true, nil
		}
		defer out.Close()
		n := 0
		row := func() { n++; fmt.Fprintf(out, "row %d\n", n) }
		for sleep(t.ctx, every) {
			row()
		}
		afterCut(every, after, row)
		fmt.Fprintln(out, "END")
		return fmt.Sprintf("exported %d rows", n), true, nil
	})
}

// afterCut calls step every everyMs until afterMs are over.
func afterCut(everyMs, afterMs int, step func()) {
	for end := time.Now().Add(time.Duration(afterMs) * time.Millisecond); time.Now().Before(end); {
		time.Sleep(time.Duration(max(everyMs, 1)) * time.Millisecond)
		step()
	}
}

// work is a reply whose work can be counted from outside: `work <beacon> <label> <n> <ms> <afterCancelMs>` writes n files
// work/<label>/t<nnn>.md, one every ms. A turn that is cut goes on for afterCancelMs, like a program that needs a moment to
// end, with one work/<label>/l<nnn>.md every 100 ms. Each start, file and end is a line in the beacon, a file outside
// every workspace: who worked when, in which mode, on what.
func (t *turnRun) work(arg string) {
	t.a.mu.Lock()
	mode := t.a.sessions[t.sid].mode
	t.a.mu.Unlock()
	if !work(t.ctx, arg, t.sid, t.cwd, mode, func(rel, text string, write func() (string, bool, any)) {
		t.tool("Write", map[string]any{"file_path": filepath.Join(t.cwd, filepath.FromSlash(rel)), "content": text},
			"in_progress", func(string) (string, bool, any) { return write() })
	}) {
		t.say(workNeeds)
	}
}

const workNeeds = "work needs a beacon file, a label, n, ms and afterCancelMs"

// work does it for an agent of any kind, whose tool call for a file is call. false: arg is wrong.
func work(ctx context.Context, arg, sid, cwd, mode string, call func(rel, text string, write func() (string, bool, any))) bool {
	f := strings.Fields(arg)
	if len(f) != 5 {
		return false
	}
	n, _ := strconv.Atoi(f[2])
	ms, _ := strconv.Atoi(f[3])
	after, _ := strconv.Atoi(f[4])
	run := randomID("run_")
	line := func(what string, i int) {
		b, _ := json.Marshal(map[string]any{"t": time.Now().UnixMilli(), "run": run, "pid": os.Getpid(), "sid": sid,
			"cwd": cwd, "mode": mode, "label": f[1], "i": i, "what": what})
		h, err := os.OpenFile(f[0], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fake-acp-agent: %v\n", err)
			return
		}
		_, _ = h.Write(append(b, '\n'))
		_ = h.Close()
	}
	write := func(what, name string, i int) (string, bool, any) {
		path := filepath.Join(cwd, "work", f[1], name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err.Error(), true, nil
		}
		if err := os.WriteFile(path, []byte(f[1]+" "+name), 0o644); err != nil {
			return err.Error(), true, nil
		}
		line(what, i)
		return "File created successfully at: " + path, false, nil
	}
	line("start", 0)
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("t%03d.md", i)
		call("work/"+f[1]+"/"+name, f[1]+" "+name, func() (string, bool, any) { return write("wrote", name, i) })
		if !sleep(ctx, ms) {
			late := 0
			afterCut(100, after, func() { late++; write("late", fmt.Sprintf("l%03d.md", late), late) })
			line("cut", i)
			return true
		}
	}
	line("done", n)
	return true
}

func (t *turnRun) check(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake-acp-agent: transcript: %v\n", err)
	}
}

// record appends a message record after the pending assistant block.
func (t *turnRun) record(typ string, fields map[string]any) string {
	t.flush(nil)
	u, err := t.tr.message(typ, fields)
	t.check(err)
	return u
}

func (t *turnRun) ensureMessage() {
	if t.msgID == "" {
		t.msgID = randomID("msg_")
	}
}

// assistant queues one assistant block of the current message.
func (t *turnRun) assistant(block map[string]any) {
	t.flush(nil)
	t.ensureMessage()
	t.pending = block
}

// flush writes the pending assistant block with stop (nil: null).
func (t *turnRun) flush(stop *string) {
	if t.pending == nil {
		return
	}
	block := t.pending
	t.pending = nil
	var sr any
	if stop != nil {
		sr = *stop
	}
	_, err := t.tr.message("assistant", map[string]any{"message": map[string]any{"id": t.msgID, "type": "message",
		"role": "assistant", "model": "fake", "content": []map[string]any{block}, "stop_reason": sr}})
	t.check(err)
}

func (t *turnRun) chunk(text string) {
	t.a.notify(t.sid, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": t.msgID,
		"content": map[string]any{"type": "text", "text": text}})
}

// say streams text word by word and records it as one text block.
func (t *turnRun) say(text string) {
	t.flush(nil)
	t.ensureMessage()
	for _, w := range strings.SplitAfter(text, " ") {
		if w != "" {
			t.chunk(w)
		}
	}
	t.assistant(map[string]any{"type": "text", "text": text})
}

// tool records a tool_use, runs it and records its tool_result; live tool_call and
// tool_call_update use the tool_use id.
func (t *turnRun) tool(name string, input map[string]any, status string, run func(id string) (string, bool, any)) {
	id := randomID("toolu_")
	call := map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": toolTitle(name, input),
		"kind": toolKind(name), "status": status, "rawInput": input}
	for _, k := range []string{"file_path", "notebook_path"} {
		if p, ok := input[k].(string); ok && p != "" {
			call["locations"] = []map[string]any{{"path": p}}
			break
		}
	}
	t.a.notify(t.sid, call)
	t.assistant(map[string]any{"type": "tool_use", "id": id, "name": name, "input": input})
	stop := "tool_use"
	t.flush(&stop)
	result, isErr, rawOutput := run(id)
	result += t.endsBehind()
	t.record("user", map[string]any{"message": map[string]any{"role": "user", "content": []map[string]any{{
		"type": "tool_result", "tool_use_id": id, "content": result, "is_error": isErr}}}})
	update := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed",
		"content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": result}}}}
	if isErr {
		update["status"] = "failed"
	}
	if rawOutput != nil {
		update["rawOutput"] = rawOutput
	}
	t.a.notify(t.sid, update)
	t.msgID = "" // the next assistant output is a new API message
}

// permission asks session/request_permission with the adapter's options and records the outcome
// as the tool result. In Auto mode and Bypass permissions the tool runs unasked, as Claude Code does it, and with rules
// so does a command that settings.json allows.
func (t *turnRun) permission(command string, rules bool) {
	input := map[string]any{"command": command}
	t.tool("Bash", input, "pending", func(id string) (string, bool, any) {
		t.a.mu.Lock()
		mode := t.a.sessions[t.sid].mode
		t.a.mu.Unlock()
		if slices.Contains(contract.OwnerYesModes, mode) {
			return "permission: not asked in " + mode, false, nil
		}
		if rule := "Bash(" + command + ")"; rules && t.a.allows(rule) {
			return "permission: not asked, " + rule + " is allowed", false, nil
		}
		res, ok := t.a.request(t.ctx, "session/request_permission", map[string]any{
			"sessionId": t.sid,
			"toolCall": map[string]any{"toolCallId": id, "title": command, "kind": "execute",
				"status": "pending", "rawInput": input},
			"options": []map[string]any{
				{"optionId": "allow-once", "name": "Allow", "kind": "allow_once"},
				{"optionId": "allow-with-updates", "name": "Always allow", "kind": "allow_always"},
				{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
			},
		})
		if !ok {
			return "permission: cancelled", true, nil
		}
		var answer struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		allowed := json.Unmarshal(res, &answer) == nil && answer.Outcome.Outcome == "selected" &&
			strings.HasPrefix(answer.Outcome.OptionID, "allow")
		return "permission: " + string(res), !allowed, json.RawMessage(res)
	})
}

// allows: permissions.allow of settings.json has exactly this rule. The file is read at each question, as Claude Code
// takes a change of it in a session that runs.
func (a *agent) allows(rule string) bool {
	var f struct {
		Permissions struct{ Allow []string } `json:"permissions"`
	}
	data, err := os.ReadFile(filepath.Join(a.cfgDir, "settings.json"))
	return err == nil && json.Unmarshal(data, &f) == nil && slices.Contains(f.Permissions.Allow, rule)
}

func (t *turnRun) plan(arg string) {
	var todos, entries []map[string]any
	for _, item := range strings.Split(arg, ";") {
		if item = strings.TrimSpace(item); item != "" {
			todos = append(todos, map[string]any{"content": item, "status": "pending", "activeForm": item})
			entries = append(entries, map[string]any{"content": item, "priority": "medium", "status": "pending"})
		}
	}
	t.tool("TodoWrite", map[string]any{"todos": todos}, "in_progress", func(string) (string, bool, any) {
		t.a.notify(t.sid, map[string]any{"sessionUpdate": "plan", "entries": entries})
		return "Todos have been modified successfully.", false, nil
	})
}

// compact records a compact_boundary and its isCompactSummary record. With delayMs > 0 the summary
// follows the boundary after delayMs; a turn cut meanwhile abandons the compaction, leaving the
// boundary without its summary (handoff.md R4, CR-8).
func (t *turnRun) compact(delayMs int) {
	t.flush(nil)
	cid := uuidV4()
	t.a.notify(t.sid, map[string]any{"sessionUpdate": "compaction_update", "compactionId": cid, "status": "in_progress"})
	t.tr.mu.Lock()
	prev := t.tr.parent
	t.tr.mu.Unlock()
	t.check(t.tr.write(map[string]any{"parentUuid": nil, "logicalParentUuid": prev, "isSidechain": false,
		"userType": "external", "cwd": t.cwd, "sessionId": t.sid, "version": version, "type": "system",
		"subtype": "compact_boundary", "content": "Conversation compacted", "isMeta": false, "level": "info",
		"compactMetadata": map[string]any{"trigger": "manual", "preTokens": 0}, "uuid": cid, "timestamp": now()}))
	t.tr.mu.Lock()
	t.tr.parent = cid
	t.tr.mu.Unlock()
	if delayMs > 0 && !sleep(t.ctx, delayMs) {
		t.msgID = ""
		return
	}
	t.record("user", map[string]any{"isCompactSummary": true, "isVisibleInTranscriptOnly": true,
		"message": map[string]any{"role": "user",
			"content": "This session is being continued from a previous conversation. Summary: fake compaction."}})
	t.a.notify(t.sid, map[string]any{"sessionUpdate": "compaction_update", "compactionId": cid, "status": "completed"})
	t.msgID = ""
}

func parseInput(s string) map[string]any {
	var in map[string]any
	if json.Unmarshal([]byte(s), &in) != nil || in == nil {
		return map[string]any{}
	}
	return in
}

// toolTitle and toolKind follow agents.md §3.3 (claude-agent-acp 0.118.1).
func toolTitle(name string, in map[string]any) string {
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
	return title
}

func toolKind(name string) string {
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

func sleep(ctx context.Context, ms int) bool {
	t := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
