package engine

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

func (h *harness) registrationsOf(sid string) []contract.SessionRegistration {
	var out []contract.SessionRegistration
	for _, m := range h.registrations() {
		if m.Session.SessionID == sid {
			out = append(out, m.Session)
		}
	}
	return out
}

// The router remembers a wrapped terminal across a grant to another device (handoff.md §5), so the
// laptop registers a session again only when its registration changed: a welcome sends nothing
// for an unchanged session a wrapper has open (a stale terminal must not take a session over that
// another laptop holds).
func TestWelcomeDoesNotRegisterUnchangedSessions(t *testing.T) {
	reg := contract.SessionRegistration{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj", UpdatedAt: t0.UnixMilli(),
		Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{reg}
	})
	h.wrapper(300, sidA)
	h.waitFor("the wrapped registration", func([]contract.Message) bool {
		regs := h.registrationsOf(sidA)
		return len(regs) > 0 && regs[len(regs)-1].Attached != nil && regs[len(regs)-1].Attached.Wrapped
	})
	settle()
	sent := len(h.registrationsOf(sidA))
	passes := len(h.agentCalls("Registrations"))
	h.r.SetState(contract.ConnConnecting)
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{}})
	h.r.SetState(contract.ConnReady)
	h.e.kickRegistrations()
	h.waitFor("a registration pass after the welcome", func([]contract.Message) bool { return len(h.agentCalls("Registrations")) > passes })
	settle()
	if n := len(h.registrationsOf(sidA)); n != sent {
		t.Fatalf("the unchanged registration was sent again (%d → %d)", sent, n)
	}
}

// After a session came back to a wrapped terminal (a tui grant), the user closes the terminal: the
// wrapper unregisters and the idle terminal lease goes back to the router, and the session is
// registered without the terminal although claude's SessionEnd hook never ran, so a prompt from
// the phone is accepted and delivered to this device's daemon (modes.md §5.7, §7).
func TestClosingTheTerminalReleasesTheTUILease(t *testing.T) {
	pid := int64(301) // what the SessionStart hook of the restarted claude recorded
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull,
			Attached: &contract.RegistrationAttached{Kind: "tui", Wrapped: true, PID: &pid}}}
	})
	wid := h.wrapper(300, sidA)
	h.setResumable(sidA)
	m := h.grantMsg(sidA, 4)
	m.Lease.Kind = contract.RunnerTUI
	h.mustAck(m)
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventStop {
		t.Fatalf("event %+v", ev)
	}
	if err := h.e.Wrappers().Report(wid, contract.WrapperStateReport{ChildPID: 300, State: "exited"}); err != nil {
		t.Fatal(err)
	}
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventRestart {
		t.Fatalf("event %+v", ev)
	}
	if err := h.e.Wrappers().Report(wid, contract.WrapperStateReport{ChildPID: 301, State: "started"}); err != nil {
		t.Fatal(err)
	}
	h.waitState(sidA, contract.HolderIdle)
	settle()
	if n := len(h.releases(sidA)); n != 0 {
		t.Fatalf("released %d times while the terminal is open", n)
	}
	if err := h.e.Wrappers().Unregister(wid); err != nil {
		t.Fatal(err)
	}
	rel := h.waitRelease(sidA)
	if rel.Epoch != 4 || rel.Continuation.Needed || rel.Continuation.TurnState != contract.TurnIdle {
		t.Fatalf("release %+v", rel)
	}
	h.waitFor("the terminal lease dropped here", func([]contract.Message) bool {
		_, held := h.leases.Held(sidA)
		return !held
	})
	h.waitFor("the registration without the terminal", func([]contract.Message) bool {
		regs := h.registrationsOf(sidA)
		return len(regs) > 0 && regs[len(regs)-1].Attached == nil
	})
}

// The lease stays while another wrapper still has the session open; the last one to close gives it
// back. A terminal that took the lease itself (SessionStart hook) is released the same way.
func TestTerminalLeaseStaysWhileAWrapperHasTheSession(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(3)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_started"); err != nil {
		t.Fatal(err)
	}
	first, second := h.wrapper(300, sidA), h.wrapper(301, sidA)
	if err := h.e.Wrappers().Unregister(first); err != nil {
		t.Fatal(err)
	}
	settle()
	if n := len(h.releases(sidA)); n != 0 {
		t.Fatalf("released %d times while a wrapper has the session", n)
	}
	if err := h.e.Wrappers().Unregister(second); err != nil {
		t.Fatal(err)
	}
	if rel := h.waitRelease(sidA); rel.Epoch != 3 || rel.Continuation.Needed {
		t.Fatalf("release %+v", rel)
	}
}

