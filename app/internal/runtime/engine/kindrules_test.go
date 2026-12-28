package engine

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
)

// ownModes is an adapter whose modes are its agent's own; nil: the agent has none.
type ownModes struct {
	*tAdapter
	modes []contract.AgentModeName
}

func (a *ownModes) PhoneModes() []contract.AgentModeName { return a.modes }
func (a *ownModes) Name() string                         { return "Simple" }

// simple adds the agent "simple", whose sessions move as text between replies, with these modes (id=name).
func (h *harness) simple(modes ...string) *tAdapter {
	h.t.Helper()
	ad := &tAdapter{Adapter: fakes.NewAdapter(), turns: map[string]contract.TurnState{}, files: map[string]string{}}
	ad.KindValue, ad.SpawnFunc = "simple", h.spawn
	ad.Auth = contract.AgentAuthStatus{Agent: "simple", OK: true}
	ad.Caps = contract.AgentCaps{ACPResume: true, ElicitationForm: true}
	own := &ownModes{tAdapter: ad}
	for _, m := range modes {
		id, name, _ := strings.Cut(m, "=")
		own.modes = append(own.modes, contract.AgentModeName{ID: id, Name: name})
	}
	if len(modes) == 1 && modes[0] == "" {
		own.modes = []contract.AgentModeName{}
	}
	if err := h.e.AddAgent(Agent{Adapter: own, State: fakes.NewAgentState()}); err != nil {
		h.t.Fatal(err)
	}
	return ad
}

// asked makes every agent answer like basic, and collects the modes that it was asked for. It is in "start" at first.
func (h *harness) asked() (modes func() []string) {
	var mu sync.Mutex
	var got []string
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(s *scripted, m rpcIn) {
			switch m.Method {
			case "session/set_mode":
				var in struct{ ModeID string }
				_ = json.Unmarshal(m.Params, &in)
				mu.Lock()
				got = append(got, in.ModeID)
				mu.Unlock()
				s.reply(m.ID, map[string]any{})
			case "session/resume":
				s.reply(m.ID, resumed("start"))
			default:
				basic(func(s *scripted, m rpcIn) { s.reply(m.ID, map[string]any{"stopReason": "end_turn"}) })(s, m)
			}
		})
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

// A session starts in a mode of its own agent, and a page picks no other: Claude's lists, and a yes to one of Claude's
// modes, say nothing about another agent's.
func TestANewSessionStartsInAModeOfItsAgent(t *testing.T) {
	list := []string{"build=Build", "plan=Plan"}
	for _, tc := range []struct {
		name, mode string // "": the request names none
		modes      []string
		want       string
		refused    string
	}{
		{"the first one", "", list, "build", ""},
		{"the default of an older router", "default", list, "build", ""},
		{"a picked one", "plan", list, "plan", ""},
		{"one of Claude's", "acceptEdits", list, "", `does not take "acceptEdits" for Simple`},
		{"one of the owner's yes to Claude", "bypassPermissions", list, "", `for Simple from the web app`},
		{"none", "", nil, "", ""},
		{"none that asks", "", []string{""}, "", "no mode in which it asks you first"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(d *Deps) { d.Covers = func(string) bool { return true } })
			h.simple(tc.modes...)
			modes := h.asked()
			m := h.createMsg("req_1", tc.mode, "hi")
			m.Agent = "simple"
			h.mustAck(m)
			if tc.refused != "" {
				h.waitFor("session.create_failed", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
				if e := h.createFailures()[0].Error; e.Code != contract.CodeModeNotAllowed || !strings.Contains(e.Message, tc.refused) || h.spawns() != 0 {
					t.Errorf("refused with %+v after %d starts", e, h.spawns())
				}
				return
			}
			h.waitEvent(sidB, contract.EventTurnEnded, nil)
			want := []string{tc.want}
			if tc.want == "" {
				want = nil
			}
			if got := modes(); !slices.Equal(got, want) {
				t.Errorf("the agent was asked for %q, want %q", got, want)
			}
		})
	}
}

