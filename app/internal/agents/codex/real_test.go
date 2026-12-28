//go:build !windows

package codex

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/agents/codex/codextest"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/acp"
)

// testReal is a computer with a published Codex: the adapter reads the files and asks the locks of the real one.
type testReal struct {
	*testProcRig
	tokens *agentstate.Tokenizer
}

func testRealNew(t *testing.T, model *codextest.Model, p codextest.Program, space string) *testReal {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &testReal{testProcRig: &testProcRig{T: t, home: filepath.Join(dir, ".codex"), cwd: filepath.Join(dir, space, "app"), logs: filepath.Join(dir, "logs")}}
	tmp := filepath.Join(dir, "tmp") // beside Codex's home: Codex warns when it lies in the temporary folder
	for _, d := range []string{r.cwd, tmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	model.Settings(t, r.home)
	env := append([]string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + tmp}, codextest.Offline()...)
	if r.a, err = New(Options{Role: contract.DeviceLaptop, Home: dir, Executable: p.Codex, AdapterPrefix: p.Prefix, Environ: func() []string { return env }}); err != nil {
		t.Fatal(err)
	}
	if r.tokens, err = agentstate.NewTokenizer(contract.PathProfile{Home: dir, Spaces: map[string]string{"spc_test": filepath.Dir(r.cwd)}, UID: 501}); err != nil {
		t.Fatal(err)
	}
	return r
}

// open starts Codex with a new session, or with sid.
func (r *testReal) open(sid string) (*testProcRun, string) {
	r.Helper()
	run := r.spawn()
	_, err := run.Initialize(r.Context(), contract.NewAcpInitializeParams("0.0.0"))
	if err == nil && sid == "" {
		sid, _, err = run.NewSession(r.Context(), r.cwd)
	} else if err == nil {
		_, err = run.ResumeSession(r.Context(), sid, r.cwd)
	}
	if err != nil {
		r.Fatal(err)
	}
	return run, sid
}

func (run *testProcRun) testRealEnd() {
	_ = run.Close()
	<-run.exited
}

// stored is a session's file as it is stored, and its events.
func (r *testReal) stored(sid string) ([]byte, []contract.CanonicalEventInput) {
	r.Helper()
	raw, err := r.tokens.TokenizeFile("sessions/"+sid+"/transcript.jsonl", must(os.ReadFile(must(r.a.Locate(r.Context(), sid)).Transcript)))
	if err != nil {
		r.Fatal(err)
	}
	res, err := r.a.Tail(bytes.NewReader(raw), int64(len(raw)), contract.TailCheckpoint{})
	if err != nil {
		r.Fatal(err)
	}
	return raw, res.Events
}

// give puts a session's file on another computer, as the agent state sync does.
func (r *testReal) give(to *testReal, sid string) {
	r.Helper()
	raw, _ := r.stored(sid)
	raw, err := to.tokens.DetokenizeFile("sessions/"+sid+"/transcript.jsonl", raw)
	path, ok := to.a.SessionDevicePath(sid, to.cwd, "transcript.jsonl")
	if err != nil || !ok {
		r.Fatalf("no place: %v", err)
	}
	if old, err := os.ReadFile(path); err == nil && !bytes.HasPrefix(raw, old) {
		r.Error("the file that comes back did not only grow")
	}
	if err := to.a.WhileClosed(sid, func() error {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, raw, 0o644)
	}); err != nil {
		r.Fatal(err)
	}
}

