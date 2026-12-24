package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
)

// session.prompt is acked after session/prompt was written; the same promptId never runs twice.
func TestPromptDeliveryAckAndDedupe(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:echo hello world")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	if ts.PromptID == nil || *ts.PromptID != "prm_1" || ts.Source != "viewer" || promptText(ts.Prompt) != "fake:echo hello world" {
		t.Fatalf("turn.started %+v", ts)
	}
	te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded)
	if te.TurnID != ts.TurnID || te.StopReason != contract.TurnEndEndTurn || te.Error != nil {
		t.Fatalf("turn.ended %+v", te)
	}
	h.waitState(sidA, contract.HolderIdle)
	d, err := h.prompt(sidA, 2, "prm_1", "fake:echo again")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	settle()
	if n := len(h.eventsOf(sidA, contract.EventTurnStarted)); n != 1 || h.received(0, "session/prompt") != 1 {
		t.Fatalf("duplicate promptId ran again (%d turns)", n)
	}
	// Another epoch: acked without effect.
	if res, err := h.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: 1, Prompt: contract.QueuedPrompt{PromptID: "prm_9"}}); err != nil || res != nil {
		t.Fatalf("other epoch: %v %v", res, err)
	}
	// Unknown session: acked without effect.
	if res, err := h.deliver(&contract.SessionPromptMsg{SessionID: sidB, Epoch: 1, Prompt: contract.QueuedPrompt{PromptID: "prm_8"}}); err != nil || res != nil {
		t.Fatalf("unknown session: %v %v", res, err)
	}
}

// IM-20: the tailer sends the prompt's transcript copy after the turn ended; it still carries the
// promptId, so the page shows the prompt once.
func TestPromptCopyAfterTheTurnKeepsItsPromptID(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:echo hello world")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	h.waitState(sidA, contract.HolderIdle)
	u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "fake:echo hello world"}})
	copyEv, _ := contract.NewEvent("msg:u1:0", 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
	if _, err := h.sink.Canonical(context.Background(), sidA, 2, []contract.CanonicalEventInput{copyEv}); err != nil {
		t.Fatal(err)
	}
	for _, ev := range h.events(sidA) {
		if ev.EventKey != "msg:u1:0" {
			continue
		}
		var d contract.AcpUpdateData
		if err := json.Unmarshal(ev.Data, &d); err != nil || d.PromptID == nil || *d.PromptID != "prm_1" {
			t.Fatalf("transcript copy promptId %v (%v)", d.PromptID, err)
		}
		return
	}
	t.Fatal("the transcript copy was not sent")
}

func TestPromptWhileTurnRunningRefused(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	if _, err := h.prompt(sidA, 2, "prm_2", "second"); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("second prompt: %v", err)
	}
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndCancelled {
		t.Fatalf("turn.ended %+v", te)
	}
	if h.received(0, "session/cancel") != 1 {
		t.Fatal("no session/cancel")
	}
	h.waitState(sidA, contract.HolderIdle)
	if len(h.releases(sidA)) != 0 {
		t.Fatal("cancel released the lease")
	}
	h.mustPrompt(sidA, 2, "prm_2", "fake:echo ok")
	h.waitFor("second turn", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
}

