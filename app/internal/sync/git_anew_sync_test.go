package sync

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// One computer begins a repository anew (rm -rf .git, git init, a commit) while another one commits in the old one. That commit
// stays on a name that git lists, with all the commits before it, on every computer and in the hub (state.md §12.2, D-1175).

// anewRepo has the project proj on two devices, here and there: two commits on main and the branch old. The one numbered maker made
// all of it, so its objects are that one's.
func anewRepo(t *testing.T, authority string, maker int, kinds ...contract.DeviceKind) (r *repo, here, there *device) {
	t.Helper()
	t.Parallel()
	r = &repo{t: t, c: newCluster(t)}
	for i, n := range []string{"Mac", "Second"} {
		kind := contract.DeviceLaptop
		if i < len(kinds) {
			kind = kinds[i]
		}
		r.devs = append(r.devs, r.c.device(n, kind))
	}
	d := r.devs[maker]
	d.write("proj/a.txt", "one\n")
	d.gitIn("proj", "init", "-q", "-b", "main")
	d.commitIn("proj", "one")
	d.gitIn("proj", "branch", "old")
	d.commitIn("proj", "two")
	r.settle()
	r.c.mu.Lock()
	r.c.gitAuth = "dev_" + strings.ToLower(authority)
	r.c.mu.Unlock()
	return r, r.devs[0], r.devs[1]
}

// anewOlds are the forms in which the objects of the old repository lie on the disks.
var anewOlds = []struct {
	name string
	do   func(r *repo, maker int)
}{
	{"loose", func(*repo, int) {}},
	{"packed", func(r *repo, maker int) { r.devs[maker].gitIn("proj", "gc", "-q"); r.settle() }},
	{"packed by the other one, and one more commit", func(r *repo, maker int) {
		r.devs[1-maker].gitIn("proj", "gc", "-q")
		r.settle()
		r.devs[maker].commitIn("proj", "three")
		r.settle()
	}},
}

// anewWorks are what somebody does in the old repository meanwhile. id is the commit that no computer may lose.
var anewWorks = []struct {
	name string
	do   func(d *device) (id string)
}{
	{"a commit on main", func(d *device) string { return d.commitIn("proj", "mine") }},
	{"a branch of its own", func(d *device) string {
		d.gitIn("proj", "checkout", "-q", "-b", "train")
		d.commitIn("proj", "mine")
		return d.commitIn("proj", "mine too")
	}},
	{"no branch", func(d *device) string {
		d.gitIn("proj", "checkout", "-q", "--detach")
		return d.commitIn("proj", "mine")
	}},
	{"a stash", func(d *device) string {
		d.write("proj/one.txt", "put away\n")
		d.gitIn("proj", "stash", "-q")
		return d.gitIn("proj", "rev-parse", "refs/stash")
	}},
	{"a tag alone", func(d *device) string {
		d.gitIn("proj", "checkout", "-q", "--detach")
		id := d.commitIn("proj", "mine")
		d.gitIn("proj", "tag", "-a", "-m", "v1", "v1")
		d.gitIn("proj", "checkout", "-q", "main")
		return id
	}},
	{"a branch at an old commit", func(d *device) string {
		d.gitIn("proj", "branch", "again", "main~1")
		return d.gitIn("proj", "rev-parse", "again")
	}},
	{"a commit, packed", func(d *device) string {
		id := d.commitIn("proj", "mine")
		d.gitIn("proj", "gc", "-q")
		return id
	}},
}

// rmRepo is rm -rf, again when somebody still writes there: git packs behind one's back, and the sync works too.
func (d *device) rmRepo(p string) {
	d.t.Helper()
	err := os.RemoveAll(d.abs(p))
	for deadline := time.Now().Add(10 * time.Second); err != nil && time.Now().Before(deadline); err = os.RemoveAll(d.abs(p)) {
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		d.t.Fatal(err)
	}
}

// still runs fn while the engine of d does nothing, so that no look of it falls between two steps of a person. Not for a hook, which runs on the
// engine itself.
func (d *device) still(fn func()) {
	d.t.Helper()
	ctx, at, done, ended := testCtx(d.t), make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		ended <- d.s.engine(testNS).call(ctx, func(context.Context) error { close(at); <-done; return nil })
	}()
	select {
	case <-at:
	case err := <-ended:
		d.t.Fatal(err)
	}
	defer func() { <-ended }()
	defer close(done)
	fn()
}

// anewWays are how the other one begins anew.
var anewWays = []struct {
	name string
	do   func(d *device)
}{
	{"git init", func(d *device) {
		d.rmRepo("proj/.git")
		d.gitIn("proj", "init", "-q", "-b", "main")
		d.commitIn("proj", "anew")
	}},
	{"a clone of another project", func(d *device) {
		d.mkdir("../other")
		d.gitIn("../other", "init", "-q", "-b", "main")
		d.commitIn("../other", "other")
		d.rmRepo("proj")
		d.gitIn("", "clone", "-q", "--no-hardlinks", d.abs("../other"), "proj")
		d.commitIn("proj", "anew")
	}},
	{"a clone of itself", func(d *device) {
		d.gitIn("", "clone", "-q", "--no-hardlinks", d.abs("proj"), "../again")
		d.rmRepo("proj")
		d.mv("../again", "proj")
	}},
	{"the old one put aside", func(d *device) {
		d.mv("proj", "proj-old")
		d.mkdir("proj")
		d.gitIn("proj", "init", "-q", "-b", "main")
		d.commitIn("proj", "anew")
	}},
}

// anewOrders are the ways in which the two hear of each other. work and begin are to be called once each.
var anewOrders = []struct {
	name string
	do   func(r *repo, here, there *device, work, begin func())
}{
	{"the work arrives first", func(r *repo, here, there *device, work, begin func()) {
		work()
		begin()
		here.flush()
		there.flush()
	}},
	{"the delete arrives first", func(r *repo, here, there *device, work, begin func()) {
		work()
		begin()
		there.flush()
	}},
	{"the one that works was off", func(r *repo, here, there *device, work, begin func()) {
		here.stop()
		begin()
		there.flush()
		work()
		here.start()
	}},
	{"the one that begins anew was off", func(r *repo, here, there *device, work, begin func()) {
		there.stop()
		work()
		here.flush()
		begin()
		there.start()
	}},
	{"the work arrives in the middle of the delete", func(r *repo, here, there *device, work, begin func()) {
		work()
		begin()
		n := 0
		there.onCommit(func(contract.CommitRequest) error {
			if n++; n == 2 {
				here.flush()
			}
			return nil
		})
		there.flush()
		there.onCommit(nil)
	}},
}

