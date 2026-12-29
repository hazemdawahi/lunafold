package sync

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// One computer deletes a repository, or gives it another name, while somebody commits in it on another one. File by file
// only what changed there would stay: a branch without a HEAD, a commit without the ones before it. The repository stays
// as a whole, the commit is on its branch on both, and both come to rest (state.md §12.3, D-1133).

// goneRepo has the project proj on both devices: two commits on main, the branch old, and a repository of its own in
// proj/sub. The device numbered maker made all of it, so its objects are that one's.
func goneRepo(t *testing.T, maker int, opts ...deviceOption) (r *repo, here, there *device) {
	t.Helper()
	return goneRepoOf(t, "Mac", maker, opts...)
}

// goneRepoOf is goneRepo with another git authority.
func goneRepoOf(t *testing.T, authority string, maker int, opts ...deviceOption) (r *repo, here, there *device) {
	t.Helper()
	r = newRepoWith(t, authority, opts, "Mac", "Second")
	d := r.devs[maker]
	for _, dir := range []string{"proj/sub", "proj"} {
		d.write(dir+"/a.txt", dir+" one\n")
		d.gitIn(dir, "init", "-q", "-b", "main")
		d.commitIn(dir, "one")
		d.gitIn(dir, "branch", "old")
		d.commitIn(dir, "two")
	}
	r.settle()
	return r, r.devs[0], r.devs[1]
}

// goneWays are what the other computer does to the repository in dir, in which this one commits.
var goneWays = []struct {
	name, dir string
	do        func(d *device)
}{
	{"renamed", "proj", func(d *device) { d.mv("proj", "renamed") }},
	{"deleted", "proj", func(d *device) { d.remove("proj") }},
	{"its .git deleted", "proj", func(d *device) { d.remove("proj/.git") }},
	{"a repository inside deleted", "proj/sub", func(d *device) { d.remove("proj/sub") }},
}

// goneWork is what this computer does in it meanwhile, and the name that git has for the commit then.
var goneWork = []struct {
	name, ref string
	do        func(d *device, dir string)
}{
	{"a commit", "main", func(d *device, dir string) { d.commitIn(dir, "mine") }},
	{"a new branch", "train", func(d *device, dir string) {
		d.gitIn(dir, "checkout", "-q", "-b", "train")
		d.commitIn(dir, "mine")
		d.commitIn(dir, "mine too")
	}},
	{"a commit, packed", "main", func(d *device, dir string) {
		d.commitIn(dir, "mine")
		d.gitIn(dir, "pack-refs", "--all")
	}},
	{"no branch", "HEAD", func(d *device, dir string) {
		d.gitIn(dir, "checkout", "-q", "--detach")
		d.commitIn(dir, "mine")
	}},
	{"a stash", "refs/stash", func(d *device, dir string) {
		d.write(dir+"/one.txt", "put away\n")
		d.gitIn(dir, "stash", "-q")
	}},
}

// goneOrders are the ways in which the two meet: whose version stays in the .git (state.md §12.3), which computer made the
// repository, and whether the other one hears of the work before its delete goes out.
var goneOrders = []struct {
	name, authority string
	maker           int
	workFirst       bool
}{
	{"the work arrives first", "Mac", 0, true},
	{"the work arrives first, the other one has the say", "Second", 1, true},
	{"the delete arrives first", "Mac", 1, false},
}

// history are the commits that ref has in dir, the newest first, also when they are of one second. Git may not look for them
// in the repository above, as it does for a .git that is none.
func (d *device) history(dir, ref string) string {
	d.t.Helper()
	return d.gitIn(dir, "--git-dir=.git", "rev-list", "--topo-order", ref)
}

