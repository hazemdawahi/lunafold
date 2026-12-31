package sync

import (
	"context"
	"errors"
	"fmt"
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

// retryRig is one device whose engine runs on a fake clock: the backoff after a failed round
// passes only when the test moves time, and each step waits until the engine acted on it.
type retryRig struct {
	t   *testing.T
	ctx context.Context
	c   *cluster
	clk *fakes.Clock
	d   *device
	e   *engine
}

func newRetryRig(t *testing.T, kind contract.DeviceKind, opts ...deviceOption) *retryRig {
	t.Helper()
	return newRetryRigIn(t, newCluster(t), "Alpha", kind, opts...)
}

// newRetryRigIn is newRetryRig for a device of the cluster c with the given name.
func newRetryRigIn(t *testing.T, c *cluster, name string, kind contract.DeviceKind, opts ...deviceOption) *retryRig {
	t.Helper()
	clk := fakes.NewClock(time.Now())
	d := c.device(name, kind, append(opts, withClock(clk))...)
	return &retryRig{t: t, ctx: testCtx(t), c: c, clk: clk, d: d, e: d.s.engine(testNS)}
}

func routerDown() error {
	return contract.NewError(contract.CodeUnavailable, "the router is unavailable")
}

// edit writes a file and reports it the way the watcher does: no Rescan, no Flush.
func (r *retryRig) edit(rel, content string) {
	r.t.Helper()
	r.d.write(rel, content)
	r.e.notify([]string{rel}, false)
}

// settle returns once the engine loop did a turn of work after it was called: a turn runs its
// queued calls first, then its work, so the second of two calls comes after that work.
func (r *retryRig) settle() {
	r.t.Helper()
	for range 2 {
		if err := r.e.call(r.ctx, func(context.Context) error { return nil }); err != nil {
			r.t.Fatal(err)
		}
	}
}

// advance moves the fake clock by d in steps, letting the engine act after each.
func (r *retryRig) advance(d, step time.Duration) {
	r.t.Helper()
	for moved := time.Duration(0); moved < d; moved += step {
		r.clk.Advance(step)
		r.settle()
	}
}

// pause lets busyFileSyncMs pass. A file that went up a moment ago and changes now would wait as a busy one: its time is
// the disk's, which on a slow machine is ahead of the fake clock (tooBusy).
func (r *retryRig) pause() {
	r.t.Helper()
	r.advance(busyFileSync, time.Second)
}

// until moves the fake clock in steps until cond holds and fails once limit passed (the limits
// are far past the backoffs and short of the hourly rescan, which would commit anything).
func (r *retryRig) until(what string, step, limit time.Duration, cond func() bool) {
	r.t.Helper()
	for moved := time.Duration(0); !cond(); moved += step {
		if moved >= limit {
			r.t.Fatalf("timed out waiting for %s (%v of fake time)", what, limit)
		}
		r.clk.Advance(step)
		r.settle()
	}
}

func (r *retryRig) failed() bool { return r.d.s.Status()[0].LastError != nil }

func (r *retryRig) committed(p string) bool {
	_, ok := r.c.entry(p)
	return ok
}

// roundDue reports whether the engine has a round coming: a scan due or a backoff running.
func (r *retryRig) roundDue() (due bool) {
	r.t.Helper()
	if err := r.e.call(r.ctx, func(context.Context) error {
		due = r.e.fullDue || !r.e.retryAt.IsZero()
		return nil
	}); err != nil {
		r.t.Fatal(err)
	}
	return due
}

func requestPaths(req contract.CommitRequest) []string {
	var out []string
	for _, ch := range req.Changes {
		out = append(out, ch.Path)
	}
	slices.Sort(out)
	return out
}

// A round whose chunk upload or commit fails with a retryable error (files-api.md §3.2: the router
// unavailable, a 5xx, a network failure; or the operation ran out of time) is tried again after the
// backoff with no new local write, on the laptop and on the machine alike.
func TestSyncRetriesAFailedRound(t *testing.T) {
	cases := []struct {
		name, method string // the fakes.Storage method that fails once
		err          error
	}{
		{"commit unavailable", "Commit", routerDown()},
		{"commit 5xx", "Commit", contract.NewError(contract.CodeInternal, "unexpected router error")},
		{"commit timeout", "Commit", fmt.Errorf("storage POST /v1/ns/%s/commit: %w", testNS, context.DeadlineExceeded)},
		{"missing check network error", "MissingBlobs", contract.NewError(contract.CodeUnavailable, "request failed: connection reset by peer")},
		{"chunk upload network error", "PutBlobs", contract.NewError(contract.CodeUnavailable, "request failed: unexpected EOF")},
	}
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, tc := range cases {
			t.Run(string(kind)+"/"+tc.name, func(t *testing.T) {
				r := newRetryRig(t, kind)
				r.d.st.Storage.FailNext(tc.method, tc.err)
				r.edit("note.txt", "written while the router was away")
				r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
				r.until("note.txt committed with no new local write", 100*time.Millisecond, 5*time.Minute,
					func() bool { return r.committed("note.txt") })
				if got := r.c.remoteContent("note.txt"); got != "written while the router was away" {
					t.Fatalf("remote content %q", got)
				}
				want := 1 // the failed round never reached its commit
				if tc.method == "Commit" {
					want = 2
				}
				if n := len(r.d.st.requests()); n != want {
					t.Fatalf("%d commit requests, want %d", n, want)
				}
				if r.failed() || r.roundDue() {
					t.Fatalf("after the retry: status %+v, a round still due %v", r.d.s.Status()[0], r.roundDue())
				}
			})
		}
	}
}

