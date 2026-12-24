package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// One machine at a time, seen from the device (modes.md §5.2 item 10, §5.4 to §5.6; handoff.md §2; D-402 to
// D-408): no release while the agent lives, one agent per session, none on a lease the router has not
// confirmed, and none left once a lease or the device is gone.

// killed reports whether p got SIGKILL, the only thing that ends an agent of slowStopper(h, -1, false).
func killed(p *fakes.Process) bool { return slices.Contains(p.Signals(), os.Signal(os.Kill)) }

// earlyReleases counts the lease.release that reached the router while such an agent still ran.
func (h *harness) earlyReleases() *atomic.Int32 {
	var early atomic.Int32
	h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) {
		if !killed(h.proc(0)) {
			early.Add(1)
		}
		return nil, nil
	})
	return &early
}

// renewAnswer decides what every lease.renew is answered: ok, not ok, or, with nil, nothing (unavailable).
func (h *harness) renewAnswer(answer func(contract.HeldLease) *bool) {
	h.on(contract.TypeLeaseRenew, func(msg contract.Message) (any, error) {
		res := contract.LeaseRenewResult{Leases: []contract.LeaseRenewal{}}
		for _, l := range msg.(*contract.LeaseRenewMsg).Leases {
			ok := answer(l)
			if ok == nil {
				return nil, contract.NewError(contract.CodeUnavailable, "no answer")
			}
			res.Leases = append(res.Leases, contract.LeaseRenewal{SessionID: l.SessionID, Epoch: l.Epoch, OK: *ok})
		}
		return res, nil
	})
}

func (h *harness) fenceOffline(sid string) {
	h.t.Helper()
	h.r.SetState(contract.ConnDisconnected)
	h.e.OnDisconnect()
	h.advanceUntil("the self-fence", time.Second, 60*time.Second, func() bool { return h.leases.Fenced(sid) })
}

// welcomeWith is a new connection as the socket client makes it: the welcome is handled first, then anything is sent.
func (h *harness) welcomeWith(ls ...contract.Lease) {
	for i := range ls {
		ls[i].Status = contract.LeaseActive
	}
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: append([]contract.Lease{}, ls...)})
	h.r.SetState(contract.ConnReady)
}

// Every lease.release says that the agent is gone (handoff.md §2.1 R6, D-402): here an agent that ignores
// the cancel and its closed input, as a long command can, until it is killed about 12 s later.
func TestEveryReleaseWaitsForTheAgent(t *testing.T) {
	for _, c := range []struct {
		name string
		role contract.DeviceKind
		act  func(h *harness)
	}{
		{"a move right away", contract.DeviceLaptop, func(h *harness) {
			ms := int64(contract.RevokeDeadlineMs)
			h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeBringBack, When: "now", DeadlineMs: &ms})
		}},
		{"a drain", contract.DeviceMachine, func(h *harness) {
			h.mustAck(&contract.DeviceDrainMsg{Reason: "stop", DeadlineMs: contract.RevokeDeadlineMs})
		}},
		{"a stop of the server", contract.DeviceMachine, func(h *harness) {
			go h.e.Sleep(contract.ContinuationShutdown, "shutdown", (contract.MachineStopTimeoutS-5)*time.Second)
		}},
		{"a stop of the daemon", contract.DeviceLaptop, func(h *harness) {
			go h.e.Sleep(contract.ContinuationShutdown, "user", contract.SleepFlushBudgetMs*time.Millisecond)
		}},
		{"a fenced lease that the welcome still lists", contract.DeviceLaptop, func(h *harness) {
			h.fenceOffline(sidA)
			h.welcomeWith(h.lease(sidA, 2, contract.RunnerACP))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, func(d *Deps) { d.Role = c.role })
			slowStopper(h, -1, false)
			early := h.earlyReleases()
			h.ready(sidA, 2)
			h.mustPrompt(sidA, 2, "prm_1", "work")
			h.waitFor("turn", func([]contract.Message) bool { return h.running(sidA) })
			c.act(h)
			h.advanceUntil("lease.release", 250*time.Millisecond, 90*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
			h.waitGone(sidA)
			if early.Load() != 0 {
				t.Fatal("lease.release went out while the agent still ran")
			}
			if rel := h.releases(sidA)[0]; !rel.Continuation.Needed || rel.Continuation.TurnState != contract.TurnMidTurn {
				t.Fatalf("the cut reply is not handed on: %+v", rel.Continuation)
			}
		})
	}
}

// When the budget ends before the agent does, nothing is released: the lease runs out at the router, and
// the next machine waits for that (D-402).
func TestNoReleaseWhenTheAgentOutlastsTheBudget(t *testing.T) {
	h := newHarness(t)
	h.script = func(p *fakes.Process) { serveScripted(p, basic(func(*scripted, rpcIn) {})) }
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "work")
	s := h.e.session(sidA)
	stuck := &agentProc{proc: h.proc(0), exited: make(chan struct{}), id: sidA, s: s} // one that even SIGKILL does not end
	stuck.acp = s.agent.acp
	h.e.mu.Lock()
	h.e.agents[stuck] = struct{}{}
	h.e.mu.Unlock()
	ms := int64(contract.RevokeDeadlineMs)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &ms})
	h.advanceUntil("the session's end", 250*time.Millisecond, 60*time.Second, func() bool { return h.e.session(sidA) == nil })
	if n := len(h.releases(sidA)); n != 0 {
		t.Fatalf("%d lease.release although an agent still runs", n)
	}
	if _, held := h.leases.Lease(sidA); held {
		t.Fatal("the lease is renewed on although nobody drives the session")
	}
	close(stuck.exited)
}

