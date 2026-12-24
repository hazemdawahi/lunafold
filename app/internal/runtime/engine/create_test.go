package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	h.waitCreate("req_1")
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

// D-341 (from design rule D-486, 5.3 point 2): a create that names no mode (an older router) starts in the default
// mode, which asks, on a laptop and on a machine: session/set_mode follows session/new, and the mode is this lease's,
// set again on an agent that starts later.
func TestSessionCreateWithNoModeSetsTheDefault(t *testing.T) {
	for _, role := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(role), func(t *testing.T) {
			h := newHarness(t, func(d *Deps) { d.Role = role })
			asked := modeAgents(h, nil)
			h.mustAck(h.createMsg("req_2", "", ""))
			h.waitState(sidB, contract.HolderIdle)
			if got := asked(); !slices.Equal(got, []string{"0:" + contract.DefaultSessionMode}) {
				t.Fatalf("the agent was asked for %v, want [0:default]", got)
			}
			if st := h.states(sidB); snapshotMode(st[len(st)-1]) != contract.DefaultSessionMode {
				t.Fatalf("session.state %+v", st[len(st)-1].Snapshot)
			}
			s := h.e.session(sidB)
			s.mu.Lock()
			wanted := s.modeWanted
			s.mu.Unlock()
			if wanted != contract.DefaultSessionMode {
				t.Fatalf("the mode of the lease is %q", wanted)
			}
		})
	}
}

// D-342: no device takes a mode in which a model or nothing answers from the web: not a machine, whose list is
// DEFAULT_REMOTE_SESSION_MODES (an unlisted mode is refused there too), and not a laptop whose remoteSessionModes
// names one. The refusal names the device; no agent starts.
func TestSessionCreateRefusesTheModesThatDoNotAsk(t *testing.T) {
	for _, tc := range []struct {
		role  contract.DeviceKind
		list  []string
		modes []string
		word  string
	}{
		{contract.DeviceMachine, nil, []string{"auto", "bypassPermissions", "dontAsk", "someNewMode"}, "server"},
		{contract.DeviceLaptop, []string{"default", "auto", "bypassPermissions", "dontAsk"}, []string{"auto", "bypassPermissions", "dontAsk"}, "laptop"},
	} {
		t.Run(tc.word, func(t *testing.T) {
			h := newHarness(t, func(d *Deps) { d.Role, d.RemoteModes = tc.role, modesOf(tc.list...) })
			for i, mode := range tc.modes {
				h.mustAck(h.createMsg(fmt.Sprintf("req_%d", i), mode, "hi"))
			}
			h.waitFor("the refusals", func([]contract.Message) bool { return len(h.createFailures()) == len(tc.modes) })
			for _, f := range h.createFailures() {
				if f.Error.Code != contract.CodeModeNotAllowed || !strings.HasPrefix(f.Error.Message, "Your "+tc.word+" does not take ") {
					t.Fatalf("failure %+v", f)
				}
			}
			if h.spawns() != 0 {
				t.Fatal("agent started for a refused create")
			}
		})
	}
}

func TestSessionCreateRefusals(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.RemoteModes = modesOf("default", "acceptEdits") })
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

