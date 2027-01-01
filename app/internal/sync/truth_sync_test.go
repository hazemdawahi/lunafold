package sync

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

func (r *retryRig) now() contract.NamespaceSyncStatus { return r.d.s.Status()[0] }

// hook changes the hooks of the device's storage.
func (d *device) hook(set func(st *testStorage)) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	set(d.st)
}

// wantCounts fails unless the status has this state and these counts.
func wantCounts(t *testing.T, when string, st contract.NamespaceSyncStatus, state contract.SyncState, up, down int64) {
	t.Helper()
	if st.State != state || st.PendingUploads != up || st.PendingDownloads != down {
		t.Fatalf("%s: %s with %d to send and %d to get, want %s, %d and %d", when, st.State, st.PendingUploads, st.PendingDownloads, state, up, down)
	}
}

// refuseFile has the router refuse every commit with a change at p until the answer is called.
func (d *device) refuseFile(p string) (lift func()) {
	d.hook(func(st *testStorage) {
		st.onCommit = func(req contract.CommitRequest) error {
			if slices.Contains(requestPaths(req), p) {
				return contract.NewError(contract.CodeForbidden, "").WithDetails(map[string]any{"path": p})
			}
			return nil
		}
	})
	return func() { d.hook(func(st *testStorage) { st.onCommit = nil }) }
}

func TestSyncCountsAnUploadInFlight(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"old.txt": "old"}))
	wantCounts(t, "before", r.now(), contract.SyncIdle, 0, 0)
	var sending, answered contract.NamespaceSyncStatus
	var paths []string
	r.d.hook(func(st *testStorage) {
		st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
			sending, paths = r.now(), r.d.s.PendingPaths(testNS)
			return nil
		}
		st.onCommitted = func(contract.CommitRequest, contract.CommitResult) { answered = r.now() }
	})
	r.edit("a.txt", "one")
	r.edit("b.txt", "two")
	r.until("both files at the hub", 50*time.Millisecond, time.Minute, func() bool { return r.committed("a.txt") && r.committed("b.txt") })
	wantCounts(t, "while the first byte is on its way", sending, contract.SyncSyncing, 2, 0)
	if !slices.Equal(paths, []string{"a.txt", "b.txt"}) || sending.OldestPendingAt == nil {
		t.Fatalf("pending %v since %v", paths, sending.OldestPendingAt)
	}
	wantCounts(t, "before the answer came", answered, contract.SyncSyncing, 2, 0)
	wantCounts(t, "after it", r.now(), contract.SyncIdle, 0, 0)
	if st := r.now(); st.OldestPendingAt != nil {
		t.Fatalf("nothing waits, but since %d", *st.OldestPendingAt)
	}
}

func TestSyncPendingSurvivesAScanElsewhere(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"a/held.txt": "v0", "a/gone.txt": "v0", "b/free.txt": "v0"}))
	r.pause()
	other := r.c.base.As("dev_other", "Other")
	var locks []string
	for _, p := range []string{"a/held.txt", "a/gone.txt"} {
		l, err := other.AcquireLock(r.ctx, testNS, contract.CreateLockRequest{Path: p, Reason: contract.LockReasonUser})
		if err != nil {
			t.Fatal(err)
		}
		locks = append(locks, l.LockID)
	}
	r.edit("a/held.txt", "waits for the lock")
	r.d.remove("a/gone.txt")
	r.e.notify([]string{"a/gone.txt"}, false)
	r.advance(time.Second, 100*time.Millisecond)
	wantCounts(t, "with a lock on both", r.now(), contract.SyncSyncing, 2, 0)
	since := *r.now().OldestPendingAt

	var during contract.NamespaceSyncStatus
	r.d.hook(func(st *testStorage) {
		st.onCommitted = func(contract.CommitRequest, contract.CommitResult) { during = r.now() }
	})
	r.edit("b/free.txt", "goes up")
	r.until("the free file at the hub", 50*time.Millisecond, time.Minute, func() bool { return r.c.remoteContent("b/free.txt") == "goes up" })
	wantCounts(t, "while another folder is sent", during, contract.SyncSyncing, 3, 0)
	wantCounts(t, "after it", r.now(), contract.SyncSyncing, 2, 0)
	if got := r.d.s.PendingPaths(testNS); !slices.Equal(got, []string{"a/gone.txt", "a/held.txt"}) || *r.now().OldestPendingAt != since {
		t.Fatalf("pending %v since %d, want both since %d", got, *r.now().OldestPendingAt, since)
	}
	r.edit("b/new.txt", "nothing to do with it")
	r.d.write("a/gone.txt", "made again")
	r.e.notify([]string{"a/gone.txt"}, false)
	r.advance(time.Second, 100*time.Millisecond)
	wantCounts(t, "with the deleted file made again", r.now(), contract.SyncSyncing, 2, 0)

	for _, id := range locks {
		if err := other.ReleaseLock(r.ctx, testNS, id, false); err != nil {
			t.Fatal(err)
		}
	}
	r.d.s.OnLockChanged(contract.LockChangedMsg{Namespace: testNS, Path: "a/held.txt"})
	r.d.s.OnLockChanged(contract.LockChangedMsg{Namespace: testNS, Path: "a/gone.txt"})
	r.until("nothing left", time.Second, 5*time.Minute, func() bool { return r.now().State == contract.SyncIdle })
	wantCounts(t, "at the end", r.now(), contract.SyncIdle, 0, 0)
	if r.c.remoteContent("a/held.txt") != "waits for the lock" || r.c.remoteContent("a/gone.txt") != "made again" {
		t.Fatal("idle with a file that is not at the hub")
	}
}