// whole fails unless every repository of every device is one that git reads to its end, and dir has the history want
// at ref on all of them.
func (r *repo) whole(dir, ref, want string) {
	r.t.Helper()
	for _, d := range r.devs {
		err := filepath.WalkDir(d.root, func(path string, ent fs.DirEntry, err error) error {
			if err != nil || !ent.IsDir() || ent.Name() != ".git" {
				return err
			}
			rel, _ := filepath.Rel(d.root, path)
			if has := d.names(filepath.ToSlash(rel)); slices.Equal(has, []string{"hooks"}) {
				return filepath.SkipDir // they never sync, so they stay where git made them
			}
			if out, err := d.fsck(filepath.Dir(path)); err != nil {
				r.t.Errorf("%s: %s has %v and is not whole: %v\n%s", d.name, rel, d.names(filepath.ToSlash(rel)), err, out)
			}
			return filepath.SkipDir
		})
		if err != nil {
			r.t.Error(err)
		}
		if !d.exists(dir + "/.git/HEAD") {
			r.t.Errorf("%s: %s is no repository any more", d.name, dir)
		} else if got, err := d.tryGit(dir, "--git-dir=.git", "rev-list", "--topo-order", ref); err != nil || got != want {
			r.t.Errorf("%s: %s has at %s\n%s\nwant\n%s", d.name, dir, ref, got, want)
		}
	}
	r.rests()
}

// looksAgain has d take the second look at objects that git deleted there, which comes a moment later (stillGoing).
func (d *device) looksAgain() {
	d.t.Helper()
	for end := time.Now().Add(3 * gitRetry); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		soon := 0
		d.onEngine(func(_ context.Context, e *engine) error { soon = e.soonBack(); return nil })
		if soon == 0 {
			return
		}
		d.flush()
	}
	d.t.Errorf("%s: what git deleted there does not come back", d.name)
}

// rests fails unless nothing waits on any device, at the latest after the second look at what git deleted.
func (r *repo) rests() {
	r.t.Helper()
	deadline := time.Now().Add(3 * gitRetry)
	for _, d := range r.devs {
		for {
			st := d.s.Status()[0]
			if st.State == contract.SyncIdle && st.PendingUploads+st.PendingDownloads == 0 {
				break
			} else if time.Now().After(deadline) {
				r.t.Errorf("%s does not rest: %+v", d.name, st)
				break
			}
			time.Sleep(50 * time.Millisecond)
			d.flush()
		}
	}
}

// fsck has git read all of the repository in the folder with the full path dir.
func (d *device) fsck(dir string) (string, error) {
	rel, err := filepath.Rel(d.root, dir)
	if err != nil {
		return "", err
	}
	return d.tryGit(filepath.ToSlash(rel), "--git-dir=.git", "fsck", "--no-dangling")
}

// apart has every delete of d go by itself, the objects of a repository in a commit after the rest, as from a computer
// on which others change something all the time. The function that it returns ends that.
func (d *device) apart() (end func()) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	n := 0
	d.st.onChanges = func() {
		n++
		d.s.OnHead(testNS, d.c.commitAs("dev_other", "Other", d.c.fileChange(fmt.Sprintf("other%d.txt", n), "x", contract.BaseAbsent())).Seq)
	}
	return func() {
		d.st.mu.Lock()
		defer d.st.mu.Unlock()
		d.st.onChanges = nil
	}
}

// Every way meets every work, and both meet every order.
func TestGitGoneWhileTheOtherOneWorks(t *testing.T) {
	for i, way := range goneWays {
		for j, work := range goneWork {
			order := goneOrders[(i+j)%len(goneOrders)]
			t.Run(way.name+", "+work.name+", "+order.name, func(t *testing.T) {
				r, here, there := goneRepoOf(t, order.authority, order.maker)
				work.do(here, way.dir)
				want := here.history(way.dir, work.ref)
				way.do(there)
				if order.workFirst {
					here.flush()
				}
				there.flush()
				r.settle()
				r.whole(way.dir, work.ref, want)
				if way.name == "renamed" {
					r.renamed(want)
				}
			})
		}
	}
}

// renamed fails unless the project's new name has the repository as it was: want without its newest commits.
func (r *repo) renamed(want string) {
	r.t.Helper()
	for _, d := range r.devs {
		if got := d.history("renamed", "main"); !strings.HasSuffix(want, got) {
			r.t.Errorf("%s: the renamed project has the commits\n%s\nwant those before\n%s", d.name, got, want)
		}
		if out, err := d.fsck(d.abs("renamed")); err != nil {
			r.t.Errorf("%s: the renamed project is not whole: %v\n%s", d.name, err, out)
		}
	}
}