// A session that comes here goes on in the mode that the router knows when its agent has it, else in the first one.
func TestAGrantedSessionGoesOnInAModeOfItsAgent(t *testing.T) {
	for granted, want := range map[string][]string{"plan": {"plan"}, "gone": {"build"}, "": {"build"}, "bypassPermissions": {"build"}} {
		h := newHarness(t, func(d *Deps) { d.Covers = func(string) bool { return true } })
		h.simple("build=Build", "plan=Plan")
		modes := h.asked()
		h.ready(sidB, 1, of("simple"), func(m *contract.LeaseGrantedMsg) {
			m.Session.AgentModeID, m.PickedModeID = &granted, granted
		})
		if got := modes(); !slices.Equal(got, want) {
			t.Errorf("granted in %q: the agent was asked for %q, want %q", granted, got, want)
		}
		if err := h.setMode("msg_1", sidB, 1, "acceptEdits"); !contract.IsCode(err, contract.CodeModeNotAllowed) {
			t.Errorf("a mode of Claude's: %v", err)
		}
		h.stop()
	}
}

// An agent that does not answer is stopped and started once more, and then the session ends with one sentence: it never
// hangs in "starting" (agents.md §3.12).
func TestAnAgentThatDoesNotAnswer(t *testing.T) {
	for _, tc := range []struct {
		silent string
		starts int
	}{{"initialize", 2}, {"session/new", 1}, {"session/resume", 1}} {
		t.Run(tc.silent, func(t *testing.T) {
			h := newHarness(t)
			h.simple("build=Build")
			var ignored atomic.Int32
			h.script = func(p *fakes.Process) {
				serveScripted(p, func(s *scripted, m rpcIn) {
					if m.Method != tc.silent {
						basic(nil)(s, m)
						return
					}
					ignored.Add(1)
				})
			}
			var over func() bool
			var body func() contract.ErrorBody
			if tc.silent == "session/resume" {
				h.grant(sidB, 1, of("simple"))
				over = func() bool { return len(h.releases(sidB)) == 1 }
				body = func() contract.ErrorBody {
					return lastOf[*contract.SessionErrorData](t, h, sidB, contract.EventSessionError).Error
				}
			} else {
				m := h.createMsg("req_1", "", "hi")
				m.Agent = "simple"
				h.mustAck(m)
				over = func() bool { return len(h.createFailures()) == 1 }
				body = func() contract.ErrorBody { return h.createFailures()[0].Error }
			}
			limit := contract.AgentStartTimeoutMs*time.Millisecond + 30*time.Second
			h.waitFor("the start", func([]contract.Message) bool { return ignored.Load() == 1 })
			for i := 1; i < tc.starts; i++ {
				h.advanceUntil("the next start", time.Second, limit, func() bool { return int(ignored.Load()) == i+1 })
			}
			h.advanceUntil("the end of the start", time.Second, limit, over)
			said := map[int]string{1: "started but", 2: "was started twice and"}[tc.starts]
			if e := body(); e.Code != contract.CodeAgentCrashed || e.Message != "Simple "+said+" did not answer within 60 seconds, so Lunafold stopped it." {
				t.Errorf("it ended with %+v", e)
			}
			if h.spawns() != tc.starts {
				t.Errorf("%d starts, want %d", h.spawns(), tc.starts)
			}
			for i := range h.spawns() {
				h.advanceUntil("the end of the agent", time.Second, 30*time.Second, h.proc(i).Exited)
			}
		})
	}
}

