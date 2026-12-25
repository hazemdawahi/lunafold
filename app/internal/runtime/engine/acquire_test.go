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
)

// A1–A5: the grant is acked before the sync; materialize, machine prep and resume follow in order.
func TestGrantAcksBeforeSyncThenAcquiresInOrder(t *testing.T) {
	var h *harness
	var orderOK atomic.Bool
	h = newHarness(t, func(d *Deps) {
		d.Prepare = func(context.Context) error {
			orderOK.Store(len(h.agentCalls("PrepareSession")) == 1 && h.spawns() == 0)
			return nil
		}
	})
	from := contract.ResumeFrom{AgentSeq: 5, SpaceSeqs: map[string]int64{spaceID: 7}}
	h.syncer.SetApplied(spaceID, 3)
	h.grant(sidA, 4, withFrom(from))
	settle()
	if n := len(h.agentCalls("PrepareSession")); n != 0 || h.spawns() != 0 {
		t.Fatalf("acquired before the sync reached resumeFrom (prepare %d, spawns %d)", n, h.spawns())
	}
	if l, ok := h.leases.Lease(sidA); !ok || l.Epoch != 4 || l.Status != contract.LeaseActive {
		t.Fatalf("lease after the grant ack: %+v %v", l, ok)
	}
	h.agent.OnHead(contract.AgentNamespace("claude"), 5)
	h.advance(2*time.Second, 500*time.Millisecond)
	if h.spawns() != 0 {
		t.Fatal("started before the space reached its seq")
	}
	h.syncer.SetApplied(spaceID, 7)
	h.advanceUntil("session.state", 500*time.Millisecond, 10*time.Second, func() bool { return len(h.states(sidA)) > 0 })
	h.waitState(sidA, contract.HolderIdle)
	prep := h.agentCalls("PrepareSession")
	if len(prep) != 1 || prep[0].SessionID != sidA || prep[0].Epoch != 4 || prep[0].From.AgentSeq != 5 || prep[0].LastHolder {
		t.Fatalf("PrepareSession calls: %+v", prep)
	}
	if !orderOK.Load() {
		t.Fatal("A4 did not run between A3 and A5")
	}
	if got := h.acpAgent(0).Received(); !slices.Equal(got[:2], []string{"initialize", "session/resume"}) {
		t.Fatalf("ACP requests: %v", got)
	}
	opts := h.adapter.Spawned[0]
	if opts.Cwd != h.cwd() || !slices.Contains(opts.ExtraEnv, "CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1") {
		t.Fatalf("spawn options: %+v", opts)
	}
	st := h.states(sidA)[0]
	if st.Epoch != 4 || st.Snapshot == nil || st.TurnID != nil {
		t.Fatalf("first session.state: %+v", st)
	}
	if len(h.eventsOf(sidA, contract.EventTurnStarted)) != 0 {
		t.Fatal("a turn started without a continuation")
	}
}

// A2: sync_timeout after handoffSyncStallMs without progress; progress restarts the window.
func TestAcquireSyncStallReleasesWithGrantedContinuation(t *testing.T) {
	h := newHarness(t)
	cont := contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn}
	from := contract.ResumeFrom{SpaceSeqs: map[string]int64{spaceID: 9}}
	h.syncer.SetApplied(spaceID, 2)
	h.grant(sidA, 2, withFrom(from), withContinuation(cont))
	h.advance(40*time.Second, time.Second)
	h.syncer.SetApplied(spaceID, 5)
	h.advance(55*time.Second, time.Second)
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released although the sync made progress within the stall window")
	}
	h.advanceUntil("release", time.Second, 10*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	rel := h.releases(sidA)[0]
	if !rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationSleep || rel.ResumeFrom.SpaceSeqs[spaceID] != 9 {
		t.Fatalf("release did not carry the grant: %+v", rel)
	}
	errEv := lastOf[*contract.SessionErrorData](t, h, sidA, contract.EventSessionError)
	if errEv.Error.Code != contract.CodeSyncTimeout {
		t.Fatalf("session.error %+v", errEv.Error)
	}
	if h.spawns() != 0 {
		t.Fatal("agent started after a failed sync")
	}
	h.waitGone(sidA)
	if _, ok := h.leases.Held(sidA); ok {
		t.Fatal("lease still held after the release")
	}
}

