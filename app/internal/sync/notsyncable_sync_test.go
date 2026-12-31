//go:build darwin || linux

package sync

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a scan finds and cannot sync is kept on every device; it is no delete (state.md §8.1, D-422).

// pipe puts a named pipe at rel, in place of what is there.
func (d *device) pipe(rel string) {
	d.t.Helper()
	d.remove(rel)
	if err := syscall.Mkfifo(d.abs(rel), 0o644); err != nil {
		d.t.Fatal(err)
	}
}

func (d *device) isPipe(rel string) bool {
	fi, err := os.Lstat(d.abs(rel))
	return err == nil && fi.Mode()&os.ModeNamedPipe != 0
}

// notSyncable lists the paths a device warns about with rule not_syncable.
func (d *device) notSyncable() []string {
	var out []string
	for _, w := range d.warnings(contract.WarnUnsafePath) {
		if w.Details["rule"] == "not_syncable" {
			out = append(out, w.Details["path"].(string))
		}
	}
	slices.Sort(out)
	return out
}

func TestSyncKeepsWhatItCannotSync(t *testing.T) {
	files := map[string]string{"f.txt": "kept", "d/x.txt": "x", "d/sub/y.txt": "y", "other.txt": "o"}
	for _, partial := range []bool{true, false} {
		name := "full scan"
		if partial {
			name = "partial scan"
		}
		t.Run(name, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop, withFiles(files))
			b := r.c.device("Beta", contract.DeviceLaptop)
			b.apply()
			before := r.c.remotePaths("")
			commits := len(r.d.st.requests())

			// A pipe takes the place of a synced file, another one that of a synced folder.
			r.d.pipe("f.txt")
			r.d.pipe("d")
			if partial {
				r.e.notify([]string{"f.txt", "d"}, false)
				r.advance(time.Second, 100*time.Millisecond)
			}
			r.d.rescan()
			if got := r.c.remotePaths(""); !slices.Equal(got, before) {
				t.Fatalf("remote paths %v, want %v", got, before)
			}
			if got := r.d.st.requests()[commits:]; len(got) != 0 {
				t.Fatalf("commits for entries that cannot be synced: %+v", got)
			}
			if got := r.d.notSyncable(); !slices.Equal(got, []string{"d", "f.txt"}) {
				t.Fatalf("not_syncable warnings %v", got)
			}
			b.apply()
			for p, want := range files {
				b.mustRead(p, want)
			}

			// While they stand, rescans ask the router for nothing.
			index := r.d.st.indexCalls()
			r.d.rescan()
			r.d.rescan()
			if got := r.d.st.indexCalls(); got != index {
				t.Fatalf("%d index requests for entries that still stand", got-index)
			}

			// Another device changes the file: the pipe stays, the new version waits for its place.
			b.write("f.txt", "changed on Beta")
			b.flush()
			r.d.apply()
			if !r.d.isPipe("f.txt") || len(r.d.conflictCopies("", "f.txt")) != 0 {
				t.Fatalf("a remote change moved the local entry: %v", r.d.names(""))
			}

			// The pipes are gone: what the space has there comes back, and nothing was deleted.
			r.d.remove("f.txt")
			r.d.remove("d")
			r.d.rescan()
			r.d.mustRead("f.txt", "changed on Beta")
			r.d.mustRead("d/x.txt", "x")
			r.d.mustRead("d/sub/y.txt", "y")
			if got := r.d.notSyncable(); got != nil {
				t.Fatalf("warnings after the entries came back: %v", got)
			}
			r.d.rescan()
			if got := r.c.remotePaths(""); !slices.Equal(got, before) {
				t.Fatalf("remote paths %v, want %v", got, before)
			}
		})
	}
}

// A file that is a file again is taken as it is when it did not change, else like any file this
// device has beside another version: both are kept.
func TestSyncTakesAFileAgainThatCouldNotBeSynced(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"same.txt": "s", "edited.txt": "v1"}))
	r.d.pipe("same.txt")
	r.d.pipe("edited.txt")
	r.d.rescan()
	r.d.remove("same.txt")
	r.d.remove("edited.txt")
	r.d.write("same.txt", "s")
	r.d.write("edited.txt", "v2")
	version := r.c.mustEntry("same.txt").Version
	r.d.rescan()
	r.d.rescan()
	r.d.mustRead("same.txt", "s")
	r.d.mustRead("edited.txt", "v1")
	copies := r.d.conflictCopies("", "edited.txt")
	if len(copies) != 1 || r.c.remoteContent(copies[0]) != "v2" {
		t.Fatalf("conflict copies %v", copies)
	}
	if got := r.c.mustEntry("same.txt").Version; got != version {
		t.Fatalf("same.txt was committed again (version %d, was %d)", got, version)
	}
	if got := r.d.notSyncable(); got != nil {
		t.Fatalf("warnings %v", got)
	}
}

