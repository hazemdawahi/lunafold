package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
)

// Where no service manager starts the daemon, a command or a hook does. The daemon does not take the switch for sessions of
// our own from them, nor what wakes a feature that this version does not have, since a project can fill the environment of both
// (config.md §3, launch.md §2): only a test's daemon does. A hook starts none while the agent's settings sleep.
func TestNoShellTurnsSessionsOnInTheDaemon(t *testing.T) {
	notOnAPC(t, "a shell script stands in for the daemon")
	shell := []string{"daemon", "start", "--quiet"} // the line that setup writes into a shell's start file
	for _, c := range []struct {
		name  string
		args  []string
		task  func(context.Context) error
		hooks string
		on    bool
		none  bool // it starts no daemon
	}{
		{name: "a shell", args: shell},
		{name: "the hook of a PC on which no task starts", args: []string{"hook", "SessionStart"}, task: func(context.Context) error { return errors.New("no task") }, none: true},
		{name: "a test", args: shell, hooks: "1", on: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, true)
			said := filepath.Join(r.home, "environment")
			e, _, _ := r.env(`{"session_id":"s"}`, c.args...)
			e.Executable, e.startTask = filepath.Join(program(t, "lunafold", "env > '"+said+".new'; mv '"+said+".new' '"+said+"'\n"), "lunafold"), c.task
			// Twice, as an environment can have a name: each entry goes.
			e.Environ = []string{"PATH=/usr/bin:/bin", "MARK=mine", "LUNAFOLD_SESSIONS=on", "LUNAFOLD_SESSIONS=on", "LUNAFOLD_AWAKE=all", "LUNAFOLD_AWAKE=all", "LUNAFOLD_TEST_HOOKS=" + c.hooks}
			Run(t.Context(), e) // the stand-in ends at once, so the start itself fails
			b, err := os.ReadFile(said)
			if c.none {
				if err == nil {
					t.Errorf("a daemon was started with %q", b)
				}
				return
			}
			if err != nil {
				t.Fatalf("no daemon was started: %v", err)
			}
			if got := strings.Split(string(b), "\n"); contract.SessionsOn(got) != c.on || strings.Contains(string(b), "LUNAFOLD_AWAKE=") != c.on || !strings.Contains(string(b), "MARK=mine\n") {
				t.Errorf("the daemon's environment: %q", got)
			}
		})
	}
}

// On a PC a supervisor starts the daemon again and again, also one that cannot start, since a virus protection took the
// program away. `lunafold daemon stop`, which uninstall runs, ends the supervisor too (D-869).
func TestDaemonStopEndsTheSupervisor(t *testing.T) {
	r := newRig(t, true)
	p := config.PathsIn(filepath.Join(r.home, ".lunafold"))
	ended := make(chan error, 1)
	go func() {
		ended <- daemon.Supervise(context.Background(), daemon.SuperviseOptions{Paths: p, Program: filepath.Join(r.home, "gone", "lunafold.exe"), Tray: true})
	}()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if b, _ := os.ReadFile(p.OutLog); strings.Contains(string(b), "lunafold daemon did not start") {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the supervisor started nothing")
		}
	}
	if code, out, errOut := r.run(t, "", "daemon", "stop"); code != 0 || out != stoppedHere {
		t.Fatalf("stop: %d %q %q", code, out, errOut)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the supervisor runs on")
	}
	if code, out, errOut := r.run(t, "", "daemon", "stop"); code != 0 || out != "Lunafold did not run on this computer.\n" {
		t.Fatalf("stop again: %d %q %q", code, out, errOut)
	}
}

// `lunafold daemon start` (D-187): with the service installed it asks the service manager and
// waits for the socket; with a daemon running it does nothing, silently under --quiet (the shell
// line setup adds); a second `lunafold daemon` ends with the status the unit's
// RestartPreventExitStatus= names.
func TestDaemonStart(t *testing.T) {
	r := newRig(t, true)
	var mu sync.Mutex
	var asked []string
	r.command = func(_ context.Context, name string, args ...string) (string, error) {
		if name == "launchctl" || name == "systemctl" {
			mu.Lock()
			asked = append(asked, name+" "+strings.Join(args, " "))
			mu.Unlock()
			r.startDaemon(t)
			return "", nil
		}
		return "v22.22.0\n", nil
	}
	if runtime.GOOS == "windows" {
		r.task = func(ctx context.Context) error {
			_, err := r.command(ctx, "launchctl")
			return err
		}
	}
	service := filepath.Join(r.home, ".config", "systemd", "user", "lunafold.service")
	if runtime.GOOS == "darwin" {
		service = filepath.Join(r.home, "Library", "LaunchAgents", launchdLabel+".plist")
	}
	if err := os.MkdirAll(filepath.Dir(service), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(service, []byte("installed by setup\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := r.run(t, "", "daemon", "start")
	if code != 0 || out != "Lunafold runs on this computer now.\n" || len(asked) != 1 {
		t.Fatalf("daemon start: exit %d, out %q, err %q, service manager asked %q", code, out, errOut, asked)
	}
	code, out, errOut = r.run(t, "", "daemon", "start", "--quiet")
	if code != 0 || out+errOut != "" || len(asked) != 1 {
		t.Fatalf("daemon start --quiet with a daemon running: exit %d, out %q, err %q, asked %q", code, out, errOut, asked)
	}
	code, _, errOut = r.run(t, "", "daemon")
	if code != exitDaemonRunning || !strings.Contains(errOut, "already running") && !strings.Contains(errOut, "another lunafold daemon") {
		t.Fatalf("a second daemon: exit %d, err %q", code, errOut)
	}
	// Only a Windows PC has a supervisor (D-427); launchd and systemd keep the daemon elsewhere.
	if runtime.GOOS != "windows" {
		if code, _, errOut = r.run(t, "", "daemon", "--supervise"); code != exitUsage || !strings.Contains(errOut, "unexpected arguments") {
			t.Fatalf("daemon --supervise: exit %d, err %q", code, errOut)
		}
	}
}
