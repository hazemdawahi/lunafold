package sync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Git worktrees of other tools (worktree.go, state.md §12.1 and §12.3): what git keeps about one goes only where its files go,
// and every commit in it has a name on every computer.

// trees is a linked folder with the repository shop in it, on the computers Mac and Linux (or a server of that name). Their
// linked folders have different paths; with relative the paths in git's entries lead to the same place on both.
type trees struct {
	*repo
	a, b *device
	outs map[*device]string // a folder of each computer outside its linked folder, as ~/.codex/worktrees
	open bool               // the computers see each other's folders: for engines that run by themselves
}

func newTrees(t *testing.T, kindB contract.DeviceKind, opts ...deviceOption) *trees {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the folders of the other computer cannot be hidden from git there")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Parallel()
	c := newCluster(t)
	r := &repo{t: t, c: c}
	r.devs = []*device{c.device("Mac", contract.DeviceLaptop, opts...), c.device("Linux", kindB, opts...)}
	w := &trees{repo: r, a: r.devs[0], b: r.devs[1], outs: map[*device]string{}}
	for _, d := range r.devs {
		w.outs[d] = filepath.Join(t.TempDir(), "worktrees")
		if err := os.MkdirAll(w.outs[d], 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.a.write("notes.txt", "a linked folder that is suddenly empty would pause\n")
	w.a.mkdir("shop")
	w.a.gitIn("shop", "init", "-q", "-b", "main")
	w.a.write("shop/web/index.html", "<h1>shop</h1>\n")
	w.a.write("shop/main.go", "package main\n")
	r.base = w.a.commitIn("shop", "base")
	r.settle()
	c.mu.Lock()
	c.gitAuth = "dev_mac"
	c.mu.Unlock()
	return w
}

func (w *trees) relative() { w.a.relativePaths("shop") }

// hide takes the folders of the other computer out of git's sight: here they are on the same disk.
func (w *trees) hide(d *device) (show func()) {
	var hidden []string
	for _, o := range w.devs {
		if o != d && !w.open {
			hidden = append(hidden, filepath.Dir(o.root), filepath.Dir(w.outs[o]))
		}
	}
	for _, p := range hidden {
		if err := os.Chmod(p, 0); err != nil {
			w.t.Fatal(err)
		}
	}
	return func() {
		for _, p := range hidden {
			if err := os.Chmod(p, 0o755); err != nil {
				w.t.Error(err)
			}
		}
	}
}

// try runs git in dir, absolute or in d's linked folder.
func (w *trees) try(d *device, dir string, args ...string) (string, error) {
	if !filepath.IsAbs(dir) {
		dir = d.abs(dir)
	}
	defer w.hide(d)()
	out, err := d.tryGit("", append([]string{"-C", dir}, args...)...)
	return strings.TrimSpace(out), err
}

func (w *trees) must(d *device, dir string, args ...string) string {
	w.t.Helper()
	out, err := w.try(d, dir, args...)
	if err != nil {
		w.t.Fatalf("%s, in %s: git %v: %v\n%s", d.name, dir, args, err, out)
	}
	return out
}

// is fails the test when git says something else.
func (w *trees) is(d *device, dir, want string, args ...string) {
	w.t.Helper()
	if got, err := w.try(d, dir, args...); got != want || err != nil {
		w.t.Errorf("%s, in %s: git %s says (%v)\n%s\nwant\n%s", d.name, dir, strings.Join(args, " "), err, got, want)
	}
}

func treePut(t testing.TB, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// task makes a worktree of shop at dir on d with one commit of its own, one file that is staged, one edit that is not, and one
// new file: an agent at work. args come before the path.
func (w *trees) task(d *device, dir string, args ...string) (commit string) {
	w.t.Helper()
	w.must(d, "shop", append(append([]string{"worktree", "add", "-q"}, args...), dir)...)
	return w.work(d, dir)
}

func (w *trees) work(d *device, dir string) string {
	w.t.Helper()
	treePut(w.t, filepath.Join(dir, "one.txt"), "one, from "+d.name+"\n")
	w.must(d, dir, "add", "one.txt")
	w.must(d, dir, "commit", "-q", "-m", "one, from "+d.name)
	treePut(w.t, filepath.Join(dir, "staged.txt"), "staged\n")
	w.must(d, dir, "add", "staged.txt")
	treePut(w.t, filepath.Join(dir, "main.go"), "package main // edited\n")
	treePut(w.t, filepath.Join(dir, "new.txt"), "new\n")
	return w.must(d, dir, "rev-parse", "HEAD")
}

// What git status says after task, and after the next commit; try takes the first space away.
const (
	atWork    = "M main.go\nA  staged.txt\n?? new.txt"
	afterNext = "M main.go\n?? new.txt"
)

// next commits a new file name in the worktree dir of d, with what is staged there, and fails the test when that commit holds
// anything else: one that was made on a branch which moved away undoes the work there.
func (w *trees) next(d *device, dir, name string, staged ...string) (id string) {
	w.t.Helper()
	treePut(w.t, filepath.Join(dir, name), name+"\n")
	w.must(d, dir, "add", name)
	w.must(d, dir, "commit", "-q", "-m", name)
	names := append(staged, name)
	slices.Sort(names)
	w.is(d, dir, strings.Join(names, "\n"), "show", "--name-only", "--format=", "HEAD")
	return w.must(d, dir, "rev-parse", "HEAD")
}

// nothing fails the test when the hub has something of a worktree.
func (w *trees) nothing() {
	w.t.Helper()
	for _, p := range w.c.remotePaths("shop/.git/worktrees") {
		if p != "shop/.git/worktrees" {
			w.t.Errorf("the hub has %s", p)
			return
		}
	}
}

// whole fails unless both repositories are whole and have each of the commits.
func (w *trees) whole(ids ...string) {
	w.t.Helper()
	for _, d := range w.devs {
		w.is(d, "shop", "", "fsck", "--no-dangling", "--no-progress")
		for _, id := range ids {
			w.is(d, "shop", "commit", "cat-file", "-t", id)
		}
	}
}

// named fails unless each commit of made is in both repositories and has a name there. made gives what each is.
func (w *trees) named(made map[string]string) {
	w.t.Helper()
	w.whole()
	for _, d := range w.devs {
		have := w.must(d, "shop", "rev-list", "--all")
		for id, what := range made {
			if !strings.Contains(have, id) {
				w.t.Errorf("%s: nothing names the commit of %s (%s)", d.name, what, id)
			}
		}
	}
}

// goesOn fails unless d has one warning that its worktree tree goes on, on branch, instead of the branch was; with branch ""
// none.
func (w *trees) goesOn(d *device, tree, was, branch string) {
	w.t.Helper()
	var got []string
	for _, x := range d.warnings(contract.WarnConflictBranch) {
		if x.Details["worktree"] != nil {
			got = append(got, fmt.Sprint(x.Details["worktree"], " ", x.Details["path"], " ", x.Details["conflictRef"]))
		}
	}
	var want []string
	if branch != "" {
		want = []string{tree + " shop/.git/refs/heads/" + was + " refs/heads/" + branch}
	}
	if !slices.Equal(got, want) {
		w.t.Errorf("%s warns of the worktrees %q, want %q", d.name, got, want)
	}
}

func daysAgo(n int) time.Time { return time.Now().AddDate(0, 0, -n) }

// The other computer cleans up; the worktree of this one goes on, and its branch is free there.
func TestTreeOutside(t *testing.T) {
	t.Parallel()
	for _, does := range []string{"worktree prune", "worktree prune --expire now", "gc -q", "gc -q --prune=now"} {
		t.Run(does, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir := filepath.Join(w.outs[w.a], "task1")
			w.task(w.a, dir, "-b", "task1")
			w.a.setMtime("shop/.git/worktrees/task1/index", daysAgo(100)) // git gc takes only idle ones
			w.settle()
			w.nothing()
			w.must(w.b, "shop", strings.Fields(does)...)
			w.settle()
			w.is(w.a, dir, atWork, "status", "--short")
			w.is(w.a, dir, "task1", "branch", "--show-current")
			id := w.next(w.a, dir, "two.txt", "staged.txt")
			w.settle()
			w.is(w.b, "shop", id, "rev-parse", "task1")
			w.whole(id)
			w.is(w.b, "shop", "", "switch", "-q", "task1")
		})
	}
}

// Both make a worktree with the same name before they hear of each other.
func TestTreeSameName(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"a branch each", "no branch"} {
		t.Run(how, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			ids := map[*device]string{}
			for _, d := range w.devs {
				args := []string{"-b", "from-" + d.name}
				if how == "no branch" {
					args = []string{"--detach"}
				}
				ids[d] = w.task(d, filepath.Join(w.outs[d], "shop"), args...)
			}
			w.settle()
			w.nothing()
			for _, d := range w.devs {
				dir := filepath.Join(w.outs[d], "shop")
				w.is(d, dir, ids[d], "rev-parse", "HEAD")
				w.is(d, dir, atWork, "status", "--short")
				ids[d] = w.next(d, dir, "two-"+d.name+".txt", "staged.txt")
			}
			w.settle()
			w.whole(slices.Collect(maps.Values(ids))...)
		})
	}
}

