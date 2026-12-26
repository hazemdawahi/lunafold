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

// The errors with which the router refuses what a session needs elsewhere (files-api.md §3.2, §3.3).
var (
	hubFull = contract.NewError(contract.CodeInsufficientStorage, "the storage budget is used up").
		WithDetails(map[string]any{"limitName": "storageBudgetBytes"})
	dayOver  = contract.NewError(contract.CodePlatformQuotaExceeded, "the free day is used up").WithDetails(map[string]any{"resetAt": 1})
	diskFull = contract.NewError(contract.CodeInsufficientStorage, "no space left on device")
)

// roomSyncer flushes with err, and remembers the session's folder of the last flush. The projects around behind wait.
type roomSyncer struct {
	*fakes.Syncer
	err    error
	folder atomic.Pointer[string]
	all    atomic.Bool // a flush took every project that waits
	waits  atomic.Int64
	wait   error // WaitApplied's answer to the first two calls
	status atomic.Pointer[contract.NamespaceSyncStatus]
	behind atomic.Pointer[string]
}

func (s *roomSyncer) Behind(ns, rel string) bool {
	b := s.behind.Load()
	return b != nil && ns == spaceID && *b == rel
}

func (s *roomSyncer) Status() []contract.NamespaceSyncStatus {
	if st := s.status.Load(); st != nil {
		return []contract.NamespaceSyncStatus{*st}
	}
	return nil
}

func (s *roomSyncer) Flush(ctx context.Context, ns string, first ...string) (int64, error) {
	if rel, ok := contract.FlushFolder(ctx); ok {
		s.folder.Store(&rel)
	}
	if contract.FlushesAll(ctx) {
		s.all.Store(true)
	}
	if s.err != nil {
		return 0, s.err
	}
	if _, whole := contract.FlushFolder(ctx); whole {
		s.behind.Store(nil)
	}
	return s.Syncer.Flush(ctx, ns, first...)
}

// FlushRest names the same folder as the flush before it, or that one's projects would wait and others go.
func (s *roomSyncer) FlushRest(ctx context.Context, ns string) (int64, error) {
	rel, moves := contract.FlushFolder(ctx)
	if last := s.folder.Load(); moves != (last != nil) || moves && *last != rel || contract.FlushesAll(ctx) {
		s.all.Store(true)
	}
	return s.Syncer.FlushRest(ctx, ns)
}

func (s *roomSyncer) WaitApplied(ctx context.Context, ns string, seq int64) error {
	if s.waits.Add(1) <= 2 && s.wait != nil {
		return s.wait
	}
	return nil
}

// D-811: when the owner moves a session and the router refuses what the other machine would need, the session says that
// it is the hub, before it gives the lease back. Every other release, and every other error, is as before.
func TestAMoveAtAFullHubSaysSo(t *testing.T) {
	for name, tc := range map[string]struct {
		files, talk error
		reason      contract.RevokeReason
		want        contract.ErrorCode // "" for no session.error
	}{
		"files, full":          {files: hubFull, reason: contract.RevokeOwner, want: contract.CodeInsufficientStorage},
		"conversation, full":   {talk: hubFull, reason: contract.RevokeBringBack, want: contract.CodeInsufficientStorage},
		"conversation, day":    {talk: dayOver, reason: contract.RevokeOwner, want: contract.CodeInternal},
		"a stop, not a move":   {talk: hubFull, reason: "stop"},
		"another error":        {files: contract.NewError(contract.CodeUnavailable, "gone"), reason: contract.RevokeOwner},
		"this computer's disk": {files: diskFull, reason: contract.RevokeOwner},
		"everything went up":   {reason: contract.RevokeOwner},
	} {
		t.Run(name, func(t *testing.T) {
			sy := &roomSyncer{err: tc.files}
			h := newHarness(t, func(d *Deps) {
				sy.Syncer = d.Syncer.(*fakes.Syncer)
				d.Syncer = sy
				if tc.talk != nil {
					d.Agent.(*fakes.AgentState).Err["FlushSession"] = tc.talk
				}
			})
			h.ready(sidA, 6)
			deadline := int64(30000)
			h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 6, Reason: tc.reason, When: "now", DeadlineMs: &deadline})
			h.waitRelease(sidA)
			errs := h.eventsOf(sidA, contract.EventSessionError)
			if tc.want == "" {
				if len(errs) != 0 {
					t.Fatalf("session.error %s", h.summary())
				}
			} else {
				if len(errs) != 1 {
					t.Fatalf("%d session.error, want 1: %s", len(errs), h.summary())
				}
				e := decode[*contract.SessionErrorData](t, errs[0]).Error
				if e.Code != tc.want || tc.want == contract.CodeInsufficientStorage && !e.RouterFull() ||
					tc.want == contract.CodeInternal && e.Details["cause"] != string(contract.CodePlatformQuotaExceeded) {
					t.Fatalf("session.error %+v", e)
				}
				said := indexOf(h, func(m contract.Message) bool {
					ev, ok := m.(*contract.SessionEventsMsg)
					return ok && ev.Events[len(ev.Events)-1].Type == contract.EventSessionError
				})
				gone := indexOf(h, func(m contract.Message) bool { _, ok := m.(*contract.LeaseReleaseMsg); return ok })
				if said < 0 || said > gone {
					t.Fatalf("the reason comes at %d, the release at %d", said, gone)
				}
			}
			f := sy.folder.Load()
			if tc.reason == "stop" && f != nil || tc.reason != "stop" && (f == nil || *f != "proj") || sy.all.Load() {
				t.Fatalf("the flush names the folder %v; all projects that wait: %v", f, sy.all.Load())
			}
		})
	}
}