// What waits and then may not go up any more is not owed.
// A folder became a file on another machine, and its commit came while an edit of a file in the folder went up. The edit is in the copy, and
// nothing waits any more: the small look after the refusal says so. Before, only a full look did, an hour later.
func TestSyncPendingEndsWhereAFolderBecameAFile(t *testing.T) {
	_, a, b := syncedPair(t, map[string]string{"docs/a.txt": "0\n", "docs/b.txt": "0\n"})
	var once gosync.Once
	b.st.mu.Lock()
	b.st.onCommit = func(contract.CommitRequest) error {
		once.Do(func() {
			a.remove("docs")
			a.write("docs", "a file now\n")
			a.flush()
		})
		return nil
	}
	b.st.mu.Unlock()
	b.write("docs/a.txt", "of b\n")
	b.flush()
	eventually(t, 30*time.Second, "nothing waits", func() bool {
		st := b.s.Status()[0]
		return st.State == contract.SyncIdle && st.PendingUploads == 0
	})
	b.mustRead("docs", "a file now\n")
	names, err := filepath.Glob(b.abs("docs (conflict from Beta *)/a.txt"))
	if err != nil || len(names) != 1 {
		t.Fatalf("the edit is not beside it: %q %v", names, err)
	}
	if got, err := os.ReadFile(names[0]); string(got) != "of b\n" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestSyncPendingEndsWhenAFileIsIgnored(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"keep.txt": "k"}))
	lift := r.d.refuseFile("big.log")
	defer lift()
	r.edit("big.log", "refused")
	r.until("the refusal", 50*time.Millisecond, time.Minute, func() bool { return len(r.now().Problems) == 1 })
	r.edit(".gitignore", "*.log\n")
	r.until("nothing left", time.Second, 5*time.Minute, func() bool { return r.now().State == contract.SyncIdle })
	if st := r.now(); st.PendingUploads != 0 || st.LastError != nil || len(st.Problems) != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestSyncCountsRemoteChangesNotYetApplied(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"old.txt": "old"}))
	r.settle()
	var puts []contract.Change
	for i := range 3 {
		puts = append(puts, r.c.fileChange(fmt.Sprintf("new%d.txt", i), fmt.Sprintf("content %d", i), contract.BaseAbsent()))
	}
	head := r.c.commitAs("dev_other", "Other", puts...).Seq
	var mu gosync.Mutex
	var asked, got []contract.NamespaceSyncStatus
	r.d.hook(func(st *testStorage) {
		st.onAsk = func() error {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, r.now())
			return nil
		}
		st.onGetBlob = func(string) error {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, r.now())
			return nil
		}
	})
	r.d.s.OnHead(testNS, head)
	r.until("the files here", 50*time.Millisecond, time.Minute, func() bool { return r.d.exists("new2.txt") && r.now().AppliedSeq == head })
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 || got[0].PendingDownloads != 3 {
		t.Fatalf("%d files were read, the first with %d to get", len(got), got[0].PendingDownloads)
	}
	for _, st := range append(asked, got...) {
		if st.State != contract.SyncSyncing || st.PendingDownloads < 1 || st.PendingDownloads > 3 {
			t.Fatalf("on the way: %s with %d to get", st.State, st.PendingDownloads)
		}
	}
	wantCounts(t, "at the end", r.now(), contract.SyncIdle, 0, 0)
}

func TestSyncFinalErrorStaysInStatus(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"dir/old.txt": "old"}))
	lift := r.d.refuseFile("bad.txt")
	r.edit("bad.txt", "refused")
	r.until("the refusal", 50*time.Millisecond, time.Minute, func() bool { return len(r.now().Problems) == 1 })
	since := r.now().Problems[0].Since
	check := func(when string) {
		t.Helper()
		st := r.now()
		if st.State != contract.SyncError || st.LastError == nil || st.LastError.Code != contract.CodeForbidden || st.PendingUploads != 1 {
			t.Fatalf("%s: %+v", when, st)
		}
		if p := st.Problems; len(p) != 1 || p[0].Path != "bad.txt" || p[0].Code != contract.CodeForbidden || p[0].Since != since || p[0].RetryAt == nil || *st.ProblemCount != 1 {
			t.Fatalf("%s: problems %+v", when, p)
		}
	}
	check("at once")
	r.e.notify([]string{"dir"}, false) // a look elsewhere that finds nothing
	r.advance(2*time.Second, 100*time.Millisecond)
	check("after a look elsewhere")
	seq := r.c.commitAs("dev_other", "Other", r.c.fileChange("theirs.txt", "from there", contract.BaseAbsent())).Seq
	r.d.s.OnHead(testNS, seq)
	r.until("the other device's file", 100*time.Millisecond, time.Minute, func() bool { return r.d.exists("theirs.txt") && r.now().PendingDownloads == 0 })
	check("after a pull")

	// The refused file gets another name: only that one is left, and it goes up.
	if err := os.Rename(r.d.abs("bad.txt"), r.d.abs("good.txt")); err != nil {
		t.Fatal(err)
	}
	r.e.notify([]string{"bad.txt", "good.txt"}, false)
	r.until("the renamed file at the hub", 100*time.Millisecond, time.Minute, func() bool { return r.committed("good.txt") })
	r.until("level", time.Second, time.Minute, func() bool { return r.now().State == contract.SyncIdle })
	if st := r.now(); st.LastError != nil || st.Problems != nil || st.ProblemCount != nil {
		t.Fatalf("after the rename: %+v", st)
	}
	lift()
}

