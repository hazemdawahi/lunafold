package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// The commands for sessions of our own say one line without them (config.md §3), whatever comes behind their name, and
// no help names them.
func TestTheCommandsForSessionsWithoutSessions(t *testing.T) {
	r := newRig(t, true)
	run := func(sessions string, args ...string) (int, string, string) {
		e, out, errOut := r.env("", args...)
		e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1"}
		if sessions != "" {
			e.Environ = append(e.Environ, "LUNAFOLD_SESSIONS="+sessions)
		}
		code := Run(context.Background(), e)
		return code, out.String(), errOut.String()
	}
	for _, args := range [][]string{{"mode"}, {"mode", "cloud"}, {"sessions"}, {"sessions", "--json"}, {"agent", "login", "claude"}, {"agent", "add", "opencode"},
		{"agent"}, {"bring-back", "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"}, {"bring-back", "--help"}} {
		if code, out, errOut := run("", args...); code != 1 || out != "" || errOut != noSessions+"\n" {
			t.Errorf("%v: exit %d, %q, %q", args, code, out, errOut)
		}
	}
	names := []string{"  lunafold mode", "  lunafold sessions", "  lunafold agent", "  lunafold bring-back", "  lunafold claude"}
	for _, args := range [][]string{{"help", "--all"}, {"help"}, {"--help"}, {"no-such-command"}} {
		_, on, onErr := run("on", args...)
		_, off, offErr := run("", args...)
		for _, name := range names {
			if len(args) == 2 && !strings.Contains(on+onErr, "\n"+name) {
				t.Errorf("%v with sessions does not name%s:\n%s", args, name, on+onErr)
			}
			if strings.Contains(off+offErr, "\n"+name) {
				t.Errorf("%v names%s:\n%s", args, name, off+offErr)
			}
		}
		if !strings.Contains(off+offErr, "\n  lunafold status") {
			t.Errorf("%v names no command:\n%s", args, off+offErr)
		}
	}
}

// `lunafold claude` starts the claude of the config with its arguments and passes its exit status on: no daemon is asked,
// and there is none here.
func TestClaudeRunsDirectlyWithoutSessions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for claude")
	}
	r := newRig(t, true)
	p := config.PathsIn(filepath.Join(r.home, ".lunafold")).ConfigFile
	cfg, _, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(r.home, "claude")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho \"$*\"\nexit 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.Agents.Claude.Executable = contract.Some(program)
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	e, out, errOut := r.env("", "claude", "--resume", "x")
	e.Environ = []string{"PATH=" + os.Getenv("PATH")}
	if code := Run(t.Context(), e); code != 5 || out.String() != "--resume x\n" || errOut.String() != "" {
		t.Errorf("exit %d, %q, %q", code, out, errOut)
	}
	if n := len(r.router.Hellos()); n != 0 {
		t.Errorf("%d connections", n)
	}
}
