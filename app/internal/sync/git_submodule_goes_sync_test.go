package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// placesInGit are subPlaces and the repository around them.
var placesInGit = append(slices.Clone(subPlaces), struct{ name, in, git, said string }{"the project itself", "proj", "proj/.git", ""})

// asksNobody fails when a change waits for the owner of d.
func (d *device) asksNobody() {
	d.t.Helper()
	if waits := d.s.Reviews(testNS); len(waits) > 0 {
		d.t.Errorf("%s asks about %d changes, the first is %s", d.name, len(waits), waits[0].Path)
	}
}

// hasCommit reports whether the repository in the folder git of d has the commit id.
func (d *device) hasCommit(git, id string) bool {
	_, err := d.tryGit("", "--git-dir="+d.abs(git), "cat-file", "-e", id+"^{commit}")
	return err == nil
}

// A computer joins, or wakes up, after a server committed in a submodule that another computer made. It has the server's commit at once, and
// asks nobody: what came before the HEAD of the repository waits no longer than that (state.md §10.4). The next commit comes too.
func TestJoinsAfterAServersCommitInASubmodule(t *testing.T) {
	for _, at := range subPlaces {
		for _, on := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, on a branch %v", at.name, on), func(t *testing.T) {
				t.Parallel()
				r := newSubRepo(t, contract.DeviceMachine, "Mac", at.in, on)
				ids := map[string]string{"one": r.devs[1].commitIn(at.in, "one")}
				r.settle()
				late := r.c.device("Late", contract.DeviceLaptop)
				r.devs = append(r.devs, late)
				for _, what := range []string{"one", "two"} {
					if ids[what] == "" {
						ids[what] = r.devs[1].commitIn(at.in, what)
					}
					r.settle()
					late.asksNobody()
					if got, err := late.tryGit(at.in, "rev-parse", "HEAD"); err != nil || got != ids[what] {
						t.Errorf("Late: HEAD is %s, want %s", got, ids[what])
					}
				}
				r.keptIn(at.in, ids)
			})
		}
	}
	t.Run("asleep", func(t *testing.T) {
		t.Parallel()
		c := newCluster(t)
		mac, srv, slept := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceMachine), c.device("Slept", contract.DeviceLaptop)
		mac.write("proj/a.txt", "one\n")
		mac.gitIn("proj", "init", "-q", "-b", "main")
		mac.commitIn("proj", "first")
		r := &repo{t: t, c: c, devs: []*device{mac, srv, slept}}
		r.settle()
		slept.stop()
		mac.mkdir("../src")
		mac.gitIn("../src", "init", "-q", "-b", "main")
		mac.commitIn("../src", "src")
		mac.gitIn("proj", "-c", "protocol.file.allow=always", "submodule", "add", "-q", mac.abs("../src"), "lib/sub")
		mac.commitIn("proj", "with a submodule")
		r.devs = []*device{mac, srv}
		r.settle()
		id := srv.commitIn("proj/lib/sub", "of the server")
		r.settle()
		slept.start()
		r.devs = append(r.devs, slept)
		r.settle()
		slept.asksNobody()
		own := slept.commitIn("proj/lib/sub", "of Slept")
		r.settle()
		if got := slept.gitIn("proj/lib/sub", "rev-parse", own+"^"); got != id {
			t.Errorf("the next commit of Slept is made on %s, want %s", got, id)
		}
		r.keptIn("proj/lib/sub", map[string]string{"the server": id, "Slept": own})
	})
}

