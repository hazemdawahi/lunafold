package engine

import (
	"context"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

const sidC = "0198c0de-0000-7000-8000-00000000000c"

// cloudList is the router's session list (GET /v1/sessions) and the deployment mode that the switch
// offers read (D-129).
type cloudList struct {
	mu    sync.Mutex
	list  []contract.SessionSummary
	mode  contract.Mode
	calls int
}

func (c *cloudList) deps(d *Deps) {
	d.Sessions = c.sessions
	d.Settings = func() contract.Settings {
		c.mu.Lock()
		defer c.mu.Unlock()
		return contract.Settings{Mode: c.mode}
	}
}

func (c *cloudList) sessions(context.Context) ([]contract.SessionSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return append([]contract.SessionSummary(nil), c.list...), nil
}

func (c *cloudList) set(mode contract.Mode, list ...contract.SessionSummary) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mode, c.list = mode, list
}

func (c *cloudList) reads() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// staying is a session that stays on the cloud machine, which a switch would move to this laptop.
func staying(sid string, state contract.SessionState) contract.SessionSummary {
	yes := true
	return contract.SessionSummary{SessionID: sid, Agent: "claude", SpaceID: spaceID, State: state, CanSwitchToLaptop: &yes}
}

func (h *harness) welcome() {
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{}})
}

// waitReads waits until the session list was read n times (the reads the wrappers' matches started).
func (h *harness) waitReads(c *cloudList, n int) {
	h.t.Helper()
	h.waitFor("session list reads", func([]contract.Message) bool { return c.reads() >= n })
}

// offered fails unless the next event of wrapper id is the switch offer for sid.
func offered(t *testing.T, h *harness, id, sid string, busy bool) {
	t.Helper()
	ev := h.nextEvent(id)
	if stop, ok := ev.Data.(contract.WrapperStopEvent); ev.Name != contract.WrapperEventStop || !ok ||
		stop != (contract.WrapperStopEvent{SessionID: sid, Reason: "in_cloud", Busy: busy}) {
		t.Fatalf("event %+v", ev)
	}
}

// asking runs a wrapper whose claude runs sid, has the welcome offer it the switch, and reports its
// claude ended: the terminal now asks.
func asking(t *testing.T, h *harness, c *cloudList, sid string, child int64) string {
	t.Helper()
	reads := c.reads()
	wid := h.wrapper(child, sid)
	h.waitReads(c, reads+1)
	c.set(contract.ModeAuto, staying(sid, contract.StateIdle))
	h.welcome()
	offered(t, h, wid, sid, false)
	if err := h.e.Wrappers().Report(wid, contract.WrapperStateReport{ChildPID: child, State: "exited"}); err != nil {
		t.Fatal(err)
	}
	return wid
}

// After a welcome in auto mode, a terminal whose claude runs a session that stays on the cloud
// machine gets stop {in_cloud}, with busy while the cloud machine works on a reply; a later welcome
// does not ask again (D-129).
func TestWelcomeOffersTheSwitchToAStaleWrapper(t *testing.T) {
	c := &cloudList{}
	c.set(contract.ModeAuto)
	h := newHarness(t, c.deps)
	wa, wb := h.wrapper(300, sidA), h.wrapper(301, sidB)
	h.waitReads(c, 2)
	c.set(contract.ModeAuto, staying(sidA, contract.StateIdle), staying(sidB, contract.StateRunning), staying(sidC, contract.StateIdle))
	h.welcome()
	offered(t, h, wa, sidA, false)
	offered(t, h, wb, sidB, true)
	h.welcome()
	h.waitReads(c, 3) // the second welcome's read finds no claude left to ask about
	settle()
	if qa, qb := queued(h, wa), queued(h, wb); len(qa)+len(qb) != 0 {
		t.Fatalf("asked again: %+v %+v", qa, qb)
	}
}

// A claude that starts (here after a daemon restart) for a session not held here is asked about at
// once, with busy from the session list.
func TestStartedClaudeOfASessionOnTheCloudMachineIsAsked(t *testing.T) {
	c := &cloudList{}
	c.set(contract.ModeAuto, staying(sidA, contract.StateRunning))
	h := newHarness(t, c.deps)
	reg, err := h.e.Wrappers().Register(context.Background(), contract.WrapperHello{PID: int64(os.Getpid()), Cwd: h.root, Argv: []string{"claude", "-r", sidA}})
	if err != nil {
		t.Fatal(err)
	}
	sid := sidA
	if err := h.e.Wrappers().Report(reg.WrapperID, contract.WrapperStateReport{ChildPID: 300, State: "started", SessionID: &sid}); err != nil {
		t.Fatal(err)
	}
	offered(t, h, reg.WrapperID, sidA, true)
}

// A session this laptop holds runs here, whatever the list says: no offer, and no list read.
func TestNoSwitchOfferForASessionHeldHere(t *testing.T) {
	c := &cloudList{}
	c.set(contract.ModeAuto, staying(sidA, contract.StateIdle))
	h := newHarness(t, c.deps)
	h.ready(sidA, 2)
	wid := h.wrapper(300, sidA)
	l := h.lease(sidA, 2, contract.RunnerACP)
	l.Status = contract.LeaseActive
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{l}})
	settle()
	if q := queued(h, wid); len(q) != 0 || c.reads() != 0 {
		t.Fatalf("events %+v, %d session list reads", q, c.reads())
	}
}

