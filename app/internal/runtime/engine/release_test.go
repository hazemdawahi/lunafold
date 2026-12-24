package engine

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
)

func (h *harness) touched(sid string) []string {
	s := h.e.session(sid)
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.touched...)
}

func (h *harness) running(sid string) bool {
	s := h.e.session(sid)
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn != nil
}

// R1–R6 for lease.revoke {when: now} during a turn.
func TestRevokeNowCutsTurnAndReleases(t *testing.T) {
	h := newHarness(t)
	h.agent.FlushResults[sidA] = contract.FlushResult{AgentSeq: 42}
	h.syncer.FlushSeqs[spaceID] = 17
	h.ready(sidA, 6)
	h.mustPrompt(sidA, 6, "prm_1", "fake:write a.txt hi\nfake:sleep 600000")
	h.waitFor("tool call", func([]contract.Message) bool { return len(h.touched(sidA)) == 1 })
	started := lastOf[*contract.TurnStartedData](t, h, sidA, contract.EventTurnStarted)
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 6, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &deadline})
	rel := h.waitRelease(sidA)
	c := rel.Continuation
	if rel.Epoch != 6 || !c.Needed || c.Reason != contract.ContinuationModeChange || c.TurnState != contract.TurnMidTurn ||
		c.TurnID == nil || *c.TurnID != started.TurnID || c.CutAt == nil || c.FromDeviceID == nil || *c.FromDeviceID != devID ||
		c.SpaceComplete != nil || len(c.PendingPaths) != 0 {
		t.Fatalf("continuation %+v", c)
	}
	if rel.ResumeFrom.AgentSeq != 42 || rel.ResumeFrom.SpaceSeqs[spaceID] != 17 {
		t.Fatalf("resumeFrom %+v", rel.ResumeFrom)
	}
	ended := h.eventsOf(sidA, contract.EventTurnEnded)
	if len(ended) != 1 || decode[*contract.TurnEndedData](t, ended[0]).StopReason != contract.TurnEndHandoff {
		t.Fatalf("turn.ended events: %s", h.summary())
	}
	endIdx := indexOf(h, func(m contract.Message) bool {
		ev, ok := m.(*contract.SessionEventsMsg)
		return ok && slices.ContainsFunc(ev.Events, func(e contract.CanonicalEventInput) bool { return e.Type == contract.EventTurnEnded })
	})
	relIdx := indexOf(h, func(m contract.Message) bool { _, ok := m.(*contract.LeaseReleaseMsg); return ok })
	if endIdx < 0 || endIdx > relIdx {
		t.Fatal("turn.ended {handoff} not sent before lease.release")
	}
	if h.received(0, "session/cancel") != 1 {
		t.Fatal("no session/cancel")
	}
	select {
	case <-waitDone(h.proc(0)):
	case <-time.After(waitMax):
		t.Fatal("agent still running after R3")
	}
	if fl := h.agentCalls("FlushSession"); len(fl) != 1 || fl[0].Epoch != 6 {
		t.Fatalf("FlushSession calls %+v", fl)
	}
	if flushed, _, _ := h.syncer.Recorded(); !slices.Contains(flushed, spaceID) {
		t.Fatal("space not flushed")
	}
	h.waitGone(sidA)
	if _, ok := h.leases.Held(sidA); ok {
		t.Fatal("lease still held")
	}
	if ep, ok := h.leases.LastHolder(sidA); !ok || ep != 6 {
		t.Fatalf("last holder %d %v", ep, ok)
	}
}

type slowSyncer struct{ *fakes.Syncer }