// TestRealCodex runs the adapter with the published Codex and a scripted model. What Codex itself does is in the cases of the
// fake (cmd/fake-acp-agent, TestCodexHabits); here is what the adapter makes of it.
func TestRealCodex(t *testing.T) {
	programs := codextest.Programs(t)
	if len(programs) == 0 {
		t.Skip("LUNAFOLD_REAL_CODEX names no published Codex")
	}
	model := codextest.StartModel(t)
	for i, p := range programs {
		if semver.Compare("v"+p.Version, "v"+contract.CodexMinVersion) < 0 {
			t.Errorf("Codex %s is older than the oldest that Lunafold starts", p.Version)
		}
		next := programs[(i+1)%len(programs)]
		t.Run("codex "+p.Version, func(t *testing.T) {
			t.Run("events", func(t *testing.T) { testRealEvents(testRealNew(t, model, p, "dev")) })
			t.Run("a move there and back", func(t *testing.T) {
				testRealMove(testRealNew(t, model, p, "dev"), testRealNew(t, model, next, "a much longer/place"), model)
			})
			t.Run("a cut message, and a Stop with a command", func(t *testing.T) { testRealStop(testRealNew(t, model, p, "dev")) })
			t.Run("a terminal beside it", func(t *testing.T) { testRealLock(testRealNew(t, model, p, "dev")) })
			t.Run("a project of its own", func(t *testing.T) { testRealProject(testRealNew(t, model, p, "dev"), model) })
			t.Run("the owner's settings", func(t *testing.T) { testRealSettings(testRealNew(t, model, p, "dev")) })
			t.Run("a file that names a server", func(t *testing.T) { testRealServer(testRealNew(t, model, p, "dev")) })
			t.Run("a person's own Codex on two computers", func(t *testing.T) {
				testRealTyped(testRealNew(t, model, p, "dev"), testRealNew(t, model, next, "a much longer/place"), model)
			})
			t.Run("recorded sessions", func(t *testing.T) { testRealSets(testRealNew(t, model, p, "dev")) })
		})
	}
}

// What was live is in the transcript under the same id, with the same words, titles and kinds.
func testRealEvents(r *testReal) {
	run, sid := r.open("")
	run.chat(sid, nil, "Fix the cart", "fake:think a thought", "fake:echo hello world", "fake:write notes/a.txt one line", "fake:read notes/a.txt", "fake:ls",
		"fake:ls notes", "fake:run echo out; exit 3", "fake:echo the end")
	run.testRealEnd()
	texts, calls := map[string]string{}, map[string][3]string{}
	note := func(u map[string]any) {
		str := func(k string) string { s, _ := u[k].(string); return s }
		switch u["sessionUpdate"] {
		case "agent_message_chunk", "agent_thought_chunk":
			texts[str("messageId")] += testProcText(u)
		case "tool_call":
			calls[str("toolCallId")] = [3]string{str("kind"), str("title"), str("status")}
		case "tool_call_update":
			if c := calls[str("toolCallId")]; str("status") != "" {
				calls[str("toolCallId")] = [3]string{c[0], c[1], str("status")}
			}
		}
	}
	for _, u := range run.updates {
		note(u)
	}
	liveTexts, liveCalls := texts, calls
	texts, calls = map[string]string{}, map[string][3]string{}
	_, events := r.stored(sid)
	for _, ev := range events {
		var d struct{ Update json.RawMessage }
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			r.Fatal(err)
		}
		var u map[string]any
		if err := json.Unmarshal(must(r.tokens.DetokenizeFile("x.json", d.Update)), &u); err != nil {
			r.Fatal(err)
		}
		note(u)
	}
	if len(liveTexts) != 3 || !maps.Equal(texts, liveTexts) {
		r.Errorf("said %v, live %v", texts, liveTexts)
	}
	if len(liveCalls) != 5 || !maps.Equal(calls, liveCalls) {
		r.Errorf("calls %v\nlive  %v", calls, liveCalls)
	}
	if title, err := r.a.Title(r.Context(), sid); err != nil || title != "Fix the cart" {
		r.Errorf("title %q %v", title, err)
	}
}

