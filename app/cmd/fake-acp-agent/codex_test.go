//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/codex/codextest"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// codexProgram is what the cases below run: the fake, or a published Codex behind codex-acp.
type codexProgram struct {
	version string
	argv    []string
	codex   string           // the program itself
	model   *codextest.Model // nil: the fake
}

// TestCodexHabits holds what Codex does and Lunafold's adapter builds on (agents.md §8). The same cases run against the fake in
// every test run, and with LUNAFOLD_REAL_CODEX against the published programs, every night. One that fails only there is a
// change in Codex: the fake is wrong then, and the adapter may be.
func TestCodexHabits(t *testing.T) {
	fake := filepath.Join(filepath.Dir(bin), "codex")
	if err := os.Link(bin, fake); err != nil && !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	programs := []codexProgram{{version: "0.171.0", argv: []string{bin}, codex: fake}}
	if real := codextest.Programs(t); len(real) > 0 {
		model := codextest.StartModel(t)
		for _, p := range real {
			programs = append(programs, codexProgram{version: p.Version, codex: p.Codex, model: model,
				argv: []string{"node", filepath.Join(p.Prefix, "node_modules/@agentclientprotocol/codex-acp/dist/index.js")}})
		}
	}
	for _, p := range programs {
		name := "fake"
		if p.model != nil {
			name = "codex " + p.version
		}
		t.Run(name, func(t *testing.T) {
			for _, c := range codexHabits {
				t.Run(c.name, func(t *testing.T) { c.run(newCodexHome(t, p)) })
			}
		})
	}
}

// codexHome is a computer with one project, whose folder has characters that an address cannot hold, and some that it can.
type codexHome struct {
	*testing.T
	p        codexProgram
	dir, cwd string
}

func newCodexHome(t *testing.T, p codexProgram) *codexHome {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &codexHome{T: t, p: p, dir: dir, cwd: filepath.Join(dir, "dev", "my über app [1]")}
	for _, d := range []string{h.cwd, filepath.Join(dir, "tmp")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	model := p.model
	if model == nil {
		model = &codextest.Model{} // the fake needs only to see that there is one
	}
	model.Settings(t, h.home())
	return h
}

func (h *codexHome) home() string { return filepath.Join(h.dir, ".codex") }

func (h *codexHome) env() []string {
	// a temporary folder beside Codex's home: Codex warns when it lies in one
	return append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + h.dir, "TMPDIR=" + filepath.Join(h.dir, "tmp"), "CODEX_HOME=" + h.home(), "CODEX_PATH=" + h.p.codex, "NO_BROWSER=1"},
		codextest.Offline()...)
}

// codexRun is a running agent.
type codexRun struct {
	*client
	h   *codexHome
	mu  sync.Mutex
	raw bytes.Buffer // all it has sent
}

func (r *codexRun) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.raw.Write(p)
}

func (h *codexHome) start(env ...string) *codexRun {
	h.Helper()
	cmd := exec.Command(h.p.argv[0], h.p.argv[1:]...)
	cmd.Dir, cmd.Env, cmd.SysProcAttr = h.cwd, append(h.env(), env...), &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		h.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		h.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		h.Fatal(err)
	}
	r := &codexRun{h: h, client: &client{t: h.T, cmd: cmd, stdin: stdin, exited: make(chan error, 1), waiting: map[string]chan rpcMessage{},
		answer: func(string) any { return map[string]any{} }}}
	go r.read(io.TeeReader(stdout, r))
	h.Cleanup(func() {
		r.kill()
	})
	if _, err := r.call("initialize", contract.NewAcpInitializeParams("0.0.0")); err != nil {
		h.Fatalf("initialize: %+v", err)
	}
	return r
}

// call waits longer than the client of the other fake: a real program on a busy computer takes its time.
func (r *codexRun) call(method string, params any) (json.RawMessage, *rpcError) {
	r.h.Helper()
	m := r.wait(r.request(method, params))
	return m.Result, m.Error
}

func (r *codexRun) wait(ch <-chan rpcMessage) rpcMessage {
	r.h.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(time.Minute):
		r.h.Fatal("no answer")
		return rpcMessage{}
	}
}

func (r *codexRun) new() string {
	r.h.Helper()
	res, err := r.call("session/new", map[string]any{"cwd": r.h.cwd, "mcpServers": []any{}})
	var s struct{ SessionID string }
	if err != nil || json.Unmarshal(res, &s) != nil || s.SessionID == "" {
		r.h.Fatalf("session/new: %s %+v", res, err)
	}
	return s.SessionID
}

// resume returns the mode that the agent reports.
func (r *codexRun) resume(sid string) string {
	r.h.Helper()
	res, err := r.call("session/resume", map[string]any{"sessionId": sid, "cwd": r.h.cwd, "mcpServers": []any{}})
	var s struct {
		Modes struct{ CurrentModeID string }
	}
	if err != nil || json.Unmarshal(res, &s) != nil {
		r.h.Fatalf("session/resume: %s %+v", res, err)
	}
	return s.Modes.CurrentModeID
}

