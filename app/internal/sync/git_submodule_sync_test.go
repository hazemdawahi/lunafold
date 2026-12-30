package sync

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// subPlaces are the two places in which git keeps the repository of the submodule lib/sub: .git/modules for the project's own folder, and
// .git/worktrees/<name>/modules for a linked worktree, which has one of its own.
var subPlaces = []struct{ name, in, git, said string }{
	{"the project", "proj/lib/sub", "proj/.git/modules/lib/sub", "in the submodule lib/sub"},
	{"a linked worktree", "wt/lib/sub", "proj/.git/worktrees/wt/modules/lib/sub", "in the submodule lib/sub of the worktree wt"},
}

// newSubRepo is a project with the submodule lib/sub and a linked worktree with that submodule, on a computer and on another device. The
// submodule in the folder in is on its branch main, or on a commit without a branch, as `git submodule update` leaves it. The git
// authority is the device named auth.
func newSubRepo(t *testing.T, other contract.DeviceKind, auth, in string, branch bool) *repo {
	t.Helper()
	c := newCluster(t)
	mac, oth := c.device("Mac", contract.DeviceLaptop), c.device("Other", other)
	mac.write("proj/a.txt", "one\n")
	mac.gitIn("proj", "init", "-q", "-b", "main")
	mac.relativePaths("proj")
	mac.mkdir("../src")
	mac.gitIn("../src", "init", "-q", "-b", "main")
	mac.commitIn("../src", "src")
	mac.gitIn("proj", "-c", "protocol.file.allow=always", "submodule", "add", "-q", mac.abs("../src"), "lib/sub")
	mac.commitIn("proj", "with a submodule")
	mac.gitIn("proj", "worktree", "add", "-q", "-b", "side", "../wt")
	mac.gitIn("wt", "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
	if branch {
		mac.gitIn(in, "checkout", "-q", "main")
	} else {
		mac.gitIn(in, "checkout", "-q", "--detach")
	}
	r := &repo{t: t, c: c, devs: []*device{mac, oth}}
	r.settle()
	c.mu.Lock()
	c.gitAuth = map[string]string{"Mac": mac.id, "Other": oth.id}[auth]
	c.mu.Unlock()
	return r
}

// settleAll is settle where the owner says yes to all that waits for it: a server's change of a protected file.
func (r *repo) settleAll() {
	r.t.Helper()
	for asked := true; asked; {
		r.settle()
		asked = false
		for _, d := range r.devs {
			for _, it := range d.s.Reviews(testNS) {
				asked = true
				if err := d.s.AcceptReview(testCtx(r.t), testNS, it.Path); err != nil {
					r.t.Fatalf("%s: accept %s: %v", d.name, it.Path, err)
				}
			}
		}
	}
}

// keptIn fails unless git finds each of the commits ids in the folder in on every device, by a ref or the HEAD and not only in a log, with
// all that leads there. The key says whose it is.
func (r *repo) keptIn(in string, ids map[string]string) {
	r.t.Helper()
	for _, d := range r.devs {
		for by, id := range ids {
			names, err := d.tryGit(in, "for-each-ref", "--contains", id, "--format=%(refname)")
			if _, no := d.tryGit(in, "merge-base", "--is-ancestor", id, "HEAD"); err != nil || strings.TrimSpace(names) == "" && no != nil {
				r.t.Errorf("%s: nothing leads to the commit of %s any more (%v)", d.name, by, err)
			} else if out, err := d.tryGit(in, "log", "--format=%H %s", id); err != nil {
				r.t.Errorf("%s: the commit of %s has no history: %s", d.name, by, out)
			}
		}
		if out, err := d.tryGit(in, "fsck", "--strict", "--no-dangling"); err != nil {
			r.t.Errorf("%s: %s is not whole: %v\n%s", d.name, in, err, out)
		}
	}
	r.rests()
}

// Two devices commit at once in a submodule, whose repository lies in the .git of the project: on its branch, or on a commit without a
// branch. Both commits have a name on both devices afterwards, whoever the git authority is, and the warning says in which submodule
// (state.md §12.3).
func TestBothCommitInASubmoduleAtOnce(t *testing.T) {
	for _, at := range subPlaces {
		for _, on := range []string{"a branch", "no branch"} {
			for _, other := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
				for _, auth := range []string{"Mac", "Other"} {
					t.Run(at.name+", "+on+", with a "+string(other)+", the authority is "+auth, func(t *testing.T) {
						t.Parallel()
						r := newSubRepo(t, other, auth, at.in, on == "a branch")
						ids := map[string]string{}
						for _, d := range r.devs {
							ids[d.name] = d.commitIn(at.in, "of "+d.name)
						}
						r.settleAll()
						said := false
						for _, d := range r.devs {
							for _, w := range d.warnings(contract.WarnConflictBranch) {
								said = said || strings.Contains(w.Message, at.said+". ")
							}
						}
						if !said {
							t.Error("no device says in which submodule the other branch is")
						}
						r.keptIn(at.in, ids)
						for _, d := range r.devs { // the index is of the commit that is checked out: the next one undoes nothing
							if out, err := d.tryGit(at.in, "diff", "--cached", "--stat"); err != nil || out != "" {
								t.Errorf("%s: staged in the submodule is\n%s", d.name, out)
							}
						}
					})
				}
			}
		}
	}
}