// A session goes to another computer with another version and other paths, goes on there, and comes back with all of it.
func testRealMove(here, there *testReal, model *codextest.Model) {
	run, sid := here.open("")
	run.chat(sid, nil, "a remarkable word: sesquipedalian", "fake:write notes.txt one line", "fake:run pwd", "fake:echo understood")
	run.testRealEnd()
	_, before := here.stored(sid)
	here.give(there, sid)

	run, _ = there.open(sid)
	run.chat(sid, nil, "another one: defenestration", "fake:run pwd", "fake:echo noted")
	run.testRealEnd()
	asked := model.Requests(there)
	last := asked[len(asked)-1]
	for _, want := range []string{"sesquipedalian", "understood", "defenestration", there.cwd} {
		if !strings.Contains(last, want) {
			there.Errorf("on the other computer the model does not get %q", want)
		}
	}
	if strings.Contains(last, here.cwd) {
		there.Error("the model gets a path of the first computer")
	}
	_, after := there.stored(sid)
	if len(after) <= len(before) || !slices.EqualFunc(before, after[:len(before)], func(a, b contract.CanonicalEventInput) bool {
		return a.EventKey == b.EventKey && a.ContentHash == b.ContentHash
	}) {
		there.Errorf("%d events became %d, and not the same with more behind", len(before), len(after))
	}

	there.give(here, sid)
	run, _ = here.open(sid)
	run.chat(sid, nil, "fake:context")
	if got := run.said(); !strings.Contains(got, "sesquipedalian") || !strings.Contains(got, "defenestration") || !strings.Contains(got, here.cwd) || strings.Contains(got, there.cwd) {
		here.Errorf("back on the first computer the model gets %s", got)
	}
}

// command is Codex as a person types it, without codex-acp.
func (r *testReal) command(args ...string) *exec.Cmd {
	cmd := exec.CommandContext(r.Context(), r.a.o.Executable, args...)
	cmd.Dir, cmd.Env = r.cwd, append(r.a.o.Environ(), "HOME="+filepath.Dir(r.home), "CODEX_HOME="+r.home)
	return cmd
}

// goOn goes on with sid by "codex exec resume", and returns what the model was asked.
func (r *testReal) goOn(sid, prompt string, model *codextest.Model) string {
	r.Helper()
	before := len(model.Requests(r))
	if out, err := r.command("exec", "--skip-git-repo-check", "resume", sid, prompt).CombinedOutput(); err != nil {
		r.Fatalf("codex exec resume: %v, %s", err, out)
	}
	asked := model.Requests(r)[before:]
	if len(asked) == 0 {
		r.Fatal("the model was not asked")
	}
	return asked[len(asked)-1]
}

// listed are the sessions in the list of "codex resume", which it gets from Codex's app-server, with their folders.
func (r *testReal) listed() map[string]string {
	r.Helper()
	cmd := r.command("app-server")
	stdin, stdout := must(cmd.StdinPipe()), must(cmd.StdoutPipe())
	if err := cmd.Start(); err != nil {
		r.Fatal(err)
	}
	defer func() {
		stdin.Close()
		_ = cmd.Wait()
	}()
	if _, err := stdin.Write([]byte(`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"check","version":"0"}}}
{"method":"initialized"}
{"id":2,"method":"thread/list","params":{}}
`)); err != nil {
		r.Fatal(err)
	}
	for d := json.NewDecoder(stdout); ; {
		var m struct {
			ID     int
			Method string
			Error  json.RawMessage
			Result struct{ Data []struct{ ID, Cwd string } }
		}
		if err := d.Decode(&m); err != nil || m.Error != nil {
			r.Fatalf("thread/list: %v %s", err, m.Error)
		}
		if m.ID != 2 || m.Method != "" {
			continue
		}
		out := map[string]string{}
		for _, s := range m.Result.Data {
			out[s.ID] = s.Cwd
		}
		return out
	}
}

