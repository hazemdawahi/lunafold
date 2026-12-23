package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

func setModeMsg(id, sid string, epoch int64, mode string) *contract.SessionSetModeMsg {
	return &contract.SessionSetModeMsg{Envelope: contract.Envelope{ID: id}, SessionID: sid, Epoch: epoch, AgentModeID: mode}
}

// setMode delivers session.set_mode and returns the answer the router would get.
func (h *harness) setMode(id, sid string, epoch int64, mode string) error {
	h.t.Helper()
	res, err := h.deliver(setModeMsg(id, sid, epoch, mode))
	if err != nil {
		return err
	}
	d, ok := res.(*wsclient.Deferred)
	if !ok {
		h.t.Fatalf("session.set_mode answered %v at once; the ack must wait for the agent", res)
	}
	ctx, cancel := context.WithTimeout(context.Background(), waitMax)
	defer cancel()
	_, err = d.Wait(ctx)
	return err
}

// modeEvents are the canonical current_mode_update events of sid: key and mode.
func (h *harness) modeEvents(sid string) [][2]string {
	var out [][2]string
	for _, ev := range h.eventsOf(sid, contract.EventACPUpdate) {
		var d struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				CurrentModeID string `json:"currentModeId"`
			} `json:"update"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.Update.SessionUpdate == "current_mode_update" {
			out = append(out, [2]string{ev.EventKey, d.Update.CurrentModeID})
		}
	}
	return out
}

// notices are the canonical notice events of sid: key, title and description.
func (h *harness) notices(sid string) [][3]string {
	var out [][3]string
	for _, ev := range h.eventsOf(sid, contract.EventACPUpdate) {
		var d struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				Title         string `json:"title"`
				Description   string `json:"description"`
			} `json:"update"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.Update.SessionUpdate == "notice" {
			out = append(out, [3]string{ev.EventKey, d.Update.Title, d.Update.Description})
		}
	}
	return out
}

func snapshotMode(m contract.SessionStateMsg) string {
	if m.Snapshot == nil {
		return ""
	}
	raw, ok := m.Snapshot.AgentModes.Get()
	if !ok {
		return ""
	}
	var st struct {
		CurrentModeID string `json:"currentModeId"`
	}
	_ = json.Unmarshal(raw, &st)
	return st.CurrentModeID
}

// stream.md §5 session.set_mode (D-143): the ack waits for the agent's own session/set_mode; the
// device then reports the mode itself (canonical current_mode_update and the snapshot), since the
// adapter says nothing after a mode it set as asked. Each change has its own event, also back to
// a mode the session was in before.
func TestSetModeAppliesAndReports(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 1)
	if got := h.states(sidA); snapshotMode(got[len(got)-1]) != "default" {
		t.Fatalf("the first state does not carry the agent's modes: %+v", got[len(got)-1].Snapshot)
	}
	if err := h.setMode("r1", sidA, 1, "acceptEdits"); err != nil {
		t.Fatalf("session.set_mode: %v", err)
	}
	if n := h.received(0, "session/set_mode"); n != 1 {
		t.Fatalf("acked with %d session/set_mode at the agent", n)
	}
	h.waitFor("the mode event", func([]contract.Message) bool { return len(h.modeEvents(sidA)) == 1 })
	if ev := h.modeEvents(sidA)[0]; ev[1] != "acceptEdits" || !strings.HasPrefix(ev[0], "mode:") {
		t.Fatalf("mode event %v", ev)
	}
	h.waitFor("a state with the new mode", func([]contract.Message) bool {
		s := h.states(sidA)
		return snapshotMode(s[len(s)-1]) == "acceptEdits"
	})
	// The same message again (the router sends it again after a reconnect): the same event.
	if err := h.setMode("r1", sidA, 1, "acceptEdits"); err != nil {
		t.Fatal(err)
	}
	// Back to a mode the session had before: its own event.
	for i, mode := range []string{"plan", "acceptEdits"} {
		if err := h.setMode([]string{"r2", "r3"}[i], sidA, 1, mode); err != nil {
			t.Fatal(err)
		}
	}
	h.waitFor("three mode events", func([]contract.Message) bool {
		keys := map[string]bool{}
		for _, ev := range h.modeEvents(sidA) {
			keys[ev[0]] = true
		}
		return len(keys) == 3
	})
	if len(h.notices(sidA)) != 0 {
		t.Fatalf("notices after accepted changes: %v", h.notices(sidA))
	}
}