func TestSyncRefusedUploadIsTriedAgain(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"old.txt": "old"}))
	lift := r.d.refuseFile("bad.txt")
	first := len(r.d.st.requests())
	tries := func() int { return len(r.d.st.requests()) - first }
	want := func(when string, n int) {
		t.Helper()
		if tries() != n {
			t.Fatalf("%s: tried %d times, want %d", when, tries(), n)
		}
	}
	const text = "refused for now"
	sent := r.d.st.uploaded()
	r.edit("bad.txt", text)
	r.until("the refusal", 50*time.Millisecond, time.Minute, func() bool { return len(r.now().Problems) == 1 })
	want("at first", 1)
	checks := r.d.st.missingChecks()
	r.advance(14*time.Minute, 30*time.Second)
	want("after 14 minutes", 1)
	r.advance(2*time.Minute, 30*time.Second)
	want("after 16 minutes", 2)
	if r.d.st.missingChecks() == checks {
		t.Fatal("tried again without asking which pieces the hub has")
	}
	r.advance(28*time.Minute, 30*time.Second)
	want("after 44 minutes", 2)
	r.advance(3*time.Minute, 30*time.Second)
	want("after 47 minutes", 3)
	n := tries()
	r.d.router.SetState(contract.ConnDisconnected)
	r.d.router.SetState(contract.ConnReady)
	r.settle()
	if tries() <= n {
		t.Fatal("a new connection did not try again")
	}
	n = tries()
	r.d.s.SettingsChanged()
	r.settle()
	if tries() <= n {
		t.Fatal("a new limit did not try again")
	}
	n = tries()
	if err := r.d.s.Rescan(r.ctx, testNS); !contract.IsCode(err, contract.CodeForbidden) {
		t.Fatalf("Rescan: %v", err)
	}
	if tries() <= n {
		t.Fatal("a rescan did not try again")
	}
	if got := r.d.st.uploaded() - sent; got != int64(len(text)) {
		t.Fatalf("%d bytes went up, want each once: %d", got, len(text))
	}
	lift()
	r.edit("bad.txt", "another version")
	r.until("the new version at the hub", 100*time.Millisecond, time.Minute, func() bool { return r.committed("bad.txt") })
	r.until("level", time.Second, time.Minute, func() bool { return r.now().State == contract.SyncIdle })
	if st := r.now(); st.LastError != nil || st.Problems != nil {
		t.Fatalf("at the end: %+v", st)
	}
}

// What was refused together with another file goes up once that one is out of the way, and a refused delete keeps its age.
func TestSyncWhatWaitedBehindARefusalGoes(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"a/old.txt": "old", "b/old.txt": "old"}))
	lift := r.d.refuseFile("a/bad.txt")
	r.d.write("b/good.txt", "good")
	r.d.write("a/bad.txt", "bad")
	r.e.notify([]string{"a/bad.txt", "b/good.txt"}, false)
	r.until("the refusal", 50*time.Millisecond, time.Minute, func() bool { return len(r.now().Problems) == 1 })
	wantCounts(t, "with the refusal", r.now(), contract.SyncError, 2, 0)
	r.d.remove("a/bad.txt")
	r.e.notify([]string{"a/bad.txt"}, false)
	r.until("the other file at the hub", time.Second, time.Minute, func() bool { return r.committed("b/good.txt") && r.now().State == contract.SyncIdle })
	lift()

	lift = r.d.refuseFile("a/old.txt")
	defer lift()
	r.d.remove("a/old.txt")
	r.e.notify([]string{"a/old.txt"}, false)
	r.until("the refused delete", 50*time.Millisecond, time.Minute, func() bool { return len(r.now().Problems) == 1 })
	since, tries := r.now().Problems[0].Since, len(r.d.st.requests())
	r.advance(16*time.Minute, 30*time.Second)
	if p := r.now().Problems; len(p) != 1 || p[0].Since != since || len(r.d.st.requests()) != tries+1 {
		t.Fatalf("problems %+v since %d, tried %d times more", p, since, len(r.d.st.requests())-tries)
	}
}

// asksNothing counts the requests from now on.
func (d *device) asksNothing() (asked *atomic.Int64) {
	asked = new(atomic.Int64)
	d.hook(func(st *testStorage) { st.onAsk = func() error { asked.Add(1); return nil } })
	return asked
}

// A pause can come between an upload and the read of the hub's list that has it. What this device sent itself is nothing to get.
func TestAPauseRightAfterAnUploadHasNothingToGet(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	r.d.hook(func(st *testStorage) {
		st.onCommitted = func(contract.CommitRequest, contract.CommitResult) {
			r.d.s.Pause(testNS, string(contract.SyncPauseUser), time.Time{})
		}
	})
	r.d.write("mine.txt", "mine")
	_ = r.d.s.Rescan(r.ctx, testNS)
	r.settle()
	wantCounts(t, "in the pause", r.now(), contract.SyncPaused, 0, 0)
	r.d.hook(func(st *testStorage) { st.onCommitted = nil })
	r.d.restart()
	r.e = r.d.s.engine(testNS)
	r.settle()
	wantCounts(t, "after a restart", r.now(), contract.SyncPaused, 0, 0)

	r.d.s.Resume(testNS)
	r.until("level", time.Second, time.Minute, func() bool { return r.now().State == contract.SyncIdle })
}

