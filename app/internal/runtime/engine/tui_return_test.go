package engine

import (
	"context"
	"os"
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

// After a welcome the laptop registers a session again only when its registration changed, or when a terminal has it open
// here: the router may have forgotten that terminal meanwhile (stream.md §7.5, D-606).
func TestWelcomeRegistersOnlyOpenTerminalsAgain(t *testing.T) {
	reg := func(sid string) contract.SessionRegistration {
		return contract.SessionRegistration{SessionID: sid, Agent: "claude", SpaceID: spaceID, Cwd: "proj", UpdatedAt: t0.UnixMilli(),
			Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}
	}
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{reg(sidA), reg(sidB)}
	})
	h.wrapper(300, sidA)
	h.waitFor("the wrapped registration", func([]contract.Message) bool {
		regs := h.registrationsOf(sidA)
		return len(regs) > 0 && regs[len(regs)-1].Attached != nil && regs[len(regs)-1].Attached.Wrapped && len(h.registrationsOf(sidB)) > 0
	})
	settle()
	sent, other := len(h.registrationsOf(sidA)), len(h.registrationsOf(sidB))
	h.r.SetState(contract.ConnConnecting)
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{}})
	h.r.SetState(contract.ConnReady)
	for range 3 {
		passes := len(h.agentCalls("Registrations"))
		h.e.kickRegistrations()
		h.waitFor("a registration pass after the welcome", func([]contract.Message) bool { return len(h.agentCalls("Registrations")) > passes })
		settle()
	}
	if n := len(h.registrationsOf(sidA)); n != sent+1 {
		t.Fatalf("the session of the open terminal was registered %d times after the welcome, want once", n-sent)
	}
	if n := len(h.registrationsOf(sidB)); n != other {
		t.Fatalf("a session without a terminal was registered again (%d → %d)", other, n)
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

// The return owns its lease, at its epoch only (the hooks never release it, agents.md §4.4): a
// return that failed gives that lease back, and a terminal lease the hooks get before the return is
// over (a new epoch) is not the return's, so a stale claude gives it back.
func TestReturningIsPerEpoch(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Err["PrepareSession"] = contract.NewError(contract.CodeInternal, "materialize failed")
	})
	gate := make(chan struct{})
	h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) { <-gate; return nil, nil })
	wid := h.wrapper(300, sidA)
	m := h.grantMsg(sidA, 4)
	m.Lease.Kind = contract.RunnerTUI
	h.mustAck(m)
	w := h.e.Wrappers()
	if !w.Returning(sidA, 4) || w.Returning(sidA, 3) || w.Returning(sidB, 4) {
		close(gate)
		t.Fatal("the return's lease is not the one returning")
	}
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventStop {
		close(gate)
		t.Fatalf("event %+v", ev)
	}
	if err := w.Report(wid, contract.WrapperStateReport{ChildPID: 300, State: "exited"}); err != nil {
		close(gate)
		t.Fatal(err)
	}
	h.waitFor("the failed return's release", func([]contract.Message) bool { return len(h.releases(sidA)) > 0 })
	ownsNew := w.Returning(sidA, 5) // a terminal lease the hooks get now
	ownsOld := w.Returning(sidA, 4)
	close(gate)
	if ownsNew || !ownsOld {
		t.Fatalf("during the failed return's release: epoch 5 returning %v, epoch 4 returning %v", ownsNew, ownsOld)
	}
	h.waitFor("the return over", func([]contract.Message) bool { return !w.Returning(sidA, 4) && !w.returning(sidA) })
}