// modes.md §6 (SEC-6): a laptop takes only its remoteSessionModes from the web. A refusal is
// answered with the error and a canonical notice; the agent is not asked.
func TestSetModeRefusedByTheLaptop(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.RemoteModes = modesOf("default", "plan") })
	h.ready(sidA, 1)
	err := h.setMode("r7", sidA, 1, "acceptEdits")
	if !contract.IsCode(err, contract.CodeModeNotAllowed) {
		t.Fatalf("error %v, want mode_not_allowed", err)
	}
	if n := h.received(0, "session/set_mode"); n != 0 {
		t.Fatalf("the agent was asked %d times", n)
	}
	h.waitFor("the notice", func([]contract.Message) bool { return len(h.notices(sidA)) == 1 })
	n := h.notices(sidA)[0]
	if n[0] != "notice:r7" || n[1] != contract.ModeNotChangedTitle || n[2] != "Your laptop does not take Accept edits from the web app." {
		t.Fatalf("notice %v", n)
	}
	if len(h.modeEvents(sidA)) != 0 {
		t.Fatal("a mode event for a refused mode")
	}
	if err := h.setMode("r8", sidA, 1, "plan"); err != nil {
		t.Fatalf("an allowed mode: %v", err)
	}
}

// A mode the agent does not offer: invalid_request and a notice. Another epoch, or a session this
// device does not run: invalid_state and no notice, so the router keeps the wish for the next
// holder.
func TestSetModeRefusedByTheAgentAndOtherEpochs(t *testing.T) {
	h := newHarness(t)
	// The agent does not offer acceptEdits, a mode this device takes: it refuses it as the adapter does.
	var mu sync.Mutex
	asked := 0
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(sc *scripted, m rpcIn) {
			if m.Method == "session/set_mode" {
				mu.Lock()
				asked++
				mu.Unlock()
				sc.fail(m.ID, -32602, "Invalid params")
				return
			}
			basic(func(sc *scripted, m rpcIn) { sc.reply(m.ID, map[string]any{"stopReason": "end_turn"}) })(sc, m)
		})
	}
	h.ready(sidA, 1)
	if err := h.setMode("r1", sidA, 1, "acceptEdits"); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("error %v, want invalid_request", err)
	}
	h.waitFor("the notice", func([]contract.Message) bool { return len(h.notices(sidA)) == 1 })
	if _, err := h.deliver(setModeMsg("r2", sidA, 2, "plan")); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("another epoch: %v, want invalid_state", err)
	}
	if _, err := h.deliver(setModeMsg("r3", sidB, 1, "plan")); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("an unknown session: %v, want invalid_state", err)
	}
	settle()
	if n := h.notices(sidA); len(n) != 1 || len(h.notices(sidB)) != 0 {
		t.Fatalf("notices %v", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if asked != 1 {
		t.Fatal("the agent was asked for another epoch")
	}
}

// D-342 (from design rule D-486): a machine checks its list too (DEFAULT_REMOTE_SESSION_MODES), and no device takes a
// mode in which a model or nothing answers from the web, not even a laptop whose remoteSessionModes names one. The
// notice names the device; the agent is not asked, and a listed mode still changes.
func TestSetModeRefusesTheModesThatDoNotAsk(t *testing.T) {
	for _, tc := range []struct {
		role  contract.DeviceKind
		list  []string
		modes []string
		word  string
	}{
		{contract.DeviceMachine, nil, []string{"auto", "bypassPermissions", "dontAsk", "someNewMode"}, "server"},
		{contract.DeviceLaptop, []string{"default", "acceptEdits", "plan", "auto", "bypassPermissions", "dontAsk"}, []string{"auto", "bypassPermissions", "dontAsk"}, "laptop"},
	} {
		t.Run(tc.word, func(t *testing.T) {
			h := newHarness(t, func(d *Deps) { d.Role, d.RemoteModes = tc.role, modesOf(tc.list...) })
			h.ready(sidA, 1)
			for i, mode := range tc.modes {
				if err := h.setMode(fmt.Sprintf("r%d", i), sidA, 1, mode); !contract.IsCode(err, contract.CodeModeNotAllowed) {
					t.Fatalf("%s: error %v, want mode_not_allowed", mode, err)
				}
			}
			h.waitFor("the notices", func([]contract.Message) bool { return len(h.notices(sidA)) == len(tc.modes) })
			for _, n := range h.notices(sidA) {
				if n[1] != contract.ModeNotChangedTitle || !strings.HasPrefix(n[2], "Your "+tc.word+" does not take ") || !strings.HasSuffix(n[2], " from the web app.") {
					t.Fatalf("notice %v", n)
				}
			}
			if n := h.received(0, "session/set_mode"); n != 0 {
				t.Fatalf("the agent was asked %d times", n)
			}
			if len(h.modeEvents(sidA)) != 0 {
				t.Fatal("a mode event for a refused mode")
			}
			if err := h.setMode("r9", sidA, 1, "acceptEdits"); err != nil {
				t.Fatalf("a listed mode: %v", err)
			}
		})
	}
}

// An agent that starts again under the same lease (here after a crash in a turn) gets the picked
// mode again: an adapter resumes with the mode of the last reply (adapter issue #1842).
func TestSetModeAgainOnANewAgent(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 1)
	if err := h.setMode("r1", sidA, 1, "plan"); err != nil {
		t.Fatal(err)
	}
	h.mustPrompt(sidA, 1, "prm_1", "fake:crash")
	deadline := time.Now().Add(waitMax)
	for h.spawns() < 2 || h.received(1, "session/set_mode") != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("the new agent was not put into the mode; sent: %s", h.summary())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// lateRouter is slow with the record of Auto, as a busy computer can be.
type lateRouter struct{ contract.RouterClient }

func (r lateRouter) Call(ctx context.Context, msg contract.Message) (json.RawMessage, error) {
	if m, ok := msg.(*contract.SessionEventsMsg); ok && strings.Contains(string(m.Events[0].Data), `"auto"`) {
		time.Sleep(50 * time.Millisecond)
	}
	return r.RouterClient.Call(ctx, msg)
}

// An agent that goes to Auto by itself (a hook's answer can ask for it) is put back into the lease's mode, and the record
// says so; going to a mode this device takes is the agent's right (an approved plan).
func TestAnAgentThatGoesToAutoByItselfIsPutBack(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Role = contract.DeviceMachine
		d.Events = events.New(events.Config{Router: lateRouter{d.Router}, Leases: d.Leases, Clock: d.Clock})
	})
	var agent atomic.Pointer[scripted]
	asked := modeAgents(h, func(sc *scripted, _ int, _ string) { agent.Store(sc) })
	h.ready(sidA, 1)
	if err := h.setMode("r1", sidA, 1, "acceptEdits"); err != nil {
		t.Fatal(err)
	}
	agent.Load().update(sidA, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "plan"})
	h.waitFor("the plan mode", func([]contract.Message) bool { return len(h.modeEvents(sidA)) == 2 })
	agent.Load().update(sidA, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "auto"})
	h.waitFor("the way back", func([]contract.Message) bool {
		evs := h.modeEvents(sidA)
		return len(evs) == 4 && evs[3][1] == "plan"
	})
	if got := asked(); !slices.Equal(got, []string{"0:acceptEdits", "0:plan"}) {
		t.Fatalf("the agent was asked for %v", got)
	}
}

