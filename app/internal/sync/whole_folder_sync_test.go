//go:build darwin || linux

package sync

import (
	"context"
	"os"
	"slices"
	"strings"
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

func newWholeRig(t *testing.T) *wholeRig { return newWholeRigOf(t, contract.DeviceMachine) }

func newWholeRigOf(t *testing.T, kind contract.DeviceKind) *wholeRig {
	t.Helper()
	w := &wholeRig{}
	w.free.Store(1 << 40)
	old := diskFree
	diskFree = func(*localFS) (int64, error) { return w.free.Load(), nil }
	w.retryRig = newRetryRig(t, kind)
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

// again ends the program of the device and starts it.
func (w *wholeRig) again() {
	w.d.restart()
	w.retryRig.e = w.d.s.engine(testNS)
}

// While nobody knows what a rule file says, all in its folder counts as left out. No delete, no move and no edit of that time is forgotten,
// whoever made it: nothing that was deleted comes back, and nothing gets a second name (D-1683).
func TestWholeFolderForgetsNothingWhileARuleFileWaits(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		for _, how := range []string{"it waits for room", "it waits for room, and the program starts again", "the program was off, and starts on a full disk", "nobody can read it"} {
			t.Run(string(kind)+", "+how, func(t *testing.T) {
				w := newWholeRigOf(t, kind)
				locked, off := how == "nobody can read it", strings.Contains(how, "was off")
				head, merge, rebase := "app/.git/HEAD", "app/.git/MERGE_HEAD", "app/.git/rebase-merge/"
				w.put(wholeFile, wholeRepo, [2]string{head, "ref: refs/heads/main\n"}, [2]string{merge, wholeOrig[1]},
					[2]string{rebase + "head-name", "refs/heads/main\n"}, [2]string{rebase + "onto", wholeOrig[1]},
					[2]string{"ada-deletes.txt", "1\n"}, [2]string{"docs/ada-deletes.txt", "2\n"}, [2]string{"docs/stays.txt", "3\n"},
					[2]string{"big/old.bin", "4\n"}, [2]string{"deleted.txt", "5\n"}, [2]string{"pics/a.txt", "6\n"}, [2]string{"pics/in/b.txt", "7\n"},
					[2]string{"edited.txt", "8\n"}, [2]string{"ada-edits.txt", "9\n"}, [2]string{"both.txt", "10\n"}, [2]string{"edited, ada deletes.txt", "11\n"})
				if locked {
					w.put(wholeRules)
				}
				w.d.apply()
				w.d.flush()
				look := func() { // it finds no rules
					w.d.s.Flush(w.ctx, testNS)
					diskFull.Store(false) // there is room for something small, and the .gitignore has not heard of it
				}
				switch {
				case locked:
					if err := os.Chmod(w.d.abs(wholeRules[0]), 0); err != nil {
						t.Fatal(err)
					}
					w.again()
					look()
				case off:
					w.d.stop()
					diskFull.Store(true)
					w.free.Store(0)
					w.put(wholeRules)
				default:
					w.full(wholeRules)
					look()
				}

				w.d.remove("big") // somebody makes room
				w.d.remove("deleted.txt")
				w.d.remove(merge) // git ends a merge and a rebase
				w.d.remove(strings.TrimSuffix(rebase, "/"))
				w.d.mv("pics", "photos")
				w.d.write("edited.txt", "8 here\n")
				w.d.write("both.txt", "10 here\n")
				w.d.write("edited, ada deletes.txt", "11 here\n")
				w.d.write("out/secret.txt", "a password\n")
				if !off {
					w.d.s.Flush(w.ctx, testNS)
				}
				w.c.commitAs("dev_ada", "Ada", w.c.del("ada-deletes.txt"), w.c.del("docs/ada-deletes.txt"), w.c.del("edited, ada deletes.txt"))
				w.put([2]string{"ada-edits.txt", "9 by Ada\n"}, [2]string{"both.txt", "10 by Ada\n"}, [2]string{head, "ref: refs/heads/next\n"})
				if off {
					w.again()
					look()
				}
				w.d.s.Apply(w.ctx, testNS)
				w.d.onEngine(func(_ context.Context, e *engine) error {
					if len(e.rulesUnknown()) == 0 {
						t.Error("the rules are known all the time: this proves nothing")
					}
					return nil
				})
				if strings.HasSuffix(how, "again") {
					w.again()
					w.d.s.Flush(w.ctx, testNS)
				}

				if locked {
					if err := os.Chmod(w.d.abs(wholeRules[0]), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				w.room()
				for range 4 {
					w.d.s.Flush(w.ctx, testNS)
					w.d.s.Apply(w.ctx, testNS)
					w.advance(2*contract.GitLockMaxWaitMs*time.Millisecond, 10*time.Second)
				}
				w.d.rescan()
				w.d.flush()

				for _, p := range []string{"ada-deletes.txt", "docs/ada-deletes.txt", "big", "big/old.bin", "deleted.txt", merge, rebase + "onto", rebase + "head-name",
					"pics/a.txt", "pics/in/b.txt"} {
					if w.d.exists(p) || w.c.exists(p) {
						t.Errorf("%s was deleted, and is back (here: %v, at the router: %v)", p, w.d.exists(p), w.c.exists(p))
					}
				}
				now := [][2]string{wholeRules, wholeFile, wholeRepo, {"docs/stays.txt", "3\n"}, {"photos/a.txt", "6\n"}, {"photos/in/b.txt", "7\n"}, {"edited.txt", "8 here\n"},
					{"ada-edits.txt", "9 by Ada\n"}, {"edited, ada deletes.txt", "11 here\n"}, {head, "ref: refs/heads/next\n"}}
				w.has(now...)
				for _, f := range now {
					if !w.c.exists(f[0]) || w.c.remoteContent(f[0]) != f[1] {
						t.Errorf("%s is not at the router as it is here", f[0])
					}
				}
				var both []string
				for _, p := range w.c.remotePaths("") {
					if strings.HasPrefix(p, "both") {
						both = append(both, w.c.remoteContent(p))
					} else if strings.Contains(p, "conflict") {
						t.Errorf("nobody else wrote there, and there is a copy: %s", p)
					}
				}
				if slices.Sort(both); !slices.Equal(both, []string{"10 by Ada\n", "10 here\n"}) {
					t.Errorf("two wrote both.txt, and the router has %q", both)
				}
				if w.c.exists("out/secret.txt") {
					t.Error("what the .gitignore leaves out went up")
				}
			})
		}
	}
}
