package agentstate_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A registration says where the session was started once Claude is in another folder of the space (state.md §17.4).
func TestRegistrationsSayWhereASessionWasStarted(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev")
	at := func(dir string) string { return filepath.Join(lap.space, dir) }
	for _, tc := range []struct{ name, first, last, cwd, start string }{
		{"where it was started", at("notes"), at("notes"), "notes", "none"},
		{"in a folder below", at("notes"), at("notes/2026"), "notes/2026", "notes"},
		{"started at the top", at(""), at("app/src"), "app/src", ""},
		{"went on in another folder", at("private/acme"), at("app"), "app", "none"},
		{"went on in one whose name begins the same", at("app"), at("app-2"), "app-2", "none"},
		{"started outside of the space", lap.home, at("app"), "app", "none"},
	} {
		lap.writeTranscript(t, prompt(t, "u1", tc.first, 1, "hi"), prompt(t, "u2", at("else/where"), 2, "go"), prompt(t, "u3", tc.last, 3, "on"))
		regs, err := lap.s.Registrations(context.Background())
		if err != nil || len(regs) != 1 {
			t.Fatalf("%s: registrations = %+v, %v", tc.name, regs, err)
		}
		start := "none"
		if regs[0].StartCwd != nil {
			start = *regs[0].StartCwd
		}
		if regs[0].Cwd != tc.cwd || start != tc.start {
			t.Errorf("%s: cwd %q, started in %q, want %q and %q", tc.name, regs[0].Cwd, start, tc.cwd, tc.start)
		}
	}

	// The shortest folder comes first, whatever the sessions' ids are (state.md §17.3).
	lap.writeTranscript(t, prompt(t, "u1", at("notes"), 1, "hi"), prompt(t, "u2", at("notes/2026/december"), 2, "on"))
	deeper := "00000000" + sid[8:]
	writeFile(t, filepath.Join(filepath.Dir(lap.transcriptPath()), deeper+".jsonl"), prompt(t, "u1", at("notes/2026"), 1, "hi"))
	if regs, err := lap.s.Registrations(context.Background()); err != nil || len(regs) != 2 || regs[0].SessionID != sid || regs[1].SessionID != deeper {
		t.Errorf("registrations = %+v, %v, want the one of notes first", regs, err)
	}
}

// TestRegistrationsReportUnwrappedTerminal: a session that a live process outside Claude Code's SDK
// has open (<cfg>/sessions/<pid>.json) registers as attached to an unwrapped terminal, the state
// EnsureSingleWriter answers open_in_terminal in (modes.md §6 CR-5).
func TestRegistrationsReportUnwrappedTerminal(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "hi"))
	registry := filepath.Join(lap.cfg, "sessions")
	live := func(pid int, entrypoint string) {
		t.Helper()
		if err := os.RemoveAll(registry); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(registry, strconv.Itoa(pid)+".json"), `{"pid":`+strconv.Itoa(pid)+`,"sessionId":"`+sid+
			`","cwd":"`+inJSON(lap.space)+`","kind":"interactive","entrypoint":"`+entrypoint+`","status":"idle"}`)
	}
	attached := func() *contract.RegistrationAttached {
		t.Helper()
		regs, err := lap.s.Registrations(ctx)
		if err != nil || len(regs) != 1 || regs[0].SessionID != sid {
			t.Fatalf("registrations = %+v, %v", regs, err)
		}
		return regs[0].Attached
	}

	live(os.Getpid(), "cli")
	if err := lap.a.EnsureSingleWriter(ctx, sid, "lease_lost", nil); !contract.IsCode(err, contract.CodeOpenInTerminal) {
		t.Fatalf("EnsureSingleWriter = %v, want open_in_terminal", err)
	}
	att := attached()
	if att == nil {
		t.Fatal("no attachment for a session open in a live terminal")
	}
	raw, err := contract.Marshal(att)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"kind":"tui","wrapped":false,"pid":` + strconv.Itoa(os.Getpid()) + `}`; string(raw) != want {
		t.Fatalf("attached = %s, want %s", raw, want)
	}

	// Claude Code processes an SDK started, Lunafold's own ACP agent among them, are no terminal
	live(os.Getpid(), "sdk-ts")
	if att := attached(); att != nil {
		t.Fatalf("SDK process registered as a terminal: %+v", att)
	}

	dead := exec.Command(os.Args[0], "-test.run=^$")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	live(dead.Process.Pid, "cli")
	if att := attached(); att != nil {
		t.Fatalf("dead pid registered as a terminal: %+v", att)
	}
}

// A program that is no terminal, such as an editor's, and keeps a session from starting here is named as one until it has
// ended: the router would ask this device for the session again and again (modes.md §5.2 item 8). The agent that runs the
// session itself is not.
func TestAProgramThatKeepsASessionAwayIsNamed(t *testing.T) {
	ctx := context.Background()
	lap := midCompaction(t)
	res := lap.flush(t, nil)
	lap.leases.Release(sid)
	lap.w.storage.SetSessionLease(sid, 2, laptopID, laptopID, "")
	lap.leases.Grant(sid, 2)
	pid := strconv.Itoa(os.Getpid())
	live := filepath.Join(lap.cfg, "sessions", pid+".json")
	opens := func() {
		t.Helper()
		writeFile(t, live, `{"pid":`+pid+`,"sessionId":"`+sid+`","cwd":"`+inJSON(lap.space)+`","entrypoint":"sdk-ts"}`)
	}
	named := func() bool {
		t.Helper()
		regs, err := lap.s.Registrations(ctx)
		if err != nil || len(regs) != 1 {
			t.Fatalf("registrations = %+v, %v", regs, err)
		}
		a := regs[0].Attached
		return a != nil && !a.Wrapped && a.PID != nil && *a.PID == int64(os.Getpid())
	}
	prepare := func() error {
		return lap.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, true)
	}

	opens()
	if named() {
		t.Fatal("it keeps nothing away yet")
	}
	if err := prepare(); !contract.IsCode(err, contract.CodeOpenInTerminal) {
		t.Fatalf("PrepareSession = %v, want open_in_terminal", err)
	}
	if !named() {
		t.Fatal("the program that keeps the session away is not named")
	}
	must(t, os.Remove(live))
	if named() {
		t.Fatal("it ended")
	}
	must(t, prepare())
	opens()
	if named() {
		t.Fatal("the session's own agent is named")
	}
}