// A5: -32002 pulls again, re-materializes and retries after resumeRetryDelayMs.
func TestResumeRetriesNotFound(t *testing.T) {
	h := newHarness(t)
	h.mustAck(h.grantMsg(sidA, 1))
	h.waitFor("first resume", func([]contract.Message) bool {
		return h.spawns() == 1 && h.received(0, "session/resume") == 1 && len(h.agentCalls("PrepareSession")) == 2
	})
	if len(h.agentCalls("Apply")) == 0 {
		t.Fatal("no pull before the retry")
	}
	h.acpAgent(0).AddSession(sidA, h.cwd())
	h.advanceUntil("resumed", 500*time.Millisecond, 5*time.Second, func() bool { return len(h.states(sidA)) > 0 })
	if n := h.received(0, "session/resume"); n != 2 {
		t.Fatalf("session/resume sent %d times", n)
	}
	if h.spawns() != 1 {
		t.Fatalf("agent spawned %d times", h.spawns())
	}
}

func TestResumeGivesUpAfterRetryCount(t *testing.T) {
	h := newHarness(t)
	h.mustAck(h.grantMsg(sidA, 1))
	h.advanceUntil("release", time.Second, 30*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	if n := h.received(0, "session/resume"); n != 1+contract.ResumeRetryCount {
		t.Fatalf("session/resume sent %d times", n)
	}
	errEv := lastOf[*contract.SessionErrorData](t, h, sidA, contract.EventSessionError)
	if errEv.Error.Code != contract.CodeSessionNotFound {
		t.Fatalf("session.error %+v", errEv.Error)
	}
	rel := h.releases(sidA)[0]
	if rel.Continuation.Needed || rel.Continuation.TurnState != contract.TurnIdle {
		t.Fatalf("release continuation %+v", rel.Continuation)
	}
	select {
	case <-waitDone(h.proc(0)):
	case <-time.After(waitMax):
		t.Fatal("agent not stopped after the failed resume")
	}
}

// A6: no built-in continuation within continuationDetectMs → the Lunafold continuation prompt.
func TestContinuationPromptAfterDetectWindow(t *testing.T) {
	h := newHarness(t)
	cut := t0.UnixMilli()
	from := "dev_01machine"
	h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationBringBack, TurnState: contract.TurnMidTurn, CutAt: &cut, FromDeviceID: &from}))
	h.waitFor("resume", func([]contract.Message) bool { return h.spawns() == 1 && h.received(0, "session/resume") == 1 })
	settle()
	h.clk.Advance(4 * time.Second)
	settle()
	if len(h.eventsOf(sidA, contract.EventTurnStarted)) != 0 {
		t.Fatal("continuation sent before continuationDetectMs")
	}
	h.advanceUntil("turn.started", 250*time.Millisecond, 3*time.Second, func() bool { return len(h.eventsOf(sidA, contract.EventTurnStarted)) > 0 })
	ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	if ts.Source != "continuation" || len(ts.Prompt) != 1 || promptText(ts.Prompt) != "Continue." || ts.PromptID != nil {
		t.Fatalf("turn.started %+v", ts)
	}
	if got := h.adapter.promptedFor(); !slices.Equal(got, []string{sidA}) {
		t.Fatalf("ContinuationPrompt session ids %v", got)
	}
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if h.received(0, "session/prompt") != 1 {
		t.Fatal("continuation prompt not sent over ACP")
	}
	h.waitFor("first session.state", func([]contract.Message) bool { return len(h.states(sidA)) > 0 })
	// modes.md §5.2 item 5: the first session.state consumes the continuation once turn.started is
	// out; it says running, or idle when the (instant) continuation turn already ended.
	started, ended, first := -1, -1, -1
	var firstState contract.HolderState
	for i, m := range h.r.Sent() {
		switch m := m.(type) {
		case *contract.SessionEventsMsg:
			for _, ev := range m.Events {
				switch ev.Type {
				case contract.EventTurnStarted:
					started = i
				case contract.EventTurnEnded:
					ended = i
				}
			}
		case *contract.SessionStateMsg:
			if first < 0 {
				first, firstState = i, m.State
			}
		}
	}
	endedFirst := firstState == contract.HolderIdle && ended >= 0 && ended < first
	if started < 0 || first < started || (firstState != contract.HolderRunning && !endedFirst) {
		t.Fatalf("first session.state %s at %d (turn.started %d, turn.ended %d)", firstState, first, started, ended)
	}
	h.waitState(sidA, contract.HolderIdle)
}