// The handoff's flush failing (the router away, the sleep budget over) leaves its changes to the
// background, which commits them once the router answers again.
func TestSyncRetriesAFailedFlush(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	r.d.st.Storage.FailNext("Commit", fmt.Errorf("storage POST /v1/ns/%s/commit: %w", testNS, context.DeadlineExceeded))
	r.d.write("note.txt", "written just before sleep") // no watcher report: only the flush sees it
	if _, err := r.d.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("Flush succeeded")
	}
	r.until("note.txt committed after the failed flush", 100*time.Millisecond, 5*time.Minute,
		func() bool { return r.committed("note.txt") })
}

// A commit whose answer was lost, and which the router applies only after the device looked for it in the feed (D-703), goes out
// again with the same idempotencyKey (state.md §4.1, reused verbatim on retries): the router answers with the stored result and
// applies the commit once.
func TestSyncRetriedCommitKeepsItsKey(t *testing.T) {
	r := newRetryRig(t, contract.DeviceMachine)
	lost, late := false, (*contract.CommitRequest)(nil)
	r.d.st.mu.Lock()
	r.d.st.onCommit = func(req contract.CommitRequest) error {
		if lost {
			return nil
		}
		lost, late = true, &req
		return contract.NewError(contract.CodeUnavailable, "request failed: connection reset by peer")
	}
	r.d.st.onChanges = func() {
		if late != nil {
			if _, err := r.d.st.Storage.Commit(context.Background(), testNS, *late); err != nil {
				t.Error(err)
			}
			late = nil
		}
	}
	r.d.st.mu.Unlock()
	head := r.c.base.Head(testNS)
	r.edit("note.txt", "applied once")
	r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
	r.until("the retry", 100*time.Millisecond, 5*time.Minute, func() bool { return len(r.d.st.requests()) == 2 && !r.failed() })
	reqs := r.d.st.requests()
	if reqs[0].IdempotencyKey != reqs[1].IdempotencyKey {
		t.Fatalf("the retry used key %s, the lost attempt %s", reqs[1].IdempotencyKey, reqs[0].IdempotencyKey)
	}
	if h, e := r.c.base.Head(testNS), r.c.mustEntry("note.txt"); h != head+1 || e.Version != head+1 {
		t.Fatalf("head %d, note.txt version %d: want one commit (%d)", h, e.Version, head+1)
	}
	if st := r.d.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
}

// While the router keeps failing, the retries follow the backoff: reconnectBaseMs, times
// reconnectFactor per failure, at most reconnectMaxMs (config.md §9); never sooner.
func TestSyncRetryBacksOff(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	want := []time.Duration{1, 2, 4, 8, 16, 30, 30} // seconds between attempts
	for range want {
		r.d.st.Storage.FailNext("Commit", routerDown())
	}
	var mu gosync.Mutex
	var at []time.Time
	r.d.st.mu.Lock()
	r.d.st.onCommit = func(contract.CommitRequest) error {
		mu.Lock()
		at = append(at, r.clk.Now())
		mu.Unlock()
		return nil
	}
	r.d.st.mu.Unlock()
	r.edit("note.txt", "committed once the router is back")
	r.until("note.txt committed", 250*time.Millisecond, 5*time.Minute, func() bool { return r.committed("note.txt") })
	mu.Lock()
	defer mu.Unlock()
	if len(at) != len(want)+1 {
		t.Fatalf("%d attempts, want %d", len(at), len(want)+1)
	}
	for i, w := range want {
		w *= time.Second
		if gap := at[i+1].Sub(at[i]); gap < w || gap >= w+500*time.Millisecond {
			t.Errorf("attempt %d came %v after the one before, want %v", i+2, gap, w)
		}
	}
}

// A final error (one the catalog does not mark retryable) is not retried, nor is a commit given up
// after maxCommitRounds: the changes wait for the next local change or rescan, and the engine does
// not spin on them.
func TestSyncDoesNotRetryFinalErrors(t *testing.T) {
	cases := []struct {
		name    string
		answers []error // the commit attempts' answers, one each
	}{
		{"invalid_request", []error{contract.NewError(contract.CodeInvalidRequest, "").WithDetails(map[string]any{"field": "changes", "reason": "invalid"})}},
		{"forbidden", []error{contract.NewError(contract.CodeForbidden, "")}},
		{"insufficient_storage", []error{contract.NewError(contract.CodeInsufficientStorage, "").WithDetails(map[string]any{"limitName": "commitContentMaxBytes"})}}, // the router's room: firstcopy_room_sync_test.go
		{"commit rounds used up", slices.Repeat([]error{contract.NewError(contract.CodeIdempotencyMismatch, "")}, maxCommitRounds)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop)
			for _, err := range tc.answers {
				r.d.st.Storage.FailNext("Commit", err)
			}
			r.edit("note.txt", "refused")
			r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
			r.advance(10*time.Minute, 30*time.Second)
			if n := len(r.d.st.requests()); n != len(tc.answers) {
				t.Fatalf("%d commit requests, want %d: the round was retried", n, len(tc.answers))
			}
			r.edit("other.txt", "the next local change")
			r.until("the next local change to commit both", 50*time.Millisecond, time.Minute,
				func() bool { return r.committed("note.txt") && r.committed("other.txt") })
		})
	}
}