// An agent that starts and is signed out keeps the message in the queue: the router hears of a sign-in that is missing, not
// of an error, and the status says it until a start works.
func TestASignedOutAgentKeepsThePrompt(t *testing.T) {
	h := newHarness(t)
	h.simple("build=Build")
	var signedIn atomic.Bool
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(s *scripted, m rpcIn) {
			if !signedIn.Load() && (m.Method == "session/resume" || m.Method == "session/new") {
				s.fail(m.ID, acpAuthRequired, "Authentication required")
				return
			}
			basic(nil)(s, m)
		})
	}
	state := func() contract.AgentState { return h.e.AgentAuth(context.Background())[1].State }
	cut := contract.Continuation{Needed: true, Reason: contract.ContinuationOwner, TurnState: contract.TurnMidTurn}
	h.grant(sidB, 1, of("simple"), withContinuation(cut))
	if c := h.waitRelease(sidB).Continuation; !c.Needed {
		t.Errorf("released with %+v, want what it was granted", c)
	}
	end := lastOf[*contract.TurnEndedData](t, h, sidB, contract.EventTurnEnded)
	if end.Error == nil || end.Error.Code != contract.CodeAgentAuthFailed || len(h.eventsOf(sidB, contract.EventSessionError)) != 0 || len(h.eventsOf(sidB, contract.EventTurnStarted)) != 0 {
		t.Errorf("turn.ended %+v, with %d errors", end, len(h.eventsOf(sidB, contract.EventSessionError)))
	}
	if got := state(); got != contract.AgentNeedsSignIn {
		t.Errorf("the status says %q", got)
	}

	m := h.createMsg("req_1", "", "hi")
	m.Agent = "simple"
	h.mustAck(m)
	h.waitFor("session.create_failed", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
	if e := h.createFailures()[0].Error; e.Code != contract.CodeAgentNotSignedIn || e.Message != "Simple is not signed in on this laptop." {
		t.Errorf("a new session failed with %+v", e)
	}

	signedIn.Store(true)
	h.ready(sidA, 1, of("simple"))
	if got := state(); got == contract.AgentNeedsSignIn {
		t.Error("the status still asks for a sign-in after a start that worked")
	}
}

// He can sign in with the agent's own command, of which nothing tells. An agent that said itself that nobody is signed in is
// asked again, one that only a start found signed out is not: its word was wrong.
func TestASignInWithoutLunafoldIsSeen(t *testing.T) {
	for _, own := range []bool{true, false} {
		h := newHarness(t)
		ad := h.simple("build=Build")
		if own {
			if err := ad.SignOut(t.Context(), nil, nil, nil); err != nil { // the engine asks it already
				t.Fatal(err)
			}
		}
		h.script = func(p *fakes.Process) {
			serveScripted(p, func(s *scripted, m rpcIn) {
				if m.Method == "session/new" {
					s.fail(m.ID, acpAuthRequired, "Authentication required")
					return
				}
				basic(nil)(s, m)
			})
		}
		m := h.createMsg("req_1", "", "hi")
		m.Agent = "simple"
		h.mustAck(m)
		h.waitFor("session.create_failed", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
		state := func() contract.AgentAuthStatus { return h.e.AgentAuth(context.Background())[1] }
		if st := state(); st.OK || st.State != contract.AgentNeedsSignIn {
			t.Fatalf("after the start: %+v", st)
		}
		if _, err := ad.SignIn(context.Background(), false, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if st := state(); st.OK != own {
				t.Errorf("asks itself %v: after he signed in the status is %+v", own, st)
			}
		}
	}
}

// What an agent says when it does not start reaches the page without its secrets, and cut.
func TestAnAgentsOwnWordsAreRedacted(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.RedactText = func(s string) string { return strings.ReplaceAll(s, "sk-secret", "[redacted]") }
	})
	h.simple("build=Build")
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(s *scripted, m rpcIn) {
			if m.Method == "session/new" {
				s.fail(m.ID, -32603, "no model\nfor the key sk-secret "+strings.Repeat("x", 1000))
				return
			}
			basic(nil)(s, m)
		})
	}
	m := h.createMsg("req_1", "", "hi")
	m.Agent = "simple"
	h.mustAck(m)
	h.waitFor("session.create_failed", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
	msg := h.createFailures()[0].Error.Message
	if !strings.HasPrefix(msg, "no model for the key [redacted] x") || len(msg) > contract.AgentErrorMaxChars+3 {
		t.Errorf("the page reads %q", msg)
	}
}

