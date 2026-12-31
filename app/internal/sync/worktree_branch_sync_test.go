package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// The branch and the commits of a worktree of another tool (worktree_branch.go, state.md §12.3), on the harness of
// worktree_sync_test.go: whoever moves, deletes or opens the branch, no commit is lost and nobody's work is undone.

// watched has other look right after each commit of d, as it does when the hub tells it at once.
func (w *trees) watched(d, other *device) (done func()) {
	set := func(fn func(contract.CommitRequest, contract.CommitResult)) {
		d.st.mu.Lock()
		d.st.onCommitted = fn
		d.st.mu.Unlock()
	}
	set(func(contract.CommitRequest, contract.CommitResult) { other.apply(); other.flush() })
	return func() { set(nil) }
}

// stands is where each checkout of shop stands on d, and its branches.
func (w *trees) stands(d *device) string {
	w.t.Helper()
	out := []string{w.must(d, "shop", "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads")}
	heads := []string{"HEAD"}
	trees, _ := os.ReadDir(d.abs("shop/.git/worktrees"))
	for _, e := range trees {
		heads = append(heads, "worktrees/"+e.Name()+"/HEAD")
	}
	for _, h := range heads {
		text, _ := d.read("shop/.git/" + h)
		out = append(out, h+" "+strings.TrimSpace(text))
	}
	return strings.Join(out, "\n")
}

// An agent works in a worktree inside the folder. The other computer or server has it at the same path and is only switched on:
// it looks between any two commits of a round, and nothing leaves its branch on either side, also without git's logs.
func TestTreeIdleSamePath(t *testing.T) {
	t.Parallel()
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, logs := range []string{"true", "false"} {
			t.Run(fmt.Sprintf("%s, logs %s", kind, logs), func(t *testing.T) {
				w := newTrees(t, kind)
				w.relative()
				w.must(w.a, "shop", "config", "core.logAllRefUpdates", logs)
				in := "shop/.claude/worktrees/one"
				w.must(w.a, "shop", "worktree", "add", "-q", "-b", "worktree-one", w.a.abs(in))
				w.settle()
				for _, step := range []struct {
					what string
					git  [][]string // the folder, then the words
				}{
					{"commits", [][]string{{in, "add", "-A"}, {in, "commit", "-q", "-m", "one"}}},
					{"commits again", [][]string{{in, "add", "-A"}, {in, "commit", "-q", "-m", "two"}}},
					{"amends", [][]string{{in, "commit", "-q", "--amend", "-m", "two, better"}}},
					{"sets it back", [][]string{{in, "reset", "-q", "--hard", "HEAD~1"}}},
					{"renames the branch", [][]string{{"shop", "branch", "-m", "worktree-one", "better"}}},
					{"leaves the branch and deletes it", [][]string{{in, "switch", "-q", "--detach"}, {"shop", "branch", "-q", "-D", "better"}}},
					{"commits without a branch", [][]string{{in, "add", "-A"}, {in, "commit", "-q", "-m", "three"}}},
					{"goes on a new branch", [][]string{{in, "switch", "-q", "-c", "side"}, {in, "add", "-A"}, {in, "commit", "-q", "-m", "four"}}},
					{"merges, and makes it again on the branch", [][]string{{"shop", "merge", "-q", "side"},
						{"shop", "worktree", "remove", "--force", w.a.abs(in)}, {"shop", "worktree", "add", "-q", w.a.abs(in), "side"}}},
					{"removes it all", [][]string{{"shop", "worktree", "remove", "--force", w.a.abs(in)}, {"shop", "branch", "-q", "-D", "side"}}},
				} {
					if strings.Contains(step.what, "commits") || strings.Contains(step.what, "new branch") {
						w.a.write(in+"/"+step.what+".txt", step.what+"\n")
					}
					for _, g := range step.git {
						w.must(w.a, g[0], g[1:]...)
					}
					want := w.stands(w.a)
					done := w.watched(w.a, w.b)
					w.a.flush()
					done()
					w.settle()
					for _, d := range w.devs {
						if got := w.stands(d); got != want {
							t.Fatalf("the agent %s: %s has\n%s\nwant\n%s", step.what, d.name, got, want)
						}
						if d.exists(in + "/.git") {
							w.is(d, in, "", "--no-optional-locks", "status", "--short") // which writes no index
						}
						w.goesOn(d, "", "", "")
					}
				}
				w.whole()
			})
		}
	}
}

