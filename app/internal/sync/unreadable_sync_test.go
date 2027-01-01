//go:build darwin || linux

package sync

import (
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the owner's user may not read, and what the disk does not give (state.md §8.1, D-689): the rest syncs, one line names it,
// and nobody is told that all is in sync.

// mode sets the permissions of rel, and gives them back when the test ends.
func (d *device) mode(rel string, mode fs.FileMode) {
	d.t.Helper()
	if os.Geteuid() == 0 {
		d.t.Skip("root may read everything")
	}
	if err := os.Chmod(d.abs(rel), mode); err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { _ = os.Chmod(d.abs(rel), 0o755) })
}

// unreadable are the paths that a warning says nobody may read here.
func (d *device) unreadable() []string {
	var out []string
	for _, w := range d.warnings(contract.WarnInvalidName) {
		if w.Details["rule"] == ruleUnreadable {
			out = append(out, w.Details["path"].(string))
		}
	}
	slices.Sort(out)
	return out
}

func (r *retryRig) wantUnreadable(when string, want ...string) {
	r.t.Helper()
	if got := r.d.unreadable(); !slices.Equal(got, want) {
		r.t.Fatalf("%s: a warning says that nobody may read %q here, want %q", when, got, want)
	}
	if st := r.now(); st.State != contract.SyncIdle || st.PendingUploads != 0 || st.LastError != nil {
		r.t.Fatalf("%s: %s with %d to send and the error %v", when, st.State, st.PendingUploads, st.LastError)
	}
}

func TestSyncGoesOnPastAFolderNobodyMayRead(t *testing.T) {
	for name, mode := range map[string]fs.FileMode{"closed": 0, "only its names": 0o400} {
		t.Run(name, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"web/a.txt": "a", "data/x.txt": "x", "data/in/y.txt": "y"}))
			r.d.mode("data", mode)
			r.e.notify([]string{"data"}, false)
			r.edit("web/b.txt", "b")
			r.until("the file beside it", 100*time.Millisecond, 10*time.Second, func() bool { return r.committed("web/b.txt") })
			r.settle()
			r.wantUnreadable("a look at some folders", "data")
			r.d.rescan()
			r.wantUnreadable("a look at everything", "data")
			r.d.wantUnsent("data/ 0 held")
			if got := r.d.s.PendingPaths(testNS); len(got) != 0 {
				t.Fatalf("a release names %q", got)
			}

			// It is there when the daemon starts.
			r.d.stop()
			r.d.write("web/c.txt", "c")
			r.d.start()
			r.e = r.d.s.engine(testNS)
			r.until("what changed meanwhile", 100*time.Millisecond, 10*time.Second, func() bool { return r.committed("web/c.txt") })
			r.settle()
			r.wantUnreadable("after a restart", "data")
			for _, p := range []string{"data/x.txt", "data/in/y.txt"} {
				r.c.mustEntry(p)
			}

			// It opens again, with changes that nobody saw.
			r.d.mode("data", 0o755)
			r.d.write("data/in/deep/new.txt", "new")
			r.d.write("data/in/y.txt", "y, edited")
			r.d.remove("data/x.txt")
			r.e.notify([]string{"data"}, false)
			r.until("what is in it", 100*time.Millisecond, 10*time.Second, func() bool {
				return r.committed("data/in/deep/new.txt") && r.c.remoteContent("data/in/y.txt") == "y, edited" && !r.committed("data/x.txt")
			})
			r.settle()
			r.wantUnreadable("open again")
			r.d.flush()
			r.d.wantUnsent("")
		})
	}
}

// A folder that nobody may read has another name now, or one above it has: what the router has of it stays until it can be read.
func TestSyncKeepsAClosedFolderThatMoved(t *testing.T) {
	for _, c := range []struct{ from, to, closed, now string }{
		{"data", "store", "data", "store"},
		{"app", "shop", "app/data", "shop/data"},
	} {
		t.Run(c.from, func(t *testing.T) {
			files := map[string]string{"notes.md": "n", c.closed + "/x.txt": "x", c.closed + "/in/y.txt": "y", c.from + "/beside.txt": "b"}
			if c.closed == c.from {
				delete(files, c.from+"/beside.txt")
			}
			r := newRetryRig(t, contract.DeviceLaptop, withFiles(files))
			r.d.mode(c.closed, 0)
			if err := os.Rename(r.d.abs(c.from), r.d.abs(c.to)); err != nil {
				t.Fatal(err)
			}
			r.t.Cleanup(func() { _ = os.Chmod(r.d.abs(c.now), 0o755) })
			r.e.notify([]string{c.from, c.to}, false)
			r.advance(5*time.Second, 200*time.Millisecond)
			r.d.rescan()
			text := map[string]string{"x.txt": "x", "in/y.txt": "y"}
			for rel, want := range text {
				if got := r.c.remoteContent(c.closed + "/" + rel); got != want {
					t.Fatalf("the router has %q at %s/%s, want %q", got, c.closed, rel, want)
				}
			}
			r.wantUnreadable("closed", c.now)

			if err := os.Chmod(r.d.abs(c.now), 0o755); err != nil {
				t.Fatal(err)
			}
			r.e.notify([]string{c.now}, false)
			r.until("the new place", time.Second, time.Minute, func() bool { return r.committed(c.now+"/in/y.txt") && !r.committed(c.from) })
			for rel, want := range text {
				if got := r.c.remoteContent(c.now + "/" + rel); got != want {
					t.Fatalf("the router has %q at %s/%s, want %q", got, c.now, rel, want)
				}
			}
			r.settle()
			r.wantUnreadable("open again")
		})
	}
}

