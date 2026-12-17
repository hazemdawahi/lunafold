package engine

import (
	"context"
	"slices"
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

// Repeated and older grants are acked without effect (stream.md §8.5).
func TestDuplicateGrantIgnored(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 5)
	h.grant(sidA, 5)
	h.grant(sidA, 4)
	settle()
	if h.spawns() != 1 {
		t.Fatalf("spawned %d agents", h.spawns())
	}
	if ep, _ := h.leases.Held(sidA); ep != 5 {
		t.Fatalf("epoch %d", ep)
	}
}
