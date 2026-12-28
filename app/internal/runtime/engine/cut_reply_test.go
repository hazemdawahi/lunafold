package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// A reply that was cut, seen from the device that goes on with it (handoff.md §11, D-603, D-604): no session.state before
// it is dealt with, its message runs once and is never lost, and it is handed on when the session leaves first. The agents
// of these tests say something right after every resume (talkative), as the real adapter does.

// cutWorld is what outlives a machine: the stored conversation, and the event keys that the router has.
type cutWorld struct {
	mu     sync.Mutex
	conv   []contract.CanonicalEventInput
	turn   contract.TurnState
	keys   map[string]contract.EventKeyInfo
	keyErr error
	seq    int64
}

func newCutWorld() *cutWorld {
	return &cutWorld{turn: contract.TurnIdle, keys: map[string]contract.EventKeyInfo{}, seq: 100}
}

func (w *cutWorld) EventKeys(context.Context, string, string) (map[string]contract.EventKeyInfo, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return maps.Clone(w.keys), w.keyErr
}

func (w *cutWorld) know(keys ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, k := range keys {
		w.seq++
		w.keys[k] = contract.EventKeyInfo{EventKey: k, Seq: w.seq}
	}
}

func (w *cutWorld) failKeys(err error) {
	w.mu.Lock()
	w.keyErr = err
	w.mu.Unlock()
}

// say adds a user message of the text blocks to the conversation.
func (w *cutWorld) say(uuid string, texts ...string) {
	for i, text := range texts {
		w.add(fmt.Sprintf("msg:%s:%d", uuid, i), map[string]any{"sessionUpdate": "user_message_chunk", "messageId": uuid, "content": map[string]any{"type": "text", "text": text}})
	}
}

func (w *cutWorld) add(key string, update map[string]any) {
	u, _ := json.Marshal(update)
	ev, err := contract.NewEvent(key, 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
	if err != nil {
		panic(err)
	}
	w.mu.Lock()
	w.conv = append(w.conv, ev)
	w.mu.Unlock()
}

func (w *cutWorld) turnIs(ts contract.TurnState) {
	w.mu.Lock()
	w.turn = ts
	w.mu.Unlock()
}

// cutMachine is one device of the world and what its agent got.
type cutMachine struct {
	*harness
	w    *cutWorld
	mu2  sync.Mutex
	got  [][]map[string]string // the blocks of each session/prompt
	open []func()              // ends the replies that hold keeps open
	hold bool                  // the agent's replies do not end by themselves
	mute bool                  // the agent does not write its prompts into the conversation
	acp  *scripted
}

func (m *cutMachine) agentNow() *scripted {
	m.harness.mu.Lock()
	defer m.harness.mu.Unlock()
	return m.acp
}

func (w *cutWorld) machine(t *testing.T, mod ...func(*Deps)) *cutMachine {
	m := &cutMachine{w: w}
	m.harness = newHarness(t, append([]func(*Deps){func(d *Deps) {
		d.Events = events.New(events.Config{Router: d.Router, Leases: d.Leases, Clock: d.Clock, Keys: w})
	}}, mod...)...)
	m.on(contract.TypeSessionEvents, func(msg contract.Message) (any, error) {
		for _, ev := range msg.(*contract.SessionEventsMsg).Events {
			w.know(ev.EventKey)
		}
		return nil, nil
	})
	m.script = func(p *fakes.Process) {
		m.acp = serveScripted(p, basic(func(s *scripted, in rpcIn) {
			var params struct {
				Prompt []map[string]string `json:"prompt"`
			}
			_ = json.Unmarshal(in.Params, &params)
			m.mu2.Lock()
			m.got = append(m.got, params.Prompt)
			n, hold, mute := len(m.got), m.hold, m.mute
			end := func() { s.reply(in.ID, map[string]any{"stopReason": "end_turn"}) }
			if hold {
				m.open = append(m.open, end)
			}
			if !mute {
				var texts []string
				for _, b := range params.Prompt {
					if b["type"] == "text" {
						texts = append(texts, b["text"])
					}
				}
				w.say(fmt.Sprintf("%p-%d", m, n), texts...)
				w.turnIs(contract.TurnMidTurn)
			}
			m.mu2.Unlock() // only now: who sees the prompt in texts finds it in the conversation too, in a reply that goes on
			if !hold {
				w.turnIs(contract.TurnIdle)
				end()
			}
		}))
	}
	m.sync(t)
	return m
}

// sync brings the stored conversation to the machine.
func (m *cutMachine) sync(t *testing.T) {
	m.w.mu.Lock()
	conv, turn := slices.Clone(m.w.conv), m.w.turn
	m.w.mu.Unlock()
	if len(conv) == 0 {
		return
	}
	m.adapter.setTranscript(t, sidA, conv...)
	m.adapter.setTurn(sidA, turn)
}

// texts are the text blocks of each prompt that the agent got.
func (m *cutMachine) texts() []string {
	m.mu2.Lock()
	defer m.mu2.Unlock()
	var out []string
	for _, blocks := range m.got {
		var one []string
		for _, b := range blocks {
			if b["type"] == "text" {
				one = append(one, b["text"])
			}
		}
		out = append(out, strings.Join(one, " + "))
	}
	return out
}

func (m *cutMachine) starts(t *testing.T) []*contract.TurnStartedData {
	var out []*contract.TurnStartedData
	for _, ev := range m.eventsOf(sidA, contract.EventTurnStarted) {
		out = append(out, decode[*contract.TurnStartedData](t, ev))
	}
	return out
}

// speaks is the agent going on by itself.
func (m *cutMachine) speaks() {
	m.agentNow().update(sidA, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "m1", "content": map[string]any{"type": "text", "text": "where was I"}})
}

func (m *cutMachine) resumed() {
	m.t.Helper()
	m.waitFor("the resume", func([]contract.Message) bool {
		s := m.e.session(sidA)
		if s == nil {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		_, heard := s.snapshot.AvailableCommands.Get()
		return s.phase == phaseReady && heard
	})
	settle()
}

func (m *cutMachine) moveAway() *contract.LeaseReleaseMsg {
	m.t.Helper()
	deadline := int64(30000)
	l, ok := m.leases.Lease(sidA)
	if !ok {
		m.t.Fatal("no lease to give back")
	}
	m.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: l.Epoch, Reason: contract.RevokeBringBack, When: "now", DeadlineMs: &deadline})
	m.advanceUntil("the release", 250*time.Millisecond, 40*time.Second, func() bool { return len(m.releases(sidA)) > 0 })
	return m.releases(sidA)[0]
}

func cutBySleep() contract.Continuation {
	cut := t0.UnixMilli()
	from := "dev_01other"
	return contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn, CutAt: &cut, FromDeviceID: &from}
}

const firstTurn = "trn_first"

// cutWith is the cut reply of the message prm_1, which began as firstTurn.
func cutWith(content ...contract.PromptContentBlock) contract.Continuation {
	c := cutBySleep()
	turn := firstTurn
	c.TurnID = &turn
	c.Prompt = &contract.QueuedPrompt{PromptID: "prm_1", Content: content, From: contract.PromptSource{Kind: "web_session", ID: "ws_1"}, QueuedAt: t0.UnixMilli(), State: "delivering"}
	return c
}

func cutText(text string) contract.Continuation { return cutWith(contract.TextBlock(text)) }

