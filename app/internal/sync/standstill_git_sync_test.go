package sync

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// takesNothingOut fails when the next commit in dir, or one of the commits ids, takes a file out that another commit brought.
func (r *repo) takesNothingOut(dir string, ids map[string]string) {
	r.t.Helper()
	for _, d := range r.devs {
		if out := d.gitIn(dir, "diff", "--cached", "--name-only", "--diff-filter=D"); out != "" {
			r.t.Errorf("%s: the next commit takes out %q", d.name, out)
		}
		for by, id := range ids {
			if out := d.gitIn(dir, "show", "--format=", "--name-only", "--diff-filter=D", id); out != "" {
				r.t.Errorf("%s: the commit of %s takes out %q", d.name, by, out)
			}
		}
	}
}

// Both commit while the command runs, after a `git status` elsewhere wrote the index. The hub gets the objects of the command's commit and
// no name for it, so that nobody has half of it. Nobody's commit is lost in the end, and none takes the work of the other out.
func TestBothCommitWhileACommandRuns(t *testing.T) {
	needsGit(t)
	for _, auth := range []string{"Mac", "Runs"} {
		for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for _, restart := range []bool{false, true} {
				name := string(kind) + ", the authority is " + auth
				if restart {
					name += ", with a restart"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					r, a, b, cmd := jobPair(t, kind)
					a.write("proj/metrics.json", "{}\n")
					a.gitIn("proj", "init", "-q", "-b", "main")
					a.commitIn("proj", "base")
					r.settle()
					r.c.mu.Lock()
					r.c.gitAuth = "dev_" + strings.ToLower(auth)
					r.c.mu.Unlock()
					cmd.begin("proj")

					a.setMtime("proj/metrics.json", time.Now().Add(-time.Hour))
					a.gitIn("proj", "status")
					a.flush()
					b.apply()
					b.write("proj/metrics.json", `{"loss": 1}`)
					ids := map[string]string{"Runs": b.commitIn("proj", "result")}
					b.flush()
					a.apply()
					if _, there := r.c.entry("proj/" + objectPath(ids["Runs"])); !there {
						t.Error("the hub has no object of the command's commit")
					}
					if got := a.gitIn("proj", "rev-parse", "main"); got == ids["Runs"] {
						t.Error("the branch went up although the index waits")
					}
					ids["Mac"] = a.commitIn("proj", "theirs")
					a.flush()
					was := b.looks("proj")
					for range 3 {
						b.apply()
						b.flush()
					}
					if restart {
						b.restart()
						b.flush()
					}
					b.looksLike("proj", was)
					if got := b.gitIn("proj", "rev-parse", "main"); got != ids["Runs"] {
						t.Errorf("under the command main went to %s", got)
					}

					cmd.end("proj")
					r.settleAll()
					r.keptIn("proj", ids)
					r.takesNothingOut("proj", ids)
					same(t, "", a, b)
					has(t, "proj", []string{"result\n", "theirs\n", `{"loss": 1}`}, a, b)
				})
			}
		}
	}
}

// The same in a submodule, whose repository lies in the .git of the project: what waits in one .git of the project holds the names of all.
func TestBothCommitInASubmoduleWhileACommandRuns(t *testing.T) {
	needsGit(t)
	for _, auth := range []string{"Mac", "Other"} {
		for _, at := range subPlaces {
			t.Run(at.name+", the authority is "+auth, func(t *testing.T) {
				t.Parallel()
				r := newSubRepo(t, contract.DeviceMachine, auth, at.in, true)
				a, b := r.devs[0], r.devs[1]
				cmd := runs(b)
				cmd.begin(at.in)
				was := b.looks("proj")
				ids := map[string]string{"Mac": a.commitIn(at.in, "theirs")}
				a.flush()
				b.apply()
				b.looksLike("proj", was)
				if w := b.s.WaitsIn(testNS, "proj"); w == "" {
					t.Error("nothing of the project waits")
				}
				ids["Other"] = b.commitIn(at.in, "result")
				b.flush()
				if _, there := r.c.entry(at.git + strings.TrimPrefix(objectPath(ids["Other"]), ".git")); !there {
					t.Error("the hub has no object of the command's commit")
				}
				a.apply()
				if got := a.gitIn(at.in, "rev-parse", "main"); got != ids["Mac"] {
					t.Errorf("elsewhere main went to %s", got)
				}
				cmd.end(at.in)
				r.settleAll()
				r.keptIn(at.in, ids)
				r.takesNothingOut(at.in, ids)
				same(t, "", a, b)
			})
		}
	}
}