// keepsAll fails unless each device has the commit id on a name of git's with the history want, git reads every repository to its end,
// and all of them have the same files in it, but for objects that a server deleted and a computer keeps.
func (r *repo) keepsAll(dir, id, want string) {
	r.t.Helper()
	eventually(r.t, 20*time.Second, "all devices at rest", func() bool {
		return !slices.ContainsFunc(r.devs, func(d *device) bool { return d.s.Status()[0].State != contract.SyncIdle })
	})
	server := slices.ContainsFunc(r.devs, func(d *device) bool { return d.kind != contract.DeviceLaptop })
	var first map[string]string
	for _, d := range r.devs {
		// The branches of another repository are for the next git fetch (state.md §12.3), which also puts this one right.
		out, err := d.fsck(d.abs(dir))
		if err != nil && !strings.HasPrefix(out, "error: refs/remotes/origin/HEAD: invalid sha1 pointer") || strings.Contains(out, "\n") {
			r.t.Errorf("%s: the repository is not whole: %v\n%s", d.name, err, out)
		}
		if got, err := d.tryGit(dir, "--git-dir=.git", "rev-list", "--topo-order", id); err != nil || got != want {
			r.t.Errorf("%s: %s has the history\n%s\nwant\n%s", d.name, id[:8], got, want)
		}
		named, _ := d.tryGit(dir, "--git-dir=.git", "rev-list", "--all")
		if head, err := d.tryGit(dir, "--git-dir=.git", "rev-list", "--topo-order", "HEAD"); err == nil {
			named += "\n" + head
		}
		if !strings.Contains(named, id) {
			r.t.Errorf("%s: nothing names %s: %s", d.name, id[:8], d.gitIn(dir, "--git-dir=.git", "for-each-ref"))
		}
		files := d.gitFiles(dir)
		if server && d.kind == contract.DeviceLaptop { // it passes over a server's delete of an object, and git there clears it away in its own time (§18.11)
			maps.DeleteFunc(files, func(p, _ string) bool {
				_, there := r.c.base.Entry(testNS, dir+"/.git/"+p)
				return isObject(dir+"/.git/"+p) && !there
			})
		}
		if first == nil {
			first = files
		}
		if !maps.Equal(files, first) {
			r.t.Errorf("%s and %s have other files in %s/.git: %v", r.devs[0].name, d.name, dir, otherFiles(first, files))
		}
	}
	r.rests()
}

// gitFiles are the files of the repository in dir that sync, with what they hold. The refs stand there as git lists them: the hub
// keeps the file of one that git packed (state.md §12.3). Not among them is what a laptop asks its owner about when a server wrote it
// (§10.4): config, description and info/.
func (d *device) gitFiles(dir string) map[string]string {
	d.t.Helper()
	files := map[string]string{"the refs": d.gitIn(dir, "--git-dir=.git", "for-each-ref")}
	root := d.abs(dir + "/.git")
	err := filepath.WalkDir(root, func(path string, ent fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		switch rel = filepath.ToSlash(rel); {
		case rel == "hooks" || rel == "refs" || rel == "info" || rel == "lunafold-conflicts":
			return filepath.SkipDir
		case ent.IsDir() || rel == "packed-refs" || rel == "config" || rel == "description" || strings.HasPrefix(ent.Name(), "multi-pack-index"):
			return nil
		}
		b, err := os.ReadFile(path)
		files[rel] = digestBytes(b).ContentID
		return err
	})
	if err != nil {
		d.t.Error(err)
	}
	return files
}

// otherFiles are the paths at which a and b do not have the same.
func otherFiles(a, b map[string]string) (paths []string) {
	for p := range a {
		if a[p] != b[p] {
			paths = append(paths, p)
		}
	}
	for p := range b {
		if _, both := a[p]; !both {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return paths
}

// anew has here do its work and there begin anew in this order, and fails unless the commit stays whole everywhere: on both, and on a
// device that comes later and has only what the hub has.
func (r *repo) anew(here, there *device, order int, work func(d *device) string, begin func(d *device)) {
	r.t.Helper()
	var id, want string
	anewOrders[order].do(r, here, there, func() {
		id = work(here)
		want = here.history("proj", id)
	}, func() { begin(there) })
	r.settle()
	r.devs = append(r.devs, r.c.device("Late", contract.DeviceLaptop))
	r.settle()
	r.keepsAll("proj", id, want)
	for _, d := range r.devs {
		if out, err := d.fsck(d.abs("proj-old")); d.exists("proj-old/.git") && err != nil {
			r.t.Errorf("%s: the repository that was put aside is not whole: %v\n%s", d.name, err, out)
		}
	}
}

func TestGitBegunAnewKeepsEveryCommit(t *testing.T) {
	for maker := range 2 {
		for _, authority := range []string{"Mac", "Second"} {
			for i, order := range anewOrders {
				t.Run(fmt.Sprintf("maker %d, authority %s, %s", maker, authority, order.name), func(t *testing.T) {
					r, here, there := anewRepo(t, authority, maker)
					r.anew(here, there, i, anewWorks[0].do, anewWays[0].do)
				})
			}
		}
	}
}

// Every form of the old repository meets every work and every way to begin anew.
func TestGitBegunAnewInEveryShape(t *testing.T) {
	n := 0
	for _, old := range anewOlds {
		for _, work := range anewWorks {
			for _, way := range anewWays {
				order, maker, authority := n%len(anewOrders), n%2, cmp.Or(map[int]string{1: "Second"}[n/2%2], "Mac")
				n++
				t.Run(strings.Join([]string{old.name, work.name, way.name, anewOrders[order].name}, ", "), func(t *testing.T) {
					r, here, there := anewRepo(t, authority, maker)
					old.do(r, maker)
					r.anew(here, there, order, work.do, way.do)
				})
			}
		}
	}
}

// It needs nobody else: the one that begins anew hears of the commit when its new files are on their way up already, and the computer
// with the commit sleeps from then on. The hub has the commit with its history all the same, and so has everybody who comes later.
func TestGitBegunAnewWhileTheOtherOneSleeps(t *testing.T) {
	for i, old := range anewOlds {
		for j, work := range anewWorks {
			at, way := 1+(i+j)%3, anewWays[[]int{0, 1, 3}[j%3]] // the news come before that commit of the round
			t.Run(fmt.Sprintf("%s, %s, %s, before commit %d", old.name, work.name, way.name, at), func(t *testing.T) {
				r, here, there := anewRepo(t, []string{"Mac", "Second"}[j%2], (i+j)%2)
				old.do(r, (i+j)%2)
				id := work.do(here)
				want := here.history("proj", id)
				way.do(there)
				n := 0
				there.onCommit(func(contract.CommitRequest) error {
					if n++; n == at {
						here.flush()
						here.stop()
					}
					return nil
				})
				there.flush()
				there.onCommit(nil)
				if !here.stopped {
					t.Fatalf("the round had %d commits", n)
				}
				r.devs = []*device{there}
				r.settle()
				r.devs = append(r.devs, r.c.device("Late", contract.DeviceLaptop))
				r.settle()
				r.keepsAll("proj", id, want)
				here.start()
				r.devs = append(r.devs, here)
				r.settle()
				r.keepsAll("proj", id, want)
			})
		}
	}
}

// A server and a laptop, in both roles, and a third device that only reads along: it was off for a part of it, or it is all that is
// left of those that know the old repository.
func TestGitBegunAnewWithThreeDevices(t *testing.T) {
	kinds := []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine}
	for i, order := range anewOrders {
		for k := range 2 {
			for _, off := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s begins anew, %s, the third one off %v", kinds[k], order.name, off), func(t *testing.T) {
					r, here, there := anewRepo(t, []string{"Mac", "Second"}[i%2], (i+k)%2, kinds[1-k], kinds[k])
					third := r.c.device("Third", contract.DeviceMachine)
					r.devs = append(r.devs, third)
					anewOlds[(i+k)%len(anewOlds)].do(r, (i+k)%2)
					r.settle()
					if off {
						third.stop()
						r.devs = r.devs[:2]
						defer func() {
							third.start()
							r.devs = append(r.devs, third)
							r.settle()
							id := third.gitIn("proj", "rev-parse", "again")
							r.keepsAll("proj", id, here.history("proj", id))
						}()
					}
					r.anew(here, there, i, func(d *device) string {
						id := anewWorks[(i+k)%2].do(d)
						d.gitIn("proj", "tag", "again", id)
						return id
					}, anewWays[k].do)
				})
			}
		}
	}
}

