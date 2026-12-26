package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// toldHarness is a computer whose file sync says what the test stores, and tells of it as the real one does.
func toldHarness(t *testing.T, mod ...func(*Deps)) (*harness, func(st contract.NamespaceSyncStatus)) {
	t.Helper()
	sy := &roomSyncer{}
	h := newHarness(t, append(mod, func(d *Deps) {
		sy.Syncer = d.Syncer.(*fakes.Syncer)
		d.Syncer = sy
	})...)
	return h, func(st contract.NamespaceSyncStatus) {
		st.Namespace = spaceID
		sy.status.Store(&st)
		h.e.SyncChanged(spaceID)
	}
}

func lastReport(h *harness) contract.NamespaceSyncStatus {
	sts := testrouter.OfType[*contract.DeviceStatusMsg](h.r)
	if len(sts) == 0 {
		return contract.NamespaceSyncStatus{}
	}
	for _, ns := range sts[len(sts)-1].Status.Sync.Namespaces {
		if ns.Namespace == spaceID {
			return ns
		}
	}
	return contract.NamespaceSyncStatus{}
}

// stream.md §7.6 (D-683): while 10,000 files go up the router hears at most once in deviceCountsIntervalMs, and of a state
// that changed within the gap between two reports.
func TestReportsWhileManyFilesGoUp(t *testing.T) {
	h, say := toldHarness(t)
	const files, step = 10_000, 250 * time.Millisecond
	say(contract.NamespaceSyncStatus{State: contract.SyncSyncing, PendingUploads: files})
	h.advanceUntil("the report that files wait", step, 10*time.Second, func() bool { return lastReport(h).PendingUploads == files })
	statusQuiet(h)
	sent := func() int { return countType[*contract.DeviceStatusMsg](h) }
	begin, all := sent(), 4*contract.DeviceCountsIntervalMs*time.Millisecond
	for d := time.Duration(0); d < all; d += step {
		say(contract.NamespaceSyncStatus{State: contract.SyncSyncing, PendingUploads: files - int64(files/2*d/all)})
		h.advance(step, step)
	}
	settle()
	if n := sent() - begin; n < 2 || n > 5 {
		t.Errorf("%d reports in %v", n, all)
	}
	start := h.clk.Now()
	say(contract.NamespaceSyncStatus{State: contract.SyncError, PendingUploads: 1, LastError: &contract.ErrorBody{Code: contract.CodeInsufficientStorage}})
	h.advanceWithin("the report of the error", start, step, 0, contract.DeviceStatusMinIntervalMs*time.Millisecond+2*time.Second,
		func() bool { return lastReport(h).State == contract.SyncError })
}

// The web app shows the times of a report by the router's clock (stream.md §7.6): a computer whose clock is ten minutes slow
// moves them, and a clock that is right to the minute leaves them as they are.
func TestTheTimesOfAReportAreOnTheRoutersClock(t *testing.T) {
	for name, c := range map[string]struct{ offset, by time.Duration }{
		"ten minutes slow":    {10*time.Minute + 4*time.Second, 10 * time.Minute},
		"an hour fast":        {-time.Hour, -time.Hour},
		"right to the minute": {-20 * time.Second, 0},
	} {
		t.Run(name, func(t *testing.T) {
			h, say := toldHarness(t, func(d *Deps) { d.Offset = func() (time.Duration, bool) { return c.offset, true } })
			at := func(d time.Duration) *int64 { return new(h.clk.Now().Add(d).UnixMilli()) }
			day := contract.SyncWaiting{For: contract.WaitForDay, Until: at(5 * time.Hour)}
			said := contract.NamespaceSyncStatus{State: contract.SyncPaused, PendingUploads: 2, LastSyncAt: at(-time.Hour), Waiting: &day,
				SyncDetails: contract.SyncDetails{PausedReason: contract.SyncPauseUser, PausedUntil: at(time.Hour), OldestPendingAt: at(-time.Minute),
					Problems: []contract.SyncProblem{{Path: "a", Code: contract.CodeTooLarge, Since: *at(-time.Minute), RetryAt: at(2 * time.Hour)}}}}
			before, _ := json.Marshal(said)
			say(said)
			h.advanceUntil("the report", 250*time.Millisecond, 10*time.Second, func() bool { return lastReport(h).State == contract.SyncPaused })
			got, ms := lastReport(h), c.by.Milliseconds()
			for what, x := range map[string][2]int64{"lastSyncAt": {*got.LastSyncAt, *said.LastSyncAt}, "pausedUntil": {*got.PausedUntil, *said.PausedUntil},
				"oldestPendingAt": {*got.OldestPendingAt, *said.OldestPendingAt}, "since": {got.Problems[0].Since, said.Problems[0].Since},
				"retryAt": {*got.Problems[0].RetryAt, *said.Problems[0].RetryAt}} {
				if x[0]-x[1] != ms {
					t.Errorf("%s moved by %d ms, want %d", what, x[0]-x[1], ms)
				}
			}
			if *got.Waiting.Until != *day.Until {
				t.Error("the end of the router's day moved")
			}
			if after, _ := json.Marshal(said); string(after) != string(before) {
				t.Error("the file sync's own status changed")
			}
		})
	}
}