// Another device's index comes between the branch and the index that one commit of this device wrote. The index goes all the same: beside
// the old one the branch would be a commit that the next one there takes back.
func TestTheIndexFollowsItsBranchWhileACommandRuns(t *testing.T) {
	needsGit(t)
	index := func(req contract.CommitRequest) bool {
		return slices.ContainsFunc(req.Changes, func(ch contract.Change) bool { return ch.Path == "proj/.git/index" })
	}
	for _, how := range []string{"at once", "in two rounds", "after a restart"} {
		for _, auth := range []string{"Mac", "Runs"} {
			t.Run(how+", the authority is "+auth, func(t *testing.T) {
				t.Parallel()
				r, a, b, cmd := jobPair(t, contract.DeviceMachine)
				a.mkdir("proj")
				a.gitIn("proj", "init", "-q", "-b", "main")
				a.commitIn("proj", "base")
				r.settle()
				r.c.mu.Lock()
				r.c.gitAuth = "dev_" + strings.ToLower(auth)
				r.c.mu.Unlock()
				cmd.begin("proj")
				a.setMtime("proj/base.txt", time.Now().Add(-time.Hour))
				a.gitIn("proj", "status")
				id, met := b.commitIn("proj", "result"), false
				b.onCommit(func(req contract.CommitRequest) error {
					if met || !index(req) {
						return nil
					}
					met = true
					a.flush()
					if how != "at once" {
						return contract.NewError(contract.CodeUnavailable, "the line is cut")
					}
					return nil
				})
				_, _ = b.s.Flush(testCtx(t), testNS)
				if !met {
					t.Fatal("the index never went")
				}
				b.apply()
				if how == "after a restart" {
					b.restart()
				}
				b.flush()
				a.apply()
				for _, d := range r.devs {
					if got := d.gitIn("proj", "rev-parse", "HEAD"); got != id {
						t.Errorf("%s: HEAD is %s, want %s", d.name, got, id)
					}
				}
				r.takesNothingOut("proj", nil)
				cmd.end("proj")
				r.settleAll()
				r.keptIn("proj", map[string]string{"Runs": id})
				r.takesNothingOut("proj", nil)
				same(t, "", a, b)
			})
		}
	}
}

// Somebody only looked at the project elsewhere, with git status. Its index waits like everything, and nobody is told of a change or a commit
// that waits: there is none.
func TestALookElsewhereIsNoNews(t *testing.T) {
	needsGit(t)
	r, a, b, cmd := jobPair(t, contract.DeviceMachine)
	a.mkdir("proj")
	a.gitIn("proj", "init", "-q", "-b", "main")
	a.commitIn("proj", "base")
	r.settle()
	cmd.begin("proj")
	a.setMtime("proj/base.txt", time.Now().Add(-time.Hour))
	a.gitIn("proj", "status")
	a.flush()
	b.apply()
	b.waitsFor("proj/.git/index")
	if got := b.s.WaitingIn(testNS, "proj"); got != nil || b.s.WaitsIn(testNS, "proj") != "" {
		t.Errorf("it says that %q waits", got)
	}
	id := a.commitIn("proj", "next")
	a.flush()
	b.apply()
	if got := b.s.WaitsIn(testNS, "proj"); got == "" {
		t.Error("a commit waits, and it says nothing")
	}
	cmd.end("proj")
	r.settleAll()
	r.keptIn("proj", map[string]string{"Mac": id})
	r.takesNothingOut("proj", nil)
	same(t, "", a, b)
}

// What git packed at once goes up as ever when nothing waits.
func TestAPackedCommitGoesWhileACommandRuns(t *testing.T) {
	needsGit(t)
	t.Parallel()
	r, a, b, cmd := jobPair(t, contract.DeviceMachine)
	a.mkdir("proj")
	a.gitIn("proj", "init", "-q", "-b", "main")
	a.commitIn("proj", "base")
	r.settle()
	cmd.begin("proj")
	id := b.commitIn("proj", "result")
	b.gitIn("proj", "gc", "-q")
	b.flush()
	a.apply()
	if got := a.gitIn("proj", "rev-parse", "main"); got != id {
		t.Errorf("elsewhere main is %s, want %s", got, id)
	}
	a.gitIn("proj", "fsck", "--strict")
	a.mustRead("proj/result.txt", "result\n")
	b.waitsFor()
}