// The other computer takes the branch. Its commit is not undone by the next one in the worktree, nor the other way round, and
// none is lost, also when git cleans up there. The worktree has a branch of its own, and one warning says so until it left it.
func TestTreeLetsItsBranchGo(t *testing.T) {
	t.Parallel()
	for _, does := range []string{"commits", "amends", "deletes it", "only looks", "renames it", "commits, all packed"} {
		t.Run(does, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir := filepath.Join(w.outs[w.a], "one")
			w.task(w.a, dir, "-b", "fix/task1")
			w.must(w.a, dir, "add", ".")
			w.must(w.a, dir, "commit", "-q", "-m", "all of it")
			mine := w.must(w.a, dir, "rev-parse", "HEAD")
			if does == "commits, all packed" {
				w.must(w.a, "shop", "pack-refs", "--all")
			}
			treePut(t, filepath.Join(dir, "main.go"), "package main // open\n")
			treePut(t, filepath.Join(dir, "staged2.txt"), "staged\n")
			w.must(w.a, dir, "add", "staged2.txt")
			w.settle()
			w.goesOn(w.a, "", "", "")
			w.must(w.b, "shop", "switch", "-q", "fix/task1") // git there does not refuse it
			switch does {
			case "commits", "amends", "commits, all packed":
				w.b.write("shop/one.txt", "one, better, from Linux\n")
				args := []string{"commit", "-q", "-a", "-m", "work on Linux"}
				if does == "amends" {
					args = append(args, "--amend")
				}
				w.must(w.b, "shop", args...)
			case "deletes it":
				w.must(w.b, "shop", "switch", "-q", "main")
				w.must(w.b, "shop", "branch", "-q", "-D", "fix/task1")
			case "renames it":
				w.must(w.b, "shop", "switch", "-q", "main")
				w.must(w.b, "shop", "branch", "-m", "fix/task1", "fix/other")
			}
			w.settle()
			name := "fix/" + from("task1", "Mac", mine)
			w.is(w.a, dir, name, "branch", "--show-current")
			w.goesOn(w.a, "one", "fix/task1", name)
			w.goesOn(w.b, "", "", "")
			w.is(w.a, dir, "M main.go\nA  staged2.txt", "status", "--short")
			id := w.next(w.a, dir, "next.txt", "staged2.txt")
			w.settle()
			for _, d := range w.devs {
				w.is(d, "shop", "", "status", "--short")
			}
			w.must(w.b, "shop", "gc", "-q", "--prune=now")
			w.settle()
			w.whole(id, mine)
			w.is(w.a, dir, "M main.go", "status", "--short")
			w.is(w.b, "shop", id, "rev-parse", name)
			w.goesOn(w.a, "one", "fix/task1", name)
			w.must(w.a, dir, "switch", "-q", "-c", "elsewhere")
			w.settle()
			w.goesOn(w.a, "", "", "")
		})
	}
}

// The warning goes with the worktree, and with the branch.
func TestTreeWarningGoes(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"the worktree is removed", "the branch goes too"} {
		t.Run(how, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir := filepath.Join(w.outs[w.a], "one")
			id := w.task(w.a, dir, "-b", "task1")
			w.settle()
			w.must(w.b, "shop", "switch", "-q", "task1")
			w.settle()
			w.goesOn(w.a, "one", "task1", from("task1", "Mac", id))
			w.must(w.a, "shop", "worktree", "remove", "--force", dir)
			if how != "the worktree is removed" {
				w.must(w.a, "shop", "branch", "-q", "-D", from("task1", "Mac", id))
			}
			w.settle()
			w.goesOn(w.a, "", "", "")
		})
	}
}

// The name of the new branch is taken: by another commit, loose or packed, or by a worktree that stands on it. One at this very
// commit was made by a run that was cut, and is used.
func TestTreeTakenName(t *testing.T) {
	t.Parallel()
	for _, taken := range []string{"other commit", "other commit, packed", "same commit", "worktree on it", "long name too"} {
		t.Run(taken, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir := filepath.Join(w.outs[w.a], "one")
			id := w.task(w.a, dir, "-b", "task1")
			name, want := from("task1", "Mac", id), "task1-from-Mac-"+id
			switch taken {
			case "same commit":
				w.must(w.a, "shop", "branch", name, id)
				want = name
			case "worktree on it":
				w.must(w.a, "shop", "worktree", "add", "-q", "-b", name, filepath.Join(w.outs[w.a], "two"), id)
			case "long name too":
				w.must(w.a, "shop", "branch", want, "main")
				want += "-2"
				fallthrough
			default:
				w.must(w.a, "shop", "branch", name, "main")
			}
			if taken == "other commit, packed" {
				w.must(w.a, "shop", "pack-refs", "--all")
			}
			w.settle()
			w.must(w.b, "shop", "switch", "-q", "task1")
			w.settle()
			w.is(w.a, dir, want, "branch", "--show-current")
			w.is(w.a, dir, id, "rev-parse", "HEAD")
			w.is(w.a, dir, atWork, "status", "--short")
			w.whole(id)
		})
	}
}

