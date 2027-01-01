package sync

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Remote changes a device cannot write yet (state.md §8.1, D-320): none of them makes the device
// ask the router for the same bytes again and again.

// readOnly takes the write permission from a folder of d until the test ends. Root is not held
// back by a folder's mode, so the tests that need it skip as root.
func (d *device) readOnly(rel string) {
	d.t.Helper()
	if os.Geteuid() == 0 {
		d.t.Skip("root writes into a folder whatever its mode")
	}
	if err := setWritable(d.abs(rel), false); err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { _ = setWritable(d.abs(rel), true) })
}

// countBlobReads counts the single blob reads of d, those of sha only when sha is set.
func (d *device) countBlobReads(sha string) *atomic.Int64 {
	var n atomic.Int64
	d.st.mu.Lock()
	d.st.onGetBlob = func(got string) error {
		if sha == "" || got == sha {
			n.Add(1)
		}
		return nil
	}
	d.st.mu.Unlock()
	return &n
}

func unsafeWarning(t *testing.T, d *device, path, rule string) contract.Warning {
	t.Helper()
	for _, w := range d.warnings(contract.WarnUnsafePath) {
		if w.Details["path"] == path {
			if w.Details["rule"] != rule {
				t.Fatalf("%s: warning %+v, want rule %q", path, w, rule)
			}
			return w
		}
	}
	t.Fatalf("%s: no unsafe_path warning names %s: %+v", d.name, path, d.report().Warnings)
	return contract.Warning{}
}

// Gap 33 (a): a remote version that found the disk full is asked for once. While the disk stays
// full the device looks at its free space, not at the router; with room again every file arrives.
func TestSyncFullDiskAsksTheRouterOnceUntilSpaceIsFreed(t *testing.T) {
	var free atomic.Int64
	free.Store(1 << 40)
	old := diskFree
	diskFree = func(*localFS) (int64, error) { return free.Load(), nil }
	t.Cleanup(func() { diskFree = old })
	r := newRetryRig(t, contract.DeviceLaptop)
	reads := r.d.countBlobReads("")

	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	free.Store(0)
	var changes []contract.Change
	files := map[string]string{}
	for i := range 5 {
		p, content := fmt.Sprintf("in/f%d.txt", i), fmt.Sprintf("remote file %d", i)
		files[p] = content
		changes = append(changes, r.c.fileChange(p, content, contract.BaseAbsent()))
	}
	res := r.c.commitAs("dev_other", "Other", changes...)
	r.d.s.OnHead(testNS, res.Seq)
	r.settle()
	r.advance(5*time.Minute, time.Second)
	if n := reads.Load(); n > 10 {
		t.Fatalf("%d blob requests in five minutes of a full disk for 5 files, want each once and at most one probe a minute", n)
	}
	if st := r.d.s.Status()[0]; st.LastError == nil || st.LastError.Code != contract.CodeInsufficientStorage || st.PendingDownloads != 5 {
		t.Fatalf("status while the disk is full: %+v", st)
	}
	if got := r.d.s.AppliedSeq(testNS); got >= res.Seq {
		t.Fatalf("applied %d with the files of commit %d not written", got, res.Seq)
	}
	full := false
	for _, w := range r.d.warnings(contract.WarnUnsafePath) {
		full = full || (w.Details["rule"] == "disk_full" && w.Details["count"] == 5 && w.Details["path"] == "in/f0.txt")
	}
	if !full {
		t.Fatalf("no warning says the disk is full, how many files wait and names one: %+v", r.d.report().Warnings)
	}
	// What this device changed itself still goes up, and a move to it still fails at once.
	r.d.write("mine.txt", "written on the full disk")
	r.d.flush()
	r.c.mustEntry("mine.txt")
	if _, err := r.d.s.Apply(r.ctx, testNS); !contract.IsCode(err, contract.CodeInsufficientStorage) {
		t.Fatalf("Apply on the full disk: %v", err)
	}
	if st := r.d.s.Status()[0]; st.LastError == nil || st.LastError.Code != contract.CodeInsufficientStorage {
		t.Fatalf("status after a flush on the full disk: %+v", st)
	}
	if n := reads.Load(); n > 10 {
		t.Fatalf("%d blob requests after a flush and an apply on the full disk", n)
	}

	// Room again: the files arrive with no new commit and no call of the runtime.
	diskFull.Store(false)
	free.Store(1 << 40)
	r.until("the five files once the disk has room", time.Second, 2*time.Minute, func() bool {
		for p := range files {
			if !r.d.exists(p) {
				return false
			}
		}
		return true
	})
	for p, want := range files {
		r.d.mustRead(p, want)
	}
	r.settle()
	if st := r.d.s.Status()[0]; st.LastError != nil || st.PendingDownloads != 0 || r.d.s.AppliedSeq(testNS) < res.Seq {
		t.Fatalf("status after the disk had room: %+v, applied %d of %d", st, r.d.s.AppliedSeq(testNS), res.Seq)
	}
	if n := len(r.d.warnings(contract.WarnUnsafePath)); n != 0 {
		t.Fatalf("%d warnings left: %+v", n, r.d.report().Warnings)
	}
}