func TestSyncPauseSurvivesARestartAndEnds(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"old.txt": "old"}))
	until := r.clk.Now().Add(time.Hour)
	r.d.s.Pause(testNS, string(contract.SyncPauseUser), until)
	r.settle()
	asked := r.d.asksNothing()
	paused := func(when string, end *time.Time) {
		t.Helper()
		r.e = r.d.s.engine(testNS)
		r.settle()
		st := r.now()
		if st.State != contract.SyncPaused || st.PausedReason != contract.SyncPauseUser || (st.PausedUntil == nil) != (end == nil) ||
			end != nil && *st.PausedUntil != end.UnixMilli() {
			t.Fatalf("%s: %+v", when, st)
		}
	}
	paused("at once", &until)
	r.d.write("while-off.txt", "written while it was off")
	r.d.restart()
	paused("after a restart", &until)
	r.edit("new.txt", "waits")
	r.advance(time.Minute, 10*time.Second)
	paused("later", &until)
	if n := asked.Load(); n != 0 {
		t.Fatalf("%d requests in a pause", n)
	}
	wantCounts(t, "in the pause", r.now(), contract.SyncPaused, 2, 0)
	r.clk.Advance(8 * time.Hour) // the computer slept past the end
	r.until("both files at the hub", time.Second, 5*time.Minute, func() bool { return r.committed("new.txt") && r.committed("while-off.txt") })
	r.until("level", time.Second, time.Minute, func() bool { return r.now().State == contract.SyncIdle })

	r.d.s.Pause(testNS, string(contract.SyncPauseUser), time.Time{})
	r.d.restart()
	paused("without an end", nil)
	r.clk.Advance(48 * time.Hour)
	paused("two days later", nil)
	r.d.s.Resume(testNS)
	r.settle()
	r.d.restart()
	r.e = r.d.s.engine(testNS)
	r.settle()
	if st := r.now(); st.State == contract.SyncPaused || st.PausedReason != "" {
		t.Fatalf("a pause that was ended came back: %+v", st)
	}
}

func TestSyncCountsWhilePaused(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"a.txt": "a", "b.txt": "b", "d/c.txt": "c", "d/e.txt": "e"}))
	r.pause()
	r.d.s.Pause(testNS, string(contract.SyncPauseUser), time.Time{})
	r.settle()
	asked := r.d.asksNothing()
	count := func(when string, n int64) {
		t.Helper()
		r.until(when, 50*time.Millisecond, time.Minute, func() bool { return r.now().PendingUploads == n })
		if st := r.now(); st.State != contract.SyncPaused {
			t.Fatalf("%s: %s", when, st.State)
		}
	}
	r.edit("a.txt", "changed")
	count("one changed file", 1)
	r.edit("new.txt", "new")
	count("and a new one", 2)
	r.d.remove("d")
	r.e.notify([]string{"d"}, false)
	count("and a deleted folder", 3)
	r.edit("a.txt", "a")
	count("with the first one as it was", 2)
	r.d.remove("new.txt")
	r.e.notify([]string{"new.txt"}, false)
	count("without the new one", 1)
	if _, err := r.d.s.Flush(r.ctx, testNS); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("Flush in a pause: %v", err)
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("%d requests in a pause", n)
	}
	r.d.s.Resume(testNS)
	r.until("the delete at the hub", time.Second, 5*time.Minute, func() bool { return !r.committed("d/c.txt") && r.now().State == contract.SyncIdle })
	wantCounts(t, "after it", r.now(), contract.SyncIdle, 0, 0)
	if r.c.remoteContent("a.txt") != "a" || r.committed("new.txt") {
		t.Fatal("the hub got what was taken back in the pause")
	}
}

func TestLastSyncAtNeedsTheHub(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"a.txt": "a"}))
	r.settle()
	last := func() time.Time { return time.UnixMilli(*r.now().LastSyncAt) }
	r.advance(time.Minute, 10*time.Second)
	at := r.clk.Now()
	if !last().Equal(at.Truncate(time.Millisecond)) {
		t.Fatalf("connected and level at %v, but the last sync is %v", at, last())
	}
	down := func() error { return routerDown() }
	r.d.hook(func(st *testStorage) { st.onAsk = down })
	r.d.router.SetState(contract.ConnDisconnected)
	r.advance(10*time.Minute, time.Minute)
	if !last().Equal(at.Truncate(time.Millisecond)) {
		t.Fatalf("the last sync moved to %v without a connection since %v", last(), at)
	}
	r.edit("a.txt", "changed while away")
	r.advance(time.Minute, 10*time.Second)
	r.d.restart()
	r.e = r.d.s.engine(testNS)
	if !last().Equal(at.Truncate(time.Millisecond)) {
		t.Fatalf("after a restart the last sync is %v, want %v", last(), at)
	}
	r.d.hook(func(st *testStorage) { st.onAsk = nil })
	r.d.router.SetState(contract.ConnReady)
	r.until("level", time.Second, 5*time.Minute, func() bool { return r.now().State == contract.SyncIdle })
	if !last().Equal(r.clk.Now().Truncate(time.Millisecond)) || r.c.remoteContent("a.txt") != "changed while away" {
		t.Fatalf("level again at %v, but the last sync is %v", r.clk.Now(), last())
	}
	l, err := r.c.base.As("dev_other", "Other").AcquireLock(r.ctx, testNS, contract.CreateLockRequest{Path: "a.txt", Reason: contract.LockReasonUser})
	if err != nil {
		t.Fatal(err)
	}
	r.pause()
	r.edit("a.txt", "waits for a lock "+l.LockID)
	r.until("the file to wait", 100*time.Millisecond, time.Minute, func() bool { return r.now().PendingUploads == 1 })
	at = last()
	r.advance(5*time.Minute, time.Minute)
	if !last().Equal(at) {
		t.Fatal("the last sync moved with a file that is not at the hub")
	}
}