// The agent sends its commands after every resume. No state answers that while the cut reply waits: a router from before
// D-603 forgets the cut reply at the first one.
func TestNoStateBeforeTheCutReplyGoesOn(t *testing.T) {
	m := newCutWorld().machine(t)
	m.grant(sidA, 3, withContinuation(cutBySleep()))
	m.resumed()
	m.speaksOfCommands()
	settle()
	if st := m.states(sidA); len(st) > 0 {
		t.Fatalf("session.state %q before the reply went on; sent: %s", st[0].State, m.summary())
	}
	if !m.e.session(sidA).cutReplyWaits() {
		t.Fatal("the cut reply waits no more")
	}
	m.mu2.Lock()
	m.hold = true
	m.mu2.Unlock()
	m.advanceUntil("running", 250*time.Millisecond, 10*time.Second, func() bool { return len(m.states(sidA)) > 0 })
	first := m.states(sidA)[0]
	if cmds, ok := first.Snapshot.AvailableCommands.Get(); first.State != contract.HolderRunning || !ok || len(cmds) != 2 {
		t.Fatalf("the first state %+v does not carry what the agent said since the resume", first)
	}
}

func (m *cutMachine) speaksOfCommands() {
	m.agentNow().update(sidA, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]any{{"name": "compact"}, {"name": "review"}}})
}

// A session that leaves before the cut reply went on hands it on, as it came, with its message.
func TestACutReplyIsHandedOnUnchanged(t *testing.T) {
	for _, c := range []struct {
		name  string
		leave func(m *cutMachine)
	}{
		{"a pick", func(m *cutMachine) { m.moveAway() }},
		{"a pick for the end of the reply", func(m *cutMachine) {
			m.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeBringBack, When: "turn_end"})
		}},
		{"sleep", func(m *cutMachine) {
			go m.e.Sleep(contract.ContinuationSleep, "system_sleep", m.e.d.Timing.SleepBudget)
		}},
		{"a stop", func(m *cutMachine) { m.mustAck(&contract.DeviceDrainMsg{Reason: "stop", DeadlineMs: 30000}) }},
		{"another mode's agent", func(m *cutMachine) { go m.e.session(sidA).release(contract.ContinuationAgentRestarted, 0, true) }},
		{"a fence", func(m *cutMachine) {
			l := m.lease(sidA, 3, contract.RunnerACP)
			m.fenceOffline(sidA)
			m.welcomeWith(l)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newCutWorld()
			w.know("turn:" + firstTurn + ":start")
			w.failKeys(contract.NewError(contract.CodeUnavailable, "offline")) // the look goes on for as long as it takes
			m := w.machine(t)
			w.say("u1", "deploy to staging")
			m.sync(t)
			granted := cutText("deploy to staging")
			m.grant(sidA, 3, withContinuation(granted))
			m.resumed()
			c.leave(m)
			m.advanceUntil("the release", 250*time.Millisecond, 60*time.Second, func() bool { return len(m.releases(sidA)) > 0 })
			got := m.releases(sidA)[0].Continuation
			if !got.Needed || got.Reason != granted.Reason || got.TurnID == nil || *got.TurnID != firstTurn || got.Prompt == nil || got.Prompt.PromptID != "prm_1" {
				t.Fatalf("handed on %+v", got)
			}
			if n := len(m.eventsOf(sidA, contract.EventTurnEnded)); n != 0 || len(m.states(sidA)) != 0 || len(m.texts()) != 0 {
				t.Fatalf("%d replies ended, states %d, prompts %q", n, len(m.states(sidA)), m.texts())
			}
		})
	}
}

// A sign-in that fails and an agent that crashes in the reply that goes on, before the router heard running, leave the cut
// reply as it was granted.
func TestACutReplyOutlivesAFailedSignIn(t *testing.T) {
	m := newCutWorld().machine(t)
	m.script = func(p *fakes.Process) {
		serveScripted(p, basic(func(s *scripted, in rpcIn) { s.fail(in.ID, -32000, "Authentication required") }))
	}
	granted := cutBySleep()
	m.grant(sidA, 3, withContinuation(granted))
	m.resumed()
	m.advanceUntil("the release", 250*time.Millisecond, 20*time.Second, func() bool { return len(m.releases(sidA)) > 0 })
	if got := m.releases(sidA)[0].Continuation; !got.Needed || got.Reason != granted.Reason {
		t.Fatalf("handed on %+v", got)
	}
}