// While git holds its index.lock, the refs of the new repository wait (state.md §12.2). As long stay the objects of the old one, since
// the refs in the hub still lead to them: a device that comes just then gets a whole repository. Afterwards they go.
func TestGitBegunAnewWhileGitHoldsTheLock(t *testing.T) {
	for _, old := range anewOlds[:2] {
		t.Run(old.name, func(t *testing.T) {
			r, _, there := anewRepo(t, "Mac", 1)
			old.do(r, 1)
			id := there.gitIn("proj", "rev-parse", "main")
			want := there.history("proj", id)
			anewWays[0].do(there)
			there.write("proj/.git/index.lock", "")
			there.flush()
			late := r.c.device("Late", contract.DeviceLaptop)
			late.flush()
			late.apply()
			if got, err := late.tryGit("proj", "--git-dir=.git", "rev-list", "--topo-order", "main"); err != nil || got != want {
				t.Errorf("main in the hub has the history\n%s\nwant\n%s", got, want)
			}
			there.remove("proj/.git/index.lock")
			r.devs = append(r.devs, late)
			r.settle()
			anew := there.gitIn("proj", "rev-parse", "main")
			r.keepsAll("proj", anew, anew)
			for _, d := range r.devs {
				if _, err := d.tryGit("proj", "--git-dir=.git", "cat-file", "-e", id); err == nil {
					t.Errorf("%s still has the old repository's %s", d.name, id[:8])
				}
			}
		})
	}
}

// The deletes of a large repository go in several commits. While git here holds the lock, and for a ref that did not go out yet, all wait.
func TestGitDeletedObjectsWaitTogether(t *testing.T) {
	_, here, _ := anewRepo(t, "Mac", 0)
	var gone []string
	for i := range 2 {
		here.write("proj/x", fmt.Sprintf("nothing names this %d", i))
		id := here.gitIn("proj", "hash-object", "-w", "x")
		gone = append(gone, "proj/.git/objects/"+id[:2]+"/"+id[2:])
	}
	here.flush()
	here.onEngine(func(ctx context.Context, e *engine) error {
		for _, p := range gone { // here, so that no round of the engine comes first and sends the deletes itself
			here.remove(p)
		}
		e.gitMissing["proj/.git"] = &missing{files: map[string]bool{gone[0]: true, gone[1]: true}}
		round := func(what string, goes int) {
			t.Helper()
			var groups []commitGroup
			for _, p := range gone {
				groups = append(groups, commitGroup{changes: []change{deleteChange(p, e.recs[p], phaseGone)}})
			}
			looked, n := map[string]int{}, 0
			for i := range groups {
				if err := e.lastLook(ctx, groups[i:], looked); err != nil {
					t.Fatal(err)
				}
				n += len(groups[i].changes)
			}
			if n != goes {
				t.Errorf("%s: %d of 2 commits with deletes go out, want %d", what, n, goes)
			}
		}
		round("nothing names them", 2)
		pending := e.pending
		e.pending = []change{{path: "proj/.git/refs/heads/main", op: contract.OpPut}}
		round("a ref waits", 0)
		e.pending = pending
		round("it went out", 2)
		here.write("proj/.git/index.lock", "")
		round("git is at work", 0)
		here.remove("proj/.git/index.lock")
		round("git is ready", 2)
		return nil
	})
}

// The same in any order, among all else that persons and agents do in a repository (TestGitAnyOrderLosesNoCommit).
func TestGitBegunAnewInAnyOrder(t *testing.T) { gitStories(t, true) }

// Nobody works in the old repository. Then all of it goes, from every device and from the hub, whoever wrote it: only what another
// device wrote stays until git there takes it away (state.md §12.2).
func TestGitBegunAnewTakesTheOldOneAway(t *testing.T) {
	for i, old := range anewOlds[:2] {
		for _, way := range anewWays[:2] {
			t.Run(old.name+", "+way.name, func(t *testing.T) {
				r, here, there := anewRepo(t, "Mac", 1)
				old.do(r, 1)
				gone := there.gitIn("proj", "rev-parse", "old", "main", "main^{tree}")
				if i == 0 {
					here.gitIn("proj", "status") // which writes the index anew
				}
				way.do(there)
				there.flush()
				r.settle()
				for _, d := range r.devs {
					for _, id := range strings.Fields(gone) {
						if _, err := d.tryGit("proj", "--git-dir=.git", "cat-file", "-e", id); err == nil {
							t.Errorf("%s still has %s of the old repository", d.name, id)
						}
					}
				}
				id := there.gitIn("proj", "rev-parse", "main")
				r.keepsAll("proj", id, there.history("proj", id))
			})
		}
	}
}

// git gc puts all into a pack, and what nothing names any more goes: on every device, the first time and the second, though the branch
// is another device's commit. Nothing comes back.
func TestGitGcCleansEveryDevice(t *testing.T) {
	for _, who := range []int{0, 1} {
		t.Run(fmt.Sprint("device ", who), func(t *testing.T) {
			r, here, there := anewRepo(t, "Mac", who)
			d := r.devs[who]
			for round := range 2 {
				for i := range 3 {
					d.commitIn("proj", fmt.Sprint("mine", round, i))
				}
				d.write("junk", fmt.Sprint("what no commit names ", round))
				junk := d.gitIn("proj", "hash-object", "-w", "../junk")
				r.settle()
				r.devs[1-who].commitIn("proj", fmt.Sprint("theirs", round))
				r.settle()
				d.gitIn("proj", "repack", "-a", "-d", "-q")
				d.gitIn("proj", "prune", "--expire=now")
				r.settle()
				r.settle()
				for _, d := range r.devs {
					if _, err := d.tryGit("proj", "cat-file", "-e", junk); err == nil {
						t.Errorf("round %d: %s still has what git took away", round, d.name)
					}
					if n := d.gitIn("proj", "count-objects", "-v"); !strings.HasPrefix(n, "count: 0\n") || !strings.Contains(n, "packs: 1\n") {
						t.Errorf("round %d: %s has more than the new pack:\n%s", round, d.name, n)
					}
				}
				id := here.gitIn("proj", "rev-parse", "main")
				r.keepsAll("proj", id, there.history("proj", id))
			}
		})
	}
}