// What changes while the socket is being replaced is told on the new one.
func TestAChangeWithoutASocketIsReportedLater(t *testing.T) {
	h, say := toldHarness(t)
	say(contract.NamespaceSyncStatus{State: contract.SyncIdle, AppliedSeq: 4})
	h.advanceUntil("the report that all is level", 250*time.Millisecond, 10*time.Second, func() bool { return lastReport(h).State == contract.SyncIdle })
	h.r.SetState(contract.ConnConnecting)
	until := h.clk.Now().Add(time.Hour).UnixMilli()
	say(contract.NamespaceSyncStatus{State: contract.SyncPaused, AppliedSeq: 4, SyncDetails: contract.SyncDetails{PausedReason: contract.SyncPauseUser, PausedUntil: &until}})
	h.advance(20*time.Second, time.Second)
	settle()
	if got := lastReport(h).State; got != contract.SyncIdle {
		t.Fatalf("without a socket the report says %s", got)
	}
	h.r.SetState(contract.ConnReady)
	h.advanceUntil("the report of the pause", 250*time.Millisecond, 10*time.Second, func() bool {
		st := lastReport(h)
		return st.State == contract.SyncPaused && st.PausedUntil != nil && *st.PausedUntil == until
	})
}

// stream.md §7.6: a report stays under what the router takes, and still says how many files were refused.
func TestALongReportFits(t *testing.T) {
	name := strings.Repeat("\n", 4000)
	count := int64(500)
	st := contract.DeviceRuntimeStatus{}
	for i := range 4 {
		ns := contract.NamespaceSyncStatus{Namespace: fmt.Sprint("spc_", i), State: contract.SyncError, SyncDetails: contract.SyncDetails{ProblemCount: &count}}
		for j := range contract.SyncProblemsMax {
			ns.Problems = append(ns.Problems, contract.SyncProblem{Path: fmt.Sprint(j, name), Code: contract.CodeTooLarge, Since: int64(j)})
		}
		st.Sync.Namespaces = append(st.Sync.Namespaces, ns)
	}
	for i := range 40 {
		st.Warnings = append(st.Warnings, contract.Warning{Code: contract.WarnInvalidName, Message: fmt.Sprint(i, name)})
	}
	fitReport(&st)
	b, err := json.Marshal(&contract.DeviceStatusMsg{Status: st})
	if err != nil || len(b) >= contract.EventPayloadMaxBytes {
		t.Fatalf("%d bytes, %v", len(b), err)
	}
	for _, ns := range st.Sync.Namespaces {
		if *ns.ProblemCount != count {
			t.Fatalf("%s says %d refused files", ns.Namespace, *ns.ProblemCount)
		}
	}
	if len(st.Warnings) == 0 || !strings.HasPrefix(st.Warnings[0].Message, "0") {
		t.Fatalf("%d warnings, and the first ones are not there", len(st.Warnings))
	}
}