// A server's branch in a submodule waits for the owner's yes, and its commits are on the computer already. git deletes them there, since
// nothing names them, and the server never comes back. The hub keeps them, and the yes brings the branch with all of its commits.
func TestPruneBelowABranchThatWaits(t *testing.T) {
	for _, branch := range []string{"fix/config", "feature/info"} {
		for _, main := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, main too %v", branch, main), func(t *testing.T) {
				t.Parallel()
				r := newSubRepo(t, contract.DeviceMachine, "Mac", "proj/lib/sub", true)
				mac, srv := r.devs[0], r.devs[1]
				srv.gitIn("proj/lib/sub", "switch", "-q", "-c", branch)
				ids := map[string]string{branch: srv.commitIn("proj/lib/sub", "of the server")}
				if main {
					srv.flush()
					srv.gitIn("proj/lib/sub", "switch", "-q", "main")
					ids["main"] = srv.commitIn("proj/lib/sub", "of the server on main")
				}
				srv.flush()
				srv.stop()
				r.devs = r.devs[:1]
				mac.apply()
				if len(mac.s.Reviews(testNS)) == 0 {
					t.Fatal("the branch waits for nobody")
				}
				mac.gitIn("proj/lib/sub", "gc", "-q", "--prune=now")
				r.settle()
				r.rests()
				for what, id := range ids {
					if _, there := r.c.entry("proj/.git/modules/lib/sub/objects/" + id[:2] + "/" + id[2:]); !there {
						t.Errorf("the hub lost the commit on %s", what)
					}
				}
				r.settleAll()
				r.rests()
				r.keptIn("proj/lib/sub", ids)
			})
		}
	}
}

// One device commits in the submodule of a linked worktree. Another one, which has not seen that, begins the repository of the project anew,
// and a third one sends its older notes of the worktree into it. The commit is on every device all the same, with its branch (state.md
// §12.1).
func TestAnewWithAThirdComputer(t *testing.T) {
	at := subPlaces[1]
	for _, who := range []string{"a laptop begins anew", "a server begins anew", "a server commits"} {
		for _, branch := range []string{"main", "", "fresh"} {
			t.Run(fmt.Sprintf("%s, on the branch %q", who, branch), func(t *testing.T) {
				t.Parallel()
				kind := contract.DeviceMachine
				if who == "a laptop begins anew" {
					kind = contract.DeviceLaptop
				}
				r := newSubRepo(t, kind, "Mac", at.in, branch != "")
				r.devs = append(r.devs, r.c.device("Third", contract.DeviceLaptop))
				works, anew, third := r.devs[0], r.devs[1], r.devs[2]
				if who == "a server commits" {
					works, anew = anew, works
				}
				r.settleAll()
				if branch == "fresh" {
					works.gitIn(at.in, "switch", "-q", "-c", branch)
				}
				id := works.commitIn(at.in, "the new one")
				works.flush()
				anew.rmRepo("proj/.git")
				anew.gitIn("proj", "init", "-q", "-b", "main")
				anew.commitIn("proj", "a new beginning")
				anew.flush()
				third.flush()
				r.settleAll()
				for _, d := range r.devs {
					if !d.hasCommit(at.git, id) {
						t.Errorf("%s: the commit of %s is gone", d.name, works.name)
					}
					if got, err := d.tryGit("", "--git-dir="+d.abs(at.git), "rev-parse", "--verify", "refs/heads/"+branch); branch != "" && (err != nil || got != id) {
						t.Errorf("%s: the branch %s is at %q, want %s", d.name, branch, got, id)
					}
				}
				r.rests()
			})
		}
	}
}