// A file that found no room waits. Once it is deleted elsewhere, or a person put it here by hand, nothing waits any more: the
// device says nothing of a full disk, also when the disk is still full and no other file comes.
func TestNothingSaysFullOnceTheWaitingFileIsGone(t *testing.T) {
	for _, way := range []struct {
		name string
		then func(a, b *device)
	}{
		{"deleted elsewhere", func(a, _ *device) { a.remove("in/big.bin") }},
		{"its folder deleted elsewhere", func(a, _ *device) { a.remove("in") }},
		{"put here by hand", func(_, b *device) { b.write("in/big.bin", "a big file") }},
	} {
		t.Run(way.name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			r := newRetryRigIn(t, c, "Beta", contract.DeviceMachine)
			b := r.d
			a.write("keep.txt", "here")
			a.flush()
			b.apply()
			b.hook(func(st *testStorage) { st.onGetBlob = func(string) error { return syscall.ENOSPC } })
			a.write("in/big.bin", "a big file")
			a.flush()
			if _, err := b.s.Apply(r.ctx, testNS); !contract.IsCode(err, contract.CodeInsufficientStorage) {
				t.Fatalf("Apply on the full disk: %v", err)
			}
			says := func() (out []string) {
				if st := b.s.Status()[0]; st.LastError != nil || st.PendingDownloads != 0 {
					out = append(out, fmt.Sprintf("%+v, %d to come", st.LastError, st.PendingDownloads))
				}
				for _, w := range b.warnings(contract.WarnUnsafePath) {
					out = append(out, fmt.Sprintf("%s %v", w.Message, w.Details))
				}
				return out
			}
			r.settle()
			if len(says()) == 0 {
				t.Fatal("nobody says that the disk is full")
			}

			way.then(a, b)
			a.flush()
			r.e.notify([]string{"in/big.bin"}, false) // as the watcher does
			r.d.s.OnHead(testNS, c.base.Head(testNS))
			r.until("the status without a word of a full disk", time.Second, 2*time.Minute, func() bool { return len(says()) == 0 })
			if _, err := b.s.Apply(r.ctx, testNS); err != nil {
				t.Errorf("Apply with nothing to come: %v; the status says %q", err, says())
			}
			if err := b.s.WaitApplied(r.ctx, testNS, c.base.Head(testNS)); err != nil {
				t.Errorf("WaitApplied: %v", err)
			}
		})
	}
}

// Gap 33 (a) at the first copy: a laptop that links a folder with the disk full lists the index
// once and asks for each file once, not again in every round; with room the copy finishes.
func TestSyncAFirstCopyOnAFullDiskDoesNotStartAgain(t *testing.T) {
	var free atomic.Int64
	old := diskFree
	diskFree = func(*localFS) (int64, error) { return free.Load(), nil }
	t.Cleanup(func() { diskFree = old })
	c := newCluster(t)
	var changes []contract.Change
	files := map[string]string{}
	for i := range 5 {
		p, content := fmt.Sprintf("in/f%d.txt", i), fmt.Sprintf("remote file %d", i)
		files[p] = content
		changes = append(changes, c.fileChange(p, content, contract.BaseAbsent()))
	}
	c.commitAs("dev_other", "Other", changes...)
	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	clk := fakes.NewClock(time.Now())
	d := c.device("Alpha", contract.DeviceLaptop, withClock(clk)) // its first round finds the disk full
	r := &retryRig{t: t, ctx: testCtx(t), c: c, clk: clk, d: d, e: d.s.engine(testNS)}
	reads := d.countBlobReads("")
	lists := d.st.indexCalls()
	r.advance(5*time.Minute, time.Second)
	if n, m := reads.Load(), d.st.indexCalls()-lists; n != 0 || m != 0 {
		t.Fatalf("five minutes of a full disk after the first try: %d blob requests and %d index requests, want none", n, m)
	}
	if st := d.s.Status()[0]; st.LastError == nil || st.LastError.Code != contract.CodeInsufficientStorage {
		t.Fatalf("status while the disk is full: %+v", st)
	}
	diskFull.Store(false)
	free.Store(1 << 40)
	r.until("the first copy once the disk has room", time.Second, 2*time.Minute, func() bool {
		for p := range files {
			if !d.exists(p) {
				return false
			}
		}
		return true
	})
	r.settle()
	if st := d.s.Status()[0]; st.LastError != nil || st.PendingDownloads != 0 {
		t.Fatalf("status after the disk had room: %+v", st)
	}
}