// hasHistory fails unless every device has the commit id in the repository in dir with the history want, and git reads all of it.
func (r *repo) hasHistory(dir, id, want string) {
	r.t.Helper()
	for _, d := range r.devs {
		if got, err := d.tryGit(dir, "--git-dir=.git", "rev-list", "--topo-order", id); err != nil || got != want {
			r.t.Errorf("%s: %s has the history\n%s\nwant\n%s", d.name, id[:8], got, want)
		}
		if out, err := d.fsck(d.abs(dir)); err != nil {
			r.t.Errorf("%s: the repository is not whole: %v\n%s", d.name, err, out)
		}
	}
}

// joins adds a device that has only what the hub has.
func (r *repo) joins() {
	r.t.Helper()
	r.devs = append(r.devs, r.c.device("Late", contract.DeviceLaptop))
	r.settle()
}

// The new commit is on a branch that is not checked out in the main folder, so that no HEAD meets another one, and the old commits are by
// both computers: some of them are on their way back here when this one looks what still leads to the rest.
func TestGitBegunAnewKeepsACommitBesideTheMainFolder(t *testing.T) {
	works := map[string]func(d *device) string{
		"in a linked worktree": func(d *device) string {
			d.gitIn("proj", "worktree", "add", "-q", "-b", "train", "../wt")
			return d.commitIn("wt", "mine")
		},
		"by a program": func(d *device) string {
			id := d.gitIn("proj", "commit-tree", "-p", "HEAD", "-m", "mine", "HEAD^{tree}")
			d.gitIn("proj", "branch", "train", id)
			return id
		},
	}
	for name, work := range works {
		for first := range 2 {
			for _, sleeps := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s, first commits by %d, the other one sleeps %v", name, first, sleeps), func(t *testing.T) {
					r, here, there := anewRepo(t, "Mac", first)
					r.devs[1-first].commitIn("proj", "three")
					r.settle()
					id := work(here)
					want := here.history("proj", id)
					here.flush()
					if sleeps {
						here.stop()
					}
					anewWays[0].do(there)
					there.flush()
					r.devs = []*device{there}
					r.settle()
					r.joins()
					r.hasHistory("proj", id, want)
					if sleeps {
						here.start()
					}
					r.devs = append(r.devs, here)
					r.settle()
					r.hasHistory("proj", id, want)
				})
			}
		}
	}
}

// git packs the branch of the new repository before the hub hears of it. Then that commit and the other one's both keep a name.
func TestGitPackedBranchOfANewRepositoryMeetsTheOther(t *testing.T) {
	for name, do := range map[string]func(r *repo, here, there *device){
		"one round": func(_ *repo, _, there *device) { there.rmRepo("proj/.git") },
		"the deletes went first": func(_ *repo, _, there *device) {
			there.rmRepo("proj/.git")
			there.flush()
			there.flush()
		},
		"both begin anew": func(r *repo, here, there *device) {
			there.rmRepo("proj/.git")
			there.flush()
			here.start()
			r.settle()
			here.stop()
			here.gitIn("proj", "init", "-q", "-b", "main")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, here, there := anewRepo(t, "Mac", 0)
			here.stop()
			do(r, here, there)
			ids := []string{here.commitIn("proj", "mine")}
			there.gitIn("proj", "init", "-q", "-b", "main")
			ids = append(ids, there.commitIn("proj", "anew"))
			wants := []string{here.history("proj", ids[0]), there.history("proj", ids[1])}
			there.gitIn("proj", "pack-refs", "--all")
			there.flush()
			here.start()
			r.settle()
			r.joins()
			for i, id := range ids {
				r.keepsAll("proj", id, wants[i])
			}
		})
	}
}

// What git keeps about a linked worktree is in the repository of the project. It stays while the worktree is on this disk, with its branch,
// and all that its commit leads to: git goes on working there, and takes nothing of it away.
func TestGitLinkedWorktreeOutlivesARepositoryBegunAnew(t *testing.T) {
	for _, detached := range []bool{false, true} {
		for i, order := range anewOrders {
			t.Run(fmt.Sprintf("detached %v, %s", detached, order.name), func(t *testing.T) {
				r, here, there := anewRepo(t, []string{"Mac", "Second"}[i%2], i/2%2)
				args := []string{"worktree", "add", "-q", "../wt"}
				if detached {
					args = append(args, "--detach")
				}
				here.gitIn("proj", args...)
				here.commitIn("wt", "in the tree before")
				r.settle()
				var id, want string
				order.do(r, here, there, func() {
					id = here.commitIn("wt", "mine")
					want = here.gitIn("wt", "rev-list", "--topo-order", id)
				}, func() { anewWays[0].do(there) })
				r.settle()
				r.joins()
				r.hasHistory("proj", id, want)
				if got, err := here.tryGit("wt", "rev-list", "--topo-order", "HEAD"); err != nil || got != want {
					t.Errorf("in the worktree HEAD has the history\n%s (%v)\nwant\n%s", got, err, want)
				}
				// A minute after the other repository came, the commit has a name on every device (D-1072, D-1073).
				here.onEngine(func(_ context.Context, e *engine) error {
					for _, c := range e.trees.came {
						c.at = c.at.Add(-contract.GitLockMaxWaitMs * time.Millisecond)
					}
					return nil
				})
				here.gitIn("wt", "status")
				here.gitIn("proj", "gc", "-q", "--prune=now")
				r.settle()
				r.hasHistory("proj", id, want)
				for _, d := range r.devs {
					if named, _ := d.tryGit("proj", "--git-dir=.git", "rev-list", "--all"); !strings.Contains(named, id) {
						t.Errorf("%s: nothing names %s: %s", d.name, id[:8], d.gitIn("proj", "--git-dir=.git", "for-each-ref"))
					}
				}
				r.rests()
			})
		}
	}
}

// The repository of a submodule is in the one of the project (modules/<name>), and goes or stays as a whole, as that does.
func TestGitSubmoduleStaysWhole(t *testing.T) {
	for i, order := range anewOrders {
		for maker := range 2 {
			t.Run(fmt.Sprintf("%s, maker %d", order.name, maker), func(t *testing.T) {
				r, here, there := anewRepo(t, []string{"Mac", "Second"}[i%2], maker)
				d := r.devs[maker]
				d.mkdir("../lib")
				d.gitIn("../lib", "init", "-q", "-b", "main")
				d.commitIn("../lib", "lib one")
				d.commitIn("../lib", "lib two")
				d.gitIn("proj", "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", "file://"+d.abs("../lib"), "lib")
				d.commitIn("proj", "with the library")
				r.settle()
				var id, want string
				order.do(r, here, there, func() {
					id = here.commitIn("proj/lib", "mine")
					want = here.gitIn("proj/lib", "rev-list", "--topo-order", id)
				}, func() { anewWays[0].do(there) })
				r.settle()
				for _, d := range r.devs {
					if got, err := d.tryGit("proj/lib", "rev-list", "--topo-order", id); err != nil || got != want {
						t.Errorf("%s: %s in the submodule has the history\n%s\nwant\n%s", d.name, id[:8], got, want)
					}
				}
				r.rests()
			})
		}
	}
}

