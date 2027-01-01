package sync

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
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

// Two computers had a clone of the same repository before Lunafold, each with tags and notes of its own that git had packed. Only one
// packed-refs stays, and none of them goes with the other one, also not of a tag that both made.
func TestPackedTagsOfTwoClones(t *testing.T) {
	for _, in := range []string{"proj", "proj/lib/sub"} {
		for _, auth := range []string{"Mac", "Other"} {
			for _, first := range []int{0, 1} {
				t.Run(fmt.Sprintf("%s, the authority is %s, first %d", in, auth, first), func(t *testing.T) {
					t.Parallel()
					c := newCluster(t)
					mac, oth := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)
					c.mu.Lock()
					c.gitAuth = map[string]string{"Mac": mac.id, "Other": oth.id}[auth]
					c.mu.Unlock()
					for _, dir := range []string{"../src", "../outer"} {
						mac.mkdir(dir)
						mac.gitIn(dir, "init", "-q", "-b", "main")
						mac.commitIn(dir, "first")
					}
					mac.gitIn("../outer", "-c", "protocol.file.allow=always", "submodule", "add", "-q", mac.abs("../src"), "lib/sub")
					mac.commitIn("../outer", "with a submodule")
					r := &repo{t: t, c: c, devs: []*device{mac, oth}}
					ids := map[string]string{}
					for _, d := range r.devs {
						d.gitIn("", "-c", "protocol.file.allow=always", "clone", "-q", "--recurse-submodules", mac.abs("../outer"), "../clone-"+d.name)
						at := "../clone-" + d.name + strings.TrimPrefix(in, "proj")
						for _, tag := range []string{"only-" + d.name, "v1"} {
							d.gitIn(at, "checkout", "-q", "--detach", "origin/main")
							ids[tag+" of "+d.name] = d.commitIn(at, tag+"-of-"+d.name)
							d.gitIn(at, "tag", tag)
						}
						d.gitIn(at, "checkout", "-q", "main")
						d.gitIn(at, "notes", "--ref", "of-"+d.name, "add", "-m", "a note")
						ids["the note of "+d.name] = d.gitIn(at, "rev-parse", "refs/notes/of-"+d.name)
						d.gitIn(at, "pack-refs", "--all")
						if err := os.Rename(d.abs("../clone-"+d.name), d.abs("proj")); err != nil {
							t.Fatal(err)
						}
					}
					r.devs[first].flush()
					r.settle()
					r.keptIn(in, ids)
				})
			}
		}
	}
}

// A device knows only from the router that there is a packed-refs, as in a folder that it left out so far, and has one of its own there. The tags
// of both stay, also when the router has another version by now.
func TestPackedTagsBesideARecordAlone(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprintf("the router went on: %v", moved), func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Other")
			mac, oth := r.devs[0], r.devs[1]
			tag := func(d *device, name string) {
				d.git("tag", name)
				d.git("pack-refs", "--all")
			}
			tag(mac, "of-Mac")
			mac.flush()
			tag(oth, "of-Other")
			oth.onEngine(func(ctx context.Context, e *engine) error {
				en, err := e.indexEntry(ctx, ".git/packed-refs")
				if err != nil {
					return err
				}
				nr := &record{}
				nr.setRemote(en)
				e.recs[".git/packed-refs"], e.dirtyRecs[".git/packed-refs"] = nr, true
				return nil
			})
			if moved {
				tag(mac, "later")
				mac.flush()
			}
			oth.flush()
			r.settle()
			for _, d := range r.devs {
				want := []string{"of-Mac", "of-Other"}
				if moved {
					want = []string{"later", "of-Mac", "of-Other"}
				}
				if got := strings.Fields(d.git("tag")); !slices.Equal(got, want) {
					t.Errorf("%s has the tags %q, want %q", d.name, got, want)
				}
			}
			r.told()
		})
	}
}