func TestSyncNamesAFileNobodyMayRead(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"notes.md": "n"}))
	r.d.write("data/base.bin", "of root")
	r.d.write("data/other.bin", "of root")
	r.d.mode("data/base.bin", 0)
	r.d.mode("data/other.bin", 0)
	r.edit("data/mine.txt", "mine")
	r.e.notify([]string{"data/base.bin", "data/other.bin"}, false)
	r.until("the file beside them", 100*time.Millisecond, 10*time.Second, func() bool { return r.committed("data/mine.txt") })
	r.settle()
	r.wantUnreadable("closed", "data/base.bin", "data/other.bin")
	r.d.remove("data/other.bin")
	r.d.mode("data/base.bin", 0o644)
	r.e.notify([]string{"data/base.bin", "data/other.bin"}, false)
	r.until("the file", 100*time.Millisecond, 10*time.Second, func() bool { return r.committed("data/base.bin") })
	r.settle()
	r.wantUnreadable("open again")
}

// The disk says nothing of a file that is known here: a round that ended so has looked at nothing, and the folder is not level
// before one gets through. The status names the file.
func TestSyncADamagedDiskIsNotInSync(t *testing.T) {
	var broken atomic.Bool
	old := statEntry
	statEntry = func(fd dirHandle, name string) (localStat, error) {
		if broken.Load() && name == "f.txt" {
			return localStat{}, syscall.EIO
		}
		return old(fd, name)
	}
	t.Cleanup(func() { statEntry = old })
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"shop/f.txt": "f"}))
	broken.Store(true)
	r.edit("shop/new.txt", "n")
	r.advance(5*time.Second, 200*time.Millisecond)
	for range 3 {
		st := r.now()
		if st.State != contract.SyncError || st.PendingUploads != 1 || st.LastError.Code != contract.CodeInternal || st.LastError.Details["path"] != "shop/f.txt" {
			t.Fatalf("%s with %d to send, error %+v", st.State, st.PendingUploads, st.LastError)
		}
		r.advance(20*time.Minute, 10*time.Second)
	}
	broken.Store(false)
	r.until("the new file", time.Second, time.Minute, func() bool { return r.committed("shop/new.txt") })
	r.settle()
	wantCounts(t, "at the end", r.now(), contract.SyncIdle, 0, 0)
}

// The disk of an idle folder is taken out, and no event says so.
func TestSyncFindsOutThatItsDiskIsGone(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"notes.md": "n"}))
	r.advance(5*time.Minute, 10*time.Second)
	wantCounts(t, "before", r.now(), contract.SyncIdle, 0, 0)
	away := r.d.root + ".away"
	if err := os.Rename(r.d.root, away); err != nil {
		t.Fatal(err)
	}
	r.advance((contract.RootLookIntervalMs+1000)*time.Millisecond, time.Second)
	if st := r.now(); st.State != contract.SyncPausedRootMissing {
		t.Fatalf("the folder is gone, and it says %s", st.State)
	}
	if err := os.Rename(away, r.d.root); err != nil {
		t.Fatal(err)
	}
	r.until("it is back", time.Second, time.Minute, func() bool { return r.now().State == contract.SyncIdle })
}

// A git that was killed leaves its lock: what waits for it has a reason by then, until the lock is gone.
func TestSyncNamesAGitLockThatStays(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"p/.git/HEAD": "ref: refs/heads/main\n", "p/a.txt": "a"}))
	locked := func() []string { return r.e.warnedKeys(contract.WarnGitLocked) }
	r.d.write("p/.git/index.lock", "")
	r.edit("p/.git/HEAD", "ref: refs/heads/other\n")
	r.advance(9*time.Minute, 10*time.Second)
	if got := locked(); len(got) != 0 {
		t.Fatalf("named after nine minutes: %q", got)
	}
	r.advance(2*time.Minute, 10*time.Second)
	if got := locked(); !slices.Equal(got, []string{"p/.git"}) {
		t.Fatalf("after eleven minutes a warning names %q", got)
	}
	wantCounts(t, "with the lock", r.now(), contract.SyncSyncing, 1, 0)
	// Its change is taken back, so nothing asks for the lock any more.
	r.edit("p/.git/HEAD", "ref: refs/heads/main\n")
	r.d.remove("p/.git/index.lock")
	r.e.notify([]string{"p/.git/index.lock"}, false)
	r.until("the end of the warning", time.Second, time.Minute, func() bool { return len(locked()) == 0 && r.now().State == contract.SyncIdle })
}