// Commits made on the new branch stay when the worktree goes, also when git cleans up on both.
func TestTreeLetGoThenRemoved(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	dir := filepath.Join(w.outs[w.a], "one")
	w.task(w.a, dir, "-b", "task1")
	w.settle()
	w.b.gitIn("shop", "switch", "-q", "task1")
	theirs := w.b.commitIn("shop", "theirs")
	w.settle()
	made := map[string]string{theirs: "Linux"}
	made[w.next(w.a, dir, "two.txt", "staged.txt")] = "two"
	made[w.next(w.a, dir, "three.txt")] = "three"
	w.must(w.a, "shop", "worktree", "remove", "--force", dir)
	for range 2 {
		for _, d := range w.devs {
			w.must(d, "shop", "reflog", "expire", "--expire=now", "--all")
			w.must(d, "shop", "gc", "-q", "--prune=now")
		}
		w.settle()
	}
	w.named(made)
}

// A worktree without a branch, as the Codex app makes them: git on the other computer does not throw its commits away.
func TestTreeWithoutBranch(t *testing.T) {
	t.Parallel()
	for _, does := range []string{"gc now", "gc two weeks later", "prune, then gc now"} {
		t.Run(does, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir := filepath.Join(w.outs[w.a], "shop")
			w.task(w.a, dir, "--detach")
			for i, name := range []string{"two.txt", "three.txt"} {
				id := w.next(w.a, dir, name, []string{"staged.txt"}[i:]...)
				w.must(w.a, "shop", "gc", "-q") // into a pack: the engine fetches a loose object again
				w.settle()
				switch does {
				case "gc now":
					w.must(w.b, "shop", "gc", "-q", "--prune=now")
				case "prune, then gc now":
					w.must(w.b, "shop", "worktree", "prune")
					w.must(w.b, "shop", "gc", "-q", "--prune=now")
				default:
					if err := filepath.WalkDir(w.b.abs("shop/.git/objects"), func(p string, e os.DirEntry, err error) error {
						if err != nil || e.IsDir() {
							return err
						}
						return os.Chtimes(p, daysAgo(15), daysAgo(15))
					}); err != nil {
						t.Fatal(err)
					}
					w.must(w.b, "shop", "gc", "-q")
				}
				w.settle()
				w.whole(id)
				w.is(w.a, dir, id, "rev-parse", "HEAD")
			}
		})
	}
}

// The name of that commit goes with the worktree, or when it gets a branch, also out of packed-refs. git shows nothing of it.
func TestTreeRefGoes(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"removed", "gets a branch", "packed, removed", "packed there, removed"} {
		t.Run(how, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir := filepath.Join(w.outs[w.a], "shop")
			w.must(w.a, "shop", "tag", "-a", "v1", "-m", "v1") // packed-refs has a second line for it
			id := w.task(w.a, dir, "--detach")
			w.settle()
			for _, d := range w.devs {
				w.is(d, "shop", id, "for-each-ref", "--format=%(objectname)", "refs/lunafold")
				w.is(d, "shop", "* main", "branch", "-a")
				w.is(d, "shop", "", "status", "--short")
			}
			bare := t.TempDir()
			w.must(w.a, "shop", "init", "-q", "--bare", bare)
			w.must(w.a, "shop", "push", "-q", bare, "main")
			w.is(w.a, bare, "refs/heads/main", "for-each-ref", "--format=%(refname)")
			switch how {
			case "packed, removed":
				w.must(w.a, "shop", "gc", "-q")
			case "packed there, removed":
				w.must(w.b, "shop", "gc", "-q")
				w.settle()
			}
			tags := w.must(w.a, "shop", "show-ref", "--tags", "-d")
			if how == "gets a branch" {
				w.must(w.a, dir, "switch", "-q", "-c", "kept")
			} else {
				w.must(w.a, "shop", "worktree", "remove", "--force", dir)
			}
			w.settle()
			for _, d := range w.devs {
				w.is(d, "shop", "", "for-each-ref", "refs/lunafold")
				w.is(d, "shop", tags, "show-ref", "--tags", "-d")
			}
			w.whole()
		})
	}
}

// onePage has d read the feed one commit at a time.
type onePage struct{ contract.Storage }

func (s onePage) Changes(ctx context.Context, ns string, since int64, o contract.ChangesOptions) (contract.ChangesPage, error) {
	o.Limit = 1
	return s.Storage.Changes(ctx, ns, since, o)
}

// Another computer deletes the repository, or deletes it and clones it again, while this one has a worktree of it outside.
// Nothing of the old one comes back, the new one is whole, and the files here stay.
func TestTreeDeletedRepository(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"--detach", "--detach, not told yet", "-b task1", "-b task1, not told yet"} {
		for _, again := range []string{"deleted", "cloned again", "cloned again with the branch", "deleted, then cloned again"} {
			for _, small := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %s, small pages %v", how, again, small), func(t *testing.T) {
					w := newTrees(t, contract.DeviceLaptop)
					origin := filepath.Join(w.outs[w.a], "origin")
					w.must(w.a, "shop", "clone", "-q", "--bare", ".", origin)
					dir := filepath.Join(w.outs[w.b], "one")
					args, rest, _ := strings.Cut(how, ",")
					id := w.task(w.b, dir, strings.Fields(args)...)
					if rest == "" {
						w.settle()
						w.whole(id)
					}
					if again == "cloned again with the branch" {
						w.must(w.a, "shop", "push", "-q", origin, "main:task1")
					}
					if small {
						w.b.onEngine(func(_ context.Context, e *engine) error {
							e.s.deps.Storage = onePage{e.s.deps.Storage}
							return nil
						})
					}
					if err := os.RemoveAll(w.a.abs("shop")); err != nil {
						t.Fatal(err)
					}
					if again == "deleted, then cloned again" || again == "deleted" && small {
						w.a.flush()
						if !small {
							w.b.apply()
							w.b.flush()
						}
					}
					if again != "deleted" {
						w.must(w.a, "", "clone", "-q", origin, w.a.abs("shop"))
						if strings.HasSuffix(again, "branch") {
							w.must(w.a, "shop", "branch", "-q", "task1", "origin/task1")
						}
					}
					w.settle()
					w.settle()
					if got, err := os.ReadFile(filepath.Join(dir, "new.txt")); err != nil || string(got) != "new\n" {
						t.Errorf("the files of the worktree: %q, %v", got, err)
					}
					if again == "deleted" {
						for _, p := range w.c.remotePaths("shop") {
							if strings.Contains(p, "/refs/lunafold/") || strings.Contains(p, "-from-") {
								t.Errorf("the hub has %s", p)
							}
						}
						if rest == "" { // what nobody else has yet comes back, as any new file in a deleted folder
							if w.a.exists("shop/.git") {
								t.Errorf("Mac has shop/.git again: %q", w.a.names("shop/.git"))
							}
							w.c.noEntry("shop/.git")
						}
						return
					}
					w.is(w.a, "shop", "", "fsck", "--no-dangling", "--no-progress")
					w.must(w.a, "shop", "fetch", "-q")
					w.must(w.a, "shop", "gc", "-q", "--prune=now")
					w.is(w.a, "shop", "", "status", "--short")
				})
			}
		}
	}
}

