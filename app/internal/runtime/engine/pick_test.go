package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// Auto mode and Bypass permissions: the owner's pick, one agent for one pick, and the end of his yes (modes.md §6.1,
// D-374 to D-376).

const (
	autoMode   = "auto"
	bypassMode = "bypassPermissions"
)

// ownerYes is what this device made of the owner's yes (Deps.Covers): the modes it takes with it.
type ownerYes struct {
	mu    sync.Mutex
	modes []string
}

// end ends the yes: from here on the device covers nothing (Engine.EndYes follows).
func (y *ownerYes) end() {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.modes = nil
}

func (y *ownerYes) covers(mode string) bool {
	y.mu.Lock()
	defer y.mu.Unlock()
	return slices.Contains(y.modes, mode)
}

// pickAgents are agents with the adapter's rules for modes (agents.md §2.4): `_meta` opens each for one pick, for its
// whole life, and it refuses a mode it was not opened for.
type pickAgents struct {
	mu    sync.Mutex
	calls []string // "<agent>:<what it got>", in order
	list  []*pickAgent

	resumeIn  string                 // the mode of the transcript, which session/resume reports ("": default)
	mute      bool                   // no agent reports the mode it goes to with an answer
	off       string                 // a mode that every agent refuses, as when a settings file turns it off
	elsewhere map[string]string      // asked for the first, the agent goes to the second
	deaf      string                 // a mode whose session/set_mode is never answered
	hold      map[string]chan string // a method that waits until its channel is closed (holdBack)
	holding   string                 // the method of the call that waits for it
}

// holdBack makes the agents wait with method until the channel is closed.
func (p *pickAgents) holdBack(method string) chan string {
	hold := make(chan string)
	p.mu.Lock()
	p.hold, p.holding = map[string]chan string{method: hold}, ""
	p.mu.Unlock()
	return hold
}

// waitHeld waits until an agent has got the call that is held back.
func (h *harness) waitHeld(p *pickAgents, method string) {
	h.t.Helper()
	h.waitFor(method+" that is held", func([]contract.Message) bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.holding == method
	})
}

type pickAgent struct {
	*scripted
	all *pickAgents
	n   int

	mu      sync.Mutex
	opened  string
	mode    string
	prompt  json.RawMessage // the id of the running session/prompt
	steps   []string
	waiting bool
}

// newPickHarness is a harness of pickAgents on a device where the yes covers modes.
func newPickHarness(t *testing.T, modes []string, mod ...func(*Deps)) (*harness, *ownerYes, *pickAgents) {
	t.Helper()
	y, p := &ownerYes{modes: modes}, &pickAgents{}
	h := newHarness(t, append([]func(*Deps){func(d *Deps) { d.Covers = y.covers }}, mod...)...)
	h.script = func(proc *fakes.Process) {
		p.mu.Lock()
		a := &pickAgent{scripted: &scripted{p: proc}, all: p, n: len(p.list), mode: contract.DefaultSessionMode}
		p.list = append(p.list, a)
		p.mu.Unlock()
		go a.run(proc)
	}
	return h, y, p
}

func (p *pickAgents) log(n int, what string) {
	p.mu.Lock()
	p.calls = append(p.calls, fmt.Sprintf("%d:%s", n, what))
	p.mu.Unlock()
}

func (p *pickAgents) got() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

func (p *pickAgents) agent(n int) *pickAgent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.list[n]
}

// wantCalls waits until the agents got calls, and nothing else.
func (h *harness) wantCalls(p *pickAgents, calls ...string) {
	h.t.Helper()
	deadline := time.Now().Add(waitMax)
	for !slices.Equal(p.got(), calls) {
		if time.Now().After(deadline) {
			h.t.Fatalf("the agents got %q, want %q; sent: %s", p.got(), calls, h.summary())
		}
		time.Sleep(time.Millisecond)
	}
}

func (a *pickAgent) serves(mode string) bool {
	return slices.Index(contract.OwnerYesModes, mode) <= slices.Index(contract.OwnerYesModes, a.opened)
}

func (a *pickAgent) run(proc *fakes.Process) {
	r := bufio.NewReader(proc.AgentIn())
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			proc.Exit(nil)
			return
		}
		var m struct {
			rpcIn
			Result struct {
				Action  string `json:"action"`
				Outcome struct {
					OptionID string `json:"optionId"`
				} `json:"outcome"`
			} `json:"result"`
		}
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		a.all.mu.Lock()
		hold := a.all.hold[m.Method]
		if hold != nil {
			a.all.holding = m.Method
		}
		a.all.mu.Unlock()
		if hold != nil {
			<-hold
		}
		if m.Method == "" {
			a.answered(m.Result.Outcome.OptionID + m.Result.Action)
			continue
		}
		a.serve(m.rpcIn)
	}
}

func (a *pickAgent) serve(m rpcIn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch m.Method {
	case "session/new", "session/resume":
		var prm struct {
			Meta struct {
				Picked string `json:"picked"`
			} `json:"_meta"`
		}
		_ = json.Unmarshal(m.Params, &prm)
		a.opened = prm.Meta.Picked
		a.all.log(a.n, strings.TrimPrefix(m.Method, "session/")+" "+a.opened)
		if in := a.all.resumeIn; in != "" && m.Method == "session/resume" {
			if a.mode = in; !a.serves(in) {
				a.mode = autoMode // what the adapter names for a mode it cannot resume in, also when Auto is off
			}
		}
		res := resumed(a.mode)
		res["sessionId"] = sidB
		a.reply(m.ID, res)
	case "session/set_mode":
		var prm struct {
			ModeID string `json:"modeId"`
		}
		_ = json.Unmarshal(m.Params, &prm)
		a.all.log(a.n, "mode "+prm.ModeID)
		if prm.ModeID == a.all.deaf {
			return
		}
		if !a.serves(prm.ModeID) || prm.ModeID == a.all.off {
			a.fail(m.ID, contract.ACPInvalidParams, "Mode "+prm.ModeID+" is not available in this session")
			return
		}
		a.mode = prm.ModeID
		if other := a.all.elsewhere[prm.ModeID]; other != "" {
			a.goesTo(other)
		}
		a.reply(m.ID, map[string]any{})
	case "session/prompt":
		var prm struct {
			Prompt []struct{ Text string } `json:"prompt"`
		}
		_ = json.Unmarshal(m.Params, &prm)
		a.all.log(a.n, "prompt "+prm.Prompt[0].Text)
		a.prompt, a.steps = m.ID, strings.Fields(prm.Prompt[0].Text)
		a.step()
	case "session/cancel":
		a.end("cancelled")
	default:
		basic(func(*scripted, rpcIn) {})(a.scripted, m)
	}
}