// An entry whose stat fails is no delete either: a folder on a mount whose server is gone answers none, nor does
// a disk that was just pulled. The scan says nothing then (D-712); a Windows PC goes on with the rest
// (TestWindowsDiskWaitsForWhatItCannotLookAt).
func TestSyncKeepsWhatItCannotLookAt(t *testing.T) {
	var broken atomic.Bool
	old := statEntry
	statEntry = func(fd dirHandle, name string) (localStat, error) {
		if broken.Load() && (name == "gone" || name == "f.txt") {
			return localStat{}, syscall.EIO
		}
		return old(fd, name)
	}
	t.Cleanup(func() { statEntry = old })
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"gone/a.txt": "a", "gone/sub/b.txt": "b", "f.txt": "f", "new.txt": "n"}))
	before, commits := r.c.remotePaths(""), len(r.d.st.requests())
	broken.Store(true)
	r.e.notify([]string{"f.txt"}, false)
	r.advance(time.Second, 100*time.Millisecond)
	if err := r.d.s.Rescan(r.ctx, testNS); !errors.Is(err, syscall.EIO) {
		t.Fatalf("a rescan that could not look at two entries: %v", err)
	}
	if got := r.c.remotePaths(""); !slices.Equal(got, before) {
		t.Fatalf("remote paths %v, want %v", got, before)
	}
	broken.Store(false)
	r.d.rescan()
	if got := r.d.notSyncable(); got != nil || len(r.d.st.requests()) != commits {
		t.Fatalf("after the stat worked again: warnings %v, commits %+v", got, r.d.st.requests()[commits:])
	}
}

// A name that the list of its folder has, and at which one look sees nothing, is no delete: a save on a Windows PC can leave a name
// without a file until the new one is there (D-1200). What really goes is a delete all the same.
func TestSyncWaitsWhereANameHasNoFileForAMoment(t *testing.T) {
	var hidden atomic.Pointer[string]
	old := statEntry
	statEntry = func(fd dirHandle, name string) (localStat, error) {
		if p := hidden.Load(); p != nil && *p == name && hidden.CompareAndSwap(p, nil) {
			return localStat{}, nil
		}
		return old(fd, name)
	}
	t.Cleanup(func() { statEntry = old })
	files := map[string]string{"notes.txt": "n", "web/deep/b.txt": "b", "shop/.git/HEAD": "ref: refs/heads/main\n", "shop/.git/description": "a shop\n",
		"shop/.git/refs/heads/main": objectID("one") + "\n"}
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(files))
	before, commits := r.c.remotePaths(""), len(r.d.st.requests())
	for _, p := range []string{"notes.txt", "web", "web/deep/b.txt", "shop/.git/description", "shop/.git/refs/heads/main", "shop/.git"} {
		name := baseOf(p)
		hidden.Store(&name)
		r.d.rescan()
		if hidden.Load() != nil {
			t.Fatalf("%s: nobody looked at it", p)
		}
		r.until(p+" to be known again", 500*time.Millisecond, time.Minute, func() bool { return len(r.d.s.PendingPaths(testNS)) == 0 })
		if got := r.d.st.requests()[commits:]; len(got) != 0 || !slices.Equal(r.c.remotePaths(""), before) {
			t.Fatalf("%s: commits %+v", p, got)
		}
	}
	if got := r.d.notSyncable(); got != nil {
		t.Fatalf("warnings %v", got)
	}
	r.d.remove("notes.txt")
	r.d.rescan()
	r.c.noEntry("notes.txt")
}