// A new grant of a session starts its agent only once the one of the earlier lease has ended here: two
// would write one conversation (handoff.md §2.2 A3, D-402).
func TestOneAgentPerSessionHere(t *testing.T) {
	h := newHarness(t)
	slowStopper(h, -1, false)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "work")
	h.waitFor("turn", func([]contract.Message) bool { return h.running(sidA) })
	prepared := len(h.agentCalls("PrepareSession"))
	h.mustAck(&contract.LeaseLostMsg{SessionID: sidA, Epoch: 2, Reason: "superseded"})
	h.grant(sidA, 3)
	time.Sleep(100 * time.Millisecond)
	if n := len(h.agentCalls("PrepareSession")); h.spawns() != 1 || n != prepared {
		t.Fatalf("%d agents started and the files prepared %d times while the first agent still ran", h.spawns(), n-prepared)
	}
	h.advanceUntil("the second agent", 250*time.Millisecond, 30*time.Second, func() bool { return h.spawns() > 1 })
	if !killed(h.proc(0)) {
		t.Fatal("the second agent started while the first still ran")
	}
	h.waitFor("session.state of epoch 3", func([]contract.Message) bool {
		st := h.states(sidA)
		return len(st) > 0 && st[len(st)-1].Epoch == 3
	})
}

// No agent starts on a lease the router has not confirmed (modes.md §5.2 item 10, D-404): a grant can have
// been withdrawn since it was sent. Without an answer to the renew nothing starts, with ok it does, with
// ok:false it never does. The same for a new session and for the restart of a terminal's claude.
func TestNoAgentBeforeTheLeaseIsConfirmed(t *testing.T) {
	yes, no := true, false
	for _, what := range []string{"a grant", "a new session", "a terminal's restart"} {
		for _, answer := range []*bool{&yes, &no} {
			name := what + ", then ok"
			if !*answer {
				name = what + ", then ok:false"
			}
			t.Run(name, func(t *testing.T) {
				h := newHarness(t)
				var said atomic.Pointer[bool]
				h.renewAnswer(func(contract.HeldLease) *bool { return said.Load() })
				var started func() bool
				var id string
				switch what {
				case "a grant":
					id = sidA
					h.grant(sidA, 2)
					started = func() bool { return h.spawns() > 0 }
				case "a new session":
					id = "req_1"
					h.mustAck(h.createMsg("req_1", "", "fake:write ran.txt hi"))
					started = func() bool { return h.spawns() > 0 }
				case "a terminal's restart":
					id = sidA
					wid := h.wrapper(300, sidA)
					m := h.grantMsg(sidA, 2)
					m.Lease.Kind = contract.RunnerTUI
					h.mustAck(m)
					if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventStop {
						t.Fatalf("event %+v", ev)
					}
					if err := h.e.Wrappers().Report(wid, contract.WrapperStateReport{ChildPID: 300, State: "exited"}); err != nil {
						t.Fatal(err)
					}
					w := h.e.Wrappers()
					started = func() bool {
						w.mu.Lock()
						defer w.mu.Unlock()
						return slices.ContainsFunc(w.byID[wid].queue, func(ev WrapperEvent) bool { return ev.Name == contract.WrapperEventRestart })
					}
				}
				h.advance(10*time.Second, 250*time.Millisecond)
				if started() {
					t.Fatal("started although the router never answered for the lease")
				}
				if _, held := h.leases.Lease(id); !held {
					t.Fatal("the lease is gone before the answer")
				}
				said.Store(answer)
				if *answer {
					h.advanceUntil("the start", 250*time.Millisecond, 20*time.Second, started)
					return
				}
				h.advanceUntil("the loss", 250*time.Millisecond, 20*time.Second, func() bool { _, held := h.leases.Lease(id); return !held })
				h.advance(10*time.Second, 250*time.Millisecond)
				if started() {
					t.Fatal("started on a lease the router does not know")
				}
				if len(h.releases(id)) != 0 || len(h.createFailures()) != 0 {
					t.Fatalf("a lost lease was answered: %s", h.summary())
				}
			})
		}
	}
}

// A grant or a session.create that this device does not take, since it has ended that epoch, is answered with
// an error, never with an ack: the router would take the session for driven and wait until the lease ran out
// (modes.md §5.4).
func TestARefusedGrantIsAnsweredWithAnError(t *testing.T) {
	h := newHarness(t)
	g := h.grant(sidA, 2)
	h.waitState(sidA, contract.HolderIdle)
	h.e.OnDisconnect()
	h.welcomeWith() // the router did not hear the ack: its welcome lists nothing, and the grant comes again
	h.waitGone(sidA)
	_, err := h.deliver(g)
	if cur, ok := currentEpoch(err); !contract.IsCode(err, contract.CodeStaleEpoch) || !ok || cur != 2 {
		t.Fatalf("the grant was answered %v", err)
	}
	h.ready(sidA, 3)

	m := h.createMsg("req_1", "", "hi")
	l := m.Lease
	l.SessionID = "req_1"
	h.leases.Grant(l)
	h.leases.Lost("req_1", l.Epoch) // as a process that starts again reads it in leases.json
	_, err = h.deliver(m)
	if cur, ok := currentEpoch(err); !contract.IsCode(err, contract.CodeStaleEpoch) || !ok || cur != l.Epoch || h.spawns() != 2 {
		t.Fatalf("the session.create was answered %v; %d agents", err, h.spawns())
	}
}