// Somebody sets the branch back, on a computer that has the worktree's files and not the worktree. That is no work in the
// worktree: it goes on at its own commit, and does not bring back what the other one took out.
func TestTreeSetBack(t *testing.T) {
	t.Parallel()
	for _, does := range [][]string{
		{"switch -q x", "reset -q --hard HEAD~1"},
		{"branch -q -f x main"},
		{"branch -q -D x", "branch -q x main"},
	} {
		t.Run(strings.Join(does, ", "), func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			in := "shop/.claude/worktrees/x"
			id := w.task(w.a, w.a.abs(in), "-b", "x")
			w.settle()
			for _, g := range does {
				w.must(w.b, "shop", strings.Fields(g)...)
			}
			w.settle()
			w.is(w.a, in, from("x", "Mac", id), "branch", "--show-current")
			w.is(w.a, in, atWork, "status", "--short")
			w.goesOn(w.a, "x", "x", from("x", "Mac", id))
			next := w.next(w.a, w.a.abs(in), "next.txt", "staged.txt")
			w.settle()
			for _, d := range w.devs {
				w.is(d, "shop", w.base, "rev-parse", "x")
			}
			w.named(map[string]string{id: "the first", next: "the next"})
		})
	}
}

// After a clone or git gc a branch stands in packed-refs alone, and only that file says that somebody deleted or renamed it. The
// worktree on it goes on at its commit all the same. In a repository that was cloned again it keeps its branch (D-1175).
func TestTreePackedBranch(t *testing.T) {
	t.Parallel()
	for _, does := range []string{"branch -q -D task1", "branch -m task1 other", "cloned again"} {
		t.Run(does, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			w.a.mkdir("old")
			w.a.gitIn("old", "init", "-q", "-b", "main")
			w.a.commitIn("old", "base")
			w.a.gitIn("old", "switch", "-q", "-c", "task1")
			id := w.a.commitIn("old", "one")
			w.a.gitIn("old", "switch", "-q", "main")
			w.a.gitIn("old", "gc", "-q")
			w.settle()
			const file = "old/.git/refs/heads/task1" // a version from before D-1175 gave it none
			w.a.remove(file)                         // as git had, when it packed the branch: that version took this for a delete
			w.c.commitAs("dev_mac", "Mac", contract.Change{Op: contract.OpDelete, Path: file, Base: contract.BaseVersion(w.c.mustEntry(file).Version)})
			w.settle()
			w.c.noEntry(file)
			dir := filepath.Join(w.outs[w.b], "one")
			w.must(w.b, "old", "worktree", "add", "-q", dir, "task1")
			treePut(t, filepath.Join(dir, "open.txt"), "open\n")
			w.settle()
			if does == "cloned again" {
				p := "old/.git/packed-refs"
				w.c.commitAs("dev_mac", "Mac", w.c.fileChange(p, "# pack-refs with: peeled fully-peeled sorted \n"+w.a.gitIn("old", "rev-parse", "main")+" refs/heads/main\n",
					contract.BaseVersion(w.c.mustEntry(p).Version)))
				w.c.commitAs("dev_mac", "Mac", contract.Change{Op: contract.OpMkdir, Path: "old/.git", Base: contract.BaseVersion(w.c.mustEntry("old/.git").Version)})
				w.settle()
				for _, d := range []*device{w.a, w.b} {
					if refs := w.must(d, "old", "for-each-ref", "--format=%(refname)"); refs != "refs/heads/main\nrefs/heads/task1" {
						t.Errorf("%s has the refs\n%s", d.name, refs)
					}
				}
				w.is(w.b, dir, id, "rev-parse", "HEAD")
				return
			}
			w.must(w.a, "old", strings.Fields(does)...)
			w.settle()
			w.is(w.b, dir, from("task1", "Linux", id), "branch", "--show-current")
			w.is(w.b, dir, "?? open.txt", "status", "--short")
			treePut(t, filepath.Join(dir, "two.txt"), "two\n")
			w.must(w.b, dir, "add", "two.txt")
			w.must(w.b, dir, "commit", "-q", "-m", "two")
			w.is(w.b, dir, id, "log", "-1", "--format=%P")
			two := w.must(w.b, dir, "rev-parse", "HEAD")
			w.settle()
			w.is(w.a, "old", two, "rev-parse", from("task1", "Linux", id))
		})
	}
}

