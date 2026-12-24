//go:build !windows

package codex

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// testProcFake is an adapter on a computer whose codex and codex-acp are the fake Codex (agents.md §8.11), signed in. Unlike
// the stand-in of the other tests it writes the files that Codex writes, and the adapter reads them itself.
func testProcFake(t *testing.T) *testProcRig {
	t.Helper()
	r := testProcNew(t)
	bin := filepath.Join(t.TempDir(), "codex")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/hazemdawahi/lunafold/app/cmd/fake-acp-agent").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	argv, _ := json.Marshal([]string{bin})
	env := []string{"PATH=" + os.Getenv("PATH"), spawnTestCommand + "=" + string(argv)}
	a, err := New(Options{Role: contract.DeviceLaptop, Home: filepath.Dir(r.home), Executable: bin, Environ: func() []string { return env }})
	if err != nil {
		t.Fatal(err)
	}
	r.a = a
	testProcWrite(t, filepath.Join(r.home, "auth.json"), `{"auth_mode":"chatgpt","tokens":{"access_token":"access-1"}}`, 0o600)
	return r
}

// chat is a prompt of these lines in session sid. With ready it is stopped once that holds, else it must end by itself.
func (run *testProcRun) chat(sid string, ready func() bool, lines ...string) {
	run.Helper()
	ended := make(chan error, 1)
	go func() {
		stop, err := run.Prompt(run.Context(), sid, []contract.AcpContentBlock{contract.TextBlock(strings.Join(lines, "\n"))})
		if err == nil && (stop == "cancelled") != (ready != nil) {
			err = errors.New("it ended with " + stop)
		}
		ended <- err
	}()
	if ready != nil {
		run.eventually("the reply", ready)
		if err := run.Cancel(sid); err != nil {
			run.Fatal(err)
		}
	}
	if err := <-ended; err != nil {
		run.Fatalf("%q: %v", lines, err)
	}
}

// The process with the files, the locks and the faults of Codex: a session gets its name, is stopped in the middle of a message
// and then with a command running, goes on in a new process in its own mode, and the device stays signed in.
func TestProcWithTheFakeCodex(t *testing.T) {
	r := testProcFake(t)
	run := r.spawn()
	if _, err := run.Initialize(t.Context(), contract.NewAcpInitializeParams("0.0.0")); err != nil {
		t.Fatal(err)
	}
	sid, _, err := run.NewSession(t.Context(), r.cwd)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.SetMode(t.Context(), sid, "workspace-write"); err != nil {
		t.Fatal(err)
	}
	if c, ok := r.a.find(sid); !ok || c.Name != proxyNewTitle || c.Cwd != r.cwd {
		t.Fatalf("a new session: %+v %v", c, ok)
	}
	run.chat(sid, nil, "fix the tests", "fake:echo I will")
	c, ok := r.a.find(sid)
	if !ok || c.Name != "fix the tests" || c.Mode != "workspace-write" {
		t.Fatalf("%+v %v", c, ok)
	}
	if _, text, ok := r.a.CutReply(sid); ok {
		t.Fatalf("%q is kept, and the file has it", text)
	}

	run.chat(sid, func() bool { return strings.Contains(run.said(), "chunk 3 ") }, "fake:stream 1000 5")
	id, text, ok := r.a.CutReply(sid)
	if live := run.said(); !ok || !strings.HasPrefix(text, "chunk 1 chunk 2 chunk 3 ") || !strings.HasSuffix(live, text) || r.a.holds(sid, id) {
		t.Fatalf("kept %q, live %q", text, live)
	}
	if state, err := r.a.TurnState(t.Context(), sid); err != nil || state != contract.TurnIdle {
		t.Fatalf("answered before the file held the end: %v %v", state, err)
	}

	// Another program of Codex: the session is open for it, and it is for this one what a terminal is.
	other := testProcRig{T: t, a: must(New(r.a.o)), home: r.home, cwd: r.cwd, logs: r.logs}
	if open, _ := other.a.SessionOpen(sid); !open {
		t.Fatal("the session does not count as open")
	}
	if _, err := other.spawn().ResumeSession(t.Context(), sid, r.cwd); testProcCode(err) != -32600 {
		t.Fatalf("two programs in one session: %v", err)
	}

	file := filepath.Join(r.cwd, "pid")
	run.chat(sid, func() bool { raw, _ := os.ReadFile(file); return len(raw) > 0 }, "fake:run echo $$ > pid; sleep 60; echo late > late.txt")
	if pid, err := strconv.Atoi(strings.TrimSpace(string(must(os.ReadFile(file))))); err != nil || treeList()[pid].began != 0 {
		t.Fatalf("the command %d runs on (%v)", pid, err)
	}
	<-run.exited
	if open, _ := other.a.SessionOpen(sid); open {
		t.Fatal("still open after the end")
	}

	run = r.spawn()
	res, err := run.ResumeSession(t.Context(), sid, r.cwd)
	if err != nil || !strings.Contains(string(res), `"currentModeId":"workspace-write"`) {
		t.Fatalf("%s %v", res, err)
	}
	run.chat(sid, nil, "/logout")
	run.chat(sid, nil, "/goal win")
	run.chat(sid, nil, "/status")
	if _, text, ok := r.a.CutReply(sid); !ok || !strings.Contains(text, "**Model:**") {
		t.Fatalf("/status: %q %v", text, ok)
	}
	run.chat(sid, nil, "fake:echo still here")
	if st, err := r.a.AuthStatus(t.Context()); err != nil || !st.OK || st.Kind != contract.AuthSubscription {
		t.Fatalf("signed out: %+v %v", st, err)
	}
	if strings.Contains(string(must(os.ReadFile(c.Path))), "goal") {
		t.Fatal("a goal reached Codex")
	}
	if _, err := os.Stat(filepath.Join(r.cwd, "late.txt")); !os.IsNotExist(err) {
		t.Fatalf("the command went on: %v", err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