// A session.create that comes again carries a newer lease (stream.md §5, D-405): the attempt goes on under
// it, whether it still installs the agent or waits for the answer to the registration of the session it
// made. One agent, one session, one prompt.
func TestACreateGoesOnUnderTheNewestLease(t *testing.T) {
	again := func(h *harness, m *contract.SessionCreateMsg) {
		n := *m
		n.Lease.Epoch++
		h.mustAck(&n)
	}
	check := func(t *testing.T, h *harness) {
		t.Helper()
		sid := h.registrations()[0].Session.SessionID
		h.waitEvent(sid, contract.EventTurnEnded, nil)
		h.waitState(sid, contract.HolderIdle)
		for _, st := range h.states(sid) {
			if st.Epoch != 2 {
				t.Fatalf("session.state under epoch %d; the router granted 2 last", st.Epoch)
			}
		}
		if ep, ok := h.leases.Held(sid); !ok || ep != 2 {
			t.Fatalf("the lease held is epoch %d (%v)", ep, ok)
		}
		if n, p := h.spawns(), h.received(0, "session/prompt"); n != 1 || p != 1 || len(h.createFailures()) != 0 {
			t.Fatalf("%d agents, %d prompts, sent: %s", n, p, h.summary())
		}
	}
	t.Run("installing", func(t *testing.T) {
		var prepared atomic.Int32
		install := make(chan struct{})
		h := newHarness(t, func(d *Deps) { d.Prepare = func(context.Context) error { prepared.Add(1); <-install; return nil } })
		m := h.createMsg("req_7", "", "fake:echo hi")
		h.mustAck(m)
		h.waitFor("the install", func([]contract.Message) bool { return prepared.Load() == 1 })
		again(h, m)
		close(install)
		h.waitFor("the registration", func([]contract.Message) bool { return len(h.registrations()) == 1 })
		check(t, h)
	})
	t.Run("made already", func(t *testing.T) {
		h := newHarness(t)
		var lost atomic.Bool
		h.on(contract.TypeSessionRegister, func(msg contract.Message) (any, error) {
			if !lost.Load() {
				return nil, contract.NewError(contract.CodeUnavailable, "connection closed") // it never arrived
			}
			return contract.SessionRegisterResult{SessionID: msg.(*contract.SessionRegisterMsg).Session.SessionID, Created: true}, nil
		})
		m := h.createMsg("req_7", "", "fake:echo hi")
		h.mustAck(m)
		h.waitFor("the first registration", func([]contract.Message) bool { return len(h.registrations()) >= 1 })
		again(h, m)
		lost.Store(true)
		n := len(h.registrations())
		h.advanceUntil("registered again", 250*time.Millisecond, 20*time.Second, func() bool { return len(h.registrations()) > n })
		if r, ok := h.registrations()[n].Session.RequestID.Get(); !ok || r != "req_7" {
			t.Fatalf("registration %+v", h.registrations()[n].Session)
		}
		check(t, h)
	})
}

// The router names the lease of a new session by the request until the session's registration reached it.
// When the connection drops in between, the welcome lists the request, and the session goes on (D-405).
func TestADropBeforeTheRegistrationKeepsTheNewSession(t *testing.T) {
	for _, known := range []string{"the registration was lost", "only its answer was lost"} {
		t.Run(known, func(t *testing.T) {
			h := newHarness(t)
			var up atomic.Bool
			h.on(contract.TypeSessionRegister, func(msg contract.Message) (any, error) {
				if !up.Load() {
					h.r.SetState(contract.ConnDisconnected)
					h.e.OnDisconnect()
					return nil, contract.NewError(contract.CodeUnavailable, "connection closed")
				}
				return contract.SessionRegisterResult{SessionID: msg.(*contract.SessionRegisterMsg).Session.SessionID}, nil
			})
			h.mustAck(h.createMsg("req_9", "", "fake:write ran.txt hi"))
			h.waitFor("the registration", func([]contract.Message) bool { return len(h.registrations()) == 1 })
			sid := h.registrations()[0].Session.SessionID
			h.waitFor("the drop", func([]contract.Message) bool { return h.r.State() == contract.ConnDisconnected })
			h.advance(2*time.Second, 250*time.Millisecond)
			if h.received(0, "session/prompt") != 0 {
				t.Fatal("the prompt ran while the device was offline")
			}
			name := "req_9"
			if known == "only its answer was lost" {
				name = sid
			}
			if held := h.leases.HeldForHello(); !slices.Contains(held, contract.HeldLease{SessionID: name, Epoch: 1}) {
				t.Fatalf("hello.held %v does not name %s", held, name)
			}
			// The router answers a renew only for the name it knows: the session's once it is registered.
			h.renewAnswer(func(l contract.HeldLease) *bool {
				ok := l.SessionID == name || l.SessionID == sid && len(h.registrations()) > 1
				return &ok
			})
			up.Store(true)
			l := h.lease(name, 1, contract.RunnerACP)
			h.welcomeWith(l)
			h.advanceUntil("the reply", 250*time.Millisecond, 20*time.Second, func() bool { return h.hasEvent(sid, contract.EventTurnEnded, nil) })
			if data, err := os.ReadFile(filepath.Join(h.root, "new/dir/ran.txt")); err != nil || string(data) != "hi" {
				t.Fatalf("ran.txt = %q, %v", data, err)
			}
			if h.spawns() != 1 || h.received(0, "session/prompt") != 1 || len(h.releases("req_9"))+len(h.releases(sid)) != 0 {
				t.Fatalf("%d agents, sent: %s", h.spawns(), h.summary())
			}
		})
	}
}