// A retry gives way: a local change made while it waits goes out in the retry round with what
// failed (one round, one commit), a flush before the backoff passed leaves it nothing to do, and
// Stop ends it.
func TestSyncRetryGivesWay(t *testing.T) {
	t.Run("a later write", func(t *testing.T) {
		r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"keep.txt": "known", "sub/keep.txt": "a known folder"}))
		n := len(r.d.st.requests())
		r.d.st.Storage.FailNext("Commit", routerDown())
		r.edit("a.txt", "failed first")
		r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
		r.edit("sub/b.txt", "written while the retry waits") // its own scan would list sub/ only
		r.clk.Advance(100 * time.Millisecond)                // its debounce passed, the backoff (1 s) runs
		r.settle()
		var wake, retryAt time.Time
		if err := r.e.call(testCtx(t), func(context.Context) error {
			wake, retryAt = r.e.nextWake(), r.e.retryAt
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if wake.Before(retryAt) { // work waits for the backoff: an earlier wake only spins
			t.Fatalf("the loop wakes %v before the backoff ends", retryAt.Sub(wake))
		}
		r.until("both changes committed", 100*time.Millisecond, 5*time.Minute,
			func() bool { return r.committed("a.txt") && r.committed("sub/b.txt") })
		reqs := r.d.st.requests()
		if len(reqs) != n+2 || !slices.Equal(requestPaths(reqs[n+1]), []string{"a.txt", "sub/b.txt"}) {
			t.Fatalf("commits after the failed one: %v", reqs[n+1:])
		}
		if r.roundDue() {
			t.Fatal("a round is still due after the retry committed everything")
		}
	})
	t.Run("the handoff flush", func(t *testing.T) {
		r := newRetryRig(t, contract.DeviceLaptop)
		r.d.st.Storage.FailNext("Commit", routerDown())
		r.edit("a.txt", "failed first")
		r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
		seq := r.d.flush()
		if e := r.c.mustEntry("a.txt"); e.Version != seq {
			t.Fatalf("a.txt version %d, Flush %d", e.Version, seq)
		}
		if r.roundDue() {
			t.Fatal("a retry is still due after the flush committed everything")
		}
		n := len(r.d.st.requests())
		r.advance(time.Minute, time.Second)
		if got := len(r.d.st.requests()); got != n {
			t.Fatalf("%d more commit requests after the flush", got-n)
		}
	})
	t.Run("Stop", func(t *testing.T) {
		r := newRetryRig(t, contract.DeviceLaptop)
		r.d.st.Storage.FailNext("Commit", routerDown())
		r.edit("a.txt", "failed first")
		r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
		r.d.stop() // fails the test if Stop does not return
		r.clk.Advance(time.Minute)
		if n := len(r.d.st.requests()); n != 1 {
			t.Fatalf("%d commit requests after Stop, want 1", n)
		}
		r.d.start() // the next start's first scan commits it
		r.c.mustEntry("a.txt")
	})
}

// Changes found before the router's welcome wait for it without a scan per backoff (welcomeScan);
// when the commit after the welcome then fails, it is retried like any other.
func TestSyncRetryAfterTheWelcome(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	r.d.stop()
	r.d.write("down/while-down.txt", "written while the daemon was down")
	w, _ := r.d.router.Welcome()
	r.d.router = fakes.NewRouter() // the new process has no welcome yet
	r.d.begin()
	r.e = r.d.s.engine(testNS)
	n := len(r.d.st.requests())
	r.until("the first scan to park the change", 50*time.Millisecond, time.Second,
		func() bool { return r.d.s.Status()[0].PendingUploads > 0 })
	r.advance(time.Minute, time.Second)
	if got := len(r.d.st.requests()); got != n {
		t.Fatalf("%d commit requests before the welcome", got-n)
	}
	r.d.st.Storage.FailNext("Commit", routerDown())
	w.ServerTime = r.clk.Now().UnixMilli()
	r.d.router.SetWelcome(w)
	r.until("down/while-down.txt committed", 250*time.Millisecond, 5*time.Minute,
		func() bool { return r.committed("down/while-down.txt") })
	if got := len(r.d.st.requests()); got != n+2 {
		t.Fatalf("%d commit requests after the welcome, want 2", got-n)
	}
}

// The runtime's release and sleep budgets end with a cancel (engine.withTimeout), not a deadline.
// A flush whose budget ends while its commit waits on the router leaves its changes to the
// background, which commits them after the backoff under the same idempotencyKey (the cut request
// may have reached the router). Flush returns at once, while the flush runs on to its end (under
// -race: nothing the two share unsynchronized).
func TestSyncRetriesAFlushCutOffByItsBudget(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	budget, cancel := context.WithCancel(r.ctx)
	defer cancel()
	cut := false
	r.d.st.mu.Lock()
	r.d.st.onCommit = func(contract.CommitRequest) error {
		if cut {
			return nil
		}
		cut = true
		cancel()                           // the budget ends before the router answers;
		time.Sleep(100 * time.Millisecond) // the request takes a while to give up
		return fmt.Errorf("storage POST /v1/ns/%s/commit: %w", testNS, context.Canceled)
	}
	r.d.st.mu.Unlock()
	r.d.write("note.txt", "written just before sleep") // no watcher report: only the flush sees it
	if _, err := r.d.s.Flush(budget, testNS); !errors.Is(err, context.Canceled) {
		t.Fatalf("Flush: %v, want context.Canceled", err)
	}
	time.Sleep(200 * time.Millisecond) // the flush ends meanwhile, with no call of this test in between
	r.until("note.txt committed after the flush's budget ended", 100*time.Millisecond, 5*time.Minute,
		func() bool { return r.committed("note.txt") })
	if reqs := r.d.st.requests(); len(reqs) != 2 || reqs[0].IdempotencyKey != reqs[1].IdempotencyKey {
		t.Fatalf("commit requests: %+v, want the cut one sent again with its key", reqs)
	}
	if st := r.d.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
		t.Fatalf("status %+v", st)
	}
}

// A flush that runs out of time in its scan (a large file hashed just before sleep) took the
// round's triggers: they come back, and the round after the backoff scans and commits.
func TestSyncRetriesAFlushThatRanOutWhileScanning(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	budget, cancel := context.WithTimeout(r.ctx, 50*time.Millisecond)
	defer cancel()
	var once gosync.Once
	r.d.st.mu.Lock()
	r.d.st.onChanges = func() { once.Do(func() { <-budget.Done() }) } // the flush's pull, then its scan
	r.d.st.mu.Unlock()
	r.edit("note.txt", "hashed when the flush ran out of time")
	if _, err := r.d.s.Flush(budget, testNS); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Flush: %v, want context.DeadlineExceeded", err)
	}
	r.until("note.txt committed after the flush ran out of time in its scan", 100*time.Millisecond, 5*time.Minute,
		func() bool { return r.committed("note.txt") })
}