// A wrapper whose process ended without its DELETE (killed with the terminal window, crashed) is
// dropped: the session is registered without the terminal and its idle terminal lease goes back.
func TestDeadWrapperIsDropped(t *testing.T) {
	pid := int64(301)
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull,
			Attached: &contract.RegistrationAttached{Kind: "tui", Wrapped: true, PID: &pid}}}
	})
	h.tuiLeases(3)
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	sid := sidA
	w := h.e.Wrappers()
	// `lunafold claude --resume` takes the terminal lease (local_resume) and registers.
	reg, err := w.Register(context.Background(), contract.WrapperHello{PID: int64(gone.Process.Pid), Cwd: h.root, Argv: []string{"claude", "-r", sid}, SessionID: &sid})
	if err != nil {
		t.Fatal(err)
	}
	if _, held := h.leases.Held(sidA); !held {
		t.Fatal("no terminal lease")
	}
	h.e.kickRegistrations()
	if rel := h.waitRelease(sidA); rel.Epoch != 3 || rel.Continuation.Needed {
		t.Fatalf("release %+v", rel)
	}
	if w.Exists(reg.WrapperID) {
		t.Fatal("the dead wrapper is still registered")
	}
	h.waitFor("the registration without the terminal", func([]contract.Message) bool {
		regs := h.registrationsOf(sidA)
		return len(regs) > 0 && regs[len(regs)-1].Attached == nil
	})
}

// A tui grant that arrives before the wrapper registered with this daemon (the daemon restarted;
// its wrappers register again within about a second) waits for the wrapper instead of failing.
func TestTUIGrantWaitsForTheWrapper(t *testing.T) {
	h := newHarness(t)
	h.setResumable(sidA)
	m := h.grantMsg(sidA, 4)
	m.Lease.Kind = contract.RunnerTUI
	h.mustAck(m)
	h.clk.Advance(time.Second)
	settle()
	wid := h.wrapper(300, sidA)
	w := h.e.Wrappers()
	h.advanceUntil("the stop event", 250*time.Millisecond, wrapperWait, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return len(w.byID[wid].queue) > 0
	})
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventStop {
		t.Fatalf("event %+v", ev)
	}
	if err := w.Report(wid, contract.WrapperStateReport{ChildPID: 300, State: "exited"}); err != nil {
		t.Fatal(err)
	}
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventRestart {
		t.Fatalf("event %+v", ev)
	}
	h.waitState(sidA, contract.HolderIdle)
	if n := len(h.eventsOf(sidA, contract.EventSessionError)); n != 0 || len(h.releases(sidA)) != 0 {
		t.Fatalf("%d session.error, %d releases", n, len(h.releases(sidA)))
	}
}

// The terminal closes while its session comes back (Ctrl-C between the stop and the restart):
// the return registers the session without the terminal and releases with the granted continuation,
// with no error and no state, so the router grants it again (as acp) and the cut turn continues.
func TestTerminalClosedDuringTheReturnKeepsTheContinuation(t *testing.T) {
	pid := int64(300)
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull,
			Attached: &contract.RegistrationAttached{Kind: "tui", Wrapped: true, PID: &pid}}}
	})
	wid := h.wrapper(300, sidA)
	h.setResumable(sidA)
	cut := contract.Continuation{Needed: true, Reason: contract.ContinuationBringBack, TurnState: contract.TurnMidTurn}
	m := h.grantMsg(sidA, 4, withContinuation(cut))
	m.Lease.Kind = contract.RunnerTUI
	h.mustAck(m)
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventStop {
		t.Fatalf("event %+v", ev)
	}
	if err := h.e.Wrappers().Unregister(wid); err != nil { // Ctrl-C in the stopped terminal
		t.Fatal(err)
	}
	// The stopped child never reported: the return goes on after agentExitWaitMs.
	h.advanceUntil("released", 500*time.Millisecond, 15*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	settle()
	rels := h.releases(sidA)
	if len(rels) != 1 || rels[0].Epoch != 4 || !rels[0].Continuation.Needed || rels[0].Continuation.Reason != contract.ContinuationBringBack {
		t.Fatalf("releases %+v", rels)
	}
	if n, st := len(h.eventsOf(sidA, contract.EventSessionError)), len(h.states(sidA)); n != 0 || st != 0 {
		t.Fatalf("%d session.error, %d session.state", n, st)
	}
	release, unattached := -1, -1
	for i, msg := range h.r.Sent() {
		switch v := msg.(type) {
		case *contract.SessionRegisterMsg:
			if v.Session.SessionID == sidA && v.Session.Attached == nil && unattached < 0 {
				unattached = i
			}
		case *contract.LeaseReleaseMsg:
			if v.SessionID == sidA && release < 0 {
				release = i
			}
		}
	}
	if unattached < 0 || unattached > release {
		t.Fatalf("registration without the terminal at %d, release at %d", unattached, release)
	}
}

