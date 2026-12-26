package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The binary is built once and driven over stdio with HOME and CLAUDE_CONFIG_DIR in temporary
// directories.

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fake-acp-agent-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin = filepath.Join(dir, "fake-acp-agent")
	// FAKE_ACP_TEST_BUILD_FLAGS=-race checks the agent itself for data races.
	args := append(append([]string{"build"}, strings.Fields(os.Getenv("FAKE_ACP_TEST_BUILD_FLAGS"))...), "-o", bin, ".")
	if out, err := exec.Command("go", args...).CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build: %v\n%s", err, out)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type env struct {
	home, cfg, cwd string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{home: home, cfg: filepath.Join(home, ".claude"), cwd: filepath.Join(home, "dev", "app")}
	if err := os.MkdirAll(e.cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) transcript(sid string) string {
	return filepath.Join(e.cfg, "projects", agentstate.Enc(agentstate.EncInput(e.cwd)), sid+".jsonl")
}

type client struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	exited chan error

	mu        sync.Mutex
	nextID    int
	waiting   map[string]chan rpcMessage
	updates   []map[string]any
	requests  []rpcMessage
	answer    func(method string) any
	responded []string // order of responses and updates, for replay checks
}

func (e *env) start(t *testing.T, extra ...string) *client {
	t.Helper()
	cmd := exec.Command(bin)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + e.home, "CLAUDE_CONFIG_DIR=" + e.cfg}, extra...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, cmd: cmd, stdin: stdin, exited: make(chan error, 1), waiting: map[string]chan rpcMessage{},
		answer: func(string) any { return map[string]any{} }}
	go c.read(stdout)
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-c.exited
	})
	return c
}

func (c *client) read(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m rpcMessage
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		c.mu.Lock()
		switch {
		case m.Method == "session/update":
			var p struct {
				Update map[string]any `json:"update"`
			}
			_ = json.Unmarshal(m.Params, &p)
			c.updates = append(c.updates, p.Update)
			c.responded = append(c.responded, "update")
			c.mu.Unlock()
		case m.Method != "":
			c.requests = append(c.requests, m)
			res := c.answer(m.Method)
			c.mu.Unlock()
			c.send(rpcOut{JSONRPC: "2.0", ID: m.ID, Result: res})
		default:
			ch := c.waiting[string(m.ID)]
			delete(c.waiting, string(m.ID))
			c.responded = append(c.responded, "response")
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}
	c.exited <- c.cmd.Wait()
}

func (c *client) send(m any) {
	b, err := json.Marshal(m)
	if err != nil {
		c.t.Error(err)
		return
	}
	_, _ = c.stdin.Write(append(b, '\n'))
}

// request sends a request and returns a channel with its response.
func (c *client) request(method string, params any) <-chan rpcMessage {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan rpcMessage, 1)
	c.waiting[fmt.Sprint(id)] = ch
	c.mu.Unlock()
	c.send(rpcOut{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	return ch
}

func (c *client) wait(ch <-chan rpcMessage) rpcMessage {
	c.t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(10 * time.Second):
		c.t.Fatal("no response")
	}
	return rpcMessage{}
}

func (c *client) call(method string, params any) (json.RawMessage, *rpcError) {
	c.t.Helper()
	m := c.wait(c.request(method, params))
	return m.Result, m.Error
}

func (c *client) mustCall(method string, params any) map[string]any {
	c.t.Helper()
	res, rpcErr := c.call(method, params)
	if rpcErr != nil {
		c.t.Fatalf("%s: %+v", method, rpcErr)
	}
	var out map[string]any
	if err := json.Unmarshal(res, &out); err != nil {
		c.t.Fatalf("%s: %s", method, res)
	}
	return out
}

func (c *client) newSession(cwd string) string {
	c.t.Helper()
	c.mustCall("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	return c.mustCall("session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}})["sessionId"].(string)
}

