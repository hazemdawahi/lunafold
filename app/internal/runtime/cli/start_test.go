package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// The scheduled task of a PC (D-869): Windows says yes to it and may start nothing. Whatever it does, a daemon answers
// within the time of `lunafold daemon start`, and never two.
func TestStartWithATaskThatMayStartNothing(t *testing.T) {
	const (
		never = time.Hour
		doubt = contract.WindowsTaskWaitMs * time.Millisecond
		boot  = 2 * time.Second // from the start of a daemon to its answer
	)
	for _, c := range []struct {
		name    string
		refused bool          // Windows says no
		task    time.Duration // when the task's daemon takes the lock
		direct  int           // the exit status of a direct one that starts first; 0: it runs
		spawns  int
		within  time.Duration
		already bool
		fails   string
	}{
		{name: "the task starts it", task: time.Second, within: time.Second + boot},
		{name: "the task starts nothing", task: never, spawns: 1, within: doubt + boot},
		{name: "the task is slow, the direct one was first", task: doubt + time.Second, spawns: 1, within: doubt + boot},
		{name: "the task's daemon has the lock and does not answer yet", task: doubt - 100*time.Millisecond, spawns: 1, within: doubt + boot},
		{name: "there is no task", refused: true, task: never, spawns: 1, within: boot},
		{name: "a direct one stops at once", task: never, direct: 1, spawns: 1, within: doubt, fails: "exit status 1"},
		{name: "there is no task, and another daemon was first", refused: true, task: never, direct: exitDaemonRunning, spawns: 1, within: 0, already: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				begun := time.Now()
				var locked time.Time // when the one daemon took the lock
				daemons, spawns := 0, 0
				take := func() bool {
					if !locked.IsZero() {
						return false
					}
					locked = time.Now()
					daemons++
					return true
				}
				task := begun.Add(c.task)
				look := func() { // what happened meanwhile
					if !c.refused && locked.IsZero() && !time.Now().Before(task) {
						take()
					}
				}
				s := starter{doubt: doubt, log: "the log", out: "the output",
					up:      func(context.Context) bool { look(); return !locked.IsZero() && time.Since(locked) >= boot },
					managed: func(context.Context) bool { return !c.refused },
					spawn: func(exited chan<- int) error {
						look()
						spawns++
						switch {
						case c.direct != 0:
							exited <- c.direct
						case !take():
							exited <- exitDaemonRunning
						}
						return nil
					}}
				already, err := s.start(t.Context())
				took := time.Since(begun)
				if c.fails != "" {
					if err == nil || !strings.Contains(err.Error(), c.fails) {
						t.Fatalf("%v, want %q", err, c.fails)
					}
				} else if err != nil || already != c.already {
					t.Fatalf("already %v, %v", already, err)
				}
				if spawns != c.spawns || took > c.within+300*time.Millisecond || took > daemonStartWait {
					t.Fatalf("%d direct starts, %s", spawns, took)
				}
				if c.direct == 0 && daemons != 1 {
					t.Fatalf("%d daemons", daemons)
				}
			})
		})
	}
}

// launchd and systemd are believed for the whole time: nobody starts a second daemon beside them.
func TestStartBelievesLaunchdAndSystemd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		begun := time.Now()
		s := starter{up: func(context.Context) bool { return false }, managed: func(context.Context) bool { return true },
			spawn: func(chan<- int) error { t.Error("a direct start"); return nil }}
		if _, err := s.start(t.Context()); err == nil || time.Since(begun) < daemonStartWait {
			t.Fatalf("%v after %s", err, time.Since(begun))
		}
	})
}

// A Claude session that begins while no daemon runs starts it on a PC and is told to it (D-427). Any other hook, and a
// computer without a task, starts nothing.
func TestTheFirstHookStartsTheDaemonOfAPC(t *testing.T) {
	r := newRig(t, true)
	be := &answeringBackend{hookBackend{reply: contract.HookReply{Stdout: ptr("heard")}}}
	started := 0
	task := func(context.Context) error {
		started++
		l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
		if err != nil {
			return err
		}
		go func() { _ = (&control.Server{Backend: be}).Serve(t.Context(), l) }()
		return nil
	}
	hook := func(event string, task func(context.Context) error) string {
		t.Helper()
		e, out, errOut := r.env(`{"session_id":"s"}`, "hook", event)
		e.startTask = task
		if code := Run(t.Context(), e); code != 0 {
			t.Fatalf("%s: %d", event, code)
		}
		return out.String() + errOut.String()
	}
	for _, event := range []string{"PreToolUse", "SessionEnd", "Stop"} {
		if text := hook(event, task); text != "" || started != 0 {
			t.Fatalf("%s: %q, %d starts", event, text, started)
		}
	}
	for range 2 { // the second one finds it
		if text := hook("SessionStart", task); text != "heard" || started != 1 || be.lastEvent() != "SessionStart" {
			t.Fatalf("%q, %d starts, the daemon heard %q", text, started, be.lastEvent())
		}
	}
}

// answeringBackend also says that it runs.
type answeringBackend struct{ hookBackend }

func (*answeringBackend) Status(context.Context) contract.DaemonStatus {
	return contract.DaemonStatus{}
}

// A start that hangs or fails holds Claude up for no longer than agents.md §4.3 says, and shows nothing.
func TestAHookWaitsNoLongerForAStart(t *testing.T) {
	r := newRig(t, true)
	for name, task := range map[string]func(context.Context) error{
		"hangs":   func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
		"fails":   func(context.Context) error { return errors.New("no such task") },
		"nothing": func(context.Context) error { return nil },
	} {
		e, out, errOut := r.env("{}", "hook", "SessionStart")
		e.startTask, e.Executable = task, filepath.Join(r.home, "not there")
		begun := time.Now()
		if code := Run(t.Context(), e); code != 0 || out.Len()+errOut.Len() != 0 {
			t.Errorf("%s: %d %q %q", name, code, out, errOut)
		}
		if took := time.Since(begun); took > hookBudget("SessionStart")+3*time.Second { // three for a busy machine
			t.Errorf("%s: %s", name, took)
		}
	}
	if err := os.Remove(filepath.Join(r.home, ".lunafold", "config.json")); err != nil {
		t.Fatal(err)
	}
	e, _, _ := r.env("{}", "hook", "SessionStart")
	e.startTask = func(context.Context) error { t.Error("a start where Lunafold is not set up any more"); return nil }
	Run(t.Context(), e)
}

func TestStartupIsHidden(t *testing.T) {
	r := newRig(t, false)
	_, _, help := r.run(t, "", "help", "--all")
	if _, there := commands()["startup"]; !there || slices.Contains(strings.Fields(help), "startup") {
		t.Fatalf("there: %v; the help: %s", there, help)
	}
}
