//go:build darwin || linux

package sync

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the router has is on the disk of a server with the whole folder, or it waits there by its name: also when the disk was full, and
// also what git keeps in a .git (state.md §8.1, D-1368).

// wholeRig is a server with the whole folder, and a disk that a test makes full.
type wholeRig struct {
	*retryRig
	free atomic.Int64
}

func newWholeRig(t *testing.T) *wholeRig {
	t.Helper()
	w := &wholeRig{}
	w.free.Store(1 << 40)
	old := diskFree
	diskFree = func(*localFS) (int64, error) { return w.free.Load(), nil }
	w.retryRig = newRetryRig(t, contract.DeviceMachine)
	t.Cleanup(func() {
		w.d.stop()
		diskFree = old
		diskFull.Store(false)
	})
	return w
}

// put commits files as a computer.
func (w *wholeRig) put(files ...[2]string) {
	w.t.Helper()
	var changes []contract.Change
	for _, f := range files {
		base := contract.BaseAbsent()
		if en, there := w.c.entry(f[0]); there {
			base = contract.BaseVersion(en.Version)
		}
		changes = append(changes, w.c.fileChange(f[0], f[1], base))
	}
	w.c.commitAs("dev_ada", "Ada", changes...)
}

// full takes the last byte of the disk, and what comes now does not fit.
func (w *wholeRig) full(files ...[2]string) {
	w.t.Helper()
	diskFull.Store(true)
	w.free.Store(0)
	w.put(files...)
	if _, err := w.d.s.Apply(w.ctx, testNS); !contract.IsCode(err, contract.CodeInsufficientStorage) {
		w.t.Fatalf("Apply on the full disk: %v", err)
	}
}

// room gives all of the disk back, and what waited comes.
func (w *wholeRig) room() {
	w.t.Helper()
	diskFull.Store(false)
	w.free.Store(1 << 40)
	w.advance(2*gitRetry, gitRetry)
	w.d.apply()
}

func (w *wholeRig) has(files ...[2]string) {
	w.t.Helper()
	for _, f := range files {
		if got, there := w.d.read(f[0]); !there || got != f[1] {
			w.t.Errorf("%s on the server: %q (there: %v), want %q", f[0], got, there, f[1])
		}
	}
}

const wholeNotes = "app/.git/worktrees/fix/"

var (
	wholeRepo   = [2]string{"app/.git/config", "[core]\n\tbare = false\n"}
	wholeGitdir = [2]string{wholeNotes + "gitdir", "../../../../app-fix/.git\n"}
	wholeCommon = [2]string{wholeNotes + "commondir", "../..\n"}
	wholeOrig   = [2]string{wholeNotes + "ORIG_HEAD", "1234567890123456789012345678901234567890\n"}
	wholeRules  = [2]string{".gitignore", "out/\n"}
	wholeFile   = [2]string{"app/main.txt", "text\n"}
)

// The .gitignore of the linked folder waits for room on the disk, and git's notes of a worktree come meanwhile.
func TestWholeFolderNotesComeWhileARuleFileWaits(t *testing.T) {
	w := newWholeRig(t)
	w.put(wholeFile, wholeRepo)
	w.d.apply()
	w.full(wholeRules)
	w.d.s.Flush(w.ctx, testNS) // says that the disk is full
	diskFull.Store(false)      // there is room for something small, and the .gitignore has not heard of it
	w.put(wholeGitdir, wholeCommon, wholeOrig)
	w.d.s.Apply(w.ctx, testNS)
	if w.d.exists(".gitignore") {
		t.Fatal("the .gitignore does not wait any more: this test proves nothing")
	}
	w.has(wholeGitdir, wholeCommon, wholeOrig)
	w.room()
	w.has(wholeRules, wholeGitdir, wholeCommon, wholeOrig)
}

// Half of those notes are here, the other half waits for room with the .gitignore.
func TestWholeFolderHalfOfTheNotesWait(t *testing.T) {
	w := newWholeRig(t)
	w.put(wholeFile, wholeRepo, wholeGitdir, wholeCommon)
	w.d.apply()
	w.full(wholeRules, wholeOrig)
	w.d.s.Flush(w.ctx, testNS)
	w.room()
	w.has(wholeRules, wholeGitdir, wholeCommon, wholeOrig)
}