// The mode an agent names last while it answers session/set_mode is the one it is in. The adapter names it in the config
// option of every change; a current_mode_update before that can be a late report of an earlier mode.
func TestTheModeNamedLastCounts(t *testing.T) {
	late := map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "default"}
	option := func(mode string) map[string]any {
		return map[string]any{"sessionUpdate": "config_option_update", "configOptions": []map[string]any{{"id": "mode", "name": "Mode", "category": "mode", "type": "select", "currentValue": mode, "options": []any{}}}}
	}
	for _, sid := range []string{sidA, sidB} { // a running session, and one being created
		h := newHarness(t)
		modeAgents(h, func(sc *scripted, _ int, mode string) {
			sc.update(sid, late)
			sc.update(sid, option(mode))
		})
		if sid == sidA {
			h.ready(sidA, 1)
			if err := h.setMode("r1", sidA, 1, "acceptEdits"); err != nil {
				t.Fatalf("session.set_mode: %v", err)
			}
		} else {
			h.mustAck(h.createMsg("req_1", "acceptEdits", ""))
		}
		h.waitFor("the mode", func([]contract.Message) bool {
			st := h.states(sid)
			return len(st) > 0 && snapshotMode(st[len(st)-1]) == "acceptEdits"
		})
	}
	// An agent that goes to Auto instead starts nothing.
	h := newHarness(t)
	modeAgents(h, func(sc *scripted, _ int, _ string) {
		sc.update(sidB, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "auto"})
	})
	h.mustAck(h.createMsg("req_2", "", "hello"))
	h.waitFor("the failure", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
	if f := h.createFailures()[0]; f.Error.Code != contract.CodeCreateFailed || f.Error.Message != "The agent did not go to the mode Ask me, so nothing ran." {
		t.Fatalf("failure %+v", f.Error)
	}
}