// registeredBefore checks that the router heard of sidA's registration, with behind and filesOnly, before the release of
// its lease.
func (h *harness) registeredBefore(t *testing.T, behind, filesOnly bool) {
	t.Helper()
	last, gone := -1, -1
	for i, m := range h.r.Sent() {
		switch m := m.(type) {
		case *contract.SessionRegisterMsg:
			if m.Session.SessionID == sidA && gone < 0 {
				last = i
				if m.Session.Behind != behind || m.Session.FilesOnly != filesOnly {
					last = -1
				}
			}
		case *contract.LeaseReleaseMsg:
			gone = i
		}
	}
	if last < 0 || gone < 0 {
		t.Fatalf("no registration with behind %v, files only %v before the release: %s", behind, filesOnly, h.summary())
	}
}

// A session that rests while the router refuses its last part: the release sends no project that waits, and the
// registration before it says that a part is only here. Else the next device would go on without it (modes.md §4).
func TestARestOnAFullHubSaysWhatIsOnlyHere(t *testing.T) {
	sy := &roomSyncer{}
	h := newHarness(t, func(d *Deps) {
		sy.Syncer = d.Syncer.(*fakes.Syncer)
		d.Syncer = sy
		d.Agent.(*fakes.AgentState).Err["FlushSession"] = hubFull
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{
			{SessionID: sidA, SpaceID: spaceID, Cwd: "proj", StateSync: contract.StateSyncFull}}
	})
	proj := "proj"
	sy.behind.Store(&proj)
	h.ready(sidA, 6)
	h.advanceUntil("the release at rest", time.Second, 2*time.Minute, func() bool { return len(h.releases(sidA)) == 1 })
	h.registeredBefore(t, true, true)
	if sy.folder.Load() != nil || sy.all.Load() {
		t.Fatalf("a session at rest sent a project that waits: %v", sy.folder.Load())
	}
	if errs := h.eventsOf(sidA, contract.EventSessionError); len(errs) != 0 {
		t.Fatalf("a session at rest shows an error: %s", h.summary())
	}
}

// slowAgent needs more time for the conversation than a release has, and says from then on that a part of it is only here.
type slowAgent struct {
	*fakes.AgentState
	late atomic.Bool
}

func (a *slowAgent) FlushSession(ctx context.Context, _ string, _ int64) (contract.FlushResult, error) {
	<-ctx.Done()
	a.late.Store(true)
	return contract.FlushResult{}, ctx.Err()
}

func (a *slowAgent) Registrations(context.Context) ([]contract.SessionRegistration, error) {
	return []contract.SessionRegistration{{SessionID: sidA, SpaceID: spaceID, Cwd: "proj", StateSync: contract.StateSyncFull, Behind: a.late.Load()}}, nil
}

// The conversation takes all the time that a release has. That a part of it is only here is said all the same.
func TestWhatIsOnlyHereIsSaidWhenTheTimeIsOver(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Agent = &slowAgent{AgentState: d.Agent.(*fakes.AgentState)} })
	h.ready(sidA, 6)
	budget := int64(10_000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 6, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &budget})
	h.advanceUntil("the release", 100*time.Millisecond, 10*time.Second, func() bool { return len(h.releases(sidA)) == 1 })
	h.registeredBefore(t, true, false)
}