// Another repository is at the place of the one before, and its deletes come later: the commits of the old one are here still. No
// branch is made for them, neither when the branch goes nor when the new repository has one with its name.
func TestTreeOldRepository(t *testing.T) {
	t.Parallel()
	for _, small := range []bool{false, true} {
		for _, op := range []contract.CommitOp{contract.OpDelete, contract.OpPut} {
			t.Run(fmt.Sprintf("%s, small pages %v", op, small), func(t *testing.T) {
				w := newTrees(t, contract.DeviceLaptop)
				dir := filepath.Join(w.outs[w.b], "one")
				w.task(w.b, dir, "-b", "task1")
				w.settle()
				if small {
					w.b.onEngine(func(_ context.Context, e *engine) error {
						e.s.deps.Storage = onePage{e.s.deps.Storage}
						return nil
					})
				}
				ref := w.c.mustEntry("shop/.git/refs/heads/task1")
				moves := contract.Change{Op: contract.OpDelete, Path: ref.Path, Base: contract.BaseVersion(ref.Version)}
				if op == contract.OpPut {
					moves = w.c.fileChange(ref.Path, w.base+"\n", contract.BaseVersion(ref.Version))
				}
				w.c.commitAs("dev_mac", "Mac", moves)
				w.c.commitAs("dev_mac", "Mac", contract.Change{Op: contract.OpMkdir, Path: "shop/.git", Base: contract.BaseVersion(w.c.mustEntry("shop/.git").Version)})
				w.b.onEngine(func(ctx context.Context, e *engine) error {
					if err := e.letBranchGo(ctx, ref.Path, "", ""); err != errLocalChanged {
						t.Errorf("before the pull: %v, want %v", err, errLocalChanged)
					}
					return nil
				})
				for range 3 {
					w.b.apply()
					w.b.flush()
				}
				for _, p := range w.c.remotePaths("shop/.git/refs") {
					if strings.Contains(p, "-from-") {
						t.Errorf("the hub has %s", p)
					}
				}
			})
		}
	}
}

// Inside the linked folder with another path: nothing of the entry is written there, so git there refuses no branch and has
// nothing to clean up. The branch is taken like that of a worktree outside.
func TestTreeInsideOtherPath(t *testing.T) {
	t.Parallel()
	t.Run("the branch is taken", func(t *testing.T) {
		w := newTrees(t, contract.DeviceLaptop)
		in := "shop/.claude/worktrees/x"
		id := w.task(w.a, w.a.abs(in), "-b", "x")
		w.a.setMtime("shop/.git/worktrees/x/index", daysAgo(100))
		w.settle()
		if w.b.exists("shop/.git/worktrees/x") {
			t.Errorf("Linux has the entry: %q", w.b.names("shop/.git/worktrees/x"))
		}
		w.b.mustRead(in+"/new.txt", "new\n")
		w.must(w.b, "shop", "worktree", "prune")
		w.must(w.b, "shop", "gc", "-q")
		w.settle()
		w.is(w.a, in, atWork, "status", "--short")
		w.is(w.a, in, "x", "branch", "--show-current")
		w.must(w.b, "shop", "switch", "-q", "x")
		theirs := w.b.commitIn("shop", "theirs")
		w.settle()
		w.is(w.a, in, from("x", "Mac", id), "branch", "--show-current")
		w.goesOn(w.a, "x", "x", from("x", "Mac", id))
		w.is(w.a, in, atWork, "status", "--short")
		mine := w.next(w.a, w.a.abs(in), "next.txt", "staged.txt")
		w.settle()
		w.named(map[string]string{id: "one", mine: "Mac", theirs: "Linux"})
	})
	t.Run("without a branch", func(t *testing.T) {
		w := newTrees(t, contract.DeviceLaptop)
		in := "shop/.claude/worktrees/x"
		w.task(w.a, w.a.abs(in), "--detach")
		id := w.next(w.a, w.a.abs(in), "two.txt", "staged.txt")
		w.must(w.a, "shop", "gc", "-q")
		w.settle()
		w.must(w.b, "shop", "gc", "-q", "--prune=now")
		w.settle()
		w.whole(id)
		w.is(w.a, in, afterNext, "status", "--short")
	})
}

// Inside with the same path the entry syncs, and what somebody does in the worktree itself is done in the worktree of both.
func TestTreeInsideSamePath(t *testing.T) {
	t.Parallel()
	for _, does := range []string{"commits", "amends", "switches", "renames the branch", "removes it all"} {
		t.Run(does, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			w.relative()
			in := "shop/.claude/worktrees/x"
			w.task(w.a, w.a.abs(in), "-b", "x")
			w.settle()
			w.is(w.b, in, atWork, "status", "--short")
			branch, status := "x", afterNext
			switch does {
			case "commits":
				w.next(w.b, w.b.abs(in), "two.txt", "staged.txt")
			case "amends":
				w.must(w.b, in, "commit", "-q", "--amend", "-m", "one, better")
			case "switches":
				w.must(w.b, in, "switch", "-q", "-c", "y")
				w.must(w.b, "shop", "branch", "-q", "-D", "x")
				branch, status = "y", atWork
			case "renames the branch":
				w.must(w.b, "shop", "branch", "-m", "x", "y")
				branch, status = "y", atWork
			case "removes it all":
				w.must(w.b, "shop", "worktree", "remove", "--force", w.b.abs(in))
				w.must(w.b, "shop", "branch", "-q", "-D", "x")
				branch = ""
			}
			w.settle()
			for _, d := range w.devs {
				w.goesOn(d, "", "", "")
				if branch == "" {
					w.is(d, "shop", "* main", "branch")
					continue
				}
				w.is(d, in, branch, "branch", "--show-current")
				w.is(d, in, w.must(w.b, in, "rev-parse", "HEAD"), "rev-parse", "HEAD")
				w.is(d, in, status, "status", "--short")
			}
			w.whole()
		})
	}
}

// A folder that .gitignore or .lunafoldignore leaves out: the files stay, so the entry does.
func TestTreeIgnored(t *testing.T) {
	t.Parallel()
	for _, file := range []string{".gitignore", ".lunafoldignore"} {
		t.Run(file, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			w.a.write("shop/"+file, ".worktrees/\n")
			w.a.commitIn("shop", "ignore")
			w.relative()
			w.settle()
			w.task(w.a, w.a.abs("shop/.worktrees/x"), "-b", "x")
			w.settle()
			w.nothing()
			w.must(w.b, "shop", "worktree", "prune")
			w.settle()
			w.is(w.a, "shop/.worktrees/x", atWork, "status", "--short")
		})
	}
}