// git writes through a symlink. A server puts one at a file that git writes with each commit, in the repository or in a submodule. It waits
// for the owner, also where the computer has changed that file, and the next commit changes nothing outside the folder (state.md §10.4).
func TestALinkInARepositoryWaits(t *testing.T) {
	for _, at := range placesInGit {
		for _, file := range []string{"COMMIT_EDITMSG", "logs/HEAD"} {
			for _, own := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %s, changed here %v", at.name, file, own), func(t *testing.T) {
					t.Parallel()
					r := newSubRepo(t, contract.DeviceMachine, "Other", "proj/lib/sub", true)
					mac, srv := r.devs[0], r.devs[1]
					srv.commitIn(at.in, "first of the server")
					r.settle()
					const text = "a text of the person, outside the folder\n"
					mac.write("../marker.txt", text)
					if own {
						mac.commitIn(at.in, "of Mac before")
					}
					srv.remove(at.git + "/" + file)
					to, err := filepath.Rel(filepath.Dir(mac.abs(at.git+"/"+file)), mac.abs("../marker.txt")) // a link to a drive of a PC never syncs
					if err != nil {
						t.Fatal(err)
					}
					srv.symlink(at.git+"/"+file, filepath.ToSlash(to))
					srv.flush()
					for range 3 {
						mac.apply()
						mac.flush()
					}
					if st, err := os.Lstat(mac.abs(at.git + "/" + file)); err == nil && st.Mode()&os.ModeSymlink != 0 {
						t.Error("the link came without a yes")
					}
					if !slices.ContainsFunc(mac.s.Reviews(testNS), func(it ReviewItem) bool { return it.Path == at.git+"/"+file }) {
						t.Error("nobody is asked about the link")
					}
					mac.commitIn(at.in, "of Mac")
					if now, _ := mac.read("../marker.txt"); now != text {
						t.Errorf("git wrote into the file outside: %q", now)
					}
				})
			}
		}
	}
	t.Run("in a folder .GIT, which this disk takes for a .git", func(t *testing.T) {
		foldsNames(t)
		c := newCluster(t)
		mac, srv := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceMachine)
		srv.mkdir("new/.GIT/logs")
		srv.symlink("new/.GIT/logs/HEAD", "../../../../marker.txt")
		srv.flush()
		mac.apply()
		if st, err := os.Lstat(mac.abs("new/.GIT/logs/HEAD")); err == nil && st.Mode()&os.ModeSymlink != 0 {
			t.Error("the link came without a yes")
		}
		if len(mac.s.Reviews(testNS)) != 1 {
			t.Errorf("the Mac asks about %+v, want the link", mac.s.Reviews(testNS))
		}
	})
}

// asksOnce fails unless the one change that waits for the owner of d is that of path.
func (d *device) asksOnce(path string) {
	d.t.Helper()
	if waits := d.s.Reviews(testNS); len(waits) != 1 || waits[0].Path != path || waits[0].Entry != nil {
		d.t.Fatalf("%s asks about %+v, want one question about %s", d.name, waits, path)
	}
}