func (s slowSyncer) Flush(ctx context.Context, ns string, first ...string) (int64, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

// CR-40: within the sleep budget the space flush gets until budget−2 s, then R6 goes out with
// spaceComplete false and the cut turn's paths.
func TestSleepReleaseBudgetSplitPartialSpace(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Syncer = slowSyncer{d.Syncer.(*fakes.Syncer)} })
	h.syncer.SetApplied(spaceID, 11)
	h.agent.FlushResults[sidA] = contract.FlushResult{AgentSeq: 9}
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:write a.txt hi\nfake:sleep 600000")
	h.waitFor("tool call", func([]contract.Message) bool { return len(h.touched(sidA)) == 1 })
	start := h.clk.Now()
	slept := make(chan struct{})
	go func() {
		h.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second)
		close(slept)
	}()
	h.waitFor("presence.sleeping", func(ms []contract.Message) bool {
		return slices.ContainsFunc(ms, func(m contract.Message) bool {
			p, ok := m.(*contract.PresenceSleepingMsg)
			return ok && p.Reason == "system_sleep" && p.FlushBudgetMs == 20000
		})
	})
	h.waitFor("agent stopped", func([]contract.Message) bool {
		select {
		case <-waitDone(h.proc(0)):
			return true
		case <-time.After(time.Millisecond):
			return false
		}
	})
	settle()
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released before the space flush deadline")
	}
	// The release is due at budget-2s.
	h.advanceWithin("release", start, 500*time.Millisecond, 18*time.Second, 19*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	rel := h.releases(sidA)[0]
	c := rel.Continuation
	if !c.Needed || c.Reason != contract.ContinuationSleep || c.SpaceComplete == nil || *c.SpaceComplete ||
		!slices.Equal(c.PendingPaths, []string{"proj/a.txt"}) {
		t.Fatalf("continuation %+v", c)
	}
	if rel.ResumeFrom.SpaceSeqs[spaceID] != 11 || rel.ResumeFrom.AgentSeq != 9 {
		t.Fatalf("resumeFrom %+v", rel.ResumeFrom)
	}
	select {
	case <-slept:
	case <-time.After(waitMax):
		t.Fatal("Sleep did not return after the releases")
	}
	if h.e.Awake() {
		t.Fatal("still awake after will-sleep")
	}
}

// flushedState registers sidA as metadata until FlushSession uploaded its resume set, then as
// partial, as A2 does for a session too new for its first scan.
type flushedState struct {
	*fakes.AgentState
	flushed atomic.Bool
}

func (a *flushedState) FlushSession(ctx context.Context, sid string, epoch int64) (contract.FlushResult, error) {
	res, err := a.AgentState.FlushSession(ctx, sid, epoch)
	a.flushed.Store(true)
	return res, err
}

func (a *flushedState) Registrations(ctx context.Context) ([]contract.SessionRegistration, error) {
	if _, err := a.AgentState.Registrations(ctx); err != nil {
		return nil, err
	}
	st := contract.StateSyncMetadata
	if a.flushed.Load() {
		st = contract.StateSyncPartial
	}
	return []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj", Kind: contract.RunnerACP,
		StateSync: st}}, nil
}

// A sleeping laptop's release re-registers the session with the stateSync its flush reached, before
// lease.release: the router can then grant the machine once the owner picks it, instead of waiting
// for an upload the laptop, going offline, never answers (modes.md §4, found by the E2E demo loop).
// So does the release of a `lunafold claude` terminal's session.
func TestReleaseRegistersTheFlushedStateFirst(t *testing.T) {
	for _, kind := range []contract.RunnerKind{contract.RunnerACP, contract.RunnerTUI} {
		h := newHarness(t, func(d *Deps) { d.Agent = &flushedState{AgentState: d.Agent.(*fakes.AgentState)} })
		if kind == contract.RunnerTUI {
			h.leases.Grant(h.lease(sidA, 3, kind))
		} else {
			h.ready(sidA, 3)
			h.mustPrompt(sidA, 3, "prm_1", "fake:write a.txt hi\nfake:sleep 600000")
			h.waitFor("tool call", func([]contract.Message) bool { return len(h.touched(sidA)) == 1 })
		}
		go h.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second)
		h.waitRelease(sidA)
		reg := indexOf(h, func(m contract.Message) bool {
			r, ok := m.(*contract.SessionRegisterMsg)
			return ok && r.Session.SessionID == sidA && r.Session.StateSync == contract.StateSyncPartial
		})
		rel := indexOf(h, func(m contract.Message) bool { _, ok := m.(*contract.LeaseReleaseMsg); return ok })
		if reg < 0 || reg > rel {
			t.Fatalf("%s: no session.register {stateSync: partial} before lease.release: %s", kind, h.summary())
		}
	}
}

// R6 is resent until acked.
func TestReleaseResentUntilAcked(t *testing.T) {
	h := newHarness(t)
	var n atomic.Int32
	h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) {
		if n.Add(1) <= 2 {
			return nil, contract.NewError(contract.CodeUnavailable, "offline")
		}
		return nil, nil
	})
	h.ready(sidA, 2)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "turn_end"})
	h.advanceUntil("third release", 250*time.Millisecond, 5*time.Second, func() bool { return len(h.releases(sidA)) == 3 })
	h.waitGone(sidA)
	rels := h.releases(sidA)
	for _, r := range rels {
		if r.Continuation.Needed || r.Continuation.Reason != contract.ContinuationOwner || r.Continuation.TurnState != contract.TurnIdle {
			t.Fatalf("continuation %+v", r.Continuation)
		}
	}
	settle()
	if len(h.releases(sidA)) != 3 {
		t.Fatal("resent after the ack")
	}
}