// A prompt of the queue never takes the place of the cut reply, also when a router sends one too early.
func TestAQueuedPromptWaitsForTheCutReply(t *testing.T) {
	m := newCutWorld().machine(t)
	m.grant(sidA, 3, withContinuation(cutBySleep()))
	m.resumed()
	if _, err := m.prompt(sidA, 3, "prm_q", "then run the tests"); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("a prompt before the cut reply: %v", err)
	}
	m.advanceUntil("idle", 250*time.Millisecond, 20*time.Second, func() bool {
		st := m.states(sidA)
		return len(st) > 0 && st[len(st)-1].State == contract.HolderIdle
	})
	m.mustPrompt(sidA, 3, "prm_q", "then run the tests")
	m.waitFor("both replies", func([]contract.Message) bool { return len(m.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
	if got := m.texts(); !slices.Equal(got, []string{"Continue.", "then run the tests"}) {
		t.Fatalf("the agent got %q", got)
	}
}

type cutRow struct {
	name  string
	msg   string // default "deploy to staging"
	world func(w *cutWorld, msg string)
	// goesOn: the agent goes on by itself within continuationDetectMs.
	goesOn bool
	want   []string // what the agent gets
	named  []bool   // whether each turn.started names the message
	done   bool     // the first state is idle with cutReply done
}

// The table of handoff.md §11 rule 2: what the conversation says of the cut reply's message decides.
func cutRows() []cutRow {
	again := func(msg string) string { return msg + " + " + contract.SentAgainText }
	start := "turn:" + firstTurn + ":start"
	return []cutRow{
		{name: "there, cut in the middle", want: []string{"Continue."}, named: []bool{true}, world: func(w *cutWorld, msg string) {
			w.know(start)
			w.say("u1", msg)
			w.turnIs(contract.TurnMidTurn)
		}},
		{name: "there, and the agent noted that it was stopped", want: []string{"Continue."}, named: []bool{true}, world: func(w *cutWorld, msg string) {
			w.know(start, "msg:u1:0")
			w.say("u1", msg)
			w.add("sys:u2", map[string]any{"sessionUpdate": "notice", "severity": "info", "title": "Interrupted"})
		}},
		{name: "there, and the agent goes on by itself", goesOn: true, named: []bool{true}, world: func(w *cutWorld, msg string) {
			w.know(start)
			w.say("u1", msg)
			w.turnIs(contract.TurnMidTurn)
		}},
		{name: "there since it was sent again, and cut again", want: []string{"Continue."}, named: []bool{true}, world: func(w *cutWorld, msg string) {
			w.know(start, "turn:trn_second:start")
			w.say("u1", msg, contract.SentAgainText)
			w.turnIs(contract.TurnMidTurn)
		}},
		{name: "there before the reply that was cut last", want: []string{"Continue."}, named: []bool{true}, world: func(w *cutWorld, msg string) {
			w.know(start, "msg:u1:0", "turn:trn_second:start", "msg:u2:0")
			w.say("u1", msg)
			w.say("u2", "Continue.")
			w.turnIs(contract.TurnMidTurn)
		}},
		{name: "there from a terminal", want: []string{"Continue."}, named: []bool{true}, world: func(w *cutWorld, msg string) {
			w.know(start)
			w.say("u1", msg+"\n\n"+contract.SentAgainText)
			w.turnIs(contract.TurnMidTurn)
		}},
		{name: "a command, which the agent notes in its own form", msg: "/review the diff", want: []string{"Continue."}, named: []bool{true}, world: func(w *cutWorld, msg string) {
			w.know(start)
			w.say("u1", "<command-message>review</command-message>\n<command-name>/review</command-name>\n<command-args>the diff</command-args>")
			w.turnIs(contract.TurnMidTurn)
		}},
		{name: "there, and its reply ended", done: true, world: func(w *cutWorld, msg string) {
			w.know(start)
			w.say("u1", msg)
			w.add("msg:a1:0", map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "a1", "content": map[string]any{"type": "text", "text": "Deployed."}})
		}},
		{name: "no conversation at all", want: []string{again("deploy to staging")}, named: []bool{true}, world: func(w *cutWorld, _ string) { w.know(start) }},
		{name: "not there", want: []string{again("deploy to staging")}, named: []bool{true}, world: func(w *cutWorld, _ string) {
			w.know("msg:u0:0", start)
			w.say("u0", "build it")
		}},
		{name: "yes, said twice in a row", msg: "yes", want: []string{again("yes")}, named: []bool{true}, world: func(w *cutWorld, msg string) {
			w.know("turn:trn_zero:start", "msg:u0:0", start)
			w.say("u0", msg)
		}},
		{name: "yes, said twice in a row and both there", msg: "yes", want: []string{"Continue."}, named: []bool{true}, world: func(w *cutWorld, msg string) {
			w.know("turn:trn_zero:start", "msg:u0:0", start)
			w.say("u0", msg)
			w.say("u1", msg)
			w.turnIs(contract.TurnMidTurn)
		}},
		{name: "not there, and another reply was cut", want: []string{again("deploy to staging")}, named: []bool{true}, world: func(w *cutWorld, _ string) {
			w.know("msg:u0:0", start)
			w.say("u0", "build it")
			w.turnIs(contract.TurnMidTurn)
		}},
		{name: "not there, and an older reply goes on first", goesOn: true, want: []string{again("deploy to staging")}, named: []bool{false, true}, world: func(w *cutWorld, _ string) {
			w.know("msg:u0:0", start)
			w.say("u0", "build it")
			w.turnIs(contract.TurnMidTurn)
		}},
		{name: "the router refuses its keys", want: []string{again("deploy to staging")}, named: []bool{true}, world: func(w *cutWorld, msg string) {
			w.say("u1", msg)
			w.failKeys(contract.NewError(contract.CodeForbidden, "no"))
		}},
		{name: "a message as long as one may be", msg: strings.Repeat("long ", contract.PromptMaxBytes/5), want: []string{again(strings.Repeat("long ", contract.PromptMaxBytes/5))}, named: []bool{true},
			world: func(w *cutWorld, _ string) { w.know(start) }},
	}
}

func (r cutRow) text() string {
	if r.msg == "" {
		return "deploy to staging"
	}
	return r.msg
}

func TestTheMessageOfACutReply(t *testing.T) {
	for _, r := range cutRows() {
		t.Run(r.name, func(t *testing.T) {
			w := newCutWorld()
			r.world(w, r.text())
			m := w.machine(t)
			m.grant(sidA, 3, withContinuation(cutText(r.text())))
			m.resumed()
			if r.done {
				m.waitState(sidA, contract.HolderIdle)
				if first := m.states(sidA)[0]; first.CutReply != contract.CutReplyDone || m.clk.Now().Sub(t0) != 0 {
					t.Fatalf("first state %+v after %v", first, m.clk.Now().Sub(t0))
				}
				m.advance(10*time.Second, 500*time.Millisecond)
				if len(m.starts(t)) != 0 || len(m.texts()) != 0 {
					t.Fatalf("something ran after a reply that had ended: %s", m.summary())
				}
				return
			}
			if n := len(m.states(sidA)); n != 0 {
				t.Fatalf("a state before the reply: %s", m.summary())
			}
			if r.goesOn {
				m.speaks()
				m.waitState(sidA, contract.HolderRunning)
				m.adapter.setTurn(sidA, contract.TurnIdle)
			}
			m.advanceUntil("idle", 250*time.Millisecond, 30*time.Second, func() bool {
				st := m.states(sidA)
				return len(st) > 0 && st[len(st)-1].State == contract.HolderIdle
			})
			if got := m.texts(); !slices.Equal(got, r.want) {
				t.Fatalf("the agent got %.300q, want %.300q", got, r.want)
			}
			starts := m.starts(t)
			if len(starts) != len(r.named) {
				t.Fatalf("%d replies began, want %d: %s", len(starts), len(r.named), m.summary())
			}
			for i, s := range starts {
				if s.Source != "continuation" || (s.PromptID != nil && *s.PromptID == "prm_1") != r.named[i] {
					t.Fatalf("turn.started %+v", s)
				}
				sent := i < len(r.want) && strings.Contains(r.want[len(r.want)-1], contract.SentAgainText)
				if (sent || r.goesOn) && s.Prompt != nil {
					t.Fatalf("a message that viewers have shows again: %+v", s)
				}
			}
			for _, st := range m.states(sidA)[:1] {
				if st.State == contract.HolderIdle && st.CutReply != contract.CutReplyDone {
					t.Fatalf("the first state is a bare idle: %+v", st)
				}
			}
			// The copies in the conversation carry the message's id, so no second bubble shows.
			copies := w.copiesOf(m)
			if len(copies) == 0 {
				return
			}
			if _, err := m.e.d.Events.Canonical(context.Background(), sidA, 3, copies); err != nil {
				t.Fatal(err)
			}
			evs := m.eventsOf(sidA, contract.EventACPUpdate)
			for _, ev := range evs[len(evs)-len(copies):] {
				if d := decode[*contract.AcpUpdateData](t, ev); d.PromptID == nil || *d.PromptID != "prm_1" {
					t.Fatalf("a copy without the message's id: %.300s", ev.Data)
				}
			}
		})
	}
}

// copiesOf are the records that m's agent wrote.
func (w *cutWorld) copiesOf(m *cutMachine) (out []contract.CanonicalEventInput) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, ev := range w.conv {
		if strings.HasPrefix(ev.EventKey, fmt.Sprintf("msg:%p-", m)) {
			out = append(out, ev)
		}
	}
	return out
}