// A server takes a submodule away, or a linked worktree. All of it waits on the computer, as one question, and git works in it until then.
// With a yes all of it goes, and with a no all of it comes back to the server. A commit that the person makes meanwhile stays after a yes too.
func TestAServerRemovesASubmodule(t *testing.T) {
	for _, at := range subPlaces {
		for _, live := range []bool{false, true} { // the Mac then reads each commit of the server before the next one
			for _, answer := range []string{"yes", "no", "a commit, then yes"} {
				t.Run(fmt.Sprintf("%s, one after the other %v, %s", at.name, live, answer), func(t *testing.T) {
					t.Parallel()
					r := newSubRepo(t, contract.DeviceMachine, "Mac", at.in, true)
					mac, srv := r.devs[0], r.devs[1]
					id := mac.commitIn(at.in, "of Mac")
					mac.gitIn(at.in, "pack-refs", "--all") // its folders refs/heads and refs/tags are empty then
					r.settle()
					if live {
						srv.onCommit(func(contract.CommitRequest) error {
							_, _ = mac.s.Apply(testCtx(t), testNS)
							return nil
						})
					}
					whole := at.git
					if at.in == "wt/lib/sub" {
						whole = "proj/.git/worktrees/wt"
						srv.gitIn("proj", "worktree", "remove", "--force", "--force", "../wt")
					} else {
						srv.gitIn("proj", "rm", "-q", "-f", "lib/sub")
						srv.gitIn("proj", "commit", "-q", "-m", "no submodule")
						srv.rmRepo(at.git)
					}
					r.settle()
					mac.asksOnce(whole)
					if got := mac.gitIn(at.in, "rev-parse", "HEAD"); got != id {
						t.Errorf("the submodule on the Mac is at %s while the question waits, want %s", got, id)
					}
					mac.gitIn(at.in, "fsck", "--strict", "--no-dangling")
					if answer == "a commit, then yes" {
						id = mac.commitIn(at.in, "while the question waits")
						mac.flush()
						mac.asksOnce(whole)
					}
					decide := mac.s.AcceptReview
					switch answer {
					case "no":
						decide = mac.s.RejectReview
					case "yes": // the yes of the page is for exactly the delete that the person saw (trust.md §5.1)
						shown := mac.s.Reviews(testNS)[0]
						other := shown
						other.Stamp--
						if err := mac.s.AcceptReviewOf(testCtx(t), other); !contract.IsCode(err, contract.CodeConflict) {
							t.Errorf("a yes to another delete of %s: %v", whole, err)
						}
						decide = func(ctx context.Context, _, _ string) error { return mac.s.AcceptReviewOf(ctx, shown) }
					}
					if err := decide(testCtx(t), testNS, whole); err != nil {
						t.Fatal(err)
					}
					r.settle()
					mac.asksNobody()
					if answer != "yes" {
						r.keptIn(at.in, map[string]string{"Mac": id})
						return
					}
					for _, d := range r.devs {
						for _, p := range []string{at.git, at.in} {
							if d.exists(p) {
								t.Errorf("%s still has %q in %s", d.name, d.names(p), p)
							}
						}
					}
					for _, other := range subPlaces {
						if other.git != at.git {
							mac.gitIn(other.in, "rev-parse", "HEAD")
						}
					}
					mac.gitIn("proj", "fsck", "--no-dangling")
					r.rests()
				})
			}
		}
	}
	t.Run("added again before the answer", func(t *testing.T) {
		t.Parallel()
		r := newSubRepo(t, contract.DeviceMachine, "Mac", "proj/lib/sub", true)
		mac, srv := r.devs[0], r.devs[1]
		srv.gitIn("proj", "rm", "-q", "-f", "lib/sub")
		srv.gitIn("proj", "commit", "-q", "-m", "no submodule")
		srv.rmRepo("proj/.git/modules/lib/sub")
		r.settle()
		mac.asksOnce("proj/.git/modules/lib/sub")
		srv.gitIn("proj", "-c", "protocol.file.allow=always", "submodule", "add", "-q", mac.abs("../src"), "lib/sub")
		srv.gitIn("proj", "commit", "-q", "-m", "with it again")
		id := srv.commitIn("proj/lib/sub", "of the server")
		r.settleAll()
		r.keptIn("proj/lib/sub", map[string]string{"the server": id})
		if got := mac.gitIn("proj/lib/sub", "rev-parse", "HEAD"); got != id {
			t.Errorf("the submodule on the Mac is at %s, want %s", got, id)
		}
	})
}

