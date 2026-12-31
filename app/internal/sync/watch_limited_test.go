package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A system that has no watch for each folder, or no watcher at all (state.md §8.1, D-700).

// quietEvery is the time from one quiet look to the next.
const quietEvery = contract.WatchLimitedRescanS * time.Second

// watchesFor lets the system have n watches, as fs.inotify.max_user_watches does. It has to come before the device.
func watchesFor(t *testing.T, n int) {
	if runtime.GOOS != "linux" {
		t.Skip("inotify")
	}
	add := addWatch
	addWatch = func(w *fsnotify.Watcher, p string) error {
		if list := w.WatchList(); len(list) >= n && !slices.Contains(list, p) {
			return syscall.ENOSPC
		}
		return add(w, p)
	}
	t.Cleanup(func() { addWatch = add })
}

// here runs fn on the engine's goroutine.
func (r *retryRig) here(fn func()) {
	r.t.Helper()
	if err := r.e.call(r.ctx, func(context.Context) error { fn(); return nil }); err != nil {
		r.t.Fatal(err)
	}
}

// unwatched takes the watcher out of r and has the system give no other one until the function it returns was called. (Close waits
// for the last word of the old one.)
func (r *retryRig) unwatched() (again func()) {
	r.t.Helper()
	start := watchAfter
	var works atomic.Bool
	r.here(func() {
		watchAfter = func(root string, skip func(string) bool, notify notifyFunc) (watcher, error) {
			if !works.Load() {
				return nil, syscall.EMFILE
			}
			return start(root, skip, notify)
		}
		r.e.watch.Close()
		r.e.watch = nil
	})
	r.t.Cleanup(func() {
		r.d.stop()
		watchAfter = start
	})
	r.d.flush() // what the old one told in its last moments is done
	return func() { works.Store(true) }
}

// looks is how many looks at the whole folder there were.
func (r *retryRig) looks() (n int) {
	r.t.Helper()
	r.here(func() { n = r.e.scans })
	return n
}

// goesUpQuietly saves rel, of which no watch tells, and wants it in the router with the next quiet look and not before.
func (r *retryRig) goesUpQuietly(rel string) {
	r.t.Helper()
	var left time.Duration
	r.here(func() { left = r.e.quietAt.Sub(r.clk.Now()) })
	if left <= 5*time.Second || left > quietEvery {
		r.t.Fatalf("the next quiet look is in %v", left)
	}
	r.d.write(rel, "saved where nobody watches")
	r.advance(left-2*time.Second, time.Second)
	if r.committed(rel) {
		r.t.Fatalf("something told of %s, so this proves nothing", rel)
	}
	r.until(rel+" to go up", time.Second, 5*time.Second, func() bool { return r.committed(rel) })
}

// The system has a watch for four folders and none for the rest: a save in one of the four goes up at once, one in the others
// with the quiet look, and not with the full one of each hour.
func TestSyncWithoutAWatchForEveryFolder(t *testing.T) {
	watchesFor(t, 4)
	r := newRetryRig(t, contract.DeviceLaptop, withWatcher(20*time.Millisecond), withFiles(map[string]string{
		"a/1.txt": "1", "b/1.txt": "1", "c/1.txt": "1", "d/1.txt": "1", "e/1.txt": "1", "f/1.txt": "1"}))
	r.d.flush()
	var hourly time.Time
	r.here(func() {
		if r.e.watch == nil || !r.e.watchLimited() {
			t.Error("the watcher of the four folders is gone, or does not say what it lacks")
		}
		hourly = r.e.rescanAt
	})
	r.goesUpQuietly("f/2.txt")

	looks := r.looks()
	r.d.write("a/2.txt", "saved where the system tells")
	eventually(t, 30*time.Second, "word of a/2.txt", func() bool {
		r.e.mu.Lock()
		defer r.e.mu.Unlock()
		return r.e.dirty["a/2.txt"]
	})
	r.until("a/2.txt to go up", 20*time.Millisecond, 2*time.Second, func() bool { return r.committed("a/2.txt") })
	if got := r.looks(); got != looks {
		t.Fatalf("%d looks at the whole folder for a file in a watched one", got-looks)
	}
	r.goesUpQuietly("e/2.txt")
	r.here(func() {
		if !r.e.rescanAt.Equal(hourly) {
			t.Errorf("the quiet looks moved the full one by %v", r.e.rescanAt.Sub(hourly))
		}
	})
}

