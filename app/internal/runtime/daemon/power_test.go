package daemon

import (
	"context"
	"log/slog"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
)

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