// The agent goes on by itself right after its resume, and is done, before the device looked for that or read the
// conversation: the owner hears of that reply all the same. It never counts as one that had ended before.
func TestTheAgentGoesOnBeforeAnybodyLooks(t *testing.T) {
	unknown := cutBySleep()
	unknown.TurnState = contract.TurnUnknown
	for name, c := range map[string]struct {
		cut         contract.Continuation
		early, late bool // the agent's words come before the device looks, or only after it read the conversation
	}{
		"its words come first":            {cut: cutText("deploy to staging"), early: true},
		"the conversation is read first":  {cut: cutText("deploy to staging"), late: true},
		"its words never come":            {cut: cutText("deploy to staging")},
		"a terminal's reply, words first": {cut: unknown, early: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCutWorld()
			w.know(contract.TurnStartEventKey(firstTurn))
			w.say("u1", "deploy to staging")
			w.turnIs(contract.TurnMidTurn)
			m := w.machine(t)
			m.script = func(p *fakes.Process) {
				answer := basic(func(*scripted, rpcIn) { t.Error("the agent got a prompt") })
				m.acp = serveScripted(p, func(s *scripted, in rpcIn) {
					if in.Method == "session/set_mode" {
						if c.early {
							s.update(sidA, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "m1", "content": map[string]any{"type": "text", "text": "where was I"}})
						}
						m.adapter.setTurn(sidA, contract.TurnIdle)
					}
					answer(s, in)
				})
			}
			m.grant(sidA, 3, withContinuation(c.cut), func(g *contract.LeaseGrantedMsg) { g.Session.WantedAgentModeID = "plan" })
			m.resumed()
			if !c.early {
				if n := len(m.states(sidA)); n != 0 {
					t.Fatalf("a state before the device knows: %s", m.summary())
				}
			}
			if c.late {
				m.speaks()
			}
			m.advanceUntil("idle", 250*time.Millisecond, 30*time.Second, func() bool {
				st := m.states(sidA)
				return len(st) > 0 && st[len(st)-1].State == contract.HolderIdle
			})
			starts, ends := m.starts(t), m.eventsOf(sidA, contract.EventTurnEnded)
			if !c.early && !c.late {
				if first := m.states(sidA)[0]; len(starts) != 0 || first.CutReply != contract.CutReplyDone {
					t.Fatalf("%d replies, first state %+v", len(starts), first)
				}
				return
			}
			if len(starts) != 1 || len(ends) != 1 || starts[0].Source != "continuation" || (starts[0].PromptID != nil) != (c.cut.Prompt != nil) {
				t.Fatalf("%d replies began and %d ended: %s", len(starts), len(ends), m.summary())
			}
			if d := decode[*contract.TurnEndedData](t, ends[0]); d.StopReason != contract.TurnEndEndTurn {
				t.Fatalf("turn.ended %+v", d)
			}
		})
	}
}

// Each row under a move: before anything is decided the cut reply goes on as it came, and in the reply it is cut again.
// Whatever the step, the next holder hears of a reply to go on with, and the message never ran twice here.
func TestAMoveAtEachStepOfTheCutReply(t *testing.T) {
	for _, r := range cutRows() {
		if r.done {
			continue
		}
		for _, step := range []string{"while it looks", "before the reply", "in the reply"} {
			if step == "while it looks" && strings.HasPrefix(r.name, "the router refuses") || step == "while it looks" && r.name == "no conversation at all" || step == "while it looks" && strings.HasPrefix(r.name, "a message as long") {
				continue // these are decided at once
			}
			t.Run(r.name+", "+step, func(t *testing.T) {
				w := newCutWorld()
				r.world(w, r.text())
				if step == "while it looks" {
					w.failKeys(contract.NewError(contract.CodeUnavailable, "offline"))
				}
				m := w.machine(t)
				m.hold = true
				m.grant(sidA, 3, withContinuation(cutText(r.text())))
				m.resumed()
				if step == "in the reply" {
					if r.goesOn {
						m.speaks()
					}
					m.advanceUntil("running", 250*time.Millisecond, 20*time.Second, func() bool { return len(m.states(sidA)) > 0 })
				}
				rel := m.moveAway().Continuation
				if !rel.Needed || rel.TurnID == nil {
					t.Fatalf("the cut reply is gone: %+v", rel)
				}
				if step == "in the reply" {
					starts := m.starts(t)
					if *rel.TurnID != starts[len(starts)-1].TurnID {
						t.Fatalf("the release names %s, the reply is %+v", *rel.TurnID, starts[len(starts)-1])
					}
				} else if *rel.TurnID != firstTurn || rel.Prompt == nil || len(m.states(sidA)) != 0 || len(m.starts(t)) != 0 {
					t.Fatalf("not handed on as it came: %+v; sent: %s", rel, m.summary())
				}
				if n := len(m.texts()); n > 1 {
					t.Fatalf("the agent got %d prompts", n)
				}
			})
		}
	}
}

// Between an older reply that ended and the message that comes after it, the router hears nothing that ends the cut reply.
func TestTheMessageAfterAnOlderReplyIsNotForgottenInBetween(t *testing.T) {
	w := newCutWorld()
	w.know("msg:u0:0", "turn:"+firstTurn+":start")
	w.say("u0", "build it")
	w.turnIs(contract.TurnMidTurn)
	m := w.machine(t)
	m.grant(sidA, 3, withContinuation(cutText("deploy to staging")))
	m.resumed()
	m.speaks()
	m.waitState(sidA, contract.HolderRunning)
	if !m.e.session(sidA).cutReplyWaits() {
		t.Fatal("the message is forgotten while the older reply runs")
	}
	// The owner picks another machine for the end of this reply: the message goes along, and does not run here.
	m.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeBringBack, When: "turn_end"})
	m.adapter.setTurn(sidA, contract.TurnIdle)
	m.advanceUntil("the release", 250*time.Millisecond, 20*time.Second, func() bool { return len(m.releases(sidA)) > 0 })
	if rel := m.releases(sidA)[0].Continuation; !rel.Needed || rel.Prompt == nil || *rel.TurnID != firstTurn {
		t.Fatalf("handed on %+v", rel)
	}
	for _, st := range m.states(sidA) {
		if st.State == contract.HolderIdle {
			t.Fatalf("idle before the message was sent: %s", m.summary())
		}
	}
	if len(m.texts()) != 0 {
		t.Fatalf("the agent got %q", m.texts())
	}
}

// The owner stops the older reply: the message behind it goes no more, and nothing waits (handoff.md §11 rule 2).
func TestStoppingTheOlderReplyStopsItsMessageToo(t *testing.T) {
	for _, picks := range []string{"", "and he picks another machine before it ended"} {
		t.Run("he stops it "+picks, func(t *testing.T) {
			w := newCutWorld()
			w.know("msg:u0:0", "turn:"+firstTurn+":start")
			w.say("u0", "build it")
			w.turnIs(contract.TurnMidTurn)
			m := w.machine(t)
			m.grant(sidA, 3, withContinuation(cutText("deploy to staging")))
			m.resumed()
			m.speaks()
			m.waitState(sidA, contract.HolderRunning)
			m.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 3})
			if picks != "" {
				deadline := int64(30000)
				m.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
				m.advanceUntil("the release", 250*time.Millisecond, 25*time.Second, func() bool { return len(m.releases(sidA)) > 0 })
				if c := m.releases(sidA)[0].Continuation; c.Needed || c.Reason != contract.ContinuationNone {
					t.Fatalf("the release says %+v", c)
				}
				return
			}
			m.adapter.setTurn(sidA, contract.TurnIdle)
			m.advanceUntil("idle", 250*time.Millisecond, 20*time.Second, func() bool {
				st := m.states(sidA)
				return st[len(st)-1].State == contract.HolderIdle
			})
			m.advance(10*time.Second, 500*time.Millisecond)
			if len(m.texts()) != 0 || m.e.session(sidA).cutReplyWaits() {
				t.Fatalf("after the stop the agent got %q", m.texts())
			}
		})
	}
}