// `git gc` packs what a branch needs that waits here. The sync looks at it now and then, and does not ask the hub again and again.
func TestGitCleansUpWhileABranchWaits(t *testing.T) {
	needsGit(t)
	t.Parallel()
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	rig := newRetryRigIn(t, c, "Runs", contract.DeviceMachine)
	b := rig.d
	r := &repo{t: t, c: c, devs: []*device{a, b}}
	c.gitAuth = "dev_mac"
	a.mkdir("proj")
	a.gitIn("proj", "init", "-q", "-b", "main")
	a.commitIn("proj", "base")
	a.flush()
	b.apply()
	cmd := runs(b)
	rig.e = b.s.engine(testNS)
	cmd.begin("proj")
	ids := map[string]string{"Mac": a.commitIn("proj", "theirs")}
	a.flush()
	b.apply()
	ids["Runs"] = b.commitIn("proj", "result")
	b.gitIn("proj", "gc", "-q")
	b.flush()
	rig.advance(2*time.Minute, time.Second)
	n := 0
	b.st.mu.Lock()
	b.st.onAsk = func() error { b.st.mu.Lock(); defer b.st.mu.Unlock(); n++; return nil }
	b.st.mu.Unlock()
	rig.advance(10*time.Minute, time.Second)
	b.st.mu.Lock()
	b.st.onAsk = nil
	asked := n
	b.st.mu.Unlock()
	if asked > 20 {
		t.Errorf("%d requests in ten minutes", asked)
	}
	cmd.end("proj")
	b.apply()
	for range 4 {
		rig.advance(3*time.Minute, 10*time.Second)
		for _, d := range r.devs {
			d.flush()
			d.apply()
		}
	}
	for by, id := range ids {
		for _, d := range r.devs {
			if out, err := d.tryGit("proj", "for-each-ref", "--contains", id, "--format=%(refname)"); err != nil || out == "" {
				t.Errorf("%s: nothing leads to the commit of %s (%v)", d.name, by, err)
			}
		}
	}
	for _, d := range r.devs {
		d.gitIn("proj", "fsck", "--strict", "--no-dangling")
	}
	r.takesNothingOut("proj", ids)
	same(t, "", a, b)
}

// Another device's version reaches the hub between the last look at it and the commit from here. It waits like the others: no copy and no
// second try over it while the command runs, also when this device is git's authority. Both texts are there after the end.
func TestAnotherDeviceComesRightBeforeTheCommit(t *testing.T) {
	needsGit(t)
	for _, what := range []string{"both edit", "both make a file", "it is deleted here", "both commit"} {
		for _, auth := range []string{"Mac", "Runs"} {
			t.Run(what+", the authority is "+auth, func(t *testing.T) {
				t.Parallel()
				r, a, b, cmd := jobPair(t, contract.DeviceMachine)
				a.write("proj/f.txt", "base\n")
				a.gitIn("proj", "init", "-q", "-b", "main")
				a.commitIn("proj", "base")
				r.settle()
				r.c.mu.Lock()
				r.c.gitAuth = "dev_" + strings.ToLower(auth)
				r.c.mu.Unlock()
				cmd.begin("proj")

				p, texts, ids, met := "proj/f.txt", []string{"theirs\n", "ours\n"}, map[string]string{}, false
				switch what {
				case "both make a file":
					p = "proj/new.txt"
				case "it is deleted here":
					texts = texts[:1]
				case "both commit":
					p = "proj/.git/refs/heads/main"
				}
				b.onCommit(func(req contract.CommitRequest) error {
					if met || !slices.ContainsFunc(req.Changes, func(ch contract.Change) bool { return ch.Path == p }) {
						return nil
					}
					met = true
					if what == "both commit" {
						ids["Mac"] = a.commitIn("proj", "theirs")
					} else {
						a.write(p, "theirs\n")
					}
					a.flush()
					return nil
				})
				switch what {
				case "both commit":
					ids["Runs"] = b.commitIn("proj", "ours")
				case "it is deleted here":
					b.remove(p)
				default:
					b.write(p, "ours\n")
				}
				was := b.looks("proj")
				for range 3 {
					b.flush()
					b.apply()
				}
				if !met {
					t.Fatal("the change never went")
				}
				b.looksLike("proj", was)
				if w := b.s.WaitsIn(testNS, "proj"); w == "" {
					t.Error("nothing waits")
				}
				a.apply()
				if what == "both commit" {
					if got := a.gitIn("proj", "rev-parse", "main"); got != ids["Mac"] {
						t.Errorf("elsewhere main went to %s", got)
					}
				} else {
					a.mustRead(p, "theirs\n")
				}
				cmd.end("proj")
				r.settleAll()
				r.keptIn("proj", ids)
				r.takesNothingOut("proj", ids)
				same(t, "", a, b)
				has(t, "proj", texts, a, b)
			})
		}
	}
}