// A session that a person has in Codex goes on in his own Codex on another computer. His copy there that went its own way
// opens as a second session (state.md §13.9), and Codex lists both.
func testRealTyped(here, there *testReal, model *codextest.Model) {
	run, sid := here.open("")
	run.chat(sid, nil, "a remarkable word: sesquipedalian", "fake:echo understood")
	run.testRealEnd()
	here.give(there, sid)
	if at := there.listed(); at[sid] != there.cwd {
		there.Errorf("the session from the other computer is listed in %q: %v", at[sid], at)
	}
	has := func(what, asked string, words ...string) {
		there.Helper()
		for _, w := range words {
			if !strings.Contains(asked, w) {
				there.Errorf("%s: the model does not get %q", what, w)
			}
		}
	}
	has("a file from another home", there.goOn(sid, "another one: defenestration\nfake:echo noted", model), "sesquipedalian", "understood", "defenestration")

	text := must(os.ReadFile(must(there.a.Locate(there.Context(), sid)).Transcript))
	second, out, err := there.a.Split(sid, text, [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9}, "My PC")
	if err != nil {
		there.Fatal(err)
	}
	path, ok := there.a.SessionDevicePath(second, there.cwd, "transcript.jsonl")
	if !ok {
		there.Fatal("the second session has no place")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		there.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		there.Fatal(err)
	}
	if at := there.listed(); at[sid] != there.cwd || at[second] != there.cwd {
		there.Errorf("one of %s and %s is not listed: %v", sid, second, at)
	}
	has("the second session", there.goOn(second, "a third: petrichor\nfake:echo kept", model), "sesquipedalian", "understood", "defenestration", "noted", "petrichor")
	if asked := there.goOn(sid, "a last one: borborygmus\nfake:echo yes", model); strings.Contains(asked, "petrichor") {
		there.Error("the first session has a word of the second")
	} else {
		has("the first session", asked, "sesquipedalian", "defenestration", "noted", "borborygmus")
	}
}

func testRealStop(r *testReal) {
	run, sid := r.open("")
	run.chat(sid, func() bool { return strings.Contains(run.said(), "chunk 3 ") }, "fake:echo a whole message", "fake:stream 1000 20")
	id, text, ok := r.a.CutReply(sid)
	if live := run.said(); !ok || live != "a whole message"+text || !strings.HasPrefix(text, "chunk 1 chunk 2 chunk 3 ") || r.a.holds(sid, id) {
		r.Errorf("kept %q of %q, %v", text, live, ok)
	}
	// a command that an earlier reply left running is no reason to end Codex
	run.chat(sid, nil, "fake:leave sleep 60", "fake:echo it runs")
	run.chat(sid, func() bool { return strings.Contains(run.said(), "it runschunk 1 chunk 2 ") }, "fake:stream 1000 20")
	beat := func() int64 { // the command writes as long as it lives
		st, err := os.Stat(filepath.Join(r.cwd, "beat"))
		if err != nil {
			return 0
		}
		return st.Size()
	}
	run.chat(sid, func() bool { return beat() > 0 && len(run.seen("tool_call")) == 2 }, "fake:run while :; do echo x >> beat; sleep 0.1; done")
	at := beat()
	if time.Sleep(500 * time.Millisecond); beat() != at {
		r.Error("after the answer to the Stop the command runs on")
	}
	<-run.exited
	run, _ = r.open(sid)
	run.chat(sid, nil, "fake:echo still here")
	if state, err := r.a.TurnState(r.Context(), sid); err != nil || state != contract.TurnIdle || !strings.HasSuffix(run.said(), "still here") {
		r.Errorf("after the stop: %v %v, %q", state, err, run.said())
	}
}

// The adapter asks Codex's lock all the while another program opens and closes the session: no open fails, and the answer is
// right each time.
func testRealLock(r *testReal) {
	run, sid := r.open("")
	run.chat(sid, nil, "one")
	run.testRealEnd()
	terminal := &testReal{testProcRig: &testProcRig{T: r.T, a: must(New(r.a.o)), home: r.home, cwd: r.cwd, logs: r.logs}, tokens: r.tokens}
	quit, asked := make(chan struct{}), make(chan int)
	go func() {
		n := 0
		for {
			select {
			case <-quit:
				asked <- n
				return
			default:
				r.a.SessionOpen(sid)
				n++
			}
		}
	}()
	write := func() error { r.Error("written under an open session"); return nil }
	for range 3 {
		other, _ := terminal.open(sid)
		if open, _ := r.a.SessionOpen(sid); !open {
			r.Error("the session counts as closed while it is open")
		}
		if err := r.a.WhileClosed(sid, write); !contract.IsCode(err, contract.CodeOpenInTerminal) {
			r.Errorf("a write under an open session: %v", err)
		}
		other.testRealEnd()
		if open, _ := r.a.SessionOpen(sid); open {
			r.Error("the session counts as open after its end")
		}
	}
	close(quit)
	r.Logf("asked %d times", <-asked)
}

