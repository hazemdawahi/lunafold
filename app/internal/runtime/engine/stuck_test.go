package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// stopsReading is an agent that answers initialize and session/resume, then reads nothing more of
// its stdin once a session/prompt came: the turn runs on, and every later write to the agent blocks
// as on a full pipe.
func stopsReading(p *fakes.Process) {
	s := &scripted{p: p}
	go func() {
		r := bufio.NewReader(p.AgentIn())
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				p.Exit(nil)
				return
			}
			var m rpcIn
			if json.Unmarshal(line, &m) != nil {
				continue
			}
			switch m.Method {
			case "initialize":
				s.reply(m.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}})
			case "session/resume":
				s.reply(m.ID, resumed("default"))
			case "session/prompt":
				return
			}
		}
	}()
}

// stuckTurn starts a turn whose agent then stops reading its stdin.
func stuckTurn(t *testing.T) (*harness, *fakes.Process) {
	t.Helper()
	h := newHarness(t, func(d *Deps) { d.Timing.AgentExitWait = 300 * time.Millisecond })
	h.script = stopsReading
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "x")
	p := h.proc(0)
	// Runs before the harness stops: ending the process also ends a write nothing bounded.
	t.Cleanup(func() { p.Exit(nil) })
	return h, p
}

// agentEnded waits for the SIGTERM an agent that stopped reading gets once a write to it made no
// progress for agentExitWaitMs (real time), then moves the fake clock to the SIGKILL that ends it.
func agentEnded(t *testing.T, h *harness, p *fakes.Process) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !slices.Contains(p.Signals(), os.Signal(syscall.SIGTERM)) {
		if time.Now().After(deadline) {
			t.Fatalf("no SIGTERM after 10s: the write to the agent that stopped reading still blocks (signals %v)", p.Signals())
		}
		time.Sleep(5 * time.Millisecond)
	}
	exited := waitDone(p)
	h.advanceUntil("agent killed", 500*time.Millisecond, 10*time.Second, func() bool {
		select {
		case <-exited:
			return true
		default:
			return false
		}
	})
	if sig := p.Signals(); sig[len(sig)-1] != os.Kill {
		t.Fatalf("signals %v, want SIGTERM, then SIGKILL", sig)
	}
}

// A self-fence cancels the turn: its session/cancel to an agent that stopped reading gives up after
// agentExitWaitMs, so the lease manager's announcement, which A1's commits wait for, ends; the
// agent is then ended.
func TestSelfFenceWithAnAgentThatStoppedReading(t *testing.T) {
	h, p := stuckTurn(t)
	fenced := make(chan struct{})
	go func() {
		h.leases.Fence(sidA)
		close(fenced)
	}()
	select {
	case <-fenced:
	case <-time.After(10 * time.Second):
		t.Fatal("the self-fence still waits for session/cancel to an agent that stopped reading")
	}
	agentEnded(t, h, p)
}

// firstStopsReading makes the harness's first agent stop reading once a session/prompt came
// (stopsReading); later agents answer every prompt with end_turn.
func firstStopsReading(h *harness) {
	h.script = func(p *fakes.Process) { // spawn holds h.mu
		if len(h.procs) == 1 {
			stopsReading(p)
			return
		}
		serveScripted(p, basic(func(s *scripted, m rpcIn) { s.reply(m.ID, map[string]any{"stopReason": "end_turn"}) }))
	}
}

// stuckLimitHarness is stuckTurn's harness on the machine with a 100 s turn limit and a first agent
// that stops reading.
func stuckHarness(t *testing.T, machine bool) (*harness, *fakes.Process) {
	t.Helper()
	h := newHarness(t, func(d *Deps) {
		d.Timing.AgentExitWait = 300 * time.Millisecond
		if machine {
			d.Role = contract.DeviceMachine
			d.Settings = func() contract.Settings { return contract.Settings{TurnMaxDurationS: 100} }
		}
	})
	firstStopsReading(h)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "x")
	p := h.proc(0)
	t.Cleanup(func() { p.Exit(nil) })
	return h, p
}