// The other one commits in the old repository when all of the new one is in the hub, and only the deletes of the old objects are left to
// send. Then it is off. What it did is in the hub with its history.
func TestGitNewsRightBeforeTheDeletesCount(t *testing.T) {
	r, here, there := anewRepo(t, "Mac", 1)
	there.rmRepo("proj/.git")
	there.gitIn("proj", "init", "-q", "-b", "main")
	there.commitIn("proj", "anew")
	var id, want string
	there.onCommit(func(req contract.CommitRequest) error {
		if !here.stopped && slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Path == "proj/.git/index" }) {
			here.gitIn("proj", "checkout", "-q", "-b", "train")
			id = here.commitIn("proj", "mine")
			want = here.history("proj", id)
			here.flush()
			here.stop()
		}
		return nil
	})
	there.flush()
	there.onCommit(nil)
	if !here.stopped {
		t.Fatal("the index did not go up")
	}
	r.devs = []*device{there}
	r.joins()
	r.hasHistory("proj", id, want)
	here.start()
	r.devs = append(r.devs, here)
	r.settle()
	r.keepsAll("proj", id, want)
}

// git gc ran on a computer that was off, and its packed-refs names the commit that a branch had before. Where the file of that branch is
// gone, since somebody began anew there, git shows the older commit. The branch of the hub comes back over it.
func TestGitOlderPackedRefsHideNoBranch(t *testing.T) {
	for _, branch := range []string{"main", "train"} {
		for _, commits := range []bool{true, false} {
			t.Run(fmt.Sprintf("branch %s, the new one has a commit %v", branch, commits), func(t *testing.T) {
				r, here, there := anewRepo(t, "Mac", 1)
				if branch != "main" {
					there.gitIn("proj", "branch", branch)
				}
				r.settle()
				here.stop()
				there.gitIn("proj", "checkout", "-q", branch)
				id := there.commitIn("proj", "more")
				want := there.history("proj", id)
				there.flush()
				here.gitIn("proj", "gc", "-q")
				there.still(func() { // a look in between finds no repository: then the person deleted all of it, and the commit that only this one had
					there.rmRepo("proj/.git")
					there.gitIn("proj", "init", "-q", "-b", "main")
					if commits {
						there.commitIn("proj", "anew")
					}
				})
				here.start()
				here.flush()
				there.apply()
				r.settle()
				r.joins()
				if branch != "main" || !commits { // else its own maker put another commit in its place
					r.hasHistory("proj", id, want)
				}
				refs := here.gitIn("proj", "for-each-ref")
				for _, d := range r.devs {
					if got := d.gitIn("proj", "for-each-ref"); got != refs {
						t.Errorf("%s has the refs\n%s\nMac has\n%s", d.name, got, refs)
					}
				}
			})
		}
	}
}

// Another device's packed-refs names a commit of the repository that was here before, for a branch that has a file of its own here. Git
// does not read that line, so nobody waits for the commit, which is gone everywhere.
func TestGitHiddenLineOfPackedRefsHoldsNothingUp(t *testing.T) {
	r, here, there := anewRepo(t, "Mac", 0)
	there.gitIn("proj", "branch", "-D", "old")
	r.settle()
	here.stop()
	anewWays[0].do(here)
	here.gitIn("proj", "pack-refs", "--all")
	there.gitIn("proj", "pack-refs", "--all")
	there.flush()
	here.start()
	r.settle()
	r.joins()
	id := here.gitIn("proj", "rev-parse", "main")
	r.hasHistory("proj", id, id)
}

// git packs the new commit's branch once more while the commit goes up. The packed-refs never goes without the file of the branch: every other
// device would stay at the commit before, and with the next one made there, or a repository begun anew, nothing would name this one any more.
func TestGitPackedOnceMoreOnItsWayUp(t *testing.T) {
	for at := range 3 {
		t.Run(fmt.Sprintf("before commit %d", at+1), func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			id := mac.commit("more")
			mac.git("pack-refs", "--all")
			n := at
			mac.onCommit(func(contract.CommitRequest) error {
				if n--; n == -1 {
					mac.git("pack-refs", "--all")
				}
				return nil
			})
			mac.flush()
			mac.onCommit(nil)
			r.settle()
			r.want(map[string]string{"main": id})
			server.commit("next")
			r.settle()
			for _, d := range r.devs {
				if out, err := d.tryGit("", "merge-base", "--is-ancestor", id, "main"); err != nil {
					t.Errorf("%s: main is without the commit of Mac: %v %s", d.name, err, out)
				}
			}
		})
	}
}

// Somebody commits once more while the commit before goes up, and git may pack one of the two at once. The branch does not go to the router
// before the new commit is there, and the one before it: when this repository is deleted in that moment, the others have a branch whose commit nobody has.
func TestGitBranchGoesUpAfterItsCommit(t *testing.T) {
	for _, how := range []string{"a file", "a pack", "a file, and the one before it in a pack"} {
		t.Run(how, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			server, id, branch := r.devs[1], "", ".git/refs/heads/main"
			server.commit("one")
			if strings.HasPrefix(how, "a file, ") {
				server.commit("two")
				server.onMissingCheck(func() { // the next look finds the new folder of the third commit, and not the pack in a folder that it knows
					server.onMissingCheck(nil)
					server.git("gc", "-q")
					id = server.commit("three")
				})
			}
			names := func(sha string) bool { // the content of the branch with the last commit
				content, _ := refFile(id)
				return digestBytes(content).Chunks[0].SHA256 == sha
			}
			server.onCommit(func(req contract.CommitRequest) error {
				if id == "" {
					if id = server.commit("two"); how == "a pack" {
						server.git("gc", "-q")
					}
				}
				there := (how == "a pack" || r.c.exists(objectPath(id))) &&
					(how == "a file" || slices.ContainsFunc(r.c.remotePaths(".git/objects/pack"), func(p string) bool { return strings.HasSuffix(p, ".pack") }))
				for _, ch := range req.Changes {
					if ch.Path == branch && names(ch.Chunks[0].SHA256) && !there {
						t.Error("the branch goes up before its commits")
					}
				}
				return nil
			})
			server.flush()
			for end := time.Now().Add(10 * time.Second); !names(r.c.mustEntry(branch).Chunks[0].SHA256) && time.Now().Before(end); { // by itself
				time.Sleep(10 * time.Millisecond)
			}
			server.onCommit(nil)
			r.settle()
			r.want(map[string]string{"main": id})
		})
	}
}

// While a branch waits for its commit, the router's one names the commit before. That commit's object is not deleted there first, also when the
// repository was begun anew here and nothing in it leads to that commit.
func TestGitWaitingBranchKeepsTheObjectsBefore(t *testing.T) {
	for _, packs := range [][]string{{"repack", "-a", "-d", "-q"}, {"gc", "-q"}} { // gc also packs the branch, and no look finds it in packed-refs
		t.Run(packs[0], func(t *testing.T) {
			r := newRepo(t, "Server", "Mac", "Server") // else its new branch goes up beside the other one's
			server, branch := r.devs[1], ".git/refs/heads/main"
			old := server.commit("before")
			r.settle()
			before := r.c.mustEntry(branch).ContentID
			server.rmRepo(".git")
			server.git("init", "-q", "-b", "main")
			id := server.commit("anew")
			server.onMissingCheck(func() { // the look had the commit as a file of its own
				server.onMissingCheck(nil)
				server.git(packs...)
			})
			server.onCommit(func(req contract.CommitRequest) error {
				for _, ch := range req.Changes {
					if ch.Op == contract.OpDelete && isUnder(objectPath(old), ch.Path) && r.c.mustEntry(branch).ContentID == before {
						t.Errorf("%s goes before the branch moved", ch.Path)
					}
				}
				return nil
			})
			r.settle()
			r.want(map[string]string{"main": id})
		})
	}
}