// A new session that lost its lease while the agent software was still being installed starts nothing: the
// router may have given its prompt to another machine (D-405). Nothing is answered, and the request may
// come back.
func TestACreateThatLostItsLeaseStartsNothing(t *testing.T) {
	for _, how := range []string{"lease.lost", "replaced", "not in the welcome", "fenced", "given back"} {
		t.Run(how, func(t *testing.T) {
			var prepared atomic.Int32
			install := make(chan struct{})
			h := newHarness(t, func(d *Deps) {
				d.Role = contract.DeviceMachine
				d.Prepare = func(context.Context) error { prepared.Add(1); <-install; return nil }
			})
			m := h.createMsg("req_7", "", "fake:write ran.txt deployed")
			h.mustAck(m)
			h.waitFor("the install", func([]contract.Message) bool { return prepared.Load() == 1 })
			switch how {
			case "lease.lost":
				h.mustAck(&contract.LeaseLostMsg{SessionID: "req_7", Epoch: 1, Reason: "superseded"})
			case "replaced":
				h.e.OnReplaced()
			case "not in the welcome":
				h.e.OnDisconnect()
				h.welcomeWith()
			case "fenced":
				h.fenceOffline("req_7")
				h.welcomeWith()
			case "given back":
				ms := int64(contract.RevokeDeadlineMs)
				h.mustAck(&contract.LeaseRevokeMsg{SessionID: "req_7", Epoch: 1, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &ms})
				h.waitRelease("req_7")
			}
			h.waitFor("the lease's end", func([]contract.Message) bool { _, ok := h.leases.Lease("req_7"); return !ok })
			close(install)
			h.advanceUntil("the attempt's end", 250*time.Millisecond, 20*time.Second, func() bool { return !h.e.creatingNow("req_7") })
			if h.spawns() != 0 || len(h.registrations())+len(h.createFailures()) != 0 {
				t.Fatalf("%d agents started without a lease; sent: %s", h.spawns(), h.summary())
			}
			// The request comes back here: it starts anew, once.
			m.Lease.Epoch = 2
			h.mustAck(m)
			ran := filepath.Join(h.root, "new/dir/ran.txt")
			h.advanceUntil("the prompt", 250*time.Millisecond, 20*time.Second, func() bool { _, err := os.Stat(ran); return err == nil })
			if h.spawns() != 1 || h.received(0, "session/prompt") != 1 {
				t.Fatalf("%d agents, sent: %s", h.spawns(), h.summary())
			}
		})
	}
}

// A new session whose lease goes back while its agent starts (the lid closes, the owner picks another machine,
// the server stops) goes on to the next machine: the end of that agent is no failure of the request (D-405).
func TestANewSessionThatGoesBackWhileItStartsDoesNotFail(t *testing.T) {
	for _, how := range []string{"the lid closes", "another machine", "the server stops"} {
		t.Run(how, func(t *testing.T) {
			h := newHarness(t, func(d *Deps) {
				if how == "the server stops" {
					d.Role = contract.DeviceMachine
				}
			})
			asked := make(chan struct{})
			h.script = func(p *fakes.Process) {
				serveScripted(p, func(s *scripted, m rpcIn) {
					if m.Method == "session/new" {
						close(asked) // the real agent takes seconds here
						return
					}
					basic(func(*scripted, rpcIn) {})(s, m)
				})
			}
			h.mustAck(h.createMsg("req_1", "", "hi"))
			<-asked
			switch how {
			case "the lid closes":
				go h.e.Sleep(contract.ContinuationSleep, "system_sleep", contract.SleepFlushBudgetMs*time.Millisecond)
			case "the server stops":
				go h.e.Sleep(contract.ContinuationShutdown, "shutdown", (contract.MachineStopTimeoutS-5)*time.Second)
			default:
				ms := int64(contract.RevokeDeadlineMs)
				h.mustAck(&contract.LeaseRevokeMsg{SessionID: "req_1", Epoch: 1, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &ms})
			}
			h.advanceUntil("the end of the attempt", 250*time.Millisecond, time.Minute, func() bool {
				return len(h.releases("req_1"))+len(h.createFailures()) > 0 && !h.e.creatingNow("req_1")
			})
			if len(h.releases("req_1")) != 1 || len(h.createFailures()) != 0 {
				t.Fatalf("sent: %s", h.summary())
			}
		})
	}
}

// The program of an agent is there a moment before the engine lists it. A handoff that looks for the session's agents in that
// moment sees none: the new one ends by itself, and lease.release does not wait for it. The same holds for a new session.
func TestAnAgentThatWasNotListedYetEndsByItself(t *testing.T) {
	for _, id := range []string{sidA, "req_1"} {
		t.Run(id, func(t *testing.T) {
			h := newHarness(t)
			never := make(chan struct{})
			t.Cleanup(func() { close(never) })
			h.script = func(p *fakes.Process) {
				serveScripted(p, func(*scripted, rpcIn) { <-never }) // it hangs in its first request
			}
			spawning, hold := make(chan struct{}), make(chan struct{})
			h.adapter.SpawnFunc = func(ctx context.Context, o contract.SpawnOptions) (contract.AgentProcess, error) {
				close(spawning)
				<-hold
				return h.spawn(ctx, o)
			}
			if id == sidA {
				h.grant(sidA, 1)
			} else {
				h.mustAck(h.createMsg(id, "", "hi"))
			}
			<-spawning
			ms := int64(contract.RevokeDeadlineMs)
			h.mustAck(&contract.LeaseRevokeMsg{SessionID: id, Epoch: 1, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &ms})
			settle() // the look for agents that finds none
			close(hold)
			h.waitFor("SIGKILL", func([]contract.Message) bool { return h.spawns() == 1 && killed(h.proc(0)) })
			h.waitRelease(id)
		})
	}
	t.Run("in place of one that ended", func(t *testing.T) {
		save := &heldSave{began: make(chan struct{}), gate: make(chan struct{})}
		h := newHarness(t, func(d *Deps) {
			d.Timing.AgentExitWait = 300 * time.Millisecond
			save.AgentState = d.Agent.(*fakes.AgentState)
			d.Agent = save
		})
		firstStopsReading(h)
		h.ready(sidA, 2)
		h.mustPrompt(sidA, 2, "prm_1", "x")
		p := h.proc(0)
		t.Cleanup(func() { p.Exit(nil) })
		never := make(chan struct{})
		t.Cleanup(func() { close(never) })
		laterAgents(h, never)
		spawning, hold := make(chan struct{}), make(chan struct{})
		h.adapter.SpawnFunc = func(ctx context.Context, o contract.SpawnOptions) (contract.AgentProcess, error) {
			close(spawning)
			<-hold
			return h.spawn(ctx, o)
		}
		h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
		agentEnded(t, h, p)
		<-spawning
		ms := int64(contract.RevokeDeadlineMs)
		h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &ms})
		<-save.began // the release has looked for agents, and looks once more before it goes out
		close(hold)
		h.waitFor("the new agent", func([]contract.Message) bool { return h.spawns() == 2 })
		settle()
		close(save.gate)
		h.waitFor("SIGKILL", func([]contract.Message) bool { return killed(h.proc(1)) })
		h.waitRelease(sidA)
	})
}

