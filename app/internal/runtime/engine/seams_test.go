package engine

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// stream.md §5: a lease.release ack carries no result, null, {} or {stale: true}; all are acks.
func TestReleaseAcceptsEmptyResult(t *testing.T) {
	h := newHarness(t)
	for _, res := range []any{nil, contract.LeaseReleaseResult{}, contract.LeaseReleaseResult{Stale: true}} {
		h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) { return res, nil })
		me := devID
		err := h.e.sendRelease(sidA, 3, contract.Continuation{Reason: contract.ContinuationOwner, TurnState: contract.TurnIdle, FromDeviceID: &me},
			contract.ResumeFrom{SpaceSeqs: map[string]int64{}}, h.clk.Now(), 0)
		if err != nil {
			t.Fatalf("ack with result %v: %v", res, err)
		}
	}
	h.on(contract.TypeLeaseRelease, func(contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeForbidden, "not yours")
	})
	if err := h.e.sendRelease(sidA, 3, contract.Continuation{}, contract.ResumeFrom{}, h.clk.Now(), 0); !contract.IsCode(err, contract.CodeForbidden) {
		t.Fatalf("refused release: %v", err)
	}
}

// R4 (CR-7): the cut turn's touched paths go to Flush first.
func TestReleaseFlushesTouchedPathsFirst(t *testing.T) {
	h := newHarness(t)
	h.syncer.FlushSeqs[spaceID] = 4
	h.ready(sidA, 6)
	h.mustPrompt(sidA, 6, "prm_1", "fake:write a.txt hi\nfake:sleep 600000")
	h.waitFor("tool call", func([]contract.Message) bool { return len(h.touched(sidA)) == 1 })
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 6, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &deadline})
	rel := h.waitRelease(sidA)
	if rel.Continuation.SpaceComplete != nil || len(rel.Continuation.PendingPaths) != 0 {
		t.Fatalf("a finished flush left %+v", rel.Continuation)
	}
	flushed, _, _ := h.syncer.Recorded()
	i := slices.Index(flushed, spaceID)
	if i < 0 || !slices.Equal(h.syncer.FlushFirst[i], []string{"proj/a.txt"}) {
		t.Fatalf("flushes %v, first paths %v", flushed, h.syncer.FlushFirst)
	}
}

// R4 (CR-16): the flush's conflict copies and lock-blocked paths reach pendingPaths although the
// flush finished (spaceComplete absent).
func TestReleasePendingPathsIncludeConflictCopies(t *testing.T) {
	h := newHarness(t)
	h.syncer.SetPending(spaceID, "src/b (conflict from MacBook 2026-03-01 090000).go", ".git/index", "src/a.go")
	h.ready(sidA, 2)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "turn_end"})
	rel := h.waitRelease(sidA)
	want := []string{".git/index", "src/a.go", "src/b (conflict from MacBook 2026-03-01 090000).go"}
	if c := rel.Continuation; c.SpaceComplete != nil || !slices.Equal(c.PendingPaths, want) {
		t.Fatalf("continuation %+v", c)
	}
}

// pendingPaths is the first 100 of the sorted set (stream.json maxItems 100), and a turn's
// touched paths keep the smallest 100 whatever their order.
func TestPendingPathsAreTheFirstHundredSorted(t *testing.T) {
	var touched, all []string
	for i := 250; i > 0; i-- {
		p := fmt.Sprintf("f%03d", i)
		touched = addTouched(touched, p)
		touched = addTouched(touched, p)
		all = append(all, p)
	}
	slices.Sort(all)
	if !slices.Equal(touched, all[:maxPendingPaths]) {
		t.Fatalf("touched kept %d paths: %v…", len(touched), touched[:3])
	}
	got := pendingPathsOf(append(append([]string{"f200", "f000"}, touched...), "f001"))
	if want := append([]string{"f000"}, all[:maxPendingPaths-1]...); !slices.Equal(got, want) {
		t.Fatalf("pendingPaths %v", got)
	}
}