// Two devices commit in a submodule and git packs its branches on both, or on one, before they hear of each other. Only one packed-refs
// stays. No branch and no commit goes with the other one: each that moved gets its file back, as in any other repository.
func TestBothPackASubmoduleAtOnce(t *testing.T) {
	for _, at := range subPlaces {
		for _, packs := range []string{"both", "Mac", "Other"} {
			for _, auth := range []string{"Mac", "Other"} {
				t.Run(at.name+", packed on "+packs+", the authority is "+auth, func(t *testing.T) {
					t.Parallel()
					r := newSubRepo(t, contract.DeviceLaptop, auth, at.in, true)
					r.devs[0].gitIn(at.in, "branch", "old")
					r.devs[0].gitIn(at.in, "pack-refs", "--all")
					r.settle()
					ids := map[string]string{}
					for _, d := range r.devs {
						ids[d.name] = d.commitIn(at.in, "of "+d.name)
						d.gitIn(at.in, "branch", "new-"+d.name)
						d.gitIn(at.in, "tag", "v-"+d.name)
						if packs == "both" || packs == d.name {
							d.gitIn(at.in, "gc", "-q")
						}
					}
					r.settle()
					r.keptIn(at.in, ids)
					for _, d := range r.devs {
						got := strings.Fields(d.gitIn(at.in, "for-each-ref", "--format=%(refname:short)", "refs/heads", "refs/tags"))
						for _, want := range []string{"main", "old", "new-Mac", "new-Other", "v-Mac", "v-Other"} {
							if !slices.Contains(got, want) {
								t.Errorf("%s: %s is gone, there are %q", d.name, want, got)
							}
						}
						for _, by := range r.devs {
							if got, err := d.tryGit(at.in, "rev-parse", "new-"+by.name); err != nil || got != ids[by.name] {
								t.Errorf("%s: new-%s is at %s, want %s", d.name, by.name, got, ids[by.name])
							}
						}
					}
				})
			}
		}
	}
}