// The terminal closes (SIGHUP: its wrapper unregisters) while the laptop is awake but offline and the
// session is on the machine: the registration without the terminal cannot reach the router, which at
// the reconnect grants the session back to the terminal it remembers (handoff.md §5) before that
// registration arrives. The laptop runs it like a return to no terminal: it registers the session
// without the terminal and releases with the granted continuation, with no session.error and no
// state, so the router grants it again as acp and the cut turn continues in this daemon.
func TestReturnToATerminalClosedWhileOffline(t *testing.T) {
	pid := int64(300)
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull,
			Attached: &contract.RegistrationAttached{Kind: "tui", Wrapped: true, PID: &pid}}}
	})
	wid := h.wrapper(300, sidA)
	h.waitFor("the wrapped registration", func([]contract.Message) bool {
		regs := h.registrationsOf(sidA)
		return len(regs) > 0 && regs[len(regs)-1].Attached != nil && regs[len(regs)-1].Attached.Wrapped
	})
	h.r.SetState(contract.ConnConnecting)
	h.e.OnDisconnect()
	if err := h.e.Wrappers().Unregister(wid); err != nil {
		t.Fatal(err)
	}
	settle()
	if regs := h.registrationsOf(sidA); regs[len(regs)-1].Attached == nil {
		t.Fatal("registered without the terminal while offline")
	}
	h.r.SetState(contract.ConnReady)
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{}})
	h.setResumable(sidA)
	cut := contract.Continuation{Needed: true, Reason: contract.ContinuationReturnToLaptop, TurnState: contract.TurnMidTurn}
	m := h.grantMsg(sidA, 4, withContinuation(cut))
	m.Lease.Kind = contract.RunnerTUI
	h.mustAck(m)
	h.advanceUntil("released", 250*time.Millisecond, 2*wrapperWait, func() bool { return len(h.releases(sidA)) > 0 })
	settle()
	if errs := h.eventsOf(sidA, contract.EventSessionError); len(errs) != 0 {
		t.Fatalf("session.error %+v", lastOf[*contract.SessionErrorData](t, h, sidA, contract.EventSessionError).Error)
	}
	rels := h.releases(sidA)
	if len(rels) != 1 || rels[0].Epoch != 4 || !rels[0].Continuation.Needed || rels[0].Continuation.Reason != contract.ContinuationReturnToLaptop {
		t.Fatalf("releases %+v", rels)
	}
	if n := len(h.states(sidA)); n != 0 {
		t.Fatalf("%d session.state", n)
	}
	release, unattached := -1, -1
	for i, msg := range h.r.Sent() {
		switch v := msg.(type) {
		case *contract.SessionRegisterMsg:
			if v.Session.SessionID == sidA && v.Session.Attached == nil && unattached < 0 {
				unattached = i
			}
		case *contract.LeaseReleaseMsg:
			if v.SessionID == sidA && release < 0 {
				release = i
			}
		}
	}
	if unattached < 0 || unattached > release {
		t.Fatalf("registration without the terminal at %d, release at %d", unattached, release)
	}
}

// A return that fails after its stop restarts nothing: the terminal then gets the stale stop, whose
// text says to exit and resume (agents.md §4.4).
func TestFailedReturnSendsTheStaleStop(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Err["PrepareSession"] = contract.NewError(contract.CodeInternal, "materialize failed")
	})
	wid := h.wrapper(300, sidA)
	m := h.grantMsg(sidA, 4)
	m.Lease.Kind = contract.RunnerTUI
	h.mustAck(m)
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventStop || ev.Data.(contract.WrapperStopEvent).Reason != "return" {
		t.Fatalf("event %+v", ev)
	}
	if err := h.e.Wrappers().Report(wid, contract.WrapperStateReport{ChildPID: 300, State: "exited"}); err != nil {
		t.Fatal(err)
	}
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventStop || ev.Data.(contract.WrapperStopEvent).Reason != "stale" {
		t.Fatalf("event %+v", ev)
	}
	if rel := h.waitRelease(sidA); rel.Epoch != 4 {
		t.Fatalf("release %+v", rel)
	}
	settle()
	w := h.e.Wrappers()
	w.mu.Lock()
	left := append([]WrapperEvent(nil), w.byID[wid].queue...)
	w.mu.Unlock()
	if len(left) != 0 {
		t.Fatalf("events after the failed return %+v", left)
	}
}