// goesTo changes the agent's mode and says so, as it does for a change it makes by itself; a.mu is held.
func (a *pickAgent) goesTo(mode string) {
	a.mode = mode
	a.update(sidA, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": mode})
}

func (a *pickAgent) goTo(mode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.goesTo(mode)
}

// step runs the next word of the prompt: "ask" a permission question, "plan" the plan-exit question, "elicit" an
// elicitation, "wait" until finish; after the last one the reply ends. a.mu is held.
func (a *pickAgent) step() {
	if len(a.steps) == 0 {
		a.end("end_turn")
		return
	}
	word := a.steps[0]
	a.steps = a.steps[1:]
	ask := func(call map[string]any, options ...string) {
		var opts []map[string]any
		for _, id := range options {
			opts = append(opts, map[string]any{"optionId": id, "name": id, "kind": "allow_once"})
		}
		a.write(map[string]any{"jsonrpc": "2.0", "id": 900, "method": "session/request_permission", "params": map[string]any{"sessionId": sidA, "toolCall": call, "options": opts}})
	}
	switch word {
	case "ask":
		if slices.Contains(contract.OwnerYesModes, a.mode) {
			a.all.log(a.n, "ran unasked")
			a.step()
			return
		}
		ask(map[string]any{"toolCallId": "tc_1", "title": "rm -rf build", "kind": "execute"}, "allow-once", "reject")
	case "plan":
		options := []string{"exit-plan-auto", "exit-plan-default", "reject"} // the adapter names Auto also where it is off
		if a.serves(bypassMode) {
			options = append([]string{"exit-plan-bypass"}, options...)
		}
		ask(map[string]any{"toolCallId": "tc_plan", "title": "Ready to code?", "kind": "switch_mode"}, options...)
	case "elicit":
		a.write(map[string]any{"jsonrpc": "2.0", "id": 901, "method": "elicitation/create", "params": map[string]any{"sessionId": sidA, "mode": "form", "message": "Which one?"}})
	case "wait":
		a.waiting = true
	default:
		a.step()
	}
}

// answered goes on after the answer to a question; a cancelled one ends the reply, as in the adapter.
func (a *pickAgent) answered(answer string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.prompt == nil {
		return
	}
	a.all.log(a.n, "answer "+answer)
	switch answer {
	case "", "cancel":
		a.end("cancelled")
		return
	case "exit-plan-bypass":
		a.goesTo(bypassMode)
	case "exit-plan-default":
		if !a.all.mute {
			a.goesTo(contract.DefaultSessionMode)
		}
	}
	a.step()
}

// end answers the running prompt, if there is one; a.mu is held.
func (a *pickAgent) end(stop string) {
	if a.prompt == nil {
		return
	}
	a.reply(a.prompt, map[string]any{"stopReason": stop})
	a.prompt, a.steps = nil, nil
}

// finish ends the agent's "wait", once it got there.
func (a *pickAgent) finish() {
	for deadline := time.Now().Add(waitMax); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		a.mu.Lock()
		if a.waiting {
			a.waiting = false
			a.step()
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
	}
}

// picked names the owner's pick in a grant of a session that is in that mode, as the router does.
func picked(mode string) func(*contract.LeaseGrantedMsg) {
	return func(m *contract.LeaseGrantedMsg) { m.PickedModeID, m.Session.AgentModeID = mode, &mode }
}

// inMode is a grant of a session that the router shows in mode, with no pick.
func inMode(mode string) func(*contract.LeaseGrantedMsg) {
	return func(m *contract.LeaseGrantedMsg) { m.Session.AgentModeID = &mode }
}

// wantGivenBack waits until sid was released once, and checks that no reply is to be continued, or with cut that the cut one is.
func (h *harness) wantGivenBack(sid string, cut contract.TurnState) contract.Continuation {
	h.t.Helper()
	c := h.waitRelease(sid).Continuation
	h.waitGone(sid)
	if len(h.releases(sid)) != 1 || c.Needed != (cut != contract.TurnIdle) || c.TurnState != cut ||
		c.Needed && c.Reason != contract.ContinuationAgentRestarted || !c.Needed && c.Reason != contract.ContinuationNone {
		h.t.Fatalf("released with %+v; sent: %s", c, h.summary())
	}
	if len(h.eventsOf(sid, contract.EventSessionError)) != 0 || len(h.notices(sid)) != 0 {
		h.t.Fatalf("the owner reads of an error; sent: %s", h.summary())
	}
	return c
}

// wantStays checks that sid runs on here.
func (h *harness) wantStays(sid string) {
	h.t.Helper()
	settle()
	if len(h.releases(sid)) != 0 || h.e.session(sid) == nil {
		h.t.Fatalf("the session was given back; sent: %s", h.summary())
	}
}

// pickLater picks mode and checks that the pick waits for an agent that is opened for it.
func (h *harness) pickLater(sid string, epoch int64, mode string) {
	h.t.Helper()
	if err := h.setMode("r_"+mode, sid, epoch, mode); !contract.IsCode(err, contract.CodeInvalidState) {
		h.t.Fatalf("session.set_mode %s: %v, want invalid_state", mode, err)
	}
}

func lastMode(evs [][2]string) string {
	if len(evs) == 0 {
		return ""
	}
	return evs[len(evs)-1][1]
}

// Without the owner's yes, as this device checked it, neither mode is taken: not for a new session, not at a change, and
// not in a grant, whatever the router names as his pick there. The session of such a grant goes on in a mode that asks,
// and its record says so.
func TestNoYesNoPick(t *testing.T) {
	for _, mode := range contract.OwnerYesModes {
		h, _, p := newPickHarness(t, nil)
		h.mustAck(h.createMsg("req_1", mode, "hello"))
		h.waitFor("the refusal", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
		if f := h.createFailures()[0].Error; f.Code != contract.CodeModeNotAllowed {
			t.Fatalf("%s: session.create %+v", mode, f)
		}
		p.resumeIn = mode
		h.ready(sidA, 2, picked(mode))
		h.wantCalls(p, "0:resume ", "0:mode default")
		if evs := h.modeEvents(sidA); len(evs) != 1 || lastMode(evs) != contract.DefaultSessionMode {
			t.Fatalf("%s: mode records %v", mode, evs)
		}
		if err := h.setMode("r1", sidA, 2, mode); !contract.IsCode(err, contract.CodeModeNotAllowed) {
			t.Fatalf("%s: session.set_mode %v", mode, err)
		}
		h.wantStays(sidA)
		h.wantCalls(p, "0:resume ", "0:mode default")
	}
	// On a machine, where a closed lid must not stop the session, the grant goes on in Accept edits, as after a
	// terminal's Bypass permissions (D-343).
	h, _, p := newPickHarness(t, nil, func(d *Deps) { d.Role = contract.DeviceMachine })
	h.adapter.SetMode(sidA, bypassMode)
	p.resumeIn = bypassMode
	h.ready(sidA, 2, picked(bypassMode))
	h.wantCalls(p, "0:resume ", "0:mode "+contract.AcceptEditsMode)
}

// With the yes the agent is opened for the pick, and for nothing more, at session.create and at a grant. Nothing asks
// then, and the session stays here after its reply. A mode that the router names in a grant without a pick opens nothing:
// a machine that lies about its mode puts no laptop into it.
func TestAnAgentIsOpenedForThePick(t *testing.T) {
	for _, mode := range contract.OwnerYesModes {
		h, _, p := newPickHarness(t, contract.OwnerYesModes)
		h.mustAck(h.createMsg("req_1", mode, "ask"))
		h.waitEvent(sidB, contract.EventTurnEnded, nil)
		h.wantCalls(p, "0:new "+mode, "0:mode "+mode, "0:prompt ask", "0:ran unasked")
		h.wantStays(sidB)

		h, _, p = newPickHarness(t, contract.OwnerYesModes)
		h.ready(sidA, 2, picked(mode))
		h.mustPrompt(sidA, 2, "prm_1", "ask")
		h.waitEvent(sidA, contract.EventTurnEnded, nil)
		h.wantCalls(p, "0:resume "+mode, "0:mode "+mode, "0:prompt ask", "0:ran unasked")
		h.wantStays(sidA)

		for _, reported := range []string{mode, contract.DefaultSessionMode} {
			h, _, p = newPickHarness(t, contract.OwnerYesModes)
			p.resumeIn = reported
			h.ready(sidA, 2, inMode(mode))
			calls := []string{"0:resume "}
			if reported == mode {
				calls = append(calls, "0:mode default")
			}
			h.wantCalls(p, calls...)
			if evs := h.modeEvents(sidA); len(evs) != 1 || lastMode(evs) != contract.DefaultSessionMode {
				t.Fatalf("%s, reported %s: mode records %v", mode, reported, evs)
			}
		}
	}
}

// A laptop whose own list names only one of the modes takes only that one (config.OwnerModes), and a device that does not
// know the passkey of the yes says so, with what helps.
func TestThePickThisDeviceDoesNotTake(t *testing.T) {
	h, _, _ := newPickHarness(t, []string{autoMode})
	h.ready(sidA, 2)
	if err := h.setMode("r1", sidA, 2, bypassMode); !contract.IsCode(err, contract.CodeModeNotAllowed) {
		t.Fatalf("session.set_mode: %v", err)
	}
	h.waitFor("the notice", func([]contract.Message) bool { return len(h.notices(sidA)) == 1 })
	if n := h.notices(sidA)[0]; n[2] != "Your laptop does not take Bypass permissions from the web app." {
		t.Fatalf("notice %v", n)
	}
	h.wantStays(sidA)
	h.pickLater(sidA, 2, autoMode)

	h, _, _ = newPickHarness(t, nil, func(d *Deps) {
		d.Role, d.YesUnknown = contract.DeviceMachine, func(string) bool { return true }
	})
	h.mustAck(h.createMsg("req_1", autoMode, "hi"))
	h.waitFor("the refusal", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
	const want = "Your server does not know the phone or computer you confirmed with, so it does not take Auto mode. If you did not just confirm, someone else may control your hub. To make it known here, run npx lunafold init --recover on your computer: that signs out every machine, browser and file app."
	if f := h.createFailures()[0].Error; f.Code != contract.CodeModeNotAllowed || f.Message != want {
		t.Fatalf("session.create %+v", f)
	}
	h.mustAck(h.createMsg("req_2", "dontAsk", "hi"))
	h.waitFor("the second refusal", func([]contract.Message) bool { return len(h.createFailures()) == 2 })
	if f := h.createFailures()[1].Error; f.Message != `Your server does not take "dontAsk" from the web app.` {
		t.Fatalf("session.create %+v", f)
	}
}

// D-375: a pick that the running agent was not opened for gives an idle session back at once, with no notice; the next
// grant names the pick, and its agent is opened for it.
func TestAPickAtRest(t *testing.T) {
	h, _, p := newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2)
	h.pickLater(sidA, 2, bypassMode)
	h.wantGivenBack(sidA, contract.TurnIdle)
	h.grant(sidA, 3, picked(bypassMode))
	h.wantCalls(p, "0:resume ", "1:resume "+bypassMode, "1:mode "+bypassMode)
	// The router sends its wish once more there, after the first state of that lease, and the ack settles it.
	h.waitFor("the first state of lease 3", func([]contract.Message) bool {
		s := h.states(sidA)
		return s[len(s)-1].Epoch == 3
	})
	if err := h.setMode("r2", sidA, 3, bypassMode); err != nil {
		t.Fatal(err)
	}
	if evs := h.modeEvents(sidA); lastMode(evs) != bypassMode {
		t.Fatalf("mode records %v", evs)
	}
	settle()
	if len(h.releases(sidA)) != 1 {
		t.Fatal("given back again")
	}
}

// In a reply the pick cuts it at a permission question: the one that is open is cancelled, the next one is not shown. The
// reply goes on under an agent that is opened for the pick.
func TestAPickCutsTheReplyAtAQuestion(t *testing.T) {
	for _, open := range []bool{true, false} {
		h, _, p := newPickHarness(t, contract.OwnerYesModes)
		h.ready(sidA, 2)
		words, state, asked := "wait ask", contract.TurnMidTurn, 0
		if open {
			words, state, asked = "ask", contract.TurnAwaitingPermission, 1
		}
		h.mustPrompt(sidA, 2, "prm_1", words)
		if open {
			h.waitEvent(sidA, contract.EventPermissionRequested, nil)
		}
		h.pickLater(sidA, 2, bypassMode)
		if !open {
			h.wantStays(sidA)
			p.agent(0).finish()
		}
		cont := h.wantGivenBack(sidA, state)
		if n := len(h.eventsOf(sidA, contract.EventPermissionRequested)); n != asked {
			t.Fatalf("open %v: %d questions shown", open, n)
		}
		if open && !strings.Contains(string(lastOf[*contract.PermissionResolvedData](t, h, sidA, contract.EventPermissionResolved).Outcome), "cancelled") {
			t.Fatal("the open question was not cancelled")
		}
		if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndHandoff {
			t.Fatalf("open %v: turn.ended %+v", open, te)
		}
		h.grant(sidA, 3, picked(bypassMode), withContinuation(cont))
		h.advanceUntil("the reply goes on", 500*time.Millisecond, 10*time.Second, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
		h.wantCalls(p, "0:resume ", "0:prompt "+words, "1:resume "+bypassMode, "1:mode "+bypassMode, "1:prompt Continue.")
	}

	// So does an agent that is open for the pick, back from another mode: its mode would change, and the question stay. The
	// same mode once more changes nothing.
	for _, other := range []string{contract.DefaultSessionMode, planMode} {
		h, _, p := newPickHarness(t, contract.OwnerYesModes)
		h.ready(sidA, 2, picked(bypassMode))
		h.mustPrompt(sidA, 2, "prm_1", "plan")
		h.waitEvent(sidA, contract.EventPermissionRequested, nil)
		for i, mode := range []string{bypassMode, other} {
			if err := h.setMode(fmt.Sprint("r", i), sidA, 2, mode); err != nil {
				t.Fatal(err)
			}
			h.wantStays(sidA)
		}
		h.pickLater(sidA, 2, bypassMode)
		h.wantGivenBack(sidA, contract.TurnAwaitingPermission)
		h.wantCalls(p, "0:resume "+bypassMode, "0:mode "+bypassMode, "0:prompt plan", "0:mode "+bypassMode, "0:mode "+other)
	}
}

// An elicitation, Claude's own question to the owner, is never cut: the reply goes on with its answer until the next
// permission question.
func TestAPickNeverCutsAnElicitation(t *testing.T) {
	h, _, p := newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "elicit ask")
	h.waitEvent(sidA, contract.EventElicitationRequested, nil)
	h.pickLater(sidA, 2, autoMode)
	h.wantStays(sidA)
	id := lastOf[*contract.ElicitationRequestedData](t, h, sidA, contract.EventElicitationRequested).RequestID
	h.mustAck(&contract.SessionElicitationResponseMsg{SessionID: sidA, Epoch: 2, RequestID: id, Response: contract.AcpCreateElicitationResponse(`{"action":"decline"}`)})
	h.wantGivenBack(sidA, contract.TurnMidTurn)
	h.wantCalls(p, "0:resume ", "0:prompt elicit ask", "0:answer decline")

	// An agent that is open for the pick goes there at once.
	h, _, p = newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2, picked(bypassMode))
	h.mustPrompt(sidA, 2, "prm_1", "elicit")
	h.waitEvent(sidA, contract.EventElicitationRequested, nil)
	for i, mode := range []string{contract.DefaultSessionMode, bypassMode} {
		if err := h.setMode(fmt.Sprint("r", i), sidA, 2, mode); err != nil {
			t.Fatal(err)
		}
	}
	h.wantStays(sidA)
	h.wantCalls(p, "0:resume "+bypassMode, "0:mode "+bypassMode, "0:prompt elicit", "0:mode default", "0:mode "+bypassMode)
}

// With no question the pick waits for the end of the reply, also when the agent goes to another mode by itself meanwhile.
// The agent that was not opened for it starts no other reply, not even one that the router sends the moment the session
// is idle.
func TestAPickWaitsForTheEndOfTheReply(t *testing.T) {
	h, _, p := newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "wait")
	h.pickLater(sidA, 2, bypassMode)
	p.agent(0).goTo(contract.AcceptEditsMode)
	h.wantStays(sidA)
	early := make(chan error, 1)
	h.on(contract.TypeSessionState, func(m contract.Message) (any, error) {
		if m.(*contract.SessionStateMsg).State == contract.HolderIdle {
			_, err := h.r.Deliver(context.Background(), &contract.SessionPromptMsg{SessionID: sidA, Epoch: 2,
				Prompt: contract.QueuedPrompt{PromptID: "prm_2", Content: []contract.PromptContentBlock{contract.TextBlock("hello")}}})
			select {
			case early <- err:
			default:
			}
		}
		return nil, nil
	})
	p.agent(0).finish()
	h.wantGivenBack(sidA, contract.TurnIdle)
	if err := <-early; !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("a prompt for the old agent: %v, want invalid_state", err)
	}
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndEndTurn {
		t.Fatalf("turn.ended %+v", te)
	}
	h.wantCalls(p, "0:resume ", "0:prompt wait")
}