func (r *codexRun) must(method string, params map[string]any) {
	r.h.Helper()
	if _, err := r.call(method, params); err != nil {
		r.h.Fatalf("%s: %+v", method, err)
	}
}

func (r *codexRun) begin(sid string, lines ...string) <-chan rpcMessage {
	return r.request("session/prompt", map[string]any{"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": strings.Join(lines, "\n")}}})
}

// say prompts and returns how the reply ended, or the code of its error.
func (r *codexRun) say(sid string, lines ...string) string {
	r.h.Helper()
	return ended(r.wait(r.begin(sid, lines...)))
}

func ended(m rpcMessage) string {
	if m.Error != nil {
		return strconv.Itoa(m.Error.Code)
	}
	var res struct{ StopReason string }
	_ = json.Unmarshal(m.Result, &res)
	return res.StopReason
}

// ask is say; it returns what the agent said.
func (r *codexRun) ask(sid string, lines ...string) string {
	r.h.Helper()
	n := len(r.allUpdates())
	r.say(sid, lines...)
	text := ""
	for _, u := range r.allUpdates()[n:] {
		text += chunkText(u)
	}
	return text
}

// end closes the agent's input and waits until it is gone.
func (r *codexRun) end() {
	r.h.Helper()
	r.stdin.Close()
	select {
	case err := <-r.exited:
		r.exited <- err
	case <-time.After(time.Minute):
		r.h.Fatal("the agent stays although its input is closed")
	}
}

// kill ends it as a power loss does.
func (r *codexRun) kill() {
	_ = syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
	r.exited <- <-r.exited
}

// said reports whether text is in anything that the agent sent.
func (r *codexRun) said(text string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Contains(r.raw.String(), text)
}

// questions are those that the owner was asked. codex-acp has other requests too.
func (r *codexRun) questions() (out []string) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	for _, q := range r.requests {
		if q.Method == "session/request_permission" {
			out = append(out, string(q.Params))
		}
	}
	return out
}

func (h *codexHome) until(what string, ok func() bool) {
	h.Helper()
	for end := time.Now().Add(time.Minute); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			h.Fatalf("waited a minute: %s", what)
		}
	}
}

// codexFile is a session's file.
type codexFile struct {
	path  string
	raw   []byte
	lines []codexFileLine
}

type codexFileLine struct {
	Ordinal *int
	Type    string
	Payload map[string]any
}

func (h *codexHome) file(sid string) *codexFile {
	h.Helper()
	found, _ := filepath.Glob(filepath.Join(h.home(), "sessions", "*", "*", "*", "rollout-*-"+sid+".jsonl"))
	if len(found) != 1 {
		return nil
	}
	f := &codexFile{path: found[0]}
	var err error
	if f.raw, err = os.ReadFile(f.path); err != nil {
		h.Fatal(err)
	}
	for line := range bytes.Lines(f.raw) {
		if !bytes.HasSuffix(line, []byte("\n")) {
			break // it is being written
		}
		var l codexFileLine
		if err := json.Unmarshal(line, &l); err != nil {
			h.Fatalf("%q: %v", line, err)
		}
		f.lines = append(f.lines, l)
	}
	return f
}

// find returns where the first line stands that is an event of a kind, or a finished item of it; -1 without one.
func (f *codexFile) find(kind string) int {
	return slices.IndexFunc(f.lines, func(l codexFileLine) bool {
		item, _ := l.Payload["item"].(map[string]any)
		return l.Type == "event_msg" && (l.Payload["type"] == kind || item["type"] == kind)
	})
}

func (f *codexFile) items(kind string) (out []map[string]any) {
	for _, l := range f.lines {
		if item, _ := l.Payload["item"].(map[string]any); l.Type == "event_msg" && item["type"] == kind {
			out = append(out, item)
		}
	}
	return out
}

// beats is a command that writes into <folder>/beat as long as it lives. Its process number says nothing: in Codex's sandbox on
// Linux it is another one.
const beats = "echo begun; while :; do echo x >> beat; sleep 0.1; done"

func (h *codexHome) beat() int64 {
	st, err := os.Stat(filepath.Join(h.cwd, "beat"))
	if err != nil {
		return 0
	}
	return st.Size()
}

func option(id string) func(string) any {
	return func(string) any {
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": id}}
	}
}

func since(v, floor string) bool { return v >= floor } // both have the form 0.1xx.x