// endedCancelledNotContinued checks that a turn whose agent ended after session/cancel went to it
// ended cancelled, that a new agent replaced the old one without a continuation, and that the next
// prompt runs on it.
func endedCancelledNotContinued(t *testing.T, h *harness) {
	t.Helper()
	h.advanceUntil("a new agent, idle", 500*time.Millisecond, 60*time.Second, func() bool {
		st := h.states(sidA)
		return h.spawns() == 2 && len(st) > 0 && st[len(st)-1].State == contract.HolderIdle
	})
	h.advance(2*h.e.d.Timing.ContinuationDetect, 500*time.Millisecond) // past a continuation's detect window
	settle()
	if te := decode[*contract.TurnEndedData](t, h.eventsOf(sidA, contract.EventTurnEnded)[0]); te.StopReason != contract.TurnEndCancelled || te.Error != nil {
		t.Fatalf("turn.ended %+v (error %+v), want cancelled", te, te.Error)
	}
	if n, prompted := len(h.eventsOf(sidA, contract.EventTurnStarted)), h.adapter.promptedFor(); n != 1 || len(prompted) != 0 {
		t.Fatalf("the cancelled turn was continued (%d turn.started, continuation prompts %v); sent: %s", n, prompted, h.summary())
	}
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released")
	}
	h.mustPrompt(sidA, 2, "prm_2", "y")
	h.waitFor("second turn", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndEndTurn {
		t.Fatalf("second turn.ended %+v", te)
	}
}

// The owner's session.cancel to an agent that stopped reading ends the turn cancelled, as the owner
// asked: the agent is replaced, and the turn is not continued (agents.md §2.3).
func TestCancelWithAnAgentThatStoppedReading(t *testing.T) {
	h, p := stuckHarness(t, false)
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	agentEnded(t, h, p)
	endedCancelledNotContinued(t, h)
}

// The turn limit's cancel to an agent that stopped reading ends the turn cancelled with the
// limit's notice, as when the agent reads it; the turn is not continued.
func TestTurnLimitWithAnAgentThatStoppedReading(t *testing.T) {
	h, p := stuckHarness(t, true)
	settle()
	h.advance(101*time.Second, time.Second)
	agentEnded(t, h, p)
	endedCancelledNotContinued(t, h)
	notices := slices.DeleteFunc(h.eventsOf(sidA, contract.EventACPUpdate), func(e contract.CanonicalEventInput) bool {
		return !strings.Contains(string(e.Data), "Turn time limit reached")
	})
	if len(notices) != 1 {
		t.Fatalf("%d time limit notices; sent: %s", len(notices), h.summary())
	}
}

// He picks another device, or the network goes, while an agent that crashed in a reply starts again: the reply was about to go
// on, so the release hands it to the next holder.
func TestAPickWhileACrashedReplyStartsAgain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fenced bool
		reason contract.ContinuationReason
	}{{"a pick", false, contract.ContinuationOwner}, {"a lost connection", true, contract.ContinuationSelfFence}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.ready(sidA, 2)
			h.mustPrompt(sidA, 2, "prm_1", "fake:crash")
			h.waitFor("the new agent", func([]contract.Message) bool { return h.spawns() == 2 && h.received(1, "session/resume") == 1 })
			settle()
			if tc.fenced {
				h.r.SetState(contract.ConnDisconnected)
				h.e.OnDisconnect()
				h.leases.Fence(sidA)
				settle()
				h.r.SetState(contract.ConnReady)
				l := h.lease(sidA, 2, contract.RunnerACP)
				l.Status = contract.LeaseActive
				h.welcomeWith(l)
			} else {
				deadline := int64(30000)
				h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
			}
			if n := len(h.eventsOf(sidA, contract.EventTurnStarted)); n != 1 {
				t.Fatalf("the reply went on already: %d turn.started", n)
			}
			if c := h.waitRelease(sidA).Continuation; !c.Needed || c.TurnState != contract.TurnMidTurn || c.Reason != tc.reason {
				t.Fatalf("the release says %+v", c)
			}
		})
	}
}

