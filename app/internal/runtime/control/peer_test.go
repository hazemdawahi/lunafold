package control

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

const hookSocketEnv = "HOOK_TEST_SOCKET"

// TestHookProgram is no test: it is the `lunafold hook` that TestHookNamesItsTerminal runs.
func TestHookProgram(t *testing.T) {
	sock := os.Getenv(hookSocketEnv)
	if sock == "" {
		t.Skip("only as a program")
	}
	if _, err := NewClient(sock).Hook(context.Background(), "SessionStart", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
}

// The daemon knows a hook's terminal by the process that started the hook (agents.md §4.1).
func TestHookNamesItsTerminal(t *testing.T) {
	e := start(t, false)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHookProgram$")
	cmd.Env = append(os.Environ(), hookSocketEnv+"="+e.sock)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	e.b.mu.Lock()
	defer e.b.mu.Unlock()
	if e.b.hookEvent != "SessionStart" || e.b.hookPID != int64(os.Getpid()) {
		t.Fatalf("event %q of the terminal %d, want this process, %d", e.b.hookEvent, e.b.hookPID, os.Getpid())
	}
}