// A device removes a linked worktree or only a folder, or renames the project, while another one commits in there. The repository stays, and
// so does the file .git by which git finds it from the folder: the commit is there for whoever looks, and `git worktree prune` takes nothing
// away (state.md §12.3). A warning names the folder.
func TestTheFolderOfACommitThatStaysFindsIt(t *testing.T) {
	for _, story := range []struct{ name, in string }{
		{"the worktree goes, a commit in its submodule", "wt/lib/sub"},
		{"the worktree goes, a commit in it", "wt"},
		{"the project is renamed, a commit in its submodule", "proj/lib/sub"},
		{"the project is renamed, a commit in it and in its submodule", "proj/lib/sub"},
		{"only the folder goes, a commit in the worktree", "wt"},
		{"only the folder goes, a commit in the submodule", "proj/lib/sub"},
	} {
		for first := range 2 {
			for _, who := range []string{"a laptop removes it", "a laptop removes it, a server commits", "a server removes it"} {
				for _, on := range []bool{true, false} {
					t.Run(fmt.Sprintf("%s, first %d, %s, on a branch %v", story.name, first, who, on), func(t *testing.T) {
						t.Parallel()
						in := story.in
						if in == "wt" {
							in = "wt/lib/sub"
						}
						kind := contract.DeviceMachine
						if who == "a laptop removes it" {
							kind = contract.DeviceLaptop
						}
						r := newSubRepo(t, kind, "Mac", in, on)
						goes, works := r.devs[0], r.devs[1]
						if who == "a server removes it" {
							goes, works = works, goes
						}
						if story.in == "wt" && !on {
							r.devs[0].gitIn("wt", "checkout", "-q", "--detach")
							r.settleAll()
						}
						if strings.Contains(story.name, "in it and") {
							works.commitIn("proj", "one before")
						}
						id := works.commitIn(story.in, "the new one")
						if strings.HasPrefix(story.name, "only") {
							if err := os.RemoveAll(goes.abs(story.in)); err != nil {
								t.Fatal(err)
							}
						} else if strings.HasPrefix(story.in, "wt") {
							goes.gitIn("proj", "worktree", "remove", "--force", "--force", "../wt")
						} else if err := os.Rename(goes.abs("proj"), goes.abs("renamed")); err != nil {
							t.Fatal(err)
						}
						[]*device{goes, works}[first].flush()
						r.settleAll()
						if !slices.ContainsFunc(append(goes.warnings(contract.WarnDeleteKept), works.warnings(contract.WarnDeleteKept)...), func(w contract.Warning) bool {
							return w.Details["path"] == story.in
						}) {
							t.Errorf("nobody says that work stayed in %s", story.in)
						}
						for _, look := range []string{"at once", "after a prune"} {
							for _, d := range r.devs {
								if top, err := d.tryGit(story.in, "rev-parse", "--show-toplevel"); err != nil || !strings.HasSuffix(top, "/"+story.in) {
									t.Errorf("%s, %s: git finds no repository in %s: %s", d.name, look, story.in, top)
								}
							}
							r.keptIn(story.in, map[string]string{works.name: id})
							for _, d := range r.devs {
								d.gitIn("proj", "worktree", "prune")
							}
							r.settleAll()
						}
					})
				}
			}
		}
	}
}

// git add runs in a linked worktree and holds the index.lock there. The index of another device waits for it, as in the .git around it.
func TestWorktreeWaitsForIndexLock(t *testing.T) {
	r := newSubRepo(t, contract.DeviceLaptop, "Mac", "proj/lib/sub", true)
	mac, oth := r.devs[0], r.devs[1]
	const entry = "proj/.git/worktrees/wt"
	before, _ := oth.read(entry + "/index")
	oth.write(entry+"/index.lock", "")
	mine := mac.commitIn("wt", "of Mac")
	mac.flush()
	oth.apply()
	if now, _ := oth.read(entry + "/index"); now != before {
		t.Error("the index of Mac came while git held its lock")
	}
	oth.remove(entry + "/index.lock")
	r.settle()
	r.keptIn("wt", map[string]string{"Mac": mine})
}

// A branch can have the name of a folder that stays on the computer: by a line of .lunafoldignore, or because it is one of those that every
// computer makes anew. That is a name of git's, and the branch is on every computer (state.md §10.1).
func TestABranchNamedLikeAFolderThatStays(t *testing.T) {
	for _, in := range []string{"proj", "proj/lib/sub"} {
		for _, branch := range []string{"build/windows", "venv/fix", "node_modules/up", "kubeconfig-new", "notes.swp"} {
			t.Run(in+", "+branch, func(t *testing.T) {
				t.Parallel()
				r := newSubRepo(t, contract.DeviceLaptop, "Mac", "proj/lib/sub", true)
				mac, oth := r.devs[0], r.devs[1]
				mac.write(".lunafoldignore", "build/\n")
				r.settle()
				mac.gitIn(in, "switch", "-q", "-c", branch)
				id := mac.commitIn(in, "of Mac")
				r.settle()
				if got, err := oth.tryGit(in, "rev-parse", "--verify", "refs/heads/"+branch); err != nil || got != id {
					t.Errorf("Other has the branch at %q (%v), want %s", got, err, id)
				}
				mac.write(in+"/build/out.txt", "made\n")
				mac.write(in+"/venv/x.txt", "made\n")
				r.settle()
				for _, p := range []string{"/build/out.txt", "/venv/x.txt"} {
					if oth.exists(in + p) {
						t.Errorf("%s came along", p)
					}
				}
				r.keptIn(in, map[string]string{"Mac": id})
			})
		}
	}
}