// A worktree of the other computer that syncs has the name of one here: they stay two, whichever was first.
func TestTreeNameTaken(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"outside here", "inside here", "inside here, later", "inside here, same path"} {
		t.Run(how, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			if how == "outside here" || how == "inside here, same path" {
				w.a.relativePaths("shop")
				w.b.relativePaths("shop")
			}
			there := func() { w.task(w.b, w.b.abs("there/x"), "-b", "from-Linux") }
			dir := filepath.Join(w.outs[w.a], "x")
			if how != "outside here" {
				dir = w.a.abs("here/x")
			}
			if how == "inside here, later" {
				there()
				w.settle()
			}
			id := w.task(w.a, dir, "-b", "from-Mac")
			if how != "inside here, later" {
				there()
			}
			w.settle()
			w.is(w.a, dir, id, "rev-parse", "HEAD")
			w.is(w.a, dir, atWork, "status", "--short")
			mine := w.next(w.a, dir, "two.txt", "staged.txt")
			w.settle()
			w.is(w.b, "there/x", atWork, "status", "--short")
			theirs := w.next(w.b, w.b.abs("there/x"), "three.txt", "staged.txt")
			w.settle()
			for d, at := range map[*device]string{w.a: dir, w.b: w.b.abs("there/x")} {
				w.is(d, at, "from-"+d.name, "branch", "--show-current")
				w.is(d, at, afterNext, "status", "--short")
			}
			w.named(map[string]string{mine: "Mac", theirs: "Linux"})
		})
	}
}