// heldSave is an agent state whose FlushSession says that it began and waits for gate.
type heldSave struct {
	*fakes.AgentState
	began, gate chan struct{}
}

func (a *heldSave) FlushSession(ctx context.Context, sid string, epoch int64) (contract.FlushResult, error) {
	close(a.began)
	<-a.gate
	return a.AgentState.FlushSession(ctx, sid, epoch)
}

// A grant or a new session that was on its way when the lid closed starts no agent, which would sleep at its
// work and go on at the wake beside the next holder's (D-185, D-402): it goes back as it came. The first grant
// here is just being recorded when the lid closes, the other one and the new session come after that.
func TestALeaseThatCrossesTheSleepStartsNoAgent(t *testing.T) {
	h := newHarness(t)
	slowStopper(h, -1, false) // the announced sleep waits 12 s for this one
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "work")
	h.waitFor("the turn", func([]contract.Message) bool { return h.running(sidA) })
	slept := make(chan struct{})
	var lid sync.Once
	h.leases.Watch(func(contract.LeaseChange) {
		lid.Do(func() {
			go func() {
				defer close(slept)
				h.e.Sleep(contract.ContinuationSleep, "system_sleep", contract.SleepFlushBudgetMs*time.Millisecond)
			}()
			for h.e.Awake() {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(20 * time.Millisecond) // the sleep would list this lease now
		})
	})
	cut := contract.Continuation{Needed: true, Reason: contract.ContinuationBringBack, TurnState: contract.TurnMidTurn}
	h.grant(sidB, 2, withContinuation(cut))
	h.grant(sidC, 2, withContinuation(cut))
	h.mustAck(h.createMsg("req_1", "", "hi"))
	for _, sid := range []string{sidB, sidC} {
		if rel := h.waitRelease(sid); rel.Continuation.Reason != cut.Reason || !rel.Continuation.Needed {
			t.Errorf("the grant went back with %+v", rel.Continuation)
		}
	}
	h.waitRelease("req_1")
	h.advanceUntil("the end of the sleep's work", 250*time.Millisecond, 30*time.Second, func() bool {
		select {
		case <-slept:
			return true
		default:
			return false
		}
	})
	if h.spawns() != 1 || len(h.createFailures()) != 0 {
		t.Fatalf("%d agents, sent: %s", h.spawns(), h.summary())
	}
}

// A computer that starts again gets the create of a session it made before: it registers that session under
// the newer lease and gives it back, since no agent of it runs here; the next grant reads in the transcript
// whether the prompt ran (D-405, handoff.md §11 rule 1).
func TestACreateMadeByAnEarlierProcessIsGivenBack(t *testing.T) {
	h := newHarness(t)
	if err := h.e.saveCreate(createRecord{RequestID: "req_3", SessionID: sidB, SpaceID: spaceID, Cwd: "new/dir"}); err != nil {
		t.Fatal(err)
	}
	m := h.createMsg("req_3", "", "fake:write ran.txt twice")
	m.Lease.Epoch = 4
	h.mustAck(m)
	rel := h.waitRelease(sidB)
	if rel.Epoch != 4 || !rel.Continuation.Needed || rel.Continuation.TurnState != contract.TurnUnknown {
		t.Fatalf("release %+v", rel)
	}
	if regs := h.registrations(); len(regs) == 0 || regs[0].Session.SessionID != sidB {
		t.Fatalf("not registered first: %s", h.summary())
	}
	if h.spawns() != 0 {
		t.Fatal("an agent started for a session.create that was carried out before")
	}
}