// An agent commits in a worktree without a branch in the very moment of a look, which has read the objects by then. The round does
// not name a commit that it does not send: git on the other computer would have the rest later, and no name for it.
func TestTreeRefAfterItsCommit(t *testing.T) {
	t.Parallel()
	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprintf("packed at once %v", packed), func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir := filepath.Join(w.outs[w.b], "one")
			w.must(w.b, "shop", "worktree", "add", "-q", "--detach", dir)
			one := w.next(w.b, dir, "one.txt")
			w.settle()
			ref, two := "shop/.git/refs/lunafold/worktrees/dev_linux/one", ""
			w.b.onEngine(func(_ context.Context, e *engine) error {
				out, err := e.look(true, nil)
				if err != nil {
					return err
				}
				two = w.next(w.b, dir, "two.txt")
				if packed {
					w.must(w.b, "shop", "gc", "-q")
				}
				for _, c := range e.diff(out) {
					if strings.Contains(c.path, "/"+treeRefs) {
						t.Errorf("the round has %s %s, and not the commit", c.op, c.path)
					}
				}
				return nil
			})
			if got := strings.TrimSpace(w.c.remoteContent(ref)); got != one {
				t.Errorf("the hub has %s before the next look, want %s", got, one)
			}
			w.settle()
			if got := strings.TrimSpace(w.c.remoteContent(ref)); got != two {
				t.Errorf("the hub has %s after it, want %s", got, two)
			}
			w.must(w.a, "shop", "gc", "-q", "--prune=now")
			w.settle()
			w.whole(one, two)
		})
	}
}

// Two people at once in the worktree that both have at the same path. One of them moved the branch, so it moves everywhere and
// his index with it, whoever the git authority is; and when both did, each commit has a name. The branch, the index and the HEAD
// of a worktree go up in one commit.
func TestTreeBothInOneWorktree(t *testing.T) {
	t.Parallel()
	for first, order := range map[string][2]int{"the Mac": {0, 1}, "Linux": {1, 0}} {
		for _, authority := range []string{"dev_mac", "dev_linux"} {
			for _, does := range []string{"commits", "switches", "commits, and so does the other"} {
				t.Run("the Mac "+does+", "+first+" first, authority "+authority, func(t *testing.T) {
					w := newTrees(t, contract.DeviceLaptop)
					w.relative()
					in := "shop/trees/one"
					w.must(w.a, "shop", "worktree", "add", "-q", "-b", "task1", w.a.abs(in))
					w.a.write(in+"/own.txt", "own\n")
					w.must(w.a, in, "add", "-A")
					w.must(w.a, in, "commit", "-q", "-m", "own")
					w.settle()
					w.c.mu.Lock()
					w.c.gitAuth = authority
					w.c.mu.Unlock()
					w.b.write(in+"/linux.txt", "staged\n")
					w.must(w.b, in, "add", "linux.txt")
					if does == "switches" {
						w.must(w.a, in, "switch", "-q", "-c", "other")
					}
					w.a.write(in+"/mac.txt", "mac\n")
					w.must(w.a, in, "add", "mac.txt")
					w.must(w.a, in, "commit", "-q", "-m", "mac")
					made := map[string]string{w.must(w.a, in, "rev-parse", "HEAD"): "the Mac"}
					if strings.HasSuffix(does, "other") {
						w.must(w.b, in, "commit", "-q", "-m", "linux")
						made[w.must(w.b, in, "rev-parse", "HEAD")] = "Linux"
					}
					for _, i := range order {
						w.devs[i].flush()
					}
					w.settle()
					head := w.must(w.a, in, "rev-parse", "HEAD")
					for _, d := range w.devs {
						w.is(d, in, head, "rev-parse", "HEAD")
						left := "?? linux.txt"
						if made[head] == "Linux" {
							left = "?? mac.txt"
						}
						w.is(d, in, left, "status", "--short")
					}
					w.named(made)
				})
			}
		}
	}
}