// A `lunafold claude` session that the owner moves takes its project along like any other, and says when it cannot.
func TestAMoveOfATerminalSessionTakesItsFolder(t *testing.T) {
	for name, refused := range map[string]error{"room": nil, "no room": hubFull} {
		t.Run(name, func(t *testing.T) {
			sy := &roomSyncer{err: refused}
			h := newHarness(t, func(d *Deps) {
				sy.Syncer = d.Syncer.(*fakes.Syncer)
				d.Syncer = sy
				d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{
					{SessionID: sidB, SpaceID: spaceID, Cwd: "other", StateSync: contract.StateSyncFull},
					{SessionID: sidA, SpaceID: spaceID, Cwd: "proj", StateSync: contract.StateSyncFull}}
			})
			if refused != nil {
				proj := "proj"
				sy.behind.Store(&proj)
			}
			h.tuiLeases(3)
			if _, err := h.e.RequestLease(context.Background(), sidA, contract.RunnerTUI, "tui_prompt"); err != nil {
				t.Fatal(err)
			}
			h.adapter.setTurn(sidA, contract.TurnIdle)
			deadline := int64(30000)
			h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
			h.advanceUntil("release", 250*time.Millisecond, 15*time.Second, func() bool { return len(h.releases(sidA)) == 1 })
			if f := sy.folder.Load(); f == nil || *f != "proj" {
				t.Fatalf("the flush names the folder %v", f)
			}
			c, errs := h.releases(sidA)[0].Continuation, h.eventsOf(sidA, contract.EventSessionError)
			if refused == nil && (len(errs) != 0 || c.SpaceComplete != nil) || refused != nil && (len(errs) != 1 || c.SpaceComplete == nil) {
				t.Fatalf("%d session.error, the release %+v", len(errs), c)
			}
			h.registeredBefore(t, refused != nil, refused != nil)
		})
	}
}

// D-811: a machine whose own uploads the router refuses still takes a session: only what goes up is held back there.
func TestAFullHubIsNoFullDisk(t *testing.T) {
	sy := &roomSyncer{wait: hubFull}
	h := newHarness(t, func(d *Deps) {
		d.Role = contract.DeviceMachine
		sy.Syncer = d.Syncer.(*fakes.Syncer)
		d.Syncer = sy
	})
	h.setResumable(sidA)
	h.grant(sidA, 2, withFrom(contract.ResumeFrom{SpaceSeqs: map[string]int64{spaceID: 3}}))
	h.advanceUntil("the session is ready", time.Second, 20*time.Second, func() bool { return len(h.states(sidA)) > 0 })
	if errs := h.eventsOf(sidA, contract.EventSessionError); len(errs) != 0 || len(h.releases(sidA)) != 0 {
		t.Fatalf("a full router stops a machine that only downloads: %s", h.summary())
	}
}

// A folder of which only first copies wait is not syncing; what waits is told apart (state.md §2.5). The file sync says so.
func TestWaitingIsNotSyncing(t *testing.T) {
	sy := &roomSyncer{}
	h := newHarness(t, func(d *Deps) {
		sy.Syncer = d.Syncer.(*fakes.Syncer)
		d.Syncer = sy
	})
	w := &contract.SyncWaiting{Bytes: 4_700_000_000, Files: 9, For: contract.WaitForRoom}
	for _, tc := range []struct {
		up, down int64
		w        *contract.SyncWaiting
		want     contract.SyncState
	}{{12, 0, w, contract.SyncIdle}, {12, 1, w, contract.SyncSyncing}, {1, 0, nil, contract.SyncSyncing}, {0, 0, nil, contract.SyncIdle}} {
		sy.status.Store(&contract.NamespaceSyncStatus{Namespace: spaceID, State: tc.want, PendingUploads: tc.up, PendingDownloads: tc.down, Waiting: tc.w})
		st := h.e.SpaceStatus()
		if len(st) != 1 || st[0].State != tc.want || st[0].Waiting != tc.w || st[0].PendingUploads != tc.up {
			t.Errorf("%d up, %d down: %+v", tc.up, tc.down, st)
		}
		if got := h.e.syncStatus(); got.State != tc.want || got.Namespaces[len(got.Namespaces)-1].Waiting != tc.w {
			t.Errorf("%d up, %d down: device.status %+v", tc.up, tc.down, got)
		}
	}
}