// The key of a commit whose answer was lost is reused only until the pull reads further. Once the
// pull brought that commit, the same changes later (the file moved out and back: same content and
// mtime, base absent again) are a new commit: the router must apply it, not answer with the stored
// result of the first one while it has the file deleted.
func TestSyncForgetsTheLostCommitsKeyOnceThePullMovedOn(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	lost := false
	r.d.st.mu.Lock()
	r.d.st.onCommit = func(req contract.CommitRequest) error {
		if lost {
			return nil
		}
		lost = true
		if _, err := r.d.st.Storage.Commit(context.Background(), testNS, req); err != nil {
			return err
		}
		return contract.NewError(contract.CodeUnavailable, "request failed: connection reset by peer")
	}
	r.d.st.mu.Unlock()
	r.d.write("note.txt", "kept")
	r.d.setMtime("note.txt", time.Now().Add(-time.Hour).Truncate(time.Millisecond))
	r.e.notify([]string{"note.txt"}, false)
	r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
	r.d.s.OnHead(testNS, r.c.base.Head(testNS)) // the router's sync.head for the commit it applied
	r.until("the pull to bring the lost commit", 100*time.Millisecond, time.Minute, func() bool { return !r.failed() })
	out := filepath.Join(t.TempDir(), "note.txt")
	if err := os.Rename(r.d.abs("note.txt"), out); err != nil {
		t.Fatal(err)
	}
	r.e.notify([]string{"note.txt"}, false)
	r.until("the delete committed", 100*time.Millisecond, time.Minute, func() bool { return !r.committed("note.txt") })
	if err := os.Rename(out, r.d.abs("note.txt")); err != nil {
		t.Fatal(err)
	}
	r.e.notify([]string{"note.txt"}, false)
	r.until("note.txt committed again", 100*time.Millisecond, time.Minute, func() bool { return r.committed("note.txt") })
	if reqs := r.d.st.requests(); reqs[len(reqs)-1].IdempotencyKey == reqs[0].IdempotencyKey {
		t.Fatal("the last commit reused the lost commit's key")
	}
}

// A failed round runs again only once the watcher's paths reported meanwhile passed their
// debounce, and takes them along. After a wake, the commit that was in flight when the process was
// frozen fails, and the agent's late edits keep their debounce as when nothing failed: time for
// the loss notice to come first (state.md §8.2), whether the failed round scanned a folder or the
// whole space.
func TestSyncRetryWaitsForTheWatchersDebounce(t *testing.T) {
	inFlight := fmt.Errorf("storage POST /v1/ns/%s/commit: %w", testNS, context.DeadlineExceeded)
	for _, tc := range []struct {
		name string
		fail func(r *retryRig)
	}{
		{"a folder", func(r *retryRig) {
			r.edit("other/before.md", "in flight when the process froze")
			r.until("the round to fail", 100*time.Millisecond, 5*time.Second, r.failed)
		}},
		{"the whole space", func(r *retryRig) {
			r.d.write("other/before.md", "in flight when the process froze")
			if err := r.d.s.Rescan(r.ctx, testNS); err == nil {
				r.t.Fatal("Rescan succeeded")
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceMachine, func(c *deviceConfig) { c.debounce = 2 * time.Second })
			time.Sleep(20 * time.Millisecond) // file times after lastAck
			lastAck := time.Now()
			time.Sleep(20 * time.Millisecond)
			r.d.st.Storage.FailNext("Commit", inFlight)
			tc.fail(r)
			r.edit("proj/late.md", "written by the agent after the wake")
			r.advance(1500*time.Millisecond, 100*time.Millisecond) // the backoff (1 s) passed
			r.c.noEntry("proj/late.md")
			r.d.lost("proj", lastAck, time.Now())
			r.until("other/before.md committed", 250*time.Millisecond, time.Minute,
				func() bool { return r.committed("other/before.md") })
			r.c.noEntry("proj/late.md")
			if ws := r.d.warnings(contract.WarnLeaseLostEdits); len(ws) != 1 {
				t.Fatalf("lease_lost_edits warnings: %+v", ws)
			}
		})
	}
}

// Once the router connection is ready again, a failed round runs at once instead of waiting out
// its backoff (up to reconnectMaxMs); the router's retryAfterMs still holds.
func TestSyncRetriesWhenTheRouterIsBack(t *testing.T) {
	reconnect := func(r *retryRig) {
		r.d.router.SetState(contract.ConnDisconnected)
		r.d.router.SetState(contract.ConnReady)
	}
	t.Run("backoff", func(t *testing.T) {
		r := newRetryRig(t, contract.DeviceMachine)
		for range 6 {
			r.d.st.Storage.FailNext("Commit", routerDown())
		}
		r.edit("a.txt", "written during the outage")
		r.until("6 failed attempts", 250*time.Millisecond, 2*time.Minute,
			func() bool { return len(r.d.st.requests()) == 6 && r.failed() })
		reconnect(r)
		r.until("a.txt committed once the router is back", 100*time.Millisecond, time.Second,
			func() bool { return r.committed("a.txt") })
	})
	t.Run("retryAfterMs", func(t *testing.T) {
		r := newRetryRig(t, contract.DeviceMachine)
		slow := contract.NewError(contract.CodeRateLimited, "slow down")
		slow.RetryAfterMs = (10 * time.Minute).Milliseconds()
		r.d.st.Storage.FailNext("Commit", slow)
		r.edit("a.txt", "written while rate limited")
		r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
		reconnect(r)
		r.advance(time.Minute, time.Second)
		if r.committed("a.txt") {
			t.Fatal("a reconnect cut the router's retryAfterMs short")
		}
		r.until("a.txt committed after retryAfterMs", 30*time.Second, 15*time.Minute,
			func() bool { return r.committed("a.txt") })
	})
}