// A file that is to be fetched again waits, since the line is cut, and the feed brings the same version of it once more.
func TestWholeFolderAWaitingFileKeepsItsFetch(t *testing.T) {
	w := newWholeRig(t)
	head, message := "app/.git/HEAD", [2]string{"app/.git/COMMIT_EDITMSG", "two\n"}
	w.put(wholeFile, wholeRepo, [2]string{head, "ref: refs/heads/main\n"}, [2]string{message[0], "one\n"})
	w.d.apply()
	w.d.remove("app/.git") // a program does it, and no look has seen it yet
	cut := func(hook func(string) error) {
		w.d.st.mu.Lock()
		w.d.st.onGetBlob = hook
		w.d.st.mu.Unlock()
	}
	cut(func(string) error { return routerDown() })
	other := [2]string{"app/other.txt", "comes before what is in a .git\n"}
	w.put(other, message, [2]string{head, "ref: refs/heads/next\n"}) // the last one brings the repository back
	for _, round := range []string{"flush", "flush", "apply", "apply"} {
		var err error
		if round == "flush" {
			_, err = w.d.s.Flush(w.ctx, testNS)
		} else {
			_, err = w.d.s.Apply(w.ctx, testNS)
		}
		if !contract.IsCode(err, contract.CodeUnavailable) {
			t.Fatalf("%s with the line cut: %v", round, err)
		}
		w.d.onEngine(func(_ context.Context, e *engine) error {
			for _, p := range []string{wholeRepo[0], message[0]} {
				_, again := e.refetch[p]
				if r := e.recs[p]; r.remote() && !r.observed() && !again && e.deferred[p].path == "" {
					t.Errorf("%s is noted as known, is not on the disk, and is on no list of what waits", p)
				}
			}
			return nil
		})
	}
	cut(nil)
	w.d.apply()
	w.advance(4*gitRetry, gitRetry)
	w.d.apply()
	w.has(wholeRepo, message, other)
}

// forget has the server note paths as known without a file, as a build before D-1368 could leave them, and takes them off its disk.
func (w *wholeRig) forget(paths ...string) {
	w.t.Helper()
	w.d.onEngine(func(_ context.Context, e *engine) error {
		for _, p := range paths {
			r := *e.recs[p]
			r.Local, r.LocalName = localStat{}, ""
			e.setRec(p, &r)
		}
		e.persist()
		return nil
	})
	for _, p := range slices.Backward(paths) {
		w.d.remove(p)
	}
}

// Whatever was noted as known without being on the disk comes with the next full look, after a restart too.
func TestWholeFolderFullLookFindsWhatIsMissing(t *testing.T) {
	for _, restart := range []bool{false, true} {
		w := newWholeRig(t)
		head, ref := [2]string{"app/.git/HEAD", "ref: refs/heads/main\n"}, [2]string{"lib/.git/modules/x/ORIG_HEAD", wholeOrig[1]}
		w.put(wholeFile, wholeRepo, head, ref, wholeGitdir, wholeCommon, wholeOrig, [2]string{"app/sub/deep.txt", "deep\n"})
		w.c.commitAs("dev_ada", "Ada", contract.Change{Op: contract.OpMkdir, Path: "app/empty", Base: contract.BaseAbsent()})
		w.d.apply()
		w.forget(wholeFile[0], "app/sub", "app/sub/deep.txt", "app/empty", head[0], ref[0], wholeOrig[0], wholeGitdir[0])
		before := w.c.base.Head(testNS)
		if restart {
			w.d.restart()
			w.retryRig.e = w.d.s.engine(testNS)
		}
		w.d.flush()
		w.has(wholeFile, head, ref, wholeGitdir, wholeOrig, [2]string{"app/sub/deep.txt", "deep\n"})
		if !w.d.exists("app/empty") {
			t.Error("the empty folder is not there")
		}
		if now := w.c.base.Head(testNS); now != before {
			t.Errorf("the server sent something: head %d, was %d", now, before)
		}
	}
}

// What is rightly not on the disk is not asked for with each look: a branch in packed-refs, the notes of a worktree on another computer
// only, a .git file that leads out. And a repository that was deleted here goes, whatever of it was never here.
func TestWholeFolderAsksForNothingThatBelongsElsewhere(t *testing.T) {
	w := newWholeRig(t)
	id := "1234567890123456789012345678901234567890"
	branch, away := "app/.git/refs/heads/old", [2]string{wholeNotes + "gitdir", "/another/computer/app-fix/.git\n"}
	w.put(wholeFile, wholeRepo, [2]string{branch, id + "\n"}, away, wholeCommon, wholeOrig,
		[2]string{"lib/a.txt", "a\n"}, [2]string{"lib/.git/config", wholeRepo[1]}, [2]string{"lib/.git/worktrees/fix/gitdir", away[1]},
		[2]string{"out/.git", "gitdir: /another/computer/x\n"})
	w.d.apply()
	w.advance(2*contract.GitLockMaxWaitMs*time.Millisecond, 5*time.Second) // a branch without its commit comes at last
	w.d.apply()
	w.forget(branch)
	w.d.write("app/.git/packed-refs", "# pack-refs with: peeled fully-peeled sorted \n"+id+" refs/heads/old\n")
	w.d.flush()
	w.d.flush()
	for _, p := range []string{branch, away[0], wholeCommon[0], wholeOrig[0], "out/.git"} {
		if w.d.exists(p) {
			t.Errorf("%s came to the server", p)
		}
	}
	asked, reads := w.d.st.indexCalls(), w.d.countBlobReads("")
	for range 3 {
		w.d.flush()
	}
	if n := w.d.st.indexCalls() - asked; n > 0 || reads.Load() > 0 {
		t.Errorf("three looks asked the router %d times for entries and %d times for contents", n, reads.Load())
	}
	w.d.remove("lib/.git")
	w.d.flush()
	w.d.flush()
	if left := w.c.remotePaths("lib/.git"); len(left) > 0 {
		t.Errorf("the repository was deleted on the server, and the router still has %q", left)
	}
	if w.d.exists("lib/.git") {
		t.Error("the deleted repository is back on the server")
	}
}