// die is a machine that is gone from one moment to the next: nothing of it reaches the router any more. It returns the
// cut reply that the router makes of it (modes.md §7): the message stays with the reply that first began with it.
func (m *cutMachine) die() {
	m.r.SetState(contract.ConnDisconnected)
	m.stop()
}

// Three machines die one after the other, each at the same step, and the fourth one ends the reply. The message ran once in
// the conversation, whoever had it.
func TestAMessageRunsOnceThroughThreeDeaths(t *testing.T) {
	for _, step := range []string{"before anything", "right after it was sent, unsaved", "in the reply, saved"} {
		t.Run(step, func(t *testing.T) {
			w := newCutWorld()
			w.know("msg:u0:0", "turn:"+firstTurn+":start")
			w.say("u0", "build it")
			cont := cutText("deploy to staging")
			for epoch := int64(3); epoch < 6; epoch++ {
				m := w.machine(t)
				m.hold, m.mute = true, step == "right after it was sent, unsaved"
				m.grant(sidA, epoch, withContinuation(cont))
				m.resumed()
				if step != "before anything" {
					m.advanceUntil("the reply", 250*time.Millisecond, 20*time.Second, func() bool { return len(m.states(sidA)) > 0 && len(m.texts()) == 1 })
				}
				m.die()
			}
			last := w.machine(t)
			last.grant(sidA, 6, withContinuation(cont))
			last.resumed()
			last.advanceUntil("the end", 250*time.Millisecond, 20*time.Second, func() bool { return len(last.eventsOf(sidA, contract.EventTurnEnded)) == 1 })
			last.waitState(sidA, contract.HolderIdle)
			n := 0
			w.mu.Lock()
			for _, ev := range w.conv {
				if strings.Contains(string(ev.Data), "deploy to staging") {
					n++
				}
			}
			w.mu.Unlock()
			if n != 1 {
				t.Fatalf("the message is in the conversation %d times", n)
			}
			want := "deploy to staging + " + contract.SentAgainText
			if step == "in the reply, saved" {
				want = "Continue."
			}
			if got := last.texts(); !slices.Equal(got, []string{want}) {
				t.Fatalf("the last machine's agent got %q, want %q", got, want)
			}
		})
	}
}

// The agent crashes right after the message was sent again, before it wrote it down: the next agent here gets it too.
func TestACrashAfterTheMessageWasSentAgain(t *testing.T) {
	w := newCutWorld()
	w.know("turn:" + firstTurn + ":start")
	m := w.machine(t)
	m.hold, m.mute = true, true
	m.grant(sidA, 3, withContinuation(cutText("deploy to staging")))
	m.resumed()
	m.advanceUntil("the first try", 250*time.Millisecond, 20*time.Second, func() bool { return len(m.texts()) == 1 })
	m.mu2.Lock()
	m.hold, m.mute = false, false
	m.mu2.Unlock()
	m.proc(0).Exit(nil)
	m.advanceUntil("the second try", 250*time.Millisecond, 20*time.Second, func() bool { return len(m.texts()) == 2 })
	if got := m.texts(); got[0] != got[1] || !strings.Contains(got[1], "deploy to staging") {
		t.Fatalf("the agent got %q", got)
	}
	// The hub's own push of the message, late or twice, starts nothing more.
	if _, err := m.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: 3, Prompt: *cutText("deploy to staging").Prompt}); err != nil {
		t.Fatal(err)
	}
	m.advance(5*time.Second, 500*time.Millisecond)
	if n := len(m.texts()); n != 2 {
		t.Fatalf("it went %d times", n)
	}
}

// So does a message of the queue: the agent ended before it wrote it down, and nobody else has it in this conversation. One
// that is there, after others with the same words, is gone on with.
func TestACrashBeforeAMessageWasWrittenDown(t *testing.T) {
	for _, there := range []bool{false, true} {
		w := newCutWorld()
		w.know("turn:trn_old:start", "msg:u0:0", "turn:trn_old:end")
		w.say("u0", "go on")
		m := w.machine(t)
		m.hold, m.mute = true, true
		m.ready(sidA, 3)
		m.speaks() // the last word of this agent says nothing about the next one
		m.waitFor("its word", func([]contract.Message) bool {
			s := m.e.session(sidA)
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.wentOn
		})
		m.mustPrompt(sidA, 3, "prm_9", "go on")
		if there {
			w.say("u1", "go on")
			w.turnIs(contract.TurnMidTurn)
			m.sync(t)
		}
		m.mu2.Lock()
		m.hold, m.mute = false, false
		m.mu2.Unlock()
		m.proc(0).Exit(nil)
		m.advanceUntil("the next agent", 250*time.Millisecond, 20*time.Second, func() bool { return len(m.texts()) == 2 })
		want := "go on + " + contract.SentAgainText
		if there {
			want = "Continue."
		}
		if got := m.texts()[1]; got != want {
			t.Fatalf("there %v: the next agent got %q, want %q", there, got, want)
		}
		if st := m.starts(t); len(st) != 2 || st[1].PromptID == nil || *st[1].PromptID != "prm_9" || !there && len(st[1].Prompt) > 0 {
			t.Fatalf("there %v: turn.started %+v", there, st[len(st)-1])
		}
	}
}

// Nothing is left of a crash once its reply went on here, or had ended before it, or the owner stopped it as it went on: the
// release that comes later says so.
func TestAPickAfterACrashThatIsOver(t *testing.T) {
	for _, c := range []struct {
		name         string
		ended, stops bool
		texts        int
	}{{"it went on", false, false, 2}, {"it had ended", true, false, 1}, {"he stops it", false, true, 2}} {
		t.Run(c.name, func(t *testing.T) {
			w := newCutWorld()
			m := w.machine(t)
			m.hold, m.mute = true, true
			m.ready(sidA, 3)
			m.mustPrompt(sidA, 3, "prm_9", "go on")
			w.say("u1", "go on")
			if w.turnIs(contract.TurnMidTurn); c.ended {
				w.turnIs(contract.TurnIdle)
			}
			m.sync(t)
			m.mu2.Lock()
			m.hold, m.mute = c.stops, false
			m.mu2.Unlock()
			m.proc(0).Exit(nil)
			m.advanceUntil("what comes after the crash", 250*time.Millisecond, 30*time.Second, func() bool {
				s := m.e.session(sidA)
				s.mu.Lock()
				defer s.mu.Unlock()
				return (s.restsLocked() || c.stops && s.turn != nil && s.turn.begun) && len(m.texts()) == c.texts
			})
			if c.stops {
				m.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 3, Reason: "owner"})
			}
			if rel := m.moveAway().Continuation; rel.Needed {
				t.Fatalf("the release says %+v", rel)
			}
		})
	}
}