// With a budget, R6 stops at its end; the lease then expires on the router.
func TestReleaseGivesUpAtBudgetEnd(t *testing.T) {
	h := newHarness(t)
	h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeUnavailable, "offline")
	})
	h.ready(sidA, 2)
	deadline := int64(5000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
	h.advanceWithin("gone", h.clk.Now(), 250*time.Millisecond, 0, 7*time.Second, func() bool { return h.e.session(sidA) == nil })
	n := len(h.releases(sidA))
	if n < 2 || n > 7 {
		t.Fatalf("lease.release sent %d times within a 5 s budget", n)
	}
	h.advance(5*time.Second, 500*time.Millisecond)
	if len(h.releases(sidA)) != n {
		t.Fatal("resent after the budget ended")
	}
	if _, ok := h.leases.Held(sidA); ok {
		t.Fatal("lease still held")
	}
}

// lease.revoke {turn_end} waits for the running turn, then releases without continuation.
func TestRevokeTurnEndWaitsForTurn(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 3)
	h.mustPrompt(sidA, 3, "prm_1", "fake:sleep 300\nfake:echo done")
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeReturnToLaptop, When: "turn_end"})
	settle()
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released during the turn")
	}
	if _, err := h.prompt(sidA, 3, "prm_2", "next"); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("prompt during turn_end revoke: %v", err)
	}
	rel := h.waitRelease(sidA)
	if rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationReturnToLaptop || rel.Continuation.TurnState != contract.TurnIdle {
		t.Fatalf("continuation %+v", rel.Continuation)
	}
	if lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded).StopReason != contract.TurnEndEndTurn {
		t.Fatal("turn not finished before the release")
	}
}

// lease.revoke_cancel withdraws a pending turn_end revoke; the idle release follows after 30 s.
func TestRevokeCancelKeepsLeaseThenIdleRelease(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 3)
	h.mustPrompt(sidA, 3, "prm_1", "fake:sleep 200")
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeOwner, When: "turn_end"})
	if l, _ := h.leases.Lease(sidA); l.Status != contract.LeaseRevoking {
		t.Fatalf("lease status %s", l.Status)
	}
	h.mustAck(&contract.LeaseRevokeCancelMsg{SessionID: sidA, Epoch: 3})
	if l, _ := h.leases.Lease(sidA); l.Status != contract.LeaseActive {
		t.Fatalf("lease status %s after cancel", l.Status)
	}
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	h.waitState(sidA, contract.HolderIdle)
	settle()
	if len(h.releases(sidA)) != 0 {
		t.Fatal("released after revoke_cancel")
	}
	ended := h.clk.Now()
	h.advanceWithin("idle release", ended, 500*time.Millisecond, 30*time.Second, 31*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	c := h.releases(sidA)[0].Continuation
	if c.Needed || c.Reason != contract.ContinuationNone || c.TurnState != contract.TurnIdle {
		t.Fatalf("idle continuation %+v", c)
	}
}

// CR-29: a revoke for another epoch has no effect.
func TestRevokeOtherEpochIgnored(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 3)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "turn_end"})
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 4, Reason: contract.RevokeOwner, When: "now"})
	settle()
	if len(h.releases(sidA)) != 0 || h.e.session(sidA) == nil {
		t.Fatal("revoke of another epoch had an effect")
	}
}

// R2 with an open permission: the input is answered cancelled and resolved by the runner (CR-30).
func TestRevokeNowWithOpenPermission(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 3)
	h.mustPrompt(sidA, 3, "prm_1", "fake:permission")
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeBringBack, When: "now", DeadlineMs: &deadline})
	rel := h.waitRelease(sidA)
	if rel.Continuation.TurnState != contract.TurnAwaitingPermission || rel.Continuation.Reason != contract.ContinuationBringBack {
		t.Fatalf("continuation %+v", rel.Continuation)
	}
	res := lastOf[*contract.PermissionResolvedData](t, h, sidA, contract.EventPermissionResolved)
	if res.By != contract.ResolvedByRunner || string(res.Outcome) != `{"outcome":"cancelled"}` {
		t.Fatalf("permission.resolved %+v", res)
	}
	if ans := h.acpAgent(0).Answers(); len(ans) != 1 || string(ans[0]) != `{"outcome":{"outcome":"cancelled"}}` {
		t.Fatalf("agent got %s", ans)
	}
}