// A remote change that was reported and not written (unsafe_path) is kept with the sync state: a
// restarted daemon still reports it, and its first scan writes it once the cause is gone. Only in
// memory, the restart would leave the file missing with no warning and no further try (D-320).
func TestSyncASkippedChangeIsTriedAgainAfterARestart(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop, withFiles(map[string]string{"ro/keep.txt": "known"}))
	a.apply()
	b.readOnly("ro")
	a.write("ro/new.txt", "from Alpha")
	head := a.flush()
	if got := b.apply(); got < head {
		t.Fatalf("Beta applied %d, want %d", got, head)
	}
	unsafeWarning(t, b, "ro/new.txt", "no_permission")

	b.restart() // the folder is still read-only
	unsafeWarning(t, b, "ro/new.txt", "no_permission")
	if b.exists("ro/new.txt") {
		t.Fatal("written into a folder without write permission")
	}
	b.stop()
	if err := setWritable(b.abs("ro"), true); err != nil {
		t.Fatal(err)
	}
	b.start() // the daemon starts again with the folder writable
	eventually(t, 15*time.Second, "the file a restart ago could not be written", func() bool { return b.exists("ro/new.txt") })
	b.mustRead("ro/new.txt", "from Alpha")
	b.rescan()
	if ws := b.warnings(contract.WarnUnsafePath); len(ws) != 0 {
		t.Fatalf("warnings after the file was written: %+v", ws)
	}
}

// Gap 33 (b), the request count: a small remote file into a folder this device may not write is
// fetched once, not every gitLockRetryMs.
func TestSyncAFileItCannotWriteAsksTheRouterOnce(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withBatch(), withFiles(map[string]string{"ro/keep.txt": "known"}))
	r.d.readOnly("ro")
	before := r.d.bst.batchCalls()
	res := r.c.commitAs("dev_other", "Other", r.c.fileChange("ro/new.txt", "from another device", contract.BaseAbsent()))
	r.d.s.OnHead(testNS, res.Seq)
	r.settle()
	r.advance(time.Minute, time.Second)
	if n := r.d.bst.batchCalls() - before; n == 0 || n > 2 {
		t.Fatalf("%d batch requests in one minute for one file the disk refuses, want 1 or 2", n)
	}
	if r.d.exists("ro/new.txt") {
		t.Fatal("ro/new.txt was written into a folder without write permission")
	}
}

// Gap 33 (b), what the owner sees: the refused change is reported with its path and the rule
// no_permission, the applied position moves past it, and a rescan writes the file once the folder
// can be written again.
func TestSyncReportsARemoteChangeItCannotWrite(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop, withFiles(map[string]string{"ro/keep.txt": "known"}))
	a.apply()
	b.readOnly("ro")
	a.write("ro/new.txt", "from Alpha")
	a.write("ro/sub/deep.txt", "in a folder Beta cannot make")
	head := a.flush()

	if got := b.apply(); got < head {
		t.Fatalf("Beta applied %d, want %d: a change its disk refuses holds the position", got, head)
	}
	unsafeWarning(t, b, "ro/new.txt", "no_permission")
	unsafeWarning(t, b, "ro/sub", "no_permission")
	if b.exists("ro/new.txt") || b.exists("ro/sub") {
		t.Fatal("written into a folder without write permission")
	}
	if st := b.s.Status()[0]; st.PendingDownloads != 0 || st.LastError != nil {
		t.Fatalf("status %+v: the refused changes are reported, not waiting", st)
	}
	// Beta's own work goes on, and it commits no delete for what it could not write.
	b.write("mine.txt", "Beta's own")
	b.flush()
	c.mustEntry("ro/new.txt")
	c.mustEntry("ro/sub/deep.txt")

	if err := setWritable(b.abs("ro"), true); err != nil {
		t.Fatal(err)
	}
	b.rescan()
	b.mustRead("ro/new.txt", "from Alpha")
	b.mustRead("ro/sub/deep.txt", "in a folder Beta cannot make")
	if ws := b.warnings(contract.WarnUnsafePath); len(ws) != 0 {
		t.Fatalf("warnings after the folder could be written: %+v", ws)
	}
}