// A failed round's retry scans again what the round scanned, not the whole space: a file the
// watcher did not report waits for the next full scan, as it does when nothing failed.
func TestSyncRetryScansWhatTheRoundScanned(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"sub/keep.txt": "a known folder"}))
	r.d.st.Storage.FailNext("Commit", routerDown())
	r.edit("sub/a.txt", "reported by the watcher")
	r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
	r.d.write("top.txt", "missed by the watcher")
	r.until("sub/a.txt committed", 100*time.Millisecond, 5*time.Minute, func() bool { return r.committed("sub/a.txt") })
	if r.committed("top.txt") {
		t.Fatal("the retry scanned the whole space")
	}
	r.d.rescan()
	r.c.mustEntry("top.txt")
}

// A round that commits in several requests and fails after one went through is tried again for
// the rest: over commitMaxChanges changes, or a new git repository, whose objects, refs, top files
// and index go in commits of their own (state.md §12.3). The watcher reported only the new folder
// (inotify misses the files made in a folder before its watch), and the round found the rest by
// walking folders it did not know. Its first commit made them known, so a scan of its own paths no
// longer goes into them: the retry also scans the paths of the changes it left uncommitted, and the
// status lists them as pending until then. A rule change that brings files in leaves a full scan
// due (rulesChanged), so its retry is a full one.
func TestSyncRetriesWhatAPartlyCommittedRoundLeft(t *testing.T) {
	many := func(dir string) map[string]string {
		files := map[string]string{}
		for i := range contract.CommitMaxChanges + 5 {
			files[fmt.Sprintf("%s/f%04d.txt", dir, i)] = fmt.Sprintf("file %d", i)
		}
		return files
	}
	obj := strings.Repeat("ab", 20)
	ignored := many("gen")
	ignored[".lunafoldignore"] = "gen/\n"
	for _, tc := range []struct {
		name         string
		before, then map[string]string // synced at the start (ignored files too), then written
		report       string            // what the watcher reports of them
	}{
		{"over commitMaxChanges", nil, many("big/sub"), "big"},
		{"a new git repository", nil, map[string]string{
			"repo/README.md":            "hello",
			"repo/" + objectPath(obj):   "zlib bytes of " + obj,
			"repo/.git/refs/heads/main": obj + "\n",
			"repo/.git/HEAD":            "ref: refs/heads/main\n",
			"repo/.git/config":          "[core]\n\trepositoryformatversion = 0\n",
			"repo/.git/index":           string(gitIndexFile(map[string]string{"README.md": obj}, nil)),
		}, "repo"},
		{"a rule change", ignored, map[string]string{".lunafoldignore": "# gen/ is synced now\n"}, ".lunafoldignore"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceMachine, withFiles(tc.before))
			var n atomic.Int32
			r.d.st.mu.Lock()
			r.d.st.onCommit = func(contract.CommitRequest) error {
				if n.Add(1) == 2 { // the round's second commit: the first went through
					return routerDown()
				}
				return nil
			}
			r.d.st.mu.Unlock()
			for p, content := range tc.then {
				r.d.write(p, content)
			}
			r.e.notify([]string{tc.report}, false)
			r.until("the round to fail", 50*time.Millisecond, 5*time.Second, r.failed)
			if st := r.d.s.Status()[0]; n.Load() != 2 || st.PendingUploads == 0 {
				t.Fatalf("%d commit requests; status after the failed one %+v", n.Load(), st)
			}
			missing := func() (out []string) {
				for _, files := range []map[string]string{tc.before, tc.then} {
					for p := range files {
						if !r.committed(p) {
							out = append(out, p)
						}
					}
				}
				slices.Sort(out)
				return out
			}
			for moved := time.Duration(0); len(missing()) > 0; moved += 250 * time.Millisecond {
				if moved >= 5*time.Minute {
					st := r.d.s.Status()[0]
					t.Fatalf("not committed after 5 min of fake time: %d files, e.g. %v; status pending %d, last error %v",
						len(missing()), missing()[:min(3, len(missing()))], st.PendingUploads, st.LastError)
				}
				r.clk.Advance(250 * time.Millisecond)
				r.settle()
			}
			if st := r.d.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil || r.roundDue() {
				t.Fatalf("after the retry: status %+v, a round still due %v", st, r.roundDue())
			}
		})
	}
}

