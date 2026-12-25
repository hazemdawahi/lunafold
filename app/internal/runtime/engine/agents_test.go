package engine

import (
	"context"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// second adds an agent of another kind to the harness's engine. status is what its state says of itself.
func (h *harness) second(kind string, status ...contract.NamespaceSyncStatus) (*tAdapter, *fakes.AgentState) {
	h.t.Helper()
	ad := &tAdapter{Adapter: fakes.NewAdapter(), turns: map[string]contract.TurnState{}, files: map[string]string{}}
	ad.KindValue, ad.SpawnFunc = kind, h.spawn
	ad.Auth = contract.AgentAuthStatus{Agent: kind, OK: true}
	st := fakes.NewAgentState()
	st.StatusValue = status // before the engine has it, which reads it at any moment
	if err := h.e.AddAgent(Agent{Adapter: ad, State: st}); err != nil {
		h.t.Fatal(err)
	}
	return ad, st
}

func of(kind string) func(*contract.LeaseGrantedMsg) {
	return func(m *contract.LeaseGrantedMsg) { m.Session.Agent = kind }
}

// methods are the calls of st for the session sid.
func methods(st *fakes.AgentState, sid string) (out []string) {
	for _, c := range st.Calls() {
		if c.SessionID == sid {
			out = append(out, c.Method)
		}
	}
	return out
}

// Each session runs with the adapter and the state sync of its own kind, side by side with one of another kind, and what
// it leaves behind goes into its own namespace.
func TestEachSessionHasItsOwnKind(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Agent.(*fakes.AgentState).StatusValue = []contract.NamespaceSyncStatus{{Namespace: "agt_claude", AppliedSeq: 40}}
	})
	ad, st := h.second("other", contract.NamespaceSyncStatus{Namespace: "agt_other", AppliedSeq: 9})

	h.ready(sidA, 1)
	h.ready(sidB, 1, of("other"))
	if n, m := len(h.adapter.Spawned), len(ad.Spawned); n != 1 || m != 1 {
		t.Fatalf("the adapters started %d and %d agents, want one each", n, m)
	}
	if !slices.Contains(methods(st, sidB), "PrepareSession") || len(methods(st, sidA)) != 0 || len(methods(h.agent, sidB)) != 0 {
		t.Fatalf("state calls: other %v, claude for the other's session %v", methods(st, sidB), methods(h.agent, sidB))
	}

	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidB, Epoch: 1, Reason: "owner", When: "now"})
	if got := h.waitRelease(sidB).ResumeFrom.AgentSeq; got != 9 {
		t.Errorf("released at agent seq %d, want its own namespace's 9", got)
	}
	if !slices.Contains(methods(st, sidB), "FlushSession") || slices.Contains(methods(h.agent, sidB), "FlushSession") {
		t.Errorf("flushes: other %v, claude %v", methods(st, sidB), methods(h.agent, sidB))
	}
	if !h.e.Busy() {
		t.Error("the other session ended too")
	}
}

// A kind that this device does not have starts nothing: a new session is refused, and a session goes back as it came.
func TestAKindThatIsNotHereStartsNothing(t *testing.T) {
	h := newHarness(t)
	m := h.createMsg("req_1", "", "hi")
	m.Agent = "other"
	h.mustAck(m)
	h.waitFor("session.create_failed", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
	if code := h.createFailures()[0].Error.Code; code != contract.CodeNotSupported {
		t.Errorf("create refused with %s", code)
	}
	tid, me := "trn_1", "dev_other"
	cut := &contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn, TurnID: &tid, FromDeviceID: &me}
	h.grant(sidB, 3, of("other"), func(m *contract.LeaseGrantedMsg) { m.Continuation = cut })
	if c := h.waitRelease(sidB).Continuation; !c.Needed || c.TurnID == nil || *c.TurnID != tid {
		t.Errorf("released with %+v, want what it was granted", c)
	}
	if h.spawns() != 0 {
		t.Error("an agent started")
	}
}

// An agent comes and goes while the device runs. One whose session is here stays until that has gone, and the agent of
// the terminals always stays.
func TestAnAgentComesAndGoes(t *testing.T) {
	h := newHarness(t)
	h.adapter.Auth = contract.AgentAuthStatus{Agent: "claude", OK: true}
	ad, st := h.second("other")
	if err := h.e.AddAgent(Agent{Adapter: ad, State: st}); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Errorf("added twice: %v", err)
	}
	h.e.markAuthFailed("other", h.clk.Now())
	auth := h.e.AgentAuth(context.Background())
	if len(auth) != 2 || !auth[0].OK || auth[1].OK || auth[1].Agent != "other" {
		t.Errorf("sign-ins %+v, want only the other agent's to have failed", auth)
	}
	h.e.onHead("agt_other", 12)
	if err := h.e.RemoveAgent("claude"); err == nil {
		t.Error("the agent of the terminals went")
	}
	h.ready(sidB, 1, of("other"))
	if err := h.e.RemoveAgent("other"); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Errorf("removed under its session: %v", err)
	}
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidB, Epoch: 1, Reason: "owner", When: "now"})
	h.waitGone(sidB)
	if err := h.e.RemoveAgent("other"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.e.AdapterOf("other"); ok || len(h.e.AgentAuth(context.Background())) != 1 {
		t.Error("the agent is still here")
	}
}