// Whatever cuts a reply of a simple agent, it has ended then as when the owner stops it: no other device goes on with it
// (handoff.md §13).
func TestACutReplyOfASimpleAgentIsOver(t *testing.T) {
	now := func(h *harness) {
		h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidB, Epoch: 1, Reason: contract.RevokeOwner, When: "now"})
	}
	for name, cut := range map[string]func(h *harness){
		"a move now": now,
		"a lid": func(h *harness) {
			h.e.Sleep(contract.ContinuationSleep, "system_sleep", contract.SleepFlushBudgetMs*time.Millisecond)
		},
		"a removed agent": func(h *harness) {
			go func() { _ = h.e.ReleaseAgent("simple") }()
		},
		"a move at a question": now,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.simple("default=Default")
			h.ready(sidB, 1, of("simple"))
			prompt := "fake:sleep 600000"
			if strings.HasSuffix(name, "question") {
				prompt = "fake:permission"
			}
			h.mustPrompt(sidB, 1, "prm_1", prompt)
			if prompt == "fake:permission" {
				h.waitEvent(sidB, contract.EventPermissionRequested, nil)
			}
			h.waitEvent(sidB, contract.EventTurnStarted, nil)
			go cut(h)
			h.advanceUntil("the release", 250*time.Millisecond, time.Minute, func() bool { return len(h.releases(sidB)) == 1 })
			if c := h.releases(sidB)[0].Continuation; c.Needed {
				t.Errorf("another device would go on with %+v", c)
			}
			if end := lastOf[*contract.TurnEndedData](t, h, sidB, contract.EventTurnEnded); end.StopReason != contract.TurnEndCancelled {
				t.Errorf("the reply ended with %s", end.StopReason)
			}
			h.waitGone(sidB)
			if !h.proc(0).Exited() {
				t.Error("the agent still runs")
			}
		})
	}
}

// A lease that goes at any moment of a simple agent's session leaves no agent behind, and is given back once.
func TestARevokeInEachPhaseOfASimpleAgent(t *testing.T) {
	revoke := &contract.LeaseRevokeMsg{SessionID: sidB, Epoch: 1, Reason: contract.RevokeOwner, When: "now"}
	for name, reach := range map[string]func(h *harness){
		"while it starts": func(h *harness) {
			h.script = func(p *fakes.Process) { serveScripted(p, func(*scripted, rpcIn) {}) }
			h.grant(sidB, 1, of("simple"))
			h.waitFor("the start", func([]contract.Message) bool { return h.spawns() == 1 })
		},
		"at rest": func(h *harness) { h.ready(sidB, 1, of("simple")) },
		"in a reply": func(h *harness) {
			h.ready(sidB, 1, of("simple"))
			h.mustPrompt(sidB, 1, "prm_1", "fake:sleep 600000")
		},
		"after a crash": func(h *harness) {
			h.ready(sidB, 1, of("simple"))
			h.mustPrompt(sidB, 1, "prm_1", "fake:crash")
			h.waitEvent(sidB, contract.EventTurnEnded, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.simple("default=Default")
			reach(h)
			h.mustAck(revoke)
			h.advanceUntil("the release", 250*time.Millisecond, time.Minute, func() bool { return len(h.releases(sidB)) > 0 })
			h.waitGone(sidB)
			settle()
			if n := len(h.releases(sidB)); n != 1 {
				t.Errorf("%d releases", n)
			}
			for i := range h.spawns() {
				if !h.proc(i).Exited() {
					t.Errorf("agent %d still runs", i)
				}
			}
		})
	}
}

// A simple agent that crashes goes on here at once: it does nothing by itself after a resume, so nobody waits for that.
func TestASimpleAgentGoesOnAfterACrash(t *testing.T) {
	h := newHarness(t)
	ad := h.simple("default=Default")
	h.ready(sidB, 1, of("simple"))
	ad.midReply(t, sidB, "fake:crash")
	h.mustPrompt(sidB, 1, "prm_1", "fake:crash")
	before := h.clk.Now()
	h.waitFor("the continuation", func([]contract.Message) bool { return len(h.eventsOf(sidB, contract.EventTurnStarted)) == 2 })
	if ts := lastOf[*contract.TurnStartedData](t, h, sidB, contract.EventTurnStarted); ts.Source != "continuation" || h.clk.Now() != before {
		t.Errorf("it went on with %+v after %s", ts, h.clk.Now().Sub(before))
	}
	h.waitState(sidB, contract.HolderIdle)
	h.mustPrompt(sidB, 1, "prm_2", "fake:sleep 600000")
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidB, Epoch: 1, Reason: "owner"})
	h.waitState(sidB, contract.HolderIdle)
	if end := lastOf[*contract.TurnEndedData](t, h, sidB, contract.EventTurnEnded); end.StopReason != contract.TurnEndCancelled || len(h.releases(sidB)) != 0 {
		t.Errorf("a Stop ended the reply with %+v", end)
	}
}