// Until the reply really goes on under the new agent, the release names the one that crashed: the router knows of that one,
// and has its message. The new agent waits for the server's setup, or none starts any more.
func TestACrashedReplyGoesAlongUntilItGoesOn(t *testing.T) {
	handsOn := func(t *testing.T, h *harness, reason contract.ContinuationReason) {
		t.Helper()
		c, starts := h.waitRelease(sidA).Continuation, h.eventsOf(sidA, contract.EventTurnStarted)
		if len(starts) != 1 || len(h.eventsOf(sidA, contract.EventTurnEnded)) != 1 {
			t.Fatalf("the reply went on, or ended twice: %s", h.summary())
		}
		if id := decode[*contract.TurnStartedData](t, starts[0]).TurnID; !c.Needed || c.TurnID == nil || *c.TurnID != id || c.Reason != reason {
			t.Fatalf("the release says %+v, the reply was %s", c, id)
		}
	}
	t.Run("a pick during the setup", func(t *testing.T) {
		h, held := heldHarness(t, contract.DeviceMachine)
		h.ready(sidA, 2)
		if _, err := h.prompt(sidA, 2, "prm_1", "fake:crash"); err != nil {
			t.Fatal(err)
		}
		held.wait(t)
		held.gate <- struct{}{}
		h.advanceUntil("the setup of the new agent", 250*time.Millisecond, 20*time.Second, func() bool { return len(held.began) > 0 })
		deadline := int64(30000)
		h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
		h.waitFor("the cut", func([]contract.Message) bool { return h.received(1, "session/cancel") == 1 })
		close(held.gate)
		handsOn(t, h, contract.ContinuationOwner)
	})
	t.Run("no agent starts any more", func(t *testing.T) {
		h := newHarness(t)
		var broken atomic.Bool
		h.adapter.SpawnFunc = func(ctx context.Context, o contract.SpawnOptions) (contract.AgentProcess, error) {
			if broken.Load() {
				return nil, errors.New("no such program")
			}
			return h.spawn(ctx, o)
		}
		h.ready(sidA, 2)
		h.mustPrompt(sidA, 2, "prm_1", "fake:crash")
		h.waitFor("the new agent", func([]contract.Message) bool { return h.spawns() == 2 && h.received(1, "session/resume") == 1 })
		settle()
		broken.Store(true)
		h.proc(1).Exit(nil)
		h.advanceUntil("the release", 250*time.Millisecond, 20*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
		h.waitEvent(sidA, contract.EventSessionError, nil)
		handsOn(t, h, contract.ContinuationAgentRestarted)
	})
}

// A crash with no cancel sent still restarts the agent and continues the turn (CR-24).
func TestCrashWithoutCancelStillContinues(t *testing.T) {
	h, p := stuckHarness(t, false)
	h.adapter.midReply(t, sidA, "x")
	p.Exit(errors.New("crashed"))
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndError || te.Error == nil || te.Error.Code != contract.CodeAgentCrashed {
		t.Fatalf("turn.ended %+v", te)
	}
	h.advanceUntil("continuation", 500*time.Millisecond, 30*time.Second, func() bool {
		return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2
	})
	if ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted); ts.Source != "continuation" || len(h.adapter.promptedFor()) != 1 {
		t.Fatalf("turn.started %+v, continuation prompts %v", ts, h.adapter.promptedFor())
	}
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndEndTurn {
		t.Fatalf("continuation turn.ended %+v", te)
	}
}

// An agent that read the owner's session/cancel and then crashed: the turn still ends cancelled,
// as the owner asked, with no continuation (agents.md §2.3), as when the cancel's write got stuck.
func TestCrashAfterTheCancelEndsTheTurnCancelled(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Timing.AgentExitWait = 300 * time.Millisecond })
	h.script = func(p *fakes.Process) { // spawn holds h.mu
		if len(h.procs) > 1 {
			serveScripted(p, basic(func(s *scripted, m rpcIn) { s.reply(m.ID, map[string]any{"stopReason": "end_turn"}) }))
			return
		}
		// The first turn runs until session/cancel, which the agent reads, then it crashes.
		serveScripted(p, func(s *scripted, m rpcIn) {
			if m.Method == "session/cancel" {
				p.Exit(errors.New("crashed"))
				return
			}
			basic(func(*scripted, rpcIn) {})(s, m)
		})
	}
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "x")
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	endedCancelledNotContinued(t, h)
}

// later records the methods the agents of laterAgents received, each once its answer went out.
type later struct {
	mu      sync.Mutex
	methods []string
	last    *scripted
}

func (l *later) count(method string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return countOf(l.methods, method)
}