// What the watcher has stays when events were lost, and a folder that goes leaves its watch to a new one.
func TestInotifyKeepsTheWatchesItHas(t *testing.T) {
	watchesFor(t, 4)
	root := t.TempDir()
	mkdir := func(name string) {
		t.Helper()
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		mkdir(name)
	}
	var lost atomic.Bool
	w, err := startFsnotify(root, nil, func(_ []string, all bool) { lost.Store(lost.Load() || all) })
	if err != nil {
		t.Fatal("too many folders end the watcher: ", err)
	}
	defer w.Close()
	fw := w.(*fsnotifyWatcher)
	watched := func() string {
		var names []string
		for _, p := range fw.w.WatchList() {
			names = append(names, strings.TrimPrefix(strings.TrimPrefix(p, root), "/"))
		}
		slices.Sort(names)
		return strings.Join(names, " ")
	}
	if got := watched(); got != " a b c" || !fw.limited() {
		t.Fatalf("watched: %q, limited %v", got, fw.limited())
	}
	fw.w.Errors <- fsnotify.ErrEventOverflow
	eventually(t, 20*time.Second, "the walk after an overflow", lost.Load)
	if got := watched(); got != " a b c" {
		t.Fatalf("watched after an overflow: %q", got)
	}
	if err := os.Remove(filepath.Join(root, "b")); err != nil {
		t.Fatal(err)
	}
	eventually(t, 20*time.Second, "the watch of b to go", func() bool { return watched() == " a c" })
	mkdir("new")
	eventually(t, 20*time.Second, "a watch for the new folder", func() bool { return watched() == " a c new" })
}

// No watcher could start: the same, on every system. It starts when the system has one again.
func TestSyncWithoutAnyWatcher(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withWatcher(20*time.Millisecond), withFiles(map[string]string{"a/1.txt": "1"}))
	r.d.flush()
	works := r.unwatched()
	r.goesUpQuietly("a/2.txt")
	r.goesUpQuietly("b/new/3.txt")
	works()
	r.goesUpQuietly("a/4.txt")
	r.here(func() {
		if r.e.watch == nil || r.e.watchLimited() {
			t.Error("no watcher started with the last look")
		}
	})
	looks := r.looks()
	r.advance(2*quietEvery, 10*time.Second)
	if got := r.looks(); got != looks {
		t.Fatalf("%d quiet looks beside a watcher that sees all", got-looks)
	}
}

// A device whose watcher is switched off, as tests do it, has no quiet looks.
func TestNoQuietLookWithoutNeed(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"a.txt": "a"}))
	r.d.flush()
	looks := r.looks()
	r.advance(3*quietEvery, 10*time.Second)
	if got := r.looks(); got != looks {
		t.Fatalf("%d quiet looks", got-looks)
	}
}

// While the folder is away nothing is due at once again and again, and it goes on when the folder is back.
func TestAQuietLookWaitsForTheFolder(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withWatcher(20*time.Millisecond), withFiles(map[string]string{"a.txt": "a"}))
	r.d.flush()
	r.unwatched()
	away := r.d.root + "-away"
	if err := renameDir(r.d.root, away); err != nil {
		t.Fatal(err)
	}
	for range 60 {
		r.advance(5*time.Second, 5*time.Second)
		r.here(func() {
			if now := r.clk.Now(); !r.e.nextWake().After(now) {
				t.Errorf("the next look is due %v ago, and nobody could look", now.Sub(r.e.nextWake()))
			}
		})
	}
	r.here(func() {
		if r.e.rootIssue != "missing" {
			t.Errorf("the folder is away, and the device says %q", r.e.rootIssue)
		}
	})
	if err := os.WriteFile(filepath.Join(away, "b.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := renameDir(away, r.d.root); err != nil {
		t.Fatal(err)
	}
	r.until("what changed meanwhile", time.Second, time.Minute, func() bool { return r.committed("b.txt") })
	r.c.mustEntry("a.txt")
}