// The owner stops a reply, and the agent says nothing more: its process ends, the reply is over, and his next message goes to
// a new one.
func TestASimpleAgentThatHearsNoStop(t *testing.T) {
	h := newHarness(t)
	h.simple("default=Default")
	h.script = func(p *fakes.Process) { // spawn holds h.mu
		first := len(h.procs) == 1
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			if !first {
				s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
			}
		}))
	}
	h.ready(sidB, 1, of("simple"))
	h.mustPrompt(sidB, 1, "prm_1", "x")
	h.waitEvent(sidB, contract.EventTurnStarted, nil)
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidB, Epoch: 1, Reason: "owner"})
	from := h.clk.Now()
	h.advanceUntil("the end of the reply", 250*time.Millisecond, time.Minute, func() bool { return len(h.eventsOf(sidB, contract.EventTurnEnded)) == 1 })
	if end, took := lastOf[*contract.TurnEndedData](t, h, sidB, contract.EventTurnEnded), h.clk.Now().Sub(from); end.StopReason != contract.TurnEndCancelled || end.Error != nil || took > h.e.d.Timing.AcpCancelWait+h.e.d.Timing.KillGrace+time.Second {
		t.Errorf("after %s the reply ended with %+v", took, end)
	}
	if !h.proc(0).Exited() {
		t.Error("the first process still runs")
	}
	h.waitState(sidB, contract.HolderIdle)
	h.mustPrompt(sidB, 1, "prm_2", "y")
	h.waitFor("the next reply", func([]contract.Message) bool { return len(h.eventsOf(sidB, contract.EventTurnEnded)) == 2 })
	if end := lastOf[*contract.TurnEndedData](t, h, sidB, contract.EventTurnEnded); end.StopReason != contract.TurnEndEndTurn || h.spawns() != 2 || len(h.releases(sidB)) != 0 {
		t.Errorf("the next reply ended with %+v, %d processes, %d releases", end, h.spawns(), len(h.releases(sidB)))
	}
}