// A start can keep the agent busy past the first wait: it is asked once more before the session fails.
func TestASlowAgentIsAskedForTheModeOnceMore(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Role = contract.DeviceMachine })
	hold := make(chan struct{})
	calls := 0
	var mu sync.Mutex
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(s *scripted, m rpcIn) {
			switch m.Method {
			case "session/resume":
				s.reply(m.ID, resumed("auto"))
			case "session/set_mode":
				mu.Lock()
				calls++
				first := calls == 1
				mu.Unlock()
				if first {
					<-hold
				}
				s.reply(m.ID, map[string]any{})
			default:
				basic(func(*scripted, rpcIn) {})(s, m)
			}
		})
	}
	defer close(hold)
	h.grant(sidA, 2)
	h.advanceUntil("the second try", 5*time.Second, 2*setModeWait, func() bool { return len(h.states(sidA)) > 0 })
	if st := h.states(sidA)[0]; snapshotMode(st) != contract.DefaultSessionMode {
		t.Fatalf("session.state %+v", st.Snapshot)
	}
}

// modeAgents makes every agent of h a scripted one that records the modes it is asked for, as
// "<process number>:<mode>". before runs ahead of the answer to a session/set_mode (n counts them
// from 1) and can hold it back or send updates first; prompts end at once.
func modeAgents(h *harness, before func(sc *scripted, n int, mode string)) (asked func() []string) {
	var mu sync.Mutex
	var list []string
	procs := 0
	h.mu.Lock()
	h.script = func(p *fakes.Process) {
		proc := procs
		procs++
		serveScripted(p, func(sc *scripted, m rpcIn) {
			if m.Method == "session/set_mode" {
				var prm struct {
					ModeID string `json:"modeId"`
				}
				_ = json.Unmarshal(m.Params, &prm)
				mu.Lock()
				list = append(list, string(rune('0'+proc))+":"+prm.ModeID)
				n := len(list)
				mu.Unlock()
				if before != nil {
					before(sc, n, prm.ModeID)
				}
			}
			basic(func(sc *scripted, m rpcIn) { sc.reply(m.ID, map[string]any{"stopReason": "end_turn"}) })(sc, m)
		})
	}
	h.mu.Unlock()
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(list)
	}
}

// answerOf waits for the answer of a delivered session.set_mode or session.prompt.
func answerOf(t *testing.T, res any) error {
	t.Helper()
	d, ok := res.(*wsclient.Deferred)
	if !ok {
		t.Fatalf("answered %v at once", res)
	}
	ctx, cancel := context.WithTimeout(context.Background(), waitMax)
	defer cancel()
	_, err := d.Wait(ctx)
	return err
}

// endAgent ends the session's agent process while the session is idle and waits until the session
// knows.
func (h *harness) endAgent(sid string, i int) {
	h.t.Helper()
	h.proc(i).Exit(contract.NewError(contract.CodeAgentCrashed, "exit status 1"))
	s := h.e.session(sid)
	deadline := time.Now().Add(waitMax)
	for {
		s.mu.Lock()
		gone := s.agent == nil
		s.mu.Unlock()
		if gone {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatal("the session still has its ended agent")
		}
		time.Sleep(time.Millisecond)
	}
}