// Mac begins anew while Server names an old commit with a new branch, so Mac waits for that commit's object. But Server puts the commit into a
// pack and deletes the object, and that delete waits on Mac for another branch, whose history Mac has to fetch again. Nothing waits in a ring.
func TestGitDeletedObjectIsNotWaitedFor(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac, server := r.devs[0], r.devs[1]
	old := server.git("commit-tree", "-m", "alone", "main^{tree}")
	server.git("update-ref", "refs/heads/old", old)
	loose := objectPath(mac.git("hash-object", "-w", "--stdin"))
	r.settle()
	mac.remove(loose) // a delete of an object, for which Mac looks what leads to the objects
	mac.write("new.txt", "new\n")
	id, train := "", ""
	mac.onCommit(func(contract.CommitRequest) error {
		mac.onCommit(nil)
		mac.rmRepo(".git")
		mac.git("init", "-q", "-b", "main")
		id = mac.commit("anew")
		server.git("update-ref", "refs/heads/kept", old)
		server.flush()
		return nil
	})
	mac.st.mu.Lock()
	mac.st.onChanges = func() {
		if train != "" || mac.s.engine(testNS).gitAwaits[".git"] != objectPath(old) {
			return
		}
		server.git("-c", "alias.one=!echo "+old+" | git pack-objects -q .git/objects/pack/pack && git prune-packed -q", "one")
		train = server.git("commit-tree", "-p", r.base, "-m", "train", "main^{tree}")
		server.git("update-ref", "refs/heads/train", train)
		server.flush()
	}
	mac.st.mu.Unlock()
	mac.flush()
	r.settle()
	if train == "" {
		t.Fatal("Mac did not wait for the object")
	}
	r.want(map[string]string{"main": id, "kept": old, "train": train})
}

// Both commit on a branch, or make one of the same name, and one of them deletes the repository, or begins it anew, after the commit of the
// other came and before its own went up. It never had that commit on its disk, so its delete does not take the branch along, not after a
// restart either, and the branch comes here again.
func TestGitDeletedBeforeTheOthersCommitLanded(t *testing.T) {
	for _, branch := range []string{"main", "fix"} {
		for _, authority := range []string{"Mac", "Server"} {
			for _, after := range []string{"", ", after a restart"} {
				for _, does := range []string{"deletes it", "begins it anew"} {
					t.Run(branch+", "+does+after+", the authority is "+authority, func(t *testing.T) {
						r := newRepo(t, authority, "Mac", "Server")
						mac, server := r.devs[0], r.devs[1]
						commit := func(d *device) string {
							id := d.git("commit-tree", "-p", "main", "-m", "of "+d.name, "main^{tree}")
							d.git("update-ref", "refs/heads/"+branch, id)
							return id
						}
						ids := []string{commit(server)}
						server.flush()
						goes := func() {
							mac.rmRepo(".git")
							if does != "deletes it" {
								mac.git("init", "-q", "-b", "main")
								ids = append(ids, mac.commit("anew"))
							}
						}
						commit(mac)
						mac.onCommit(func(contract.CommitRequest) error {
							if after != "" {
								return contract.NewError(contract.CodeUnavailable, "no network")
							}
							mac.onCommit(nil)
							goes()
							return nil
						})
						_, _ = mac.s.Flush(testCtx(t), testNS)
						if after != "" {
							mac.stop()
							mac.onCommit(nil)
							goes()
							mac.start()
						}
						r.settle()
						r.joins()
						first := ""
						for _, d := range r.devs {
							refs := d.git("for-each-ref", "--format=%(refname) %(objectname)")
							for _, id := range ids {
								if !strings.Contains(refs, id) {
									t.Errorf("%s: no branch has %s: %s", d.name, id[:8], refs)
								}
							}
							if first = cmp.Or(first, refs); refs != first {
								t.Errorf("%s has other branches:\n%s\nthan %s:\n%s", d.name, refs, r.devs[0].name, first)
							}
							if out, err := d.fsck(d.root); err != nil {
								t.Errorf("%s: the repository is not whole: %v\n%s", d.name, err, out)
							}
						}
					})
				}
			}
		}
	}
}

// A tag that loses is kept under the second in which it was made. Another version of it from the same second gets a name of its own.
func TestGitKeepsTwoTagsOfOneSecond(t *testing.T) {
	r := newRepo(t, "Mac", "Mac")
	mac, at := r.devs[0], time.Unix(1767225600, 0)
	ids := []string{r.base, mac.commit("two")}
	mac.onEngine(func(_ context.Context, e *engine) error {
		for _, id := range append(ids, ids...) { // the same one again gets no other name
			if err := e.keepCommit(".git/refs/tags/v1", id, "Server", at); err != nil {
				return err
			}
		}
		return nil
	})
	kept := strings.Fields(mac.git("for-each-ref", "--format=%(objectname)", "refs/lunafold/conflicts/"))
	slices.Sort(kept)
	if slices.Sort(ids); !slices.Equal(kept, ids) {
		t.Errorf("kept %v, want %v", kept, ids)
	}
}