func (l *later) agent() *scripted {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

// laterAgents serves the agents the harness spawns from now on: they answer every prompt with
// end_turn; a gate, when not nil, holds their answer to initialize until it is closed.
func laterAgents(h *harness, gate <-chan struct{}) *later {
	l := &later{}
	endTurn := basic(func(s *scripted, m rpcIn) { s.reply(m.ID, map[string]any{"stopReason": "end_turn"}) })
	h.mu.Lock()
	defer h.mu.Unlock()
	h.script = func(p *fakes.Process) { // spawn holds h.mu
		s := serveScripted(p, func(s *scripted, m rpcIn) {
			if m.Method == "initialize" && gate != nil {
				<-gate
			}
			endTurn(s, m)
			l.mu.Lock()
			l.methods = append(l.methods, m.Method)
			l.mu.Unlock()
		})
		l.mu.Lock()
		l.last = s
		l.mu.Unlock()
	}
	return l
}

// The new agent that replaced one whose turn ended cancelled may continue that turn by itself
// (CLAUDE_CODE_RESUME_INTERRUPTED_TURN): the continuation is reported as a turn, takes no prompt,
// gets session/cancel and ends cancelled before the session goes idle (handoff.md §11 rule 2).
func TestCancelledTurnTheNewAgentContinuesIsCancelled(t *testing.T) {
	h, p := stuckHarness(t, false)
	l := laterAgents(h, nil)
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	agentEnded(t, h, p)
	s := h.e.session(sidA)
	h.waitFor("the new agent resumed", func([]contract.Message) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return l.count("session/resume") == 1 && s.detect != nil
	})
	l.agent().update(sidA, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "continuing"}})
	l.agent().update(sidA, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc_1", "title": "Edit", "status": "pending"})
	h.waitEvent(sidA, contract.EventTurnStarted, func(d contract.EventData) bool { return d.(*contract.TurnStartedData).Source == "continuation" })
	ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	h.waitFor("session/cancel to the new agent", func([]contract.Message) bool { return l.count("session/cancel") == 1 })
	h.waitFor("session.state running for the continuation", func([]contract.Message) bool {
		st := h.states(sidA)
		return len(st) > 0 && st[len(st)-1].State == contract.HolderRunning && st[len(st)-1].TurnID != nil && *st[len(st)-1].TurnID == ts.TurnID
	})
	if _, err := h.prompt(sidA, 2, "prm_2", "y"); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("a prompt during the continuation: %v", err)
	}
	h.adapter.setTurn(sidA, contract.TurnIdle) // the transcript shows the turn's end (the interrupt)
	h.advanceUntil("the continuation ended", 500*time.Millisecond, 30*time.Second, func() bool {
		return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2
	})
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.TurnID != ts.TurnID || te.StopReason != contract.TurnEndCancelled {
		t.Fatalf("continuation turn.ended %+v, want cancelled for %s", te, ts.TurnID)
	}
	h.waitState(sidA, contract.HolderIdle)
	if len(h.adapter.promptedFor()) != 0 || l.count("session/prompt") != 0 || len(h.releases(sidA)) != 0 {
		t.Fatalf("continuation prompts %v, %d prompts to the new agent, %d releases", h.adapter.promptedFor(), l.count("session/prompt"), len(h.releases(sidA)))
	}
	h.mustPrompt(sidA, 2, "prm_3", "z")
	h.waitFor("the next turn", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 3 })
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndEndTurn {
		t.Fatalf("next turn.ended %+v", te)
	}
}

// A handoff while the new agent starts is the release's to report: no session.error, which the
// router would read after lease.release and hold the next grant for until the owner retries.
func TestHandoffWhileTheNewAgentStartsSendsNoError(t *testing.T) {
	h, p := stuckHarness(t, false)
	gate := make(chan struct{})
	l := laterAgents(h, gate)
	hold := make(chan struct{})
	h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) { <-hold; return nil, nil })
	defer close(hold)
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	agentEnded(t, h, p)
	h.waitFor("the new agent", func([]contract.Message) bool { return h.spawns() == 2 })
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &deadline})
	h.advanceUntil("lease.release", 500*time.Millisecond, 60*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	close(gate) // the new agent answers initialize while the session releases
	exited := waitDone(h.proc(1))
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatalf("the new agent was not stopped (got %v)", l.count("initialize"))
	}
	time.Sleep(100 * time.Millisecond)
	if evs := h.eventsOf(sidA, contract.EventSessionError); len(evs) != 0 {
		t.Fatalf("session.error during the handoff: %s; sent: %s", evs[0].Data, h.summary())
	}
}

// A handoff (lease.revoke now) cuts the turn of an agent that stopped reading: the agent is ended
// (R3) and lease.release goes out.
func TestRevokeWithAnAgentThatStoppedReading(t *testing.T) {
	h, p := stuckTurn(t)
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &deadline})
	agentEnded(t, h, p)
	h.advanceUntil("lease.release", 500*time.Millisecond, 60*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
}

