package sync

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// looksOnly is what a mere look at the repository does to its index: git status writes it anew for a file whose time moved.
func (d *device) looksOnly() {
	d.t.Helper()
	before, _ := d.read(".git/index")
	d.setMtime("base.txt", time.Now().Add(-time.Duration(len(d.name))*time.Hour))
	d.git("status")
	if now, _ := d.read(".git/index"); now == before {
		d.t.Fatal("git status left the index as it was")
	}
}

// An index goes with what is checked out (state.md §12.3). So the one of a mere look never takes the place of the one of a commit: the
// next commit there would take out the files of that one. Not while the other device's branch is still on its way to this disk, not
// while git has the branch from here in packed-refs alone, and not when somebody commits while the other index is on its way. And a branch
// that loses takes its index along, also when the other one's index was here before.
func TestALookNeverBeatsACommit(t *testing.T) {
	for _, how := range []string{"their branch still comes", "their branch still comes, and both committed", "packed once more", "a commit while their index comes",
		"a commit that went up before their index comes", "their index was here before their branch"} {
		for _, auth := range []string{"mac", "runs"} {
			for _, runsHere := range []bool{false, true} {
				t.Run(how+", the authority is "+auth+map[bool]string{true: ", with a command"}[runsHere], func(t *testing.T) {
					r := newRepoWith(t, auth, []deviceOption{onlyFlushes}, "Mac", "Runs")
					a, b := r.devs[0], r.devs[1]
					end := func() {}
					if runsHere {
						cmd := runs(b)
						cmd.begin("")
						end = func() { cmd.end("") }
					}
					ids := map[string]string{"Mac, first": r.base}
					switch how {
					case "their branch still comes", "their branch still comes, and both committed":
						// git here works at the moment when they come, so they wait, and this one's index goes before they are here.
						if how != "their branch still comes" {
							ids["Runs"] = b.commit("mine")
						}
						b.looksOnly()
						ids["Mac"] = a.commit("theirs")
						a.flush()
						if runsHere {
							b.apply()
						}
						end()
						b.write(".git/index.lock", "")
						b.apply()
						b.remove(".git/index.lock")
						b.flush()
					case "packed once more":
						a.looksOnly()
						ids["Runs"] = b.commit("mine")
						b.git("pack-refs", "--all")
						n := 0
						b.onMissingCheck(func() {
							if n < 1 && b.exists(".git/refs/heads/main") {
								n++
								if out, err := b.tryGit("", "pack-refs", "--all"); err != nil {
									t.Errorf("pack-refs: %v %s", err, out)
								}
								a.flush()
							}
						})
						b.flush()
						if n == 0 {
							t.Fatal("git packed only once")
						}
						end()
						b.flush()
					case "a commit while their index comes":
						b.looksOnly()
						ids["Mac"] = a.commit("theirs")
						a.flush()
						index, _ := a.read(".git/index")
						sha := digestBytes([]byte(index)).Chunks[0].SHA256
						b.onGetBlob(func(got string) error {
							if got == sha && ids["Runs"] == "" && (runsHere || b.exists(".git/lunafold-conflicts")) {
								ids["Runs"] = b.commitIn("", "mine")
							}
							return nil
						})
						if runsHere {
							b.apply()
						}
						end()
						b.flush()
						b.flush()
						if b.onGetBlob(nil); ids["Runs"] == "" {
							t.Fatal("their index never came")
						}
					case "a commit that went up before their index comes":
						b.looksOnly()
						ids["Mac"] = a.commit("theirs")
						a.flush()
						b.onCommit(func(req contract.CommitRequest) error {
							if slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Path == ".git/index" }) {
								b.write(".git/index.lock", "") // git works here from this moment on, so their index waits
							}
							return nil
						})
						if runsHere {
							b.apply()
						}
						end()
						b.flush()
						b.apply()
						b.onCommit(nil)
						theirs, _ := a.read(".git/index")
						if now, _ := b.read(".git/index"); now == theirs || !b.exists(".git/index.lock") || !b.exists(".git/lunafold-conflicts") || b.git("rev-parse", "main") != ids["Mac"] {
							t.Fatal("their index is here, or their commit is not")
						}
						b.remove(".git/index.lock")
						ids["Runs"] = b.commitIn("", "mine")
						b.flush()
					case "their index was here before their branch":
						b.write("mine.txt", "mine\n")
						b.git("add", "mine.txt")
						tree := b.git("write-tree")
						b.flush()
						a.apply()
						a.git("rm", "-q", "--cached", "mine.txt")
						ids["Mac"] = a.commit("theirs")
						ids["Runs"] = b.git("commit-tree", tree, "-p", r.base, "-m", "mine")
						b.git("update-ref", "refs/heads/main", ids["Runs"])
						b.flush()
						end()
						a.flush()
					}
					r.settle()
					r.keptIn("", ids)
					r.takesNothingOut("", ids)
					same(t, "", a, b)
				})
			}
		}
	}
}

// git packs the branches once more between the look at the disk and the send. A commit stays on its branch, with and without a command that
// keeps the files.
func TestACommitThatGitPacksTwice(t *testing.T) {
	for _, how := range []string{"no command", "a command runs", "a command runs, and the other one committed too"} {
		t.Run(how, func(t *testing.T) {
			r := newRepoWith(t, "mac", []deviceOption{onlyFlushes}, "Mac", "Runs")
			a, b := r.devs[0], r.devs[1]
			end := func() {}
			if how != "no command" {
				cmd := runs(b)
				cmd.begin("")
				end = func() { cmd.end("") }
			}
			ids := map[string]string{}
			if strings.HasSuffix(how, "too") {
				ids["Mac"] = a.commit("theirs")
			}
			ids["Runs"] = b.commit("mine")
			b.git("pack-refs", "--all")
			n := 0
			b.onMissingCheck(func() {
				if n < 1 && b.exists(".git/refs/heads/main") {
					n++
					if out, err := b.tryGit("", "pack-refs", "--all"); err != nil {
						t.Errorf("pack-refs: %v %s", err, out)
					}
				}
			})
			b.flush()
			if n == 0 {
				t.Fatal("git packed only once")
			}
			a.flush()
			b.flush()
			b.apply()
			if id := b.git("rev-parse", "main"); id != ids["Runs"] {
				t.Errorf("main went to %s under the person who committed %s", id, ids["Runs"])
			}
			end()
			r.settle()
			r.keptIn("", ids)
			r.takesNothingOut("", ids)
			same(t, "", a, b)
		})
	}
}