// StopForGood ends every agent before it returns (modes.md §5.5, D-406), also a reply that the agent went on
// with by itself after a move, which nothing ended before, and interrupts the wrapped terminals.
func TestStopForGoodEndsEveryAgent(t *testing.T) {
	var ls *lostSyncer
	h := newHarness(t, withLostSyncer(&ls))
	h.tuiLeases(5)
	wid := h.wrapper(200, sidB)
	if _, err := h.e.RequestLease(context.Background(), sidB, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	h.adapter.setTurn(sidB, contract.TurnMidTurn)
	h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn}))
	h.waitFor("resume", func([]contract.Message) bool { return h.spawns() == 1 && h.received(0, "session/resume") == 1 })
	settle()
	h.clk.Advance(time.Second)
	line := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + sidA + `","update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"continuing"}}}}` + "\n"
	if _, err := h.proc(0).AgentOut().Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	h.waitEvent(sidA, contract.EventTurnStarted, nil)

	h.r.SetState(contract.ConnDisconnected) // the close for good
	h.e.OnDisconnect()
	stopped := make(chan struct{})
	go func() {
		h.e.StopForGood()
		close(stopped)
	}()
	h.advanceUntil("StopForGood", 250*time.Millisecond, 14*time.Second, func() bool {
		select {
		case <-stopped:
			return true
		default:
			return false
		}
	})
	if !h.agentExited() || h.received(0, "session/cancel") != 1 {
		t.Fatalf("agent gone: %v, session/cancel %d times", h.agentExited(), h.received(0, "session/cancel"))
	}
	if ev := h.nextEvent(wid); ev.Name != contract.WrapperEventInterrupt {
		t.Fatalf("the wrapped terminal got %+v", ev)
	}
	if h.leases.Count() != 0 {
		t.Fatalf("%d leases", h.leases.Count())
	}
	// The session ends beside its agent's stop, which StopForGood waits for: it can be listed a moment longer.
	h.waitFor("the session's end", func([]contract.Message) bool { return len(h.e.Sessions()) == 0 })
	if calls := ls.calls(); len(calls) == 0 || calls[len(calls)-1].Until.IsZero() {
		t.Fatalf("the file sync heard %+v", calls)
	}
	// Nothing starts here any more.
	h.r.SetState(contract.ConnReady)
	h.mustAck(h.createMsg("req_1", "", "hi"))
	h.advanceUntil("the attempt's end", 250*time.Millisecond, 20*time.Second, func() bool { return !h.e.creatingNow("req_1") })
	h.mu.Lock()
	procs := slices.Clone(h.procs)
	h.mu.Unlock()
	for _, p := range procs {
		select {
		case <-waitDone(p):
		case <-time.After(waitMax):
			t.Fatal("an agent runs on a device that was stopped for good")
		}
	}
}

// An agent whose session is not there yet ends too, and one that is being spawned at that moment is killed
// as soon as it is there: the program ends next.
func TestStopForGoodEndsAnAgentThatIsStarting(t *testing.T) {
	t.Run("a new session's", func(t *testing.T) {
		h := newHarness(t)
		asked := make(chan struct{})
		h.script = func(p *fakes.Process) {
			serveScripted(p, func(s *scripted, m rpcIn) {
				if m.Method == "session/new" {
					close(asked) // and never answers
					return
				}
				basic(func(*scripted, rpcIn) {})(s, m)
			})
		}
		h.mustAck(h.createMsg("req_1", "", "hi"))
		<-asked
		h.e.StopForGood()
		if !h.agentExited() {
			t.Fatal("the agent of a new session runs on")
		}
	})
	t.Run("one being spawned", func(t *testing.T) {
		h := newHarness(t)
		h.script = func(p *fakes.Process) { serveScripted(p, basic(func(*scripted, rpcIn) {})) }
		spawning, hold := make(chan struct{}), make(chan struct{})
		h.adapter.SpawnFunc = func(ctx context.Context, o contract.SpawnOptions) (contract.AgentProcess, error) {
			close(spawning)
			<-hold
			return h.spawn(ctx, o)
		}
		h.grant(sidA, 2)
		<-spawning
		h.e.StopForGood()
		close(hold)
		h.waitFor("SIGKILL", func([]contract.Message) bool { return h.spawns() == 1 && killed(h.proc(0)) })
	})
}

// At the self-fence the reply of a wrapped terminal is interrupted, once, and the banner says why (modes.md
// §5.5, D-402): 15 s later another machine may run the session. The loss that follows interrupts nothing
// again and says nothing new, and a lease the welcome still lists goes back with the cut reply, to go on where it stopped.
func TestTheCutInterruptsAWrappedTerminal(t *testing.T) {
	for _, listed := range []bool{false, true} {
		name := "then lost"
		if listed {
			name = "then listed"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.tuiLeases(3)
			wid := h.wrapper(200, sidA)
			if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
				t.Fatal(err)
			}
			h.adapter.setTurn(sidA, contract.TurnMidTurn)
			h.fenceOffline(sidA)
			var got []string
			take := func(n int) { // n events, and what comes after them
				for {
					wait := waitMax
					if len(got) >= n {
						wait = 100 * time.Millisecond
					}
					ctx, cancel := context.WithTimeout(context.Background(), wait)
					ev, err := h.e.Wrappers().Next(ctx, wid)
					cancel()
					if err != nil {
						return
					}
					got = append(got, string(ev.Name))
				}
			}
			take(2)
			if want := []string{string(contract.WrapperEventInterrupt), string(contract.WrapperEventLeaseLost)}; !slices.Equal(got, want) {
				t.Fatalf("at the fence the terminal got %v, want %v", got, want)
			}
			got = nil
			if listed {
				var early atomic.Bool
				h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) {
					early.Store(h.e.turnState(sidA) != contract.TurnIdle)
					return nil, nil
				})
				h.welcomeWith(h.lease(sidA, 3, contract.RunnerTUI))
				h.advance(time.Second, 250*time.Millisecond)
				h.adapter.setTurn(sidA, contract.TurnIdle) // the agent ends the interrupted reply
				h.advanceUntil("lease.release", 250*time.Millisecond, 10*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
				c := h.releases(sidA)[0].Continuation
				if early.Load() || !c.Needed || c.Reason != contract.ContinuationSelfFence || c.TurnState != contract.TurnMidTurn || c.CutAt == nil {
					t.Fatalf("released before the reply ended: %v; continuation %+v", early.Load(), c)
				}
				return
			}
			h.welcomeWith()
			h.advance(20*time.Second, 250*time.Millisecond)
			if _, held := h.leases.Lease(sidA); held {
				t.Fatal("the lease is not lost")
			}
			take(0)
			if len(got) != 0 {
				t.Fatalf("at the loss after the fence the terminal got %v, want nothing", got)
			}
		})
	}
}