// The owner picks again before the first pick took effect: a mode that the agent serves is set at once, and nothing is
// given back.
func TestALaterPickCounts(t *testing.T) {
	h, _, p := newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "wait ask")
	h.pickLater(sidA, 2, bypassMode)
	h.pickLater(sidA, 2, autoMode)
	if err := h.setMode("r3", sidA, 2, contract.AcceptEditsMode); err != nil {
		t.Fatal(err)
	}
	p.agent(0).finish()
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	h.wantStays(sidA)
	h.wantCalls(p, "0:resume ", "0:prompt wait ask", "0:mode acceptEdits")
}

// A pick down takes effect at once, also during a reply, and the agent, which stays open for the old mode, is replaced
// once no reply runs: the next one is closed.
func TestAPickDown(t *testing.T) {
	for _, tc := range []struct {
		name, down string
		reply      bool
	}{
		{"to Ask me in a reply", contract.DefaultSessionMode, true},
		{"to Accept edits in a reply", contract.AcceptEditsMode, true},
		{"to Auto mode at rest", autoMode, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, p := newPickHarness(t, contract.OwnerYesModes)
			h.ready(sidA, 2, picked(bypassMode))
			calls := []string{"0:resume " + bypassMode, "0:mode " + bypassMode}
			if tc.reply {
				h.mustPrompt(sidA, 2, "prm_1", "wait")
				calls = append(calls, "0:prompt wait")
			}
			if err := h.setMode("r1", sidA, 2, tc.down); err != nil {
				t.Fatal(err)
			}
			h.wantCalls(p, append(calls, "0:mode "+tc.down)...)
			if evs := h.modeEvents(sidA); len(evs) != 1 || lastMode(evs) != tc.down {
				t.Fatalf("mode records %v", evs)
			}
			if tc.reply {
				h.wantStays(sidA)
				p.agent(0).finish()
			}
			h.wantGivenBack(sidA, contract.TurnIdle)
			next := ""
			opts := []func(*contract.LeaseGrantedMsg){inMode(tc.down)}
			if tc.down == autoMode {
				next, opts = autoMode, append(opts, picked(autoMode))
			}
			h.grant(sidA, 3, opts...)
			h.waitFor("the next agent", func([]contract.Message) bool { return slices.Contains(p.got(), "1:resume "+next) })
		})
	}
}

