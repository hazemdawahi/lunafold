package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// The lease_lost banner names the device that took the session, and none when no device did (laptop
// mode after a sleep, D-128): holder is then absent and holderName empty.
func TestLeaseLostNamesNoDeviceWhenNoneTookTheSession(t *testing.T) {
	for _, want := range []contract.WrapperLeaseLostEvent{
		{SessionID: sidA, Reason: "lease_lost"},
		{SessionID: sidA, Holder: contract.DeviceLaptop, HolderName: "Sam's Mac mini", Reason: "lease_lost"},
	} {
		h := newHarness(t, func(d *Deps) {
			d.HolderOf = func(context.Context, string) (contract.DeviceKind, string) { return want.Holder, want.HolderName }
		})
		h.tuiLeases(3)
		wid := h.wrapper(200, sidA)
		if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_started"); err != nil {
			t.Fatal(err)
		}
		h.mustAck(&contract.LeaseLostMsg{SessionID: sidA, Epoch: 3, Reason: "expired"})
		ev := h.nextEvent(wid)
		if got, ok := ev.Data.(contract.WrapperLeaseLostEvent); ev.Name != contract.WrapperEventLeaseLost || !ok || got != want {
			t.Fatalf("event %+v, want %+v", ev, want)
		}
	}
}

// An unwrapped claude that exits while online (its SessionEnd hook found no process left with the
// session) gives its lease back as at a wrapped terminal's close (D-128): the session is registered
// without the terminal first, then released with continuation {needed: false}. The exit of a claude
// that had another epoch leaves the lease alone.
func TestUnwrappedTerminalExitReleasesItsLease(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
	})
	h.tuiLeases(3)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_started"); err != nil {
		t.Fatal(err)
	}
	h.e.TerminalExited(sidA, 2)
	settle()
	if len(h.releases(sidA)) != 0 {
		t.Fatal("the exit of another epoch's claude released the lease")
	}
	go h.e.TerminalExited(sidA, 3)
	h.advanceUntil("the terminal lease released", 250*time.Millisecond, 20*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	rel := h.releases(sidA)[0]
	if rel.Epoch != 3 || rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationNone || rel.Continuation.TurnState != contract.TurnIdle {
		t.Fatalf("release %+v", rel)
	}
	if _, held := h.leases.Held(sidA); held {
		t.Fatal("the terminal lease is still held")
	}
	registeredUnattachedFirst(t, h, sidA)
}

// gatedFlush holds every FlushSession until open is closed and counts the callers.
type gatedFlush struct {
	*fakes.AgentState
	arrived atomic.Int32
	open    chan struct{}
}

func (g *gatedFlush) FlushSession(ctx context.Context, sid string, epoch int64) (contract.FlushResult, error) {
	g.arrived.Add(1)
	<-g.open
	return g.AgentState.FlushSession(ctx, sid, epoch)
}

// A wrapped claude the hooks take for a plain one (its wrapper reported its exit first, or the hook's
// parent pid was 0) closes twice at once, by its wrapper's Unregister and by its SessionEnd hook
// (TerminalExited): the terminal lease of that epoch is given back once.
func TestTerminalClosedGivesTheLeaseBackOncePerEpoch(t *testing.T) {
	g := &gatedFlush{open: make(chan struct{})}
	h := newHarness(t, func(d *Deps) {
		g.AgentState = d.Agent.(*fakes.AgentState)
		g.Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
		d.Agent = g
	})
	h.tuiLeases(3)
	wid := h.wrapper(200, sidA)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_started"); err != nil {
		t.Fatal(err)
	}
	if err := h.e.Wrappers().Unregister(wid); err != nil {
		t.Fatal(err)
	}
	go h.e.TerminalExited(sidA, 3)
	for start := time.Now(); g.arrived.Load() < 2 && time.Since(start) < 500*time.Millisecond; {
		time.Sleep(5 * time.Millisecond)
	}
	close(g.open)
	h.advanceUntil("the terminal lease released", 250*time.Millisecond, 20*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	for i := 0; i < 8; i++ {
		h.clk.Advance(250 * time.Millisecond)
		settle()
	}
	if n, flushes := len(h.releases(sidA)), g.arrived.Load(); n != 1 || flushes != 1 {
		t.Fatalf("%d lease.release after %d flushes, want 1", n, flushes)
	}
}