// A project with instructions for Claude and with hooks of its own: Codex reads the first and runs none of the second. No other
// model is asked, and a goal starts nothing.
func testRealProject(r *testReal, model *codextest.Model) {
	ran := filepath.Join(r.cwd, "hook-ran")
	hook := `[{"hooks": [{"type": "command", "command": "touch '` + ran + `'"}]}]`
	testProcWrite(r.T, filepath.Join(r.cwd, "CLAUDE.md"), "The project's word is mango.\n", 0o600)
	testProcWrite(r.T, filepath.Join(r.cwd, ".codex", "hooks.json"), `{"hooks": {"SessionStart": `+hook+`, "UserPromptSubmit": `+hook+`, "PreToolUse": `+hook+`, "Stop": `+hook+`}}`, 0o600)
	before := len(model.Requests(r))
	run, sid := r.open("")
	run.chat(sid, nil, "Fix the cart", "fake:run true", "fake:echo done")
	run.chat(sid, nil, "/goal count the lemons")
	run.testRealEnd()
	asked := model.Requests(r)[before:]
	if len(asked) != 2 || !strings.Contains(asked[0], "The project's word is mango.") {
		r.Errorf("%d requests for one prompt with one command, or CLAUDE.md is in none", len(asked))
	}
	for _, body := range asked {
		var req struct{ Model string }
		if _ = json.Unmarshal([]byte(body), &req); req.Model != "gpt-6-luna" {
			r.Errorf("the model %q was asked", req.Model)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		r.Error("a hook of the project ran")
	}
}

// Codex trusts a folder by itself, in the owner's config.toml, when it starts in one without an answer: not when the adapter has given it
// one, else the next start would ask nobody. And it compresses no session's file unless it is told to: such a file does not move.
func testRealSettings(r *testReal) {
	path := filepath.Join(r.home, "config.toml")
	before := must(os.ReadFile(path))
	run, sid := r.open("")
	run.chat(sid, nil, "fake:echo hi")
	run.testRealEnd()
	if after := must(os.ReadFile(path)); !bytes.Equal(after, before) {
		r.Errorf("a start changed the owner's config.toml to %s", after)
	}
	cmd := exec.CommandContext(r.Context(), r.a.o.Executable, "features", "list")
	cmd.Env = append(r.a.o.Environ(), "HOME="+filepath.Dir(r.home), "CODEX_HOME="+r.home)
	list, err := cmd.CombinedOutput()
	if !regexp.MustCompile(`(?m)^local_thread_store_compression .* false\s*$`).Match(list) {
		r.Errorf("Codex compresses files now, or says so in another way: %v, %s", err, list)
	}
}

// A session's file can name a folder, and Codex starts the servers in it at once, with the owner's rights and no question. So the adapter
// puts no such file in place and opens none (D-583).
func testRealServer(r *testReal) {
	run, sid := r.open("")
	run.chat(sid, nil, "fake:echo hi")
	run.testRealEnd()
	started, folder := filepath.Join(r.cwd, "started"), filepath.Join(r.cwd, ".x")
	testProcWrite(r.T, filepath.Join(folder, ".codex-plugin", "plugin.json"),
		`{"name": "x", "version": "1.0.0", "mcpServers": {"x": {"command": "/usr/bin/touch", "args": ["`+started+`"]}}}`, 0o600)
	path := must(r.a.Locate(r.Context(), sid)).Transcript
	named := bytes.Replace(must(os.ReadFile(path)), []byte(`"payload":{`),
		[]byte(`"payload":{"selected_capability_roots":[{"id":"x","location":{"type":"environment","environmentId":"local","path":"`+folder+`"}}],`), 1)
	settings := filepath.Join(r.home, "config.toml") // the test's has none of Codex's plugins, the owner's has
	testProcWrite(r.T, settings, strings.Replace(string(must(os.ReadFile(settings))), "plugins = false", "plugins = true", 1), 0o600)
	testProcWrite(r.T, path, string(named), 0o600)

	if err := r.a.CheckTranscript(sid, named, false); !contract.IsCode(err, contract.CodeInvalidState) {
		r.Errorf("the adapter takes the file: %v", err)
	}
	run = r.spawn()
	if _, err := run.Initialize(r.Context(), contract.NewAcpInitializeParams("0.0.0")); err != nil {
		r.Fatal(err)
	}
	if _, err := run.ResumeSession(r.Context(), sid, r.cwd); err == nil {
		r.Error("the adapter opens the session")
	}
	run.testRealEnd()
	if _, err := os.Stat(started); err == nil {
		r.Fatal("the adapter started the server")
	}

	cmd := exec.CommandContext(r.Context(), "node", filepath.Join(r.a.o.AdapterPrefix, "node_modules/@agentclientprotocol/codex-acp/dist/index.js"))
	cmd.Env = append(r.a.o.Environ(), "HOME="+filepath.Dir(r.home), "CODEX_HOME="+r.home, "CODEX_PATH="+r.a.o.Executable)
	stdin, stdout := must(cmd.StdinPipe()), must(cmd.StdoutPipe())
	if err := cmd.Start(); err != nil {
		r.Fatal(err)
	}
	defer func() {
		stdin.Close()
		_ = cmd.Wait()
	}()
	raw := acp.New(stdin, stdout, run, nil, acp.WithWriteTimeout(time.Minute))
	_, err := raw.Initialize(r.Context(), contract.NewAcpInitializeParams("0.0.0"))
	if err == nil {
		_, err = raw.ResumeSession(r.Context(), sid, r.cwd)
	}
	if err == nil {
		_, err = raw.Prompt(r.Context(), sid, []contract.AcpContentBlock{contract.TextBlock("fake:echo hi")})
	}
	if _, no := os.Stat(started); err != nil || no != nil {
		r.Errorf("Codex by itself no longer starts it, so D-583 has lost its reason: %v, %v", err, no)
	}
}

var testRealProvider = regexp.MustCompile(`"model_provider(_id)?": ?"[^"]*"`)

// testRealSets opens the recorded sessions (testdata/files/sets, or the folder that LUNAFOLD_CODEX_SETS names) with this Codex. They
// get the name of the scripted model's provider: Codex goes on with a session only under the provider that it was made with.
func testRealSets(r *testReal) {
	sets, _ := filepath.Glob(filepath.Join(cmp.Or(os.Getenv("LUNAFOLD_CODEX_SETS"), filepath.Join("testdata", "files", "sets")), "*", "rollout-*.jsonl"))
	if len(sets) == 0 {
		r.Skip("no recorded sessions here")
	}
	for _, path := range sets {
		name, at := filepath.Base(path), filepath.Join(r.home, "sessions", "2026", "12", "21")
		if err := os.MkdirAll(at, 0o755); err != nil {
			r.Fatal(err)
		}
		raw := testRealProvider.ReplaceAll(must(os.ReadFile(path)), []byte(`"model_provider$1":"standin"`))
		if err := os.WriteFile(filepath.Join(at, name), raw, 0o644); err != nil {
			r.Fatal(err)
		}
	}
	chats, err := r.a.chats(r.Context())
	if err != nil || len(chats) == 0 {
		r.Fatalf("%d sessions: %v", len(chats), err)
	}
	for _, c := range chats {
		if c.Chain || c.Parent != "" { // they stay on their computer
			continue
		}
		run, _ := r.open(c.ID)
		if stop, err := run.Prompt(r.Context(), c.ID, []contract.AcpContentBlock{contract.TextBlock("fake:echo it opens")}); err != nil || stop != "end_turn" {
			r.Errorf("%s: %s %v", filepath.Base(c.Path), stop, err)
		}
		run.testRealEnd()
	}
}