// Git writes the index anew all the time, with every git status of an editor. That is no work: the repository goes, and
// its index, which names objects that no device has any more, does not wait on the others.
func TestGitGoneThoughItsIndexIsNew(t *testing.T) {
	for i, way := range goneWays {
		for j, order := range goneOrders {
			if (i+j)%2 != 0 {
				continue
			}
			t.Run(way.name+", "+order.name, func(t *testing.T) {
				r, here, there := goneRepoOf(t, order.authority, 1)
				want, before := here.history(way.dir, "main"), ""
				if before, _ = here.read(way.dir + "/.git/index"); before == "" {
					t.Fatal("there is no index")
				}
				here.gitIn(way.dir, "update-index", "-q", "--refresh")
				if now, _ := here.read(way.dir + "/.git/index"); now == before {
					t.Fatal("git wrote no new index")
				}
				way.do(there)
				if order.workFirst {
					here.flush()
				}
				there.flush()
				r.settle()
				r.rests()
				for _, d := range r.devs {
					if d.exists(way.dir + "/.git") {
						t.Errorf("%s still has %v", d.name, d.names(way.dir+"/.git"))
					}
				}
				if left := r.c.remotePaths(way.dir + "/.git"); len(left) > 0 {
					t.Errorf("the router still has %v", left)
				}
				if way.name == "renamed" {
					r.renamed(want)
				}
			})
		}
	}
}

// Git add and git commit are two steps, and the delete can come between them. What is staged is work like a commit: the
// repository stays, and git goes on with it.
func TestGitGoneWhileSomethingIsStaged(t *testing.T) {
	for i, way := range goneWays {
		for j, order := range goneOrders {
			if (i+j)%2 != 0 {
				continue
			}
			t.Run(way.name+", "+order.name, func(t *testing.T) {
				r, here, there := goneRepoOf(t, order.authority, order.maker)
				want := here.history(way.dir, "main")
				here.write(way.dir+"/staged.txt", "staged\n")
				here.gitIn(way.dir, "add", "staged.txt")
				way.do(there)
				if order.workFirst {
					here.flush()
				}
				there.flush()
				r.settle()
				r.whole(way.dir, "main", want)
				for _, d := range r.devs {
					if got := d.gitIn(way.dir, "--git-dir=.git", "diff", "--cached", "--name-only"); got != "staged.txt" {
						t.Errorf("%s: %q is staged", d.name, got)
					}
				}
				if way.name == "renamed" {
					r.renamed(want)
				}
				here.gitIn(way.dir, "commit", "-q", "-m", "mine")
				want = here.history(way.dir, "main")
				r.settle()
				r.whole(way.dir, "main", want)
			})
		}
	}
}

// The commits of a linked worktree and of a submodule stand in the .git of the project too.
func TestGitGoneWhileOneWorksBesideIt(t *testing.T) {
	for i, c := range []struct {
		name, git, ref string
		make, work     func(d *device)
	}{
		{"a linked worktree", ".git/worktrees/tree", "HEAD",
			func(d *device) { d.gitIn("proj", "worktree", "add", "-q", "--detach", "../tree") },
			func(d *device) { d.commitIn("tree", "mine") }},
		{"a submodule", ".git/modules/lib", "refs/heads/main",
			func(d *device) { d.gitIn("proj", "clone", "-q", "--bare", ".", ".git/modules/lib") },
			func(d *device) {
				id := d.gitIn("proj", "--git-dir=.git/modules/lib", "commit-tree", "-p", "main", "-m", "mine", "main^{tree}")
				d.gitIn("proj", "--git-dir=.git/modules/lib", "update-ref", "refs/heads/main", id)
			}},
	} {
		for j, order := range goneOrders {
			if (i+j)%2 != 0 {
				continue
			}
			t.Run(c.name+", "+order.name, func(t *testing.T) {
				r, here, there := goneRepoOf(t, order.authority, order.maker)
				c.make(here)
				r.settle()
				c.work(here)
				main, want := here.history("proj", "main"), here.gitIn("proj", "--git-dir="+c.git, "rev-list", "--topo-order", c.ref)
				there.remove("proj")
				if order.workFirst {
					here.flush()
				}
				there.flush()
				r.settle()
				r.whole("proj", "main", main)
				for _, d := range r.devs {
					git, ref := c.git, c.ref
					if d != here && ref == "HEAD" { // its path leads nowhere there, so the commit alone is there, by a name (D-1072)
						git, ref = ".git", "refs/lunafold/worktrees/"+here.id+"/tree"
					}
					if got, err := d.tryGit("proj", "--git-dir="+git, "rev-list", "--topo-order", ref); err != nil || got != want {
						t.Errorf("%s has there\n%s\nwant\n%s", d.name, got, want)
					}
				}
			})
		}
	}
}