// Two mode changes sent one after the other (the owner taps twice, or two viewers pick) take
// effect in the order they arrived: the second goes to the agent only once the first is answered
// and its record reached the router. Side by side, the agent could end in the first mode while
// the router shows the second.
func TestSetModeChangesApplyInOrder(t *testing.T) {
	h := newHarness(t)
	first, recorded := make(chan struct{}), make(chan struct{})
	asked := modeAgents(h, func(_ *scripted, n int, _ string) {
		if n == 1 {
			<-first
		}
	})
	// The router acks the record of the first change only when the test lets it.
	h.on(contract.TypeSessionEvents, func(m contract.Message) (any, error) {
		for _, ev := range m.(*contract.SessionEventsMsg).Events {
			if strings.HasPrefix(ev.EventKey, "mode:") && strings.Contains(string(ev.Data), `"plan"`) {
				<-recorded
			}
		}
		return nil, nil
	})
	h.ready(sidA, 1)
	one, err := h.deliver(setModeMsg("r1", sidA, 1, "plan"))
	if err != nil {
		t.Fatal(err)
	}
	two, err := h.deliver(setModeMsg("r2", sidA, 1, "acceptEdits"))
	if err != nil {
		t.Fatal(err)
	}
	settle()
	if got := asked(); !slices.Equal(got, []string{"0:plan"}) {
		t.Fatalf("the agent was asked for %v while the first change was not answered, want [0:plan]", got)
	}
	close(first)
	h.waitFor("the record of the first change", func([]contract.Message) bool { return len(h.modeEvents(sidA)) == 1 })
	settle()
	if got := asked(); !slices.Equal(got, []string{"0:plan"}) {
		t.Fatalf("the agent was asked for %v before the first change's record reached the router, want [0:plan]", got)
	}
	close(recorded)
	for _, res := range []any{one, two} {
		if err := answerOf(t, res); err != nil {
			t.Fatal(err)
		}
	}
	if got := asked(); !slices.Equal(got, []string{"0:plan", "0:acceptEdits"}) {
		t.Fatalf("the agent was asked for %v", got)
	}
	if evs := h.modeEvents(sidA); len(evs) != 2 || evs[0][1] != "plan" || evs[1][1] != "acceptEdits" {
		t.Fatalf("mode records %v, want plan then acceptEdits", evs)
	}
	h.waitFor("a state with the last mode", func([]contract.Message) bool {
		s := h.states(sidA)
		return snapshotMode(s[len(s)-1]) == "acceptEdits"
	})
}

// A mode change that arrives while the session's agent is starting (here for a prompt, after the
// agent ended while the session was idle) waits for that agent and starts no second one.
func TestSetModeStartsNoSecondAgent(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 1)
	h.endAgent(sidA, 0)
	started := make(chan struct{})
	asked := modeAgents(h, nil)
	script := h.script
	h.mu.Lock()
	h.script = func(p *fakes.Process) {
		<-started // the new agent's process takes its time to come up
		script(p)
	}
	h.mu.Unlock()
	prompted, err := h.prompt(sidA, 1, "prm_1", "go on")
	if err != nil {
		t.Fatal(err)
	}
	mode, err := h.deliver(setModeMsg("r1", sidA, 1, "plan"))
	if err != nil {
		t.Fatal(err)
	}
	settle()
	close(started)
	if err := answerOf(t, mode); err != nil {
		t.Fatalf("session.set_mode: %v", err)
	}
	if err := answerOf(t, prompted); err != nil {
		t.Fatalf("session.prompt: %v", err)
	}
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if n := h.spawns(); n != 2 {
		t.Fatalf("%d agents were started, want 2: the first one and the one that replaced it", n)
	}
	if got := asked(); !slices.Equal(got, []string{"0:plan"}) {
		t.Fatalf("the agents were asked for %v, want the new agent once", got)
	}
}