// What an agent tells of itself right after its start, its commands or its title, is no sign that the session rests: a cut
// reply is about to go on. The first session.state ends that wait at the router, which would send the next prompt of the queue
// in its place (modes.md §5.2 item 5), and a session that he picks away now would forget the reply.
func TestTheAgentsCommandsComeBeforeACutReplyGoesOn(t *testing.T) {
	cut := contract.Continuation{Needed: true, Reason: contract.ContinuationOwner, TurnState: contract.TurnMidTurn, PendingPaths: []string{"a.txt"}}
	start := func(t *testing.T) *harness {
		h := newHarness(t)
		h.grant(sidA, 3, withContinuation(cut))
		h.waitFor("resume", func([]contract.Message) bool { return h.spawns() == 1 && h.received(0, "session/resume") == 1 })
		settle()
		line := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + sidA + `","update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"deploy","description":"Deploys"}]}}}` + "\n"
		if _, err := h.proc(0).AgentOut().Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
		settle()
		if st := h.states(sidA); len(st) != 0 {
			t.Errorf("the session says %s before the reply goes on", st[0].State)
		}
		return h
	}
	t.Run("it goes on", func(t *testing.T) {
		h := start(t)
		h.advanceUntil("turn.started", 250*time.Millisecond, 6*time.Second, func() bool { return len(h.eventsOf(sidA, contract.EventTurnStarted)) > 0 })
		h.waitState(sidA, contract.HolderIdle)
		if cmds, ok := h.states(sidA)[0].Snapshot.AvailableCommands.Get(); !ok || len(cmds) != 1 {
			t.Fatalf("the first state has the commands %v", cmds)
		}
	})
	t.Run("he picks another device", func(t *testing.T) {
		h := start(t)
		deadline := int64(30000)
		h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
		if c := h.waitRelease(sidA).Continuation; !c.Needed || c.TurnState != contract.TurnMidTurn || !slices.Equal(c.PendingPaths, cut.PendingPaths) {
			t.Fatalf("the release says %+v", c)
		}
	})
}

// A6: an agent that continues by itself within continuationDetectMs gets no prompt.
func TestBuiltInContinuationDetected(t *testing.T) {
	h := newHarness(t)
	h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn}))
	h.waitFor("resume", func([]contract.Message) bool { return h.spawns() == 1 && h.received(0, "session/resume") == 1 })
	settle()
	h.clk.Advance(time.Second)
	line := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + sidA + `","update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"continuing"}}}}` + "\n"
	if _, err := h.proc(0).AgentOut().Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	h.waitEvent(sidA, contract.EventTurnStarted, nil)
	ts := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	if ts.Source != "continuation" || ts.Prompt != nil {
		t.Fatalf("turn.started %+v", ts)
	}
	h.adapter.setTurn(sidA, contract.TurnIdle)
	h.advanceUntil("turn.ended", 500*time.Millisecond, 10*time.Second, func() bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) > 0 })
	te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded)
	if te.TurnID != ts.TurnID || te.StopReason != contract.TurnEndEndTurn {
		t.Fatalf("turn.ended %+v", te)
	}
	if h.received(0, "session/prompt") != 0 {
		t.Fatal("a prompt was sent although the agent continued by itself")
	}
}

// An agent that goes on by itself can ask at once: the cut reply waited for a permission when he picked this device. The
// question can come before the router answered turn.started, and the session still waits for him then.
func TestAReplyThatGoesOnWithAQuestion(t *testing.T) {
	h := newHarness(t)
	h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationOwner, TurnState: contract.TurnAwaitingPermission}))
	h.waitFor("resume", func([]contract.Message) bool { return h.spawns() == 1 && h.received(0, "session/resume") == 1 })
	settle()
	sent, answer := make(chan struct{}), make(chan struct{})
	h.on(contract.TypeSessionEvents, func(m contract.Message) (any, error) {
		if m.(*contract.SessionEventsMsg).Events[0].Type == contract.EventTurnStarted {
			close(sent)
			<-answer
		}
		return nil, nil
	})
	call := `{"toolCallId":"tc_1","title":"rm -rf build","kind":"execute"}`
	for _, line := range []string{
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + sidA + `","update":{"sessionUpdate":"tool_call",` + call[1:] + `}}`,
		`{"jsonrpc":"2.0","id":900,"method":"session/request_permission","params":{"sessionId":"` + sidA + `","toolCall":` + call + `,"options":[{"optionId":"allow-once","name":"Yes","kind":"allow_once"}]}}`,
	} {
		if _, err := h.proc(0).AgentOut().Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	<-sent
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	close(answer)
	h.waitFor("a state with the reply", func([]contract.Message) bool {
		st := h.states(sidA)
		return len(st) > 0 && st[len(st)-1].TurnID != nil
	})
	settle()
	if st := h.states(sidA); st[len(st)-1].State != contract.HolderAwaitingPermission {
		t.Fatalf("the session says %s while the question is open", st[len(st)-1].State)
	}
}