// machine.md §1.7: on the machine a new session also waits for its agent software (step A4) before the adapter
// starts; when it cannot be installed the request fails with install_failed, stores nothing and keeps no lease.
func TestSessionCreatePreparesTheAgent(t *testing.T) {
	var prepared atomic.Int32
	var spawnedFirst atomic.Bool
	var h *harness
	h = newHarness(t, func(d *Deps) {
		d.Prepare = func(context.Context) error {
			spawnedFirst.Store(h.spawns() != 0)
			if prepared.Add(1) == 1 {
				return contract.NewError(contract.CodeInstallFailed, "Claude Code 2.1.347 could not be installed")
			}
			return nil
		}
	})
	h.mustAck(h.createMsg("req_5", "", ""))
	h.waitFor("create_failed", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
	if f := h.createFailures()[0]; f.Error.Code != contract.CodeInstallFailed {
		t.Fatalf("failure %+v", f)
	}
	if h.spawns() != 0 {
		t.Fatal("agent started without its software")
	}
	// createFailed releases the lease once the router has the failure.
	h.waitFor("lease released after a failed create", func([]contract.Message) bool {
		_, ok := h.leases.Held("req_5")
		return !ok
	})
	if _, err := os.Stat(filepath.Join(h.state, "creates", "req_5.json")); !os.IsNotExist(err) {
		t.Fatalf("request stored before the agent could start: %v", err)
	}
	h.mustAck(h.createMsg("req_6", "", ""))
	h.waitFor("session created", func([]contract.Message) bool { return h.spawns() == 1 && len(h.registrations()) == 1 })
	if prepared.Load() != 2 || spawnedFirst.Load() {
		t.Fatalf("prepare calls %d, agent spawned before prepare %v", prepared.Load(), spawnedFirst.Load())
	}
}

// handoff.md §12: session.create sent again while the first is still being created (here: the machine installs
// its agent software, which takes minutes) is acked and ignored; one agent, one session, one prompt.
func TestSessionCreateRepeatWhileCreating(t *testing.T) {
	release := make(chan struct{})
	var prepared atomic.Int32
	h := newHarness(t, func(d *Deps) {
		d.Prepare = func(context.Context) error {
			prepared.Add(1)
			<-release
			return nil
		}
	})
	h.mustAck(h.createMsg("req_7", "", "hi"))
	h.waitFor("the agent software being prepared", func([]contract.Message) bool { return prepared.Load() == 1 })
	h.mustAck(h.createMsg("req_7", "", "hi"))
	time.Sleep(200 * time.Millisecond)
	if n := prepared.Load(); n != 1 {
		t.Fatalf("the repeated create was created again (%d prepares)", n)
	}
	close(release)
	h.waitFor("registered", func([]contract.Message) bool { return len(h.registrations()) == 1 })
	time.Sleep(200 * time.Millisecond)
	if n, r, f := h.spawns(), len(h.registrations()), len(h.createFailures()); n != 1 || r != 1 || f != 0 {
		t.Fatalf("%d agents, %d registrations, %d failures; want one session", n, r, f)
	}
}

// modes.md §5.4: a sleep gives the request back while its agent is prepared. The attempt goes on under the lease that the
// router sends after the wake (D-405), once, and a request the owner cancelled meanwhile never runs.
func TestSessionCreateGivenBackWhileCreating(t *testing.T) {
	for _, cancelled := range []bool{true, false} {
		release := make(chan struct{})
		h := newHarness(t, func(d *Deps) {
			d.Prepare = func(context.Context) error {
				<-release
				return nil
			}
		})
		h.mustAck(h.createMsg("req_8", "", "hi"))
		h.waitFor("the request's lease", func([]contract.Message) bool { _, ok := h.leases.Held("req_8"); return ok })
		h.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second)
		h.waitRelease("req_8")
		h.e.Wake(true)
		if !cancelled {
			again := h.createMsg("req_8", "", "hi")
			again.Lease.Epoch = 2
			h.mustAck(again)
		}
		close(release)
		if cancelled {
			h.waitFor("the end of the attempt", func([]contract.Message) bool { return !h.e.creatingNow("req_8") })
			if a, r, f := h.spawns(), len(h.registrations()), len(h.createFailures()); a != 0 || r != 0 || f != 0 {
				t.Fatalf("a cancelled request: %d agents, %d registrations, %d failures", a, r, f)
			}
			continue
		}
		h.waitFor("registered", func([]contract.Message) bool { return len(h.registrations()) == 1 })
		sid := h.registrations()[0].Session.SessionID
		h.waitEvent(sid, contract.EventTurnEnded, nil)
		if ep, ok := h.leases.Held(sid); !ok || ep != 2 {
			t.Fatalf("the session runs under epoch %d (%v), want 2", ep, ok)
		}
		if a, p, f := h.spawns(), h.received(0, "session/prompt"), len(h.createFailures()); a != 1 || p != 1 || f != 0 {
			t.Fatalf("%d agents, %d prompts, %d failures; want one agent and its one prompt", a, p, f)
		}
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
	h.waitCreate("req_4") // the lease goes back after the answer
	if _, ok := h.leases.Held("req_4"); ok {
		t.Fatal("lease kept after a failed create")
	}
}