// While the router does not answer no round looks at the folder. What changes beside a refused file counts all the same.
func TestSyncCountsBesideARefusedFileWithoutTheRouter(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"old.txt": "old"}))
	defer r.d.refuseFile("bad.bin")()
	r.edit("bad.bin", "refused")
	r.until("the refusal", 50*time.Millisecond, time.Minute, func() bool { return len(r.now().Problems) == 1 })
	wantCounts(t, "with the refusal", r.now(), contract.SyncError, 1, 0)
	r.d.hook(func(st *testStorage) {
		st.onAsk = func() error { return contract.NewError(contract.CodeUnavailable, "away") }
	})
	r.commitElsewhere()
	r.edit("new.txt", "beside it")
	r.advance(2*time.Minute, time.Second)
	if st := r.now(); st.State != contract.SyncError || st.PendingUploads != 2 {
		t.Fatalf("%s with %d to send, want both files", st.State, st.PendingUploads)
	}
	r.d.hook(func(st *testStorage) { st.onAsk = nil })
}

// commitElsewhere has another device commit something and tells this one.
func (r *retryRig) commitElsewhere() {
	r.t.Helper()
	res := r.c.commitAs("dev_other", "Other", r.c.fileChange("other/"+strings.ToLower(r.t.Name())+".txt", "of another device", contract.BaseAbsent()))
	r.d.s.OnHead(testNS, res.Seq)
	r.settle()
}

// An ignore file that this user may not read, in a folder that is new and after a restart in one that was synced: nobody knows what stays
// here, so what changes there waits, and the file is named. Once it can be read all goes up, and what it names stays.
func TestSyncNamesAnIgnoreFileNobodyMayRead(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"old/.gitignore": "keys.txt\n", "old/a.txt": "a"}))
	r.d.stop()
	r.d.write("old/a.txt", "a, edited")
	r.d.write("new/.gitignore", "keys.txt\n")
	r.d.write("new/keys.txt", "k")
	r.d.write("new/b.txt", "b")
	r.d.mode("old/.gitignore", 0)
	r.d.mode("new/.gitignore", 0)
	r.d.start()
	r.e = r.d.s.engine(testNS)
	r.settle()
	r.c.noEntry("new/keys.txt")
	want := []string{"new/.gitignore"}
	if r.c.remoteContent("old/a.txt") != "a, edited" { // a computer may still know its rules (state.md §10.1)
		want = append(want, "old/.gitignore")
	}
	if got := r.d.unreadable(); !slices.Equal(got, want) || r.committed("new/b.txt") {
		t.Fatalf("a warning says that nobody may read %q, want %q", got, want)
	}
	r.d.mode("old/.gitignore", 0o644)
	r.d.mode("new/.gitignore", 0o644)
	r.d.rescan()
	// The edit goes up. Where the computer did not know the rules any more, it lies beside the version from before (state.md §10.1).
	edit := func() bool {
		copies := r.d.conflictCopies("old", "a.txt")
		return r.c.remoteContent("old/a.txt") == "a, edited" ||
			len(copies) == 1 && r.committed("old/"+copies[0]) && r.c.remoteContent("old/"+copies[0]) == "a, edited" && r.c.remoteContent("old/a.txt") == "a"
	}
	r.until("all that waited", time.Second, 10*time.Minute, func() bool {
		return r.committed("new/b.txt") && edit()
	})
	r.settle()
	r.c.noEntry("new/keys.txt")
	r.wantUnreadable("open again")
}

// Two names of a folder that other machines take for one, where this user may rename neither: the one that stays here is named, until one of
// them has another name.
func TestSyncNamesATwinThatItMayNotRename(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"n.md": "n"}))
	one, two := "docs/caf\u00e9.md", "docs/cafe\u0301.md"
	r.d.write(one, "one")
	r.d.write(two, "two")
	if names, err := os.ReadDir(r.d.abs("docs")); err != nil || len(names) != 2 {
		t.Skipf("this disk takes the two names for one: %d %v", len(names), err)
	}
	r.d.mode("docs", 0o555)
	named := func() (out []string) {
		for _, w := range r.d.warnings(contract.WarnInvalidName) {
			if w.Details["rule"] == ruleTwin {
				out = append(out, w.Details["path"].(string)+" for "+w.Details["existing"].(string))
			}
		}
		return out
	}
	r.d.rescan()
	r.settle()
	if got := named(); !slices.Equal(got, []string{two + " for " + one}) || r.c.remoteContent(one) != "one" {
		t.Fatalf("named %q", got)
	}
	r.d.mode("docs", 0o755)
	if err := os.Rename(r.d.abs(two), r.d.abs("docs/other.md")); err != nil {
		t.Fatal(err)
	}
	r.e.notify([]string{"docs/other.md"}, false)
	r.until("the other one", 100*time.Millisecond, 10*time.Second, func() bool { return r.committed("docs/other.md") })
	r.settle()
	if got := named(); len(got) != 0 {
		t.Fatalf("still named: %q", got)
	}
}