// A server's change in a submodule comes, or waits for the owner's yes. The computer has stashes there and something staged that no commit and
// no file has. The server's files take their place, and git still finds all of it.
func TestAYesInASubmoduleKeepsWhatIsStaged(t *testing.T) {
	for _, at := range subPlaces {
		for first, on := range []string{"main", "main", "config", "config"} {
			t.Run(fmt.Sprintf("%s, on %s, first %d", at.name, on, first%2), func(t *testing.T) {
				t.Parallel()
				r := newSubRepo(t, contract.DeviceMachine, "Other", at.in, true)
				mac, oth := r.devs[0], r.devs[1]
				if on != "main" { // git reads settings from that name, so it waits
					mac.gitIn(at.in, "switch", "-q", "-c", on)
					r.settle()
				}
				var stashes []string
				for i := range 3 {
					mac.write(at.in+"/src.txt", fmt.Sprintf("put away %d\n", i))
					mac.gitIn(at.in, "stash", "-q")
					stashes = append(stashes, mac.gitIn(at.in, "rev-parse", "refs/stash"))
				}
				mac.write(at.in+"/half.txt", "staged, and in no file any more\n")
				mac.gitIn(at.in, "add", "half.txt")
				staged := mac.gitIn(at.in, "rev-parse", ":half.txt")
				mac.write(at.in+"/half.txt", "went on\n")
				theirs := oth.commitIn(at.in, "of Other")
				oth.write(at.in+"/src.txt", "put away there\n")
				oth.gitIn(at.in, "stash", "-q")
				r.devs[first%2].flush()
				r.settleAll()
				r.keptIn(at.in, map[string]string{"Other": theirs})
				for i, id := range stashes {
					refs := mac.gitIn(at.in, "for-each-ref", "--contains", id, "--format=%(refname)")
					if list, _ := mac.tryGit(at.in, "log", "-g", "--format=%H", "refs/stash", "--"); refs == "" && !strings.Contains(list, id) {
						t.Errorf("stash %d of Mac is in no list and on no ref", i)
					}
				}
				indexes := []string{at.git + "/index"}
				aside, _ := filepath.Glob(mac.abs("proj/.git/lunafold-conflicts/*/" + strings.TrimPrefix(at.git, "proj/.git/") + "/index*"))
				for _, name := range aside {
					rel, _ := filepath.Rel(mac.abs(""), name)
					indexes = append(indexes, rel)
				}
				raw, _ := hex.DecodeString(staged)
				if !slices.ContainsFunc(indexes, func(p string) bool { text, _ := mac.read(p); return strings.Contains(text, string(raw)) }) {
					t.Errorf("what was staged is in none of %q", indexes)
				}
			})
		}
	}
}

// A server commits in a submodule, on a branch or without one. It is on every computer at once, and nobody is asked, as for a commit in the
// project around it (state.md §10.4).
func TestAServersCommitInASubmoduleAsksNobody(t *testing.T) {
	for _, at := range subPlaces {
		for _, on := range []string{"a branch", "no branch"} {
			for _, auth := range []string{"Mac", "Other"} {
				t.Run(at.name+", "+on+", the authority is "+auth, func(t *testing.T) {
					t.Parallel()
					r := newSubRepo(t, contract.DeviceMachine, auth, at.in, on == "a branch")
					mac, oth, late := r.devs[0], r.devs[1], r.c.device("Late", contract.DeviceLaptop)
					r.devs = append(r.devs, late)
					r.settle()
					ids := map[string]string{}
					for _, what := range []string{"one", "two"} {
						ids[what] = oth.commitIn(at.in, what)
						r.settle()
						for _, d := range []*device{mac, late} {
							if waits := d.s.Reviews(testNS); len(waits) > 0 {
								t.Errorf("%s asks about %d changes, the first is %s", d.name, len(waits), waits[0].Path)
							}
							if got := d.gitIn(at.in, "rev-parse", "HEAD"); got != ids[what] {
								t.Errorf("%s: HEAD is %s, want %s", d.name, got, ids[what])
							}
							if got := d.gitIn(at.in, "--no-optional-locks", "status", "--porcelain"); got != "" {
								t.Errorf("%s: git status in the submodule says %q", d.name, got)
							}
						}
					}
					ids["Mac"] = mac.commitIn(at.in, "of Mac")
					r.settle()
					r.keptIn(at.in, ids)
				})
			}
		}
	}
}