// Somebody on the Mac opens the branch of an agent in the project folder, looks or commits, while the agent goes on in its
// worktree outside on Linux. Whoever comes first at the hub, and whoever is the git authority: the agent's commit is on the new
// branch of its worktree, the project folder says nothing that nobody did, and nobody's next commit undoes the other one's.
func TestTreeOpenedElsewhere(t *testing.T) {
	t.Parallel()
	for _, authority := range []string{"dev_mac", "dev_linux"} {
		for _, person := range []string{"looks", "commits"} {
			for _, when := range []string{"while Linux is away", "and has not sent it", "as the agent's commit goes up", "before Linux knows"} {
				t.Run("the Mac "+person+" "+when+", authority "+authority, func(t *testing.T) {
					w := newTrees(t, contract.DeviceLaptop)
					w.c.mu.Lock()
					w.c.gitAuth = authority
					w.c.mu.Unlock()
					dir := filepath.Join(w.outs[w.b], "one")
					w.must(w.b, "shop", "worktree", "add", "-q", "-b", "task1", dir)
					made := map[string]string{w.next(w.b, dir, "one.txt"): "one"}
					w.settle()
					if when == "while Linux is away" {
						w.b.stop()
					}
					two := w.next(w.b, dir, "two.txt")
					made[two] = "two"
					w.must(w.a, "shop", "switch", "-q", "task1")
					if person == "commits" {
						made[w.next(w.a, w.a.abs("shop"), "mine.txt")] = "mine"
					}
					on := w.must(w.a, "shop", "rev-parse", "HEAD")
					// other sends all that it has right before d's first commit that has p in it.
					crosses := func(d, other *device, p string) {
						done := false
						d.onCommit(func(req contract.CommitRequest) error {
							if !done && slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return strings.HasPrefix(c.Path, p) }) {
								done = true
								other.flush()
							}
							return nil
						})
						d.flush()
						if d.onCommit(nil); !done {
							t.Fatalf("%s sent nothing at %s", d.name, p)
						}
					}
					switch when {
					case "while Linux is away":
						w.a.flush()
						w.b.start()
					case "and has not sent it":
						w.b.flush()
					case "as the agent's commit goes up":
						crosses(w.a, w.b, "shop/.git/HEAD")
					case "before Linux knows":
						crosses(w.b, w.a, "shop/.git/objects/")
					}
					w.settle()
					w.is(w.a, "shop", on, "rev-parse", "HEAD")
					w.is(w.b, dir, two, "rev-parse", "HEAD")
					w.is(w.b, dir, "", "status", "--short")
					branches := "main\ntask1\n" + from("task1", "Linux", two)
					if person == "commits" && when == "as the agent's commit goes up" && authority == "dev_linux" {
						branches += "\n" + from("task1", "Mac", on) // two commits on one branch, and Linux could not know which one stays
					}
					for _, d := range w.devs {
						w.is(d, "shop", "task1", "branch", "--show-current")
						w.is(d, "shop", "", "status", "--short")
						w.is(d, "shop", branches, "for-each-ref", "--format=%(refname:short)", "refs/heads")
					}
					made[w.next(w.a, w.a.abs("shop"), "mac-later.txt")] = "the Mac's next"
					made[w.next(w.b, dir, "linux-later.txt")] = "the agent's next"
					w.settle()
					w.named(made)
				})
			}
		}
	}
}