// Gap 33 (c): a batch read the router refuses because the day's budget is spent ends the round, and
// the device asks again when the router said it may (retryAfterMs), not every gitLockRetryMs.
func TestSyncARefusedBatchWaitsAsTheRouterSays(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withBatch())
	var spent atomic.Bool
	spent.Store(true)
	r.d.bst.bmu.Lock()
	r.d.bst.refuse = func() error {
		if !spent.Load() {
			return nil
		}
		err := contract.NewError(contract.CodePlatformQuotaExceeded, "the Free plan's daily row-write quota is used up").
			WithDetails(map[string]any{"quota": "doRowsWrittenPerDay"})
		err.RetryAfterMs = time.Hour.Milliseconds()
		return err
	}
	r.d.bst.bmu.Unlock()
	before := r.d.bst.batchCalls()
	var changes []contract.Change
	for i := range 3 {
		changes = append(changes, r.c.fileChange(fmt.Sprintf("small%d.txt", i), fmt.Sprintf("small file %d", i), contract.BaseAbsent()))
	}
	res := r.c.commitAs("dev_other", "Other", changes...)
	r.d.s.OnHead(testNS, res.Seq)
	r.settle()
	r.advance(59*time.Minute, 30*time.Second)
	if n := r.d.bst.batchCalls() - before; n != 1 {
		t.Fatalf("%d batch requests in the hour the router asked for, want 1", n)
	}
	if st := r.d.s.Status()[0]; st.LastError == nil || st.LastError.Code != contract.CodePlatformQuotaExceeded {
		t.Fatalf("status while the budget is spent: %+v", st)
	}
	spent.Store(false)
	r.until("the files once the router's time has come", 30*time.Second, 5*time.Minute, func() bool {
		return r.d.exists("small0.txt") && r.d.exists("small1.txt") && r.d.exists("small2.txt")
	})
	if n := r.d.bst.batchCalls() - before; n != 2 {
		t.Fatalf("%d batch requests in all, want 2", n)
	}
	r.settle()
	if st := r.d.s.Status()[0]; st.LastError != nil || r.d.s.AppliedSeq(testNS) < res.Seq {
		t.Fatalf("status after the budget was back: %+v", st)
	}
}

// Gap 33 (d): an entry one of whose chunks the router does not have is tried applyTriesMax times
// with a wait that doubles, then reported with its path. From then it does not hold the applied
// position (a session can still move here) and is asked for again at full rescans only; once the
// chunk is back the file arrives.
func TestAMissingChunkWarnsAndDoesNotHoldTheFolder(t *testing.T) {
	r := newRetryRig(t, contract.DeviceMachine)
	ghost := []byte("the bytes of a chunk the bucket lost")
	sha := contract.SHA256Hex(ghost)
	reads := r.d.countBlobReads(sha)
	r.c.commitAs("dev_other", "Other", contract.PutFile("x.bin", contract.BaseAbsent(),
		[]contract.Chunk{{SHA256: sha, Size: int64(len(ghost))}}, digestBytes(ghost).CRC32, time.Now().UnixMilli(), false))
	res := r.c.commitAs("dev_other", "Other", r.c.fileChange("y.txt", "arrives", contract.BaseAbsent()))
	r.d.s.OnHead(testNS, res.Seq)
	r.settle()
	r.d.mustRead("y.txt", "arrives")

	r.advance(time.Minute, time.Second) // the tries: 2, 4, 8 and 16 s after the one before
	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()
	if err := r.d.s.WaitApplied(ctx, testNS, res.Seq); err != nil {
		t.Fatalf("WaitApplied for the commit after the broken one, a minute later: %v", err)
	}
	unsafeWarning(t, r.d, "x.bin", "blob_missing")
	r.advance(9*time.Minute, 2*time.Second)
	if n := reads.Load(); n == 0 || n > 5 {
		t.Fatalf("%d requests for the absent chunk in ten minutes, want 1 to 5", n)
	}
	if st := r.d.s.Status()[0]; st.PendingDownloads != 0 || st.LastError != nil {
		t.Fatalf("status %+v: the file is reported, not waiting", st)
	}

	// The chunk is stored again: the next full rescan writes the file and the warning goes.
	r.c.base.AddBlob(ghost)
	r.until("x.bin once its chunk is back", time.Minute, 2*time.Hour, func() bool { return r.d.exists("x.bin") })
	r.d.mustRead("x.bin", string(ghost))
	r.settle()
	if ws := r.d.warnings(contract.WarnUnsafePath); len(ws) != 0 {
		t.Fatalf("warnings after the chunk was back: %+v", ws)
	}
}