// D-376: Plan ends no pick, whoever goes there. The agent stays open for the pick and the session stays here, so the way
// back into the picked mode needs no other agent and cuts nothing. A session that comes in Plan with its pick gets an
// agent opened for the pick, in Plan. The agent's own word leads out of the owner's Plan into nothing. Where this device's
// own list leaves Plan out it is refused, and the pick stays.
func TestPlanKeepsThePick(t *testing.T) {
	h, _, p := newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2, picked(bypassMode))
	h.mustPrompt(sidA, 2, "prm_1", "wait")
	calls := []string{"0:resume " + bypassMode, "0:mode " + bypassMode, "0:prompt wait", "0:mode " + planMode}
	if err := h.setMode("r1", sidA, 2, planMode); err != nil {
		t.Fatal(err)
	}
	h.wantCalls(p, calls...)
	p.agent(0).finish()
	h.wantStays(sidA)
	if err := h.setMode("r2", sidA, 2, bypassMode); err != nil {
		t.Fatal(err)
	}
	h.wantCalls(p, append(calls, "0:mode "+bypassMode)...)
	h.wantStays(sidA)
	if evs := h.modeEvents(sidA); len(evs) != 2 || evs[0][1] != planMode || lastMode(evs) != bypassMode {
		t.Fatalf("mode records %v", evs)
	}

	h, _, p = newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2, picked(bypassMode), inMode(planMode))
	calls = []string{"0:resume " + bypassMode, "0:mode " + planMode}
	h.wantCalls(p, calls...)
	if err := h.setMode("r1", sidA, 2, bypassMode); err != nil {
		t.Fatal(err)
	}
	h.wantCalls(p, append(calls, "0:mode "+bypassMode)...)
	h.wantStays(sidA)

	// Only he leads it back: an agent that leaves his Plan by itself is put back into it, one that got his answer stays.
	for _, comes := range []bool{false, true} {
		h, _, p = newPickHarness(t, contract.OwnerYesModes)
		calls = []string{"0:resume " + bypassMode, "0:mode " + planMode, "0:prompt wait plan", "0:mode " + planMode}
		if comes {
			h.ready(sidA, 2, picked(bypassMode), inMode(planMode))
		} else {
			h.ready(sidA, 2, picked(bypassMode))
			if err := h.setMode("r1", sidA, 2, planMode); err != nil {
				t.Fatal(err)
			}
			calls = slices.Insert(calls, 1, "0:mode "+bypassMode)
		}
		h.mustPrompt(sidA, 2, "prm_1", "wait plan")
		p.agent(0).goTo(bypassMode)
		h.wantCalls(p, calls...)
		p.agent(0).finish()
		h.waitEvent(sidA, contract.EventPermissionRequested, nil)
		id := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested).RequestID
		h.mustAck(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: id, Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"exit-plan-bypass"}`)})
		h.waitEvent(sidA, contract.EventTurnEnded, nil)
		h.wantStays(sidA)
		h.wantCalls(p, append(calls, "0:answer exit-plan-bypass")...)
	}

	h, _, p = newPickHarness(t, contract.OwnerYesModes, func(d *Deps) { d.RemoteModes = modesOf("default", "acceptEdits") })
	h.ready(sidA, 2, picked(bypassMode))
	if err := h.setMode("r1", sidA, 2, planMode); !contract.IsCode(err, contract.CodeModeNotAllowed) {
		t.Fatalf("Plan on a device whose list leaves it out: %v", err)
	}
	h.wantStays(sidA)
	h.wantCalls(p, "0:resume "+bypassMode, "0:mode "+bypassMode)
	// A session that comes there in his Plan goes on in the mode that asks: not in the pick, nor in what a transcript says.
	for _, transcript := range []string{bypassMode, contract.AcceptEditsMode} {
		h, _, p = newPickHarness(t, contract.OwnerYesModes, func(d *Deps) { d.RemoteModes = modesOf("default", "acceptEdits") })
		p.resumeIn = transcript
		h.ready(sidA, 2, picked(bypassMode), inMode(planMode))
		h.wantCalls(p, "0:resume "+bypassMode, "0:mode "+contract.DefaultSessionMode)
	}
}

// A session in which no prompt ran has no transcript that another agent could resume: it keeps its agent, its first
// reply starts in the old mode, and it is cut at the first question.
func TestAPickBeforeTheFirstPrompt(t *testing.T) {
	h, _, p := newPickHarness(t, contract.OwnerYesModes)
	h.mustAck(h.createMsg("req_1", "", ""))
	h.waitState(sidB, contract.HolderIdle)
	h.pickLater(sidB, 1, bypassMode)
	h.wantStays(sidB)
	h.mustPrompt(sidB, 1, "prm_1", "ask")
	h.wantGivenBack(sidB, contract.TurnMidTurn)
	h.wantCalls(p, "0:new ", "0:mode default", "0:prompt ask")
	if len(h.eventsOf(sidB, contract.EventPermissionRequested)) != 0 {
		t.Fatal("the question was shown")
	}
}

// An agent that starts again after a crash is opened for the pick and put into it; also for a pick that waited, whose
// reply then goes on in the mode without being cut.
func TestACrashKeepsThePick(t *testing.T) {
	h, _, p := newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2, picked(bypassMode))
	h.mustPrompt(sidA, 2, "prm_1", "wait")
	h.wantCalls(p, "0:resume "+bypassMode, "0:mode "+bypassMode, "0:prompt wait") // the agent has it before it crashes
	h.proc(0).Exit(contract.NewError(contract.CodeAgentCrashed, "exit status 1"))
	h.wantCalls(p, "0:resume "+bypassMode, "0:mode "+bypassMode, "0:prompt wait", "1:resume "+bypassMode, "1:mode "+bypassMode)

	h, _, p = newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "wait")
	h.adapter.midReply(t, sidA, "wait")
	h.pickLater(sidA, 2, autoMode)
	h.wantCalls(p, "0:resume ", "0:prompt wait")
	h.proc(0).Exit(contract.NewError(contract.CodeAgentCrashed, "exit status 1"))
	h.wantCalls(p, "0:resume ", "0:prompt wait", "1:resume "+autoMode, "1:mode "+autoMode)
	h.advanceUntil("the reply goes on", 500*time.Millisecond, 10*time.Second, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
	h.wantStays(sidA)
}

// What ends the session's stay once no reply runs, a pick or a lease.revoke {turn_end}, does not lose the reply of an agent
// that crashed: while a new one starts the session does not rest, and the reply goes on first.
func TestWhatComesDuringACrashRestartKeepsTheReply(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		h, _, p := newPickHarness(t, contract.OwnerYesModes)
		h.ready(sidA, 2)
		h.mustPrompt(sidA, 2, "prm_1", "wait")
		h.adapter.midReply(t, sidA, "wait")
		h.wantCalls(p, "0:resume ", "0:prompt wait")
		hold := p.holdBack("session/resume")
		h.proc(0).Exit(contract.NewError(contract.CodeAgentCrashed, "exit status 1"))
		h.waitHeld(p, "session/resume") // of the new agent, which was opened for no pick
		if revoke {
			h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "turn_end"})
			settle()
			close(hold)
		} else {
			res, err := h.deliver(setModeMsg("r1", sidA, 2, bypassMode))
			if err != nil {
				t.Fatal(err)
			}
			settle()
			close(hold)
			if err := answerOf(t, res); !contract.IsCode(err, contract.CodeInvalidState) {
				t.Fatalf("session.set_mode: %v", err)
			}
		}
		h.advanceUntil("the reply goes on", 500*time.Millisecond, 10*time.Second, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
		if c := h.waitRelease(sidA).Continuation; c.Needed {
			t.Fatalf("released with %+v", c)
		}
		h.waitGone(sidA)
		h.wantCalls(p, "0:resume ", "0:prompt wait", "1:resume ", "1:prompt Continue.")
	}
}

// A settings file can turn a mode off, and a model can have no Auto mode. A grant that names such a pick still starts the
// session, in a mode that asks or in the one the agent went to, and gives it back only once the router's wish was refused:
// else the grant and the release would go on in turns.
func TestAPickTheAgentDoesNotGoTo(t *testing.T) {
	h, _, p := newPickHarness(t, contract.OwnerYesModes)
	p.off = bypassMode
	h.ready(sidA, 2, picked(bypassMode))
	h.wantStays(sidA)
	h.wantCalls(p, "0:resume "+bypassMode, "0:mode "+bypassMode)
	if st := h.states(sidA); snapshotMode(st[0]) != contract.DefaultSessionMode || lastMode(h.modeEvents(sidA)) != contract.DefaultSessionMode {
		t.Fatalf("mode %s, records %v", snapshotMode(st[0]), h.modeEvents(sidA))
	}
	if err := h.setMode("r1", sidA, 2, bypassMode); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("session.set_mode: %v", err)
	}
	if n := h.notices(sidA); len(n) != 1 || n[0][2] != "The agent does not offer the mode Bypass permissions." {
		t.Fatalf("notices %v", n)
	}
	h.waitRelease(sidA)

	h, _, p = newPickHarness(t, contract.OwnerYesModes)
	p.elsewhere = map[string]string{autoMode: contract.AcceptEditsMode}
	h.ready(sidA, 2, picked(autoMode))
	h.wantStays(sidA)
	if st := h.states(sidA); snapshotMode(st[len(st)-1]) != contract.AcceptEditsMode {
		t.Fatalf("mode %s", snapshotMode(st[len(st)-1]))
	}

	// A new session runs its first reply there, and its next agent is closed.
	h, _, p = newPickHarness(t, contract.OwnerYesModes)
	p.elsewhere = map[string]string{autoMode: contract.AcceptEditsMode}
	h.mustAck(h.createMsg("req_1", autoMode, "hello"))
	h.wantGivenBack(sidB, contract.TurnIdle)
	h.wantCalls(p, "0:new "+autoMode, "0:mode "+autoMode, "0:prompt hello")
}

// D-376: a question never leads into these modes, also while the yes stands. Only a session that the owner picked for one
// keeps the option back into it, and stays in its mode; Claude goes to Plan and back by itself, which ends no pick.
func TestThePlanQuestionLeadsOnlyBackIntoThePick(t *testing.T) {
	// ask has an agent that went to Plan by itself ask its question; answer is the owner's.
	ask := func(options []string, opts ...func(*contract.LeaseGrantedMsg)) (h *harness, y *ownerYes, p *pickAgents, answer func(string) error) {
		t.Helper()
		h, y, p = newPickHarness(t, contract.OwnerYesModes)
		h.ready(sidA, 2, opts...)
		h.mustPrompt(sidA, 2, "prm_1", "wait plan")
		p.agent(0).goTo(planMode)
		p.agent(0).finish()
		h.waitEvent(sidA, contract.EventPermissionRequested, nil)
		q := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
		var ids []string
		for _, o := range q.Options {
			ids = append(ids, optionID(o))
		}
		if !slices.Equal(ids, options) {
			t.Fatalf("options %v, want %v", ids, options)
		}
		return h, y, p, func(optionID string) error {
			_, err := h.deliver(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: q.RequestID,
				Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"` + optionID + `"}`)})
			return err
		}
	}
	without := []string{"exit-plan-accept-edits", "exit-plan-default", "reject"}
	with := append([]string{"exit-plan-bypass"}, without...)

	_, _, _, answer := ask(without)
	for _, id := range []string{"exit-plan-auto", "exit-plan-bypass"} {
		if err := answer(id); !contract.IsCode(err, contract.CodeModeNotAllowed) {
			t.Fatalf("with no pick, the answer %s: %v", id, err)
		}
	}

	h, _, _, answer := ask(with, picked(bypassMode))
	if err := answer("exit-plan-auto"); !contract.IsCode(err, contract.CodeModeNotAllowed) {
		t.Fatalf("an answer into a mode he did not pick: %v", err)
	}
	if err := answer("exit-plan-bypass"); err != nil {
		t.Fatal(err)
	}
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	h.wantStays(sidA)

	// "Yes" ends the pick, and so does "Yes, and accept edits", which the device carries out itself after the agent's own
	// "Yes": the next agent is closed.
	for _, id := range []string{"exit-plan-default", "exit-plan-accept-edits"} {
		h, _, p, answer := ask(with, picked(bypassMode))
		if err := answer(id); err != nil {
			t.Fatal(err)
		}
		h.wantGivenBack(sidA, contract.TurnIdle)
		if !slices.Contains(p.got(), "0:answer exit-plan-default") {
			t.Fatalf("%s: the agents got %v", id, p.got())
		}
	}

	// An agent that does not report the mode it went to after its "Yes": Accept edits follows all the same, and the session
	// goes back then, although no reply runs any more.
	h, _, p, answer := ask(with, picked(bypassMode))
	p.mute = true
	if err := answer("exit-plan-accept-edits"); err != nil {
		t.Fatal(err)
	}
	h.advanceUntil("the release", 50*time.Millisecond, agentFollowUp+time.Second, func() bool { return len(h.releases(sidA)) == 1 })
	if got := p.got(); got[len(got)-1] != "0:mode "+contract.AcceptEditsMode {
		t.Fatalf("the agents got %v", got)
	}

	// The yes ends while the question is open: its option into Bypass permissions is taken no more, the others are.
	h, y, _, answer := ask(with, picked(bypassMode))
	y.end()
	h.e.EndYes()
	if err := answer("exit-plan-bypass"); !contract.IsCode(err, contract.CodeModeNotAllowed) {
		t.Fatalf("an answer into a mode of a yes that ended: %v", err)
	}
	if err := answer("exit-plan-default"); err != nil {
		t.Fatal(err)
	}
	h.wantGivenBack(sidA, contract.TurnIdle)
}