// A paused space (lunafold pause) does no background work, so its loop sleeps: no wake every
// millisecond for a local change whose debounce passed or a rescan that is due. Resume wakes it.
func TestSyncPausedSpaceSleeps(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	r.d.s.Pause(testNS, "user", time.Time{})
	r.edit("a.txt", "written while paused")
	r.clk.Advance(2 * time.Hour) // the debounce and the hourly rescan passed
	r.settle()
	var wake, now time.Time
	if err := r.e.call(r.ctx, func(context.Context) error {
		wake, now = r.e.nextWake(), r.clk.Now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !wake.After(now) {
		t.Fatalf("paused: the loop wakes %v ago again (at its 1 ms floor)", now.Sub(wake))
	}
	r.d.s.Resume(testNS)
	r.until("a.txt committed after Resume", 50*time.Millisecond, time.Second, func() bool { return r.committed("a.txt") })
}

// A forced pull that fails (Apply here; also a commit answer that needs the router's state) stays
// forced: the round after the backoff pulls, with no sync.head to prompt it.
func TestSyncRetriesAFailedForcedPull(t *testing.T) { asThePage(t, testSyncRetriesAFailedForcedPull) }

func testSyncRetriesAFailedForcedPull(t *testing.T, web string) {
	r := newRetryRig(t, contract.DeviceLaptop)
	r.c.commitAs(web, "Web", r.c.fileChange("theirs.txt", "from the web page", contract.BaseAbsent()))
	r.d.st.Storage.FailNext("Changes", routerDown())
	if _, err := r.d.s.Apply(r.ctx, testNS); err == nil {
		t.Fatal("Apply succeeded")
	}
	r.until("theirs.txt pulled after the failed Apply", 100*time.Millisecond, 5*time.Minute, func() bool {
		_, ok := r.d.read("theirs.txt")
		return ok
	})
}

// Apply returns once its caller gives up while the pull runs on to its end (under -race: nothing
// the two share unsynchronized), and the background pulls what Apply did not.
func TestSyncApplyCutOffByItsCaller(t *testing.T) { asThePage(t, testSyncApplyCutOffByItsCaller) }

func testSyncApplyCutOffByItsCaller(t *testing.T, web string) {
	r := newRetryRig(t, contract.DeviceLaptop)
	r.c.commitAs(web, "Web", r.c.fileChange("theirs.txt", "from the web page", contract.BaseAbsent()))
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	var once gosync.Once
	r.d.st.mu.Lock()
	r.d.st.onChanges = func() {
		once.Do(func() {
			cancel()                           // the caller gives up;
			time.Sleep(100 * time.Millisecond) // the pull goes on
		})
	}
	r.d.st.mu.Unlock()
	if _, err := r.d.s.Apply(ctx, testNS); !errors.Is(err, context.Canceled) {
		t.Fatalf("Apply: %v, want context.Canceled", err)
	}
	time.Sleep(200 * time.Millisecond) // the pull ends meanwhile, with no call of this test in between
	r.until("theirs.txt pulled", 100*time.Millisecond, 5*time.Minute, func() bool {
		_, ok := r.d.read("theirs.txt")
		return ok
	})
}

// keepsFailing is the router's answer to every commit of poison.txt: a 5xx on that body.
func keepsFailing() error {
	return contract.NewError(contract.CodeInternal, "router error on this commit")
}

// clientRetries is what HTTPStorage.do does with a request the router keeps failing: it sends it
// again until the operation's time is up or, in a retry round, until a pull came due
// (retryWaitsKey), then returns the router's error. hangs: an attempt that hangs (or a slow
// upload), which only the context ends.
func clientRetries(ctx context.Context, hangs bool) error {
	var pullDue <-chan struct{}
	if w, ok := ctx.Value(retryWaitsKey{}).(context.Context); ok && !hangs {
		pullDue = w.Done()
	}
	select {
	case <-pullDue:
		return keepsFailing()
	case <-ctx.Done():
		return fmt.Errorf("storage POST /v1/ns/%s/commit: %w", testNS, ctx.Err())
	}
}

// poisonRig is a retry rig whose router fails every commit of poison.txt: the first round's at
// once, the retries' as clientRetries does, each announced on the channel. It returns once the
// first round failed.
func poisonRig(t *testing.T, kind contract.DeviceKind, hangs bool) (*retryRig, <-chan struct{}) {
	t.Helper()
	r := newRetryRig(t, kind, withFiles(map[string]string{"keep.txt": "a known folder", "proj/keep.md": "another one"}))
	inRetry := make(chan struct{}, 64)
	var failed atomic.Bool
	r.d.st.mu.Lock()
	r.d.st.onCommitCtx = func(ctx context.Context, req contract.CommitRequest) error {
		if !slices.Contains(requestPaths(req), "poison.txt") {
			return nil
		}
		if failed.CompareAndSwap(false, true) {
			return keepsFailing()
		}
		inRetry <- struct{}{}
		return clientRetries(ctx, hangs)
	}
	r.d.st.mu.Unlock()
	r.edit("poison.txt", "a change the router keeps failing")
	r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
	return r, inRetry
}

// retryRunning moves the clock past the backoff and returns once the retry round's commit waits
// in the Storage client (no settle: its call would queue behind that round).
func (r *retryRig) retryRunning(inRetry <-chan struct{}) {
	r.t.Helper()
	r.clk.Advance(2 * time.Second)
	select {
	case <-inRetry:
	case <-time.After(10 * time.Second):
		r.t.Fatal("no retry round")
	}
}

// A retry round can run long: the Storage client sends a commit the router keeps failing again
// until opTimeout, or an attempt hangs. What the runtime waits on does not queue behind it: the
// release flush (R4: the cut turn's paths first, within its budget), a reconnect and a lease loss
// end it, and it runs again after them.
func TestSyncRetryRoundGivesWay(t *testing.T) {
	t.Run("the release flush", func(t *testing.T) {
		r, inRetry := poisonRig(t, contract.DeviceMachine, true)
		r.edit("touched.md", "the cut turn's edit, in the batch that keeps failing")
		r.retryRunning(inRetry)
		budget, cancel := context.WithTimeout(r.ctx, 2*time.Second)
		defer cancel()
		_, err := r.d.s.Flush(budget, testNS, "touched.md")
		if !r.committed("touched.md") {
			t.Fatalf("Flush: %v; the cut turn's path was not committed within the flush's budget", err)
		}
	})
	t.Run("a reconnect", func(t *testing.T) {
		r, inRetry := poisonRig(t, contract.DeviceMachine, true)
		r.retryRunning(inRetry)
		r.d.st.mu.Lock()
		r.d.st.onCommitCtx = nil // the router is back
		r.d.st.mu.Unlock()
		r.d.router.SetState(contract.ConnDisconnected)
		r.d.router.SetState(contract.ConnReady)
		eventually(t, 5*time.Second, "poison.txt committed once the router is back",
			func() bool { return r.committed("poison.txt") })
	})
	t.Run("a lease loss", func(t *testing.T) {
		r, inRetry := poisonRig(t, contract.DeviceMachine, true)
		lastAck := time.Now()
		time.Sleep(20 * time.Millisecond)
		r.edit("proj/late.md", "written after the last acknowledged renew, in the batch that keeps failing")
		r.retryRunning(inRetry)
		r.d.lost("proj", lastAck, time.Now())
		eventually(t, 5*time.Second, "the lease_lost_edits warning", func() bool {
			return len(r.d.warnings(contract.WarnLeaseLostEdits)) == 1
		})
		r.c.noEntry("proj/late.md")
	})
}

// While a batch the router keeps failing waits out its backoff (grown to reconnectMaxMs), the
// other devices' commits are pulled at once, as when nothing failed: after a sync.head, and for
// the acquire's WaitApplied. A failed upload backs off its retry, not the pulls.
func TestSyncPullsWhileARetryWaits(t *testing.T) { asThePage(t, testSyncPullsWhileARetryWaits) }

func testSyncPullsWhileARetryWaits(t *testing.T, web string) {
	for _, how := range []string{"sync.head", "WaitApplied"} {
		t.Run(how, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop)
			r.d.st.mu.Lock()
			r.d.st.onCommit = func(req contract.CommitRequest) error {
				if slices.Contains(requestPaths(req), "poison.txt") {
					return keepsFailing()
				}
				return nil
			}
			r.d.st.mu.Unlock()
			r.edit("poison.txt", "a change the router keeps failing")
			r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
			r.advance(2*time.Minute, time.Second) // the backoff grew to reconnectMaxMs
			n := len(r.d.st.requests())
			r.until("the next retry", 250*time.Millisecond, time.Minute, func() bool { return len(r.d.st.requests()) > n })
			r.c.commitAs(web, "Web", r.c.fileChange("theirs.txt", "from the web page", contract.BaseAbsent()))
			head := r.c.base.Head(testNS)
			if how == "sync.head" {
				r.d.s.OnHead(testNS, head)
				r.until("theirs.txt pulled before the retry's backoff ends", 250*time.Millisecond, 5*time.Second, func() bool {
					_, ok := r.d.read("theirs.txt")
					return ok
				})
			} else {
				ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second) // the fake clock stands still
				defer cancel()
				if err := r.d.s.WaitApplied(ctx, testNS, head); err != nil {
					t.Fatalf("WaitApplied while the retry waits: %v", err)
				}
			}
			r.d.mustRead("theirs.txt", "from the web page")
		})
	}
}