// A folder that this program may not read is not missing, and nothing of it is deleted: also when the right goes while its handle is
// open. It goes on by itself once the right is back.
func TestAFolderThatMayNotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("nobody takes this user's rights away with a mode")
	}
	r := newRetryRig(t, contract.DeviceLaptop, withWatcher(20*time.Millisecond), withFiles(map[string]string{"a.txt": "a", "d/b.txt": "b"}))
	r.d.flush()
	t.Cleanup(func() { os.Chmod(r.d.root, 0o755) })
	for _, mode := range []os.FileMode{0o000, 0o600, 0o300} { // all of it, the way in, the names
		if err := os.Chmod(r.d.root, mode); err != nil {
			t.Fatal(err)
		}
		r.advance(2*time.Minute, 5*time.Second)
		r.here(func() {
			if r.e.rootIssue != "missing" || r.e.noRight != contract.NoRightUser {
				t.Errorf("%o: the device says %q, %q", mode, r.e.rootIssue, r.e.noRight)
			}
		})
		rep := r.e.report()
		if rep.State != contract.SyncPausedRootMissing || rep.LastError == nil || rep.LastError.Details["noRight"] != contract.NoRightUser {
			t.Errorf("%o: the status is %s, %+v", mode, rep.State, rep.LastError)
		}
		r.c.mustEntry("a.txt")
		r.c.mustEntry("d/b.txt")
		if err := os.Chmod(r.d.root, 0o755); err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("after-%o.txt", mode)
		r.d.write(name, "new")
		r.until("a file from after it", time.Second, time.Minute, func() bool { return r.committed(name) })
		if rep := r.e.report(); rep.LastError != nil {
			t.Errorf("%o: it is back, and the status still says %+v", mode, rep.LastError)
		}
	}
	r.c.mustEntry("a.txt")
	r.c.mustEntry("d/b.txt")

	// A folder that is gone is missing, as before.
	if err := renameDir(r.d.root, r.d.root+"-away"); err != nil {
		t.Fatal(err)
	}
	r.advance(time.Minute, 5*time.Second)
	if rep := r.e.report(); rep.State != contract.SyncPausedRootMissing || rep.LastError != nil && rep.LastError.Details["noRight"] != nil {
		t.Errorf("without the folder: %s, %+v", rep.State, rep.LastError)
	}
}

// 100 files that the router cannot give wait for the full look of each hour: a quiet one asks the router for nothing.
func TestAQuietLookAsksTheHubForNothing(t *testing.T) {
	const files = 100
	r := newRetryRig(t, contract.DeviceLaptop, withWatcher(20*time.Millisecond), withFiles(map[string]string{"a/1.txt": "1"}))
	r.d.flush()
	r.unwatched()
	var gone atomic.Bool
	gone.Store(true)
	r.d.st.mu.Lock()
	r.d.st.onGetBlob = func(string) error {
		if gone.Load() {
			return contract.NewError(contract.CodeNotFound, "no such chunk")
		}
		return nil
	}
	r.d.st.mu.Unlock()
	b := r.c.device("Beta", contract.DeviceLaptop)
	for i := range files {
		b.write(fmt.Sprintf("late/%d.txt", i), fmt.Sprint("text ", i))
	}
	b.flush()
	r.d.apply()
	r.until("a warning for each of them", 10*time.Second, 40*time.Minute, func() bool { return len(r.d.warnings(contract.WarnUnsafePath)) == files })
	r.d.rescan() // the hour begins anew

	var asked atomic.Int64
	r.d.st.mu.Lock()
	r.d.st.onAsk = func() error { asked.Add(1); return nil }
	r.d.st.mu.Unlock()
	said, looks := r.d.asked(), r.looks()
	before := said()
	r.advance(5*quietEvery, 10*time.Second)
	if got := r.looks() - looks; got < 4 || got > 5 {
		t.Fatalf("%d quiet looks in ten minutes", got)
	}
	if got := said(); got != before || asked.Load() != 0 {
		t.Fatalf("the quiet looks sent %d requests: before %s\nafter %s", asked.Load(), before, got)
	}
	if got := len(r.d.warnings(contract.WarnUnsafePath)); got != files {
		t.Fatalf("%d warnings are left", got)
	}

	gone.Store(false)
	r.until("the look of the hour", 10*time.Second, time.Hour, func() bool { return len(r.d.warnings(contract.WarnUnsafePath)) == 0 })
	for i := range files {
		r.d.mustRead(fmt.Sprintf("late/%d.txt", i), fmt.Sprint("text ", i))
	}
}