// What git can run waits in a submodule and in the notes of a linked worktree as in the .git around them, also where it lies in the place
// of a branch: a submodule can be named "lib/sub/refs/y". What git only reads comes at once.
func TestWhatGitRunsInASubmoduleWaits(t *testing.T) {
	sub, wt := "proj/.git/modules/lib/sub/", "proj/.git/worktrees/wt/"
	waits := []string{sub + "config", sub + "config.worktree", sub + "commondir", sub + "info/attributes", sub + "info/exclude", sub + "sequencer/todo",
		sub + "rebase-merge/git-rebase-todo", sub + "refs/y/config", sub + "refs/y/config.worktree", sub + "refs/y/commondir", sub + "refs/y/info/attributes",
		sub + "refs/heads/y/rebase-merge/git-rebase-todo", sub + "logs/y/config", sub + "objects/y/config", sub + "objects/info/y/config", sub + "refs/y/CONFIG~1.WOR",
		sub + "lfs/objects/y/config", wt + "commondir", wt + "config.worktree", wt + "refs/y/config", wt + "modules/lib/sub/config",
		"proj/.git/modules/new/HEAD", "proj/.git/modules/new/config", "proj/.git/modules/new/refs/heads/main", "proj/.git/modules/new/objects/aa/bb"}
	folds := []string{sub + "refs/y/Config", sub + "refs/y/CONFIG.worktree", sub + "refs/y/Info/attributes"}
	comes := []string{sub + "refs/heads/next", sub + "refs/remotes/origin/next", sub + "logs/refs/heads/next", sub + "objects/info/commit-graph", sub + "ORIG_HEAD",
		wt + "ORIG_HEAD", wt + "modules/lib/sub/refs/heads/next"}
	for _, p := range slices.Concat(waits, folds, comes) {
		t.Run(strings.TrimPrefix(p, "proj/.git/"), func(t *testing.T) {
			t.Parallel()
			r := newSubRepo(t, contract.DeviceLaptop, "Mac", "proj/lib/sub", true)
			mac := r.devs[0]
			if slices.Contains(folds, p) && !detectFold(mac.root) {
				t.Skip("this disk keeps the two names apart")
			}
			r.c.mu.Lock()
			r.c.kinds["dev_server"] = contract.DeviceMachine
			r.c.mu.Unlock()
			was, had := mac.read(p)
			text := mac.gitIn("proj/lib/sub", "rev-parse", "HEAD") + "\n"
			if p == "proj/.git/modules/new/HEAD" || strings.HasSuffix(p, "commondir") {
				text = "ref: refs/heads/main\n"
			}
			r.c.commitAs("dev_server", "Server", r.c.put(p, text))
			mac.apply()
			now, has := mac.read(p)
			asked := slices.ContainsFunc(mac.s.Reviews(testNS), func(it ReviewItem) bool { return it.Path == p })
			switch come := slices.Contains(comes, p); {
			case come && (now != text || asked):
				t.Errorf("it is %q here, and the owner is asked: %v", now, asked)
			case !come && (now != was || has != had):
				t.Errorf("it came without a yes: %q", now)
			case !come && !asked:
				t.Error("nobody is asked about it")
			}
		})
	}
}

// Somebody stages a text on the Mac and goes on in the file, and the other device commits. Whose index comes first, and whose wins, changes
// nothing: the staged text is in the index of the Mac, or in the one that the Mac put aside (state.md §12.3).
func TestWhatIsStagedStaysInAnIndex(t *testing.T) {
	for _, at := range append(slices.Clone(subPlaces), struct{ name, in, git, said string }{"the repository around it", "proj", "proj/.git", ""}) {
		for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
			for _, auth := range []string{"Mac", "Other"} {
				for first := range 2 {
					t.Run(fmt.Sprintf("%s, the other one is a %s, the authority is %s, first %d", at.name, kind, auth, first), func(t *testing.T) {
						t.Parallel()
						in := at.in
						if in == "proj" {
							in = "proj/lib/sub"
						}
						r := newSubRepo(t, kind, auth, in, true)
						mac, oth := r.devs[0], r.devs[1]
						mac.write(at.in+"/half.txt", "staged, and in no file any more\n")
						mac.gitIn(at.in, "add", "half.txt")
						raw, _ := hex.DecodeString(mac.gitIn(at.in, "rev-parse", ":half.txt"))
						mac.write(at.in+"/half.txt", "went on\n")
						theirs := oth.commitIn(at.in, "of Other")
						r.devs[first].flush()
						r.settleAll()
						r.keptIn(at.in, map[string]string{"Other": theirs})
						indexes, _ := filepath.Glob(mac.abs("proj/.git/lunafold-conflicts/*/" + strings.TrimPrefix(strings.TrimPrefix(at.git, "proj/.git"), "/") + "/index*"))
						if !slices.ContainsFunc(append(indexes, mac.abs(at.git+"/index")), func(p string) bool { b, _ := os.ReadFile(p); return bytes.Contains(b, raw) }) {
							t.Errorf("what was staged is not in the index, nor in one of %q", indexes)
						}
					})
				}
			}
		}
	}
}