// The agent rebases its branch while somebody opens it elsewhere. git brings the worktree back to the branch at the end, on which
// the folder of the project stands by now: the worktree goes on, on a branch of its own.
func TestTreeOpenedInARebase(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"--continue", "--abort"} {
		t.Run(end, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir := filepath.Join(w.outs[w.b], "one")
			w.must(w.b, "shop", "worktree", "add", "-q", "-b", "task1", dir)
			one := w.next(w.b, dir, "one.txt")
			w.next(w.a, w.a.abs("shop"), "main.txt")
			w.settle()
			if out, err := w.try(w.b, dir, "rebase", "-q", "--exec", "false", "main"); err == nil {
				t.Fatalf("the rebase does not stop\n%s", out)
			}
			w.must(w.a, "shop", "switch", "-q", "task1")
			w.settle()
			w.must(w.b, dir, "rebase", end)
			made := map[string]string{one: "one", w.must(w.b, dir, "rev-parse", "HEAD"): "one, after the rebase"}
			w.settle()
			for i := range 2 {
				w.is(w.b, dir, "", "status", "--short")
				for _, d := range w.devs {
					w.is(d, "shop", one, "rev-parse", "HEAD")
					w.is(d, "shop", "", "status", "--short")
				}
				made[w.next(w.b, dir, fmt.Sprintf("linux-%d.txt", i))] = "the agent's next"
				w.settle()
			}
			made[w.next(w.a, w.a.abs("shop"), "mac.txt")] = "the Mac's next"
			w.settle()
			w.named(made)
		})
	}
}

// Somebody opens a branch on the Mac while it is deleted on Linux. It stays: a HEAD whose branch is gone names no commit, and the
// next one there would have no parent. packed: the branch has no file of its own.
func TestTreeOpenedAndDeleted(t *testing.T) {
	t.Parallel()
	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprintf("packed %v", packed), func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			w.a.mkdir("old")
			w.a.gitIn("old", "init", "-q", "-b", "main")
			w.a.commitIn("old", "base")
			w.a.gitIn("old", "switch", "-q", "-c", "task1")
			one := w.a.commitIn("old", "one")
			w.a.gitIn("old", "switch", "-q", "main")
			if packed {
				w.a.gitIn("old", "pack-refs", "--all")
			}
			w.settle()
			w.must(w.b, "old", "branch", "-q", "-D", "task1")
			w.must(w.a, "old", "switch", "-q", "task1")
			w.b.flush()
			w.settle()
			for _, d := range w.devs {
				w.is(d, "old", "task1", "branch", "--show-current")
				w.is(d, "old", one, "rev-parse", "HEAD")
				w.is(d, "old", "", "status", "--short")
			}
		})
	}
}

// git is at work in the worktree as somebody opens its branch elsewhere, so the worktree cannot go on a branch of its own yet. The
// agent's commit waits here for that, the next time too, but not for ever: a git that was killed leaves its lock behind.
func TestTreeOpenedUnderALock(t *testing.T) {
	clk := fakes.NewClock(time.Now())
	w := newTrees(t, contract.DeviceLaptop, withClock(clk))
	dir, lock := filepath.Join(w.outs[w.b], "one"), "shop/.git/worktrees/one/index.lock"
	w.must(w.b, "shop", "worktree", "add", "-q", "-b", "task1", dir)
	base := w.next(w.b, dir, "one.txt")
	w.settle()
	hub := func(want string) {
		t.Helper()
		if got := strings.TrimSpace(w.c.remoteContent("shop/.git/refs/heads/task1")); got != want {
			t.Errorf("the hub has task1 at %s, want %s", got, want)
		}
	}
	opens := func(name string) (id string) {
		w.b.stop()
		id = w.next(w.b, dir, name)
		w.b.write(lock, "")
		w.must(w.a, "shop", "switch", "-q", "task1")
		w.a.flush()
		w.b.start()
		for range 2 * applyTriesMax {
			clk.Advance(gitRetry)
			w.b.flush()
		}
		hub(base)
		return id
	}
	for _, name := range []string{"two.txt", "three.txt"} {
		id := opens(name)
		w.b.remove(lock)
		clk.Advance(contract.GitLockMaxWaitMs / 2 * time.Millisecond)
		w.b.flush()
		w.settle()
		hub(base)
		w.is(w.b, dir, from("task1", "Linux", id), "branch", "--show-current")
		for _, d := range w.devs {
			w.is(d, "shop", base, "rev-parse", "HEAD")
			w.is(d, "shop", "", "status", "--short")
		}
		w.must(w.a, "shop", "switch", "-q", "main")
		w.settle()
		w.must(w.b, dir, "switch", "-q", "task1")
		w.settle()
		clk.Advance(contract.GitLockMaxWaitMs * time.Millisecond)
	}
	killed := opens("four.txt")
	clk.Advance(contract.GitLockMaxWaitMs * time.Millisecond)
	w.b.flush()
	hub(killed)
}