// What goes to an agent with a message that is sent again, and to a terminal, whose claude takes one text. A command stays
// one: it begins and ends the message, and its name stands alone. A later look finds each of them, whatever it named.
func TestWhatAMessageThatIsSentAgainSays(t *testing.T) {
	picture := contract.ImageBlobBlock(contract.SHA256Hex([]byte("x")), "image/png")
	named := contract.SentAgainText + " These files may not have their latest changes: a.csv, b.csv."
	for _, c := range []struct {
		message  []contract.PromptContentBlock
		blocks   []string
		terminal string
	}{
		{[]contract.PromptContentBlock{contract.TextBlock("go on")}, []string{"go on", named}, "go on\n\n" + named},
		{[]contract.PromptContentBlock{contract.TextBlock("look"), picture}, []string{"look", "", named}, ""},
		{[]contract.PromptContentBlock{contract.TextBlock("/review 12")}, []string{"/review 12 " + named}, "/review 12 " + named},
		{[]contract.PromptContentBlock{picture, contract.TextBlock("/review 12")}, []string{"", "/review 12 " + named}, ""},
	} {
		var got []string
		for _, b := range sentAgain(c.message, []string{"a.csv", "b.csv"}) {
			got = append(got, promptText([]contract.PromptContentBlock{b}))
		}
		if !slices.Equal(got, c.blocks) {
			t.Errorf("%q goes as %q", promptText(c.message), got)
		}
		terminal := terminalText(c.message, []string{"a.csv", "b.csv"})
		if c.terminal != "" && terminal != c.terminal {
			t.Errorf("%q goes to a terminal as %q", promptText(c.message), terminal)
		}
		for _, text := range []string{promptText(c.message), promptText(sentAgain(c.message, nil)), promptText(sentAgain(c.message, []string{"a.csv"})), terminal} {
			if !(userRecord{text: text}).holds(c.message) {
				t.Errorf("%q is not found as %q", promptText(c.message), text)
			}
		}
		if (userRecord{text: "go on with something else"}).holds(c.message) {
			t.Errorf("%q is found in another message", promptText(c.message))
		}
	}
}

// The files that did not come along are named with a message that is sent again too (handoff.md §11 rule 7): the machine had
// no time for either.
func TestAMessageThatIsSentAgainNamesOldFiles(t *testing.T) {
	no := false
	cut := cutText("train the model")
	cut.SpaceComplete, cut.PendingPaths = &no, []string{logFile}
	want := " These files may not have their latest changes: " + logFile + "."
	started := func() *cutMachine {
		w := newCutWorld()
		w.know("turn:" + firstTurn + ":start")
		return w.machine(t)
	}
	m := started()
	m.grant(sidA, 4, withContinuation(cut))
	m.advanceUntil("the message", 250*time.Millisecond, 30*time.Second, func() bool { return len(m.texts()) > 0 })
	if got := m.texts()[0]; !strings.HasSuffix(got, want) {
		t.Errorf("the agent got %q", got)
	}
	if _, prompt := started().tuiGrant(4, cut); prompt == nil || !strings.HasSuffix(*prompt, want) {
		t.Errorf("the terminal starts with %v", prompt)
	}
}

// A message that is sent again brings its pictures, as one from the queue does.
func TestAPictureIsSentAgain(t *testing.T) {
	store := fakes.NewStorage(devID, "laptop", time.Now)
	png := []byte("\x89PNG fake image")
	sha := contract.SHA256Hex(png)
	if err := store.PutBlobs(context.Background(), []contract.BlobSource{{SHA256: sha, Size: int64(len(png)), Open: func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(png)), nil
	}}}); err != nil {
		t.Fatal(err)
	}
	w := newCutWorld()
	w.know("turn:" + firstTurn + ":start")
	m := w.machine(t, func(d *Deps) { d.Storage = store })
	m.grant(sidA, 3, withContinuation(cutWith(contract.TextBlock("look"), contract.ImageBlobBlock(sha, "image/png"))))
	m.resumed()
	m.advanceUntil("the message", 250*time.Millisecond, 20*time.Second, func() bool { return len(m.texts()) == 1 })
	blocks := m.got[0]
	if len(blocks) != 3 || blocks[0]["text"] != "look" || blocks[1]["type"] != "image" || blocks[1]["data"] == "" || blocks[2]["text"] != contract.SentAgainText {
		t.Fatalf("blocks %+v", blocks)
	}
}

// askedBlobs counts how often a picture is asked for.
type askedBlobs struct {
	contract.Storage
	n atomic.Int32
}

func (b *askedBlobs) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	b.n.Add(1)
	return b.Storage.GetBlob(ctx, sha, r)
}

// A picture that the hub cannot give at the moment is asked for again, before the reply begins: a pick meanwhile leaves the
// message in the queue. The owner's Stop ends that wait, and what the hub refuses ends the reply with the reason.
func TestAPictureThatCannotBeReadAtTheMoment(t *testing.T) {
	for _, c := range []struct {
		name         string
		err          *contract.Error
		stops, picks bool
		ends         contract.TurnEndReason
		gets         int
	}{
		{"the hub is back", contract.NewError(contract.CodeUnavailable, "away for a moment"), false, false, contract.TurnEndEndTurn, 1},
		{"he stops it", contract.NewError(contract.CodeUnavailable, "away"), true, false, contract.TurnEndCancelled, 0},
		{"he picks another device", contract.NewError(contract.CodeUnavailable, "away"), false, true, "", 0},
		{"the hub does not have it", contract.NewError(contract.CodeNotFound, "no such blob"), false, false, contract.TurnEndError, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := fakes.NewStorage(devID, "laptop", time.Now)
			png := []byte("\x89PNG fake image")
			sha := contract.SHA256Hex(png)
			if err := store.PutBlobs(context.Background(), []contract.BlobSource{{SHA256: sha, Size: int64(len(png)), Open: func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(png)), nil
			}}}); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				store.FailNext("GetBlob", c.err)
			}
			blobs := &askedBlobs{Storage: store}
			m := newCutWorld().machine(t, func(d *Deps) { d.Storage = blobs })
			m.ready(sidA, 3)
			res, err := m.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: 3, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
				Content: []contract.PromptContentBlock{contract.TextBlock("look"), contract.ImageBlobBlock(sha, "image/png")}}})
			if err != nil {
				t.Fatal(err)
			}
			if c.err.Retryable {
				m.waitFor("the first try", func([]contract.Message) bool { return blobs.n.Load() == 1 })
				settle()
				if n := len(m.eventsOf(sidA, contract.EventTurnStarted)); n != 0 {
					t.Fatal("the reply began before its picture was there")
				}
			}
			if c.stops {
				m.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 3, Reason: "owner"})
			}
			if c.picks {
				if rel := m.moveAway().Continuation; rel.Needed {
					t.Fatalf("the release says %+v", rel)
				}
				ctx, cancel := context.WithTimeout(context.Background(), waitMax)
				defer cancel()
				if _, err := res.(*wsclient.Deferred).Wait(ctx); !contract.IsCode(err, contract.CodeInvalidState) {
					t.Fatalf("the prompt was answered with %v", err)
				}
				if n := len(m.eventsOf(sidA, contract.EventTurnStarted)) + len(m.eventsOf(sidA, contract.EventTurnEnded)); n != 0 || len(m.got) != 0 {
					t.Fatalf("%d events of a reply that never began, the agent got %d messages", n, len(m.got))
				}
				return
			}
			m.advanceUntil("the end", 250*time.Millisecond, 30*time.Second, func() bool { return len(m.eventsOf(sidA, contract.EventTurnEnded)) == 1 })
			if te := lastOf[*contract.TurnEndedData](t, m.harness, sidA, contract.EventTurnEnded); te.StopReason != c.ends || len(m.got) != c.gets {
				t.Fatalf("turn.ended %+v, the agent got %d messages", te, len(m.got))
			}
		})
	}
}