// A new agent that continued the cancelled turn by itself and then ended (here it exits on the
// session/cancel it gets, as a crash or endStuck ends one) ends that continuation cancelled at once,
// with no transcript to wait for: another agent replaces it, the session goes idle and takes prompts.
func TestCancelledContinuationWhoseAgentEndsEndsCancelled(t *testing.T) {
	h, p := stuckHarness(t, false)
	var mu sync.Mutex
	var resumed []*scripted
	endTurn := basic(func(s *scripted, m rpcIn) { s.reply(m.ID, map[string]any{"stopReason": "end_turn"}) })
	h.mu.Lock()
	h.script = func(np *fakes.Process) { // spawn holds h.mu
		serveScripted(np, func(s *scripted, m rpcIn) {
			if m.Method == "session/cancel" {
				np.Exit(errors.New("crashed"))
				return
			}
			endTurn(s, m)
			if m.Method == "session/resume" {
				mu.Lock()
				resumed = append(resumed, s)
				mu.Unlock()
			}
		})
	}
	h.mu.Unlock()
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	agentEnded(t, h, p)
	s := h.e.session(sidA)
	h.waitFor("the new agent resumed", func([]contract.Message) bool {
		mu.Lock()
		n := len(resumed)
		mu.Unlock()
		s.mu.Lock()
		defer s.mu.Unlock()
		return n == 1 && s.detect != nil
	})
	mu.Lock()
	second := resumed[0]
	mu.Unlock()
	second.update(sidA, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "continuing"}})
	h.waitEvent(sidA, contract.EventTurnStarted, func(d contract.EventData) bool { return d.(*contract.TurnStartedData).Source == "continuation" })
	ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	h.advanceUntil("the continuation ended", 500*time.Millisecond, 30*time.Minute, func() bool {
		return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2
	})
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.TurnID != ts.TurnID || te.StopReason != contract.TurnEndCancelled || te.Error != nil {
		t.Fatalf("continuation turn.ended %+v (error %+v), want cancelled for %s", te, te.Error, ts.TurnID)
	}
	h.advanceUntil("another agent, idle", 500*time.Millisecond, 60*time.Second, func() bool {
		st := h.states(sidA)
		return h.spawns() == 3 && len(st) > 0 && st[len(st)-1].State == contract.HolderIdle
	})
	if n, prompted, rel := len(h.eventsOf(sidA, contract.EventTurnEnded)), h.adapter.promptedFor(), h.releases(sidA); n != 2 || len(prompted) != 0 || len(rel) != 0 {
		t.Fatalf("%d turn.ended, continuation prompts %v, %d releases; sent: %s", n, prompted, len(rel), h.summary())
	}
	h.mustPrompt(sidA, 2, "prm_2", "y")
	h.waitFor("the next turn", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 3 })
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndEndTurn {
		t.Fatalf("next turn.ended %+v", te)
	}
}

// A built-in continuation after a grant whose agent crashes ends as a crashed turn does: turn.ended
// agent_crashed, a new agent, and the turn continued (CR-24); the session does not hang.
func TestBuiltInContinuationWhoseAgentCrashesIsContinued(t *testing.T) {
	h := newHarness(t)
	l := laterAgents(h, nil)
	h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn}))
	h.waitFor("resume", func([]contract.Message) bool {
		s := h.e.session(sidA)
		if s == nil || l.count("session/resume") != 1 {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.detect != nil
	})
	l.agent().update(sidA, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "continuing"}})
	h.waitEvent(sidA, contract.EventTurnStarted, nil)
	ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	if ts.Source != "continuation" || ts.Prompt != nil {
		t.Fatalf("turn.started %+v", ts)
	}
	h.proc(0).Exit(errors.New("crashed"))
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.TurnID != ts.TurnID || te.StopReason != contract.TurnEndError || te.Error == nil || te.Error.Code != contract.CodeAgentCrashed {
		t.Fatalf("turn.ended %+v, want agent_crashed for %s", te, ts.TurnID)
	}
	h.advanceUntil("the turn continued", 500*time.Millisecond, 30*time.Second, func() bool {
		return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2
	})
	if prompted := h.adapter.promptedFor(); h.spawns() != 2 || len(prompted) != 1 {
		t.Fatalf("%d spawns, continuation prompts %v", h.spawns(), prompted)
	}
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndEndTurn {
		t.Fatalf("continuation turn.ended %+v", te)
	}
	h.waitState(sidA, contract.HolderIdle)
	h.mustPrompt(sidA, 3, "prm_1", "x")
	h.waitFor("the next turn", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 3 })
}