// session.state sends are ordered: one held up before the router applies it (suspended lease,
// reconnect, slow ack) never lands after a newer state, or the router would keep "running" for
// an idle session and hold its queued prompts back.
func TestSessionStateSendsStayInOrder(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	var mu sync.Mutex
	var applied []contract.HolderState
	newer := make(chan struct{}, 1)
	h.on(contract.TypeSessionState, func(m contract.Message) (any, error) {
		st := m.(*contract.SessionStateMsg).State
		if st == contract.HolderRunning {
			select {
			case <-newer: // a later state overtook this one
			case <-time.After(300 * time.Millisecond):
			}
		} else {
			select {
			case newer <- struct{}{}:
			default:
			}
		}
		mu.Lock()
		applied = append(applied, st)
		mu.Unlock()
		return nil, nil
	})
	h.mustPrompt(sidA, 2, "prm_1", "fake:echo hi")
	deadline := time.Now().Add(waitMax)
	for n := 2; ; {
		mu.Lock()
		got := slices.Clone(applied)
		mu.Unlock()
		if len(got) >= n && !slices.Contains(got, contract.HolderRunning) {
			// A slow machine was through with the reply before it sent that it runs: the next one tells.
			h.mustPrompt(sidA, 2, "prm_"+strconv.Itoa(n), "fake:sleep 200")
			n = len(got) + 2
			continue
		}
		if len(got) >= 2 && got[len(got)-1] == contract.HolderIdle && slices.Contains(got, contract.HolderRunning) {
			if slices.Index(got, contract.HolderRunning) > slices.Index(got, contract.HolderIdle) {
				t.Fatalf("states applied out of order: %v", got)
			}
			return
		}
		if len(got) >= 2 && got[len(got)-1] == contract.HolderRunning {
			t.Fatalf("router left with %v", got)
		}
		if time.Now().After(deadline) {
			t.Fatalf("states applied: %v", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A prompt that comes while the router has yet to ack the end of the turn before it runs at once, and
// "running" is what the router is left with: the older turn's idle does not take its place.
func TestPromptAtTheEndOfATurnStaysRunning(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	var once sync.Once
	acked := make(chan struct{})
	h.on(contract.TypeSessionEvents, func(m contract.Message) (any, error) {
		if evs := m.(*contract.SessionEventsMsg).Events; evs[len(evs)-1].Type == contract.EventTurnEnded {
			once.Do(func() {
				if _, err := h.prompt(sidA, 2, "prm_2", "fake:sleep 600000"); err != nil {
					t.Errorf("the second prompt: %v", err)
				}
				settle()
				close(acked)
			})
		}
		return nil, nil
	})
	h.mustPrompt(sidA, 2, "prm_1", "fake:echo hi")
	h.waitFor("the second turn", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnStarted)) == 2 })
	<-acked
	settle()
	h.waitState(sidA, contract.HolderRunning)
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	h.waitState(sidA, contract.HolderIdle)
}

// Permission relay (stream.md §10): requested → answered → the agent gets the outcome; answers
// are idempotent on requestId and unknown ids are refused.
func TestPermissionRelay(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:permission")
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	req := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
	if !strings.HasPrefix(req.RequestID, contract.IDPrefixPermissionRequest) || req.Source != "acp" || len(req.Options) != 3 {
		t.Fatalf("permission.requested %+v", req)
	}
	h.waitState(sidA, contract.HolderAwaitingPermission)
	outcome := contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"allow-once"}`)
	h.mustAck(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: req.RequestID, Outcome: outcome})
	h.mustAck(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: req.RequestID, Outcome: outcome})
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if ans := h.acpAgent(0).Answers(); len(ans) != 1 || !bytes.Contains(ans[0], []byte(`"optionId":"allow-once"`)) {
		t.Fatalf("agent answers %s", ans)
	}
	if _, err := h.deliver(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: "per_unknown", Outcome: outcome}); !contract.IsCode(err, contract.CodeUnknownRequest) {
		t.Fatalf("unknown request: %v", err)
	}
}

// The agent gets an answer built from the option that this device checked, never the router's own text: with a key twice,
// or in another case, the agent's parser would read another option. An option that the question does not offer is
// refused, and the question stays open.
func TestTheAgentGetsTheAnswerThatWasChecked(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	ask := func(promptID string) (answer func(outcome string) error) {
		asked := len(h.eventsOf(sidA, contract.EventPermissionRequested))
		h.mustPrompt(sidA, 2, promptID, "fake:permission")
		h.waitFor("the question", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventPermissionRequested)) > asked })
		req := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
		return func(outcome string) error {
			_, err := h.deliver(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: req.RequestID,
				Outcome: contract.AcpRequestPermissionOutcome(outcome)})
			return err
		}
	}
	answer := ask("prm_1")
	for outcome, code := range map[string]contract.ErrorCode{
		`{"outcome":"selected","optionId":"exit-plan-default"}`:                        contract.CodeModeNotAllowed, // the agent's, in another question
		`{"outcome":"selected","optionId":"allow-once","optionId":"exit-plan-bypass"}`: contract.CodeModeNotAllowed, // the last key counts
		`{"outcome":"selected","OptionId":"allow-once"}`:                               contract.CodeModeNotAllowed,
		`{"Outcome":"cancelled"}`:                                                      contract.CodeInvalidRequest,
		`[]`:                                                                           contract.CodeInvalidRequest,
	} {
		if err := answer(outcome); !contract.IsCode(err, code) {
			t.Fatalf("%s: %v, want %s", outcome, err, code)
		}
	}
	settle()
	if got := h.acpAgent(0).Answers(); len(got) != 0 {
		t.Fatalf("the agent got %s", got)
	}
	if err := answer(`{"outcome":"selected","OptionId":"exit-plan-bypass","optionId":"allow-once","updatedPermissions":[]}`); err != nil {
		t.Fatal(err)
	}
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	h.waitState(sidA, contract.HolderIdle)
	if err := ask("prm_2")(`{"outcome":"cancelled","optionId":"allow-with-updates"}`); err != nil {
		t.Fatal(err)
	}
	h.waitFor("both answers", func([]contract.Message) bool { return len(h.acpAgent(0).Answers()) == 2 })
	got := h.acpAgent(0).Answers()
	if string(got[0]) != `{"outcome":{"optionId":"allow-once","outcome":"selected"}}` || string(got[1]) != `{"outcome":{"outcome":"cancelled"}}` {
		t.Fatalf("the agent got %s", got)
	}
}

func TestElicitationRelay(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", `fake:elicit {"type":"object","properties":{"name":{"type":"string"}}}`)
	h.waitEvent(sidA, contract.EventElicitationRequested, nil)
	req := lastOf[*contract.ElicitationRequestedData](t, h, sidA, contract.EventElicitationRequested)
	if !strings.HasPrefix(req.RequestID, contract.IDPrefixElicitationRequest) || !bytes.Contains(req.RequestedSchema, []byte("name")) {
		t.Fatalf("elicitation.requested %+v", req)
	}
	resp := contract.AcpCreateElicitationResponse(`{"action":"accept","content":{"name":"Ada"}}`)
	h.mustAck(&contract.SessionElicitationResponseMsg{SessionID: sidA, Epoch: 2, RequestID: req.RequestID, Response: resp})
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if ans := h.acpAgent(0).Answers(); len(ans) != 1 || !bytes.Contains(ans[0], []byte(`"Ada"`)) {
		t.Fatalf("agent answers %s", ans)
	}
}

// planExitAgent makes the agents of h ask Claude's plan-exit question on every prompt, with the options named, and go to
// the mode that asks at "Yes, manually approve edits", as the adapter reports it (questionAgent).
func planExitAgent(h *harness, offered []string) (answers func() []string) {
	names := map[string][2]string{
		"exit-plan-auto":         {"Yes, and use auto mode", "allow_always"},
		"exit-plan-bypass":       {"Yes, and bypass permissions", "allow_always"},
		"exit-plan-accept-edits": {"Yes, auto-accept edits", "allow_always"},
		"exit-plan-default":      {"Yes, manually approve edits", "allow_once"},
		"reject":                 {"No, keep planning", "reject_once"},
	}
	var options []map[string]any
	for _, id := range offered {
		options = append(options, map[string]any{"optionId": id, "name": names[id][0], "kind": names[id][1]})
	}
	return questionAgent(h, map[string]any{"toolCallId": "tc_plan", "title": "Ready to code?", "kind": "switch_mode", "status": "pending"}, options, func(s *scripted, chosen string) {
		if chosen == "exit-plan-default" {
			s.update(sidA, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "default"})
		}
	})
}

// questionAgent makes the agents of h ask one permission question on every prompt and end the turn once it is answered,
// after answered. answers lists what the agents got: the option ids, and "mode <id>" for a session/set_mode.
func questionAgent(h *harness, toolCall map[string]any, options []map[string]any, answered func(s *scripted, chosen string)) (answers func() []string) {
	var mu sync.Mutex
	var got []string
	note := func(s string) {
		mu.Lock()
		got = append(got, s)
		mu.Unlock()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.script = func(p *fakes.Process) { // spawn holds h.mu
		s := &scripted{p: p}
		go func() {
			r := bufio.NewReader(p.AgentIn())
			var prompt json.RawMessage
			for {
				line, err := r.ReadBytes('\n')
				if err != nil {
					p.Exit(nil)
					return
				}
				var m struct {
					rpcIn
					Result struct {
						Outcome struct {
							OptionID string `json:"optionId"`
						} `json:"outcome"`
					} `json:"result"`
				}
				if json.Unmarshal(line, &m) != nil {
					continue
				}
				switch m.Method {
				case "": // the answer to the question
					note(m.Result.Outcome.OptionID)
					if answered != nil {
						answered(s, m.Result.Outcome.OptionID)
					}
					s.reply(prompt, map[string]any{"stopReason": "end_turn"})
				case "session/prompt":
					prompt = m.ID
					s.write(map[string]any{"jsonrpc": "2.0", "id": 900, "method": "session/request_permission", "params": map[string]any{"sessionId": sidA,
						"toolCall": toolCall, "options": options}})
				case "session/set_mode":
					var prm struct {
						ModeID string `json:"modeId"`
					}
					_ = json.Unmarshal(m.Params, &prm)
					note("mode " + prm.ModeID)
					s.reply(m.ID, map[string]any{})
				default:
					basic(func(*scripted, rpcIn) {})(s, m.rpcIn)
				}
			}
		}()
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

// D-342 (agents.md §2.4): the plan-exit question loses the options that switch to a mode this device does not take
// from the web: Auto and Bypass permissions everywhere, and Accept edits on a laptop whose list leaves it out. An
// answer naming one is refused and the question stays open. In their place stands "Yes, and accept edits" where the
// agent did not offer it and the device takes that mode. Lunafold answers nothing itself: the owner's answer from what is
// left reaches the agent; for that option it is the agent's own "Yes", and Accept edits is set once Plan mode ended.
func TestPlanExitOptionsIntoModesOffTheListAreLeftOut(t *testing.T) {
	for _, tc := range []struct {
		name    string
		role    contract.DeviceKind
		list    []string
		offered []string
		kept    []string
		answer  string
		got     []string
	}{
		{"machine", contract.DeviceMachine, nil, []string{"exit-plan-auto", "exit-plan-bypass", "exit-plan-default", "reject"},
			[]string{"exit-plan-accept-edits", "exit-plan-default", "reject"}, "exit-plan-accept-edits", []string{"exit-plan-default", "mode acceptEdits"}},
		{"the agent offers it itself", contract.DeviceMachine, nil, []string{"exit-plan-auto", "exit-plan-accept-edits", "exit-plan-default", "reject"},
			[]string{"exit-plan-accept-edits", "exit-plan-default", "reject"}, "exit-plan-accept-edits", []string{"exit-plan-accept-edits"}},
		{"laptop without Accept edits", contract.DeviceLaptop, []string{"default", "plan"}, []string{"exit-plan-auto", "exit-plan-accept-edits", "exit-plan-default", "reject"},
			[]string{"exit-plan-default", "reject"}, "exit-plan-default", []string{"exit-plan-default"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(d *Deps) { d.Role, d.RemoteModes = tc.role, modesOf(tc.list...) })
			answers := planExitAgent(h, tc.offered)
			h.ready(sidA, 2)
			h.mustPrompt(sidA, 2, "prm_1", "plan the change")
			h.waitEvent(sidA, contract.EventPermissionRequested, nil)
			req := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
			var ids []string
			for _, o := range req.Options {
				ids = append(ids, optionID(o))
			}
			if !slices.Equal(ids, tc.kept) {
				t.Fatalf("options %v, want %v", ids, tc.kept)
			}
			answer := func(optionID string) error {
				_, err := h.deliver(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: req.RequestID,
					Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"` + optionID + `"}`)})
				return err
			}
			if err := answer("exit-plan-auto"); !contract.IsCode(err, contract.CodeModeNotAllowed) {
				t.Fatalf("an answer naming Auto: %v, want mode_not_allowed", err)
			}
			settle()
			if got := answers(); len(got) != 0 {
				t.Fatalf("the agent got %v", got)
			}
			if err := answer(tc.answer); err != nil {
				t.Fatalf("an offered option: %v", err)
			}
			h.waitEvent(sidA, contract.EventTurnEnded, nil)
			h.advanceUntil("the agent's answers", 50*time.Millisecond, agentFollowUp, func() bool { return slices.Equal(answers(), tc.got) })
			if tc.got[len(tc.got)-1] == "mode acceptEdits" {
				h.waitFor("the mode's record", func([]contract.Message) bool {
					evs := h.modeEvents(sidA)
					return len(evs) == 2 && evs[1][1] == contract.AcceptEditsMode
				})
			}
		})
	}
}