func (c *client) prompt(sid string, lines ...string) string {
	c.t.Helper()
	res := c.mustCall("session/prompt", map[string]any{"sessionId": sid,
		"prompt": []map[string]any{{"type": "text", "text": strings.Join(lines, "\n")}}})
	return res["stopReason"].(string)
}

func (c *client) allUpdates() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]any(nil), c.updates...)
}

func (c *client) waitUpdate(t *testing.T, match func(map[string]any) bool) map[string]any {
	t.Helper()
	for i := 0; i < 1000; i++ {
		for _, u := range c.allUpdates() {
			if match(u) {
				return u
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("update not received")
	return nil
}

func kind(k string) func(map[string]any) bool {
	return func(u map[string]any) bool { return u["sessionUpdate"] == k }
}

func chunkText(u map[string]any) string {
	if u["sessionUpdate"] != "agent_message_chunk" {
		return ""
	}
	c, _ := u["content"].(map[string]any)
	s, _ := c["text"].(string)
	return s
}

func records(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("bad transcript line %q", line)
		}
		out = append(out, r)
	}
	return out
}

func turnState(t *testing.T, path string) contract.TurnState {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	ts, err := claude.TranscriptTurnState(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func tailKeys(t *testing.T, path string) map[string]bool {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	res, err := claude.TailTranscript(f, st.Size(), contract.TailCheckpoint{})
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, e := range res.Events {
		keys[e.EventKey] = true
	}
	return keys
}

func TestInitializeAndProtocolErrors(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	res := c.mustCall("initialize", map[string]any{"protocolVersion": 1})
	caps := res["agentCapabilities"].(map[string]any)
	if res["protocolVersion"] != float64(1) || caps["loadSession"] != true ||
		res["agentInfo"].(map[string]any)["name"] != "fake-acp-agent" {
		t.Fatalf("initialize = %v", res)
	}
	sc := caps["sessionCapabilities"].(map[string]any)
	pc := caps["promptCapabilities"].(map[string]any)
	if sc["resume"] == nil || sc["list"] == nil || sc["close"] == nil || pc["image"] != true || pc["embeddedContext"] != true {
		t.Fatalf("capabilities = %v", caps)
	}
	if _, err := c.call("session/fly", nil); err == nil || err.Code != codeMethodNotFound {
		t.Fatalf("unknown method: %+v", err)
	}
	if _, err := c.call("session/new", map[string]any{"cwd": "relative"}); err == nil || err.Code != codeInvalidParams {
		t.Fatalf("relative cwd: %+v", err)
	}
	if _, err := c.call("session/resume", map[string]any{"sessionId": "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b", "cwd": e.cwd}); err == nil || err.Code != codeNotFound {
		t.Fatalf("resume without transcript: %+v", err)
	}
	ch := make(chan rpcMessage, 1)
	c.mu.Lock()
	c.waiting["null"] = ch
	c.mu.Unlock()
	if _, err := c.stdin.Write([]byte("not json\n")); err != nil {
		t.Fatal(err)
	}
	if m := c.wait(ch); m.Error == nil || m.Error.Code != codeParseError {
		t.Fatalf("parse error: %+v", m)
	}
	if err := c.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-c.exited; err != nil {
		t.Fatalf("exit after stdin closed: %v", err)
	}
	c.exited <- nil // for Cleanup
}

func TestScriptedTurnWritesAClaudeTranscript(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	sid := c.newSession(e.cwd)
	stop := c.prompt(sid, "please do it", "fake:echo hello world", "fake:stream 3 5", `fake:tool Bash {"command":"ls -la"}`,
		"fake:write notes/a.txt hi there", "fake:plan first;second", "fake:title My title", "fake:compact", "fake:nonsense")
	if stop != "end_turn" {
		t.Fatalf("stopReason = %s", stop)
	}
	ups := c.allUpdates()
	var texts []string
	msgIDs, toolIDs := map[string]bool{}, map[string]bool{}
	var compaction []string
	for _, u := range ups {
		switch u["sessionUpdate"] {
		case "agent_message_chunk":
			texts = append(texts, chunkText(u))
			msgIDs[u["messageId"].(string)] = true
		case "tool_call":
			toolIDs[u["toolCallId"].(string)] = true
		case "compaction_update":
			compaction = append(compaction, u["compactionId"].(string)+":"+u["status"].(string))
		}
	}
	joined := strings.Join(texts, "")
	for _, want := range []string{"hello world", "chunk 1 chunk 2 chunk 3 ", "unknown fake command: nonsense"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("chunks %q lack %q", joined, want)
		}
	}
	bash := c.waitUpdate(t, func(u map[string]any) bool { return u["sessionUpdate"] == "tool_call" && u["title"] == "ls -la" })
	if bash["kind"] != "execute" || bash["status"] != "in_progress" {
		t.Fatalf("bash tool call = %v", bash)
	}
	if b, err := os.ReadFile(filepath.Join(e.cwd, "notes", "a.txt")); err != nil || string(b) != "hi there" {
		t.Fatalf("written file = %q, %v", b, err)
	}
	plan := c.waitUpdate(t, kind("plan"))
	if entries := plan["entries"].([]any); len(entries) != 2 {
		t.Fatalf("plan = %v", plan)
	}
	if info := c.waitUpdate(t, kind("session_info_update")); info["title"] != "My title" {
		t.Fatalf("title update = %v", info)
	}
	if len(compaction) != 2 || !strings.HasSuffix(compaction[0], ":in_progress") || !strings.HasSuffix(compaction[1], ":completed") ||
		strings.Split(compaction[0], ":")[0] != strings.Split(compaction[1], ":")[0] {
		t.Fatalf("compaction updates = %v", compaction)
	}

	path := e.transcript(sid)
	recs := records(t, path)
	first := recs[0]
	if first["type"] != "user" || first["parentUuid"] != nil || first["cwd"] != e.cwd || first["sessionId"] != sid ||
		first["uuid"] == "" || first["timestamp"] == "" {
		t.Fatalf("first record = %v", first)
	}
	types := map[string]int{}
	for _, r := range recs {
		types[fmt.Sprint(r["type"], "/", r["subtype"])]++
	}
	for _, want := range []string{"last-prompt/<nil>", "ai-title/<nil>", "system/compact_boundary", "assistant/<nil>"} {
		if types[want] == 0 {
			t.Fatalf("no %s record: %v", want, types)
		}
	}
	if turnState(t, path) != contract.TurnIdle {
		t.Fatal("the finished turn does not read as ended")
	}
	// live ids are the transcript ids: the tailer derives the same keys
	keys := tailKeys(t, path)
	for id := range msgIDs {
		if !keys["msg:"+id+":0"] {
			t.Fatalf("no transcript event for message %s: %v", id, keys)
		}
	}
	for id := range toolIDs {
		if !keys["tool:"+id] || !keys["tool:"+id+":result"] {
			t.Fatalf("no transcript events for tool %s", id)
		}
	}
	cid := strings.Split(compaction[0], ":")[0]
	if !keys["compact:"+cid] || !keys["compact:"+cid+":summary"] {
		t.Fatalf("compaction keys missing for %s: %v", cid, keys)
	}

	// list, set_mode, close
	list := c.mustCall("session/list", map[string]any{"cwd": e.cwd})["sessions"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["sessionId"] != sid || list[0].(map[string]any)["title"] != "My title" {
		t.Fatalf("list = %v", list)
	}
	if _, err := c.call("session/set_mode", map[string]any{"sessionId": sid, "modeId": "plan"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.call("session/set_mode", map[string]any{"sessionId": sid, "modeId": "yolo"}); err == nil || err.Code != codeInvalidParams {
		t.Fatalf("bad mode: %+v", err)
	}
	if _, err := c.call("session/close", map[string]any{"sessionId": sid}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.call("session/prompt", map[string]any{"sessionId": sid, "prompt": []any{}}); err == nil || err.Code != codeNotFound {
		t.Fatalf("prompt after close: %+v", err)
	}
}

func TestRmRemovesFilesAndFoldersInsideTheCwd(t *testing.T) {
	e := newEnv(t)
	outside := filepath.Join(e.home, "outside.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := e.start(t)
	sid := c.newSession(e.cwd)
	if stop := c.prompt(sid, "fake:write a/x.txt one", "fake:write a/b/y.txt two", "fake:write z.txt three", "fake:write keep.txt four",
		"fake:rm a z.txt", "fake:rm ../../outside.txt"); stop != "end_turn" {
		t.Fatalf("stopReason = %s", stop)
	}
	for _, gone := range []string{"a", "z.txt"} {
		if _, err := os.Lstat(filepath.Join(e.cwd, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still exists: %v", gone, err)
		}
	}
	for _, kept := range []string{filepath.Join(e.cwd, "keep.txt"), outside} {
		if _, err := os.Lstat(kept); err != nil {
			t.Fatalf("%s was removed: %v", kept, err)
		}
	}
	var statuses []string
	for _, u := range c.allUpdates() {
		if u["sessionUpdate"] == "tool_call" && strings.HasPrefix(fmt.Sprint(u["title"]), "rm -rf") {
			statuses = append(statuses, fmt.Sprint(u["title"]))
		}
		if u["sessionUpdate"] == "tool_call_update" && u["status"] != "completed" {
			statuses = append(statuses, fmt.Sprint(u["status"]))
		}
	}
	if strings.Join(statuses, ",") != "rm -rf a z.txt,rm -rf ../../outside.txt,failed" {
		t.Fatalf("rm tool calls = %v", statuses)
	}
}

func TestPermissionAndElicitation(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	optionID := "allow-once"
	c.answer = func(method string) any {
		if method == "session/request_permission" {
			return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optionID}}
		}
		return map[string]any{"action": "accept", "content": map[string]any{"name": "Ada"}}
	}
	sid := c.newSession(e.cwd)
	c.prompt(sid, "fake:permission", `fake:elicit {"type":"object","properties":{"name":{"type":"string"}}}`)
	c.mu.Lock()
	reqs := append([]rpcMessage(nil), c.requests...)
	c.mu.Unlock()
	if len(reqs) != 2 || reqs[0].Method != "session/request_permission" || reqs[1].Method != "elicitation/create" {
		t.Fatalf("requests = %v", reqs)
	}
	var perm struct {
		ToolCall struct{ ToolCallID string } `json:"toolCall"`
		Options  []struct{ OptionID, Kind string }
	}
	if err := json.Unmarshal(reqs[0].Params, &perm); err != nil {
		t.Fatal(err)
	}
	if len(perm.Options) != 3 || perm.Options[0].OptionID != "allow-once" || perm.Options[1].OptionID != "allow-with-updates" ||
		perm.Options[2].OptionID != "reject" {
		t.Fatalf("options = %+v", perm.Options)
	}
	done := c.waitUpdate(t, func(u map[string]any) bool {
		return u["sessionUpdate"] == "tool_call_update" && u["toolCallId"] == perm.ToolCall.ToolCallID
	})
	if done["status"] != "completed" {
		t.Fatalf("allowed tool = %v", done)
	}
	if !strings.Contains(strings.Join(func() []string {
		var s []string
		for _, u := range c.allUpdates() {
			s = append(s, chunkText(u))
		}
		return s
	}(), ""), `elicitation: {"action":"accept","content":{"name":"Ada"}}`) {
		t.Fatal("elicitation answer not echoed")
	}
	data, _ := os.ReadFile(e.transcript(sid))
	if !strings.Contains(string(data), `permission: {\"outcome\"`) {
		t.Fatal("permission outcome not recorded as a tool result")
	}

	optionID = "reject"
	c.prompt(sid, "fake:permission")
	ups := c.allUpdates()
	last := ""
	for _, u := range ups {
		if u["sessionUpdate"] == "tool_call_update" {
			last = u["status"].(string)
		}
	}
	if last != "failed" {
		t.Fatalf("rejected tool status = %s", last)
	}
}

// fake:bash runs unasked when settings.json has the exact rule, which is read again at each question.
func TestPermissionByARule(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	c.answer = func(string) any {
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow-once"}}
	}
	sid := c.newSession(e.cwd)
	asked := func(allow string) int {
		t.Helper()
		err := os.MkdirAll(e.cfg, 0o700)
		if err == nil {
			err = os.WriteFile(filepath.Join(e.cfg, "settings.json"), []byte(`{"permissions":{"allow":[`+allow+`]}}`), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		before := len(c.requests)
		c.mu.Unlock()
		c.prompt(sid, "fake:bash make test")
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.requests) - before
	}
	if got := []int{asked(`"Bash(make)"`), asked(`"Bash(make test)"`), asked(``)}; !slices.Equal(got, []int{1, 0, 1}) {
		t.Fatalf("questions = %v, want 1, 0, 1", got)
	}
}

// D-375: Auto mode and Bypass permissions are there only in a session that `_meta` opened for them, as Lunafold's adapter
// opens them, and a tool then runs unasked.
func TestMetaOpensTheModesThatDoNotAsk(t *testing.T) {
	e := newEnv(t)
	a, err := claude.New(claude.Options{Role: contract.DeviceLaptop, ConfigDir: e.cfg})
	if err != nil {
		t.Fatal(err)
	}
	for picked, offered := range map[string]string{
		"":                  "default acceptEdits plan",
		"auto":              "default acceptEdits plan auto",
		"bypassPermissions": "default acceptEdits plan auto bypassPermissions",
	} {
		c := e.start(t)
		c.answer = func(string) any {
			return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow-once"}}
		}
		sid := c.newSession(e.cwd)
		c.prompt(sid, "fake:echo hello")
		modes := c.mustCall("session/resume", map[string]any{"sessionId": sid, "cwd": e.cwd, "mcpServers": []any{}, "_meta": a.SessionMeta(picked)})["modes"].(map[string]any)
		var ids []string
		for _, m := range modes["availableModes"].([]any) {
			ids = append(ids, m.(map[string]any)["id"].(string))
		}
		if got := strings.Join(ids, " "); got != offered {
			t.Errorf("%q: modes %s, want %s", picked, got, offered)
		}
		for _, mode := range contract.OwnerYesModes {
			_, refused := c.call("session/set_mode", map[string]any{"sessionId": sid, "modeId": mode})
			c.prompt(sid, "fake:permission")
			c.mu.Lock()
			asked := len(c.requests)
			c.requests = nil
			c.mu.Unlock()
			if open := strings.Contains(offered, mode); open != (refused == nil) || open != (asked == 0) {
				t.Errorf("%q: %s refused with %+v, and a tool asked %d times", picked, mode, refused, asked)
			}
			c.mustCall("session/set_mode", map[string]any{"sessionId": sid, "modeId": "default"})
		}
	}
}

// As the adapter does it: a new process goes on in the mode of the transcript's last prompt, and in the one that asks where
// `_meta` leaves that mode closed.
func TestResumesInTheModeOfTheLastPrompt(t *testing.T) {
	e := newEnv(t)
	a, err := claude.New(claude.Options{Role: contract.DeviceLaptop, ConfigDir: e.cfg})
	if err != nil {
		t.Fatal(err)
	}
	c := e.start(t)
	sid := c.newSession(e.cwd)
	c.prompt(sid, "fake:echo hello")
	resume := func(picked string) (*client, string) {
		c := e.start(t)
		res := c.mustCall("session/resume", map[string]any{"sessionId": sid, "cwd": e.cwd, "mcpServers": []any{}, "_meta": a.SessionMeta(picked)})
		return c, res["modes"].(map[string]any)["currentModeId"].(string)
	}
	for _, mode := range []string{"acceptEdits", "bypassPermissions"} {
		c, _ := resume(mode)
		c.mustCall("session/set_mode", map[string]any{"sessionId": sid, "modeId": mode})
		c.prompt(sid, "fake:echo hello")
		if _, got := resume(mode); got != mode {
			t.Errorf("after a prompt in %s: resumed in %s", mode, got)
		}
	}
	if _, got := resume(""); got != "default" {
		t.Errorf("closed to Bypass permissions: resumed in %s", got)
	}
}

func TestCancelTruncateAndLoad(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	sid := c.newSession(e.cwd)
	ch := c.request("session/prompt", map[string]any{"sessionId": sid,
		"prompt": []map[string]any{{"type": "text", "text": "fake:echo started\nfake:sleep 20000"}}})
	c.waitUpdate(t, func(u map[string]any) bool { return chunkText(u) == "started" })
	c.send(rpcOut{JSONRPC: "2.0", Method: "session/cancel", Params: map[string]any{"sessionId": sid}})
	m := c.wait(ch)
	var res struct{ StopReason string }
	if err := json.Unmarshal(m.Result, &res); err != nil || res.StopReason != "cancelled" {
		t.Fatalf("cancel = %s", m.Result)
	}
	path := e.transcript(sid)
	recs := records(t, path)
	if !strings.Contains(fmt.Sprint(recs[len(recs)-1]["message"]), "[Request interrupted by user]") || turnState(t, path) != contract.TurnIdle {
		t.Fatalf("cancelled turn: last record %v", recs[len(recs)-1])
	}

	before := len(records(t, path))
	c.prompt(sid, "fake:echo keep", "fake:echo dropped", "fake:truncate 1")
	after := records(t, path)
	var replies []string
	for _, r := range after[before:] {
		if r["type"] == "assistant" {
			replies = append(replies, fmt.Sprint(r["message"].(map[string]any)["content"]))
		}
	}
	if len(after) != before+4 || len(replies) != 2 || !strings.Contains(replies[0], "keep") || !strings.Contains(replies[1], "Done.") {
		t.Fatalf("truncate: %d → %d records, replies %v", before, len(after), replies) // user, last-prompt, keep, Done.
	}

	// a new process loads the session: the history is replayed before the response
	c2 := e.start(t)
	c2.mustCall("initialize", map[string]any{"protocolVersion": 1})
	c2.mustCall("session/load", map[string]any{"sessionId": sid, "cwd": e.cwd, "mcpServers": []any{}})
	c2.mu.Lock()
	order := append([]string(nil), c2.responded...)
	ups := append([]map[string]any(nil), c2.updates...)
	c2.mu.Unlock()
	if len(ups) < 3 || order[len(order)-1] != "response" || ups[0]["sessionUpdate"] != "user_message_chunk" {
		t.Fatalf("load replay: %v %v", order, ups)
	}
}

func TestCrashAndContinuationOnResume(t *testing.T) {
	e := newEnv(t)
	crashed := func() string {
		c := e.start(t)
		sid := c.newSession(e.cwd)
		c.request("session/prompt", map[string]any{"sessionId": sid,
			"prompt": []map[string]any{{"type": "text", "text": "fake:echo working\nfake:crash"}}})
		select {
		case err := <-c.exited:
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != 1 {
				t.Fatalf("crash exit = %v", err)
			}
			c.exited <- err
		case <-time.After(10 * time.Second):
			t.Fatal("fake:crash did not exit")
		}
		if turnState(t, e.transcript(sid)) != contract.TurnMidTurn {
			t.Fatal("a crashed turn must read as interrupted")
		}
		return sid
	}

	sid := crashed()
	c := e.start(t, "CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1")
	c.mustCall("initialize", map[string]any{"protocolVersion": 1})
	c.mustCall("session/resume", map[string]any{"sessionId": sid, "cwd": e.cwd, "mcpServers": []any{}})
	c.waitUpdate(t, func(u map[string]any) bool { return strings.HasPrefix(chunkText(u), "Continuing") })
	for i := 0; turnState(t, e.transcript(sid)) != contract.TurnIdle; i++ {
		if i == 500 {
			t.Fatal("continuation turn did not end")
		}
		time.Sleep(5 * time.Millisecond)
	}

	sid2 := crashed()
	c3 := e.start(t, "CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1", "FAKE_ACP_NO_AUTO_CONTINUE=1")
	c3.mustCall("initialize", map[string]any{"protocolVersion": 1})
	c3.mustCall("session/resume", map[string]any{"sessionId": sid2, "cwd": e.cwd, "mcpServers": []any{}})
	c3.waitUpdate(t, kind("available_commands_update"))
	time.Sleep(200 * time.Millisecond)
	if len(c3.allUpdates()) != 1 || turnState(t, e.transcript(sid2)) != contract.TurnMidTurn {
		t.Fatal("continued although FAKE_ACP_NO_AUTO_CONTINUE=1")
	}
	// the resumed session takes prompts and ends the interrupted turn with a new one
	if stop := c3.prompt(sid2, "fake:echo again"); stop != "end_turn" || turnState(t, e.transcript(sid2)) != contract.TurnIdle {
		t.Fatalf("prompt after resume: %s", stop)
	}
}

// The slash commands follow every answer that opens a session, as with claude-agent-acp 0.118.1: also before the reply that
// was cut goes on, and with nothing that turns it off.
func TestCommandsFollowEveryOpening(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	open := map[string]any{"sessionId": c.newSession(e.cwd), "cwd": e.cwd, "mcpServers": []any{}}
	c.prompt(open["sessionId"].(string), "fake:echo hello")
	for i, method := range []string{"session/new", "session/resume", "session/load"} {
		if i > 0 {
			c = e.start(t)
			c.mustCall(method, open)
		}
		c.waitUpdate(t, kind("available_commands_update"))
		c.mu.Lock()
		first := c.responded[0]
		if method == "session/load" { // its history comes before the answer
			first = c.responded[len(c.responded)-2]
		}
		c.mu.Unlock()
		if first != "response" {
			t.Errorf("%s: the commands came before the answer: %v", method, c.responded)
		}
	}
}

// A message of several blocks stands in the conversation block by block, as Claude Code writes it, and all of it runs.
func TestAMessageOfTwoBlocks(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	sid := c.newSession(e.cwd)
	blocks := []any{map[string]any{"type": "text", "text": "fake:echo one"}, map[string]any{"type": "text", "text": "fake:echo two"}}
	c.mustCall("session/prompt", map[string]any{"sessionId": sid, "prompt": blocks})
	if said := records(t, e.transcript(sid))[0]["message"].(map[string]any)["content"]; !reflect.DeepEqual(said, blocks) {
		t.Errorf("the message stands there as %v", said)
	}
	c.waitUpdate(t, func(u map[string]any) bool { return chunkText(u) == "two" })
}

// A program that needs a moment to end goes on writing after the cancel, and its turn ends after it.
func TestProgramsThatEndLate(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	sid := c.newSession(e.cwd)
	beacon := filepath.Join(e.home, "beats.log")
	cut := func(line, first string) {
		t.Helper()
		ch := c.request("session/prompt", map[string]any{"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": line}}})
		for i := 0; ; i++ {
			if b, err := os.ReadFile(filepath.Join(e.cwd, filepath.FromSlash(first))); err == nil && len(b) > 0 {
				break
			}
			if i == 1000 {
				t.Fatalf("%s: %s was not written", line, first)
			}
			time.Sleep(5 * time.Millisecond)
		}
		at := time.Now()
		c.send(rpcOut{JSONRPC: "2.0", Method: "session/cancel", Params: map[string]any{"sessionId": sid}})
		if m := c.wait(ch); !strings.Contains(string(m.Result), "cancelled") || time.Since(at) < 300*time.Millisecond {
			t.Errorf("%s: %s after %v", line, m.Result, time.Since(at))
		}
	}

	cut("fake:append out/rows.csv 10 300", "out/rows.csv")
	rows, _ := os.ReadFile(filepath.Join(e.cwd, "out", "rows.csv"))
	if lines := strings.Split(strings.TrimSpace(string(rows)), "\n"); len(lines) < 5 || lines[len(lines)-1] != "END" {
		t.Errorf("the export has %d lines, the last %q", len(lines), lines[len(lines)-1])
	}

	cut("fake:work "+beacon+" one 100 10 300", "work/one/t002.md")
	c.prompt(sid, "fake:work "+beacon+" two 2 1 0")
	files := map[string]string{"wrote": "t", "late": "l"}
	var seen []string
	for _, b := range records(t, beacon) {
		if b["sid"] != sid || b["cwd"] != e.cwd || b["mode"] != "default" || b["run"] == "" || b["t"].(float64) == 0 {
			t.Fatalf("beacon line %v", b)
		}
		label, what := b["label"].(string), b["what"].(string)
		if k := files[what]; k != "" {
			name := fmt.Sprintf("%s%03.0f.md", k, b["i"].(float64))
			if text, _ := os.ReadFile(filepath.Join(e.cwd, "work", label, name)); string(text) != label+" "+name {
				t.Errorf("%s/%s holds %q", label, name, text)
			}
		}
		if s := label + " " + what; len(seen) == 0 || seen[len(seen)-1] != s {
			seen = append(seen, s)
		}
	}
	if want := []string{"one start", "one wrote", "one late", "one cut", "two start", "two wrote", "two done"}; !slices.Equal(seen, want) {
		t.Errorf("the beacon tells %v, want %v", seen, want)
	}
}

// An agent of another kind counts its work in the same beacon, so a test can see that two never work at the same time.
func TestWorkOfAnotherAgent(t *testing.T) {
	e := newEnv(t)
	c := e.start(t, "FAKE_ACP_PROFILE=opencode")
	sid := c.newSession(e.cwd)
	beacon := filepath.Join(e.home, "beats.log")
	c.prompt(sid, "fake:work "+beacon+" three 2 1 0")
	var seen []string
	for _, b := range records(t, beacon) {
		if b["sid"] != sid || b["cwd"] != e.cwd || b["mode"] != "build" {
			t.Fatalf("beacon line %v", b)
		}
		seen = append(seen, b["what"].(string))
	}
	if want := []string{"start", "wrote", "wrote", "done"}; !slices.Equal(seen, want) {
		t.Errorf("the beacon tells %v, want %v", seen, want)
	}
	if text, _ := os.ReadFile(filepath.Join(e.cwd, "work", "three", "t002.md")); string(text) != "three t002.md" {
		t.Errorf("the second file holds %q", text)
	}
}

func TestHangStopsResponding(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	sid := c.newSession(e.cwd)
	ch := c.request("session/prompt", map[string]any{"sessionId": sid,
		"prompt": []map[string]any{{"type": "text", "text": "fake:hang"}}})
	select {
	case m := <-ch:
		t.Fatalf("answered after fake:hang: %+v", m)
	case <-time.After(200 * time.Millisecond):
	}
	if _, err := c.stdin.Write([]byte(`{"jsonrpc":"2.0","id":99,"method":"initialize","params":{}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	_ = c.stdin.Close()
	select {
	case err := <-c.exited:
		t.Fatalf("a hung agent exited on its own: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := c.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-c.exited
	c.exited <- nil
}