// The welcome can take 15 s on a bad network. The lease's rest counts from the hello, so an agent that needs
// its longest stop is still gone when the router ends the lease (modes.md §5.5).
func TestALateWelcomeDoesNotMoveTheFence(t *testing.T) {
	h := newHarness(t)
	slowStopper(h, -1, false)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "work")
	h.waitFor("the turn", func([]contract.Message) bool { return h.running(sidA) })
	h.r.SetState(contract.ConnDisconnected)
	h.e.OnDisconnect()
	h.advance(time.Second, 250*time.Millisecond)
	end := h.leases.LastAck(sidA).Add(contract.LeaseTtlMs * time.Millisecond)
	h.leases.HelloSent()
	asked := h.clk.Now()
	h.advance(14*time.Second, 250*time.Millisecond)
	l := h.lease(sidA, 2, contract.RunnerACP)
	l.Status, l.ExpiresAt = contract.LeaseActive, end.UnixMilli()
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: asked.UnixMilli(), Leases: []contract.Lease{l}})
	h.advanceUntil("the agent's end", 250*time.Millisecond, 3*time.Minute, func() bool { return killed(h.proc(0)) })
	if over := h.clk.Now().Sub(end); over > 0 {
		t.Fatalf("the agent ended %v after the router's end of the lease", over)
	}
}

// A terminal takes a session whose agent the daemon still stops: the terminal goes on once that is gone
// (handoff.md §10), or when its hook cannot wait any longer.
func TestATerminalWaitsForTheAgentHere(t *testing.T) {
	h := newHarness(t)
	slowStopper(h, -1, false)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "work")
	h.waitFor("the turn", func([]contract.Message) bool { return h.running(sidA) })
	h.tuiLeases(3) // the router did not hear of the turn yet
	done := make(chan bool, 1)
	go func() {
		_, _ = h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt")
		done <- killed(h.proc(0))
	}()
	h.advanceUntil("the terminal's lease", 250*time.Millisecond, 20*time.Second, func() bool { return len(done) == 1 })
	if !<-done {
		t.Fatal("the terminal goes on while the daemon's agent still works")
	}
}

// A lease that this device fenced itself and the router still has goes back once the router has what the
// agent said in between: the next holder gets the session in the same moment (modes.md §5.5).
func TestAFencedReleaseSendsTheConversationFirst(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	h.agent.FlushResults[sidA] = contract.FlushResult{AgentSeq: 55, Transcript: &contract.TranscriptRef{Version: 77, Size: 9}}
	released := make(chan int, 1)
	h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) {
		released <- len(h.agentCalls("FlushSession"))
		return nil, nil
	})
	h.fenceOffline(sidA)
	h.welcomeWith(h.lease(sidA, 2, contract.RunnerACP))
	rel := h.waitRelease(sidA)
	if n := <-released; n != 1 || rel.ResumeFrom.AgentSeq != 55 || rel.ResumeFrom.Transcript == nil || rel.ResumeFrom.Transcript.Version != 77 || !rel.Continuation.Needed {
		t.Fatalf("%d flushes before the release %+v", n, rel)
	}
}

// The welcome comes in the moment of the fence, before the session heard that its lease ended: its reply still counts as
// cut, and goes on at the next holder.
func TestAWelcomeInTheMomentOfTheFence(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	// As OnWelcome does it for a lease that is fenced; the session's own part of the fence did not run yet.
	go h.e.releaseSelfFenced(h.lease(sidA, 2, contract.RunnerACP))
	if c := h.waitRelease(sidA).Continuation; !c.Needed || c.Reason != contract.ContinuationSelfFence || c.TurnState != contract.TurnMidTurn || c.TurnID == nil {
		t.Fatalf("continuation %+v", c)
	}
}

// A prompt that waits for the connection when the lease goes never reaches the agent: the session's next
// holder runs it.
func TestAPromptWhoseLeaseWentNeverReachesTheAgent(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.r.SetState(contract.ConnDisconnected)
	d, err := h.prompt(sidA, 2, "prm_1", "fake:write ran.txt hi")
	if err != nil {
		t.Fatal(err)
	}
	h.waitFor("the turn", func([]contract.Message) bool { return h.running(sidA) })
	h.welcomeWith()
	h.waitGone(sidA)
	ctx, cancel := context.WithTimeout(context.Background(), waitMax)
	defer cancel()
	if _, err := d.Wait(ctx); !contract.IsCode(err, contract.CodeInvalidState) || h.received(0, "session/prompt") != 0 {
		t.Fatalf("the prompt was answered with %v; the agent got it %d times", err, h.received(0, "session/prompt"))
	}
}

// A session that was fenced offline and is not in the welcome is over here: not known, not busy (modes.md
// §5.5). It stayed for ever, and a cloud machine never went idle.
func TestFencedThenLostEndsTheSession(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	h.fenceOffline(sidA)
	h.welcomeWith()
	h.waitGone(sidA)
	h.waitFor("not busy", func([]contract.Message) bool { return !h.e.Busy() })
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released a lost lease")
	}
	h.ready(sidA, 3)
}