// The router does not answer the one question whether somebody opened the branch, and takes the next request. What nobody knows
// waits: the agent's commit would move the branch under the folder of the project, which stands on it by now.
func TestTreeOpenedWithoutAnAnswer(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	dir := filepath.Join(w.outs[w.b], "one")
	w.must(w.b, "shop", "worktree", "add", "-q", "-b", "task1", dir)
	one := w.next(w.b, dir, "one.txt")
	w.settle()
	two := w.next(w.b, dir, "two.txt")
	w.must(w.a, "shop", "switch", "-q", "task1")
	var asked atomic.Int64 // Linux's questions until the Mac had sent its HEAD; -1: the one after them got no answer
	w.b.onCommit(func(contract.CommitRequest) error {
		if asked.Load() == 0 {
			w.a.flush()
			asked.Store(int64(w.b.st.indexCalls()))
		}
		return nil
	})
	w.b.hook(func(st *testStorage) {
		st.onAsk = func() error {
			if n := asked.Load(); n <= 0 || int64(st.indexCalls()) <= n {
				return nil
			}
			asked.Store(-1)
			return routerDown()
		}
	})
	w.b.flush()
	if asked.Load() != -1 {
		t.Fatal("Linux asked nothing")
	}
	w.settle()
	w.is(w.b, dir, from("task1", "Linux", two), "branch", "--show-current")
	for _, d := range w.devs {
		w.is(d, "shop", one, "rev-parse", "HEAD")
		w.is(d, "shop", "", "status", "--short")
	}
	w.named(map[string]string{one: "one", two: "two"})
}

// One person, one computer after the other: the project folder stood on the branch on the Mac, and on Linux it leaves it for a
// worktree. Nobody else has it open, so the branch goes on as ever.
func TestTreeOfTheOpenBranch(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	w.must(w.a, "shop", "switch", "-q", "-c", "task1")
	one := w.next(w.a, w.a.abs("shop"), "one.txt")
	w.settle()
	w.must(w.b, "shop", "switch", "-q", "main")
	dir := filepath.Join(w.outs[w.b], "one")
	w.must(w.b, "shop", "worktree", "add", "-q", dir, "task1")
	two := w.next(w.b, dir, "two.txt")
	w.settle()
	w.is(w.b, dir, "task1", "branch", "--show-current")
	for _, d := range w.devs {
		w.is(d, "shop", "main "+w.base+"\ntask1 "+two, "for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads")
		w.is(d, "shop", "main", "branch", "--show-current")
		w.is(d, "shop", "", "status", "--short")
		w.goesOn(d, "", "", "")
	}
	w.named(map[string]string{one: "one", two: "two"})
}

// git calls a worktree by its folder, "wt." too, and other tools take any name. The commit of a worktree without a branch has a
// ref all the same, by a name that git takes on every computer: `git gc` fails for good where a ref has another one.
func TestTreeRefNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"wt.", "a b", "x..y", "x~1", "a:b", "it.lock", ".one", "cafe\u0301", "aux", "it's_one"} {
		t.Run(name, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			dir := filepath.Join(w.outs[w.a], "one")
			w.must(w.a, "shop", "worktree", "add", "-q", "--detach", dir)
			id := w.next(w.a, dir, "one.txt")
			entry := w.a.abs("shop/.git/worktrees/" + name)
			if err := os.Rename(w.a.abs("shop/.git/worktrees/one"), entry); err != nil {
				t.Fatal(err)
			}
			treePut(t, filepath.Join(dir, ".git"), "gitdir: "+entry+"\n")
			w.must(w.a, "shop", "gc", "-q")
			w.settle()
			for _, p := range w.c.remotePaths("shop/.git/refs/lunafold") {
				if _, rule := windowsName(p); rule != "" {
					t.Errorf("a PC cannot have %s: %s", p, rule)
				}
			}
			for _, d := range w.devs {
				w.is(d, "shop", id, "for-each-ref", "--format=%(objectname)", "refs/lunafold")
				w.must(d, "shop", "gc", "-q", "--prune=now")
			}
			w.settle()
			for _, d := range w.devs {
				w.is(d, "shop", "commit", "cat-file", "-t", id)
				w.is(d, "shop", "", "gc", "-q")
			}
			if err := os.RemoveAll(entry); err != nil {
				t.Fatal(err)
			}
			w.settle()
			for _, d := range w.devs {
				w.is(d, "shop", "", "for-each-ref", "refs/lunafold")
			}
		})
	}
}