// After a sleep this laptop held the session last: a return's stops say no other device ran it
// (holderName ""), so the terminal names none (agents.md §4.4). After another device held it they
// name nobody: the wrapper names the device of its last lease_lost.
func TestReturnStopsSayWhetherAnotherDeviceRanTheSession(t *testing.T) {
	same := func(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	none := ""
	for _, tc := range []struct {
		last string
		want *string
	}{{devID, &none}, {"dev_machine", nil}} {
		h := newHarness(t, func(d *Deps) {
			d.Agent.(*fakes.AgentState).Err["PrepareSession"] = contract.NewError(contract.CodeInternal, "materialize failed")
		})
		wid := h.wrapper(300, sidA)
		m := h.grantMsg(sidA, 4)
		m.Lease.Kind = contract.RunnerTUI
		last := tc.last
		m.Session.LastHolderDeviceID = &last
		h.mustAck(m)
		for _, reason := range []string{"return", "stale"} { // the return fails after its stop
			ev := h.nextEvent(wid)
			if stop, ok := ev.Data.(contract.WrapperStopEvent); ev.Name != contract.WrapperEventStop || !ok || stop.Reason != reason || !same(stop.HolderName, tc.want) {
				t.Fatalf("last holder %s: event %+v", tc.last, ev)
			}
			if reason == "return" {
				if err := h.e.Wrappers().Report(wid, contract.WrapperStateReport{ChildPID: 300, State: "exited"}); err != nil {
					t.Fatal(err)
				}
			}
		}
		h.waitRelease(sidA)
	}
}

// rejoined registers a wrapper again the way one does after its daemon restarted while a stop of
// reason stopped had ended its claude (config.md §3 WrapperHello).
func rejoined(t *testing.T, h *harness, sid, stopped string) string {
	t.Helper()
	reg, err := h.e.Wrappers().Register(context.Background(), contract.WrapperHello{PID: int64(os.Getpid()), Cwd: h.root,
		Argv: []string{"claude", "--resume", sid}, SessionID: &sid, Stopped: stopped})
	if err != nil {
		t.Fatal(err)
	}
	return reg.WrapperID
}

func leaseRequests(h *harness) int {
	n := 0
	for _, m := range h.r.Sent() {
		if _, ok := m.(*contract.LeaseRequestMsg); ok {
			n++
		}
	}
	return n
}

func queued(h *harness, id string) []WrapperEvent {
	w := h.e.Wrappers()
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]WrapperEvent(nil), w.byID[id].queue...)
}

// The daemon restarted between a return's stop and its restart (agents.md §4.4): the wrapper
// registers again with its session and stopped "return". The new daemon asks no lease for it, and a
// tui grant that brings the session here restarts it.
func TestReturnCutByADaemonRestartRestartsOnTheGrant(t *testing.T) {
	h := newHarness(t)
	h.setResumable(sidA)
	wid := rejoined(t, h, sidA, "return")
	m := h.grantMsg(sidA, 4)
	m.Lease.Kind = contract.RunnerTUI
	h.mustAck(m)
	ev := h.nextEvent(wid)
	if rs, ok := ev.Data.(contract.WrapperRestartEvent); ev.Name != contract.WrapperEventRestart || !ok || rs.SessionID != sidA {
		t.Fatalf("event %+v", ev)
	}
	h.waitState(sidA, contract.HolderIdle)
	h.advance(2*wrapperWait, 250*time.Millisecond)
	settle()
	if left := queued(h, wid); len(left) != 0 || len(h.releases(sidA)) != 0 || leaseRequests(h) != 0 {
		t.Fatalf("events %+v, %d releases, %d lease requests", left, len(h.releases(sidA)), leaseRequests(h))
	}
}

// Without that grant once the router could send it, the terminal gets the stale text; offline it
// waits for the connection first. A wrapper registering again after another stop just has the
// session open again.
func TestReturnCutByADaemonRestartGetsTheStaleText(t *testing.T) {
	h := newHarness(t)
	h.r.SetState(contract.ConnConnecting)
	wid := rejoined(t, h, sidA, "return")
	h.advance(10*time.Second, 250*time.Millisecond)
	if left := queued(h, wid); len(left) != 0 {
		t.Fatalf("events while offline %+v", left)
	}
	h.r.SetState(contract.ConnReady)
	if waited := h.advanceUntil("the stale stop", 250*time.Millisecond, 3*wrapperWait, func() bool { return len(queued(h, wid)) > 0 }); waited < wrapperWait {
		t.Fatalf("stale stop after %v", waited)
	}
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventStop || ev.Data.(contract.WrapperStopEvent) != (contract.WrapperStopEvent{SessionID: sidA, Reason: "stale"}) {
		t.Fatalf("event %+v", ev)
	}
	other := rejoined(t, h, sidB, "stale")
	h.advance(2*wrapperWait, 250*time.Millisecond)
	settle()
	if left, l2 := queued(h, wid), queued(h, other); len(left)+len(l2) != 0 || leaseRequests(h) != 0 || !h.e.Wrappers().attached(sidB) {
		t.Fatalf("events %+v %+v, %d lease requests", left, l2, leaseRequests(h))
	}
}