// A2 (handoff.md §2.2): growing downloads are progress although the applied seq stands still;
// with neither for handoffSyncStallMs the grant fails with sync_timeout.
func TestSyncStallCountsDownloadedBytes(t *testing.T) {
	h := newHarness(t)
	h.syncer.SetApplied(spaceID, 2)
	from := contract.ResumeFrom{SpaceSeqs: map[string]int64{spaceID: 9}}
	h.grant(sidA, 2, withFrom(from))
	stall := time.Duration(contract.HandoffSyncStallMs) * time.Millisecond
	var bytes int64
	for i := 0; i < 5; i++ { // 2.5 stall windows, downloads growing every half window
		h.advance(stall/2, time.Second)
		bytes += 1 << 20
		h.syncer.SetDownloaded(spaceID, bytes)
	}
	settle()
	if len(h.releases(sidA)) != 0 {
		t.Fatalf("released while downloads were progressing: %s", h.summary())
	}
	h.advanceUntil("release", time.Second, stall+5*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
	if ev := lastOf[*contract.SessionErrorData](t, h, sidA, contract.EventSessionError); ev.Error.Code != contract.CodeSyncTimeout {
		t.Fatalf("session.error %+v", ev.Error)
	}
}

// CR-5 (modes.md §3.2 open_in_stale_terminal): the unwrapped terminal is registered as attached
// before the release, so the router can pause the session instead of granting it again.
func TestOpenInTerminalRegistersBeforeRelease(t *testing.T) {
	pid := int64(4242)
	open := contract.NewError(contract.CodeOpenInTerminal, "session open in a local process")
	h := newHarness(t, func(d *Deps) {
		ag := d.Agent.(*fakes.AgentState)
		ag.Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Cwd: "proj", UpdatedAt: t0.UnixMilli(),
			Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull, Attached: &contract.RegistrationAttached{Kind: "tui", Wrapped: false, PID: &pid}}}
		d.Agent = prepFail{AgentState: ag, err: open}
	})
	h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationBringBack, TurnState: contract.TurnMidTurn}))
	h.waitRelease(sidA)
	reg := indexOf(h, func(m contract.Message) bool {
		r, ok := m.(*contract.SessionRegisterMsg)
		return ok && r.Session.SessionID == sidA && r.Session.Attached != nil && !r.Session.Attached.Wrapped && *r.Session.Attached.PID == pid
	})
	rel := indexOf(h, func(m contract.Message) bool { _, ok := m.(*contract.LeaseReleaseMsg); return ok })
	if reg < 0 || reg > rel {
		t.Fatalf("session.register at %d, lease.release at %d: %s", reg, rel, h.summary())
	}
}

// S10: device.status carries A1's and A2's warnings and A1's guards next to the device's own.
func TestDeviceStatusMergesComponentWarnings(t *testing.T) {
	cid := "gc_1"
	h := newHarness(t, func(d *Deps) {
		d.Warnings = func() []contract.Warning {
			return []contract.Warning{{Code: contract.WarnMirrorUnavailable, Message: "own"}}
		}
		s := d.Syncer.(*fakes.Syncer)
		s.WarningsValue = []contract.Warning{{Code: contract.WarnInvalidName, Message: "sync"}}
		s.GuardsValue = []contract.LocalGuard{{SpaceID: spaceID, Reason: "mass_change", DeleteCount: 40, ConfirmationID: &cid}}
		d.Agent.(*fakes.AgentState).WarningsValue = []contract.Warning{{Code: contract.WarnSessionLarge, Message: "agent"}}
	})
	h.e.sendDeviceStatus(context.Background(), func() bool { return true })
	var st *contract.DeviceStatusMsg
	for _, m := range h.r.Sent() {
		if ds, ok := m.(*contract.DeviceStatusMsg); ok {
			st = ds
		}
	}
	if st == nil {
		t.Fatal("no device.status")
	}
	var codes []contract.WarningCode
	for _, w := range st.Status.Warnings {
		codes = append(codes, w.Code)
	}
	if !slices.Equal(codes, []contract.WarningCode{contract.WarnMirrorUnavailable, contract.WarnInvalidName, contract.WarnSessionLarge}) {
		t.Fatalf("warnings %v", codes)
	}
	if g := st.Status.Sync.Guards; len(g) != 1 || g[0].Reason != "mass_change" || *g[0].ConfirmationID != cid {
		t.Fatalf("guards %+v", g)
	}
	if g := h.e.Guards(); len(g) != 1 {
		t.Fatalf("Guards() %+v", g)
	}
}

// S11 (agents.md §4.3): the terminal's answer resolves the Ask of that toolCallId only; "" every
// open one of the session.
func TestResolveMatchesToolCallID(t *testing.T) {
	h := newHarness(t)
	h.tuiLeases(4)
	if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
		t.Fatal(err)
	}
	ask := func(tc string) chan error {
		ch := make(chan error, 1)
		go func() {
			_, err := h.e.Ask(context.Background(), sidA, 4, contract.AcpToolCallUpdate(`{"toolCallId":"`+tc+`"}`), nil)
			ch <- err
		}()
		return ch
	}
	first := ask("toolu_1")
	h.waitFor("first request", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventPermissionRequested)) == 1 })
	second := ask("toolu_2")
	h.waitFor("second request", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventPermissionRequested)) == 2 })
	reqOf := map[string]string{} // toolCallId → requestId
	for _, ev := range h.eventsOf(sidA, contract.EventPermissionRequested) {
		d := decode[*contract.PermissionRequestedData](t, ev)
		reqOf[toolCallIDOf(d.ToolCall)] = d.RequestID
	}
	if err := h.e.Resolve(sidA, "toolu_9", "terminal"); !contract.IsCode(err, contract.CodeUnknownRequest) {
		t.Fatalf("unknown toolCallId: %v", err)
	}
	if err := h.e.Resolve(sidA, "toolu_2", "terminal"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-second:
		if err == nil {
			t.Fatal("the resolved Ask returned an answer")
		}
	case <-time.After(waitMax):
		t.Fatal("the resolved Ask did not return")
	}
	select {
	case err := <-first:
		t.Fatalf("the other Ask returned: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	resolved := func() []string {
		var ids []string
		for _, ev := range h.eventsOf(sidA, contract.EventPermissionResolved) {
			ids = append(ids, decode[*contract.PermissionResolvedData](t, ev).RequestID)
		}
		return ids
	}
	if got := resolved(); !slices.Equal(got, []string{reqOf["toolu_2"]}) {
		t.Fatalf("resolved %v, want the request of toolu_2 %s", got, reqOf["toolu_2"])
	}
	if err := h.e.Resolve(sidA, "", "terminal"); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err == nil {
		t.Fatal("the first Ask returned an answer")
	}
	if got := resolved(); !slices.Equal(got, []string{reqOf["toolu_2"], reqOf["toolu_1"]}) {
		t.Fatalf("resolved %v", got)
	}
}