// laterClock is the system's clock, some time ahead.
type laterClock struct {
	contract.Clock
	by atomic.Int64
}

func (c *laterClock) Now() time.Time { return c.Clock.Now().Add(time.Duration(c.by.Load())) }

// The objects of a deleted repository go in a commit after all the rest (state.md §12.2), and the lid can close between the
// two. That second commit takes none of the older commits, whenever it comes: right away, after this computer has sent the
// repository again, after its next start, or a day later.
func TestGitGoneInTwoCommits(t *testing.T) {
	for i, when := range []string{"at once", "after it went up again", "after a restart", "a day later"} {
		way := goneWays[i%2]
		t.Run(way.name+", "+when, func(t *testing.T) {
			clk := &laterClock{Clock: contract.SystemClock}
			r, here, there := goneRepo(t, 1, withClock(clk))
			here.commitIn(way.dir, "mine")
			want := here.history(way.dir, "main")
			way.do(there)
			end := there.apart()
			if when != "at once" {
				there.onCommit(func(req contract.CommitRequest) error {
					for _, ch := range req.Changes {
						if ch.Op == contract.OpDelete && strings.Contains(ch.Path, "/.git/objects/") {
							return contract.NewError(contract.CodeUnavailable, "the lid is closed")
						}
					}
					return nil
				})
			}
			_, err := there.s.Flush(testCtx(t), testNS)
			if end(); (err == nil) != (when == "at once") {
				t.Fatalf("the first flush: %v", err)
			}
			r.c.noEntry(way.dir + "/.git/HEAD")
			if when != "at once" {
				here.apply()
				here.flush()
				r.c.mustEntry(way.dir + "/.git/HEAD")
			}
			if when == "after a restart" {
				here.restart()
			}
			if when == "a day later" {
				clk.by.Store(int64(25 * time.Hour))
			}
			there.onCommit(nil)
			r.settle()
			r.whole(way.dir, "main", want)
		})
	}
}

// What came back that way can be deleted like anything else: nobody has worked in it since.
func TestGitGoneAgain(t *testing.T) {
	for _, apart := range []bool{false, true} {
		t.Run(fmt.Sprint("one by one ", apart), func(t *testing.T) {
			r, here, there := goneRepo(t, 1)
			here.commitIn("proj", "mine")
			want := here.history("proj", "main")
			there.remove("proj")
			there.flush()
			r.settle()
			r.whole("proj", "main", want)

			// A branch goes, and only that.
			there.gitIn("proj", "branch", "-D", "old")
			r.settle()
			r.whole("proj", "main", want)
			if out, err := here.tryGit("proj", "rev-parse", "--verify", "-q", "refs/heads/old"); err == nil {
				t.Errorf("the branch that was deleted is still at %s", out)
			}

			there.remove("proj")
			end := func() {}
			if apart {
				end = there.apart()
			}
			there.flush()
			end()
			r.settle()
			for _, d := range r.devs {
				if d.exists("proj") {
					t.Errorf("%s still has %v", d.name, d.names("proj"))
				}
			}
			if left := r.c.remotePaths("proj"); len(left) > 0 {
				t.Errorf("the router still has %v", left)
			}
		})
	}
}

