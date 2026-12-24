//go:build !windows

package codex

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func (r *testProcRig) mustReceive(want ...string) {
	r.Helper()
	if got := r.received(); !slices.Equal(got, want) {
		r.Fatalf("codex-acp got %q, want %q", got, want)
	}
}

func testProcCode(err error) int {
	var e *contract.ACPError
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

// agents.md §8.3, "session/resume": without a file Codex is not asked, and its own words for an unknown session get the code
// that the runner looks for. One that another program has open is something else.
func TestProcResumeErrors(t *testing.T) {
	r := testProcNew(t)
	run := r.spawn()
	if _, err := run.ResumeSession(t.Context(), testProcSid, r.cwd); testProcCode(err) != contract.ACPResourceNotFound {
		t.Fatalf("without a file: %v", err)
	}
	r.mustReceive()
	if ran, err := r.write(); !ran || err != nil { // the runner pulls the file now, and tries again in this process
		t.Fatalf("the file cannot be written: %v", err)
	}
	chain := "c" + testProcSid[1:]
	testProcAppend(testProcFile(r.home, chain), `{}`)
	if _, err := run.ResumeSession(t.Context(), chain, r.cwd); err == nil || testProcCode(err) == contract.ACPResourceNotFound || !strings.Contains(err.Error(), "more than one file") {
		t.Fatalf("an edited session: %v", err)
	}
	r.mustReceive()

	for fault, want := range map[string]int{"no-rollout": contract.ACPResourceNotFound, "no-thread": contract.ACPResourceNotFound, "": -32600} {
		r := testProcNew(t, fault)
		testProcAppend(testProcFile(r.home, testProcSid), `{}`)
		if fault == "" {
			if _, _, out := r.start("holder"); !out.Scan() {
				t.Fatal("no holder")
			}
		}
		if _, err := r.spawn().ResumeSession(t.Context(), testProcSid, r.cwd); testProcCode(err) != want {
			t.Errorf("%q: %v, want %d", fault, err, want)
		}
		r.mustReceive("session/resume")
		if open := r.open(); open != (fault == "") {
			t.Errorf("%q: open %v", fault, open)
		}
	}
}

// After a resume the mode that codex-acp reports is set, before the runner hears of the resume. The session gets its name
// where this device has none.
func TestProcResume(t *testing.T) {
	for name, want := range map[string][]string{
		"":      {"session/resume", "session/set_title the first line", "session/set_mode workspace-write", "session/prompt"},
		"Lemon": {"session/resume", "session/set_mode workspace-write", "session/prompt"},
	} {
		r := testProcNew(t)
		r.a.disk = testProcDisk{home: r.home, name: name}
		testProcAppend(testProcFile(r.home, testProcSid), `{}`)
		run := r.spawn()
		res, err := run.ResumeSession(t.Context(), testProcSid, r.cwd)
		if err != nil || !strings.Contains(string(res), `"currentModeId":"workspace-write"`) {
			t.Fatalf("%s %v", res, err)
		}
		run.mustAsk("end_turn", "say hello")
		r.mustReceive(want...)
	}
	r := testProcNew(t, "no-mode")
	testProcAppend(testProcFile(r.home, testProcSid), `{}`)
	if _, err := r.spawn().ResumeSession(t.Context(), testProcSid, r.cwd); testProcCode(err) != -32602 {
		t.Fatalf("a session whose mode cannot be set was resumed: %v", err)
	}
}

// A new session gets its title before its first prompt, once, from the owner's own words. A command gives none.
func TestProcTitle(t *testing.T) {
	r := testProcNew(t)
	run := r.begin()
	run.mustAsk("end_turn", "/status")
	handover, _ := json.Marshal(map[string]any{"type": "text", "text": "This is what was said before.", "annotations": map[string]any{"audience": []string{"assistant"}}})
	for _, text := range []string{"\n  say hello \nsay again", "say more"} {
		if _, err := run.Prompt(t.Context(), testProcSid, []contract.AcpContentBlock{handover, contract.TextBlock(text)}); err != nil {
			t.Fatal(err)
		}
	}
	r.mustReceive("session/new", "session/set_title New session", "session/prompt", "session/set_title say hello", "session/prompt", "session/prompt")

	r = testProcNew(t)
	run = r.begin()
	run.mustAsk("end_turn", "/rename lemon")
	run.mustAsk("end_turn", "say hello")
	r.mustReceive("session/new", "session/set_title New session", "session/prompt", "session/prompt") // the owner gave it a name
}

// /goal and /logout never reach Codex. The answer is one line of the adapter's, which is kept like codex-acp's own.
func TestProcRefusedCommands(t *testing.T) {
	r := testProcNew(t)
	run := r.begin()
	for _, text := range []string{"/logout", " /LOGOUT ", "/ logout", "\uFEFF\u00a0/\u00a0logout now", "/goal", "/Goal\nwin",
		"/review", "/Review look at main.go", "/review-branch main", "/review-commit 1a2b3c"} {
		before := len(run.seen("agent_message_chunk"))
		run.mustAsk("end_turn", text)
		said := run.seen("agent_message_chunk")[before:]
		if len(said) != 1 || said[0]["messageId"] == nil || strings.Contains(testProcText(said[0]), "\n") {
			t.Fatalf("%q: %v", text, said)
		}
		id, kept, ok := r.a.CutReply(testProcSid)
		if !ok || id != said[0]["messageId"] || kept != testProcText(said[0]) {
			t.Fatalf("%q: kept %q %q %v", text, id, kept, ok)
		}
	}
	r.mustReceive("session/new", "session/set_title New session")
	run.mustAsk("end_turn", "/logouts")
	if _, err := run.Prompt(t.Context(), testProcSid, []contract.AcpContentBlock{contract.TextBlock("look"), contract.TextBlock("/logout")}); err != nil {
		t.Fatal(err)
	}
	r.mustReceive("session/new", "session/set_title New session", "session/set_title /logouts", "session/prompt", "session/prompt")

	run.mustAsk("end_turn", `send {"sessionUpdate":"available_commands_update","availableCommands":[{"name":"goal"},{"name":"status","description":"x"},{"name":"logout"},{"name":"review-branch"}]}`)
	raw, _ := json.Marshal(run.seen("available_commands_update"))
	if want := `[{"availableCommands":[{"description":"x","name":"status"}],"sessionUpdate":"available_commands_update"}]`; string(raw) != want {
		t.Fatalf("offered %s, want %s", raw, want)
	}
}

// The output of a running command is the text of its call: its end, not faster than live text goes to the phone. A terminal
// that nobody can look into is no content.
func TestProcOutput(t *testing.T) {
	r := testProcNew(t)
	run := r.begin()
	start := time.Now()
	run.mustAsk("end_turn", "print 3000", "run", "print 2")
	took := time.Since(start)
	calls, updates := run.seen("tool_call"), run.seen("tool_call_update")
	if content, _ := calls[1]["content"].([]any); len(content) != 0 {
		t.Fatalf("the terminal is still there: %v", calls[1])
	}
	if most := 6 + 2*int(took/(contract.EphemeralFlushIntervalMs*time.Millisecond)); len(updates) > most {
		t.Fatalf("%d updates in %v", len(updates), took)
	}
	var ends []string
	for _, u := range updates {
		if meta, _ := u["_meta"].(map[string]any); meta["terminal_output_delta"] != nil {
			t.Fatalf("a piece in codex-acp's form came through: %v", u)
		}
		list, _ := u["content"].([]any)
		if len(list) != 1 {
			t.Fatalf("content %v", u)
		}
		text := testProcText(list[0].(map[string]any))
		if len(text) > contract.LiveOutputMaxBytes || strings.ContainsRune(text, '\uFFFD') || !strings.HasSuffix(text, "\n") {
			t.Fatalf("%d bytes: %q", len(text), text)
		}
		if u["status"] == "completed" {
			ends = append(ends, text[strings.LastIndex(text[:len(text)-1], "\n")+1:])
			if u["_meta"] == nil {
				t.Fatalf("its exit is gone: %v", u)
			}
		}
	}
	if !slices.Equal(ends, []string{"line ü 2999\n", "line ü 1\n"}) {
		t.Fatalf("the ends %q", ends)
	}
}

// Of codex-acp's own state only a title goes on. An error that Codex tries again after is a notice.
func TestProcState(t *testing.T) {
	r := testProcNew(t)
	run := r.begin()
	run.mustAsk("end_turn",
		`send {"sessionUpdate":"session_info_update","_meta":{"codex":{"threadStatus":{"type":"active"}}}}`,
		`send {"sessionUpdate":"session_info_update","title":null}`,
		`send {"sessionUpdate":"session_info_update","_meta":{"codex":{"error":{"message":"Reconnecting... 1/5","willRetry":true,"turnId":"t"}}}}`,
		`send {"sessionUpdate":"session_info_update","_meta":{"codex":{"error":{"message":"of an older turn","willRetry":false}}}}`,
		`send {"sessionUpdate":"usage_update","used":5,"size":10}`)
	if infos := run.seen("session_info_update"); len(infos) != 1 || infos[0]["title"] == nil {
		t.Fatalf("%v", infos)
	}
	raw, _ := json.Marshal(append(run.seen("notice"), run.seen("usage_update")...))
	if want := `[{"sessionUpdate":"notice","severity":"warning","title":"Reconnecting... 1/5"},{"sessionUpdate":"usage_update","size":10,"used":5}]`; string(raw) != want {
		t.Fatalf("%s, want %s", raw, want)
	}
}

// Texts without an id get one, and what comes one after the other is one message.
func TestProcMessageIDs(t *testing.T) {
	r := testProcNew(t)
	run := r.begin()
	run.mustAsk("end_turn", "/status")
	run.mustAsk("end_turn", "say one two")
	run.mustAsk("end_turn", "/status")
	var ids []string
	for _, u := range run.seen("agent_message_chunk") {
		id, _ := u["messageId"].(string)
		ids = append(ids, id)
	}
	if len(ids) != 6 || ids[0] == "" || ids[0] != ids[1] || !strings.HasPrefix(ids[2], "msg_") || ids[4] != ids[5] || ids[4] == ids[0] {
		t.Fatalf("%q", ids)
	}
}

// A stop with a running command ends Codex and the command before the runner hears "cancelled". The next prompt then finds
// no agent that is ending, and a new one can go on at once.
func TestProcStopEndsACommand(t *testing.T) {
	for _, fault := range []string{"", "leaves-command"} {
		r := testProcNew(t, fault)
		r.a.exitWait = 2 * time.Second
		run := r.begin()
		run.askAndStop(func() bool { all, _ := r.commands(); return len(all) == 1 }, "say hello", "run", "wait")
		if _, alive := r.commands(); len(alive) != 0 {
			t.Fatalf("%q: the command runs on", fault)
		}
		if f := testProcOpen(r.home, testProcSid); f == nil {
			t.Fatalf("%q: the session's lock is not free", fault)
		} else {
			testProcLeave(r.home, testProcSid, f)
		}
		select {
		case <-run.exited:
		case <-time.After(10 * time.Second):
			t.Fatalf("%q: Wait did not return", fault)
		}
		run = r.spawn()
		if _, err := run.ResumeSession(t.Context(), testProcSid, r.cwd); err != nil {
			t.Fatal(err)
		}
		run.mustAsk("end_turn", "say again")
	}
}

// The command ends at once, and not only with Codex, which takes its time.
func TestProcStopIsNow(t *testing.T) {
	r := testProcNew(t, "ends-slowly")
	run := r.begin()
	ended := make(chan string, 1)
	go func() {
		stop, _ := run.ask("run", "wait")
		ended <- stop
	}()
	r.eventually("the command", func() bool { _, alive := r.commands(); return len(alive) == 1 })
	if err := run.Cancel(testProcSid); err != nil {
		t.Fatal(err)
	}
	r.eventually("the command's end", func() bool { _, alive := r.commands(); return len(alive) == 0 })
	file := func() string { raw, _ := os.ReadFile(testProcFile(r.home, testProcSid)); return string(raw) }
	if strings.Contains(file(), `{"ending":true}`) {
		t.Fatal("the command ran on until Codex ended it")
	}
	if stop := <-ended; stop != "cancelled" {
		t.Fatalf("%q", stop)
	}
	if !strings.HasSuffix(file(), "{\"last\":true}\n") {
		t.Fatalf("Codex did not write its last line before the answer came: %q", file())
	}
}

// A stop without one leaves Codex running for the next prompt, also when a command had run and ended.
func TestProcStopKeepsCodex(t *testing.T) {
	r := testProcNew(t)
	run := r.begin()
	run.askAndStop(func() bool { return run.said() != "" }, "ran", "say hello", "wait")
	run.mustAsk("end_turn", "say again")
	select {
	case <-run.exited:
		t.Fatal("codex-acp ended")
	default:
	}
}

// Signal and Kill reach all that Codex started, also what it starts at that moment.
func TestProcSignals(t *testing.T) {
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		r := testProcNew(t, "breeds")
		run := r.begin()
		go func() { _, _ = run.ask("run", "wait") }()
		r.eventually("some commands", func() bool { all, _ := r.commands(); return len(all) > 20 })
		if err := run.Signal(s); err != nil {
			t.Fatal(err)
		}
		<-run.exited
		if all, alive := r.commands(); len(alive) != 0 {
			t.Fatalf("%v: %d of %d run on", s, len(alive), len(all))
		}
		if err := run.Signal(s); err != nil {
			t.Fatalf("after the end: %v", err)
		}
	}
}