func TestLeaseLostWarningEndsWithItsCopies(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"proj/a.txt": "v0", "proj/b.txt": "v0"})
	c.base.SetSessionLease("6f1c2a9e-7d3b-4c2b-8f00-5a6b7c8d9e0f", 2, b.id, a.id, a.id)
	lastAck := time.Now().Add(-time.Second)
	b.write("proj/a.txt", "new holder")
	b.write("proj/b.txt", "new holder")
	b.flush()
	a.write("proj/a.txt", "edited after the loss")
	a.write("proj/b.txt", "edited after the loss")
	a.lost("proj", lastAck, time.Now())
	a.flush()
	a.rescan()
	if n := len(a.warnings(contract.WarnLeaseLostEdits)); n != 1 {
		t.Fatalf("%d warnings after the loss", n)
	}
	one, _ := c.conflictCopy("proj/a.txt", "Alpha")
	two, _ := c.conflictCopy("proj/b.txt", "Alpha")
	a.remove(one)
	a.rescan()
	if len(a.warnings(contract.WarnLeaseLostEdits)) != 1 {
		t.Fatal("the warning went while one of its copies is there")
	}
	if err := os.Rename(a.abs(two), a.abs("proj/b-mine.txt")); err != nil {
		t.Fatal(err)
	}
	a.rescan()
	if w := a.warnings(contract.WarnLeaseLostEdits); len(w) != 0 {
		t.Fatalf("the warning outlives its copies: %+v", w)
	}
}

func TestGitdirWarningEndsWithItsCause(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.write("keep.txt", "k") // the folder is never empty
	for _, tc := range []struct {
		name string
		end  func(p string)
	}{
		{"the file is deleted", func(p string) { a.remove(p) }},
		{"the file points inside it", func(p string) { a.write(p, "gitdir: ../.git/worktrees/w\n") }},
	} {
		a.write("w/.git", "gitdir: /var/empty/elsewhere/.git\n")
		a.flush()
		b.apply()
		if n := len(b.warnings(contract.WarnGitdirOutsideSpace)); n != 1 {
			t.Fatalf("%s: %d warnings before", tc.name, n)
		}
		tc.end("w/.git")
		a.flush()
		b.apply()
		if w := b.warnings(contract.WarnGitdirOutsideSpace); len(w) != 0 {
			t.Fatalf("%s: %+v", tc.name, w)
		}
		a.remove("w")
		a.flush()
		b.apply()
	}
}