// A server's commit on a branch of a submodule waits for the owner's yes, since git reads settings from such a name (config), and the
// computer has heard of it. Its HEAD waits with the branch. What the computer commits there itself does not wait: another computer gets it,
// under a name beside the branch that waits. The yes takes neither of the two away.
func TestOwnCommitGoesOnWhileAServersWaits(t *testing.T) {
	for _, at := range subPlaces {
		for _, on := range []string{"config", "fix/config"} {
			for _, auth := range []string{"Mac", "Other"} {
				t.Run(at.name+", "+on+", the authority is "+auth, func(t *testing.T) {
					t.Parallel()
					r := newSubRepo(t, contract.DeviceMachine, auth, at.in, true)
					mac, oth, late := r.devs[0], r.devs[1], r.c.device("Late", contract.DeviceLaptop)
					r.devs = append(r.devs, late)
					mac.gitIn(at.in, "switch", "-q", "-c", on)
					r.settle()
					ids := map[string]string{"Other": oth.commitIn(at.in, "of Other")}
					oth.flush()
					mac.apply()
					if len(mac.s.Reviews(testNS)) == 0 {
						t.Fatal("the server's commit waits for nobody")
					}
					was, _ := mac.read(at.git + "/HEAD")
					for _, what := range []string{"Mac", "Mac once more"} {
						ids[what] = mac.commitIn(at.in, "of "+what)
						r.settle()
						for _, d := range []*device{oth, late} {
							if refs, err := d.tryGit(at.in, "for-each-ref", "--contains", ids[what], "--format=%(refname)"); err != nil || refs == "" {
								t.Errorf("%s has the commit of %s on no ref: %v", d.name, what, err)
							}
						}
					}
					if now, _ := mac.read(at.git + "/HEAD"); now != was {
						t.Errorf("HEAD of Mac says %q", now)
					}
					if len(mac.s.Reviews(testNS)) == 0 {
						t.Error("nobody said yes, and nothing waits any more")
					}
					r.settleAll()
					r.keptIn(at.in, ids)
				})
			}
		}
	}
}

// A server goes to another branch of a submodule, and that branch waits for a yes. The computer stays on the branch that it has, whole.
func TestNoHEADNamesABranchThatWaits(t *testing.T) {
	r := newSubRepo(t, contract.DeviceMachine, "Other", "proj/lib/sub", true)
	mac, oth := r.devs[0], r.devs[1]
	was := mac.gitIn("proj/lib/sub", "rev-parse", "HEAD")
	oth.gitIn("proj/lib/sub", "switch", "-q", "-c", "new/config")
	id := oth.commitIn("proj/lib/sub", "on a new branch")
	r.settle()
	if got, err := mac.tryGit("proj/lib/sub", "rev-parse", "--verify", "HEAD"); err != nil || got != was {
		t.Errorf("HEAD is %q (%v), want %s", got, err, was)
	}
	if got := mac.gitIn("proj/lib/sub", "symbolic-ref", "HEAD"); got != "refs/heads/main" {
		t.Errorf("HEAD names %s", got)
	}
	r.settleAll()
	r.keptIn("proj/lib/sub", map[string]string{"Other": id})
	if got := mac.gitIn("proj/lib/sub", "symbolic-ref", "HEAD"); got != "refs/heads/new/config" {
		t.Errorf("after the yes HEAD names %s", got)
	}
}

// git runs in a submodule and holds its index.lock. Nothing of another device comes into that repository before it is done, and nothing goes
// up from there, as in the .git around it.
func TestSubmoduleWaitsForIndexLock(t *testing.T) {
	for _, at := range subPlaces {
		t.Run(at.name, func(t *testing.T) {
			t.Parallel()
			r := newSubRepo(t, contract.DeviceLaptop, "Mac", at.in, true)
			mac, oth := r.devs[0], r.devs[1]
			before, _ := oth.read(at.git + "/index")
			oth.write(at.git+"/index.lock", "")
			oth.write(at.git+"/refs/heads/new", oth.gitIn(at.in, "rev-parse", "main")+"\n")
			mine := mac.commitIn(at.in, "of Mac")
			mac.flush()
			oth.apply()
			if now, _ := oth.read(at.git + "/index"); now != before {
				t.Error("the index of Mac came while git held its lock")
			}
			if _, up := r.c.entry(at.git + "/refs/heads/new"); up {
				t.Error("a branch went up while git held its lock")
			}
			oth.remove(at.git + "/index.lock")
			r.settle()
			r.keptIn(at.in, map[string]string{"Mac": mine})
			if got, _ := mac.tryGit(at.in, "rev-parse", "new"); got == "" || got == "new" {
				t.Errorf("Mac has the new branch at %q", got)
			}
		})
	}
}

// git takes any name for a submodule, also one that ends like its locks. Its repository syncs like every other one.
func TestSubmoduleNamedLikeALock(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Other")
	mac, oth := r.devs[0], r.devs[1]
	mac.mkdir("../src")
	mac.gitIn("../src", "init", "-q", "-b", "main")
	mac.commitIn("../src", "src")
	mac.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", "--name", "x.lock", mac.abs("../src"), "sub")
	mac.git("commit", "-q", "-m", "with a submodule")
	id := mac.commitIn("sub", "of Mac")
	r.settle()
	r.keptIn("sub", map[string]string{"Mac": id})
	if top := oth.gitIn("sub", "rev-parse", "--show-toplevel"); !strings.HasSuffix(top, "/sub") {
		t.Errorf("the submodule is no repository of its own: %s", top)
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
