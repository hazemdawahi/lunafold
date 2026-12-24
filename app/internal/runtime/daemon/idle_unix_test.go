//go:build !windows

package daemon

import (
	"context"
	"log/slog"
	"os/exec"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
)

// terminalAdapter is an agent whose process pid has a session open in a terminal here; looks counts the questions for it.
type terminalAdapter struct {
	*fakes.Adapter
	pid   int64
	looks *atomic.Int32
}

func (a terminalAdapter) Terminals([]contract.LocalSpace) []int64 {
	a.looks.Add(1)
	return []int64{a.pid}
}

// While a session is open in a terminal here, the daemon tells the router that somebody uses this computer (push.md §4):
// this terminal was opened just now, whoever sits at the real keyboard. A hook that a push can follow makes it look at
// once. Under test hooks it never looks.
func TestDaemonTellsWhetherSomebodyIsHere(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer ptmx.Close()
	defer tty.Close()
	cmd := exec.Command("/bin/cat")
	cmd.Stdin, cmd.SysProcAttr = tty, &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	for _, testHooks := range []bool{false, true} {
		var looks atomic.Int32
		e := newEnv(t)
		e.opts.TestHooks = testHooks
		e.opts.StartPower = func(*power.Hub, time.Duration, *slog.Logger) (power.Source, error) {
			return power.Source{Name: "none"}, nil
		}
		e.opts.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) {
			return terminalAdapter{e.adapter, int64(cmd.Process.Pid), &looks}, nil
		}
		c, _ := e.start(t)
		hook := func(event string) {
			t.Helper()
			if _, err := c.Hook(context.Background(), event, []byte("{}")); err != nil {
				t.Fatal(err)
			}
		}
		if testHooks {
			hook("Stop")
			time.Sleep(300 * time.Millisecond)
			if got := fakews.OfType[*contract.PresenceOwnerMsg](e.router); len(got) != 0 || looks.Load() != 0 {
				t.Fatalf("under test hooks: %d looks, %d presence.owner", looks.Load(), len(got))
			}
			continue
		}
		waitFor(t, func() bool {
			got := fakews.OfType[*contract.PresenceOwnerMsg](e.router)
			return len(got) == 1 && got[0].Active
		})
		for _, event := range []string{"PermissionRequest", "Notification", "Stop", "StopFailure"} {
			before := looks.Load()
			hook(event)
			waitFor(t, func() bool { return looks.Load() > before }) // the next look by the clock is later than this waits
		}
	}
}