func TestSyncTooLargeWarningHasItsSize(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	if err := os.WriteFile(a.abs("ckpt.bin"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := grow(a.abs("ckpt.bin"), contract.MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	a.flush()
	w := a.warnings(contract.WarnInvalidName)
	if len(w) != 1 || w[0].Details["bytes"] != int64(contract.MaxFileBytes+1) {
		t.Fatalf("warnings %+v", w)
	}
	if st := a.s.Status()[0]; st.State != contract.SyncIdle || st.PendingUploads != 0 || st.Problems != nil {
		t.Fatalf("a file that a warning names counts as well: %+v", st)
	}
	// Its line goes with the file, at the next look at its folder, and a line whose file is still there stays.
	if err := os.WriteFile(a.abs("other.bin"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := grow(a.abs("other.bin"), contract.MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	a.flush()
	some := func() int {
		a.onEngine(func(_ context.Context, e *engine) error { _, err := e.look(false, []string{""}); return err })
		return len(a.warnings(contract.WarnInvalidName))
	}
	if n := some(); n != 2 {
		t.Fatalf("%d warnings, want one for each file: %+v", n, a.warnings(contract.WarnInvalidName))
	}
	if err := os.Remove(a.abs("ckpt.bin")); err != nil {
		t.Fatal(err)
	}
	if n := some(); n != 1 || a.warnings(contract.WarnInvalidName)[0].Details["path"] == "ckpt.bin" {
		t.Fatalf("warnings after the big file went: %+v", a.warnings(contract.WarnInvalidName))
	}
}

// A commit whose answer was lost comes back in the feed: it is neither sent nor counted for ever.
func TestSyncCommitWhoseAnswerWasLostIsPaid(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"a.txt": "a"}))
	var lost atomic.Bool
	r.d.hook(func(st *testStorage) {
		st.onCommitCtx = func(ctx context.Context, req contract.CommitRequest) error {
			if lost.Swap(true) {
				return nil
			}
			if _, err := st.Storage.Commit(ctx, testNS, req); err != nil {
				return err
			}
			return routerDown()
		}
	})
	r.edit("b.txt", "b")
	r.until("the lost answer", 50*time.Millisecond, time.Minute, func() bool { return r.failed() })
	if st := r.now(); st.State != contract.SyncError || st.PendingUploads > 1 || st.PendingDownloads != 0 { // the feed may have told by now
		t.Fatalf("without the answer: %s with %d to send and %d to get", st.State, st.PendingUploads, st.PendingDownloads)
	}
	r.d.s.OnHead(testNS, r.c.base.Head(testNS))
	r.until("level", time.Second, 5*time.Minute, func() bool { return r.now().State == contract.SyncIdle })
	wantCounts(t, "at the end", r.now(), contract.SyncIdle, 0, 0)
	if got := r.c.remotePaths(""); !slices.Equal(got, []string{"a.txt", "b.txt"}) {
		t.Fatalf("the hub has %v", got)
	}
}

// OnStatus runs outside every lock, only for something new, and for counts alone once a second.
func TestSyncTellsWhatChanged(t *testing.T) {
	var s atomic.Pointer[Syncer]
	var mu gosync.Mutex
	var told []contract.NamespaceSyncStatus
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"old.txt": "old"}), func(c *deviceConfig) {
		c.onStatus = func(ns string) {
			if s := s.Load(); s != nil && ns == testNS {
				st := s.Status() // each of these takes the locks that nobody may hold now
				s.Report()
				s.PendingPaths(ns)
				mu.Lock()
				defer mu.Unlock()
				told = append(told, st...)
			}
		}
	})
	s.Store(r.d.s)
	r.advance(2*time.Second, time.Second)
	take := func() []contract.NamespaceSyncStatus {
		mu.Lock()
		defer mu.Unlock()
		out := told
		told = nil
		return out
	}
	take()
	r.advance(10*time.Second, time.Second)
	if got := take(); len(got) != 0 {
		t.Fatalf("told %d times of nothing: %+v", len(got), got[0])
	}
	const files = 300 // three commits
	var names []string
	for i := range files {
		names = append(names, fmt.Sprintf("new%03d.txt", i))
		r.d.write(names[i], names[i])
	}
	r.e.notify(names, false)
	r.clk.Advance(time.Second)
	r.settle()
	got := take()
	if len(got) == 0 || got[0].State != contract.SyncSyncing || got[len(got)-1].State != contract.SyncIdle {
		t.Fatalf("told %d times, want syncing first and idle last: %+v", len(got), got)
	}
	if len(got) > 4 { // the clock stands: only a change of the state is told at once
		t.Fatalf("told %d times within one second", len(got))
	}
	if n := r.now().PendingUploads; n != 0 {
		t.Fatalf("%d left", n)
	}
}

// A clock that is set back neither stretches a pause nor puts a change into the future.
func TestSyncClockSetBack(t *testing.T) {
	clk := &wallClock{Clock: fakes.NewClock(time.Now())}
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop, withClock(clk), withFiles(map[string]string{"a.txt": "a"}))
	d.settle()
	d.s.Pause(testNS, string(contract.SyncPauseUser), clk.Now().Add(time.Hour))
	d.write("b.txt", "waits")
	d.s.engine(testNS).notify([]string{"b.txt"}, false)
	clk.Advance(time.Minute)
	d.settle()
	if st := d.s.Status()[0]; st.PendingUploads != 1 {
		t.Fatalf("before: %+v", st)
	}
	clk.back.Store(int64(5 * time.Hour))
	if at := d.s.Status()[0].OldestPendingAt; at == nil || *at > clk.Now().UnixMilli() {
		t.Fatalf("waits since %v, a time to come", at)
	}
	clk.back.Store(0)
	clk.Advance(time.Hour)
	d.settle()
	if st := d.s.Status()[0]; st.State == contract.SyncPaused {
		t.Fatalf("the pause goes on: %+v", st)
	}
}

// wallClock is a clock that can be set back.
type wallClock struct {
	*fakes.Clock
	back atomic.Int64
}

func (c *wallClock) Now() time.Time { return c.Clock.Now().Add(-time.Duration(c.back.Load())) }

// here is what the device's folder holds: each file with its text, each folder with a slash.
func (d *device) here() map[string]string {
	out := map[string]string{}
	err := filepath.WalkDir(d.root, func(name string, ent fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(d.root, name)
		if rel = filepath.ToSlash(rel); err != nil || rel == "." {
			return err
		}
		if ent.IsDir() {
			out[rel] = "/"
			return nil
		}
		text, err := os.ReadFile(name)
		out[rel] = string(text)
		return err
	})
	if err != nil {
		d.t.Fatal(err)
	}
	return out
}

// there is what the hub holds, in the words of here.
func (c *cluster) there() map[string]string {
	out := map[string]string{}
	for _, p := range c.remotePaths("") {
		if out[p] = "/"; c.mustEntry(p).Kind == contract.EntryFile {
			out[p] = c.remoteContent(p)
		}
	}
	return out
}

