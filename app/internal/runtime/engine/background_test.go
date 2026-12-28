package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// These tests run a device without sessions of our own (config.md §3).

func off(d *Deps) { d.BackgroundOnly = true }

// authAsked counts the questions whether the agent is signed in.
type authAsked struct {
	*tAdapter
	n atomic.Int32
}

func (a *authAsked) AuthStatus(ctx context.Context) (contract.AgentAuthStatus, error) {
	a.n.Add(1)
	return a.tAdapter.AuthStatus(ctx)
}

// Whatever the hub sends for a session of our own is refused, since a message that nobody handles is acked, and nothing
// changes: also not a terminal whose session comes back in the middle of a reply, which a grant would stop and start.
func TestEveryOrderIsRefusedWithoutSessions(t *testing.T) {
	h := newHarness(t, off)
	h.tuiLeases(3)
	h.setResumable(sidA)
	wid := h.wrapper(300, sidA)
	if _, err := h.e.RequestLease(t.Context(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	before := len(queued(h, wid))

	cut := withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn})
	tui := func(m *contract.LeaseGrantedMsg) { m.Lease.Kind = contract.RunnerTUI }
	orders := []contract.Message{
		h.createMsg("0198c0de-0000-7000-8000-0000000000c1", "", "go"),
		h.grantMsg(sidB, 5), h.grantMsg(sidB, 5, tui), h.grantMsg(sidA, 5, cut), h.grantMsg(sidA, 5, tui), h.grantMsg(sidA, 5, tui, cut),
		&contract.SessionPromptMsg{SessionID: sidA, Epoch: 3, Prompt: contract.QueuedPrompt{PromptID: "prm_1", Content: []contract.PromptContentBlock{contract.TextBlock("go")}}},
		&contract.SessionSetModeMsg{SessionID: sidA, Epoch: 3, AgentModeID: "plan"},
		&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 3, RequestID: "req_1", Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"cancelled"}`)},
		&contract.SessionElicitationResponseMsg{SessionID: sidA, Epoch: 3, RequestID: "req_1", Response: contract.AcpCreateElicitationResponse(`{"action":"cancel"}`)},
		&contract.SessionCancelMsg{SessionID: sidA, Epoch: 3, Reason: "owner"},
	}
	for _, m := range orders {
		if res, err := h.deliver(m); !contract.IsCode(err, contract.CodeNotSupported) || res != nil {
			t.Errorf("%s: %v, %v", m.MsgType(), res, err)
		}
	}
	settle()
	if n := h.spawns(); n != 0 {
		t.Errorf("%d agents started", n)
	}
	if got := queued(h, wid); len(got) != before {
		t.Errorf("the terminal is told %+v", got)
	}
	if ep, held := h.leases.Held(sidA); !held || ep != 3 {
		t.Errorf("the terminal's session: %d %v", ep, held)
	}
	if _, held := h.leases.Held(sidB); held {
		t.Error("a refused grant is held")
	}
	if n := len(h.createFailures()) + len(h.releases(sidA)) + len(h.releases(sidB)); n != 0 {
		t.Errorf("sent: %s", h.summary())
	}
}

// No agent is asked whether it is signed in, none of several is told to the hub, and no terminal is offered a session of
// another machine.
func TestNoAgentIsAskedWithoutSessions(t *testing.T) {
	list := &cloudList{}
	first := &authAsked{}
	h := newHarness(t, off, list.deps, func(d *Deps) {
		first.tAdapter = d.Adapter.(*tAdapter)
		d.Adapter = first
	})
	second := &authAsked{tAdapter: &tAdapter{Adapter: fakes.NewAdapter(), turns: map[string]contract.TurnState{}, files: map[string]string{}}}
	second.KindValue = "other"
	if err := h.e.AddAgent(Agent{Adapter: second, State: fakes.NewAgentState()}); err != nil {
		t.Fatal(err)
	}
	list.set(staying(sidA, contract.StateIdle))
	wid := h.wrapper(300, sidA)
	h.welcome()
	h.e.MarkAuthFailed()
	h.e.RefreshStatus()
	settle()
	if auth := h.e.AgentAuth(t.Context()); auth == nil || len(auth) != 0 {
		t.Errorf("agents: %#v", auth)
	}
	if first.n.Load() != 0 || second.n.Load() != 0 {
		t.Errorf("asked for the sign-in: %d and %d times", first.n.Load(), second.n.Load())
	}
	if list.reads() != 0 || len(queued(h, wid)) != 0 {
		t.Errorf("the list was read %d times, and the terminal is told %+v", list.reads(), queued(h, wid))
	}
	for _, m := range testrouter.OfType[*contract.DeviceStatusMsg](h.r) {
		if len(m.Status.Agents) != 0 {
			t.Errorf("the hub is told of %+v", m.Status.Agents)
		}
	}
}

// What a conversation needs that moves goes on: a computer names its sessions and its agent's files, takes the lease for
// a prompt, gives it back, and says when it sleeps. A server has nothing of an agent.
func TestTheBackgroundGoesOnWithoutSessions(t *testing.T) {
	agent := func(d *Deps) {
		st := d.Agent.(*fakes.AgentState)
		st.StatusValue = []contract.NamespaceSyncStatus{{Namespace: "agt_claude", AppliedSeq: 40}}
		st.Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj", UpdatedAt: t0.UnixMilli(),
			Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
	}
	t.Run("computer", func(t *testing.T) {
		h := newHarness(t, off, agent)
		h.e.kickRegistrations()
		h.waitFor("the registration", func([]contract.Message) bool { return len(h.registrationsOf(sidA)) > 0 })
		if got := h.e.AgentFiles(); len(got) != 1 || got[0].AppliedSeq != 40 {
			t.Errorf("the agent's files: %+v", got)
		}
		h.tuiLeases(3)
		l, err := h.e.RequestLease(t.Context(), sidA, contract.RunnerTUI, "tui_prompt")
		if err != nil || l.Epoch != 3 {
			t.Fatalf("%+v, %v", l, err)
		}
		if err := h.e.ReleaseLease(t.Context(), sidA, 3); err != nil {
			t.Fatal(err)
		}
		if h.waitRelease(sidA).Epoch != 3 {
			t.Errorf("sent: %s", h.summary())
		}

		h.tuiLeases(4)
		if _, err := h.e.RequestLease(t.Context(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
			t.Fatal(err)
		}
		slept := make(chan struct{})
		go func() { h.e.Sleep(contract.ContinuationSleep, "system_sleep", linuxBudget); close(slept) }()
		h.waitFor("the release at sleep", func([]contract.Message) bool { return len(h.releases(sidA)) == 2 })
		if n := len(testrouter.OfType[*contract.PresenceSleepingMsg](h.r)); n != 1 {
			t.Errorf("%d presence.sleeping", n)
		}
		h.advanceUntil("the end of Sleep", 100*time.Millisecond, time.Minute, func() bool {
			select {
			case <-slept:
				return true
			default:
				return false
			}
		})
		h.e.Wake(true)
		h.waitFor("presence.awake", func([]contract.Message) bool { return len(testrouter.OfType[*contract.PresenceAwakeMsg](h.r)) == 1 })
	})
	t.Run("server", func(t *testing.T) {
		h := newHarness(t, off, agent, func(d *Deps) { d.Role = contract.DeviceMachine })
		h.e.kickRegistrations()
		settle()
		if got := h.e.AgentFiles(); got == nil || len(got) != 0 || len(h.registrations()) != 0 || len(h.agentCalls("Registrations")) != 0 {
			t.Errorf("a server names %+v and %d sessions", got, len(h.registrations()))
		}
	})
}