// Where a worktree is, by the text in its entry.
func TestTreeWhere(t *testing.T) {
	c := newCluster(t)
	out := t.TempDir()
	link, typed := filepath.Join(t.TempDir(), "link"), filepath.Join(t.TempDir(), "dev")
	linked := os.Symlink(out, typed) == nil
	if out = t.TempDir(); !linked {
		typed = t.TempDir()
	}
	d := c.device("Mac", contract.DeviceLaptop, withRoot(typed))
	d.write(".lunafoldignore", "left-out/\n")
	d.mkdir("shop/.git/worktrees/x")
	d.mkdir("caf\u00e9")
	if linked {
		if err := errors.Join(os.Symlink(typed, link), os.Symlink(out, d.abs("big-disk"))); err != nil {
			t.Fatal(err)
		}
	}
	d.rescan()
	long := strings.Repeat("/long", contract.PathMaxBytes)
	d.onEngine(func(_ context.Context, e *engine) error {
		root := e.fs.root
		folds := e.diskFold() != contract.FoldNone
		for _, x := range []struct {
			what, gitdir string
			stays        bool
		}{
			{"nothing yet", "", true},
			{"outside", filepath.Join(out, "x/.git"), true},
			{"beside, with the same start", root + "-2/x/.git", true},
			{"on a drive that is away", "/Volumes/away/x/.git", true},
			{"on another system", "C:/Users/ada/dev/x/.git", runtime.GOOS != "windows" || !strings.HasPrefix(root, `C:\Users\ada\dev`)},
			{"inside", filepath.Join(root, "x/.git"), false},
			{"inside, with slashes", filepath.ToSlash(root) + "/x/.git", false},
			{"the linked folder", filepath.Join(root, ".git"), false},
			{"inside, relative", "../../../../x/.git", false},
			{"outside, relative", "../../../../../x/.git", true},
			{"in its own entry", "y/.git", true},
			{"in a .git", "../x/.git", true},
			{"left out by a rule", filepath.Join(root, "left-out/x/.git"), true},
			{"left out by a name", filepath.Join(root, "shop/node_modules/x/.git"), true},
			{"through a link", filepath.Join(link, "x/.git"), !linked},
			{"through a link, left out", filepath.Join(link, "left-out/x/.git"), true},
			{"in a folder that is on another disk", filepath.Join(root, "big-disk/x/.git"), linked},
			{"longer than a path can be", root + long + "/.git", true},
			{"NFD", filepath.Join(root, norm.NFD.String("café/x/.git")), false},
			{"in other letters", filepath.Join(strings.ToUpper(root), "x/.git"), !folds},
		} {
			if err := os.WriteFile(d.abs("shop/.git/worktrees/x/gitdir"), []byte(x.gitdir+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			e.upRules.reset() // some disks give two files that are written at once the same time
			if got := e.staysHere("shop/.git/worktrees/x"); got != x.stays {
				t.Errorf("%s (%s): stays here %v, want %v", x.what, x.gitdir[:min(200, len(x.gitdir))], got, x.stays)
			}
		}
		// What another device wrote is a path of its own, and is not looked up on this disk.
		for text, want := range map[string]bool{
			filepath.Join(root, "x/.git"): true, filepath.Join(typed, "x/.git"): true, "../../../../x/.git": true,
			filepath.Join(link, "x/.git"): false, filepath.Join(out, "x/.git"): false, "//another-computer/share/x/.git": false,
			filepath.Join(root, "left-out/x/.git"): false, root + long + "/.git": false, "": false,
		} {
			if got := e.syncs("shop/.git/worktrees/x", []byte(text+"\n"), false, e.downRules); got != want {
				t.Errorf("from another device, %s: syncs %v, want %v", text[:min(200, len(text))], got, want)
			}
		}
		return nil
	})
}

// An entry without its gitdir, as git has it for a moment, is not sent; it goes when git has written where the worktree is.
func TestTreeHalfMade(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	w.relative()
	w.task(w.a, w.a.abs("x"), "-b", "x")
	at := w.a.abs("shop/.git/worktrees/x/gitdir")
	text, err := os.ReadFile(at)
	if err != nil {
		t.Fatal(err)
	}
	w.a.remove("shop/.git/worktrees/x/gitdir")
	w.settle()
	w.nothing()
	treePut(t, at, string(text))
	w.settle()
	w.is(w.b, "x", atWork, "status", "--short")
}

// The entry comes in two commits, wherever it is cut: the other computer has all of it or nothing.
func TestTreeInTwoCommits(t *testing.T) {
	t.Parallel()
	for _, second := range []string{"HEAD", "commondir", "gitdir", "index", "logs/HEAD", "ORIG_HEAD", "gitdir, another path"} {
		t.Run("from "+second, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			second, other := strings.CutSuffix(second, ", another path")
			if !other {
				w.relative()
				w.settle()
			}
			w.b.stop()
			w.task(w.a, w.a.abs("x"), "-b", "x")
			w.must(w.a, "x", "update-ref", "ORIG_HEAD", "HEAD")
			w.settle1(w.a)
			// What the hub has from the cut on goes, and comes again when Linux has the rest.
			const entry = "shop/.git/worktrees/x"
			var gone, again []contract.Change
			for _, p := range w.c.remotePaths(entry) {
				if at := w.c.mustEntry(p); at.Kind == contract.EntryFile && p >= entry+"/"+second {
					gone = append(gone, contract.Change{Op: contract.OpDelete, Path: p, Base: contract.BaseVersion(at.Version)})
					again = append(again, w.c.fileChange(p, w.c.remoteContent(p), contract.BaseAbsent()))
				}
			}
			w.c.commitAs("dev_mac", "Mac", gone...)
			w.b.start()
			w.b.apply()
			if second <= "gitdir" && w.b.exists(entry) {
				t.Errorf("Linux has a half: %q", w.b.names(entry))
			}
			w.c.commitAs("dev_mac", "Mac", again...)
			w.b.apply()
			w.b.flush()
			w.b.apply()
			if !other {
				w.is(w.b, "x", atWork, "status", "--short")
				if got, want := w.b.names(entry), w.a.names(entry); !slices.Equal(got, want) {
					t.Errorf("Linux has %q, want %q", got, want)
				}
			} else if w.b.exists(entry) {
				t.Errorf("Linux has %q", w.b.names(entry))
			}
		})
	}
}

// Forty worktrees come to a new computer: it asks where each is once, not for every file that git keeps about it.
func TestTreeManyComeAtOnce(t *testing.T) {
	const many = 40
	w := newTrees(t, contract.DeviceLaptop)
	for i := range many {
		w.must(w.a, "shop", "worktree", "add", "-q", "-b", fmt.Sprint("task", i), w.a.abs(fmt.Sprint("tasks/", i)))
		if i%10 == 9 {
			w.settle() // each time within its minute, on a slow machine too
		}
	}
	var asked atomic.Int64
	d := w.c.device("New", contract.DeviceLaptop, withBatch(), withBefore(func(d *device) {
		d.onLook = func() {
			d.hook(func(st *testStorage) { st.onAsk = func() error { asked.Add(1); return nil } })
		}
	}))
	d.flush()
	if n := asked.Load(); n > 5*many {
		t.Errorf("a new computer asked the hub %d times for %d worktrees", n, many)
	}
	if n := len(d.names("tasks")); n != many {
		t.Errorf("a new computer has the files of %d worktrees of %d", n, many)
	}
}

// git's newer format keeps refs in tables, and a table for each worktree in its entry. Nothing here can read one, so all of it syncs
// as every other file does.
func TestTreeInTables(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	if out, err := w.try(w.a, "shop", "refs", "migrate", "--ref-format=reftable"); err != nil {
		t.Skipf("this git has no such format: %s", out)
	}
	w.settle()
	dir := filepath.Join(w.outs[w.b], "one")
	id := w.task(w.b, dir, "-b", "task1")
	w.settle()
	w.is(w.b, dir, id, "rev-parse", "HEAD")
	w.is(w.b, dir, atWork, "status", "--short")
	if got, want := w.a.names("shop/.git/worktrees/one"), w.b.names("shop/.git/worktrees/one"); !slices.Equal(got, want) {
		t.Errorf("the Mac has %q of the worktree, want %q", got, want)
	}
	if got := w.a.names("shop/.git/refs"); slices.Contains(got, "lunafold") {
		t.Errorf("beside the tables there is a folder of refs: %q", got)
	}
}

func (w *trees) settle1(d *device) {
	(&repo{t: w.t, c: w.c, devs: []*device{d}}).settle()
}

// A server makes one outside: the owner is not asked for files that lead nowhere.
func TestTreeOfAServer(t *testing.T) {
	w := newTrees(t, contract.DeviceMachine)
	id := w.task(w.b, filepath.Join(w.outs[w.b], "task1"), "-b", "task1")
	w.settle()
	if got := w.a.toReview(); len(got) > 0 {
		t.Errorf("the owner is asked for %q", got)
	}
	w.is(w.a, "shop", id, "rev-parse", "task1")
}

// A commit in the very moment: the branch names another one than was read, and the change is looked at again.
func TestTreeCommitsMeanwhile(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	dir := filepath.Join(w.outs[w.a], "one")
	was := w.task(w.a, dir, "-b", "task1")
	id := w.next(w.a, dir, "two.txt", "staged.txt")
	w.a.onEngine(func(_ context.Context, e *engine) error {
		if err := e.ownBranch("shop/.git/worktrees/one", "refs/heads/task1", was, was); err != errLocalChanged {
			t.Errorf("a branch at the commit before: %v, want %v", err, errLocalChanged)
		}
		return nil
	})
	w.is(w.a, dir, "task1", "branch", "--show-current")
	w.is(w.a, dir, id, "rev-parse", "HEAD")
	w.is(w.a, "shop", "", "branch", "--list", "*-from-*")
}

// git is at work in the worktree: its branch waits like one whose write failed, and moves when git is done. A lock that
// stays holds nothing else back.
func TestTreeLocked(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	dir := filepath.Join(w.outs[w.a], "one")
	id := w.task(w.a, dir, "-b", "task1")
	w.settle()
	lock := w.a.abs("shop/.git/worktrees/one/index.lock")
	treePut(t, lock, "")
	w.b.gitIn("shop", "switch", "-q", "task1")
	theirs := w.b.commitIn("shop", "theirs")
	w.b.gitIn("shop", "switch", "-q", "main")
	w.b.flush()
	w.a.apply()
	w.is(w.a, dir, "task1", "branch", "--show-current")
	w.is(w.a, dir, id, "rev-parse", "HEAD")
	w.a.onEngine(func(_ context.Context, e *engine) error {
		if it := e.deferred["shop/.git/refs/heads/task1"]; it.tries != 1 {
			t.Errorf("the branch waits after %d failed tries, want 1", it.tries)
		}
		return nil
	})
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	w.a.rescan()
	w.settle()
	w.is(w.a, dir, from("task1", "Mac", id), "branch", "--show-current")
	w.is(w.a, "shop", theirs, "rev-parse", "task1")
	w.is(w.a, dir, atWork, "status", "--short")
	w.whole(id, theirs)
}

// A merge that is open in the worktree goes on, on the new branch.
func TestTreeOpenMerge(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	dir := filepath.Join(w.outs[w.a], "one")
	w.must(w.a, "shop", "worktree", "add", "-q", "-b", "task1", dir)
	treePut(t, filepath.Join(dir, "main.go"), "package main // task1\n")
	w.must(w.a, dir, "commit", "-q", "-a", "-m", "task1")
	mine := w.must(w.a, dir, "rev-parse", "HEAD")
	w.a.write("shop/main.go", "package main // main\n")
	main := w.a.commitIn("shop", "main")
	w.settle()
	if _, err := w.try(w.a, dir, "merge", "main"); err == nil {
		t.Fatal("the merge has no conflict")
	}
	w.b.gitIn("shop", "switch", "-q", "task1")
	theirs := w.b.commitIn("shop", "theirs")
	w.settle()
	treePut(t, filepath.Join(dir, "main.go"), "package main // both\n")
	w.must(w.a, dir, "commit", "-q", "-a", "-m", "merged")
	w.is(w.a, dir, mine+" "+main, "log", "-1", "--format=%P")
	w.is(w.a, dir, from("task1", "Mac", mine), "branch", "--show-current")
	id := w.must(w.a, dir, "rev-parse", "HEAD")
	w.settle()
	w.named(map[string]string{id: "the merge", theirs: "Linux"})
}

// A worktree outside is in the middle of a rebase of its branch while the other computer commits on it.
func TestTreeRebase(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"--abort", "--continue"} {
		t.Run(end, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir := filepath.Join(w.outs[w.a], "task1")
			w.must(w.a, "shop", "worktree", "add", "-q", "-b", "task1", dir)
			treePut(t, filepath.Join(dir, "main.go"), "package main // task1\n")
			w.must(w.a, dir, "commit", "-q", "-a", "-m", "task1")
			w.a.write("shop/main.go", "package main // main\n")
			w.a.commitIn("shop", "main")
			w.settle()
			if _, err := w.try(w.a, dir, "rebase", "main"); err == nil {
				t.Fatal("the rebase has no conflict")
			}
			theirs := filepath.Join(w.outs[w.b], "task1")
			w.must(w.b, "shop", "worktree", "add", "-q", theirs, "task1")
			id := w.next(w.b, theirs, "from-linux.txt")
			w.settle()
			treePut(t, filepath.Join(dir, "main.go"), "package main // both\n")
			w.must(w.a, dir, "add", "main.go")
			w.must(w.a, dir, "rebase", end)
			w.settle()
			w.is(w.a, dir, "", "status", "--short")
			mine := w.next(w.a, dir, "next.txt")
			w.settle()
			w.named(map[string]string{id: "Linux", mine: "Mac"})
			w.is(w.b, theirs, "", "status", "--short")
		})
	}
}