// D-373: when the yes ends, a session with a pick goes to the mode that asks at once, at rest and in a reply, which runs
// on, and is given back once no reply runs, so that its next agent is closed. One without a pick is left alone.
func TestTheYesEnds(t *testing.T) {
	for _, reply := range []bool{false, true} {
		h, y, p := newPickHarness(t, contract.OwnerYesModes)
		h.ready(sidA, 2, picked(bypassMode))
		calls := []string{"0:resume " + bypassMode, "0:mode " + bypassMode}
		if reply {
			h.mustPrompt(sidA, 2, "prm_1", "wait ask")
			calls = append(calls, "0:prompt wait ask")
		}
		y.end()
		h.e.EndYes()
		h.wantCalls(p, append(calls, "0:mode default")...)
		h.waitFor("the record", func([]contract.Message) bool { return lastMode(h.modeEvents(sidA)) == contract.DefaultSessionMode })
		if reply {
			h.wantStays(sidA)
			p.agent(0).finish()
			h.waitEvent(sidA, contract.EventPermissionRequested, nil) // it asks now
			id := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested).RequestID
			h.mustAck(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: id, Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"reject"}`)})
		}
		h.wantGivenBack(sidA, contract.TurnIdle)
		h.grant(sidA, 3, picked(bypassMode))
		h.waitFor("the next agent", func([]contract.Message) bool { return slices.Contains(p.got(), "1:resume ") })
	}

	h, y, p := newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2, inMode(planMode))
	y.end()
	h.e.EndYes()
	h.wantStays(sidA)
	h.wantCalls(p, "0:resume ")
}

// A laptop's own list can end a pick with nothing that tells the engine (config.md §1): the next prompt finds it. It does
// not run under the agent that was opened for the pick: the session goes to the mode that asks and back to the router,
// which keeps the prompt for the next agent.
func TestAPromptFindsThatThePickEnded(t *testing.T) {
	h, y, p := newPickHarness(t, contract.OwnerYesModes)
	h.ready(sidA, 2, picked(bypassMode))
	h.mustPrompt(sidA, 2, "prm_1", "hello")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	h.waitState(sidA, contract.HolderIdle)
	y.end()
	if _, err := h.prompt(sidA, 2, "prm_2", "more"); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("a prompt under a pick that ended: %v, want invalid_state", err)
	}
	h.wantGivenBack(sidA, contract.TurnIdle)
	h.wantCalls(p, "0:resume "+bypassMode, "0:mode "+bypassMode, "0:prompt hello", "0:mode default")
}

// An agent that does not leave the mode is stopped with its reply, which goes on under a closed one.
func TestAnAgentThatDoesNotLeaveIsStopped(t *testing.T) {
	h, y, p := newPickHarness(t, contract.OwnerYesModes)
	p.deaf = contract.DefaultSessionMode
	h.ready(sidA, 2, picked(autoMode))
	h.mustPrompt(sidA, 2, "prm_1", "wait")
	y.end()
	h.e.EndYes()
	h.advanceUntil("the release", time.Second, 3*setModeWait, func() bool { return len(h.releases(sidA)) == 1 })
	h.wantGivenBack(sidA, contract.TurnMidTurn)
	<-waitDone(h.proc(0))
}

// The yes can end while a session starts. Then no reply starts, or goes on, in the mode, and nothing fails.
func TestTheYesEndsDuringAStart(t *testing.T) {
	// A grant, while the agent resumes, in the mode or on its way there: it goes to the mode that asks, not to Accept edits
	// as after a terminal's Bypass permissions, and the session goes back with what it was granted.
	for _, held := range []string{"session/resume", "session/set_mode"} {
		h, y, p := newPickHarness(t, contract.OwnerYesModes, func(d *Deps) { d.Role = contract.DeviceMachine })
		h.adapter.SetMode(sidA, bypassMode)
		calls := []string{"0:resume " + bypassMode}
		if held == "session/resume" {
			p.resumeIn = bypassMode
		} else {
			calls = append(calls, "0:mode "+bypassMode)
		}
		hold := p.holdBack(held)
		cont := contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn}
		h.grant(sidA, 2, picked(bypassMode), withContinuation(cont))
		h.waitHeld(p, held)
		y.end()
		h.e.EndYes()
		close(hold)
		if rel := h.waitRelease(sidA); !rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationSleep {
			t.Fatalf("%s: released with %+v", held, rel.Continuation)
		}
		h.waitGone(sidA)
		h.wantCalls(p, append(calls, "0:mode default")...)
		if len(h.states(sidA)) != 0 || len(h.eventsOf(sidA, contract.EventSessionError)) != 0 || lastMode(h.modeEvents(sidA)) != contract.DefaultSessionMode {
			t.Fatalf("%s: sent: %s", held, h.summary())
		}
	}

	// A new session: its agent goes to the mode that asks before the prompt, and is replaced after that reply.
	h, y, p := newPickHarness(t, contract.OwnerYesModes)
	hold := p.holdBack("session/set_mode")
	h.mustAck(h.createMsg("req_1", bypassMode, "hello"))
	h.waitHeld(p, "session/set_mode")
	y.end()
	h.e.EndYes()
	close(hold)
	h.wantGivenBack(sidB, contract.TurnIdle)
	h.wantCalls(p, "0:new "+bypassMode, "0:mode "+bypassMode, "0:mode default", "0:prompt hello")

	// A new session that still waits for the agent software gets a closed agent.
	prepared := make(chan struct{})
	h, y, p = newPickHarness(t, contract.OwnerYesModes, func(d *Deps) {
		d.Prepare = func(context.Context) error { <-prepared; return nil }
	})
	h.mustAck(h.createMsg("req_1", bypassMode, "hello"))
	settle()
	y.end()
	h.e.EndYes()
	close(prepared)
	h.waitEvent(sidB, contract.EventTurnEnded, nil)
	h.wantCalls(p, "0:new ", "0:mode default", "0:prompt hello")
	if len(h.createFailures()) != 0 || len(testrouter.OfType[*contract.LeaseReleaseMsg](h.r)) != 0 {
		t.Fatalf("sent: %s", h.summary())
	}
}