// While a retry round's commit keeps failing inside the Storage client, a sync.head ends the
// client's waits between attempts: the round fails with the router's error and the pull runs at
// once. An attempt that hangs (or a slow upload) is not ended for a sync.head, but the acquire's
// WaitApplied ends a retry round that got past its pull, and the round after it pulls first.
func TestSyncPullsWhileARetryRoundRuns(t *testing.T) { asThePage(t, testSyncPullsWhileARetryRoundRuns) }

func testSyncPullsWhileARetryRoundRuns(t *testing.T, web string) {
	t.Run("sync.head", func(t *testing.T) {
		r, inRetry := poisonRig(t, contract.DeviceLaptop, false)
		r.retryRunning(inRetry)
		r.c.commitAs(web, "Web", r.c.fileChange("theirs.txt", "from the web page", contract.BaseAbsent()))
		r.d.s.OnHead(testNS, r.c.base.Head(testNS))
		eventually(t, 5*time.Second, "theirs.txt pulled with no time passing", func() bool {
			_, ok := r.d.read("theirs.txt")
			return ok
		})
	})
	t.Run("WaitApplied", func(t *testing.T) {
		r, inRetry := poisonRig(t, contract.DeviceLaptop, true)
		r.retryRunning(inRetry)
		r.c.commitAs(web, "Web", r.c.fileChange("theirs.txt", "from the web page", contract.BaseAbsent()))
		ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
		defer cancel()
		if err := r.d.s.WaitApplied(ctx, testNS, r.c.base.Head(testNS)); err != nil {
			t.Fatalf("WaitApplied while a retry round runs: %v", err)
		}
		r.d.mustRead("theirs.txt", "from the web page")
	})
	t.Run("a sync.head during its pull", func(t *testing.T) {
		r := newRetryRig(t, contract.DeviceLaptop)
		r.d.st.mu.Lock()
		r.d.st.onCommitCtx = func(ctx context.Context, req contract.CommitRequest) error {
			if slices.Contains(requestPaths(req), "poison.txt") {
				return clientRetries(ctx, false)
			}
			return nil
		}
		r.d.st.mu.Unlock()
		r.c.commitAs(web, "Web", r.c.fileChange("first.txt", "pulled by the retry round", contract.BaseAbsent()))
		r.d.st.Storage.FailNext("Changes", routerDown())
		r.d.s.OnHead(testNS, r.c.base.Head(testNS))
		r.until("the pull to fail", 50*time.Millisecond, time.Second, r.failed)
		r.edit("poison.txt", "a change the router keeps failing")
		var once gosync.Once
		r.d.st.mu.Lock()
		r.d.st.onChanges = func() { // the retry round's pull read its page; then another commit comes
			once.Do(func() {
				r.c.commitAs(web, "Web", r.c.fileChange("theirs.txt", "from the web page", contract.BaseAbsent()))
				r.d.s.OnHead(testNS, r.c.base.Head(testNS))
			})
		}
		r.d.st.mu.Unlock()
		r.clk.Advance(2 * time.Second) // the retry round: its pull, then poison.txt's commit
		eventually(t, 5*time.Second, "theirs.txt pulled with no more time passing", func() bool {
			_, ok := r.d.read("theirs.txt")
			return ok
		})
		r.d.mustRead("first.txt", "pulled by the retry round")
	})
}