// One device goes back a commit in a submodule and git takes that commit away for good, while the other one commits on top of it. What the
// other one did keeps its history on both.
func TestSubmoduleKeepsWhatIsUnderACommit(t *testing.T) {
	for _, at := range subPlaces {
		for _, auth := range []string{"Mac", "Other"} {
			for _, first := range []int{0, 1} {
				t.Run(at.name+", the authority is "+auth+", first "+[]string{"Mac", "Other"}[first], func(t *testing.T) {
					t.Parallel()
					r := newSubRepo(t, contract.DeviceLaptop, auth, at.in, true)
					mac, oth := r.devs[0], r.devs[1]
					under := mac.commitIn(at.in, "under it")
					r.settle()
					mac.gitIn(at.in, "reset", "-q", "--hard", "HEAD~1")
					mac.gitIn(at.in, "reflog", "expire", "--expire=now", "--all")
					mac.gitIn(at.in, "gc", "-q", "--prune=now")
					ids := map[string]string{"Mac": under, "Other": oth.commitIn(at.in, "on top")}
					r.devs[first].flush()
					r.settle()
					r.keptIn(at.in, ids)
				})
			}
		}
	}
}

// git on the other device is in the middle of a commit in a submodule: it has seen that main did not move, and holds its lock. The branch
// waits for that lock, and what git writes then is not lost.
func TestSubmoduleWaitsForGitsLock(t *testing.T) {
	for _, at := range subPlaces {
		t.Run(at.name, func(t *testing.T) {
			t.Parallel()
			r := newSubRepo(t, contract.DeviceLaptop, "Mac", at.in, true)
			mac, oth := r.devs[0], r.devs[1]
			main := at.git + "/refs/heads/main"
			theirs := oth.gitIn(at.in, "commit-tree", "-p", "main", "-m", "other", "main^{tree}")
			before, _ := oth.read(main)
			oth.write(main+".lock", theirs+"\n")
			mine := mac.commitIn(at.in, "of Mac")
			mac.flush()
			oth.apply()
			if now, _ := oth.read(main); now != before {
				t.Errorf("the branch moved to %s while git held its lock", now)
			}
			if err := os.Rename(oth.abs(main+".lock"), oth.abs(main)); err != nil {
				t.Fatal(err)
			}
			r.settle()
			r.keptIn(at.in, map[string]string{"Mac": mine, "Other": theirs})
		})
	}
}

// A rebase in a submodule stops, and the other device commits on that branch. `git rebase --abort` sets the branch back, and the commit of
// the other one still has a name.
func TestSubmoduleBranchThatIsBeingRebased(t *testing.T) {
	for _, at := range subPlaces {
		t.Run(at.name, func(t *testing.T) {
			t.Parallel()
			r := newSubRepo(t, contract.DeviceLaptop, "Mac", at.in, true)
			mac, oth := r.devs[0], r.devs[1]
			mac.gitIn(at.in, "checkout", "-q", "-b", "fix")
			mac.write(at.in+"/src.txt", "fix\n")
			fix := mac.commitIn(at.in, "fix")
			mac.gitIn(at.in, "checkout", "-q", "main")
			mac.write(at.in+"/src.txt", "main\n")
			mac.commitIn(at.in, "main")
			mac.gitIn(at.in, "checkout", "-q", "fix")
			r.settle()
			oth.gitIn(at.in, "reset", "-q", "--hard")
			if out, err := oth.tryGit(at.in, "rebase", "main"); err == nil {
				t.Fatalf("the rebase does not stop: %s", out)
			}
			mine := mac.commitIn(at.in, "of Mac")
			mac.flush()
			r.settle()
			oth.gitIn(at.in, "rebase", "--abort")
			r.settle()
			r.keptIn(at.in, map[string]string{"Mac": mine, "Other": fix})
		})
	}
}

// A power cut leaves the file of a branch in a submodule without its text. That goes to no other device, and the text comes back.
func TestSubmoduleBranchWithoutText(t *testing.T) {
	for _, at := range subPlaces {
		t.Run(at.name, func(t *testing.T) {
			t.Parallel()
			r := newSubRepo(t, contract.DeviceLaptop, "Mac", at.in, true)
			mac := r.devs[0]
			id := mac.commitIn(at.in, "of Mac")
			r.settle()
			mac.write(at.git+"/refs/heads/main", "")
			r.settle()
			r.keptIn(at.in, map[string]string{"Mac": id})
		})
	}
}