// The owner's session.cancel for a built-in continuation whose agent already ended (onAgentExit
// cleared it before the turn's end was seen) still counts: the turn ends cancelled, not continued.
func TestCancelAfterTheAgentEndedEndsTheContinuationCancelled(t *testing.T) {
	h := newHarness(t)
	l := laterAgents(h, nil)
	h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn}))
	h.waitFor("resume", func([]contract.Message) bool {
		s := h.e.session(sidA)
		if s == nil || l.count("session/resume") != 1 {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.detect != nil
	})
	l.agent().update(sidA, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "continuing"}})
	h.waitEvent(sidA, contract.EventTurnStarted, nil)
	ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	h.waitFor("session.state running for the continuation", func([]contract.Message) bool {
		st := h.states(sidA)
		return len(st) > 0 && st[len(st)-1].State == contract.HolderRunning && st[len(st)-1].TurnID != nil && *st[len(st)-1].TurnID == ts.TurnID
	})
	settle() // watchBuiltIn took the agent
	s := h.e.session(sidA)
	s.mu.Lock()
	s.agent = nil // as onAgentExit leaves it once the agent ended
	s.mu.Unlock()
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 3, Reason: "owner"})
	h.proc(0).Exit(errors.New("crashed"))
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.TurnID != ts.TurnID || te.StopReason != contract.TurnEndCancelled || te.Error != nil {
		t.Fatalf("turn.ended %+v (error %+v), want cancelled for %s", te, te.Error, ts.TurnID)
	}
	h.advanceUntil("a new agent, idle", 500*time.Millisecond, 60*time.Second, func() bool {
		st := h.states(sidA)
		return h.spawns() == 2 && len(st) > 0 && st[len(st)-1].State == contract.HolderIdle
	})
	if n, prompted := len(h.eventsOf(sidA, contract.EventTurnEnded)), h.adapter.promptedFor(); n != 1 || len(prompted) != 0 || l.count("session/cancel") != 0 {
		t.Fatalf("%d turn.ended, continuation prompts %v, %d session/cancel", n, prompted, l.count("session/cancel"))
	}
}