// handoff.md §11 rule 1: turnState unknown → the transcript tail decides; an ended turn needs no
// continuation, a cut one gets the continuation prompt.
func TestUnknownTurnStateDecidedFromTranscript(t *testing.T) {
	unknown := contract.Continuation{Needed: true, Reason: contract.ContinuationOwner, TurnState: contract.TurnUnknown}
	h := newHarness(t)
	h.adapter.setTurn(sidA, contract.TurnIdle)
	h.grant(sidA, 3, withContinuation(unknown))
	h.waitState(sidA, contract.HolderIdle)
	h.advance(10*time.Second, 500*time.Millisecond)
	if n := len(h.eventsOf(sidA, contract.EventTurnStarted)); n != 0 || h.received(0, "session/prompt") != 0 {
		t.Fatalf("continuation ran for an ended turn (%d turns)", n)
	}
	if st := h.states(sidA); st[0].State != contract.HolderIdle {
		t.Fatalf("first session.state %s", st[0].State)
	}

	h2 := newHarness(t)
	h2.adapter.setTurn(sidA, contract.TurnMidTurn)
	h2.grant(sidA, 3, withContinuation(unknown))
	h2.waitFor("resume", func([]contract.Message) bool { return h2.spawns() == 1 && h2.received(0, "session/resume") == 1 })
	h2.advanceUntil("continuation", 250*time.Millisecond, 10*time.Second, func() bool { return len(h2.eventsOf(sidA, contract.EventTurnStarted)) > 0 })
	if ts := lastOf[*contract.TurnStartedData](t, h2, sidA, contract.EventTurnStarted); ts.Source != "continuation" {
		t.Fatalf("turn.started %+v", ts)
	}
}

// modes.md §5.4: a late grant ack is answered with a connection-level error stale_epoch; the
// device drops that grant (no release: the router holds no lease for it) and takes a new one.
func TestStaleGrantErrorDropsTheGrant(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	stale := func(sid string, cur any, holder any) *contract.Error {
		return contract.NewError(contract.CodeStaleEpoch, "the session lease moved on").WithDetails(map[string]any{"sessionId": sid, "currentEpoch": cur, "holderDeviceId": holder})
	}
	// No effect: other codes, malformed details, an older epoch, the router holding this lease here.
	h.e.OnConnError(contract.NewError(contract.CodeRateLimited, "slow down"))
	h.e.OnConnError(stale(sidA, "two", nil))
	h.e.OnConnError(stale("", float64(2), nil))
	h.e.OnConnError(stale(sidA, float64(1), nil))
	h.e.OnConnError(stale(sidA, float64(2), devID))
	h.e.OnConnError(stale(sidB, float64(9), nil))
	h.e.OnConnError(nil)
	settle()
	if ep, ok := h.leases.Held(sidA); !ok || ep != 2 || h.e.session(sidA) == nil {
		t.Fatalf("lease dropped without a stale grant (held %v epoch %d)", ok, ep)
	}
	// The router cleared the lease (holder null, epoch kept): the grant is dropped.
	h.e.OnConnError(stale(sidA, float64(2), nil))
	h.waitGone(sidA)
	if _, ok := h.leases.Lease(sidA); ok {
		t.Fatal("stale grant still recorded")
	}
	select {
	case <-waitDone(h.proc(0)):
	case <-time.After(waitMax):
		t.Fatal("agent of the dropped grant still running")
	}
	if len(h.releases(sidA)) != 0 {
		t.Fatal("a dropped grant was released")
	}
	// The router grants again with a new epoch: the device takes it.
	h.grant(sidA, 3)
	h.waitFor("session.state of epoch 3", func([]contract.Message) bool {
		st := h.states(sidA)
		return len(st) > 0 && st[len(st)-1].Epoch == 3 && st[len(st)-1].State == contract.HolderIdle
	})
	// A newer epoch granted elsewhere drops the local one too.
	h.e.OnConnError(stale(sidA, float64(4), "dev_01machine"))
	h.waitGone(sidA)
}