// agents.md §2.2: the agent's stderr log is agent-<sessionId>.log, agent-<requestId>.log for a
// session.create.
func TestSpawnLogName(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 1)
	h.script = func(p *fakes.Process) {
		serveScripted(p, func(s *scripted, m rpcIn) {
			if m.Method == "session/new" {
				s.reply(m.ID, map[string]any{"sessionId": sidB})
				return
			}
			s.reply(m.ID, map[string]any{})
		})
	}
	h.mustAck(h.createMsg("req_7", "", ""))
	h.waitFor("second agent", func([]contract.Message) bool { return h.spawns() == 2 })
	// The create ends with session.register, after its last write to the state dir.
	h.waitFor("created session registered", func([]contract.Message) bool {
		return slices.ContainsFunc(h.registrations(), func(r *contract.SessionRegisterMsg) bool { return r.Session.SessionID == sidB })
	})
	names := []string{h.adapter.Spawned[0].LogName, h.adapter.Spawned[1].LogName}
	if !slices.Equal(names, []string{"agent-" + sidA + ".log", "agent-req_7.log"}) {
		t.Fatalf("log names %v", names)
	}
}

// B1 #21 (modes.md §3.2 space_too_large): a space this machine cannot hold gives session.error
// {insufficient_storage, limitName machineSpaceMaxPercent} and a release with the granted
// continuation, from the space check before anything is synced and from a full disk while syncing.
func TestSpaceTooLargeReleases(t *testing.T) {
	cont := contract.Continuation{Needed: true, Reason: contract.ContinuationBringBack, TurnState: contract.TurnMidTurn}
	check := func(t *testing.T, h *harness) {
		t.Helper()
		rel := h.waitRelease(sidA)
		if c := rel.Continuation; !c.Needed || c.Reason != contract.ContinuationBringBack || c.TurnState != contract.TurnMidTurn {
			t.Fatalf("release %+v", rel)
		}
		e := lastOf[*contract.SessionErrorData](t, h, sidA, contract.EventSessionError).Error
		if e.Code != contract.CodeInsufficientStorage || e.Retryable || e.Details["limitName"] != "machineSpaceMaxPercent" || e.Details["spaceId"] != spaceID {
			t.Fatalf("session.error %+v", e)
		}
		if h.spawns() != 0 {
			t.Fatal("agent started")
		}
	}
	t.Run("space check", func(t *testing.T) {
		h := newHarness(t, func(d *Deps) {
			d.Role = contract.DeviceMachine
			d.SpaceCheck = func(id string) error { return SpaceTooLarge(id) }
		})
		h.grant(sidA, 2, withContinuation(cont), withFrom(contract.ResumeFrom{SpaceSeqs: map[string]int64{spaceID: 3}}))
		check(t, h)
		if calls := h.agentCalls("PrepareSession"); len(calls) != 0 {
			t.Fatal("materialized a space too large")
		}
	})
	t.Run("paused while waiting", func(t *testing.T) {
		var paused atomic.Bool
		h := newHarness(t, func(d *Deps) {
			d.Role = contract.DeviceMachine
			d.SpaceCheck = func(id string) error {
				if paused.Load() {
					return SpaceTooLarge(id)
				}
				return nil
			}
		})
		h.grant(sidA, 2, withContinuation(cont), withFrom(contract.ResumeFrom{SpaceSeqs: map[string]int64{spaceID: 3}}))
		settle()
		paused.Store(true)
		h.advanceUntil("release", time.Second, 10*time.Second, func() bool { return len(h.releases(sidA)) > 0 })
		check(t, h)
	})
	t.Run("full disk", func(t *testing.T) {
		h := newHarness(t, func(d *Deps) {
			d.Role = contract.DeviceMachine
			d.Syncer = enospcSyncer{d.Syncer.(*fakes.Syncer)}
		})
		h.grant(sidA, 2, withContinuation(cont), withFrom(contract.ResumeFrom{SpaceSeqs: map[string]int64{spaceID: 3}}))
		check(t, h)
	})
}

type enospcSyncer struct{ *fakes.Syncer }

func (s enospcSyncer) WaitApplied(context.Context, string, int64) error {
	return contract.NewError(contract.CodeInsufficientStorage, "no space left on device")
}
