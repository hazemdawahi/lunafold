package daemon

import (
	"context"
	"log/slog"
	"os/exec"
	"slices"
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

// The power source decides hello's sleep_events and the sleep budget (D-184, D-186): logind's
// 4.5 s goes into presence.sleeping at a sleep, while a stop keeps the whole sleepFlushBudgetMs;
// a computer without a warning before sleep leaves sleep_events out.
func TestPowerSourceDecidesSleepEventsAndBudget(t *testing.T) {
	full := time.Duration(contract.SleepFlushBudgetMs) * time.Millisecond
	for _, src := range []power.Source{{Name: "logind", Announces: true, Budget: 4500 * time.Millisecond}, {Name: "none"}} {
		t.Run(src.Name, func(t *testing.T) {
			e := newEnv(t)
			e.opts.TestHooks = false
			var hub atomic.Pointer[power.Hub]
			var limit atomic.Int64
			e.opts.StartPower = func(h *power.Hub, budget time.Duration, _ *slog.Logger) (power.Source, error) {
				hub.Store(h)
				limit.Store(int64(budget))
				return src, nil
			}
			c, done := e.start(t)
			if time.Duration(limit.Load()) != full {
				t.Fatalf("the source was started with %v, want sleepFlushBudgetMs", time.Duration(limit.Load()))
			}
			if got := slices.Contains(e.router.Hellos()[0].Capabilities, contract.CapabilitySleepEvents); got != src.Announces {
				t.Fatalf("hello has sleep_events %v; the source announces %v", got, src.Announces)
			}
			if src.Announces {
				<-hub.Load().Dispatch(contract.PowerWillSleep, src.Budget)
				sl := fakews.OfType[*contract.PresenceSleepingMsg](e.router)
				if len(sl) != 1 || sl[0].FlushBudgetMs != 4500 {
					t.Fatalf("presence.sleeping at a sleep: %+v", sl)
				}
				waitFor(t, func() bool { st, _ := c.Status(context.Background()); return !st.Router.Connected && !st.Awake })
				hub.Load().Dispatch(contract.PowerDidWake, 0)
				waitFor(t, func() bool { st, _ := c.Status(context.Background()); return st.Router.Connected && st.Awake })
			}
			if err := c.Shutdown(context.Background()); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("daemon did not stop")
			}
			sl := fakews.OfType[*contract.PresenceSleepingMsg](e.router)
			if last := sl[len(sl)-1]; last.Reason != "user" || last.FlushBudgetMs != contract.SleepFlushBudgetMs {
				t.Fatalf("presence.sleeping at a stop: %+v", last)
			}
		})
	}
}