// When codex-acp dies alone, Wait returns after Codex has written its last line and let go of the session.
func TestProcWaitsForCodex(t *testing.T) {
	r := testProcNew(t)
	run := r.begin()
	if _, err := run.ask("begin half", "run", "die"); !contract.IsCode(err, contract.CodeAgentCrashed) {
		t.Fatalf("%v", err)
	}
	<-run.exited
	if raw, _ := os.ReadFile(testProcFile(r.home, testProcSid)); !strings.HasSuffix(string(raw), "{\"last\":true}\n") {
		t.Fatalf("the file ends with %q", raw)
	}
	if ran, err := r.write(); !ran || err != nil {
		t.Fatalf("%v %v", ran, err)
	}
	if _, alive := r.commands(); len(alive) != 0 {
		t.Fatal("a command runs on")
	}
}

// Messages have no size limit, and one that nothing is changed in goes on byte for byte.
func TestProcLongMessages(t *testing.T) {
	r := testProcNew(t)
	run := r.begin()
	long := strings.Repeat("long ü ", 1<<19)
	run.mustAsk("end_turn", "say "+long)
	if got := run.said(); got != long {
		t.Fatalf("%d bytes came back of %d", len(got), len(long))
	}
	odd := `{ "method" : "session/odd", "params":{"b":1.50,"a":"\u00fc"},"jsonrpc":"2.0"}`
	if _, err := io.WriteString(run.Stdin(), odd+"\n"); err != nil {
		t.Fatal(err)
	}
	r.eventually("the line as it was", func() bool {
		raw, _ := os.ReadFile(filepath.Join(r.home, "received"))
		return strings.HasSuffix(string(raw), "\n"+odd+"\n")
	})
}