// alreadyRan leaves out the replies of its own lease: one that has just gone on does not put the message, which reached the
// conversation in an earlier one, "before the last start".
func TestAReplyOfThisLeaseHidesNoMessage(t *testing.T) {
	w := newCutWorld()
	w.know("turn:trn_old:start")
	w.say("u1", "deploy to staging")
	w.know("msg:u1:0")
	w.turnIs(contract.TurnMidTurn)
	m := w.machine(t)
	unknown := cutBySleep()
	unknown.TurnState = contract.TurnUnknown
	m.grant(sidA, 3, withContinuation(unknown))
	m.resumed()
	m.advanceUntil("the reply that goes on", 250*time.Millisecond, 20*time.Second, func() bool { return len(m.eventsOf(sidA, contract.EventTurnEnded)) == 1 })
	m.waitState(sidA, contract.HolderIdle)
	m.sync(t) // the conversation has the reply's end now
	prev := int64(2)
	if _, err := m.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: 3, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
		Content: []contract.PromptContentBlock{contract.TextBlock("deploy to staging")}, DeliveredEpoch: &prev}}); err != nil {
		t.Fatal(err)
	}
	m.waitFor("its end", func([]contract.Message) bool { return len(m.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
	if got := m.texts(); !slices.Equal(got, []string{"Continue."}) {
		t.Fatalf("the message ran again: %q", got)
	}
}

// A question that the agent asks while its reply just goes on stays open (handoff.md §11 rule 2).
func TestAQuestionInTheReplyThatGoesOnStaysOpen(t *testing.T) {
	m := newCutWorld().machine(t)
	m.grant(sidA, 3, withContinuation(cutBySleep()))
	m.resumed()
	m.agentNow().write(map[string]any{"jsonrpc": "2.0", "id": 77, "method": "session/request_permission", "params": map[string]any{"sessionId": sidA,
		"toolCall": map[string]any{"toolCallId": "t1", "title": "rm"}, "options": []map[string]any{{"optionId": "allow", "name": "Yes", "kind": "allow_once"}}}})
	m.waitFor("the state", func([]contract.Message) bool { return len(m.states(sidA)) > 0 })
	m.advance(6*time.Second, 250*time.Millisecond)
	settle()
	for _, st := range m.states(sidA) {
		if st.State != contract.HolderAwaitingPermission {
			t.Fatalf("the router heard %q while the question was open", st.State)
		}
	}
	if len(m.texts()) != 0 || len(m.starts(t)) != 1 {
		t.Fatalf("prompts %q, %d replies", m.texts(), len(m.starts(t)))
	}
}

// A cut before the reply began is none (handoff.md §2.1 R2): its prompt still waited for the setup of the server or for the
// agent's start, and the router has it in its queue.
func TestACutBeforeTheReplyBeganIsNone(t *testing.T) {
	cut := func(t *testing.T, h *harness, d *wsclient.Deferred, goOn func()) {
		deadline := int64(30000)
		h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeBringBack, When: "now", DeadlineMs: &deadline})
		h.until("the release began", func() bool {
			s := h.e.session(sidA)
			if s == nil {
				return true
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.phase == phaseReleasing
		})
		goOn()
		h.advanceUntil("the release", 250*time.Millisecond, 40*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
		if rel := h.releases(sidA)[0].Continuation; rel.Needed {
			t.Fatalf("a reply that never began was cut: %+v", rel)
		}
		if n := len(h.eventsOf(sidA, contract.EventTurnStarted)) + len(h.eventsOf(sidA, contract.EventTurnEnded)); n != 0 {
			t.Fatalf("%d events of a reply that never began", n)
		}
		ctx, cancel := context.WithTimeout(context.Background(), waitMax)
		defer cancel()
		if _, err := d.Wait(ctx); err == nil {
			t.Fatal("the prompt was taken")
		}
	}
	prompt := func(t *testing.T, h *harness) *wsclient.Deferred {
		d, err := h.prompt(sidA, 3, "prm_1", "deploy to staging")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	t.Run("the setup", func(t *testing.T) {
		h, held := heldHarness(t, contract.DeviceMachine)
		h.ready(sidA, 3)
		d := prompt(t, h)
		held.wait(t)
		cut(t, h, d, func() { close(held.gate) })
	})
	t.Run("the agent", func(t *testing.T) {
		h := newHarness(t)
		h.ready(sidA, 3)
		h.e.session(sidA).dropAgent()
		starts, gate := make(chan struct{}, 1), make(chan struct{})
		h.mu.Lock()
		h.script = func(p *fakes.Process) {
			serveScripted(p, func(s *scripted, m rpcIn) {
				if m.Method == "initialize" {
					starts <- struct{}{}
					<-gate
				}
				basic(func(*scripted, rpcIn) {})(s, m)
			})
		}
		h.mu.Unlock()
		d := prompt(t, h)
		<-starts
		cut(t, h, d, func() { close(gate) })
	})
}

// openTerminals is a device with n sessions, of which an unwrapped terminal has the first one open.
func openTerminals(t *testing.T, n int, mod ...func(*Deps)) *harness {
	pid := int64(4242)
	regs := make([]contract.SessionRegistration, n)
	for i := range regs {
		regs[i] = contract.SessionRegistration{SessionID: fmt.Sprintf("0198c0de-0000-7000-8000-%012d", i), Agent: "claude", SpaceID: spaceID, Cwd: "proj",
			UpdatedAt: t0.UnixMilli(), Kind: contract.RunnerACP, StateSync: contract.StateSyncFull}
	}
	regs[0].SessionID, regs[0].Kind, regs[0].Attached = sidA, contract.RunnerTUI, &contract.RegistrationAttached{Kind: "tui", PID: &pid}
	return newHarness(t, append([]func(*Deps){func(d *Deps) { d.Agent.(*fakes.AgentState).Regs = regs }}, mod...)...)
}

// A session goes back for its open terminal only once the router was told of that terminal again, also when it heard the
// same before: it forgets the attachment when the session moves, and would send the session straight back (D-606).
func TestAnOpenTerminalIsNamedAgainBeforeTheRelease(t *testing.T) {
	h := openTerminals(t, 1, func(d *Deps) {
		d.Agent = prepFail{AgentState: d.Agent.(*fakes.AgentState), err: contract.NewError(contract.CodeOpenInTerminal, "session open in a local process")}
	})
	h.e.kickRegistrations()
	h.waitFor("the first report", func([]contract.Message) bool { return len(h.registrationsOf(sidA)) == 1 })
	h.grant(sidA, 3)
	h.waitRelease(sidA)
	reports, release := 0, 0
	for _, m := range h.r.Sent() {
		switch m := m.(type) {
		case *contract.SessionRegisterMsg:
			if m.Session.Attached != nil && release == 0 {
				reports++
			}
		case *contract.LeaseReleaseMsg:
			release++
		}
	}
	if reports != 2 || release != 1 {
		t.Fatalf("%d reports before %d releases: %s", reports, release, h.summary())
	}
}

// 200 sessions, one of them open in a terminal, and 50 new connections: 50 reports, not 10,000.
func TestReconnectsReportOnlyOpenTerminals(t *testing.T) {
	h := openTerminals(t, 200)
	h.e.kickRegistrations()
	h.until("the first reports", func() bool {
		h.e.mu.Lock()
		defer h.e.mu.Unlock()
		return len(h.e.regSent) == 200
	})
	for i := range 50 {
		h.r.SetState(contract.ConnConnecting)
		h.e.OnDisconnect()
		h.welcomeWith()
		h.e.kickRegistrations()
		h.until("the report and its answer", func() bool {
			h.e.mu.Lock()
			defer h.e.mu.Unlock()
			return h.e.regSent[sidA] != "" && len(h.registrations()) == 201+i
		})
	}
	settle()
	if n := len(h.registrations()) - 200; n != 50 || len(h.registrationsOf(sidA)) != 51 {
		t.Fatalf("%d reports after 50 connections", n)
	}
}

// tuiGrant gives sidA back to its open terminal with the cut reply c, and returns what the terminal's claude starts with.
func (m *cutMachine) tuiGrant(epoch int64, c contract.Continuation) (wrapper string, prompt *string) {
	m.t.Helper()
	wid := m.wrapper(300, sidA)
	g := m.grantMsg(sidA, epoch, withContinuation(c))
	g.Lease.Kind = contract.RunnerTUI
	m.mustAck(g)
	if ev := m.nextEvent(wid); ev.Name != contract.WrapperEventStop {
		m.t.Fatalf("event %+v", ev)
	}
	if err := m.e.Wrappers().Report(wid, contract.WrapperStateReport{ChildPID: 300, State: "exited"}); err != nil {
		m.t.Fatal(err)
	}
	ev := m.nextEvent(wid)
	rs, ok := ev.Data.(contract.WrapperRestartEvent)
	if !ok {
		m.t.Fatalf("event %+v", ev)
	}
	m.waitState(sidA, contract.HolderIdle)
	return wid, rs.Prompt
}

// A terminal's claude starts with the reply that was cut, or with its message when the conversation does not have it. The
// idle that the device says then ends nothing: the terminal's running does (handoff.md §11 rules 3 and 5).
func TestATerminalGoesOnWithTheCutReply(t *testing.T) {
	continues := "Continue."
	missing := "deploy to staging\n\n" + contract.SentAgainText
	for _, c := range []struct {
		name  string
		world func(w *cutWorld)
		want  *string
		done  contract.CutReply
	}{
		{"its message is there, cut", func(w *cutWorld) { w.say("u1", "deploy to staging"); w.turnIs(contract.TurnMidTurn) }, &continues, ""},
		{"its message is not there", func(w *cutWorld) {}, &missing, ""},
		{"its reply ended", func(w *cutWorld) { w.say("u1", "deploy to staging") }, nil, contract.CutReplyDone},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newCutWorld()
			w.know("turn:" + firstTurn + ":start")
			c.world(w)
			m := w.machine(t)
			_, prompt := m.tuiGrant(4, cutText("deploy to staging"))
			if (prompt == nil) != (c.want == nil) || prompt != nil && *prompt != *c.want {
				t.Fatalf("the terminal starts with %v, want %v", prompt, c.want)
			}
			if st := m.states(sidA); len(st) != 1 || st[0].CutReply != c.done {
				t.Fatalf("states %+v", st)
			}
		})
	}
}

// A terminal that leaves before its reply went on hands the cut reply on as it came; once a turn ran in it, not.
func TestATerminalHandsTheCutReplyOn(t *testing.T) {
	for _, c := range []struct {
		name  string
		leave func(m *cutMachine, wid string)
		needs bool
	}{
		{"it closes", func(m *cutMachine, wid string) { _ = m.e.Wrappers().Unregister(wid) }, true},
		{"the computer sleeps", func(m *cutMachine, _ string) {
			go m.e.Sleep(contract.ContinuationSleep, "system_sleep", m.e.d.Timing.SleepBudget)
		}, true},
		{"it gives the lease back", func(m *cutMachine, _ string) { go func() { _ = m.e.ReleaseLease(context.Background(), sidA, 4) }() }, true},
		{"a fence", func(m *cutMachine, _ string) {
			l := m.lease(sidA, 4, contract.RunnerTUI)
			m.fenceOffline(sidA)
			m.welcomeWith(l)
		}, true},
		{"it closes after the reply", func(m *cutMachine, wid string) {
			m.tuiLeases(4)
			if _, err := m.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
				m.t.Fatal(err)
			}
			m.adapter.setTurn(sidA, contract.TurnIdle)
			_ = m.e.Wrappers().Unregister(wid)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newCutWorld()
			w.know("turn:" + firstTurn + ":start")
			w.say("u1", "deploy to staging")
			w.turnIs(contract.TurnMidTurn)
			m := w.machine(t)
			m.agent.Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj", Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
			wid, _ := m.tuiGrant(4, cutText("deploy to staging"))
			c.leave(m, wid)
			m.advanceUntil("the release", 250*time.Millisecond, 60*time.Second, func() bool { return len(m.releases(sidA)) > 0 })
			got := m.releases(sidA)[0].Continuation
			if got.Needed != c.needs || c.needs && (got.Prompt == nil || got.TurnID == nil || *got.TurnID != firstTurn) {
				t.Fatalf("handed on %+v", got)
			}
			if at := m.releases(sidA)[0].ResumeFrom.SpaceSeqs; c.name != "a fence" && len(at) != 1 { // that one sends no files
				t.Fatalf("the release does not know the terminal's folder: %+v", at)
			}
		})
	}
}