// differs says where the two differ, "" when they do not.
func differs(here, there map[string]string) string {
	var out []string
	for p := range maps.Keys(here) {
		if text, ok := there[p]; !ok || text != here[p] {
			out = append(out, fmt.Sprintf("%s: here %q, hub %q (%v)", p, here[p], text, ok))
		}
	}
	for p := range there {
		if _, ok := here[p]; !ok {
			out = append(out, p+": only at the hub")
		}
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}

// Whenever a connected device that heard the newest position says idle, its folder is what the hub has, and whatever happened,
// both say so in the end.
func TestSyncIdleIsTrue(t *testing.T) {
	seeds := 200
	if testing.Short() {
		seeds = 40
	}
	for seed := firstSeed(); seed < firstSeed()+uint64(seeds); seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			newTruthStory(t, seed).run()
		})
	}
}

type truthStory struct {
	t     *testing.T
	rnd   *rand.Rand
	c     *cluster
	clk   *fakes.Clock
	devs  []*device
	cut   [2]bool
	heard int64                // the newest position that both were told of
	bad   [2]string            // the path whose changes the router refuses
	locks map[string]string    // path to lock id, of a third device
	other *fakes.Storage       // that device
	said  []string             // what happened, for a failure
	names []string             // the names that the story uses
	level [2]map[string]string // the hub when the line was cut
}

func newTruthStory(t *testing.T, seed uint64) *truthStory {
	s := &truthStory{t: t, rnd: rand.New(rand.NewPCG(seed, 1)), c: newCluster(t), clk: fakes.NewClock(time.Now()), locks: map[string]string{},
		names: []string{"a.txt", "b.txt", "d/a.txt", "d/b.txt", "d/e/c.txt", "f/a.txt"}}
	s.other = s.c.base.As("dev_other", "Other")
	files := map[string]string{"a.txt": "0", "d/a.txt": "0", "d/e/c.txt": "0", "f/a.txt": "0"}
	s.devs = []*device{s.c.device("Alpha", contract.DeviceLaptop, withClock(s.clk), withFiles(files)),
		s.c.device("Beta", contract.DeviceLaptop, withClock(s.clk))}
	return s
}

// settle lets both devices do all that they can do now, and tells each of the newest position. A device looks at what changed
// once the folder has come to rest for a debounce.
func (s *truthStory) settle() {
	s.clk.Advance(time.Second)
	for head := int64(-1); head != s.c.base.Head(testNS); {
		head = s.c.base.Head(testNS)
		s.heard = head
		for i, d := range s.devs {
			if !s.cut[i] {
				d.s.OnHead(testNS, head)
			}
			d.settle()
		}
	}
}

// check looks at both, and reports whether both say idle.
func (s *truthStory) check() (level bool) {
	s.t.Helper()
	// A device can be at work still when settle ends: what it commits then, the other one has not heard of. So nothing lands
	// while this looks, and nothing has since both were told.
	s.c.landing.Lock()
	for s.c.base.Head(testNS) != s.heard {
		s.c.landing.Unlock()
		s.settle()
		s.c.landing.Lock()
	}
	defer s.c.landing.Unlock()
	level = true
	for i, d := range s.devs {
		st := d.s.Status()[0]
		if st.State != contract.SyncIdle {
			level = false
			continue
		}
		there := s.level[i]
		if !s.cut[i] {
			there = s.c.there()
		}
		if diff := differs(d.here(), there); diff != "" || st.PendingUploads != 0 || st.PendingDownloads != 0 || st.Problems != nil {
			s.t.Fatalf("%s says idle (%d to send, %d to get, problems %v), but %s\nafter %s", d.name, st.PendingUploads, st.PendingDownloads,
				st.Problems, diff, strings.Join(s.said, "; "))
		}
	}
	return level
}

func (s *truthStory) say(format string, args ...any) {
	s.said = append(s.said, fmt.Sprintf(format, args...))
}

// told reports names that changed as the watcher does.
func told(d *device, names ...string) { d.s.engine(testNS).notify(names, false) }

func (s *truthStory) turn(n int) {
	i := s.rnd.IntN(2)
	d, p := s.devs[i], s.names[s.rnd.IntN(len(s.names))]
	switch k := s.rnd.IntN(20); {
	case k < 6:
		s.say("%s writes %s", d.name, p)
		if info, err := os.Lstat(d.abs(parentOf(p))); err == nil && !info.IsDir() {
			return
		}
		d.write(p, fmt.Sprintf("%s %d", d.name, n))
		told(d, p)
	case k < 8:
		s.say("%s deletes %s", d.name, p)
		if d.exists(p) {
			d.remove(p)
			told(d, p)
		}
	case k == 8:
		to := s.names[s.rnd.IntN(len(s.names))]
		s.say("%s moves %s to %s", d.name, p, to)
		if d.exists(p) && d.exists(filepath.Dir(to)) && to != p {
			if err := renameDir(d.abs(p), d.abs(to)); err != nil {
				s.t.Fatal(err)
			}
			told(d, p, to)
		}
	case k == 9:
		s.say("somebody locks %s", p)
		if s.locks[p] == "" && s.c.exists(p) {
			l, err := s.other.AcquireLock(context.Background(), testNS, contract.CreateLockRequest{Path: p, Reason: contract.LockReasonUser})
			if err != nil {
				s.t.Fatal(err)
			}
			s.locks[p] = l.LockID
		}
	case k == 10:
		s.unlock()
	case k == 11:
		s.say("the hub refuses %s of %s", p, d.name)
		s.bad[i] = p
		d.refuseFile(p)
	case k == 12:
		s.allow(i)
	case k == 13:
		s.say("%s's next commit fails", d.name)
		d.st.Storage.FailNext("Commit", routerDown())
	case k == 14:
		s.line(i, false)
	case k == 15:
		s.line(i, true)
	case k == 16:
		s.say("%s starts again", d.name)
		d.restart()
	default:
		by := time.Duration(1+s.rnd.IntN(90)) * time.Second
		if s.rnd.IntN(5) == 0 {
			by *= 20
		}
		s.say("%v pass", by)
		s.clk.Advance(by)
	}
}

