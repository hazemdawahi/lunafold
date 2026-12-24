package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// The lease_lost banner names the other device that has the session now. When none has, the session
// goes on in its terminal by itself: an idle one is told nothing, and one whose reply was cut gets
// the event without a holder (D-454). So it is at a lost lease, and at the laptop's sleep.
func TestLeaseLostTellsATerminalOnlyWhatChangedForIt(t *testing.T) {
	mini := contract.WrapperLeaseLostEvent{Holder: contract.DeviceLaptop, HolderName: "Sam's Mac mini"}
	for _, c := range []struct {
		name   string
		holder contract.WrapperLeaseLostEvent
		busy   bool
		told   bool
	}{{"another device has it", mini, false, true}, {"idle", contract.WrapperLeaseLostEvent{}, false, false}, {"reply cut", contract.WrapperLeaseLostEvent{}, true, true}} {
		for reason, lose := range map[string]func(h *harness){
			"lease_lost": func(h *harness) { h.mustAck(&contract.LeaseLostMsg{SessionID: sidA, Epoch: 3, Reason: "expired"}) },
			"sleep":      func(h *harness) { go h.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second) },
		} {
			t.Run(c.name+", "+reason, func(t *testing.T) {
				h := newHarness(t, func(d *Deps) {
					d.HolderOf = func(context.Context, string) (contract.DeviceKind, string) {
						return c.holder.Holder, c.holder.HolderName
					}
				})
				h.tuiLeases(3)
				wid := h.wrapper(200, sidA)
				why := "tui_started"
				if c.busy {
					why = "tui_prompt"
					h.adapter.setTurn(sidA, contract.TurnMidTurn)
				}
				if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, why); err != nil {
					t.Fatal(err)
				}
				lose(h)
				if c.busy {
					if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventInterrupt {
						t.Fatalf("event %+v", ev)
					}
					h.adapter.setTurn(sidA, contract.TurnIdle)
				}
				h.advanceUntil("the lease gone", 250*time.Millisecond, 20*time.Second, func() bool { _, held := h.leases.Held(sidA); return !held })
				if !c.told {
					settle()
					if q := queued(h, wid); len(q) != 0 {
						t.Fatalf("an idle terminal was told %+v", q)
					}
					return
				}
				want := c.holder
				want.SessionID, want.Reason = sidA, reason
				ev := h.nextEvent(wid)
				if got, ok := ev.Data.(contract.WrapperLeaseLostEvent); ev.Name != contract.WrapperEventLeaseLost || !ok || got != want {
					t.Fatalf("event %+v, want %+v", ev, want)
				}
			})
		}
	}
}

// The terminal whose reply a self-fence stopped was told so then. The loss that follows names the device that got the
// session meanwhile, with no word of the reply.
func TestTheLossAfterAFenceNamesWhoHasTheSession(t *testing.T) {
	var online atomic.Bool
	h := newHarness(t, func(d *Deps) {
		d.HolderOf = func(context.Context, string) (contract.DeviceKind, string) {
			if online.Load() {
				return contract.DeviceMachine, "gpu-box"
			}
			return "", ""
		}
	})
	h.tuiLeases(3)
	wid := h.wrapper(200, sidA)
	h.adapter.setTurn(sidA, contract.TurnMidTurn)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	h.fenceOffline(sidA)
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventInterrupt {
		t.Fatalf("event %+v, want an interrupt", ev)
	}
	h.adapter.setTurn(sidA, contract.TurnIdle)
	if ev := h.nextEvent(wid); ev.Data != any(contract.WrapperLeaseLostEvent{SessionID: sidA, Reason: "self_fence"}) {
		t.Fatalf("event %+v, want lease_lost with no holder", ev)
	}
	online.Store(true)
	h.welcomeWith()
	if ev := h.nextEvent(wid); ev.Data != any(contract.WrapperLeaseLostEvent{SessionID: sidA, Holder: contract.DeviceMachine, HolderName: "gpu-box", Reason: "lease_lost"}) {
		t.Fatalf("event %+v, want lease_lost with the server's name", ev)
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
