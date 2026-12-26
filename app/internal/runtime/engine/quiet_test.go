package engine

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// shutGate is a gate that keeps every hint until somebody asks for it.
type shutGate struct {
	mu   sync.Mutex
	told []string // what it was told of each hint
	seqs map[string]int64
	held map[string]func()
}

func (g *shutGate) Head(ns string, seq int64, state, leased bool, deliver func(ns string, seq int64)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.told = append(g.told, fmt.Sprintf("%s %d state %t leased %t", ns, seq, state, leased))
	g.seqs[ns], g.held[ns] = seq, func() { deliver(ns, seq) }
}

func (g *shutGate) Release(ns string) int64 {
	g.mu.Lock()
	seq, deliver := g.seqs[ns], g.held[ns]
	delete(g.held, ns)
	g.mu.Unlock()
	if deliver != nil {
		deliver()
	}
	return seq
}

func (g *shutGate) Reconnected() {}

func (g *shutGate) last(n int) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.told[len(g.told)-n:])
}

var agentNS = contract.AgentNamespace("claude")

// idleServer is a server whose gate holds hint 7 of its space and hint 9 of the agent state.
func idleServer(t *testing.T) (*harness, *shutGate) {
	t.Helper()
	g := &shutGate{seqs: map[string]int64{}, held: map[string]func(){}}
	h := newHarness(t, func(d *Deps) { d.Role, d.Hints = contract.DeviceMachine, g })
	h.mustAck(&contract.SyncHeadMsg{Namespace: spaceID, Seq: 7})
	h.mustAck(&contract.SyncHeadMsg{Namespace: agentNS, Seq: 9})
	if got, want := g.last(2), []string{spaceID + " 7 state false leased false", agentNS + " 9 state true leased false"}; !slices.Equal(got, want) {
		t.Fatalf("the gate was told %q, want %q", got, want)
	}
	if got := h.syncer.Heads(); len(got) != 0 {
		t.Fatalf("hints passed the gate: %v", got)
	}
	return h, g
}

// stream.md §7.6: a session never starts on what waits, whether it is new or comes from another machine.
func TestSessionWaitsForTheHintsThatWereHeldBack(t *testing.T) {
	started := func(h *harness) bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.procs) > 0 }
	for name, start := range map[string]func(h *harness){
		"new":     func(h *harness) { h.mustAck(h.createMsg("req_1", "", "go")) },
		"granted": func(h *harness) { h.grant(sidA, 2) },
	} {
		t.Run(name, func(t *testing.T) {
			h, g := idleServer(t)
			start(h)
			h.waitFor("the hint", func([]contract.Message) bool { return h.syncer.Heads()[spaceID] == 7 })
			if seq, _ := h.agent.Apply(t.Context()); seq != 9 {
				t.Errorf("the agent state heard of %d", seq)
			}
			h.mustAck(&contract.SyncHeadMsg{Namespace: spaceID, Seq: 8})
			h.mustAck(&contract.SyncHeadMsg{Namespace: agentNS, Seq: 10})
			if got, want := g.last(2), []string{spaceID + " 8 state false leased true", agentNS + " 10 state true leased true"}; !slices.Equal(got, want) {
				t.Errorf("while it starts the gate was told %q, want %q", got, want)
			}
			settle()
			if started(h) {
				t.Error("the agent started before the files were there")
			}
			h.syncer.SetApplied(spaceID, 7)
			h.waitFor("the agent", func([]contract.Message) bool { return started(h) })
		})
	}
}

// A pull that is stuck does not keep a session from starting.
func TestSessionStartsWithoutAPullThatIsStuck(t *testing.T) {
	h, _ := idleServer(t)
	h.mustAck(h.createMsg("req_1", "", "go"))
	h.waitFor("the hint", func([]contract.Message) bool { return h.syncer.Heads()[spaceID] == 7 })
	settle()
	stall := contract.HandoffSyncStallMs * time.Millisecond
	h.advanceWithin("the session", h.clk.Now(), time.Second, stall-time.Second, stall+time.Second, func() bool { return len(h.registrations()) == 1 })
}

// The first copy of a new server takes longer than a start waits. Where the agent does not trust the folder itself, the owner is
// asked about its files, so the list waits for all of them, as long as some come. Where it does, the session starts meanwhile.
func TestANewSessionInTheFirstCopy(t *testing.T) {
	for name, trusted := range map[string]bool{"the agent trusts the folder": true, "the owner is asked": false} {
		t.Run(name, func(t *testing.T) {
			h, _ := idleServer(t)
			h.adapter.SetFolderTrust(contract.NewFolderTrust(nil, trusted))
			h.mustAck(h.createMsg("req_1", "", "go"))
			h.waitFor("the hint", func([]contract.Message) bool { return h.syncer.Heads()[spaceID] == 7 })
			settle()
			start, stall := h.clk.Now(), contract.HandoffSyncStallMs*time.Millisecond
			comes := func() bool { // a part of it, and says whether the session is there
				h.syncer.SetDownloaded(spaceID, int64(h.clk.Now().Sub(start)))
				return len(h.registrations()) == 1
			}
			if trusted {
				h.advanceWithin("the session", start, time.Second, stall-time.Second, stall+time.Second, comes)
				return
			}
			for h.clk.Now().Sub(start) < 3*stall {
				comes()
				h.advance(time.Second, time.Second)
			}
			for i := 0; i < 10; i++ {
				comes()
				settle()
			}
			if h.spawns() != 0 {
				t.Fatal("the folder was listed before its files were there")
			}
			h.syncer.SetApplied(spaceID, 7)
			h.waitFor("the session", func([]contract.Message) bool { return len(h.registrations()) == 1 })
		})
	}
}