// Gap 33 (d) for the .git files whose content is read before it is written (refs, packed-refs,
// index, a .git file): a missing chunk there is tried applyTriesMax times too, then reported. Before,
// a failed read ahead waited gitLockRetryMs and read again, for ever, holding the applied position.
func TestAMissingChunkOfAGitRefWarnsAndDoesNotHoldTheFolder(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{".git/HEAD": "ref: refs/heads/main\n"}))
	ghost := []byte(objectID("lost") + "\n")
	sha := contract.SHA256Hex(ghost)
	reads := r.d.countBlobReads(sha)
	r.c.commitAs("dev_other", "Other", contract.PutFile(".git/refs/heads/main", contract.BaseAbsent(),
		[]contract.Chunk{{SHA256: sha, Size: int64(len(ghost))}}, digestBytes(ghost).CRC32, time.Now().UnixMilli(), false))
	res := r.c.commitAs("dev_other", "Other", r.c.fileChange("y.txt", "arrives", contract.BaseAbsent()))
	r.d.s.OnHead(testNS, res.Seq)
	r.settle()
	r.d.mustRead("y.txt", "arrives")

	r.advance(time.Minute, time.Second)
	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()
	if err := r.d.s.WaitApplied(ctx, testNS, res.Seq); err != nil {
		t.Fatalf("WaitApplied for the commit after the broken ref, a minute later: %v", err)
	}
	unsafeWarning(t, r.d, ".git/refs/heads/main", "blob_missing")
	r.advance(9*time.Minute, 2*time.Second)
	if n := reads.Load(); n == 0 || n > 5 {
		t.Fatalf("%d requests for the absent chunk of a ref in ten minutes, want 1 to 5", n)
	}
	if st := r.d.s.Status()[0]; st.PendingDownloads != 0 {
		t.Fatalf("status %+v: the ref is reported, not waiting", st)
	}
}