// Big files on their way: the space is syncing, not level, and this device counts them with the others. The router hears the
// counts of the file sync alone. What the file sync says of itself stands: a pause, an error.
func TestBigFilesOnTheirWayAreSaid(t *testing.T) {
	var up, down int
	sy := &roomSyncer{}
	h := newHarness(t, func(d *Deps) {
		sy.Syncer = d.Syncer.(*fakes.Syncer)
		d.Syncer = sy
		d.MovingBig = func(id string) (int, int) {
			if id != spaceID { // the folder of an agent
				return 0, 0
			}
			return up, down
		}
	})
	says := func(st contract.SyncState, waits int64) {
		sy.status.Store(&contract.NamespaceSyncStatus{Namespace: spaceID, State: st, PendingUploads: waits})
	}
	of := func() (here contract.DaemonSpaceStatus, there contract.NamespaceSyncStatus) {
		for _, ns := range h.e.syncStatus().Namespaces {
			if ns.Namespace == spaceID {
				there = ns
			}
		}
		return h.e.SpaceStatus()[0], there
	}
	says(contract.SyncIdle, 0)
	if here, there := of(); here.State != contract.SyncIdle || there.State != contract.SyncIdle {
		t.Errorf("level: %+v, %+v", here, there)
	}
	up, down = 1, 3
	if here, there := of(); here.State != contract.SyncSyncing || here.PendingUploads != 1 || here.PendingDownloads != 3 ||
		there.State != contract.SyncSyncing || there.PendingUploads != 0 || there.PendingDownloads != 0 {
		t.Errorf("big files move: %+v, %+v", here, there)
	}
	for _, st := range []contract.SyncState{contract.SyncPaused, contract.SyncError, contract.SyncGuardPending, contract.SyncPausedRootMissing} {
		says(st, 2)
		if here, there := of(); here.State != st || there.State != st || here.PendingUploads != 3 || there.PendingUploads != 2 {
			t.Errorf("%s: %+v, %+v", st, here, there)
		}
	}
}

// A conversation that only this computer has takes its project along when a machine is to run it (modes.md §4).
func TestAnOldConversationTakesItsFolder(t *testing.T) {
	sy := &roomSyncer{}
	h := newHarness(t, func(d *Deps) {
		sy.Syncer = d.Syncer.(*fakes.Syncer)
		d.Syncer = sy
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{
			{SessionID: sidA, SpaceID: spaceID, Cwd: "old"},
			{SessionID: sidB, SpaceID: spaceID, Cwd: "other"},
		}
	})
	h.adapter.setTranscript(t, sidA, userEvent(t, "u1", "hello"))
	old := "old"
	sy.behind.Store(&old)
	h.mustAck(&contract.SessionUploadRequestMsg{SessionID: sidA, Scope: "resume"})
	h.advanceUntil("the folder went up", time.Second, 20*time.Second, func() bool { return sy.folder.Load() != nil })
	if f := *sy.folder.Load(); f != "old" {
		t.Fatalf("the folder %q went up", f)
	}
	// While the project goes up the router knows that it has to wait for it, and after that that nothing is missing.
	var said []bool
	h.advanceUntil("the last registration", time.Second, 20*time.Second, func() bool {
		said = nil
		for _, m := range h.r.Sent() {
			if m, ok := m.(*contract.SessionRegisterMsg); ok && m.Session.SessionID == sidA {
				said = append(said, m.Session.Behind)
			}
		}
		return len(said) >= 2
	})
	if !slices.Equal(said[len(said)-2:], []bool{true, false}) {
		t.Fatalf("the registrations said behind %v", said)
	}
}

// The router asks for a session that rests here and refuses what it asked for. The device says so under its last epoch,
// so that the session stays where it is whole (modes.md §4.1).
func TestAnUploadThatIsAskedForAndRefused(t *testing.T) {
	for name, tc := range map[string]struct{ talk, files error }{"the conversation": {talk: dayOver}, "the project": {files: hubFull}} {
		t.Run(name, func(t *testing.T) {
			sy := &roomSyncer{err: tc.files}
			var agent *fakes.AgentState
			h := newHarness(t, func(d *Deps) {
				sy.Syncer = d.Syncer.(*fakes.Syncer)
				d.Syncer = sy
				agent = d.Agent.(*fakes.AgentState)
				agent.Regs = []contract.SessionRegistration{{SessionID: sidA, SpaceID: spaceID, Cwd: "proj", StateSync: contract.StateSyncFull}}
			})
			h.ready(sidA, 6)
			h.advanceUntil("the release at rest", time.Second, 2*time.Minute, func() bool { return len(h.releases(sidA)) == 1 })
			h.waitGone(sidA)
			if tc.talk != nil {
				agent.Err["Upload"] = tc.talk
			}
			h.adapter.setTranscript(t, sidA, userEvent(t, "u1", "hello"))
			h.mustAck(&contract.SessionUploadRequestMsg{SessionID: sidA, Scope: "resume"})
			h.waitEvent(sidA, contract.EventSessionError, func(d contract.EventData) bool {
				e := d.(*contract.SessionErrorData).Error
				return e.RouterFull() || e.Details["cause"] == string(contract.CodePlatformQuotaExceeded)
			})
			for _, m := range h.r.Sent() {
				if ev, ok := m.(*contract.SessionEventsMsg); ok && ev.Events[0].Type == contract.EventSessionError && ev.Epoch != 6 {
					t.Fatalf("session.error under epoch %d", ev.Epoch)
				}
			}
		})
	}
}