// So can a submodule, whose repository lies in a folder with its name.
func TestASubmoduleNamedLikeAFolderThatStays(t *testing.T) {
	for _, name := range []string{"venv", "build/tools"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newSubRepo(t, contract.DeviceLaptop, "Mac", "proj/lib/sub", true)
			mac, oth := r.devs[0], r.devs[1]
			mac.write(".lunafoldignore", "build/\nlogs/\n")
			r.settle()
			mac.gitIn("proj", "-c", "protocol.file.allow=always", "submodule", "add", "-q", "--name", name, mac.abs("../src"), "libs/py")
			mac.commitIn("proj", "with another submodule")
			ids := map[string]string{"Mac": mac.commitIn("proj/libs/py", "of Mac")}
			r.settle()
			ids["Other"] = oth.commitIn("proj/libs/py", "of Other")
			r.settle()
			r.keptIn("proj/libs/py", ids)
			if _, there := r.c.entry("proj/.git/logs/HEAD"); !there {
				t.Error("the line logs/ keeps git's own folder of that name here")
			}
		})
	}
}

// The names that count in a .git: the line that names one, the one that excludes everything, and what a system or an editor leaves there.
func TestRulesInsideGit(t *testing.T) {
	f := func(lines string) *frame { return (&frame{}).child(nil, []byte(lines), nil, "") }
	for _, c := range []struct {
		lines, path string
		dir, stays  bool
	}{
		{"build/\n", "shop/.git/refs/heads/build", true, false},
		{"**/build/\n", "shop/.git/logs/refs/heads/build", true, false},
		{"*.log\n", "shop/.git/refs/heads/fix.log", false, false},
		{"build/\n", "shop/build", true, true},
		{"build/\n", "shop/.git/build", true, false},
		{"logs/\nindex\n", "shop/.git/logs", true, false},
		{"logs/\nindex\n", "shop/.git/index", false, false},
		{".git/\n", "shop/.git", true, true},
		{"**/.git/lfs/\n", "shop/.git/lfs", true, true},
		{"/shop/.git/refs/heads/mine\n", "shop/.git/refs/heads/mine", false, true},
		{"**/.git/refs/stash\n", "shop/.git/refs/stash", false, true},
		{"*\n!shop/**\n", "shop/.git/refs/heads/main", false, false},
		{"*\n", "shop/.git/refs/heads/main", false, true},
		{"", "shop/.git/refs/heads/notes.swp", false, false},
		{"", "shop/.git/modules/lib/refs/heads/venv", true, false},
		{"", "shop/.git/modules/venv", true, false},
		{"", "shop/.git/worktrees/node_modules", true, false},
		{"", "shop/.git/refs/heads/kubeconfig-new", false, false},
		{"", "shop/.git/id_rsa", false, true},
		{"", "shop/.git/hooks", true, true},
		{"", "shop/.git/modules/.DS_Store", false, true},
		{"", "shop/.git/refs/.DS_Store", false, true},
		{"", "shop/.git/refs/heads/desktop.ini", false, true},
		{"", "shop/.git/refs/heads/main~", false, true},
		{"", "shop/.git/refs/heads/main.lock", false, true},
		{"", "shop/.git/COMMIT_EDITMSG.swp", false, true},
	} {
		if got := newRules(nil, true).decide(f(c.lines), c.path, c.dir).excluded; got != c.stays {
			t.Errorf("with %q, %s stays here: %t, want %t", c.lines, c.path, got, c.stays)
		}
	}
}