// The folder of a worktree was deleted by hand, so its entry stays until git takes it away months later. Nobody needs a branch or a
// warning for that one. One that is locked, or whose folder is away with its drive, goes on.
func TestTreeWithoutItsFolder(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"deleted", "deleted and locked", "away"} {
		t.Run(how, func(t *testing.T) {
			w := newTrees(t, contract.DeviceLaptop)
			drive := filepath.Join(w.outs[w.b], "drive")
			dir := filepath.Join(drive, "one")
			w.must(w.b, "shop", "worktree", "add", "-q", "-b", "task1", dir)
			id := w.next(w.b, dir, "one.txt")
			w.settle()
			gone, branch := dir, ""
			switch how {
			case "deleted and locked":
				w.must(w.b, "shop", "worktree", "lock", dir)
				branch = from("task1", "Linux", id)
			case "away":
				gone, branch = drive, from("task1", "Linux", id)
			}
			if err := os.RemoveAll(gone); err != nil {
				t.Fatal(err)
			}
			w.must(w.a, "shop", "switch", "-q", "task1")
			w.next(w.a, w.a.abs("shop"), "mac.txt")
			w.settle()
			w.is(w.a, "shop", strings.TrimSpace("main\ntask1\n"+branch), "for-each-ref", "--format=%(refname:short)", "refs/heads")
			w.goesOn(w.b, "one", "task1", branch)
		})
	}
}

// Somebody commits in a worktree while the engine looks at it, right after the other computer brought its branch. That look can have
// git's log from before the commit and the branch from after it, or the other way round. It is no move of the branch: the worktree
// stays on it, at the new commit. The commit is made ahead of each time that a look reads one of the two, in turn.
func TestTreeCommitsWhileItIsLookedAt(t *testing.T) {
	w := newTrees(t, contract.DeviceLaptop)
	dir := filepath.Join(w.outs[w.b], "one")
	w.must(w.b, "shop", "worktree", "add", "-q", "-b", "before", dir)
	for at := 1; ; at++ {
		branch := fmt.Sprintf("t%d", at)
		w.must(w.a, "shop", "branch", branch, "main")
		w.settle()
		w.must(w.b, dir, "switch", "-q", branch)
		root := ""
		w.b.onEngine(func(_ context.Context, e *engine) error {
			root = e.fs.root
			e.gitWait["tree\x00shop/.git/refs/heads/"+branch] = e.clock().Now() // it came just now, also on a slow computer
			return nil
		})
		reads, id := 0, ""
		TraceOpens(func(in, rel string) {
			if in != root || rel != "shop/.git/refs/heads/"+branch && rel != "shop/.git/worktrees/one/logs/HEAD" {
				return
			}
			if reads++; reads == at {
				out, err := w.try(w.b, dir, "commit", "-q", "--allow-empty", "-m", "in the middle")
				if id, _ = w.try(w.b, dir, "rev-parse", "HEAD"); err != nil {
					t.Errorf("git commit: %v\n%s", err, out)
				}
			}
		})
		w.b.flush()
		TraceOpens(nil)
		if id == "" { // so often does a look read them
			if at < 3 {
				t.Errorf("a look reads the branch and the log of its worktree %d times", reads)
			}
			break
		}
		w.settle()
		w.is(w.b, dir, id+"\n"+branch, "rev-parse", "HEAD", "--abbrev-ref", "HEAD")
		w.is(w.b, dir, "", "status", "--short")
		w.is(w.a, "shop", id, "rev-parse", branch)
	}
	w.goesOn(w.b, "one", "", "")
}