// A question stays open while the router is away, and its answer goes to the agent that asked. An option that has the name
// of one of Claude's is the agent's own here.
func TestAQuestionOfASimpleAgentOverAReconnect(t *testing.T) {
	h := newHarness(t)
	h.simple("default=Default")
	answers := questionAgent(h, map[string]any{"toolCallId": "call_1", "title": "Edit", "kind": "edit"}, []map[string]any{
		{"optionId": planExitAcceptEdits, "name": "Yes", "kind": "allow_once"}, {"optionId": allowWithUpdates, "name": "Always", "kind": "allow_always"}}, nil)
	h.ready(sidA, 1, of("simple"))
	h.mustPrompt(sidA, 1, "prm_1", "change it")
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	req := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
	if len(req.Options) != 2 {
		t.Fatalf("the owner got the options %s", req.Options)
	}
	h.r.SetState(contract.ConnDisconnected)
	h.e.OnDisconnect()
	h.advance(5*time.Second, time.Second)
	h.welcomeWith(h.lease(sidA, 1, contract.RunnerACP))
	h.waitFor("the open question again", func([]contract.Message) bool {
		s := h.states(sidA)
		return len(s) > 0 && s[len(s)-1].State == contract.HolderAwaitingPermission
	})
	h.mustAck(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 1, RequestID: req.RequestID,
		Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"` + planExitAcceptEdits + `"}`)})
	h.waitFor("the answer", func([]contract.Message) bool { return slices.Equal(answers(), []string{planExitAcceptEdits}) })
	h.waitState(sidA, contract.HolderIdle)
}

// A message that was cut is looked for as the record has it: without its secrets, and with a word for each picture. It is
// not sent a second time, and a reply that a simple agent left without an end says nothing about the next message.
func TestARequeuedPromptOfASimpleAgent(t *testing.T) {
	prev := int64(1)
	image := contract.PromptContentBlock(`{"type":"image","data":"aGk=","mimeType":"image/png"}`)
	for _, tc := range []struct {
		name, record string
		ran          bool
	}{
		{"it ran", "use [redacted] for it\n[image]", true},
		{"another one ran", "something else", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keys := &fakeKeys{keys: map[string]contract.EventKeyInfo{"turn:trn_x:start": {Seq: 5}}}
			h := newHarness(t, func(d *Deps) {
				d.RedactText = func(s string) string { return strings.ReplaceAll(s, "sk-secret", "[redacted]") }
				d.Events = events.New(events.Config{Router: d.Router, Leases: d.Leases, Clock: d.Clock, Keys: keys})
			})
			ad := h.simple("default=Default")
			ad.midReply(t, sidB, tc.record)
			h.ready(sidB, 2, of("simple"))
			if _, err := h.deliver(&contract.SessionPromptMsg{SessionID: sidB, Epoch: 2, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
				Content: []contract.PromptContentBlock{contract.TextBlock("use sk-secret for it"), image}, DeliveredEpoch: &prev}}); err != nil {
				t.Fatal(err)
			}
			h.waitEvent(sidB, contract.EventTurnEnded, nil)
			// When it ran, its cut reply goes on with a prompt of Lunafold's; else the message itself goes.
			if asked := len(ad.promptedFor()) == 1; asked != tc.ran {
				t.Errorf("it was taken for one that ran: %v, want %v", asked, tc.ran)
			}
		})
	}
}

// An agent that the owner removes goes with its sessions, also with one that is just being made, and nothing of it starts
// any more. The other agents' sessions stay.
func TestAnAgentIsRemovedWhileItsSessionsRun(t *testing.T) {
	h := newHarness(t)
	h.simple("default=Default")
	h.ready(sidA, 1)
	h.ready(sidB, 1, of("simple"))
	h.mustPrompt(sidB, 1, "prm_1", "fake:sleep 600000")
	gone := make(chan error, 1)
	go func() { gone <- h.e.ReleaseAgent("simple") }()
	h.waitFor("the end of its session", func([]contract.Message) bool { return len(h.releases(sidB)) == 1 })
	h.advanceUntil("the agent's leave", 100*time.Millisecond, 10*time.Second, func() bool { return len(gone) == 1 })
	if err := <-gone; err != nil {
		t.Fatal(err)
	}
	starts := h.spawns()
	h.grant(sidB, 2, of("simple"))
	h.waitFor("the second release", func([]contract.Message) bool { return len(h.releases(sidB)) == 2 })
	if err := h.e.RemoveAgent("simple"); err != nil || h.spawns() != starts {
		t.Errorf("removed: %v, with %d more starts", err, h.spawns()-starts)
	}
	if h.e.session(sidA) == nil || len(h.releases(sidA)) != 0 {
		t.Error("Claude's session went too")
	}
	if err := h.e.ReleaseAgent("claude"); err == nil {
		t.Error("the agent of the terminals went")
	}
}

// Two kinds work side by side: each gets its own prompt, and a crash of one leaves the other's reply alone.
func TestTwoKindsReplyAtOnce(t *testing.T) {
	h := newHarness(t)
	h.simple("default=Default")
	h.ready(sidA, 1)
	h.ready(sidB, 1, of("simple"))
	h.mustPrompt(sidA, 1, "prm_1", "fake:sleep 600000")
	h.mustPrompt(sidB, 1, "prm_2", "fake:crash")
	// Its message goes again, since the fake wrote nothing down, and crashes the next one too: more can come at any moment.
	h.waitFor("the second agent again", func([]contract.Message) bool { return h.spawns() >= 3 })
	h.waitFor("its reply goes on", func([]contract.Message) bool { return len(h.eventsOf(sidB, contract.EventTurnStarted)) >= 2 })
	if n := len(h.eventsOf(sidA, contract.EventTurnEnded)); n != 0 || h.proc(0).Exited() {
		t.Errorf("Claude's reply ended with the other's (%d ends)", n)
	}
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 1, Reason: "owner"})
	h.waitState(sidA, contract.HolderIdle)
}