var codexHabits = []struct {
	name string
	run  func(h *codexHome)
}{
	{"a title alone saves a session without a prompt", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.must("session/set_mode", map[string]any{"sessionId": sid, "modeId": "read-only"})
		if h.file(sid) != nil {
			h.Error("a file before a title and a prompt")
		}
		r.must("session/set_title", map[string]any{"sessionId": sid, "title": "New session"})
		if f := h.file(sid); f == nil || f.lines[0].Type != "session_meta" || f.find("task_started") >= 0 {
			h.Fatalf("after the title: %+v", f)
		}
		r.end()
		if index, _ := os.ReadFile(filepath.Join(h.home(), "session_index.jsonl")); !strings.Contains(string(index), `"id":"`+sid+`","thread_name":"New session"`) {
			h.Errorf("the names: %s", index)
		}
		r = h.start()
		r.resume(sid)
		if got := r.ask(sid, "fake:echo the first words"); got != "the first words" {
			h.Errorf("it said %q", got)
		}
	}},
	{"a session with neither is gone with its process", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.end()
		r = h.start()
		if _, err := r.call("session/resume", map[string]any{"sessionId": sid, "cwd": h.cwd}); err == nil || err.Code != codeInternalError || !r.said("no rollout found for thread id "+sid) {
			h.Errorf("resume: %+v", err)
		}
	}},
	{"what it says and does is in its file under the live ids", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.must("session/set_mode", map[string]any{"sessionId": sid, "modeId": "workspace-write"})
		prompt := []string{"please", "fake:think a thought", "fake:echo hello world", "fake:write notes/a.txt one line", "fake:read notes/a.txt", "fake:ls notes",
			"fake:run echo out; exit 3", "fake:echo the end"}
		if stop := r.say(sid, prompt...); stop != "end_turn" {
			h.Fatalf("it ended with %s", stop)
		}
		texts, calls := map[any]string{}, map[any]map[string]any{}
		for _, u := range r.allUpdates() {
			switch u["sessionUpdate"] {
			case "agent_message_chunk", "agent_thought_chunk":
				texts[u["messageId"]] += u["content"].(map[string]any)["text"].(string)
			case "tool_call", "tool_call_update":
				if calls[u["toolCallId"]] == nil {
					calls[u["toolCallId"]] = map[string]any{}
				}
				maps.Copy(calls[u["toolCallId"]], u)
			case "user_message_chunk":
				h.Errorf("the prompt came back live: %v", u)
			}
		}
		f := h.file(sid)
		meta := f.lines[0].Payload
		if meta["id"] != sid || meta["cwd"] != h.cwd || meta["cli_version"] != h.p.version || meta["originator"] != "lunafold" || meta["history_mode"] != "paginated" {
			h.Errorf("the first line: %v", meta)
		}
		for i, l := range f.lines {
			if l.Ordinal == nil || *l.Ordinal != i {
				h.Fatalf("line %d has the number %v", i, l.Ordinal)
			}
			if p := l.Payload; l.Type == "turn_context" && (p["approval_policy"] != "on-request" || p["approvals_reviewer"] != "user" || p["sandbox_policy"].(map[string]any)["type"] != "workspace-write") {
				h.Errorf("turn_context: %v", p)
			}
		}
		text := func(it map[string]any) string { return it["content"].([]any)[0].(map[string]any)["text"].(string) }
		if u := f.items("UserMessage"); len(u) != 1 || text(u[0]) != strings.Join(prompt, "\n") {
			h.Errorf("the prompt in the file: %v", u)
		}
		said := f.items("AgentMessage")
		if len(said) != 2 || text(said[0]) != "hello world" || text(said[1]) != "the end" || texts[said[0]["id"]] != "hello world" || texts[said[1]["id"]] != "the end" {
			h.Errorf("messages %v, live %v", said, texts)
		}
		if th := f.items("Reasoning"); len(th) != 1 || th[0]["summary_text"].([]any)[0] != "a thought" || texts[th[0]["id"]] != "a thought" {
			h.Errorf("reasoning %v, live %v", th, texts)
		}
		path := filepath.Join(h.cwd, "notes", "a.txt")
		edits := f.items("FileChange")
		if len(edits) != 1 || edits[0]["status"] != "completed" || fmt.Sprint(edits[0]["changes"]) != fmt.Sprint(map[string]any{path: map[string]any{"type": "add", "content": "one line\n"}}) {
			h.Errorf("edits %v", edits)
		} else if c := calls[edits[0]["id"]]; c["kind"] != "edit" || c["title"] != "Editing files" || c["status"] != "completed" {
			h.Errorf("the edit live: %v", c)
		}
		cmds := f.items("CommandExecution")
		if len(cmds) != 3 || len(calls) != 4 {
			h.Fatalf("commands %v, live %v", cmds, calls)
		}
		for i, want := range []struct{ kind, title, status, output string }{{"read", "Read file '" + path + "'", "completed", "one line\n"},
			{"read", "List files in 'notes'", "completed", "a.txt\n"}, {"execute", "echo out; exit 3", "failed", "out\n"}} {
			it, c := cmds[i], calls[cmds[i]["id"]]
			if it["status"] != want.status || it["aggregated_output"] != want.output || !strings.HasSuffix(it["cwd"].(string), "/dev/my%20%C3%BCber%20app%20[1]") || !strings.HasPrefix(it["cwd"].(string), "file:///") {
				h.Errorf("command %d: %v", i, it)
			}
			if c["kind"] != want.kind || c["title"] != want.title || c["status"] != want.status {
				h.Errorf("command %d live: %v", i, c)
			}
		}
		if n := f.find("task_complete"); n < 0 || f.lines[n].Payload["last_agent_message"] != "the end" || f.lines[n].Payload["turn_id"] != f.lines[f.find("task_started")].Payload["turn_id"] {
			h.Errorf("the end of the reply: %v", f.lines[n].Payload)
		}
	}},
	{"a message that was cut is in no file", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		reply := r.begin(sid, "fake:echo a whole message", "fake:stream 1000 20")
		h.until("the reply runs", func() bool { return r.said("chunk 3") })
		r.send(rpcOut{JSONRPC: "2.0", Method: "session/cancel", Params: map[string]any{"sessionId": sid}})
		if stop := ended(r.wait(reply)); stop != "cancelled" {
			h.Errorf("it ended with %s", stop)
		}
		f := h.file(sid)
		if n := f.find("turn_aborted"); n < 0 || f.lines[n].Payload["reason"] != "interrupted" || len(f.items("AgentMessage")) != 1 || bytes.Contains(f.raw, []byte("chunk 1")) {
			h.Errorf("the file: %s", f.raw[max(0, len(f.raw)-2000):])
		}
		if got := r.ask(sid, "fake:context"); !strings.Contains(got, "a whole message") || strings.Contains(got, "chunk 1") {
			h.Errorf("the model gets %s", got)
		}
	}},
	{"a command runs on after a Stop, and its line comes last", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		reply := r.begin(sid, "fake:run "+beats)
		h.until("the command runs", func() bool { return h.beat() > 0 && r.said(`"tool_call"`) })
		r.send(rpcOut{JSONRPC: "2.0", Method: "session/cancel", Params: map[string]any{"sessionId": sid}})
		if stop := ended(r.wait(reply)); stop != "cancelled" || len(h.file(sid).items("CommandExecution")) != 0 {
			h.Errorf("after the Stop: %s, %v", stop, h.file(sid).items("CommandExecution"))
		}
		at := h.beat()
		h.until("the command goes on", func() bool { return h.beat() > at+4 })
		r.end()
		h.until("the command ends with the agent", func() bool {
			at := h.beat()
			time.Sleep(500 * time.Millisecond)
			return h.beat() == at
		})
		f := h.file(sid)
		if cmds := f.items("CommandExecution"); len(cmds) == 0 && h.p.model != nil {
			h.Log("its line never came, as once in a while") // the adapter counts on nothing here
		} else if len(cmds) != 1 || cmds[0]["status"] != "failed" || cmds[0]["exit_code"] != -1.0 || cmds[0]["aggregated_output"] != "begun\n" || f.find("CommandExecution") < f.find("turn_aborted") {
			h.Errorf("its line: %v", cmds)
		}
	}},
	{"a command that a reply leaves running has its line at its own end", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		if got := r.ask(sid, "fake:leave echo up; sleep 3; echo down", "fake:echo it runs"); got != "it runs" {
			h.Errorf("it said %q", got)
		}
		f := h.file(sid)
		first := f.lines[f.find("task_started")].Payload["turn_id"]
		if f.find("CommandExecution") >= 0 || f.find("task_complete") < 0 {
			h.Error("the line is there already, or the reply has no end")
		}
		r.say(sid, "fake:echo next")
		h.until("its line", func() bool { return h.file(sid).find("CommandExecution") >= 0 })
		f = h.file(sid)
		if l := f.lines[f.find("CommandExecution")].Payload; l["turn_id"] != first || f.items("CommandExecution")[0]["aggregated_output"] != "up\ndown\n" {
			h.Errorf("its line: %v", l)
		}
	}},
	{"a No ends the reply", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.must("session/set_mode", map[string]any{"sessionId": sid, "modeId": "workspace-write"})
		r.answer = option("allow_once")
		if got := r.ask(sid, "fake:permission", "fake:echo after the question"); got != "after the question" {
			h.Errorf("after a yes it said %q", got)
		}
		cmds := h.file(sid).items("CommandExecution")
		if len(cmds) != 1 || cmds[0]["status"] != "completed" || cmds[0]["aggregated_output"] != "fake\n" {
			h.Errorf("after a yes: %v", cmds)
		}
		r.answer = option("cancel")
		if stop := r.say(sid, "fake:permission", "fake:echo not said"); stop != "cancelled" {
			h.Errorf("after a no it ended with %s", stop)
		}
		live := map[any]any{}
		for _, u := range r.allUpdates() {
			if u["status"] != nil {
				live[u["toolCallId"]] = u["status"]
			}
			if strings.Contains(chunkText(u), "not") {
				h.Error("the reply went on after the no")
			}
		}
		f := h.file(sid)
		cmds = f.items("CommandExecution")
		if since(h.p.version, "0.178") != (len(cmds) == 2) || len(cmds) == 2 && cmds[1]["status"] != "declined" || f.find("turn_aborted") < 0 {
			h.Errorf("after a no the file has %v", cmds)
		}
		var kinds []string
		for _, q := range r.questions() {
			var p struct {
				Options []struct{ OptionID, Kind string }
			}
			_ = json.Unmarshal([]byte(q), &p)
			for _, o := range p.Options {
				kinds = append(kinds, o.Kind)
			}
		}
		if want := []string{"allow_once", "allow_always", "reject_once", "allow_once", "allow_always", "reject_once"}; !slices.Equal(kinds, want) || !slices.Contains(slices.Collect(maps.Values(live)), any("failed")) {
			h.Errorf("answers %v, calls %v", kinds, live)
		}
	}},
	{"Read-only asks before an edit, Workspace access does not", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.must("session/set_mode", map[string]any{"sessionId": sid, "modeId": "read-only"})
		r.answer = option("cancel")
		if stop := r.say(sid, "fake:write a.txt x"); stop != "cancelled" || exists(filepath.Join(h.cwd, "a.txt")) || len(h.file(sid).items("FileChange")) != 0 {
			h.Errorf("after a no: %s, %v", stop, h.file(sid).items("FileChange"))
		}
		r.answer = option("allow_once")
		if stop := r.say(sid, "fake:write a.txt x"); stop != "end_turn" || !exists(filepath.Join(h.cwd, "a.txt")) {
			h.Errorf("after a yes: %s", stop)
		}
		r.must("session/set_mode", map[string]any{"sessionId": sid, "modeId": "workspace-write"})
		if stop := r.say(sid, "fake:write b.txt x"); stop != "end_turn" || len(r.questions()) != 2 {
			h.Errorf("in Workspace access: %s after %d questions", stop, len(r.questions()))
		}
		if q := r.questions(); !strings.Contains(q[0], `"kind":"edit"`) {
			h.Errorf("the question: %s", q[0])
		}
	}},
	{"a review runs in the sandbox of the prompt before, and never asks", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.must("session/set_mode", map[string]any{"sessionId": sid, "modeId": "workspace-write"})
		r.say(sid, "fake:echo one")
		r.must("session/set_mode", map[string]any{"sessionId": sid, "modeId": "read-only"})
		r.answer = option("cancel")
		if stop := r.say(sid, "/review", "fake:run touch reviewed"); stop != "end_turn" || !exists(filepath.Join(h.cwd, "reviewed")) || len(r.questions()) != 0 {
			h.Errorf("a review in Read-only: %s after %d questions, changed the folder: %v", stop, len(r.questions()), exists(filepath.Join(h.cwd, "reviewed")))
		}
	}},
	{"a resume says OK although the file is gone", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.say(sid, "one")
		r.end()
		path := h.file(sid).path
		if err := os.Rename(path, path+".away"); err != nil {
			h.Fatal(err)
		}
		r = h.start()
		r.resume(sid)
		if got := r.say(sid, "two"); got != "-32603" || !r.said("thread not found: "+sid) {
			h.Errorf("the prompt ended with %s", got)
		}
		r.end()
		// a file under another name does not help: Codex looks where it was
		if err := os.Rename(path+".away", strings.Replace(path, "rollout-20", "rollout-19", 1)); err != nil {
			h.Fatal(err)
		}
		r = h.start()
		r.resume(sid)
		if got := r.say(sid, "two"); got != "-32603" {
			h.Errorf("under another name the prompt ended with %s", got)
		}
		if _, err := newCodexHome(h.T, h.p).start().call("session/resume", map[string]any{"sessionId": sid, "cwd": h.cwd}); err == nil || err.Code != codeInternalError {
			h.Errorf("on a computer that never had it: %+v", err)
		}
	}},
	{"one writer at a time", func(h *codexHome) {
		a := h.start()
		sid := a.new()
		a.say(sid, "one")
		lock := filepath.Join(h.home(), "thread-writer-locks", sid+".lock")
		held := func() bool {
			f, err := os.OpenFile(lock, os.O_RDWR, 0)
			if err != nil {
				return false
			}
			defer f.Close()
			free, err := tryLock(f, true)
			return err == nil && !free
		}
		if !held() {
			h.Error("nobody holds the session's lock")
		}
		b := h.start()
		if _, err := b.call("session/resume", map[string]any{"sessionId": sid, "cwd": h.cwd}); err == nil || err.Code != -32600 || !b.said(`"reason":"thread_active_writer"`) {
			h.Errorf("a second one: %+v", err)
		}
		a.end()
		if exists(lock) {
			h.Error("the lock file stays")
		}
		b.resume(sid)
		b.begin(sid, "fake:stream 1000 20")
		h.until("the reply runs", func() bool { return b.said("chunk 3") })
		b.kill()
		h.until("nobody holds the lock after a kill", func() bool { return !held() })
		if !exists(lock) {
			h.Error("a kill took the lock file away")
		}
		if f := h.file(sid); f.find("turn_aborted") >= 0 || bytes.Contains(f.raw, []byte("chunk 1")) {
			h.Error("the file of a killed reply has an end, or its text")
		}
		c := h.start()
		c.resume(sid)
		if got := c.ask(sid, "fake:context"); !strings.Contains(got, `"one"`) || strings.Contains(got, "chunk 1") {
			h.Errorf("after a kill the model gets %s", got)
		}
	}},
	{"what is written to a file that was replaced is lost", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.say(sid, "one")
		f := h.file(sid)
		if err := os.WriteFile(f.path+".new", f.raw, 0o644); err != nil {
			h.Fatal(err)
		}
		if err := os.Rename(f.path+".new", f.path); err != nil {
			h.Fatal(err)
		}
		if got := r.ask(sid, "fake:echo two"); got != "two" {
			h.Errorf("it said %q", got)
		}
		r.end()
		if now := h.file(sid); !bytes.Equal(now.raw, f.raw) {
			h.Error("the new file has what came later")
		}
	}},
	{"its one file is enough on another computer, under the name of its id", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.say(sid, "a remarkable word: sesquipedalian", "fake:run echo a line of output")
		r.end()
		f, other := h.file(sid), newCodexHome(h.T, h.p)
		ms, err := strconv.ParseInt(sid[:8]+sid[9:13], 16, 64)
		if err != nil || sid[14] != '7' {
			h.Fatalf("the id %s holds no time", sid)
		}
		at := time.UnixMilli(ms).UTC()
		path := filepath.Join(other.home(), "sessions", at.Format("2006/01/02"), "rollout-"+at.Format("2006-01-02T15-04-05")+"-"+sid+".jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			h.Fatal(err)
		}
		if err := os.WriteFile(path, f.raw, 0o644); err != nil {
			h.Fatal(err)
		}
		r = other.start()
		r.resume(sid)
		if got := r.ask(sid, "fake:context"); !strings.Contains(got, "sesquipedalian") || !strings.Contains(got, "a line of output") {
			h.Errorf("the model gets %s", got)
		}
		r.end()
		if now := other.file(sid); now.path != path || !bytes.HasPrefix(now.raw, f.raw) || len(now.raw) == len(f.raw) {
			h.Error("the file did not only grow")
		}
	}},
	{"a session brings its mode along", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.must("session/set_mode", map[string]any{"sessionId": sid, "modeId": "agent-full-access"})
		if _, err := r.call("session/set_mode", map[string]any{"sessionId": sid, "modeId": "no-such-mode"}); err == nil {
			h.Error("it took a mode that is none")
		}
		if got := r.ask(sid, "fake:permission", "fake:echo done"); got != "done" || len(r.questions()) != 0 {
			h.Errorf("full access asked %d times and said %q", len(r.questions()), got)
		}
		r.end()
		r = h.start()
		if mode := r.resume(sid); mode != "agent-full-access" {
			h.Errorf("it came back in %s", mode)
		}
	}},
	{"its own answers have no id and are in no file", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.say(sid, "one")
		before := h.file(sid)
		for _, prompt := range []string{"/status", " / STATUS ", "\u00a0/skills"} {
			n := len(r.allUpdates())
			if stop := r.say(sid, prompt); stop != "end_turn" {
				h.Errorf("%q ended with %s", prompt, stop)
			}
			i := slices.IndexFunc(r.allUpdates()[n:], func(u map[string]any) bool { return chunkText(u) != "" })
			if i < 0 || r.allUpdates()[n+i]["messageId"] != nil {
				h.Errorf("%q: %v", prompt, r.allUpdates()[n:])
			}
		}
		if len(h.file(sid).items("AgentMessage")) != len(before.items("AgentMessage")) {
			h.Error("the file has an answer of codex-acp")
		}
	}},
	{"no turn of its own when goals are off", func(h *codexHome) {
		r := h.start(`CODEX_CONFIG={"features":{"goals":false}}`)
		sid := r.new()
		r.say(sid, "one")
		r.say(sid, "/goal count the lemons")
		time.Sleep(1500 * time.Millisecond) // with goals on Codex is at its tenth turn by now
		turns := 0
		for _, l := range h.file(sid).lines {
			if l.Payload["type"] == "task_started" {
				turns++
			}
		}
		if turns != 1 {
			h.Errorf("%d turns after one prompt", turns)
		}
	}},
	{"a connection that breaks is told and tried again", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		if got := r.ask(sid, "fake:retry", "fake:echo after"); got != "after" {
			h.Errorf("it said %q", got)
		}
		i := slices.IndexFunc(r.allUpdates(), func(u map[string]any) bool { return strings.Contains(fmt.Sprint(u["_meta"]), "willRetry:true") })
		if i < 0 || r.allUpdates()[i]["_meta"].(map[string]any)["codex"].(map[string]any)["error"].(map[string]any)["message"] != "Reconnecting... 1/5" {
			h.Errorf("updates %v", r.allUpdates())
		}
	}},
	{"a request that the model refuses ends the reply with an error", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		if got := r.say(sid, "fake:fail 400 no such thing"); got != "-32603" || !r.said(`"message":"Codex turn failed."`) {
			h.Errorf("it ended with %s", got)
		}
		i := slices.IndexFunc(r.allUpdates(), func(u map[string]any) bool { return strings.Contains(chunkText(u), "no such thing") })
		if i < 0 || r.allUpdates()[i]["messageId"] != nil {
			h.Errorf("updates %v", r.allUpdates())
		}
		f := h.file(sid)
		if n := f.find("task_complete"); n < 0 || !strings.Contains(fmt.Sprint(f.lines[n].Payload["error"]), "no such thing") {
			h.Errorf("the end of the reply in the file: %d", n)
		}
	}},
	{"a compaction keeps the lines before it", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		r.say(sid, "a remarkable word: sesquipedalian", "fake:echo understood")
		before := h.file(sid)
		if stop := r.say(sid, "/compact"); stop != "end_turn" {
			h.Errorf("it ended with %s", stop)
		}
		live := map[any]any{}
		for _, u := range r.allUpdates() {
			if u["sessionUpdate"] == "compaction_update" {
				live[u["compactionId"]] = u["status"]
			}
		}
		f := h.file(sid)
		if done := f.items("ContextCompaction"); len(done) != 1 || live[done[0]["id"]] != "completed" || !bytes.HasPrefix(f.raw, before.raw) {
			h.Errorf("compactions %v, live %v", done, live)
		}
		if got := r.ask(sid, "fake:context"); !strings.Contains(got, "sesquipedalian") || strings.Contains(got, `"who":"assistant"`) {
			h.Errorf("the model gets %s", got)
		}
	}},
	{"a picture is whole in the file", func(h *codexHome) {
		r := h.start()
		sid := r.new()
		const dot = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
		if m := r.wait(r.request("session/prompt", map[string]any{"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": "what is this"},
			{"type": "image", "mimeType": "image/png", "data": dot}}})); ended(m) != "end_turn" {
			h.Fatalf("it ended with %s", ended(m))
		}
		parts, _ := h.file(sid).items("UserMessage")[0]["content"].([]any)
		if len(parts) != 2 || parts[1].(map[string]any)["type"] != "image" || parts[1].(map[string]any)["image_url"] != "data:image/png;base64,"+dot {
			h.Errorf("the prompt in the file: %v", parts)
		}
	}},
	{"the program by itself", func(h *codexHome) {
		for _, c := range []struct {
			args   []string
			code   int
			output string
		}{{[]string{"--version"}, 0, "codex-cli " + h.p.version + "\n"}, {[]string{"login", "status"}, 1, "Not logged in\n"},
			{[]string{"sandbox", "--", "/bin/sh", "-c", "echo in it"}, 0, "in it\n"},
			{[]string{"sandbox", "-P", ":read-only", "--", "/bin/sh", "-c", "echo in it"}, 0, "in it\n"}, {[]string{"sandbox", "-P", ":read-only", "--", "/bin/sh", "-c", "exit 1"}, 1, ""}} {
			cmd := exec.Command(h.p.codex, c.args...)
			cmd.Dir, cmd.Env = h.cwd, h.env()
			out, _ := cmd.CombinedOutput()
			if code := cmd.ProcessState.ExitCode(); code != c.code || string(out) != c.output {
				h.Errorf("codex %q: exit %d, %q", c.args, code, out)
			}
		}
	}},
}