// Paseo's way: it makes a branch from a base, and on the other computer it prunes, removes what it does not find, and git
// cleans up by itself.
func TestTreePaseo(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	dir := filepath.Join(w.outs[w.a], "shop/task1")
	w.must(w.a, "shop", "worktree", "add", dir, "-b", "task1", "--no-track", "main")
	w.work(w.a, dir)
	w.a.setMtime("shop/.git/worktrees/task1/index", daysAgo(100))
	w.settle()
	w.must(w.b, "shop", "worktree", "prune")
	if out, err := w.try(w.b, "shop", "worktree", "remove", dir); err == nil {
		t.Errorf("Linux removes the worktree of the Mac: %s", out)
	}
	w.must(w.b, "shop", "gc", "-q", "--prune=now")
	w.must(w.b, "shop", "-c", "gc.auto=1", "maintenance", "run", "--auto", "--quiet")
	w.settle()
	w.is(w.a, dir, atWork, "status", "--short")
	id := w.next(w.a, dir, "two.txt", "staged.txt")
	w.settle()
	w.whole(id)
}

// The Codex app's way: no branch, a setting of its own in the entry, and always the name of the repository, on both.
func TestTreeCodexApp(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	w.must(w.a, "shop", "config", "extensions.worktreeConfig", "true")
	w.settle()
	ids := map[*device]string{}
	for _, d := range w.devs {
		dir := filepath.Join(w.outs[d], "ab12", "shop")
		w.must(d, "shop", "worktree", "add", "-q", "--detach", "--no-checkout", dir, "main")
		w.must(d, dir, "config", "--worktree", "core.worktree", dir)
		w.must(d, dir, "reset", "-q", "--hard")
		w.work(d, dir)
	}
	w.settle()
	w.nothing()
	for _, d := range w.devs {
		dir := filepath.Join(w.outs[d], "ab12", "shop")
		w.is(d, dir, atWork, "status", "--short")
		ids[d] = w.next(d, dir, "two-"+d.name+".txt", "staged.txt")
	}
	w.settle()
	for _, d := range w.devs {
		w.must(d, "shop", "worktree", "prune")
		w.must(d, "shop", "gc", "-q", "--prune=now")
	}
	w.settle()
	w.named(map[string]string{ids[w.a]: "Mac", ids[w.b]: "Linux"})
	for _, d := range w.devs {
		w.is(d, filepath.Join(w.outs[d], "ab12", "shop"), ids[d], "rev-parse", "HEAD")
	}
}

// T3 Code's way: it locks a worktree while it makes it, and on the other computer it removes the one that holds the branch
// that it wants, when its folder is missing.
func TestTreeT3Code(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	w.must(w.a, "shop", "branch", "--no-track", "t3/task1", "main")
	dir := filepath.Join(w.outs[w.a], "shop", "t3-task1")
	w.must(w.a, "shop", "worktree", "add", "-q", "--lock", "--reason", "t3-create-1", "--", dir, "t3/task1")
	w.settle()
	w.must(w.a, "shop", "worktree", "unlock", dir)
	id := w.work(w.a, dir)
	w.settle()
	for line := range strings.Lines(w.must(w.b, "shop", "worktree", "list", "--porcelain")) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "worktree "); ok && !strings.HasSuffix(path, "/shop") {
			w.must(w.b, "shop", "worktree", "remove", "--", path)
		}
	}
	theirs := filepath.Join(w.outs[w.b], "shop", "t3-task1")
	w.must(w.b, "shop", "worktree", "add", "-q", "--", theirs, "t3/task1")
	made := map[string]string{id: "Mac"}
	made[w.next(w.b, theirs, "theirs.txt")] = "Linux"
	w.settle()
	w.is(w.a, dir, atWork, "status", "--short")
	w.is(w.a, dir, "t3/"+from("task1", "Mac", id), "branch", "--show-current")
	made[w.next(w.a, dir, "mine.txt", "staged.txt")] = "Mac"
	w.settle()
	w.is(w.b, theirs, "", "status", "--short")
	w.named(made)
}

// Work in a worktree outside costs nothing but its refs, their logs and its objects, and one that comes and goes costs nothing.
func TestTreeTraffic(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	dir := filepath.Join(w.outs[w.a], "task1")
	w.task(w.a, dir, "-b", "task1")
	w.settle()
	sent := func(what string, do func(i int)) (paths []string) {
		before := len(w.a.st.requests())
		for i := range 20 {
			do(i)
			w.a.flush()
		}
		for _, r := range w.a.st.requests()[before:] {
			for _, c := range r.Changes {
				paths = append(paths, c.Path)
			}
		}
		slices.Sort(paths)
		return slices.Compact(paths)
	}
	if got := sent("index", func(i int) {
		w.a.setMtime("shop/main.go", time.Now()) // so that git reads files again
		w.must(w.a, dir, "update-index", "--force-remove", "staged.txt")
		if i%2 == 1 {
			w.must(w.a, dir, "add", "staged.txt")
		}
	}); len(got) > 0 {
		t.Errorf("20 changes of the index send %q", got)
	}
	if got := sent("commits", func(i int) { w.must(w.a, dir, "commit", "-q", "--allow-empty", "-m", fmt.Sprint(i)) }); !slices.ContainsFunc(got, func(p string) bool {
		return p == "shop/.git/refs/heads/task1"
	}) || slices.ContainsFunc(got, func(p string) bool {
		return !strings.HasPrefix(p, "shop/.git/objects") && p != "shop/.git/refs/heads/task1" && p != "shop/.git/logs/refs/heads/task1"
	}) {
		t.Errorf("20 commits send %q", got)
	}
	w.must(w.a, "shop", "branch", "short")
	w.a.flush()
	other := filepath.Join(w.outs[w.a], "short")
	if got := sent("comes and goes", func(int) {
		w.must(w.a, "shop", "worktree", "add", "-q", other, "short")
		w.a.flush()
		w.must(w.a, "shop", "worktree", "remove", other)
	}); len(got) > 0 {
		t.Errorf("a worktree that comes and goes sends %q", got)
	}
}