// Outside auto mode nothing is offered (laptop mode ends every stay; cloud mode runs all there).
func TestNoSwitchOfferOutsideAuto(t *testing.T) {
	for _, mode := range []contract.Mode{contract.ModeLaptop, contract.ModeCloud} {
		t.Run(string(mode), func(t *testing.T) {
			c := &cloudList{}
			c.set(mode, staying(sidA, contract.StateIdle))
			h := newHarness(t, c.deps)
			wid := h.wrapper(300, sidA)
			h.welcome()
			h.e.OnSettings(contract.Settings{Mode: mode})
			settle()
			if q := queued(h, wid); len(q) != 0 || c.reads() != 0 {
				t.Fatalf("events %+v, %d session list reads", q, c.reads())
			}
		})
	}
}

// When the mode becomes auto, the terminals are asked.
func TestSettingsChangedToAutoOffersTheSwitch(t *testing.T) {
	c := &cloudList{}
	c.set(contract.ModeLaptop, staying(sidA, contract.StateIdle))
	h := newHarness(t, c.deps)
	wid := h.wrapper(300, sidA)
	settle()
	c.set(contract.ModeAuto, staying(sidA, contract.StateIdle))
	h.e.OnSettings(contract.Settings{Mode: contract.ModeAuto})
	offered(t, h, wid, sidA, false)
}

// A terminal that asks has no claude but still has the session open: its registration is a wrapped
// terminal with no pid, so a switch is granted into it (tui); the SessionEnd hook registers the same
// (Waiting). After a daemon restart it registers again with stopped "in_cloud": no lease request, no
// stale text, no second question.
func TestATerminalThatAsksKeepsTheSessionOpen(t *testing.T) {
	reg := contract.SessionRegistration{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj", UpdatedAt: t0.UnixMilli(),
		Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}
	c := &cloudList{}
	c.set(contract.ModeAuto)
	h := newHarness(t, c.deps, func(d *Deps) { d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{reg} })
	asking(t, h, c, sidA, 300)
	h.waitFor("the registration of the terminal that asks", func([]contract.Message) bool {
		regs := h.registrationsOf(sidA)
		if len(regs) == 0 {
			return false
		}
		a := regs[len(regs)-1].Attached
		return a != nil && a.Kind == "tui" && a.Wrapped && a.PID == nil
	})
	if a := h.e.Wrappers().Waiting(sidA); a == nil || a.Kind != "tui" || !a.Wrapped || a.PID != nil {
		t.Fatalf("waiting %+v", a)
	}
	if a := h.e.Wrappers().Waiting(sidB); a != nil {
		t.Fatalf("waiting for %s: %+v", sidB, a)
	}

	h2 := newHarness(t, c.deps)
	wid := rejoined(t, h2, sidA, "in_cloud")
	h2.welcome()
	h2.advance(2*wrapperWait, 250*time.Millisecond)
	settle()
	if left := queued(h2, wid); len(left) != 0 || leaseRequests(h2) != 0 || h2.e.Wrappers().Waiting(sidA) == nil {
		t.Fatalf("events %+v, %d lease requests", left, leaseRequests(h2))
	}
}

// The switch (or the stay's end when the machine stops by itself, D2 d) grants the session into the
// terminal that asks: the return's stop ends the question at once (no claude to wait for), and the
// restart follows.
func TestReturnStopReachesAWrapperThatAsks(t *testing.T) {
	c := &cloudList{}
	c.set(contract.ModeAuto)
	h := newHarness(t, c.deps)
	wid := asking(t, h, c, sidA, 300)
	h.setResumable(sidA)
	m := h.grantMsg(sidA, 4)
	m.Lease.Kind = contract.RunnerTUI
	h.mustAck(m)
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventStop || ev.Data.(contract.WrapperStopEvent).Reason != "return" {
		t.Fatalf("event %+v", ev)
	}
	ev := h.nextEvent(wid)
	if rs, ok := ev.Data.(contract.WrapperRestartEvent); ev.Name != contract.WrapperEventRestart || !ok || !slices.Equal(rs.Args, []string{"-r", sidA}) {
		t.Fatalf("event %+v", ev)
	}
	h.waitState(sidA, contract.HolderIdle)
}

// A grant to this laptop's agent (acp) also ends the question: the terminal gets the kind switch's
// stop, and the agent starts without waiting for a claude that no longer runs.
func TestKindSwitchStopReachesAWrapperThatAsks(t *testing.T) {
	c := &cloudList{}
	c.set(contract.ModeAuto)
	h := newHarness(t, c.deps)
	wid := asking(t, h, c, sidA, 300)
	h.grant(sidA, 2)
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventStop || ev.Data.(contract.WrapperStopEvent).Reason != "kind_switch" {
		t.Fatalf("event %+v", ev)
	}
	h.waitState(sidA, contract.HolderIdle)
	if h.spawns() != 1 {
		t.Fatalf("%d agents started", h.spawns())
	}
}