// "Yes, allow all edits during this session" is Accept edits under another name: a laptop that does not take that mode
// from the web leaves it out of an edit's question. Another question's "don't ask again" stays.
func TestAllowAllEditsIsLeftOutWhereAcceptEditsIs(t *testing.T) {
	opt := func(id, kind string) contract.AcpPermissionOption {
		return contract.AcpPermissionOption(`{"optionId":"` + id + `","name":"` + id + `","kind":"` + kind + `"}`)
	}
	opts := []contract.AcpPermissionOption{opt("allow-once", "allow_once"), opt(allowWithUpdates, "allow_always"), opt("reject", "reject_once")}
	for _, tc := range []struct {
		list []string
		call string
		kept int
	}{{[]string{"default", "plan"}, "edit", 2}, {[]string{"default", "plan"}, "execute", 3}, {nil, "edit", 3}} {
		s := &session{e: &Engine{d: Deps{Role: contract.DeviceLaptop, RemoteModes: modesOf(tc.list...)}}}
		q := s.offered(contract.AcpToolCallUpdate(`{"toolCallId":"t","kind":"`+tc.call+`"}`), opts)
		left := !slices.ContainsFunc(q.opts, func(o contract.AcpPermissionOption) bool { return optionID(o) == allowWithUpdates })
		if len(q.opts) != tc.kept || left != (tc.kept == 2) || q.acceptEdits {
			t.Errorf("%v %s: %d options, allow all edits left out: %v", tc.list, tc.call, len(q.opts), left)
		}
	}
}