// modes.md §3.2: session.error carries an ErrorReason; another code becomes internal with the
// original in details.cause.
func TestSessionErrorCodeIsAnErrorReason(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Prepare = func(context.Context) error { return contract.NewError(contract.CodeConflict, "volume busy") }
	})
	h.mustAck(h.grantMsg(sidA, 2))
	h.waitRelease(sidA)
	b := lastOf[*contract.SessionErrorData](t, h, sidA, contract.EventSessionError).Error
	if b.Code != contract.CodeInternal || b.Details["cause"] != "conflict" || b.Message != "volume busy" {
		t.Fatalf("session.error %+v", b)
	}
}

// prepFail is the fake agent state sync with a PrepareSession error.
type prepFail struct {
	*fakes.AgentState
	err error
}

func (p prepFail) PrepareSession(ctx context.Context, sid string, epoch int64, from contract.ResumeFrom, last bool) error {
	_ = p.AgentState.PrepareSession(ctx, sid, epoch, from, last)
	return p.err
}

// CR-5 (agents.md §4.4): an unwrapped terminal has the session open (A2's PrepareSession says
// open_in_terminal): release with the granted continuation, no session.error, no agent; the
// router pauses the session (open_in_stale_terminal).
func TestOpenInUnwrappedTerminalReleasesWithoutError(t *testing.T) {
	open := contract.NewError(contract.CodeOpenInTerminal, "session open in a local process").WithDetails(
		map[string]any{"sessionId": sidA, "pids": []int{4242}, "pausedReason": string(contract.PausedOpenInStaleTerminal)})
	h := newHarness(t, func(d *Deps) { d.Agent = prepFail{AgentState: d.Agent.(*fakes.AgentState), err: open} })
	cont := contract.Continuation{Needed: true, Reason: contract.ContinuationBringBack, TurnState: contract.TurnMidTurn}
	from := contract.ResumeFrom{AgentSeq: 0, SpaceSeqs: map[string]int64{}}
	h.grant(sidA, 3, withContinuation(cont), withFrom(from))
	rel := h.waitRelease(sidA)
	if rel.Epoch != 3 || !rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationBringBack || rel.Continuation.TurnState != contract.TurnMidTurn {
		t.Fatalf("release %+v", rel)
	}
	settle()
	if n := len(h.eventsOf(sidA, contract.EventSessionError)); n != 0 || h.spawns() != 0 {
		t.Fatalf("session.error events %d, agents %d", n, h.spawns())
	}
}

// A grant for a space this device does not have is reported and released with the grant.
func TestGrantForUnknownSpaceIsReleased(t *testing.T) {
	h := newHarness(t)
	h.mustAck(h.grantMsg(sidA, 2, func(m *contract.LeaseGrantedMsg) { m.Session.SpaceID = "spc_other" }))
	rel := h.waitRelease(sidA)
	if rel.Epoch != 2 || rel.Continuation.Needed {
		t.Fatalf("release %+v", rel)
	}
	if lastOf[*contract.SessionErrorData](t, h, sidA, contract.EventSessionError).Error.Code != contract.CodeSessionNotFound {
		t.Fatal("no session.error")
	}
}

// resumeAs is how a scripted agent of resumeAgents resumes: in mode, and failing every session/set_mode with refuse.
type resumeAs struct {
	mode   string
	refuse bool
}

// resumeAgents makes the agents h spawns from now on scripted ones: the n-th (from 0) resumes as scripts[n], the last
// script serving the agents after it, and answers prompts with end_turn. calls lists their requests in order as
// "<n>:<method>", a set_mode with its mode: "0:session/set_mode default".
func resumeAgents(h *harness, scripts ...resumeAs) (calls func() []string) {
	var mu sync.Mutex
	var list []string
	procs := 0
	h.mu.Lock()
	defer h.mu.Unlock()
	h.script = func(p *fakes.Process) { // spawn holds h.mu
		n := procs
		procs++
		sc := scripts[min(n, len(scripts)-1)]
		serveScripted(p, func(s *scripted, m rpcIn) {
			call := fmt.Sprintf("%d:%s", n, m.Method)
			if m.Method == "session/set_mode" {
				var prm struct {
					ModeID string `json:"modeId"`
				}
				_ = json.Unmarshal(m.Params, &prm)
				call += " " + prm.ModeID
			}
			mu.Lock()
			list = append(list, call)
			mu.Unlock()
			switch {
			case m.Method == "session/resume":
				s.reply(m.ID, resumed(sc.mode))
			case m.Method == "session/set_mode" && sc.refuse:
				s.fail(m.ID, -32603, "Internal error")
			default:
				basic(func(s *scripted, m rpcIn) { s.reply(m.ID, map[string]any{"stopReason": "end_turn"}) })(s, m)
			}
		})
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(list)
	}
}