// The new name brings all the files of the project once more, which can take minutes. A commit that somebody makes in the
// old folder meanwhile is one that the other computer had not seen.
func TestGitGoneWhileItsCopyArrives(t *testing.T) {
	r, here, there := goneRepo(t, 1)
	there.mv("proj", "renamed")
	there.write("renamed/new.txt", "comes with the rename\n")
	there.flush()
	want := ""
	var once gosync.Once // several files come at a time
	here.onGetBlob(func(string) error {
		once.Do(func() {
			here.commitIn("proj", "mine")
			want = here.history("proj", "main")
		})
		return nil
	})
	here.apply()
	here.onGetBlob(nil)
	if want == "" {
		t.Fatal("nothing was fetched for the new name")
	}
	r.settle()
	r.whole("proj", "main", want)
}

// The computer with the commit sleeps as soon as it has sent it, and the other one was away while its owner put the project
// somewhere else or deleted it. It needs nobody to have the repository whole again.
func TestGitGoneWhileTheOtherOneSleeps(t *testing.T) {
	for i, way := range goneWays {
		work := goneWork[i]
		t.Run(way.name+", "+work.name, func(t *testing.T) {
			r, here, there := goneRepo(t, 1)
			way.do(there)
			there.onCommit(func(contract.CommitRequest) error { return contract.NewError(contract.CodeUnavailable, "no network") })
			if _, err := there.s.Flush(testCtx(t), testNS); err == nil {
				t.Fatal("the delete went out")
			}
			work.do(here, way.dir)
			want := here.history(way.dir, work.ref)
			here.flush()
			here.stop()
			there.onCommit(nil)
			r.devs = []*device{there}
			r.settle()
			r.whole(way.dir, work.ref, want)
			here.start()
			r.devs = []*device{here, there}
			r.settle()
			r.whole(way.dir, work.ref, want)
			if way.name == "renamed" {
				r.renamed(want)
			}
		})
	}
}

// A computer that was away for long hears of the delete from the list of all files, which does not say who deleted. The work
// stays all the same, and of a repository in which nobody worked only what the owner has to look at (state.md §10.4).
func TestGitGoneWhileOneWasAwayForLong(t *testing.T) {
	for i, way := range goneWays {
		work := goneWork[i]
		t.Run(way.name+", "+work.name, func(t *testing.T) {
			r, here, there := goneRepo(t, 1)
			way.do(there)
			there.flush()
			work.do(here, way.dir)
			want := here.history(way.dir, work.ref)
			here.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed is older than the retained log"))
			here.flush()
			for _, held := range here.s.Reviews(testNS) {
				if err := here.s.AcceptReview(testCtx(t), testNS, held.Path); err != nil {
					t.Fatal(err)
				}
			}
			r.settle()
			r.whole(way.dir, work.ref, want)
			if way.name == "renamed" {
				r.renamed(want)
			}
		})
	}
}

// A commit that somebody makes while the repository goes would have no history, were its branch gone and its HEAD still there.
// So HEAD goes first, and git makes none. A git that was killed left a lock beside the branches, so their folder stays.
func TestGitGoneWhileACommitBegins(t *testing.T) {
	r, here, there := goneRepo(t, 1)
	there.write("beside/a.txt", "a\n")
	there.gitIn("beside", "init", "-q", "-b", "main")
	r.settle()
	here.write("proj/.git/refs/heads/dead.lock", "")
	there.gitIn("beside", "config", "test.of", "this test") // it comes between the branches and what lies beside them
	there.remove("proj")
	there.flush()
	var tried atomic.Bool
	here.onGetBlob(func(string) error {
		if !here.exists("proj/.git/refs/heads/main") && tried.CompareAndSwap(false, true) {
			if out, err := here.tryGit("proj", "--git-dir=.git", "commit", "-q", "--allow-empty", "-m", "mine"); err == nil {
				t.Errorf("git made a commit without the ones before it: %s", here.history("proj", "HEAD"))
			} else if !strings.Contains(out, "not a git repository") {
				t.Errorf("git says %s", out)
			}
		}
		return nil
	})
	here.apply()
	here.onGetBlob(nil)
	if !tried.Load() {
		t.Fatal("nothing was fetched after the branches had gone")
	}
	r.settle()
	r.rests()
	if there.exists("proj") || !slices.Equal(here.names("proj/.git"), []string{"refs"}) {
		t.Errorf("Second still has %v, and the Mac %v", there.names("proj"), here.names("proj/.git"))
	}
}