func (c *cluster) exists(p string) bool { _, ok := c.entry(p); return ok }

func (s *truthStory) unlock() {
	for _, p := range slices.Sorted(maps.Keys(s.locks)) {
		s.say("%s is free", p)
		if err := s.other.ReleaseLock(context.Background(), testNS, s.locks[p], false); err != nil && !contract.IsCode(err, contract.CodeNotFound) {
			s.t.Fatal(err)
		}
		for i, d := range s.devs {
			if !s.cut[i] {
				d.s.OnLockChanged(contract.LockChangedMsg{Namespace: testNS, Path: p})
			}
		}
	}
	clear(s.locks)
}

func (s *truthStory) allow(i int) {
	s.say("the hub takes all of %s", s.devs[i].name)
	s.bad[i] = ""
	s.devs[i].hook(func(st *testStorage) { st.onCommit = nil })
}

// line cuts the line of device i, or puts it back.
func (s *truthStory) line(i int, on bool) {
	d := s.devs[i]
	if s.cut[i] != on {
		return
	}
	s.cut[i] = !on
	s.say("%s's line is on: %v", d.name, on)
	if on {
		d.hook(func(st *testStorage) { st.onAsk = nil })
		w, _ := d.router.Welcome()
		w.Heads = map[string]int64{testNS: s.c.base.Head(testNS)}
		d.router.SetWelcome(w)
		d.router.SetState(contract.ConnReady)
		return
	}
	s.c.landing.Lock()
	s.level[i] = s.c.there()
	s.c.landing.Unlock()
	d.hook(func(st *testStorage) { st.onAsk = routerDown })
	d.router.SetState(contract.ConnDisconnected)
}

func (s *truthStory) run() {
	s.settle()
	s.check()
	for n := range 25 {
		s.turn(n)
		if s.rnd.IntN(3) > 0 {
			s.settle()
			s.check()
		}
	}
	s.unlock()
	for i := range s.devs {
		s.allow(i)
		s.line(i, true)
	}
	step := 10 * time.Second
	for end := time.Duration(0); ; end += step {
		if s.settle(); s.check() {
			break
		}
		if end > 2*time.Hour { // a refused file is tried again after an hour at most
			a, b := s.devs[0].s.Status()[0], s.devs[1].s.Status()[0]
			s.t.Fatalf("not level after %v: %+v with %v, and %+v with %v\nafter %s", end, a, s.devs[0].s.PendingPaths(testNS), b,
				s.devs[1].s.PendingPaths(testNS), strings.Join(s.said, "; "))
		}
		if end > 5*time.Minute { // only a refused file is left
			step = 2 * time.Minute
		}
		s.clk.Advance(step)
	}
	if diff := differs(s.devs[0].here(), s.devs[1].here()); diff != "" {
		s.t.Fatalf("both are level, but %s\nafter %s", diff, strings.Join(s.said, "; "))
	}
}

// BenchmarkPublish100k is what one publish costs while 100,000 changes are not at the hub.
//
//	go test -run '^$' -bench Publish100k ./internal/sync/
func BenchmarkPublish100k(b *testing.B) {
	c := newCluster(b)
	d := c.device("Bench", contract.DeviceLaptop)
	d.settle()
	d.onEngine(func(_ context.Context, e *engine) error {
		changes := make([]change, 100_000)
		for i := range changes {
			changes[i] = change{path: fmt.Sprintf("d%03d/f%06d.txt", i%400, i), op: contract.OpPut}
		}
		e.putBack(changes...)
		e.publish()
		b.ReportAllocs()
		for b.Loop() {
			e.publish()
		}
		if up := e.status().PendingUploads; up != int64(len(changes)) {
			b.Fatalf("%d to send", up)
		}
		e.pending = nil
		return nil
	})
}

// A newer position of others is known, and nobody has counted yet what it brings: the 1 is no number to show.
func TestTheStatusKnowsThatNobodyHasCounted(t *testing.T) {
	d := newCluster(t).device("Alpha", contract.DeviceLaptop)
	d.flush()
	d.inEngine(func(e *engine) {
		was := e.head
		e.head = e.known + 380
		e.publish()
		if st := e.status(); st.PendingDownloads != 1 || !st.Counting {
			t.Errorf("before the count: %+v", st)
		}
		e.showApply(1)
		if st := e.status(); st.PendingDownloads != 1 || st.Counting {
			t.Errorf("one comes: %+v", st)
		}
		e.head = was
		e.showApply(0)
		if st := e.status(); st.PendingDownloads != 0 || st.Counting {
			t.Errorf("nothing comes: %+v", st)
		}
	})
}