// The acquire waits for each space a second at a time (the runtime's waitSpace calls WaitApplied
// with a 1 s timeout in a loop). A remote change that waits (a .git ref under git's index.lock
// here) holds the applied seq below the one it waits for. A retry round whose pull read that seq
// is not ended by those calls, so its upload, which takes longer than a second, gets through.
func TestSyncRetryRoundOutlastsTheAcquiresWaits(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	b := r.c.device("Beta", contract.DeviceLaptop)
	r.d.write(".git/index.lock", "") // git holds the index here
	var failed atomic.Bool
	inRetry := make(chan struct{}, 64)
	r.d.st.mu.Lock()
	r.d.st.onCommitCtx = func(ctx context.Context, req contract.CommitRequest) error {
		if !slices.Contains(requestPaths(req), "slow.txt") {
			return nil
		}
		if failed.CompareAndSwap(false, true) {
			return routerDown()
		}
		inRetry <- struct{}{}
		select { // a slow upload
		case <-time.After(1500 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return fmt.Errorf("storage POST /v1/ns/%s/commit: %w", testNS, ctx.Err())
		}
	}
	r.d.st.mu.Unlock()
	r.edit("slow.txt", "committed by a retry round that takes 1.5 s")
	r.until("the round to fail", 50*time.Millisecond, time.Second, r.failed)
	obj := strings.Repeat("ab", 20)
	b.writeObject(obj)
	b.write(".git/refs/heads/main", obj+"\n")
	head := b.flush()
	r.d.s.OnHead(testNS, head)
	r.settle() // the pull during the backoff: the ref waits for index.lock
	var pos int64
	if err := r.e.call(r.ctx, func(context.Context) error {
		pos = r.e.feedPos
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if applied := r.d.s.AppliedSeq(testNS); pos < head || applied >= head {
		t.Fatalf("read up to %d, applied %d, head %d: want the ref read and waiting", pos, applied, head)
	}
	r.retryRunning(inRetry)
	for i := 0; i < 5 && !r.committed("slow.txt"); i++ {
		ctx, cancel := context.WithTimeout(r.ctx, time.Second)
		err := r.d.s.WaitApplied(ctx, testNS, head)
		cancel()
		if err == nil {
			t.Fatal("WaitApplied returned under index.lock")
		}
	}
	if !r.committed("slow.txt") {
		t.Fatal("the retry round's upload did not get through while the acquire waited")
	}
	r.d.remove(".git/index.lock")
	r.until("the ref applied once git let go of the index", 250*time.Millisecond, time.Minute,
		func() bool { return r.d.s.AppliedSeq(testNS) >= head })
}

// A Flush or Rescan that fails before its scan (in its pull here: the router away) leaves its
// full scan due: the round after the backoff finds the change the watcher did not report (a space
// without a watcher, an event it missed), as when the scan or the upload failed.
func TestSyncRetriesAFlushThatFailedBeforeItsScan(t *testing.T) {
	for _, call := range []string{"Flush", "Rescan"} {
		t.Run(call, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop)
			r.d.st.Storage.FailNext("Changes", routerDown())
			r.d.write("note.txt", "written just before sleep") // no watcher report
			var err error
			if call == "Flush" {
				_, err = r.d.s.Flush(r.ctx, testNS)
			} else {
				err = r.d.s.Rescan(r.ctx, testNS)
			}
			if err == nil {
				t.Fatalf("%s succeeded", call)
			}
			r.until("note.txt committed after the failed "+call, 100*time.Millisecond, 5*time.Minute,
				func() bool { return r.committed("note.txt") })
		})
	}
}

// The commit of an edit the agent made after the last acknowledged renew fails in the engine (its
// opTimeout ran out while the process was stopped). Its retry waits for the watcher's debounce as
// well as for the backoff, as the edit would if reported now: a loss notice that comes after the
// backoff (1.5 s; debounce 2 s) still turns it into a conflict copy with the warning, whether the
// failed round scanned a folder or the whole space.
func TestSyncRetryOfALateEditWaitsForTheDebounce(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(r *retryRig)
	}{
		{"a folder", func(r *retryRig) {
			r.edit("proj/late.md", "written by the agent after the last acknowledged renew")
			r.until("the round to fail", 100*time.Millisecond, 5*time.Second, r.failed)
		}},
		{"the whole space", func(r *retryRig) {
			r.d.write("proj/late.md", "written by the agent after the last acknowledged renew")
			if err := r.d.s.Rescan(r.ctx, testNS); err == nil {
				r.t.Fatal("Rescan succeeded")
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceMachine, func(c *deviceConfig) { c.debounce = 2 * time.Second })
			time.Sleep(20 * time.Millisecond) // file times after lastAck
			lastAck := time.Now()
			time.Sleep(20 * time.Millisecond)
			r.d.st.Storage.FailNext("Commit", fmt.Errorf("storage POST /v1/ns/%s/commit: %w", testNS, context.DeadlineExceeded))
			tc.fail(r)
			r.advance(1500*time.Millisecond, 100*time.Millisecond) // the backoff (1 s) passed
			r.c.noEntry("proj/late.md")
			r.d.lost("proj", lastAck, time.Now())
			r.advance(10*time.Second, 250*time.Millisecond)
			r.c.noEntry("proj/late.md")
			var copies []string
			for _, p := range r.c.remotePaths("proj") {
				if strings.Contains(p, "(conflict from ") {
					copies = append(copies, p)
				}
			}
			if ws := r.d.warnings(contract.WarnLeaseLostEdits); len(copies) != 1 || len(ws) != 1 {
				t.Fatalf("conflict copies %v, lease_lost_edits warnings %+v", copies, ws)
			}
		})
	}
}