// He picks the server in the middle of a reply and takes the pick back while the server still pulls. No agent starts there,
// also not once the files came, and the reply goes on where it was as it was cut: the server gives back what it got, at the
// latest when the time of a revoke is up.
func TestAPickTakenBackWhileTheServerCatchesUp(t *testing.T) {
	for name, slow := range map[string]bool{"at once": false, "its flush waits for the pull": true} {
		t.Run(name, func(t *testing.T) {
			g := &shutGate{seqs: map[string]int64{}, held: map[string]func(){}}
			h := newHarness(t, func(d *Deps) {
				d.Role, d.Hints = contract.DeviceMachine, g
				if slow {
					d.Syncer = slowSyncer{d.Syncer.(*fakes.Syncer)}
				}
			})
			h.syncer.SetApplied(spaceID, 5)
			h.mustAck(&contract.SyncHeadMsg{Namespace: spaceID, Seq: 7})
			laptop, turn, at := "dev_laptop", "trn_1", int64(4)
			cut := contract.Continuation{Needed: true, Reason: contract.ContinuationOwner, TurnState: contract.TurnMidTurn, TurnID: &turn, CutAt: &at, FromDeviceID: &laptop}
			from := contract.ResumeFrom{SpaceSeqs: map[string]int64{spaceID: 5}}
			h.grant(sidA, 2, withContinuation(cut), withFrom(from))
			h.waitFor("the hint", func([]contract.Message) bool { return h.syncer.Heads()[spaceID] == 7 })

			start := h.clk.Now()
			h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "now"})
			budget := contract.RevokeDeadlineMs * time.Millisecond
			h.advanceWithin("the release", start, 500*time.Millisecond, 0, budget, func() bool { return len(h.releases(sidA)) == 1 })
			h.waitGone(sidA)
			rel := h.releases(sidA)[0]
			if c := rel.Continuation; !c.Needed || c.TurnID == nil || *c.TurnID != turn || *c.FromDeviceID != laptop || len(c.PendingPaths) != 0 {
				t.Errorf("the server gave back %+v", c)
			}
			if rel.ResumeFrom.SpaceSeqs[spaceID] != 5 {
				t.Errorf("the next holder waits for %+v", rel.ResumeFrom)
			}
			h.syncer.SetApplied(spaceID, 7)
			h.advance(2*contract.HandoffSyncStallMs*time.Millisecond, time.Second)
			settle()
			if n := h.spawns(); n != 0 || len(h.states(sidA)) != 0 || len(h.releases(sidA)) != 1 {
				t.Errorf("%d agents, states %+v, %d releases", n, h.states(sidA), len(h.releases(sidA)))
			}
		})
	}
}

func TestStatusOfAnIdleServer(t *testing.T) {
	cpus, free := int64(8), int64(5)
	sy := &roomSyncer{}
	h := newHarness(t, func(d *Deps) {
		d.Role = contract.DeviceMachine
		sy.Syncer = d.Syncer.(*fakes.Syncer)
		d.Syncer = sy
		d.Hardware = func() *contract.Hardware { return &contract.Hardware{CPUs: &cpus} }
		d.DiskFree = func() *int64 { return &free }
		d.Power = func() *contract.PowerReport {
			return &contract.PowerReport{Provider: "aws", NoPlan: contract.NoPlanIDs}
		}
		d.Powers = func() []contract.PowerAdopted { return []contract.PowerAdopted{} }
	})
	sent := func() int { return countType[*contract.DeviceStatusMsg](h) }
	h.e.RefreshStatus()
	statusQuiet(h)
	last := testrouter.OfType[*contract.DeviceStatusMsg](h.r)[sent()-1].Status
	if last.Hardware == nil || *last.Hardware.CPUs != 8 || last.DiskFreeBytes == nil || *last.DiskFreeBytes != 5 {
		t.Errorf("status %+v", last)
	}
	if last.Power == nil || last.Power.NoPlan != contract.NoPlanIDs || last.Powers == nil {
		t.Errorf("power %+v, powers %+v", last.Power, last.Powers)
	}

	// Nothing new: every deviceStatusIdleIntervalMs, give or take half a minute.
	next := func(what string, from, to time.Duration) {
		t.Helper()
		n := sent()
		h.advanceWithin(what, h.clk.Now(), 500*time.Millisecond, from, to, func() bool { return sent() > n })
	}
	idle := contract.DeviceStatusIdleIntervalMs * time.Millisecond
	next("the report after a kick", idle-2*time.Minute, idle+time.Minute)
	next("the report of an idle server", idle-time.Second, idle+time.Second)

	// A sign-out is told within a minute, once.
	h.adapter.Auth = contract.AgentAuthStatus{Agent: "claude", Kind: "none"}
	next("the sign-out", 0, time.Minute+time.Second)
	next("the report after it", idle-time.Second, idle+time.Second)

	// A project that waits for room is told at once, and that it waits no more. The loop's own minute goes on beside that.
	for _, w := range []*contract.SyncWaiting{{Bytes: 4_700_000_000, Files: 9, For: contract.WaitForRoom}, nil} {
		sy.status.Store(&contract.NamespaceSyncStatus{Namespace: spaceID, Waiting: w})
		next("what waits", 0, contract.DeviceStatusMinIntervalMs*time.Millisecond+2*time.Second)
		next("the report after it", idle-30*time.Second, idle+30*time.Second)
	}

	// While a reply runs every minute.
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	statusQuiet(h)
	n := sent()
	h.advanceUntil("four reports while a reply runs", 500*time.Millisecond, idle, func() bool { return sent() >= n+4 })
}