// Another device moved a branch, or HEAD, while it had moved here too. Then it goes back here to what it was when the two last agreed: nothing
// goes up that would meet the other one's, and it comes all the same.
func TestGitBackAgainTakesTheOthersMove(t *testing.T) {
	for _, authority := range []string{"Mac", "Server"} {
		t.Run("the authority is "+authority, func(t *testing.T) {
			r := newRepo(t, authority, "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			server.git("branch", "fix")
			r.settle()
			id := server.commit("of Server")
			server.git("symbolic-ref", "HEAD", "refs/heads/fix")
			server.flush()
			head, _ := mac.read(".git/HEAD")
			mac.git("update-ref", "refs/heads/main", mac.git("commit-tree", "-p", "main", "-m", "of Mac", "main^{tree}"))
			mac.git("update-ref", "--no-deref", "HEAD", r.base)
			mac.apply()
			mac.git("symbolic-ref", "HEAD", strings.TrimPrefix(strings.TrimSpace(head), "ref: "))
			mac.git("update-ref", "refs/heads/main", r.base)
			r.settle()
			r.want(map[string]string{"main": id, "fix": r.base})
			for _, d := range r.devs {
				if got := d.git("symbolic-ref", "HEAD"); got != "refs/heads/fix" {
					t.Errorf("%s: HEAD is %s", d.name, got)
				}
			}
		})
	}
}

// The packs with the old commits are gone here, since somebody began anew, and a commit of the other device on top of them comes. Its
// branch waits until they are back. Without them it would stand without its history, and for good when the folder gets another name just
// then. A branch that came before that goes along with the folder: 0 rounds are as many as that takes, and on a slow computer 1 can be.
func TestGitBranchWaitsForItsHistory(t *testing.T) {
	for _, renamed := range []bool{false, true} {
		for rounds := range 4 {
			t.Run(fmt.Sprintf("after %d rounds, renamed then %v", rounds, renamed), func(t *testing.T) {
				r, here, there := anewRepo(t, "Mac", 1)
				there.gitIn("proj", "gc", "-q")
				r.settle()
				id := here.commitIn("proj", "more")
				want := here.history("proj", id)
				here.flush()
				anewWays[0].do(there)
				in := func(dir string) bool { return there.gitIn(dir, "rev-parse", "main") == id }
				for n, end := 0, time.Now().Add(time.Minute); n < rounds || rounds == 0 && !in("proj") && time.Now().Before(end); n++ {
					there.flush()
					if out, err := there.tryGit("proj", "--git-dir=.git", "rev-list", "--objects", "--all"); err != nil {
						t.Errorf("a branch here lacks its history: %s", out)
					}
				}
				if rounds == 0 && !in("proj") {
					t.Fatal("the branch did not come")
				}
				dir := "proj"
				if renamed {
					there.mv("proj", "moved")
					if in("moved") {
						dir = "moved"
					}
				}
				r.settle()
				r.joins()
				r.hasHistory(dir, id, want)
				for _, d := range r.devs {
					if out, err := d.fsck(d.abs("moved")); renamed && err != nil {
						t.Errorf("%s: the renamed repository is not whole: %v\n%s", d.name, err, out)
					}
				}
			})
		}
	}
}

// rm -rf .git takes away the objects first, and the sync looks in the middle of that. Nothing is put back under its hands.
func TestGitRmGoesThroughARound(t *testing.T) {
	r, _, there := anewRepo(t, "Mac", 0) // the objects are another device's: those come back while the repository is there
	if err := os.RemoveAll(there.abs("proj/.git/objects")); err != nil {
		t.Fatal(err)
	}
	there.flush()
	there.flush()
	if there.exists("proj/.git/objects") {
		t.Errorf("rm finds its folder full again: %v", there.names("proj/.git/objects"))
	}
	there.rmRepo("proj/.git")
	r.settle()
	for _, d := range r.devs {
		if d.exists("proj/.git/HEAD") || d.exists("proj/.git/objects") { // the hooks are each computer's own
			t.Errorf("%s has the repository again: %v", d.name, d.names("proj/.git"))
		}
	}
	r.rests()
}

// A clone with --depth takes the place of a whole repository, or one that leaves out the files of old commits. git writes down where the
// history of the first one ends, and there it would end everywhere.
func TestGitShallowCloneCutsNoHistory(t *testing.T) {
	for _, how := range []string{"--depth=1", "--filter=blob:none"} {
		for i, order := range anewOrders {
			t.Run(how+", "+order.name, func(t *testing.T) {
				r, here, there := anewRepo(t, []string{"Mac", "Second"}[i%2], 1)
				if i%2 == 0 {
					there.gitIn("proj", "gc", "-q")
					r.settle()
				}
				r.anew(here, there, i, anewWorks[0].do, func(d *device) {
					d.gitIn("proj", "config", "uploadpack.allowFilter", "true")
					d.gitIn("", "clone", "-q", "--no-local", how, "file://"+d.abs("proj"), "../again")
					d.rmRepo("proj")
					d.mv("../again", "proj")
				})
			})
		}
	}
}

// The history of a clone ends where nobody has more of it, and a device that has more than another one's keeps its own end.
func TestGitShallowEndsWhereNobodyHasMore(t *testing.T) {
	r, here, there := anewRepo(t, "Mac", 1)
	there.mkdir("../whole")
	there.gitIn("../whole", "init", "-q", "-b", "main")
	for i := range 5 {
		there.commitIn("../whole", fmt.Sprint("commit ", i))
	}
	depth := func(n int) {
		there.gitIn("", "clone", "-q", "--no-local", fmt.Sprint("--depth=", n), "file://"+there.abs("../whole"), "../part")
		there.rmRepo("part")
		there.mv("../part", "part")
	}
	depth(3)
	id := there.gitIn("part", "rev-parse", "HEAD")
	want := there.gitIn("part", "rev-list", "--topo-order", id)
	r.settle()
	if got := here.gitIn("part", "rev-list", "--topo-order", id); got != want || strings.Count(got, "\n") != 2 {
		t.Fatalf("the clone has the history\n%s\nwant the last three commits\n%s", got, want)
	}
	depth(1)
	there.flush()
	r.settle()
	r.joins()
	r.hasHistory("part", id, want)
	r.rests()
}

// The index names the folders in which nothing is staged as well, and git reads those.
func TestGitStagedFoldersKeepTheirTrees(t *testing.T) {
	for maker := range 2 {
		for _, commits := range []bool{true, false} {
			t.Run(fmt.Sprintf("maker %d, the new one has a commit %v", maker, commits), func(t *testing.T) {
				r, here, there := anewRepo(t, "Mac", maker)
				d := r.devs[maker]
				d.write("proj/docs/a.txt", "a\n")
				d.write("proj/src/b.txt", "b\n")
				d.gitIn("proj", "add", ".")
				d.commitIn("proj", "folders")
				r.settle()
				here.write("proj/src/new.txt", "staged, in no commit\n")
				here.gitIn("proj", "add", "src/new.txt")
				there.rmRepo("proj/.git")
				there.gitIn("proj", "init", "-q", "-b", "main")
				if commits {
					there.commitIn("proj", "anew")
				}
				there.flush()
				r.settle()
				r.joins()
				for _, d := range r.devs {
					if out, err := d.fsck(d.abs("proj")); err != nil {
						t.Errorf("%s: the repository is not whole: %v\n%s", d.name, err, out)
					}
				}
			})
		}
	}
}

// git maintenance names its packs loose-<hash>. They are packs like all others.
func TestGitPacksOfMaintenanceAreLookedAt(t *testing.T) {
	for i, order := range anewOrders {
		t.Run(order.name, func(t *testing.T) {
			r, here, there := anewRepo(t, "Mac", i%2)
			for range 2 { // the first makes the pack, the second takes the loose ones away
				r.devs[i%2].gitIn("proj", "maintenance", "run", "--task=loose-objects")
			}
			r.settle()
			if n := r.devs[1-i%2].packs("proj"); len(n) != 1 || !strings.HasPrefix(n[0], "loose-") {
				t.Fatalf("the packs are %v", n)
			}
			r.anew(here, there, i, anewWorks[0].do, anewWays[0].do)
		})
	}
}

// packs are the packs of the repository in dir, by their names without an ending.
func (d *device) packs(dir string) (packs []string) {
	for _, n := range d.names(dir + "/.git/objects/pack") {
		if stem, ok := strings.CutSuffix(n, ".pack"); ok {
			packs = append(packs, stem)
		}
	}
	return packs
}

// A branch of another device waits for its lock while git gc runs again and again. What gc took away does not come back each time.
func TestGitGcWhileABranchWaits(t *testing.T) {
	r, here, there := anewRepo(t, "Mac", 0)
	for _, d := range r.devs { // git's own maintenance after a commit does not count here
		d.gitIn("proj", "config", "maintenance.auto", "false")
		// The git of Ubuntu 24.04 gives up all of gc when it cannot lock the log of one branch. No log is old enough here anyway.
		d.gitIn("proj", "config", "gc.reflogExpire", "never")
		d.gitIn("proj", "config", "gc.reflogExpireUnreachable", "never")
	}
	here.gitIn("proj", "gc", "-q")
	r.settle()
	here.write("proj/.git/refs/heads/old.lock", "")
	there.gitIn("proj", "checkout", "-q", "old")
	id := there.commitIn("proj", "theirs")
	want := there.history("proj", id)
	there.gitIn("proj", "checkout", "-q", "main")
	there.flush()
	here.apply()
	for round := range 4 {
		here.commitIn("proj", fmt.Sprint("mine", round))
		here.flush()
		if out, err := here.tryGit("proj", "gc", "-q"); err != nil {
			if strings.Contains(out, "refs/heads/old.lock") { // git 2.43 wants each branch for itself
				t.Skip("this git runs no gc while a branch has its lock")
			}
			t.Fatal(out)
		}
		for range 3 {
			here.flush()
			here.apply()
		}
		if n := here.packs("proj"); len(n) > 1 {
			t.Errorf("git gc %d: %d packs", round, len(n))
		}
	}
	here.remove("proj/.git/refs/heads/old.lock")
	r.settle()
	r.keepsAll("proj", id, want)
}

// The disk is full, a commit of another device waits for room, and git gc makes some. The old pack does not take it again.
func TestGitGcMakesRoomOnAFullDisk(t *testing.T) {
	var free atomic.Int64
	free.Store(1 << 40)
	old := diskFree
	diskFree = func(*localFS) (int64, error) { return free.Load(), nil }
	t.Cleanup(func() { diskFree = old; diskFull.Store(false) })
	r := &repo{t: t, c: newCluster(t)}
	for _, name := range []string{"Mac", "Second"} {
		r.devs = append(r.devs, r.c.device(name, contract.DeviceLaptop))
	}
	here, there := r.devs[0], r.devs[1]
	large := func(d *device, name string) {
		b := make([]byte, 3<<20)
		rand.Read(b)
		d.write("proj/"+name, string(b))
	}
	here.mkdir("proj")
	here.gitIn("proj", "init", "-q", "-b", "main")
	here.gitIn("proj", "config", "maintenance.auto", "false")
	large(here, "mine.bin")
	here.commitIn("proj", "base")
	here.gitIn("proj", "branch", "side")
	here.gitIn("proj", "gc", "-q")
	r.settle()
	there.gitIn("proj", "checkout", "-q", "side")
	large(there, "theirs.bin")
	there.commitIn("proj", "theirs")
	there.gitIn("proj", "checkout", "-q", "main")
	there.flush()
	there.stop()
	free.Store(0)
	diskFull.Store(true)
	here.s.Apply(testCtx(t), testNS) // says that the disk is full
	diskFull.Store(false)
	free.Store(1 << 20) // less than the large file needs
	here.commitIn("proj", "mine")
	here.s.Flush(testCtx(t), testNS)
	here.gitIn("proj", "gc", "-q")
	packs := here.packs("proj")
	for range 3 {
		here.s.Flush(testCtx(t), testNS)
		time.Sleep(gitRetry / 2)
	}
	if n := here.packs("proj"); !slices.Equal(n, packs) {
		t.Errorf("on the full disk are the packs %v, git gc left %v", n, packs)
	}
}

// git fetch deletes the file pack-<hash>.keep, and git gc the .bitmap: the pack stays, and the file is gone on every device.
func TestGitOneFileOfAPackGoesAlone(t *testing.T) {
	for i, ending := range []string{".keep", ".bitmap", ".promisor", ".mtimes"} {
		t.Run(ending, func(t *testing.T) {
			r, _, _ := anewRepo(t, "Mac", 0)
			r.devs[0].gitIn("proj", "gc", "-q")
			r.settle()
			p := "proj/.git/objects/pack/" + r.devs[0].packs("proj")[0] + ending
			d := r.devs[i%2]
			d.write(p, "something\n")
			r.settle()
			for _, d := range r.devs {
				if !d.exists(p) {
					t.Fatalf("%s has no %s", d.name, p)
				}
			}
			d.remove(p)
			r.settle()
			for _, d := range r.devs {
				if d.exists(p) || len(d.packs("proj")) != 1 {
					t.Errorf("%s has the packs %v, and %s: %v", d.name, d.packs("proj"), p, d.exists(p))
				}
			}
			if _, ok := r.c.entry(p); ok {
				t.Errorf("the hub has %s", p)
			}
		})
	}
}

// A pack that the disk does not let go, since a program has it open, is asked for again every few seconds. What leads to it is looked at
// once, and again when a branch moved.
func TestGitPackInUseIsLookedAtOnce(t *testing.T) {
	r, here, there := anewRepo(t, "Mac", 1)
	there.gitIn("proj", "gc", "-q")
	r.settle()
	const dir = "proj/.git/objects/pack"
	held, pack := here.abs(dir), here.packs("proj")[0]
	t.Cleanup(func() { os.Chmod(held, 0o755) })
	there.gitIn("proj", "commit", "-q", "--amend", "-m", "again")
	there.gitIn("proj", "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
	there.gitIn("proj", "repack", "-a", "-d", "-q", "-f", "--depth=1")
	there.onCommit(func(req contract.CommitRequest) error {
		if slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Path == dir+"/"+pack+".pack" }) {
			here.apply() // the new pack is there
			return os.Chmod(held, 0o555)
		}
		return nil
	})
	there.flush()
	there.onCommit(nil)
	if os.WriteFile(filepath.Join(held, "x"), nil, 0o600) == nil {
		t.Skip("this user may write everywhere")
	}
	looks := func(what string, again bool) {
		t.Helper()
		here.onEngine(func(_ context.Context, e *engine) error {
			look, ok := e.gitLooks["proj/.git"]
			if !ok || len(look.goes) == 0 {
				t.Fatalf("%s: nothing waits for the disk: %v", what, slices.Collect(maps.Keys(e.deferred)))
			}
			if look.goes["seen"] == again {
				t.Errorf("%s: looked again %v, want %v", what, !look.goes["seen"], again)
			}
			look.goes["seen"] = true
			return nil
		})
	}
	here.apply()
	looks("first", true)
	for range 2 {
		time.Sleep(gitRetry + gitRetry/10)
		here.apply()
	}
	looks("nothing changed", false)
	here.gitIn("proj", "branch", "another")
	time.Sleep(gitRetry + gitRetry/10)
	here.apply()
	looks("a new branch", true)
	os.Chmod(held, 0o755)
	eventually(t, 20*time.Second, "the pack goes when it can", func() bool { here.apply(); return !slices.Contains(here.packs("proj"), pack) })
	r.settle()
	r.rests()
}