// A lease.revoke {turn_end} while a new agent replaces one whose turn ended cancelled waits for the
// replacement's decision (a continuation it starts by itself, or idle), then releases idle.
func TestTurnEndRevokeDuringTheReplacementWaits(t *testing.T) {
	h, p := stuckHarness(t, false)
	gate := make(chan struct{})
	open := sync.OnceFunc(func() { close(gate) })
	defer open()
	l := laterAgents(h, gate)
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	agentEnded(t, h, p)
	h.waitFor("the new agent", func([]contract.Message) bool { return h.spawns() == 2 })
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeModeChange, When: "turn_end"})
	h.advance(2*time.Second, 500*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	if rel := h.releases(sidA); len(rel) != 0 {
		t.Fatalf("released during the restart: %+v", rel[0].Continuation)
	}
	open() // the new agent answers initialize, then resumes
	h.waitFor("the new agent resumed", func([]contract.Message) bool { return l.count("session/resume") == 1 })
	h.advanceUntil("lease.release", 500*time.Millisecond, 30*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	c := h.releases(sidA)[0].Continuation
	if c.Needed || c.Reason != contract.ContinuationModeChange || c.TurnState != contract.TurnIdle {
		t.Fatalf("lease.release continuation %+v, want needed false, mode_change, idle", c)
	}
	if n := len(h.eventsOf(sidA, contract.EventTurnEnded)); n != 1 || l.count("session/prompt") != 0 {
		t.Fatalf("%d turn.ended, %d prompts to the new agent", n, l.count("session/prompt"))
	}
}

// A lease.revoke {turn_end} that comes while the turn.ended of a turn that ended cancelled after
// its agent ended is on its way (the router has yet to ack it) waits for the replacement's
// decision too, then releases idle (agents.md §2.3).
func TestTurnEndRevokeWhileTheCancelledTurnEndsWaits(t *testing.T) {
	h, p := stuckHarness(t, false)
	gate := make(chan struct{})
	openGate := sync.OnceFunc(func() { close(gate) })
	defer openGate()
	l := laterAgents(h, gate)
	held, hold := make(chan struct{}), make(chan struct{})
	heldOnce := sync.OnceFunc(func() { close(held) })
	openHold := sync.OnceFunc(func() { close(hold) })
	defer openHold()
	h.on(contract.TypeSessionEvents, func(m contract.Message) (any, error) {
		for _, ev := range m.(*contract.SessionEventsMsg).Events {
			if ev.Type == contract.EventTurnEnded {
				heldOnce()
				<-hold
			}
		}
		return nil, nil
	})
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	agentEnded(t, h, p)
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatalf("no turn.ended; sent: %s", h.summary())
	}
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeModeChange, When: "turn_end"})
	openHold()
	h.waitFor("the new agent", func([]contract.Message) bool { return h.spawns() == 2 })
	h.advance(2*time.Second, 500*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	if rel := h.releases(sidA); len(rel) != 0 {
		t.Fatalf("released before the replacement's decision: %+v", rel[0].Continuation)
	}
	openGate() // the new agent answers initialize, then resumes
	h.waitFor("the new agent resumed", func([]contract.Message) bool { return l.count("session/resume") == 1 })
	h.advanceUntil("lease.release", 500*time.Millisecond, 30*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	c := h.releases(sidA)[0].Continuation
	if c.Needed || c.Reason != contract.ContinuationModeChange || c.TurnState != contract.TurnIdle {
		t.Fatalf("lease.release continuation %+v, want needed false, mode_change, idle", c)
	}
}

// A built-in continuation whose transcript shows its end when its agent exits ended by itself: it
// ends end_turn and is not continued; the session goes idle and the next prompt starts an agent.
func TestBuiltInContinuationThatEndedBeforeItsAgentExitedIsNotContinued(t *testing.T) {
	h := newHarness(t)
	l := laterAgents(h, nil)
	h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn}))
	h.waitFor("resume", func([]contract.Message) bool {
		s := h.e.session(sidA)
		if s == nil || l.count("session/resume") != 1 {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.detect != nil
	})
	l.agent().update(sidA, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "continuing"}})
	h.waitEvent(sidA, contract.EventTurnStarted, nil)
	ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	settle()                                   // watchBuiltIn took the agent
	h.adapter.setTurn(sidA, contract.TurnIdle) // the transcript shows the turn's end
	h.proc(0).Exit(errors.New("crashed"))
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.TurnID != ts.TurnID || te.StopReason != contract.TurnEndEndTurn || te.Error != nil {
		t.Fatalf("turn.ended %+v (error %+v), want end_turn for %s", te, te.Error, ts.TurnID)
	}
	h.waitState(sidA, contract.HolderIdle)
	h.advance(2*h.e.d.Timing.ContinuationDetect, 500*time.Millisecond)
	settle()
	if n, prompted := len(h.eventsOf(sidA, contract.EventTurnEnded)), h.adapter.promptedFor(); n != 1 || len(prompted) != 0 || h.spawns() != 1 || len(h.releases(sidA)) != 0 {
		t.Fatalf("%d turn.ended, continuation prompts %v, %d spawns, %d releases; sent: %s", n, prompted, h.spawns(), len(h.releases(sidA)), h.summary())
	}
	h.mustPrompt(sidA, 3, "prm_1", "x")
	h.waitFor("the next turn", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == 2 })
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndEndTurn || h.spawns() != 2 {
		t.Fatalf("next turn.ended %+v, %d spawns", te, h.spawns())
	}
}

// The continuation a new agent starts by itself after a cancelled turn gets turn.started before
// its session/cancel goes out: while that write is stuck (the agent stopped reading), a handoff
// cuts a turn the router knows, and hands nothing on: the owner stopped the reply.
func TestTheNewAgentsContinuationStartsBeforeItsCancel(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Timing.AgentExitWait = 30 * time.Second })
	var mu sync.Mutex
	var second *scripted
	h.script = func(p *fakes.Process) { // spawn holds h.mu
		if len(h.procs) == 1 {
			// The first turn runs until session/cancel, which the agent reads, then it crashes.
			serveScripted(p, func(s *scripted, m rpcIn) {
				if m.Method == "session/cancel" {
					p.Exit(errors.New("crashed"))
					return
				}
				basic(func(*scripted, rpcIn) {})(s, m)
			})
			return
		}
		// The next one answers initialize and session/resume, then reads nothing more.
		s := &scripted{p: p}
		mu.Lock()
		second = s
		mu.Unlock()
		t.Cleanup(func() { p.Exit(nil) }) // ends the write that got stuck before the harness stops
		go func() {
			r := bufio.NewReader(p.AgentIn())
			for {
				line, err := r.ReadBytes('\n')
				if err != nil {
					p.Exit(nil)
					return
				}
				var m rpcIn
				if json.Unmarshal(line, &m) != nil {
					continue
				}
				switch m.Method {
				case "initialize":
					s.reply(m.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}})
				case "session/resume":
					s.reply(m.ID, resumed("default"))
					return
				}
			}
		}()
	}
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "x")
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	s := h.e.session(sidA)
	h.advanceUntil("the new agent resumed", 500*time.Millisecond, 60*time.Second, func() bool {
		mu.Lock()
		a := second
		mu.Unlock()
		s.mu.Lock()
		defer s.mu.Unlock()
		return a != nil && s.detect != nil
	})
	mu.Lock()
	a := second
	mu.Unlock()
	a.update(sidA, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "continuing"}})
	deadline := time.Now().Add(5 * time.Second)
	for {
		evs := h.eventsOf(sidA, contract.EventTurnStarted)
		if ts := decode[*contract.TurnStartedData](t, evs[len(evs)-1]); ts.Source == "continuation" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no turn.started for the continuation while its session/cancel is stuck; sent: %s", h.summary())
		}
		time.Sleep(10 * time.Millisecond)
	}
	ms := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &ms})
	h.advanceUntil("lease.release", 500*time.Millisecond, 60*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	if c := h.releases(sidA)[0].Continuation; c.Needed || c.TurnID != nil {
		t.Fatalf("lease.release continuation %+v: the owner stopped that reply (agents.md §2.3)", c)
	}
}