// What the file sync hears of a lost lease (modes.md §5.5, D-407, D-408): once that the agent may still
// write, and once since when it is gone; only the end of the last reply when that was over; nothing when
// none ran since the last acknowledged renew. A fence and the loss after it are one loss. The same for a
// session that a terminal runs.
func TestTheFileSyncHearsALossOnce(t *testing.T) {
	oneLoss := func(t *testing.T, h *harness, ls *lostSyncer) []fakes.LeaseLostCall {
		t.Helper()
		h.fenceOffline(sidA)
		h.advanceUntil("the report of the end", 250*time.Millisecond, 20*time.Second, func() bool {
			calls := ls.calls()
			return len(calls) > 0 && !calls[len(calls)-1].Until.IsZero()
		})
		n := len(ls.calls())
		h.advance(time.Hour, 30*time.Second) // the network is away for an hour
		h.welcomeWith()
		h.advance(10*time.Second, 250*time.Millisecond)
		return ls.expect(t, n)
	}
	t.Run("a running reply", func(t *testing.T) {
		var ls *lostSyncer
		h := newHarness(t, withLostSyncer(&ls))
		h.ready(sidA, 2)
		h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
		calls := oneLoss(t, h, ls)
		if len(calls) != 2 || !calls[0].Until.IsZero() || !calls[1].Until.After(calls[1].LastAck.Add(44*time.Second)) || calls[1].Until.After(calls[1].LastAck.Add(time.Minute)) {
			t.Fatalf("calls %+v, want one while the agent may write and one with its end", calls)
		}
	})
	t.Run("a reply that a new agent takes over from one that crashed", func(t *testing.T) {
		var ls *lostSyncer
		h := newHarness(t, withLostSyncer(&ls))
		h.ready(sidA, 2)
		resumes := make(chan struct{})
		h.mu.Lock()
		h.script = func(p *fakes.Process) { // it reads a long conversation, and may go on with the reply at any moment
			serveScripted(p, func(s *scripted, m rpcIn) {
				if m.Method == "session/resume" {
					close(resumes)
					return
				}
				basic(nil)(s, m)
			})
		}
		h.mu.Unlock()
		h.mustPrompt(sidA, 2, "prm_1", "fake:crash")
		select {
		case <-resumes:
		case <-time.After(waitMax):
			t.Fatal("no new agent resumed the session")
		}
		calls := oneLoss(t, h, ls)
		if len(calls) != 2 || !calls[0].Until.IsZero() || !calls[1].Until.After(calls[1].LastAck.Add(44*time.Second)) || calls[1].Until.After(calls[1].LastAck.Add(time.Minute)) {
			t.Fatalf("calls %+v, want one while the agent may write and one with its end", calls)
		}
	})
	t.Run("a reply that was over", func(t *testing.T) {
		var ls *lostSyncer
		h := newHarness(t, withLostSyncer(&ls))
		h.ready(sidA, 2)
		h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 300")
		h.r.SetState(contract.ConnDisconnected) // no renew is acknowledged any more; the reply runs on
		h.clk.Advance(5 * time.Second)
		h.waitFor("the reply's end", func([]contract.Message) bool { return !h.running(sidA) })
		end := h.clk.Now()
		if calls := oneLoss(t, h, ls); len(calls) != 1 || !calls[0].Until.Equal(end) {
			t.Fatalf("calls %+v, want one with the reply's end %v", calls, end)
		}
	})
	t.Run("no reply since the last renew", func(t *testing.T) {
		var ls *lostSyncer
		h := newHarness(t, withLostSyncer(&ls))
		h.ready(sidA, 2)
		h.mustPrompt(sidA, 2, "prm_1", "fake:echo hi")
		h.waitEvent(sidA, contract.EventTurnEnded, nil)
		h.clk.Advance(20 * time.Second)
		h.waitFor("a later renew", func([]contract.Message) bool { return h.leases.LastAck(sidA).Equal(h.clk.Now()) })
		h.mustAck(&contract.LeaseLostMsg{SessionID: sidA, Epoch: 2, Reason: "expired"})
		h.waitGone(sidA)
		ls.expect(t, 0)
	})
	for _, how := range []string{"a prompt's lease", "a return's lease"} {
		t.Run("a terminal, "+how, func(t *testing.T) {
			var ls *lostSyncer
			h := newHarness(t, withLostSyncer(&ls), func(d *Deps) {
				d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
					UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
			})
			if how == "a prompt's lease" {
				h.tuiLeases(3)
				if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
					t.Fatal(err)
				}
			} else {
				h.wrapper(300, sidA)
				m := h.grantMsg(sidA, 3)
				m.Lease.Kind = contract.RunnerTUI
				h.mustAck(m)
				h.advanceUntil("the return", 250*time.Millisecond, time.Minute, func() bool { return len(h.states(sidA)) > 0 })
			}
			h.adapter.setTurn(sidA, contract.TurnMidTurn) // the agent works on, whatever happens
			calls := oneLoss(t, h, ls)
			if len(calls) != 2 || !calls[0].Until.IsZero() {
				t.Fatalf("calls %+v, want one while the agent may write and one with the end", calls)
			}
			// The fence is 45 s after the last ack; a reply that goes on counts until acpCancelWaitMs later.
			if d := calls[1].Until.Sub(calls[1].LastAck); d < 49*time.Second || d > 55*time.Second {
				t.Fatalf("until is %v after the last acknowledged renew", d)
			}
		})
	}
	t.Run("a terminal whose reply was over", func(t *testing.T) {
		var ls *lostSyncer
		h := newHarness(t, withLostSyncer(&ls), func(d *Deps) {
			d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj",
				UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
		})
		h.tuiLeases(3)
		if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
			t.Fatal(err)
		}
		h.adapter.setTranscript(t, sidA)
		h.adapter.setTurn(sidA, contract.TurnIdle)
		end := t0.Add(7 * time.Second)
		if err := os.Chtimes(h.adapter.files[sidA], end, end); err != nil {
			t.Fatal(err)
		}
		if calls := oneLoss(t, h, ls); len(calls) != 1 || !calls[0].Until.Equal(end) {
			t.Fatalf("calls %+v, want one with the end of the last reply, %v", calls, end)
		}
	})
}