// slowResolved delays session.events frames carrying a permission.resolved before the router
// sees them, so a release that does not wait for that event overtakes it.
type slowResolved struct {
	contract.RouterClient
	delay time.Duration
}

func (r slowResolved) Call(ctx context.Context, msg contract.Message) (json.RawMessage, error) {
	if m, ok := msg.(*contract.SessionEventsMsg); ok && slices.ContainsFunc(m.Events, func(ev contract.CanonicalEventInput) bool {
		return ev.Type == contract.EventPermissionResolved
	}) {
		time.Sleep(r.delay)
	}
	return r.RouterClient.Call(ctx, msg)
}

// CR-30 with R2–R6: the cancelled input's permission.resolved goes out before turn.ended and
// lease.release even when it is slow; after the release the router would refuse it.
func TestCancelledInputResolvedBeforeRelease(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Events = events.New(events.Config{Router: slowResolved{RouterClient: d.Router, delay: 200 * time.Millisecond}, Leases: d.Leases, Clock: d.Clock})
	})
	h.ready(sidA, 3)
	h.mustPrompt(sidA, 3, "prm_1", "fake:permission")
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeBringBack, When: "now", DeadlineMs: &deadline})
	h.waitRelease(sidA)
	resolved, ended, released := -1, -1, -1
	for i, m := range h.r.Sent() {
		switch m := m.(type) {
		case *contract.SessionEventsMsg:
			for _, ev := range m.Events {
				switch ev.Type {
				case contract.EventPermissionResolved:
					resolved = i
				case contract.EventTurnEnded:
					ended = i
				}
			}
		case *contract.LeaseReleaseMsg:
			released = i
		}
	}
	if resolved < 0 || resolved > ended || ended > released {
		t.Fatalf("order: resolved %d, turn.ended %d, release %d; sent: %s", resolved, ended, released, h.summary())
	}
}

// A device stalled through its renews reads a revoke after the router's deadline ended the lease
// (modes.md §5.6): the release commits none of the space's edits as the holder; they go through
// Syncer.OnLeaseLost (state.md §8.2) so the new holder's versions stay current.
func TestRevokeReadAfterTheDeadlineCommitsNoSpaceEdits(t *testing.T) {
	var ls *lostSyncer
	h := newHarness(t, withLostSyncer(&ls))
	h.ready(sidA, 6)
	h.mustPrompt(sidA, 6, "prm_1", "fake:write a.txt hi\nfake:sleep 600000")
	h.waitFor("tool call", func([]contract.Message) bool { return len(h.touched(sidA)) == 1 })
	var ended atomic.Bool
	h.on(contract.TypeLeaseRenew, func(msg contract.Message) (any, error) {
		if !ended.Load() {
			return nil, contract.NewError(contract.CodeUnavailable, "no answer while the device is stalled")
		}
		res := contract.LeaseRenewResult{Leases: []contract.LeaseRenewal{}}
		for _, l := range msg.(*contract.LeaseRenewMsg).Leases {
			res.Leases = append(res.Leases, contract.LeaseRenewal{SessionID: l.SessionID, Epoch: l.Epoch, OK: false})
		}
		return res, nil
	})
	h.advance(35*time.Second, time.Second) // past a renew, short of the 45 s self-fence
	if _, ok := h.leases.Held(sidA); !ok {
		t.Fatal("the lease must still look held before the revoke is read")
	}
	ended.Store(true)
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 6, Reason: contract.RevokeBringBack, When: "now", DeadlineMs: &deadline})
	h.waitGone(sidA)
	if flushed, _, _ := h.syncer.Recorded(); slices.Contains(flushed, spaceID) {
		t.Fatal("the space was flushed as the holder's commits after the router ended the lease")
	}
	// The release cuts the turn while the renew asks: the loss finds it running (then its end follows) or
	// just over.
	settle()
	calls := ls.calls()
	if len(calls) != 1 && (len(calls) != 2 || !calls[0].Until.IsZero()) || calls[len(calls)-1].Until.IsZero() {
		t.Fatalf("OnLeaseLost calls %+v", calls)
	}
	ls.expect(t, len(calls))
}