// A third computer has only read of the commit, and the one that made it is off. It keeps the repository too.
func TestGitGoneWhileItsWriterIsOff(t *testing.T) {
	r, here, there := goneRepo(t, 1)
	third := r.c.device("Third", contract.DeviceLaptop)
	r.devs = append(r.devs, third)
	r.settle()
	here.commitIn("proj", "mine")
	want := here.history("proj", "main")
	here.flush()
	here.stop()
	there.remove("proj") // it has not heard of the commit
	there.flush()
	r.devs = []*device{there, third}
	r.settle()
	r.whole("proj", "main", want)
	here.start()
	r.devs = []*device{here, there, third}
	r.settle()
	r.whole("proj", "main", want)
}

// A repository without its HEAD and its config has no branch left in the router: another device that finds one there keeps
// all of it. So the two go after the other files beside them, also when a commit does not hold them all.
func TestGitHeadGoesLast(t *testing.T) {
	var list []change
	for _, p := range []string{"proj/.git/HEAD", "proj/.git/config", "proj/.git/packed-refs", "proj/src/HEAD", "proj/.git/refs", "proj/.git/worktrees", "proj/.git"} {
		list = append(list, change{path: p, op: contract.OpDelete})
	}
	sortChanges(list)
	var got []string
	for _, c := range list {
		got = append(got, c.path)
	}
	want := []string{"proj/.git/packed-refs", "proj/.git/refs", "proj/.git/worktrees", "proj/src/HEAD", "proj/.git/HEAD", "proj/.git/config", "proj/.git"}
	if !slices.Equal(got, want) {
		t.Errorf("the deletes go in the order %q, want %q", got, want)
	}
}

// The project is a file on one computer now, and on the other one a program still writes in its folder. The folder gets the
// name of a conflict copy, though it holds hooks, which never sync: they stay in a .git there too. What was committed in it
// meanwhile comes along.
func TestGitProjectThatBecameAFile(t *testing.T) {
	for _, commits := range []bool{false, true} {
		t.Run(fmt.Sprint("commits ", commits), func(t *testing.T) {
			r, here, there := goneRepo(t, 1)
			here.write("proj/.git/hooks/pre-commit", "#!/bin/sh\n")
			r.settle()
			if here.write("proj/out/log.txt", "a line\n"); commits {
				here.commitIn("proj", "mine")
			}
			want := here.history("proj", "main")
			there.remove("proj")
			there.write("proj", "a file now\n")
			there.flush()
			r.settle()
			r.rests()
			for _, d := range r.devs {
				d.mustRead("proj", "a file now\n")
				copies := d.conflictCopies("", "proj")
				if len(copies) != 1 {
					t.Fatalf("%s has the conflict copies %q", d.name, copies)
				}
				d.mustRead(copies[0]+"/out/log.txt", "a line\n")
				if has := d.exists(copies[0] + "/.git/hooks/pre-commit"); has != (d == here) {
					t.Errorf("%s has the hook: %v", d.name, has)
				}
				if !commits {
					continue
				}
				if got := d.history(copies[0], "main"); got != want {
					t.Errorf("%s has there\n%s\nwant\n%s", d.name, got, want)
				}
				if out, err := d.fsck(d.abs(copies[0])); err != nil {
					t.Errorf("%s: the copy is not whole: %v\n%s", d.name, err, out)
				}
			}
		})
	}
}