// One device removes the submodule, or the worktree with it. Its repository goes on both, and stays on both when the other one committed in it
// before it knew: then with that commit and its history.
func TestSubmoduleStaysOrGoesWhole(t *testing.T) {
	for _, at := range subPlaces {
		for _, works := range []bool{false, true} {
			for _, first := range []int{0, 1} {
				t.Run(fmt.Sprintf("%s, the other one commits: %v, first %d", at.name, works, first), func(t *testing.T) {
					t.Parallel()
					r := newSubRepo(t, contract.DeviceLaptop, "Mac", at.in, true)
					mac, oth := r.devs[0], r.devs[1]
					id, want := "", ""
					if works {
						id = oth.commitIn(at.in, "of Other")
						want = oth.gitIn(at.in, "rev-list", "--topo-order", id)
					}
					if at.in == "proj/lib/sub" {
						mac.gitIn("proj", "rm", "-q", "-f", "lib/sub")
						mac.remove(at.git)
						mac.gitIn("proj", "commit", "-q", "-m", "without the submodule")
					} else {
						mac.gitIn("proj", "worktree", "remove", "--force", "../wt")
					}
					r.devs[first].flush()
					r.settle()
					for _, d := range r.devs {
						if d.exists(at.git+"/HEAD") != works {
							t.Errorf("%s: the repository of the submodule is there: %v", d.name, !works)
						} else if !works {
							continue
						}
						if got, err := d.tryGit(at.git, "--git-dir=.", "rev-list", "--topo-order", id); err != nil || got != want {
							t.Errorf("%s: %s has the history\n%s\nwant\n%s", d.name, id[:8], got, want)
						}
					}
					r.rests()
				})
			}
		}
	}
}

// A submodule can have a name with slashes, also one that reads like the notes of a linked worktree.
func TestRepositoryOfASubmodule(t *testing.T) {
	d := newCluster(t).device("Mac", contract.DeviceLaptop)
	for _, repo := range []string{"p/.git", "p/.git/modules/a/b", "p/.git/modules/worktrees/a", "p/.git/worktrees/wt/modules/a/b", "p/.git/modules/a/b/modules/c"} {
		d.write(repo+"/HEAD", "ref: refs/heads/main\n")
	}
	d.write("p/.git/worktrees/wt/HEAD", "ref: refs/heads/side\n")
	d.onEngine(func(_ context.Context, e *engine) error {
		for p, want := range map[string][2]string{
			"p/.git/refs/heads/main":                              {"p/.git", "refs/heads/main"},
			"p/.git/modules/a/b/refs/heads/main":                  {"p/.git/modules/a/b", "refs/heads/main"},
			"p/.git/modules/a/b/modules/c/packed-refs":            {"p/.git/modules/a/b/modules/c", "packed-refs"},
			"p/.git/modules/worktrees/a/refs/heads/main":          {"p/.git/modules/worktrees/a", "refs/heads/main"},
			"p/.git/worktrees/wt/HEAD":                            {"p/.git", "worktrees/wt/HEAD"},
			"p/.git/worktrees/wt/modules/a/b/HEAD":                {"p/.git/worktrees/wt/modules/a/b", "HEAD"},
			"p/.git/worktrees/wt/modules/a/b/refs/heads/x/y":      {"p/.git/worktrees/wt/modules/a/b", "refs/heads/x/y"},
			"p/.git/worktrees/wt/modules/a/b/logs/refs/heads/x/y": {"p/.git/worktrees/wt/modules/a/b", "logs/refs/heads/x/y"},
		} {
			if g, inner := e.repoPath(p); g != want[0] || inner != want[1] {
				t.Errorf("%s is %s in %s, want %s in %s", p, inner, g, want[1], want[0])
			}
		}
		return nil
	})
}