// The change feed brings a version that already waits for room on the disk because a full scan
// fetched it from the index first (it tried a reported path again, and the device had not pulled
// that version yet). The feed's copy holds the applied position like the waiting one, and the pull
// is done: it is not read again while the disk stays full. Before, the pull failed with
// insufficient_storage and read the same feed page again after every backoff, about 2,900 times a
// day, while the waiting copy, not from the feed, held nothing.
func TestSyncAWaitingVersionTheFeedBringsAgainHoldsThePosition(t *testing.T) {
	var free atomic.Int64
	free.Store(1 << 40)
	old := diskFree
	diskFree = func(*localFS) (int64, error) { return free.Load(), nil }
	t.Cleanup(func() { diskFree = old })
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"ro/keep.txt": "known"}))
	var feedReads atomic.Int64
	r.d.st.mu.Lock()
	r.d.st.onChanges = func() { feedReads.Add(1) }
	r.d.st.mu.Unlock()

	// A first version the device may not write: reported, and tried again at every full scan.
	r.d.readOnly("ro")
	res1 := r.c.commitAs("dev_other", "Other", r.c.fileChange("ro/p.txt", "v1", contract.BaseAbsent()))
	r.d.s.OnHead(testNS, res1.Seq)
	r.settle()
	unsafeWarning(t, r.d, "ro/p.txt", "no_permission")
	if err := setWritable(r.d.abs("ro"), true); err != nil {
		t.Fatal(err)
	}

	// The disk is full by the next full scan, and another device wrote a second version this
	// device has not pulled: the scan's fetch reads that one from the index and it waits for room.
	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	free.Store(0)
	v1 := r.c.mustEntry("ro/p.txt").Version
	res2 := r.c.commitAs("dev_other", "Other", r.c.fileChange("ro/p.txt", "v2, written on the full disk", contract.BaseVersion(v1)))
	r.advance(time.Hour+time.Minute, time.Minute)
	if st := r.d.s.Status()[0]; st.PendingDownloads != 1 {
		t.Fatalf("status after the full scan on the full disk: %+v", st)
	}

	// Now the feed brings the same version.
	before := feedReads.Load()
	r.d.s.OnHead(testNS, res2.Seq)
	r.advance(5*time.Minute, time.Second)
	if n := feedReads.Load() - before; n > 2 {
		t.Fatalf("%d reads of the change feed in five minutes of a full disk for one version that waits, want 1 or 2", n)
	}
	if got := r.d.s.AppliedSeq(testNS); got >= res2.Seq {
		t.Fatalf("applied %d with version %d of ro/p.txt not written", got, res2.Seq)
	}
	if st := r.d.s.Status()[0]; st.LastError == nil || st.LastError.Code != contract.CodeInsufficientStorage {
		t.Fatalf("status while the disk is full: %+v", st)
	}

	diskFull.Store(false)
	free.Store(1 << 40)
	r.until("ro/p.txt once the disk has room", time.Second, 2*time.Minute, func() bool { return r.d.exists("ro/p.txt") })
	r.d.mustRead("ro/p.txt", "v2, written on the full disk")
	r.settle()
	if got := r.d.s.AppliedSeq(testNS); got < res2.Seq {
		t.Fatalf("applied %d of %d with the file written", got, res2.Seq)
	}
	if ws := r.d.warnings(contract.WarnUnsafePath); len(ws) != 0 {
		t.Fatalf("warnings left: %+v", ws)
	}
}

// A retry of waiting remote changes that the router cuts short keeps every one of them. Three git
// objects and the ref that names one wait for index.lock; when the lock is gone the router is away
// for a moment. All of them arrive once it answers, and the applied position does not pass them
// before. (Before D-320 the first object waited on and the rest were forgotten.)
func TestSyncARetryCutShortKeepsEveryWaitingChange(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{".git/HEAD": "ref: refs/heads/main\n"}))
	r.d.write(".git/index.lock", "")
	var down atomic.Bool
	r.d.st.mu.Lock()
	r.d.st.onGetBlob = func(string) error {
		if down.Load() {
			return routerDown()
		}
		return nil
	}
	r.d.st.mu.Unlock()
	ids := []string{objectID("one"), objectID("two"), objectID("three")}
	var changes []contract.Change
	for _, id := range ids {
		changes = append(changes, r.c.fileChange(objectPath(id), "zlib bytes of "+id, contract.BaseAbsent()))
	}
	changes = append(changes, r.c.fileChange(".git/refs/heads/main", ids[0]+"\n", contract.BaseAbsent()))
	res := r.c.commitAs("dev_other", "Other", changes...)
	r.d.s.OnHead(testNS, res.Seq)
	r.settle()
	for _, id := range ids {
		if r.d.exists(objectPath(id)) {
			t.Fatal("an object was written under index.lock")
		}
	}

	down.Store(true)
	r.d.remove(".git/index.lock")
	r.advance(4*time.Second, time.Second) // the retry after gitLockRetryMs finds the router away
	if got := r.d.s.AppliedSeq(testNS); got >= res.Seq {
		t.Fatalf("applied %d of %d with the objects not written", got, res.Seq)
	}
	down.Store(false)
	r.advance(2*time.Minute, time.Second)
	missing := 0
	for _, id := range ids {
		if !r.d.exists(objectPath(id)) {
			missing++
		}
	}
	if missing > 0 {
		t.Fatalf("%d of 3 objects never arrived after the router answered again; applied %d, the commit is %d",
			missing, r.d.s.AppliedSeq(testNS), res.Seq)
	}
	r.d.mustRead(".git/refs/heads/main", ids[0]+"\n") // a later .git phase of the retry that was cut short
	if got := r.d.s.AppliedSeq(testNS); got < res.Seq {
		t.Fatalf("applied %d of %d with everything written", got, res.Seq)
	}
}