// A codex-acp that takes nothing any more is ended, like any agent (agents.md §2.3).
func TestProcStuck(t *testing.T) {
	r := testProcNew(t, "reads-nothing")
	r.a.exitWait = time.Second
	run := r.begin()
	if _, err := run.ask("say " + strings.Repeat("x", 1<<20)); !contract.IsCode(err, contract.CodeAgentCrashed) {
		t.Fatalf("%v", err)
	}
	<-run.exited
}

// The process is one that the runner's own client works with from the first message to the last.
func TestProcSession(t *testing.T) {
	r := testProcNew(t)
	run := r.spawn()
	if _, err := run.Initialize(t.Context(), contract.NewAcpInitializeParams("0.0.0")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run.NewSession(t.Context(), r.cwd); err != nil {
		t.Fatal(err)
	}
	if err := run.SetMode(t.Context(), testProcSid, "read-only"); err != nil {
		t.Fatal(err)
	}
	run.mustAsk("end_turn", "say hello")
	r.mustReceive("session/new", "session/set_title New session", "session/set_mode read-only", "session/set_title say hello", "session/prompt")
	if run.Pid() <= 0 || syscall.Kill(run.Pid(), 0) != nil {
		t.Fatal("no process")
	}
	if err := run.Signal(os.Interrupt); err != nil { // the stand-in ends with it
		t.Fatal(err)
	}
	<-run.exited
	if _, err := run.ask("say more"); !contract.IsCode(err, contract.CodeAgentCrashed) {
		t.Fatalf("a prompt after the end: %v", err)
	}
}
