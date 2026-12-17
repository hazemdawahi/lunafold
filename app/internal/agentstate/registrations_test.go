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
			`","cwd":"`+lap.space+`","kind":"interactive","entrypoint":"`+entrypoint+`","status":"idle"}`)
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

	dead := exec.Command("/bin/sh", "-c", "exit 0")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	live(dead.Process.Pid, "cli")
	if att := attached(); att != nil {
		t.Fatalf("dead pid registered as a terminal: %+v", att)
	}
}