// D-343 (from design rule D-486, 5.3 point 3): an agent that resumes a session in a mode this device does not take
// from the web (the adapter takes the mode of the transcript, so a chat last used in Auto or Bypass permissions in a
// terminal comes back in it) is put into the default mode before any prompt runs, on a laptop and on a machine. The
// device records that mode, and its first session.state says it.
//
// On a machine a chat whose last prompt ran in Auto or Bypass permissions goes on in Accept edits: a closed lid then does
// not stop it at its first edit, and an edit needed no question before either. The adapter names Auto also for a session
// whose mode it cannot tell, so the transcript's own mode decides.
func TestResumeInAModeOffTheListIsSetBackBeforeAnyPrompt(t *testing.T) {
	for _, tc := range []struct {
		role                       contract.DeviceKind
		reported, transcript, want string
	}{
		{contract.DeviceLaptop, "auto", "auto", contract.DefaultSessionMode},
		{contract.DeviceLaptop, "bypassPermissions", "bypassPermissions", contract.DefaultSessionMode},
		{contract.DeviceMachine, "auto", "auto", contract.AcceptEditsMode},
		{contract.DeviceMachine, "auto", "bypassPermissions", contract.AcceptEditsMode},
		{contract.DeviceMachine, "auto", "plan", contract.DefaultSessionMode},
		{contract.DeviceMachine, "auto", "", contract.DefaultSessionMode},
	} {
		t.Run(string(tc.role)+"/"+tc.reported+"/"+tc.transcript, func(t *testing.T) {
			h := newHarness(t, func(d *Deps) { d.Role = tc.role })
			h.adapter.SetMode(sidA, tc.transcript)
			calls := resumeAgents(h, resumeAs{mode: tc.reported})
			h.ready(sidA, 2)
			h.mustPrompt(sidA, 2, "prm_1", "go on")
			h.waitEvent(sidA, contract.EventTurnEnded, nil)
			want := []string{"0:initialize", "0:session/resume", "0:session/set_mode " + tc.want, "0:session/prompt"}
			if got := calls(); !slices.Equal(got, want) {
				t.Fatalf("the agent was asked %v, want %v", got, want)
			}
			if evs := h.modeEvents(sidA); len(evs) != 1 || evs[0][1] != tc.want || !strings.HasPrefix(evs[0][0], "mode:") {
				t.Fatalf("mode events %v, want %s once", evs, tc.want)
			}
			if st := h.states(sidA); snapshotMode(st[0]) != tc.want {
				t.Fatalf("first session.state %+v", st[0].Snapshot)
			}
		})
	}
}

// A transcript does not hold a mode picked after its last prompt, such as Accept edits at the end of a plan: a device that
// ran the session last goes on in the mode the router knows. Another device does not: Accept edits picked on a server
// must not reach a laptop without the passkey it needs there.
func TestResumeGoesOnInTheSessionsLastMode(t *testing.T) {
	for _, tc := range []struct {
		last  bool
		known string
		want  string
	}{{true, "acceptEdits", "acceptEdits"}, {true, "auto", "default"}, {true, "", "default"}, {false, "acceptEdits", "default"}} {
		h := newHarness(t)
		s := h.e.newSession(h.e.first(), sidA, 2, spaceID, "", h.root)
		s.lastHolder, s.grantMode = tc.last, tc.known
		if got := s.fallbackMode(context.Background()); got != tc.want {
			t.Errorf("%+v: %s", tc, got)
		}
	}
}

