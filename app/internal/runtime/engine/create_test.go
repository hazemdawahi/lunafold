package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

func (h *harness) createMsg(requestID, mode string, prompt string) *contract.SessionCreateMsg {
	m := &contract.SessionCreateMsg{RequestID: requestID, Agent: "claude", SpaceID: spaceID, Cwd: "new/dir", Lease: h.lease(requestID, 1, contract.RunnerACP)}
	if mode != "" {
		m.AgentModeID = &mode
	}
	if prompt != "" {
		m.Prompt = &contract.QueuedPrompt{PromptID: "prm_c1", Content: []contract.PromptContentBlock{contract.TextBlock(prompt)}}
	}
	return m
}

func (h *harness) registrations() []*contract.SessionRegisterMsg {
	return testrouter.OfType[*contract.SessionRegisterMsg](h.r)
}

func (h *harness) createFailures() []*contract.SessionCreateFailedMsg {
	return testrouter.OfType[*contract.SessionCreateFailedMsg](h.r)
}

// session.create: requestId stored before session/new, set_mode, session.register {requestId}
// re-keys the lease, then the prompt runs (stream.md §5, handoff.md §12).
func TestSessionCreate(t *testing.T) {
	h := newHarness(t)
	var recordedFirst atomic.Bool
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(s *scripted, m rpcIn) {
			switch m.Method {
			case "session/new":
				data, err := os.ReadFile(filepath.Join(h.state, "creates", "req_1.json"))
				recordedFirst.Store(err == nil && json.Valid(data))
				s.reply(m.ID, map[string]any{"sessionId": sidB})
			case "session/prompt":
				s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
			default:
				s.reply(m.ID, map[string]any{})
			}
		})
	}
	h.r.SetRespond(func(msg contract.Message) (any, error) {
		if m, ok := msg.(*contract.SessionRegisterMsg); ok {
			return contract.SessionRegisterResult{SessionID: m.Session.SessionID, Created: true}, nil
		}
		return h.respond(msg)
	})
	h.mustAck(h.createMsg("req_1", "plan", "hello"))
	h.waitEvent(sidB, contract.EventTurnEnded, nil)
	if !recordedFirst.Load() {
		t.Fatal("requestId not stored before session/new")
	}
	regs := h.registrations()
	if len(regs) == 0 {
		t.Fatal("no session.register")
	}
	reg := regs[0].Session
	if rid, ok := reg.RequestID.Get(); !ok || rid != "req_1" || reg.SessionID != sidB || reg.Cwd != "new/dir" || reg.Kind != contract.RunnerACP || reg.SpaceID != spaceID {
		t.Fatalf("registration %+v", reg)
	}
	if st, err := os.Stat(filepath.Join(h.root, "new", "dir")); err != nil || !st.IsDir() {
		t.Fatal("cwd not created")
	}
	if ep, ok := h.leases.Held(sidB); !ok || ep != 1 {
		t.Fatal("lease not re-keyed to the session id")
	}
	if _, ok := h.leases.Held("req_1"); ok {
		t.Fatal("lease still keyed by the request id")
	}
	ts := lastOf[*contract.TurnStartedData](t, h, sidB, contract.EventTurnStarted)
	if ts.PromptID == nil || *ts.PromptID != "prm_c1" {
		t.Fatalf("turn.started %+v", ts)
	}
	if len(h.createFailures()) != 0 {
		t.Fatal("create_failed sent")
	}
	// The same request again: no second session, the registration is repeated.
	h.mustAck(h.createMsg("req_1", "plan", "hello"))
	h.waitFor("re-register", func([]contract.Message) bool { return len(h.registrations()) >= 2 })
	if h.spawns() != 1 {
		t.Fatalf("spawned %d agents for one requestId", h.spawns())
	}
	if again := h.registrations()[1].Session; again.SessionID != sidB {
		t.Fatalf("re-registration %+v", again)
	}
}

func TestSessionCreateWithFakeAgentSetsMode(t *testing.T) {
	h := newHarness(t)
	h.mustAck(h.createMsg("req_2", "acceptEdits", ""))
	h.waitFor("register", func([]contract.Message) bool { return len(h.registrations()) == 1 })
	got := h.acpAgent(0).Received()
	if !slices.Equal(got, []string{"initialize", "session/new", "session/set_mode"}) {
		t.Fatalf("ACP requests %v", got)
	}
	h.waitState(h.registrations()[0].Session.SessionID, contract.HolderIdle)
}

func TestSessionCreateRefusals(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.RemoteModes = []string{"default", "acceptEdits"} })
	m := h.createMsg("req_a", "", "")
	m.Agent = "codex"
	h.mustAck(m)
	h.mustAck(h.createMsg("req_b", "bypassPermissions", ""))
	h.waitFor("two failures", func([]contract.Message) bool { return len(h.createFailures()) == 2 })
	codes := map[string]contract.ErrorCode{}
	for _, f := range h.createFailures() {
		codes[f.RequestID] = f.Error.Code
	}
	if codes["req_a"] != contract.CodeNotSupported || codes["req_b"] != contract.CodeModeNotAllowed {
		t.Fatalf("codes %v", codes)
	}
	if h.spawns() != 0 {
		t.Fatal("agent started for a refused create")
	}
}

// A request stored without a session id (crash between the record and session/new) is refused
// rather than risking a second session.
func TestSessionCreateInterruptedEarlierAttempt(t *testing.T) {
	h := newHarness(t)
	if err := os.MkdirAll(filepath.Join(h.state, "creates"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.state, "creates", "req_3.json"), []byte(`{"requestId":"req_3","spaceId":"spc_A","cwd":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.mustAck(h.createMsg("req_3", "", ""))
	h.waitFor("create_failed", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
	if f := h.createFailures()[0]; f.Error.Code != contract.CodeCreateFailed {
		t.Fatalf("failure %+v", f)
	}
	if h.spawns() != 0 {
		t.Fatal("agent started")
	}
}

func TestSessionCreateSessionNewFails(t *testing.T) {
	h := newHarness(t)
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(s *scripted, m rpcIn) {
			if m.Method == "session/new" {
				s.fail(m.ID, -32603, "boom")
				return
			}
			s.reply(m.ID, map[string]any{})
		})
	}
	h.mustAck(h.createMsg("req_4", "", "hi"))
	h.waitFor("create_failed", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
	if f := h.createFailures()[0]; f.Error.Code != contract.CodeAgentStartFailed {
		t.Fatalf("failure %+v", f)
	}
	if _, ok := h.leases.Held("req_4"); ok {
		t.Fatal("lease kept after a failed create")
	}
}
