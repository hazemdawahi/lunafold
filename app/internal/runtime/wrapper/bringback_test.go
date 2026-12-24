package wrapper

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

type timerCount struct {
	*fakes.Clock
	timers atomic.Int32
}

func (c *timerCount) NewTimer(d time.Duration) contract.Timer {
	defer c.timers.Add(1) // counted once it is set: the test moves the clock then
	return c.Clock.NewTimer(d)
}

// auth.md §4.1: after a bring-back the wrapper polls every wrapperBringBackPollMs and gives up after
// wrapperBringBackWaitMs.
func TestBringBackWaitUsesContractLimits(t *testing.T) {
	g := newRig(t, "--resume", "ses_7")
	clk := &timerCount{Clock: fakes.NewClock(time.UnixMilli(1_800_000_000_000))}
	start := clk.Now()
	g.o.Clock, g.o.ComeBackWait, g.o.ComeBackPoll = clk, 0, 0
	var mu sync.Mutex
	var polls []time.Duration
	g.d.register = func(contract.WrapperHello) (string, error) {
		mu.Lock()
		polls = append(polls, clk.Now().Sub(start))
		mu.Unlock()
		return "", heldBy("dev_machine")
	}
	g.o.Ask = func(string) (string, error) { return "y", nil }
	g.o.BringBack = func(context.Context, string, string) (*contract.SessionSummary, error) { return nil, nil }
	done := g.run(context.Background())
	for i := int32(1); len(done) == 0; i++ {
		waitFor(t, "the poll timer", func() bool { return clk.timers.Load() >= i || len(done) > 0 })
		clk.Advance(time.Second)
	}
	if code := exitOf(t, done); code != 1 || !strings.Contains(g.err.String(), "did not come back") {
		t.Fatalf("exit %d %q", code, g.err.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(polls) != 121 {
		t.Fatalf("%d registrations", len(polls))
	}
	for i, at := range polls {
		if at != time.Duration(i)*time.Second {
			t.Fatalf("poll %d at %s", i, at)
		}
	}
}