// An adapter that continues the cancelled turn on every resume and crashes on every session/cancel
// is replaced maxCrashRestarts times in a row, no more: the session then goes idle with no agent,
// and a handoff passes {needed: false}, as the owner cancelled (agents.md §2.3).
func TestReplacementsStopAfterMaxCrashRestarts(t *testing.T) {
	h, p := stuckHarness(t, false)
	var mu sync.Mutex
	var resumed []*scripted
	endTurn := basic(func(s *scripted, m rpcIn) { s.reply(m.ID, map[string]any{"stopReason": "end_turn"}) })
	h.mu.Lock()
	h.script = func(np *fakes.Process) { // spawn holds h.mu
		serveScripted(np, func(s *scripted, m rpcIn) {
			if m.Method == "session/cancel" {
				np.Exit(errors.New("crashed"))
				return
			}
			endTurn(s, m)
			if m.Method == "session/resume" {
				mu.Lock()
				resumed = append(resumed, s)
				mu.Unlock()
			}
		})
	}
	h.mu.Unlock()
	h.mustAck(&contract.SessionCancelMsg{SessionID: sidA, Epoch: 2, Reason: "owner"})
	agentEnded(t, h, p)
	s := h.e.session(sidA)
	for i := 0; i < maxCrashRestarts; i++ {
		h.waitFor("a new agent resumed", func([]contract.Message) bool {
			mu.Lock()
			n := len(resumed)
			mu.Unlock()
			s.mu.Lock()
			defer s.mu.Unlock()
			return n == i+1 && s.detect != nil
		})
		mu.Lock()
		a := resumed[i]
		mu.Unlock()
		a.update(sidA, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "continuing"}})
		h.advanceUntil("the continuation ended", 500*time.Millisecond, 30*time.Minute, func() bool {
			return len(h.eventsOf(sidA, contract.EventTurnEnded)) == i+2
		})
	}
	h.advanceUntil("idle", 500*time.Millisecond, 60*time.Second, func() bool {
		st := h.states(sidA)
		return len(st) > 0 && st[len(st)-1].State == contract.HolderIdle
	})
	h.advance(2*h.e.d.Timing.ContinuationDetect, 500*time.Millisecond)
	settle()
	if n, prompted := h.spawns(), h.adapter.promptedFor(); n != maxCrashRestarts+1 || len(prompted) != 0 || len(h.releases(sidA)) != 0 {
		t.Fatalf("%d spawns, continuation prompts %v, %d releases; sent: %s", n, prompted, len(h.releases(sidA)), h.summary())
	}
	for _, ev := range h.eventsOf(sidA, contract.EventTurnEnded) {
		if te := decode[*contract.TurnEndedData](t, ev); te.StopReason != contract.TurnEndCancelled || te.Error != nil {
			t.Fatalf("turn.ended %+v (error %+v), want cancelled", te, te.Error)
		}
	}
	s.mu.Lock()
	ap := s.agent
	s.mu.Unlock()
	if ap != nil {
		t.Fatal("an agent is left")
	}
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeModeChange, When: "turn_end"})
	h.advanceUntil("lease.release", 500*time.Millisecond, 30*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	c := h.releases(sidA)[0].Continuation
	if c.Needed || c.Reason != contract.ContinuationModeChange || c.TurnState != contract.TurnIdle {
		t.Fatalf("lease.release continuation %+v, want needed false, mode_change, idle", c)
	}
}