// The agent leaves the picked mode by itself (an approved plan ends plan mode). An agent that
// starts again under the same lease is put into the mode the session was in then, not back into
// the picked one.
func TestSetModeAgainFollowsTheAgentsOwnMode(t *testing.T) {
	h := newHarness(t)
	var agent *scripted
	asked := modeAgents(h, func(sc *scripted, n int, _ string) {
		if n == 1 {
			agent = sc
		}
	})
	h.ready(sidA, 1)
	if err := h.setMode("r1", sidA, 1, "plan"); err != nil {
		t.Fatal(err)
	}
	agent.update(sidA, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "acceptEdits"})
	h.waitFor("the agent's own mode in a state", func([]contract.Message) bool {
		s := h.states(sidA)
		return snapshotMode(s[len(s)-1]) == "acceptEdits"
	})
	h.endAgent(sidA, 0)
	h.mustPrompt(sidA, 1, "prm_1", "go on")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if got := asked(); !slices.Equal(got, []string{"0:plan", "1:acceptEdits"}) {
		t.Fatalf("the agents were asked for %v, want the new one put into the mode the agent chose", got)
	}
}

// An agent can answer a mode change by going to another mode (the adapter's fallback for a mode
// the model cannot run): it names that mode in a current_mode_update ahead of its answer. The
// change is then refused with a notice, and the session reports the mode the agent is in.
func TestSetModeRefusedWhenTheAgentWentElsewhere(t *testing.T) {
	h := newHarness(t)
	modeAgents(h, func(sc *scripted, _ int, mode string) {
		if mode == "plan" {
			sc.update(sidA, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "acceptEdits"})
		}
	})
	h.ready(sidA, 1)
	err := h.setMode("r1", sidA, 1, "plan")
	if !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("error %v, want invalid_request: the agent is not in the mode asked for", err)
	}
	h.waitFor("the notice", func([]contract.Message) bool { return len(h.notices(sidA)) == 1 })
	if n := h.notices(sidA)[0]; n[0] != "notice:r1" || n[1] != contract.ModeNotChangedTitle || n[2] != "The agent went to the mode Accept edits, not Plan." {
		t.Fatalf("notice %v", n)
	}
	h.waitFor("the agent's mode event", func([]contract.Message) bool { return len(h.modeEvents(sidA)) == 1 })
	if ev := h.modeEvents(sidA)[0]; ev[1] != "acceptEdits" {
		t.Fatalf("mode event %v, want the mode the agent is in", ev)
	}
	h.waitFor("a state with the agent's mode", func([]contract.Message) bool {
		s := h.states(sidA)
		return snapshotMode(s[len(s)-1]) == "acceptEdits"
	})
}

// stream.md §8.1, §8.6 (docs/LAUNCH.md item 10): an agent_message_chunk of a running turn goes out
// as a session.ephemeral frame while the turn runs, with the lease epoch and the agent's messageId.
func TestAgentMessageChunkIsRelayedLive(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 1)
	h.mustPrompt(sidA, 1, "prm_1", "fake:echo live\nfake:sleep 30000")
	var frames []*contract.SessionEphemeralMsg
	deadline := time.Now().Add(waitMax)
	for len(frames) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("no session.ephemeral frame while the turn runs; sent: %s", h.summary())
		}
		time.Sleep(2 * time.Millisecond)
		h.sink.Flush()
		frames = testrouter.OfType[*contract.SessionEphemeralMsg](h.r)
	}
	if h.hasEvent(sidA, contract.EventTurnEnded, nil) {
		t.Fatal("the turn ended before its live text went out")
	}
	f := frames[0]
	var u struct {
		SessionUpdate string `json:"sessionUpdate"`
		MessageID     string `json:"messageId"`
		Content       struct {
			Type, Text string
		} `json:"content"`
	}
	if err := json.Unmarshal(f.Events[0].Update, &u); err != nil {
		t.Fatal(err)
	}
	if f.SessionID != sidA || f.Epoch != 1 || f.Events[0].N != 1 || u.SessionUpdate != "agent_message_chunk" || u.MessageID == "" || u.Content.Text != "live" {
		t.Fatalf("frame %+v update %s", f, f.Events[0].Update)
	}
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 1, Reason: "owner"})
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
}