// Both work on one branch, each in a worktree outside, and go back to it when they can. Each commit holds its own file alone,
// and none is lost.
func TestTreeBothOnOneBranch(t *testing.T) {
	t.Parallel()
	for seed := firstSeed(); seed < firstSeed()+4; seed++ {
		t.Run(fmt.Sprintf("in steps, %d", seed), func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			w.must(w.a, "shop", "branch", "task1")
			w.settle()
			dirs, made := map[*device]string{}, map[string]string{}
			for _, d := range w.devs {
				dirs[d] = filepath.Join(w.outs[d], "task1")
				w.must(d, "shop", "worktree", "add", "-q", dirs[d], "task1")
			}
			rnd := rand.New(rand.NewPCG(seed, 7))
			for i := range 40 {
				d := w.devs[rnd.IntN(2)]
				switch rnd.IntN(6) {
				case 0, 1, 2:
					name := fmt.Sprintf("%s-%d.txt", d.name, i)
					made[w.next(d, dirs[d], name)] = name
				case 3:
					_, _ = w.try(d, dirs[d], "switch", "-q", "task1") // the main folder may be on it
				case 4:
					d.flush()
				case 5:
					d.apply()
				}
			}
			w.settle()
			w.named(made)
		})
	}
	// While both engines run and move the branch, git commits in both worktrees. In each round both start on a new branch.
	t.Run("at the same time", func(t *testing.T) {
		w := newTrees(t, contract.DeviceLaptop)
		w.open = true // nothing here looks for the other one's folders
		made := map[string]string{}
		for round := range 5 {
			branch := fmt.Sprintf("t%d", round)
			w.must(w.a, "shop", "branch", branch, "main")
			w.settle()
			for _, d := range w.devs {
				dir := filepath.Join(w.outs[d], "one")
				if round == 0 {
					w.must(d, "shop", "worktree", "add", "-q", dir, branch)
				} else {
					w.must(d, dir, "switch", "-q", branch)
				}
			}
			maps.Copy(made, w.storm(6, func(d *device, i int) string { return fmt.Sprintf("%s-%d-%d.txt", d.name, round, i) }, nil))
			w.settle()
		}
		if n := len(w.undone(made)); n > 0 {
			t.Errorf("%d of %d commits undo the other computer's: %q", n, len(made), w.undone(made))
		}
		w.named(made)
	})
}

// git goes to a branch in the very moment in which the branch moves: it reads the branch, puts the files there, and writes HEAD
// at last. No commit is lost then either. How many undo the other computer's work is counted (lookOnceMore).
func TestTreeSwitchInThatMoment(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	w.open = true
	w.must(w.a, "shop", "branch", "task1")
	w.settle()
	for _, d := range w.devs {
		w.must(d, "shop", "worktree", "add", "-q", filepath.Join(w.outs[d], "one"), "task1")
	}
	made := w.storm(30, func(d *device, i int) string { return fmt.Sprintf("%s-%d.txt", d.name, i) }, func(d *device, _ int) {
		_, _ = w.try(d, filepath.Join(w.outs[d], "one"), "switch", "-q", "task1")
	})
	w.settle()
	w.named(made)
	undone := w.undone(made)
	t.Logf("%d commits, %d of them undo files of the other computer: %q", len(made), len(undone), undone)
}

// The same moment by hand: the branch moves when git has put its files in place and has not written HEAD yet. The worktree then
// gets a branch at the commit that its files are of.
func TestTreeSwitchedMeanwhile(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	dir := filepath.Join(w.outs[w.a], "one")
	w.must(w.a, "shop", "branch", "task1")
	w.must(w.a, "shop", "worktree", "add", "-q", "-b", "before", dir)
	w.settle()
	w.b.gitIn("shop", "switch", "-q", "task1")
	theirs := w.b.commitIn("shop", "theirs")
	w.b.gitIn("shop", "switch", "-q", "main")
	w.b.flush()
	w.must(w.a, dir, "switch", "-q", "task1")
	head := w.a.abs("shop/.git/worktrees/one/HEAD")
	treePut(t, head, "ref: refs/heads/before\n")
	w.a.apply()
	w.is(w.a, "shop", theirs, "rev-parse", "task1")
	treePut(t, head, "ref: refs/heads/task1\n")
	w.settle()
	w.is(w.a, dir, from("task1", "Mac", w.base), "branch", "--show-current")
	w.is(w.a, dir, "", "status", "--short")
	w.goesOn(w.a, "one", "task1", from("task1", "Mac", w.base))
	w.next(w.a, dir, "mine.txt")
}

// storm commits n files in the worktree "one" of each computer while the engines run. It gives the commits and their files.
func (w *trees) storm(n int, name func(d *device, i int) string, then func(d *device, i int)) map[string]string {
	var mu gosync.Mutex
	var wg gosync.WaitGroup
	made := map[string]string{}
	for _, d := range w.devs {
		dir := filepath.Join(w.outs[d], "one")
		wg.Go(func() {
			for i := range n {
				f := name(d, i)
				if err := os.WriteFile(filepath.Join(dir, f), []byte(f+"\n"), 0o644); err != nil {
					w.t.Error(err)
				}
				if out, err := w.try(d, dir, "add", f); err != nil {
					w.t.Errorf("%s: git add: %s", d.name, out)
				}
				if out, err := w.try(d, dir, "commit", "-q", "-m", f); err != nil {
					// A branch can be here a moment before the last file of its commit, when the other computer looked while git wrote.
					if !strings.Contains(out, ".lock") && !strings.Contains(out, "cannot lock ref") && !strings.Contains(out, "invalid object") {
						w.t.Errorf("%s: git commit: %s", d.name, out)
					}
					continue // git says so, and the file is still staged: the next commit takes it along
				}
				id, err := w.try(d, dir, "rev-parse", "HEAD")
				if err != nil {
					w.t.Error(id)
				}
				mu.Lock()
				made[id] = f
				mu.Unlock()
				if then != nil {
					then(d, i)
				}
			}
		})
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for {
		select {
		case <-done:
			return made
		default:
			for _, d := range w.devs {
				d.flush()
				d.apply()
			}
		}
	}
}

// undone are the commits that hold a file of the other computer, or take one away.
func (w *trees) undone(made map[string]string) (out []string) {
	w.t.Helper()
	for id, f := range made {
		who, _, _ := strings.Cut(f, "-")
		for line := range strings.Lines(w.must(w.a, "shop", "show", "--name-status", "--format=", id)) {
			if kind, name, _ := strings.Cut(strings.TrimSpace(line), "\t"); kind != "A" || !strings.HasPrefix(name, who+"-") {
				// A commit without a parent was made while its branch was not there.
				parents := strings.TrimSpace(w.must(w.a, "shop", "log", "-1", "--format=%p", id))
				out = append(out, fmt.Sprintf("%s after %q: %s", f, parents, strings.TrimSpace(line)))
			}
		}
	}
	return out
}