// A link that cannot be read is no delete, and no reason to scan its folder again and again. On macOS a
// link has permissions of its own, and one that another user made may give none.
func TestSyncKeepsALinkItCannotRead(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{"f.txt": "f"}))
	r.d.symlink("link", "f.txt")
	r.d.symlink("never synced", "f.txt")
	allow := func(rel string, mode uint32) error {
		return unix.Fchmodat(unix.AT_FDCWD, r.d.abs(rel), mode, unix.AT_SYMLINK_NOFOLLOW)
	}
	if err := allow("never synced", 0); err != nil {
		t.Skip("links have no permissions of their own here:", err)
	}
	r.d.rescan()
	before, commits := r.c.remotePaths(""), len(r.d.st.requests())
	if !slices.Equal(before, []string{"f.txt", "link"}) {
		t.Fatalf("remote paths %v", before)
	}
	if err := allow("link", 0); err != nil {
		t.Fatal(err)
	}
	r.e.notify([]string{"link", "never synced"}, false)
	r.advance(time.Second, 100*time.Millisecond)
	r.d.rescan()
	if got := r.c.remotePaths(""); !slices.Equal(got, before) || len(r.d.st.requests()) != commits {
		t.Fatalf("remote paths %v, want %v; commits %+v", got, before, r.d.st.requests()[commits:])
	}
	var wake time.Time
	if err := r.e.call(r.ctx, func(context.Context) error { wake = r.e.nextWake(); return nil }); err != nil {
		t.Fatal(err)
	}
	if wait := wake.Sub(r.clk.Now()); wait < time.Minute {
		t.Fatalf("the next scan is due in %v", wait)
	}
	if st, unsent := r.d.report(), r.d.s.UnsentPaths(testNS); st.State != contract.SyncIdle || st.PendingUploads != 0 || len(unsent) != 0 {
		t.Fatalf("status %s, %d up, unsent %q: it waits for nothing", st.State, st.PendingUploads, unsent)
	}
}

// A socket or a pipe the space never had is nobody's news, as before: a dev server's socket raises no
// warning. One at an ignored path does not either.
func TestSyncStaysQuietAboutSocketsItNeverHad(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{".gitignore": "tmp/\n", "tmp/keep.txt": "k", "run.txt": "r"}))
	dir, err := os.MkdirTemp("", "lf") // a socket's path is short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := os.Rename(filepath.Join(dir, "s"), r.d.abs("app.sock")); err != nil {
		t.Skip("the temp folders are on two volumes:", err)
	}
	r.d.pipe("tmp/pipe")
	r.d.rescan()
	r.c.noEntry("app.sock")
	if w := r.d.warnings(contract.WarnUnsafePath); len(w) != 0 {
		t.Fatalf("warnings %+v", w)
	}
	// Once the space has a file there, the socket in its place is.
	r.c.commitAs("dev_other", "Other", r.c.fileChange("app.sock", "a file elsewhere", contract.BaseAbsent()))
	r.d.apply()
	if got := r.d.notSyncable(); !slices.Equal(got, []string{"app.sock"}) {
		t.Fatalf("not_syncable warnings %v", got)
	}
	for _, n := range r.d.names("") {
		if strings.Contains(n, "conflict from") {
			t.Fatalf("the socket was moved: %v", r.d.names(""))
		}
	}
	// The space has nothing there any more: the warning goes with the next scan.
	e := r.c.mustEntry("app.sock")
	r.c.commitAs("dev_other", "Other", contract.Delete("app.sock", contract.BaseVersion(e.Version), false))
	r.d.rescan()
	if w := r.d.warnings(contract.WarnUnsafePath); len(w) != 0 {
		t.Fatalf("warnings %+v", w)
	}
}

// What stands for files elsewhere (Windows: a junction, a mounted volume, a file its cloud program took
// off the disk) is no delete and is never entered. The device says so also where the space has nothing,
// but not at an ignored path; it counts as a folder there.
func TestSyncKeepsWhatIsElsewhere(t *testing.T) {
	elsewhere := []string{"cloud.txt", "linked", "new", "skipped"}
	var away atomic.Bool
	old := statEntry
	statEntry = func(fd dirHandle, name string) (localStat, error) {
		st, err := old(fd, name)
		if away.Load() && st.Kind != kindNone && slices.Contains(elsewhere, name) {
			st.Kind = kindReparse
		}
		return st, err
	}
	t.Cleanup(func() { statEntry = old })
	r := newRetryRig(t, contract.DeviceLaptop, withFiles(map[string]string{
		"cloud.txt": "c", "linked/a.txt": "a", "other.txt": "o", ".gitignore": "skipped/\n"}))
	before, commits := r.c.remotePaths(""), len(r.d.st.requests())
	away.Store(true)
	r.d.write("new/inside.txt", "behind a junction")
	r.d.write("skipped/inside.txt", "behind another")
	r.d.rescan()
	r.d.rescan()
	if got := r.c.remotePaths(""); !slices.Equal(got, before) || len(r.d.st.requests()) != commits {
		t.Fatalf("remote paths %v, want %v; commits %+v", got, before, r.d.st.requests()[commits:])
	}
	if got := r.d.notSyncable(); !slices.Equal(got, []string{"cloud.txt", "linked", "new"}) {
		t.Fatalf("not_syncable warnings %v", got)
	}
	away.Store(false)
	r.d.rescan()
	r.c.mustEntry("new/inside.txt")
	r.c.noEntry("skipped/inside.txt")
	if got := r.d.notSyncable(); got != nil {
		t.Fatalf("warnings %v", got)
	}
}