// noBigFiles stands for the part of the big files on a computer that has none. It counts how often it is told to look at all.
type noBigFiles struct{ told atomic.Int64 }

func (*noBigFiles) On() (on, known bool)                        { return true, true }
func (*noBigFiles) Has(string, string) (contract.DataSet, bool) { return contract.DataSet{}, false }
func (*noBigFiles) Release(context.Context, string, string, int64) (contract.DataStat, error) {
	return contract.DataStat{}, nil
}
func (b *noBigFiles) Scanned(string)         { b.told.Add(1) }
func (*noBigFiles) Changed(string, []string) {}

// A quiet look leaves the big files alone, which can be many and long to read: the full one of each hour tells them.
func TestAQuietLookLeavesTheBigFilesAlone(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withWatcher(20*time.Millisecond), withFiles(map[string]string{"a.txt": "a"}))
	r.d.flush()
	r.unwatched()
	big := &noBigFiles{}
	r.here(func() { r.e.s.deps.Data = big })
	r.d.rescan() // the hour begins anew
	told, looks := big.told.Load(), r.looks()
	r.advance(5*quietEvery, 10*time.Second)
	if got := r.looks() - looks; got < 4 || got > 5 {
		t.Fatalf("%d quiet looks in ten minutes", got)
	}
	if got := big.told.Load() - told; got != 0 {
		t.Fatalf("the quiet looks had all big files looked at %d times", got)
	}
	r.until("the look of the hour", 10*time.Second, time.Hour, func() bool { return big.told.Load() == told+1 })
}

// The flush of a release does not trust a watcher that has no watch for every folder.
func TestTheSecondFlushWithoutEveryWatch(t *testing.T) {
	watchesFor(t, 3)
	r := newRetryRig(t, contract.DeviceLaptop, withWatcher(20*time.Millisecond), withFiles(map[string]string{
		"a/1.txt": "1", "b/1.txt": "1", "c/1.txt": "1", "d/1.txt": "1"}))
	r.d.flush()
	r.d.write("d/2.txt", "saved right before the release")
	r.here(func() {
		if _, err := r.e.flushRest(r.ctx); err != nil {
			t.Error(err)
		}
	})
	if !r.committed("d/2.txt") {
		t.Fatal("the flush missed a save in a folder without a watch")
	}
}

// Folders that nobody may read, one of them ignored by git, end no watcher and are no reason for a quiet look (D-689).
func TestAFolderNobodyMayReadIsNoQuietLook(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		t.Skip("inotify, for a user who may not read everything")
	}
	closed := func(d *device) {
		for _, dir := range []string{"pgdata", "own"} {
			if err := setClosed(d.abs(dir), true); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = setClosed(d.abs(dir), false) })
		}
	}
	r := newRetryRig(t, contract.DeviceLaptop, withWatcher(20*time.Millisecond), withFiles(map[string]string{
		".gitignore": "pgdata/\n", "pgdata/base/1": "1", "own/x.txt": "x", "web/1.txt": "1"}),
		withBefore(closed))
	r.d.flush()
	r.here(func() {
		if r.e.watch == nil || r.e.watchLimited() {
			t.Error("a folder that nobody may read ends the watcher, or limits it")
		}
	})
	looks := r.looks()
	r.advance(3*quietEvery, 10*time.Second)
	if got := r.looks(); got != looks {
		t.Fatalf("%d quiet looks", got-looks)
	}
	r.d.write("web/2.txt", "2")
	eventually(t, 30*time.Second, "web/2.txt to go up", func() bool {
		r.advance(20*time.Millisecond, 20*time.Millisecond)
		return r.committed("web/2.txt")
	})
}

// Only a system without another watch counts as one.
func TestWhatUsesUpTheWatches(t *testing.T) {
	for err, want := range map[error]bool{
		nil: false, syscall.ENOSPC: true, &os.PathError{Op: "watch", Path: "x", Err: syscall.ENOSPC}: true,
		syscall.EMFILE: false, syscall.EACCES: false, errors.New("other"): false,
	} {
		fw := &fsnotifyWatcher{}
		if got := fw.usedUp(err); got != want || fw.limited() != want {
			t.Errorf("%v: %v, limited %v, want %v", err, got, fw.limited(), want)
		}
	}
}