// What only the fake has: the faults that a test asks for, and what a model does not do on demand.
func TestFakeCodex(t *testing.T) {
	fake := func(t *testing.T, options string) *codexHome {
		h := newCodexHome(t, codexProgram{version: "0.171.0", argv: []string{bin}, codex: bin})
		if err := os.WriteFile(filepath.Join(h.home(), "fake.json"), []byte(options), 0o600); err != nil {
			t.Fatal(err)
		}
		return h
	}
	t.Run("the older form of a file", func(t *testing.T) {
		h := fake(t, `{"Legacy": true}`)
		r := h.start()
		sid := r.new()
		r.say(sid, "please", "fake:think a thought", "fake:echo hello", "fake:write a.txt x", "fake:run exit 3", `fake:tool Sum {"a": 1}`, "fake:plan first; second", "fake:compact")
		f := h.file(sid)
		var kinds []string
		for i, l := range f.lines {
			if l.Ordinal != nil {
				t.Fatalf("line %d has a number", i)
			}
			kind, _ := l.Payload["type"].(string)
			if item, _ := l.Payload["item"].(map[string]any); item != nil {
				kind = item["type"].(string)
			}
			kinds = append(kinds, kind)
		}
		want := []string{"", "task_started", "message", "", "", "message", "user_message", "agent_reasoning", "reasoning", "agent_message", "message", "custom_tool_call", "patch_apply_end",
			"custom_tool_call_output", "function_call", "function_call_output", "function_call", "mcp_tool_call_end", "function_call_output", "Plan", "", "context_compacted", "token_count", "task_complete"}
		if !slices.Equal(kinds, want) || f.lines[0].Payload["history_mode"] != "legacy" {
			t.Errorf("lines %q", kinds)
		}
		r.end()
		r = h.start()
		r.resume(sid)
		if r.say(sid, "fake:echo more"); h.file(sid).lines[len(f.lines)].Ordinal != nil {
			t.Error("after a resume the file goes on in the newer form")
		}
	})
	t.Run("signed out, and with a key", func(t *testing.T) {
		h := fake(t, "{}")
		if err := os.Remove(filepath.Join(h.home(), "config.toml")); err != nil {
			t.Fatal(err)
		}
		if _, err := h.start().call("session/new", map[string]any{"cwd": h.cwd}); err == nil || err.Code != -32000 {
			t.Errorf("signed out: %+v", err)
		}
		if _, err := h.start("CODEX_API_KEY=sk-proj-made-up-01234").call("session/new", map[string]any{"cwd": h.cwd}); err == nil {
			t.Error("a key alone signs it in")
		}
		r := h.start("CODEX_API_KEY=sk-proj-made-up-01234", `DEFAULT_AUTH_REQUEST={"methodId":"api-key"}`)
		sid := r.new()
		cmd := exec.Command(bin, "login", "status")
		cmd.Env = h.env()
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != "API key configured - sk-proj-***01234\nAuthentication is checked when you send a request.\n" {
			t.Errorf("login status: %q %v", out, err)
		}
		if got := r.say(sid, "fake:fail 401"); got != "-32000" {
			t.Errorf("a key that is refused: %s", got)
		}
		if r.say(sid, "\ufeff/LogOut now"); exists(filepath.Join(h.home(), "auth.json")) {
			t.Error("/logout as a prompt left it signed in")
		}
	})
	t.Run("another version, another mode, no sandbox", func(t *testing.T) {
		h := fake(t, `{"Version": "0.179.0", "Mode": "read-only", "NoSandbox": true}`)
		for _, c := range []struct {
			args []string
			code int
			want string
		}{{[]string{"--version"}, 0, "codex-cli 0.179.0\n"}, {[]string{"sandbox", "-P", ":read-only", "--", "/bin/true"}, 1, "bwrap: No permissions"}, {[]string{"fly"}, 2, "error:"}} {
			cmd := exec.Command(bin, c.args...)
			cmd.Env = h.env()
			if out, _ := cmd.CombinedOutput(); cmd.ProcessState.ExitCode() != c.code || !strings.HasPrefix(string(out), c.want) {
				t.Errorf("codex %q: exit %d, %q", c.args, cmd.ProcessState.ExitCode(), out)
			}
		}
		r := h.start()
		r.answer = option("cancel")
		sid := r.new()
		if stop := r.say(sid, "fake:permission"); stop != "cancelled" || h.file(sid).items("CommandExecution")[0]["status"] != "declined" {
			t.Errorf("a no ended with %s and left %v", stop, h.file(sid).items("CommandExecution"))
		}
	})
	t.Run("tools, a plan, a form, a title, a shorter file", func(t *testing.T) {
		h := fake(t, "{}")
		r := h.start()
		r.answer = func(string) any { return map[string]any{"action": "accept", "content": map[string]any{"pm": "npm"}} }
		sid := r.new()
		if got := r.ask(sid, `fake:tool Sum {"a": 1}`, "fake:plan first; second", `fake:elicit {"type":"object"}`, "fake:title Cart totals", "fake:nonsense"); got !=
			`1. first`+"\n"+`2. secondelicitation: {"action":"accept","content":{"pm":"npm"}}unknown fake command: nonsense` {
			t.Errorf("it said %q", got)
		}
		f := h.file(sid)
		if calls := f.items("McpToolCall"); len(calls) != 1 || calls[0]["tool"] != "Sum" || calls[0]["status"] != "completed" {
			t.Errorf("tools %v", calls)
		}
		if plans := f.items("Plan"); len(plans) != 1 || plans[0]["text"] != "1. first\n2. second" {
			t.Errorf("plans %v", plans)
		}
		if index, _ := os.ReadFile(filepath.Join(h.home(), "session_index.jsonl")); !strings.Contains(string(index), `"thread_name":"Cart totals"`) {
			t.Errorf("names %s", index)
		}
		// six lines are of this turn so far, so the last two of the one before go too
		if r.say(sid, "fake:truncate 8", "fake:echo go on"); len(h.file(sid).lines) != len(f.lines)-2+4 || bytes.HasPrefix(h.file(sid).raw, f.raw) {
			t.Errorf("%d lines after %d", len(h.file(sid).lines), len(f.lines))
		}
	})
	t.Run("a crash and a hang", func(t *testing.T) {
		h := fake(t, "{}")
		r := h.start()
		sid := r.new()
		r.begin(sid, "fake:echo before it", "fake:crash")
		if err := <-r.exited; err == nil || r.cmd.ProcessState.ExitCode() != 1 {
			t.Errorf("a crash: %v", err)
		} else {
			r.exited <- err
		}
		if f := h.file(sid); len(f.items("AgentMessage")) != 1 || f.find("task_complete") >= 0 || f.find("turn_aborted") >= 0 {
			t.Error("the file of a crash lacks the message, or has an end")
		}
		r = h.start()
		r.resume(sid)
		r.begin(sid, "fake:hang")
		h.until("it answers nothing", func() bool {
			select {
			case <-r.request("session/set_mode", map[string]any{"sessionId": sid, "modeId": "read-only"}):
				return false
			case <-time.After(300 * time.Millisecond):
				return true
			}
		})
		r.stdin.Close()
		select {
		case err := <-r.exited:
			r.exited <- err
			t.Fatalf("an agent that hangs ended: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		_ = r.cmd.Process.Signal(syscall.SIGTERM)
		r.exited <- <-r.exited
	})
}
