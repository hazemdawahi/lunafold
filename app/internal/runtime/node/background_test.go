package node

import (
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// These tests run a node without sessions of our own (config.md §3).

// withStates gives every agent a state sync of its own, which has files of its agent.
func withStates(states map[string]*fakes.AgentState) func(*Config) {
	return func(c *Config) {
		c.BackgroundOnly = true
		c.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) {
			st := fakes.NewAgentState()
			kind := d.Adapter.Kind()
			st.StatusValue = []contract.NamespaceSyncStatus{{Namespace: contract.AgentNamespace(kind), AppliedSeq: 40}}
			states[kind] = st
			return st, nil
		}
		c.Components.Agents = func(AdapterOptions) ([]contract.AgentAdapter, error) {
			return []contract.AgentAdapter{another("early")}, nil
		}
	}
}

func another(kind string) *fakes.Adapter {
	ad := fakes.NewAdapter()
	ad.KindValue = kind
	return ad
}

// A computer keeps the state of every agent, also of one that comes later. A server starts none, and says nothing of any.
func TestWhichAgentsStateRunsWithoutSessions(t *testing.T) {
	for _, role := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(role), func(t *testing.T) {
			states := map[string]*fakes.AgentState{}
			n, p := newNode(t, func(c *Config) {
				withStates(states)(c)
				c.Role = role
			})
			stop := run(t, n)
			waitWelcomed(t, n)
			if err := n.StartSync(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := n.AddAgent(another("late")); err != nil {
				t.Fatal(err)
			}
			if len(p.syncer.Spaces) != 1 {
				t.Error("the files do not sync")
			}
			if role == contract.DeviceMachine {
				time.Sleep(2 * time.Second)
			}
			for _, kind := range []string{"claude", "early", "late"} {
				started := func() bool { return hasCall(states[kind].Calls(), "Start") }
				if role == contract.DeviceLaptop {
					eventually(t, "the state sync of "+kind, started)
				} else if calls := states[kind].Calls(); len(calls) != 0 {
					t.Errorf("%s: %+v", kind, calls)
				}
			}
			h := p.router.Hellos()[0]
			var agents int
			for ns := range h.Heads {
				if strings.HasPrefix(ns, "agt_") {
					agents++
				}
			}
			if h.Heads["spc_1"] != 7 || (agents == 0) != (role == contract.DeviceMachine) || len(h.Agents) != 0 {
				t.Errorf("hello: heads %v, agents %+v", h.Heads, h.Agents)
			}
			if err := stop(); err != nil {
				t.Error(err)
			}
		})
	}
}

// A sign-in is refused as every order is: a message that nobody handles would be acked.
func TestNoSignInWithoutSessions(t *testing.T) {
	n, p := newNode(t, func(c *Config) { c.BackgroundOnly = true })
	k := &aKeeper{}
	n.Keep(k)
	run(t, n)
	waitWelcomed(t, n)
	for _, m := range []contract.Message{&contract.AgentSignInMsg{Agent: "claude", MethodID: "own_login"}, &contract.AgentSignInCancelMsg{Agent: "claude"}} {
		before := len(refusals(p.router.Received()))
		if err := p.router.Push(m); err != nil {
			t.Fatal(err)
		}
		if !p.router.WaitFor(20*time.Second, func(ms []contract.Message) bool { return len(refusals(ms)) > before }) {
			t.Errorf("%s is not refused", m.MsgType())
		}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, c := range k.calls {
		if strings.HasPrefix(c, "sign in") || strings.HasPrefix(c, "cancel") {
			t.Errorf("the keeper heard %q", c)
		}
	}
}

// Without the separate way for big files, a message about it is refused and not acked: an ack says that it was done.
func TestNoBigFilesWithoutTheirOwnWay(t *testing.T) {
	n, p := newNode(t, func(c *Config) { c.BackgroundOnly = true })
	run(t, n)
	waitWelcomed(t, n)
	for _, m := range []contract.Message{&contract.DataTransferMsg{}, &contract.DataCancelMsg{}, &contract.DataChangedMsg{}} {
		before := len(refusals(p.router.Received()))
		if err := p.router.Push(m); err != nil {
			t.Fatal(err)
		}
		if !p.router.WaitFor(20*time.Second, func(ms []contract.Message) bool { return len(refusals(ms)) > before }) {
			t.Errorf("%s is not refused", m.MsgType())
		}
	}
}

func refusals(ms []contract.Message) (out []*contract.ErrorMsg) {
	for _, m := range ms {
		if e, ok := m.(*contract.ErrorMsg); ok && e.Code == contract.CodeNotSupported && e.ReplyTo != "" {
			out = append(out, e)
		}
	}
	return out
}