// A reply that the agent goes on with by itself can ask before the session is ready here. The question waits for that:
// answered at once it would be Lunafold's answer, a cancelled one that ends the reply.
func TestAQuestionDuringTheStartWaitsForTheOwner(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Role = contract.DeviceMachine })
	asked, answered := make(chan struct{}), make(chan string, 1)
	h.script = func(p *fakes.Process) {
		s := &scripted{p: p}
		go func() {
			r := bufio.NewReader(p.AgentIn())
			for {
				line, err := r.ReadBytes('\n')
				if err != nil {
					p.Exit(nil)
					return
				}
				var m struct {
					rpcIn
					Result struct {
						Outcome json.RawMessage `json:"outcome"`
					} `json:"result"`
				}
				if json.Unmarshal(line, &m) != nil {
					continue
				}
				switch m.Method {
				case "":
					answered <- string(m.Result.Outcome)
				case "session/resume":
					s.write(map[string]any{"jsonrpc": "2.0", "id": 900, "method": "session/request_permission", "params": map[string]any{"sessionId": sidA,
						"toolCall": map[string]any{"toolCallId": "tc_1", "title": "rm -rf build", "kind": "execute"}, "options": []map[string]any{{"optionId": "allow-once", "name": "Yes", "kind": "allow_once"}}}})
					go func() {
						<-asked
						s.reply(m.ID, resumed("default"))
					}()
				default:
					basic(func(*scripted, rpcIn) {})(s, m.rpcIn)
				}
			}
		}()
	}
	h.grant(sidA, 2, cutReply)
	settle()
	select {
	case a := <-answered:
		t.Fatalf("answered %s while the session starts", a)
	default:
	}
	close(asked)
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	req := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
	h.mustAck(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: req.RequestID, Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"allow-once"}`)})
	select {
	case a := <-answered:
		if !strings.Contains(a, "allow-once") {
			t.Fatalf("the agent got %s", a)
		}
	case <-time.After(waitMax):
		t.Fatal("the owner's answer never reached the agent")
	}
}

// awaitingInputMaxS: the input and the turn are cancelled and the lease released with
// continuation input_timeout (modes.md §11).
func TestInputTimeoutReleases(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Settings = func() contract.Settings { return contract.Settings{AwaitingInputMaxS: 60} }
	})
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:permission")
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	settle()
	h.advance(59*time.Second, time.Second)
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released before awaitingInputMaxS")
	}
	h.advanceUntil("release", 500*time.Millisecond, 5*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	c := h.releases(sidA)[0].Continuation
	if !c.Needed || c.Reason != contract.ContinuationInputTimeout || c.TurnState != contract.TurnAwaitingPermission || c.TurnID == nil {
		t.Fatalf("continuation %+v", c)
	}
	res := lastOf[*contract.PermissionResolvedData](t, h, sidA, contract.EventPermissionResolved)
	if res.By != contract.ResolvedByRunner {
		t.Fatalf("resolved by %s", res.By)
	}
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndCancelled {
		t.Fatalf("turn.ended %+v", te)
	}
}

// The limit cuts the reply before its agent hears of it: an agent that ends its reply in that moment would else leave the
// session here, with nothing to go on with.
func TestInputTimeoutAsTheReplyEnds(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Settings = func() contract.Settings { return contract.Settings{AwaitingInputMaxS: 60} }
	})
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:permission")
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	s := h.e.session(sidA)
	s.mu.Lock()
	reply := s.turn
	s.mu.Unlock()
	h.on(contract.TypeSessionEvents, func(m contract.Message) (any, error) {
		if ev, ok := m.(*contract.SessionEventsMsg); ok && ev.Events[0].Type == contract.EventPermissionResolved {
			<-reply.done // the agent hears of the limit only after this event: its reply is over by then
		}
		return nil, nil
	})
	h.advanceUntil("the question's end", 500*time.Millisecond, 65*time.Second, func() bool { return h.hasEvent(sidA, contract.EventPermissionResolved, nil) })
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	h.waitFor("the release", func([]contract.Message) bool { return len(h.releases(sidA)) > 0 })
	if c := h.releases(sidA)[0].Continuation; !c.Needed || c.Reason != contract.ContinuationInputTimeout || c.TurnID == nil || *c.TurnID != reply.id {
		t.Fatalf("continuation %+v", c)
	}
	if ends := h.eventsOf(sidA, contract.EventTurnEnded); len(ends) != 1 {
		t.Fatalf("turn.ended %d times", len(ends))
	}
}

// CR-18: a credential rejected inside a turn ends the turn with agent_auth_failed, reports
// AgentAuthStatus ok:false and releases with the continuation; no session.error.
func TestAuthFailureInsideTurn(t *testing.T) {
	h := newHarness(t)
	method := "claude.ai"
	h.adapter.Auth = contract.AgentAuthStatus{Agent: "claude", OK: true, Method: &method}
	h.script = func(p *fakes.Process) {
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			s.fail(m.ID, -32000, "Authentication required")
		}))
	}
	cont := contract.Continuation{Needed: true, Reason: contract.ContinuationModeChange, TurnState: contract.TurnMidTurn}
	h.grant(sidA, 2, withContinuation(cont))
	h.advanceUntil("continuation turn", 500*time.Millisecond, 10*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded)
	if te.StopReason != contract.TurnEndError || te.Error == nil || te.Error.Code != contract.CodeAgentAuthFailed {
		t.Fatalf("turn.ended %+v", te)
	}
	if len(h.eventsOf(sidA, contract.EventSessionError)) != 0 {
		t.Fatal("session.error emitted for an auth failure")
	}
	if c := h.releases(sidA)[0].Continuation; !c.Needed || c.Reason != contract.ContinuationModeChange {
		t.Fatalf("release continuation %+v", c)
	}
	st := h.e.AgentAuth(context.Background())
	if len(st) != 1 || st[0].OK || !slices.Contains(st[0].Warnings, contract.WarnAgentAuthFailed) {
		t.Fatalf("auth status %+v", st)
	}
	// device.status goes out at once, at most every deviceStatusMinIntervalMs.
	h.advanceUntil("device.status", 500*time.Millisecond, 6*time.Second, func() bool {
		return slices.ContainsFunc(h.r.Sent(), func(m contract.Message) bool {
			d, ok := m.(*contract.DeviceStatusMsg)
			return ok && len(d.Status.Agents) == 1 && !d.Status.Agents[0].OK
		})
	})
	h.e.ClearAuthFailure()
	if st := h.e.AgentAuth(context.Background()); !st[0].OK {
		t.Fatal("auth failure not cleared")
	}
}

// agents.md §3.6, §3.10: the owner signs in on the machine while a reply runs, then deletes the old API key. The reply
// fails, but its agent started with that key, so the failure says nothing about the login: the device stays ok, and
// device.status goes out at once, so the router runs the prompt again. An agent started after the sign-in counts.
func TestAuthFailureOfAnAgentFromBeforeTheSignIn(t *testing.T) {
	h := newHarness(t)
	method := "claude.ai"
	h.adapter.Auth = contract.AgentAuthStatus{Agent: "claude", OK: true, Method: &method}
	fail := make(chan struct{})
	h.script = func(p *fakes.Process) {
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			<-fail
			s.fail(m.ID, -32000, "Invalid API key")
		}))
	}
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "go on")
	h.advance(time.Second, 100*time.Millisecond)
	h.e.ClearAuthFailure() // the sign-in
	statusQuiet(h)
	n := countType[*contract.DeviceStatusMsg](h)
	close(fail)
	h.advanceUntil("the release", 100*time.Millisecond, 5*time.Second, func() bool { return len(h.releases(sidA)) == 1 })
	te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded)
	if te.Error == nil || te.Error.Code != contract.CodeAgentAuthFailed {
		t.Fatalf("turn.ended %+v", te)
	}
	h.advanceUntil("device.status", 100*time.Millisecond, 7*time.Second, func() bool { return countType[*contract.DeviceStatusMsg](h) > n })
	if st := h.e.AgentAuth(context.Background()); !st[0].OK || slices.Contains(st[0].Warnings, contract.WarnAgentAuthFailed) {
		t.Fatalf("the old key's failure counts against the login: %+v", st)
	}
	h.waitGone(sidA)

	h.ready(sidA, 3)
	h.mustPrompt(sidA, 3, "prm_1", "go on")
	h.advanceUntil("the second release", 100*time.Millisecond, 5*time.Second, func() bool { return len(h.releases(sidA)) == 2 })
	if st := h.e.AgentAuth(context.Background()); st[0].OK || !slices.Contains(st[0].Warnings, contract.WarnAgentAuthFailed) {
		t.Fatalf("a failure with the login does not count: %+v", st)
	}
}

// agents.md §3.6: after a failed sign-in a reply that began since then and worked shows that the owner signed in again, which
// nothing else tells on a computer. One that ran at the time of the failure can have had its answer before: it says nothing.
func TestAReplyThatWorksEndsAFailedSignIn(t *testing.T) {
	h := newHarness(t)
	method := "claude.ai"
	h.adapter.Auth = contract.AgentAuthStatus{Agent: "claude", OK: true, Method: &method}
	done := make(chan struct{})
	h.script = func(p *fakes.Process) {
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			<-done
			s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
		}))
	}
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "a long reply")
	h.waitEvent(sidA, contract.EventTurnStarted, nil)
	h.advance(time.Second, 100*time.Millisecond)
	h.e.MarkAuthFailed() // of a session in a terminal beside it
	close(done)
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	statusQuiet(h)
	if st := h.e.AgentAuth(context.Background()); st[0].OK || !slices.Contains(st[0].Warnings, contract.WarnAgentAuthFailed) {
		t.Fatalf("a reply from before the failure ended it: %+v", st)
	}
	n := countType[*contract.DeviceStatusMsg](h)
	h.mustPrompt(sidA, 2, "prm_2", "again")
	h.advanceUntil("the end of the state", 100*time.Millisecond, 7*time.Second, func() bool { return h.e.AgentAuth(context.Background())[0].OK })
	h.advanceUntil("device.status", 100*time.Millisecond, 7*time.Second, func() bool { return countType[*contract.DeviceStatusMsg](h) > n })
}

// agents.md §3.6: only a reply to a prompt that went to the agent since the failure shows that the sign-in works. Nothing goes
// out for a prompt that ran in an earlier epoch, and what the agent goes on with by itself ends when its transcript does,
// also with a refusal.
func TestAReplyWithoutAPromptDoesNotEndAFailedSignIn(t *testing.T) {
	stillFailed := func(t *testing.T, h *harness) {
		t.Helper()
		h.waitState(sidA, contract.HolderIdle)
		if n := h.received(0, "session/prompt"); n != 0 {
			t.Fatalf("%d prompts went to the agent", n)
		}
		if st := h.e.AgentAuth(context.Background()); st[0].OK || !slices.Contains(st[0].Warnings, contract.WarnAgentAuthFailed) {
			t.Fatalf("the state ended: %+v", st)
		}
	}
	t.Run("one that ran before", func(t *testing.T) {
		keys := &fakeKeys{keys: map[string]contract.EventKeyInfo{"turn:trn_x:start": {Seq: 5}}}
		h := newHarness(t, func(d *Deps) {
			d.Events = events.New(events.Config{Router: d.Router, Leases: d.Leases, Clock: d.Clock, Keys: keys})
		})
		h.adapter.setTurn(sidA, contract.TurnIdle)
		h.adapter.setTranscript(t, sidA, userEvent(t, "u1", "fix the bug"))
		h.ready(sidA, 3)
		h.e.MarkAuthFailed() // of another session
		h.advance(time.Second, 100*time.Millisecond)
		prev := int64(2)
		if res, err := h.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: 3, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
			Content: []contract.PromptContentBlock{contract.TextBlock("fix the bug")}, DeliveredEpoch: &prev}}); err != nil || res == nil {
			t.Fatalf("prompt: %v %v", res, err)
		}
		h.waitEvent(sidA, contract.EventTurnEnded, nil)
		stillFailed(t, h)
	})
	t.Run("one the agent began by itself", func(t *testing.T) {
		h := newHarness(t)
		h.e.MarkAuthFailed()
		h.advance(time.Second, 100*time.Millisecond)
		h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn}))
		h.waitFor("resume", func([]contract.Message) bool { return h.spawns() == 1 && h.received(0, "session/resume") == 1 })
		settle()
		h.clk.Advance(time.Second)
		line := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + sidA + `","update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"API Error: 401"}}}}` + "\n"
		if _, err := h.proc(0).AgentOut().Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
		h.waitEvent(sidA, contract.EventTurnStarted, nil)
		h.adapter.setTurn(sidA, contract.TurnIdle)
		h.advanceUntil("turn.ended", 500*time.Millisecond, 10*time.Second, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) > 0 })
		stillFailed(t, h)
	})
}

// CR-24: an agent crash mid-turn restarts the agent and continues with agent_restarted.
func TestCrashRestartsAndContinues(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:crash")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded)
	if te.StopReason != contract.TurnEndError || te.Error == nil || te.Error.Code != contract.CodeAgentCrashed {
		t.Fatalf("turn.ended %+v", te)
	}
	h.waitFor("restart", func([]contract.Message) bool { return h.spawns() == 2 && h.received(1, "session/resume") == 1 })
	// The transcript is prepared for the next agent too: the last one can have died in a compaction (D-409).
	prepared := slices.DeleteFunc(h.agent.Calls(), func(c fakes.AgentCall) bool { return c.Method != "PrepareSession" })
	if len(prepared) != 2 || prepared[1].SessionID != sidA || prepared[1].Epoch != 2 || !prepared[1].LastHolder {
		t.Fatalf("PrepareSession calls %+v, want one per agent", prepared)
	}
	h.advanceUntil("continuation", 500*time.Millisecond, 10*time.Second, func() bool {
		return len(h.eventsOf(sidA, contract.EventTurnStarted)) == 2
	})
	if ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted); ts.Source != "continuation" {
		t.Fatalf("turn.started %+v", ts)
	}
	h.waitFor("continuation end", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released after one crash")
	}
}

// Once the engine stopped, a turn that ends with an auth failure or an agent crash is not
// handled: nothing is restarted, reported or released after shutdown.
func TestTurnEndAfterStopIsIgnored(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.stop()
	s := h.e.session(sidA)
	if s == nil {
		t.Fatal("no session")
	}
	s.endTurn(&turn{id: "trn_auth", done: make(chan struct{})}, "", &contract.ACPError{Code: acpAuthRequired, Message: "Authentication required"})
	s.endTurn(&turn{id: "trn_crash", done: make(chan struct{})}, "", contract.NewError(contract.CodeAgentCrashed, "exit status 1"))
	time.Sleep(200 * time.Millisecond)
	if n := h.spawns(); n != 1 || len(h.releases(sidA)) != 0 {
		t.Fatalf("turn end handled after the engine stopped (%d agents); sent: %s", n, h.summary())
	}
}

// A crash restart that is still starting the agent when the engine stops gives up quietly.
func TestCrashRestartAfterStopGivesUp(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.mu.Lock()
	h.script = func(p *fakes.Process) { serveScripted(p, func(*scripted, rpcIn) {}) } // never answers initialize
	h.mu.Unlock()
	h.mustPrompt(sidA, 2, "prm_1", "fake:crash")
	h.waitFor("restart", func([]contract.Message) bool { return h.spawns() == 2 })
	h.stop()
	time.Sleep(200 * time.Millisecond)
	if len(h.releases(sidA)) != 0 {
		t.Fatalf("released after the engine stopped; sent: %s", h.summary())
	}
}

// modes.md §11: cloud turns longer than turnMaxDurationS are cancelled with a notice.
func TestTurnTimeLimitOnMachine(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Role = contract.DeviceMachine
		d.Settings = func() contract.Settings { return contract.Settings{TurnMaxDurationS: 100} }
	})
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	settle()
	h.advance(99*time.Second, time.Second)
	if len(h.eventsOf(sidA, contract.EventTurnEnded)) != 0 {
		t.Fatal("turn ended before the limit")
	}
	h.advanceUntil("limit", 500*time.Millisecond, 5*time.Second, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) > 0 })
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndCancelled {
		t.Fatalf("turn.ended %+v", te)
	}
	notices := slices.DeleteFunc(h.eventsOf(sidA, contract.EventACPUpdate), func(e contract.CanonicalEventInput) bool {
		return !bytes.Contains(e.Data, []byte("Turn time limit reached"))
	})
	if len(notices) != 1 {
		t.Fatalf("notice events: %s", h.summary())
	}
	// The ACP notice shape: severity (info|warning|error|other) and title.
	var notice map[string]any
	if err := json.Unmarshal(decode[*contract.AcpUpdateData](t, notices[0]).Update, &notice); err != nil {
		t.Fatal(err)
	}
	if notice["sessionUpdate"] != "notice" || notice["severity"] != "warning" || notice["title"] != "Turn time limit reached" || len(notice) != 3 {
		t.Fatalf("notice %v", notice)
	}
}

// agents.md §2.4: the turn-end usage_update and current_mode_update become canonical events and
// update the snapshot.
func TestUsageAndModeUpdates(t *testing.T) {
	h := newHarness(t)
	h.script = func(p *fakes.Process) {
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			s.update(sidA, map[string]any{"sessionUpdate": "usage_update", "used": 1000, "size": 200000, "cost": map[string]any{"amount": 0.5, "currency": "USD"}})
			s.update(sidA, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "plan"})
			s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
		}))
	}
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "go")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	h.waitFor("mode event", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventACPUpdate)) == 2 })
	keys := map[string]bool{}
	for _, ev := range h.eventsOf(sidA, contract.EventACPUpdate) {
		keys[strings.SplitN(ev.EventKey, ":", 2)[0]] = true
		if d := decode[*contract.AcpUpdateData](t, ev); d.Source != "runner" {
			t.Fatalf("source %s", d.Source)
		}
		if strings.HasPrefix(ev.EventKey, "usage:") && ev.EventKey != contract.UsageEventKey(ts.TurnID) {
			t.Fatalf("usage key %s", ev.EventKey)
		}
	}
	if !keys["usage"] || !keys["mode"] {
		t.Fatalf("keys %v", keys)
	}
	h.waitFor("the state that the turn ends with", func([]contract.Message) bool { // the one before the prompt was idle, too
		st := h.states(sidA)
		return len(st) > 0 && st[len(st)-1].State == contract.HolderIdle && st[len(st)-1].Snapshot != nil && !st[len(st)-1].Snapshot.Usage.IsZero()
	})
	st := h.states(sidA)
	snap := st[len(st)-1].Snapshot
	u, ok := snap.Usage.Get()
	if !ok || u.Used != 1000 || u.Size != 200000 || u.CostUsd == nil || *u.CostUsd != 0.5 {
		t.Fatalf("usage snapshot %+v", snap.Usage)
	}
	modes, ok := snap.AgentModes.Get()
	if !ok || !bytes.Contains(modes, []byte(`"currentModeId":"plan"`)) {
		t.Fatalf("modes snapshot %s", modes)
	}
}

// The end of a turn waits for the router's ack of turn.ended. A prompt that comes in meanwhile starts the next turn, and
// the router must not hear "idle" after that: the phone would show it for the whole reply.
func TestPromptWhileATurnEnds(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	ending, acked := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.on(contract.TypeSessionEvents, func(m contract.Message) (any, error) {
		for _, ev := range m.(*contract.SessionEventsMsg).Events {
			if ev.Type == contract.EventTurnEnded {
				once.Do(func() { close(ending); <-acked })
			}
		}
		return nil, nil
	})
	h.mustPrompt(sidA, 2, "prm_1", "fake:echo one")
	<-ending
	d, err := h.prompt(sidA, 2, "prm_2", "fake:sleep 600000")
	if err != nil {
		t.Fatal(err)
	}
	settle() // its turn begins
	close(acked)
	if _, err := d.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := h.e.session(sidA)
	h.advanceUntil("the end of the first turn", time.Millisecond, 10*time.Millisecond, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.idleStop != nil
	})
	if st := h.states(sidA); st[len(st)-1].State != contract.HolderRunning {
		t.Fatalf("a turn runs, and the router heard %q last", st[len(st)-1].State)
	}
}

// The router hears of a reply's state only after its start: a state that is asked for meanwhile waits for that one, or the
// router would take it for the word on a reply that it doesn't know.
func TestNoStateBeforeAReplysStart(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	starting, acked := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.on(contract.TypeSessionEvents, func(m contract.Message) (any, error) {
		for _, ev := range m.(*contract.SessionEventsMsg).Events {
			if ev.Type == contract.EventTurnStarted {
				once.Do(func() { close(starting); <-acked })
			}
		}
		return nil, nil
	})
	before := len(h.states(sidA))
	if _, err := h.prompt(sidA, 2, "prm_1", "fake:sleep 600000"); err != nil {
		t.Fatal(err)
	}
	<-starting
	go h.e.session(sidA).sendState()
	settle()
	if st := h.states(sidA); len(st) != before {
		t.Errorf("the router heard %+v before turn.started", st[len(st)-1])
	}
	close(acked)
	h.waitState(sidA, contract.HolderRunning)
}

// CR-3: a prompt delivered in an earlier epoch that already reached the transcript is announced
// and continued instead of being sent again.
func TestRequeuedPromptAlreadyRan(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 3)
	h.adapter.setTurn(sidA, contract.TurnMidTurn)
	prev := int64(2)
	res, err := h.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: 3, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
		Content: []contract.PromptContentBlock{contract.TextBlock("fix the bug")}, DeliveredEpoch: &prev}})
	if err != nil || res == nil {
		t.Fatalf("prompt: %v %v", res, err)
	}
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	starts := h.eventsOf(sidA, contract.EventTurnStarted)
	if len(starts) != 1 {
		t.Fatalf("turn.started events: %d", len(starts))
	}
	if ts := decode[*contract.TurnStartedData](t, starts[0]); ts.PromptID == nil || *ts.PromptID != "prm_1" {
		t.Fatalf("turn.started %+v", ts)
	}
	if h.received(0, "session/prompt") != 1 {
		t.Fatal("continuation not sent")
	}
}

type fakeKeys struct {
	mu   sync.Mutex
	keys map[string]contract.EventKeyInfo
	err  error
}

func (f *fakeKeys) EventKeys(context.Context, string, string) (map[string]contract.EventKeyInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.keys), f.err
}

func userEvent(t *testing.T, uuid, text string) contract.CanonicalEventInput {
	t.Helper()
	u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "messageId": uuid, "content": map[string]any{"type": "text", "text": text}})
	ev, err := contract.NewEvent("msg:"+uuid+":0", 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

// CR-3 (handoff.md §11 rule 7) on an ended turn: a user record with the prompt's text after the
// router's last turn.started means it ran: turn.started {promptId} and turn.ended, nothing sent.
// The same text known to the router before its last turn.started does not count. While the router's keys cannot be
// read nothing is guessed: the device asks again (D-604).
func TestRequeuedPromptTranscriptCheck(t *testing.T) {
	prev := int64(2)
	requeued := func(id string) *contract.SessionPromptMsg {
		return &contract.SessionPromptMsg{SessionID: sidA, Epoch: 3, Prompt: contract.QueuedPrompt{PromptID: id,
			Content: []contract.PromptContentBlock{contract.TextBlock("fix the bug")}, DeliveredEpoch: &prev}}
	}
	start := func(seq int64) contract.EventKeyInfo { return contract.EventKeyInfo{Seq: seq} }
	for _, tc := range []struct {
		name string
		keys map[string]contract.EventKeyInfo
		err  error
		ran  bool
	}{
		{"after the last turn.started", map[string]contract.EventKeyInfo{"msg:u0:0": {Seq: 3}, "turn:trn_x:start": start(5)}, nil, true},
		{"uploaded after the last turn.started", map[string]contract.EventKeyInfo{"msg:u0:0": {Seq: 3}, "turn:trn_x:start": start(5), "msg:u1:0": {Seq: 6}}, nil, true},
		{"only before the last turn.started", map[string]contract.EventKeyInfo{"msg:u0:0": {Seq: 3}, "msg:u1:0": {Seq: 4}, "turn:trn_x:start": start(5)}, nil, false},
		{"router keys unavailable at first", map[string]contract.EventKeyInfo{"msg:u0:0": {Seq: 3}, "turn:trn_x:start": start(5)}, contract.NewError(contract.CodeUnavailable, "offline"), true},
		{"router refuses its keys", nil, contract.NewError(contract.CodeForbidden, "no"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keys := &fakeKeys{keys: tc.keys, err: tc.err}
			h := newHarness(t, func(d *Deps) {
				d.Events = events.New(events.Config{Router: d.Router, Leases: d.Leases, Clock: d.Clock, Keys: keys})
			})
			h.adapter.setTurn(sidA, contract.TurnIdle)
			h.adapter.setTranscript(t, sidA, userEvent(t, "u0", "fix the bug"), userEvent(t, "u1", "fix the bug"))
			h.ready(sidA, 3)
			if res, err := h.deliver(requeued("prm_1")); err != nil || res == nil {
				t.Fatalf("prompt: %v %v", res, err)
			}
			if contract.IsCode(tc.err, contract.CodeUnavailable) {
				h.advance(20*time.Second, 250*time.Millisecond)
				if n := len(h.eventsOf(sidA, contract.EventTurnStarted)); n != 0 || h.received(0, "session/prompt") != 0 {
					t.Fatalf("%d replies began on a guess", n)
				}
				keys.mu.Lock()
				keys.err = nil
				keys.mu.Unlock()
				h.advanceUntil("the next look", 250*time.Millisecond, 31*time.Second, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) > 0 })
			}
			h.waitEvent(sidA, contract.EventTurnEnded, nil)
			ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
			te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded)
			if ts.PromptID == nil || *ts.PromptID != "prm_1" || te.TurnID != ts.TurnID || te.StopReason != contract.TurnEndEndTurn {
				t.Fatalf("turn.started %+v turn.ended %+v", ts, te)
			}
			if sent := h.received(0, "session/prompt"); (sent == 0) != tc.ran {
				t.Fatalf("session/prompt sent %d times, already ran %v", sent, tc.ran)
			}
			h.waitState(sidA, contract.HolderIdle)
		})
	}
}

// CR-18: once a turn ran to its end the granted continuation is done; a later auth failure
// releases without it (the router re-queues the failed prompt).
func TestAuthFailureAfterContinuationReleasesWithoutIt(t *testing.T) {
	h := newHarness(t)
	var prompts atomic.Int32
	h.script = func(p *fakes.Process) {
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			if prompts.Add(1) == 1 {
				s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
				return
			}
			s.fail(m.ID, -32000, "Authentication required")
		}))
	}
	h.grant(sidA, 2, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationModeChange, TurnState: contract.TurnMidTurn}))
	h.advanceUntil("continuation turn", 500*time.Millisecond, 10*time.Second, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 1 })
	h.waitState(sidA, contract.HolderIdle)
	h.mustPrompt(sidA, 2, "prm_1", "go")
	rel := h.waitRelease(sidA)
	if rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationNone {
		t.Fatalf("release continuation %+v", rel.Continuation)
	}
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.Error == nil || te.Error.Code != contract.CodeAgentAuthFailed {
		t.Fatalf("turn.ended %+v", te)
	}
}

// agents.md §2.4: image blocks offloaded to blobs are sent with base64 data.
func TestImagePromptInlined(t *testing.T) {
	store := fakes.NewStorage(devID, "laptop", time.Now)
	png := []byte("\x89PNG fake image")
	sha := contract.SHA256Hex(png)
	if err := store.PutBlobs(context.Background(), []contract.BlobSource{{SHA256: sha, Size: int64(len(png)), Open: func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(png)), nil
	}}}); err != nil {
		t.Fatal(err)
	}
	got := make(chan json.RawMessage, 1)
	h := newHarness(t, func(d *Deps) { d.Storage = store })
	h.script = func(p *fakes.Process) {
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			got <- m.Params
			s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
		}))
	}
	h.ready(sidA, 2)
	d, err := h.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: 2, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
		Content: []contract.PromptContentBlock{contract.TextBlock("look"), contract.ImageBlobBlock(sha, "image/png")}}})
	if err != nil || d == nil {
		t.Fatal(err)
	}
	var params struct {
		Prompt []map[string]string `json:"prompt"`
	}
	select {
	case raw := <-got:
		if err := json.Unmarshal(raw, &params); err != nil {
			t.Fatal(err)
		}
	case <-time.After(waitMax):
		t.Fatal("no session/prompt")
	}
	if len(params.Prompt) != 2 || params.Prompt[1]["type"] != "image" || params.Prompt[1]["mimeType"] != "image/png" ||
		params.Prompt[1]["data"] == "" || params.Prompt[1]["uri"] != "" {
		t.Fatalf("prompt blocks %+v", params.Prompt)
	}
}