// D-347: every agent that Lunafold starts gets the adapter's `_meta`, which turns Auto and Bypass permissions off inside
// it, with session/new and with session/resume, before a cut reply can go on by itself.
func TestEveryAgentStartsWithTheAdaptersMeta(t *testing.T) {
	h := newHarness(t)
	var mu sync.Mutex
	metas := map[string]string{}
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(s *scripted, m rpcIn) {
			var prm struct {
				Meta json.RawMessage `json:"_meta"`
			}
			_ = json.Unmarshal(m.Params, &prm)
			mu.Lock()
			metas[m.Method] += string(prm.Meta)
			mu.Unlock()
			basic(func(s *scripted, m rpcIn) { s.reply(m.ID, map[string]any{"stopReason": "end_turn"}) })(s, m)
		})
	}
	h.ready(sidA, 2)
	h.mustAck(h.createMsg("req_1", "", "hello"))
	h.waitEvent(sidB, contract.EventTurnEnded, nil)
	mu.Lock()
	defer mu.Unlock()
	want := string(h.adapter.SessionMeta(""))
	if metas["session/new"] != want || metas["session/resume"] != want || metas["session/prompt"] != "" {
		t.Fatalf("_meta %v", metas)
	}
}

// D-343: an agent that resumes in a mode this device takes, with no mode picked under this lease, keeps it: no
// session/set_mode, no record.
func TestResumeInAListedModeKeepsIt(t *testing.T) {
	h := newHarness(t)
	calls := resumeAgents(h, resumeAs{mode: "acceptEdits"})
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "go on")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if got, want := calls(), []string{"0:initialize", "0:session/resume", "0:session/prompt"}; !slices.Equal(got, want) {
		t.Fatalf("the agent was asked %v, want %v", got, want)
	}
	if evs := h.modeEvents(sidA); len(evs) != 0 {
		t.Fatalf("mode events %v", evs)
	}
	if st := h.states(sidA); snapshotMode(st[0]) != "acceptEdits" {
		t.Fatalf("first session.state %+v", st[0].Snapshot)
	}
}

// D-343: when the mode cannot be set, the start fails with resume_failed and the prompt never reaches the agent: here
// the agent of an idle session ended, and the one a prompt starts resumes in Auto and refuses session/set_mode. The
// session stops with session.error and its lease goes back.
func TestResumeWhoseModeCannotBeSetFailsBeforeThePrompt(t *testing.T) {
	h := newHarness(t)
	calls := resumeAgents(h, resumeAs{mode: "default"}, resumeAs{mode: "auto", refuse: true})
	h.ready(sidA, 2)
	h.endAgent(sidA, 0)
	d, err := h.prompt(sidA, 2, "prm_1", "go on")
	if err != nil {
		t.Fatal(err)
	}
	if err := answerOf(t, d); !contract.IsCode(err, contract.CodeResumeFailed) {
		t.Fatalf("session.prompt answered %v, want resume_failed", err)
	}
	h.waitEvent(sidA, contract.EventSessionError, func(d contract.EventData) bool {
		return d.(*contract.SessionErrorData).Error.Code == contract.CodeResumeFailed
	})
	h.waitRelease(sidA)
	if got, want := calls(), []string{"0:initialize", "0:session/resume", "1:initialize", "1:session/resume", "1:session/set_mode default"}; !slices.Equal(got[:min(len(got), len(want))], want) || slices.Contains(got, "1:session/prompt") {
		t.Fatalf("the agents were asked %v, want %v and no prompt", got, want)
	}
	if len(h.eventsOf(sidA, contract.EventTurnStarted)) != 0 {
		t.Fatal("a turn started")
	}
	select {
	case <-waitDone(h.proc(1)):
	case <-time.After(waitMax):
		t.Fatal("the agent whose mode could not be set still runs")
	}
}

// A repeated grant is acked without effect; an older one has none either, and is answered with an error,
// since this device does not have that lease (modes.md §5.4, D-404).
func TestDuplicateGrantIgnored(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 5)
	h.grant(sidA, 5)
	_, err := h.deliver(h.grantMsg(sidA, 4))
	if cur, ok := currentEpoch(err); !contract.IsCode(err, contract.CodeStaleEpoch) || !ok || cur != 5 {
		t.Fatalf("a grant of epoch 4 while 5 runs here was answered %v (epoch %d)", err, cur)
	}
	settle()
	if h.spawns() != 1 {
		t.Fatalf("spawned %d agents", h.spawns())
	}
	if ep, _ := h.leases.Held(sidA); ep != 5 {
		t.Fatalf("epoch %d", ep)
	}
}