// registeredUnattachedFirst fails unless sid was registered without a terminal before its first
// lease.release (the router must know no terminal has it before it grants it again).
func registeredUnattachedFirst(t *testing.T, h *harness, sid string) {
	t.Helper()
	release, unattached := -1, -1
	for i, msg := range h.r.Sent() {
		switch v := msg.(type) {
		case *contract.SessionRegisterMsg:
			if v.Session.SessionID == sid && v.Session.Attached == nil && unattached < 0 {
				unattached = i
			}
		case *contract.LeaseReleaseMsg:
			if v.SessionID == sid && release < 0 {
				release = i
			}
		}
	}
	if unattached < 0 || release < 0 || unattached > release {
		t.Fatalf("registration without the terminal at %d, release at %d", unattached, release)
	}
}

// The terminal closes (SIGHUP: its wrapper unregisters) during a short network loss without sleep,
// while this laptop holds the session as tui: the lease is suspended, so the close cannot give it
// back then (terminalClosed needs it held). When the welcome confirms the lease again, it goes back
// as at a close while held: the session is registered without the terminal, then released, so a
// phone prompt reaches this laptop's daemon (modes.md §5.7, §7) instead of waiting for a terminal
// that is gone.
func TestTerminalClosedWhileTheLeaseWasSuspended(t *testing.T) {
	pid := int64(300)
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull,
			Attached: &contract.RegistrationAttached{Kind: "tui", Wrapped: true, PID: &pid}}}
	})
	h.tuiLeases(3)
	wid := h.wrapper(300, sidA)
	l, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "local_resume") // lunafold claude --resume
	if err != nil {
		t.Fatal(err)
	}
	h.r.SetState(contract.ConnConnecting)
	h.e.OnDisconnect()
	if err := h.e.Wrappers().Unregister(wid); err != nil {
		t.Fatal(err)
	}
	settle()
	// The socket is ready once the welcome was handled (wsclient): the registration waits for it.
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{l}})
	settle()
	h.r.SetState(contract.ConnReady)
	h.advanceUntil("the terminal lease released", 250*time.Millisecond, 20*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	rel := h.releases(sidA)[0]
	if rel.Epoch != 3 || rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationNone || rel.Continuation.TurnState != contract.TurnIdle {
		t.Fatalf("release %+v", rel)
	}
	// The lease goes a moment after the message.
	h.waitFor("the terminal lease dropped", func([]contract.Message) bool { _, held := h.leases.Held(sidA); return !held })
	registeredUnattachedFirst(t, h, sidA)
}

// The same for an unwrapped terminal (plain claude): its lease (SessionStart, tui_started) is
// suspended by a network loss, and the claude exits meanwhile, so its live pid leaves
// <cfg>/sessions and no SessionEnd registration reaches the router. When the welcome confirms the
// lease, no terminal has the session and no terminal turn runs: the lease goes back.
func TestUnwrappedTerminalGoneWhileTheLeaseWasSuspended(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
	})
	h.tuiLeases(3)
	l, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_started")
	if err != nil {
		t.Fatal(err)
	}
	h.r.SetState(contract.ConnConnecting)
	h.e.OnDisconnect()
	settle()
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{l}})
	settle()
	h.r.SetState(contract.ConnReady)
	h.advanceUntil("the terminal lease released", 250*time.Millisecond, 20*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	if rel := h.releases(sidA)[0]; rel.Epoch != 3 || rel.Continuation.Needed {
		t.Fatalf("release %+v", rel)
	}
	registeredUnattachedFirst(t, h, sidA)
}

// A confirmed lease whose terminal is still open, or whose terminal turn still runs, stays.
func TestSuspendedTerminalLeaseStaysWhileTheTerminalIsOpen(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(3)
	h.wrapper(300, sidA)
	la, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "local_resume")
	if err != nil {
		t.Fatal(err)
	}
	h.tuiLeases(5)
	lb, err := h.e.RequestLease(context.Background(), sidB, contract.RunnerTUI, "tui_prompt") // a turn runs in a plain claude
	if err != nil {
		t.Fatal(err)
	}
	h.adapter.setTurn(sidB, contract.TurnMidTurn)
	h.r.SetState(contract.ConnConnecting)
	h.e.OnDisconnect()
	settle()
	h.r.SetState(contract.ConnReady)
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{la, lb}})
	h.advance(5*time.Second, 250*time.Millisecond)
	settle()
	if n, m := len(h.releases(sidA)), len(h.releases(sidB)); n != 0 || m != 0 {
		t.Fatalf("released %d and %d times", n, m)
	}
	for _, sid := range []string{sidA, sidB} {
		if _, held := h.leases.Held(sid); !held {
			t.Fatalf("%s not held after the welcome", sid)
		}
	}
}