// A device without the conversation says so: an ack would let the router wait for an upload that never comes (D-605).
func TestAnUploadRequestWithoutAConversation(t *testing.T) {
	h := newHarness(t)
	ask := &contract.SessionUploadRequestMsg{SessionID: sidA, Scope: "resume"}
	if _, err := h.deliver(ask); !contract.IsCode(err, contract.CodeSessionNotFound) {
		t.Fatalf("answer %v", err)
	}
	h.adapter.setTranscript(t, sidA, userEvent(t, "u1", "hello"))
	h.agent.Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj", Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
	for n := 1; n <= 2; n++ { // the router waits for the registration, also when it is the one that it has
		h.mustAck(ask)
		h.waitFor("the upload", func([]contract.Message) bool { return len(h.agentCalls("Upload")) == n })
		h.waitFor("the registration", func([]contract.Message) bool { return len(h.registrationsOf(sidA)) == n })
	}
}

// The router can ask again while the registration that answers its first request is on its way: the answer to that one does
// not stand for the second, which gets a registration of its own (stream.md §5).
func TestAnUploadRequestDuringTheRegistration(t *testing.T) {
	h := newHarness(t)
	h.adapter.setTranscript(t, sidA, userEvent(t, "u1", "hello"))
	h.agent.Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj", Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}}
	acks := make(chan struct{})
	h.on(contract.TypeSessionRegister, func(contract.Message) (any, error) {
		<-acks
		return contract.SessionRegisterResult{SessionID: sidA}, nil
	})
	forgot := func() int { h.e.mu.Lock(); defer h.e.mu.Unlock(); return h.e.regForgot }
	ask := &contract.SessionUploadRequestMsg{SessionID: sidA, Scope: "resume"}
	h.mustAck(ask)
	h.waitFor("the registration", func([]contract.Message) bool { return len(h.registrationsOf(sidA)) == 1 })
	h.mustAck(ask)
	h.waitFor("the second request's upload", func([]contract.Message) bool { return forgot() == 2 })
	close(acks)
	h.waitFor("the second registration", func([]contract.Message) bool { return len(h.registrationsOf(sidA)) == 2 })
}
