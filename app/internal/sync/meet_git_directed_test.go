package sync

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A new linked worktree of a project with a committed .npmrc comes to another computer with that file (state.md §12.4).
func TestMeetNpmrcInANewWorktree(t *testing.T) {
	needsGit(t)
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) {
			c := newCluster(t)
			mac := c.device("Mac", contract.DeviceLaptop)
			mac.mkdir("proj")
			mac.gitIn("proj", "init", "-q", "-b", "main")
			mac.relativePaths("proj")
			mac.write("proj/.npmrc", "//registry/one\n")
			mac.gitIn("proj", "add", "-f", ".npmrc")
			mac.commitIn("proj", "base")
			oth := c.device("Other", kind)
			r := &repo{t: t, c: c, devs: []*device{mac, oth}}
			r.settleAll()
			mac.gitIn("proj", "worktree", "add", "-q", "-b", "side", "../wt")
			r.settleAll()
			rounds(3, mac, oth)
			for _, in := range []string{"proj", "wt"} {
				if out := oth.gitIn(in, "--no-optional-locks", "status", "--porcelain"); out != "" {
					t.Errorf("git says in %s on the other one: %q", in, out)
				}
			}
			late := c.device("Late", contract.DeviceLaptop)
			r.devs = append(r.devs, late)
			r.settleAll()
			if out := late.gitIn("wt", "--no-optional-locks", "status", "--porcelain"); out != "" {
				t.Errorf("git says in wt on a new computer: %q", out)
			}
			// what it does to a person: the next commit there takes the file out of the branch, and then out of the worktree of its maker
			oth.write("wt/work.txt", "work\n")
			oth.gitIn("wt", "add", "-A")
			oth.gitIn("wt", "commit", "-q", "-m", "work")
			r.settleAll()
			if out := mac.gitIn("wt", "ls-files", ".npmrc"); out == "" {
				t.Errorf("one commit on the other computer took .npmrc out of the branch side; in the worktree of its maker it is there: %v", mac.exists("wt/.npmrc"))
			}
		})
	}
}

// A computer leaves after a whole last sync, and the one that removed it has committed on the same branch. Its last commit is on a branch beside
// the other one on every machine, and nothing waits.
func TestMeetTheLastCommitBesideAnother(t *testing.T) {
	needsGit(t)
	for _, told := range []bool{true, false} {
		t.Run(map[bool]string{true: "told", false: "not told"}[told], func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := &aheadClock{Clock: contract.SystemClock}
			c.gitAuth = "dev_alpha"
			a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
			a.write("proj/a.txt", "one\n")
			a.gitIn("proj", "init", "-q", "-b", "main")
			a.commitIn("proj", "one")
			a.flush()
			old, srv := c.device("Old", contract.DeviceLaptop, withClock(clk)), c.device("Server", contract.DeviceMachine, withClock(clk))
			r := &repo{t: t, c: c, devs: []*device{a, old, srv}}
			r.settle()
			id := old.commitIn("proj", "the last work")
			old.flush()
			old.stop()
			if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
				t.Fatal(err)
			}
			c.signs.takeOff(a.id, old.id)
			if told {
				a.s.ListsChanged()
				srv.s.ListsChanged()
			}
			own := a.commitIn("proj", "own work")
			r.devs = []*device{a, srv}
			for i := range 24 {
				rounds(1, a, srv)
				time.Sleep(200 * time.Millisecond)
				if i == 8 || i == 16 {
					clk.by.Add(int64(7 * time.Hour))
				}
			}
			r.devs = append(r.devs, c.device("Late", contract.DeviceLaptop, withClock(clk)))
			rounds(4, r.devs...)
			for _, d := range r.devs {
				st := d.s.Status()[0]
				for name, id := range map[string]string{"the last work": id, "own work": own} {
					if out, err := d.tryGit("proj", "for-each-ref", "--contains", id, "--format=%(refname)"); err != nil || out == "" {
						t.Errorf("%s: no ref leads to %s (%v %.80s); %d changes wait", d.name, name, err, out, st.PendingUploads+st.PendingDownloads)
					}
				}
			}
			if t.Failed() {
				t.Log((&gitWorld{repo: r}).waits())
			}
		})
	}
}

// whole says which machines have a repository that git calls broken.
func wholeIn(in string, devs ...*device) (bad []string) {
	for _, d := range devs {
		if !d.exists(in + "/.git") {
			bad = append(bad, d.name+": no repository at "+in)
		} else if out, err := d.tryGit(in, "fsck", "--full", "--no-dangling", "--no-progress"); err != nil {
			bad = append(bad, fmt.Sprintf("%s: %.200s", d.name, out))
		}
	}
	return bad
}

// healsBy plays rounds until every repository at in is whole, and moves the clock. It says after which time it was.
func healsBy(t *testing.T, clk *aheadClock, in string, devs ...*device) (bad []string) {
	t.Helper()
	for _, more := range []time.Duration{0, 11 * time.Minute, 65 * time.Minute, 7 * time.Hour, 25 * time.Hour} {
		clk.by.Add(int64(more))
		for range 8 {
			rounds(1, devs...)
			time.Sleep(150 * time.Millisecond)
		}
		if bad = wholeIn(in, devs...); len(bad) == 0 {
			t.Logf("whole with the clock %v ahead", time.Duration(clk.by.Load()))
			return nil
		}
	}
	return bad
}

// A computer makes a clone, its first upload ends in the middle, and the hub's storage goes back to before it. Every machine gets a whole
// repository after that (state.md §18.11).
func TestMeetAHalfCloneAndAHubThatWentBack(t *testing.T) {
	needsGit(t)
	for at := range 5 {
		for _, lost := range []bool{false, true} {
			t.Run(fmt.Sprintf("commit %d, answer lost %v", at, lost), func(t *testing.T) {
				c := newCluster(t)
				c.ownList()
				clk := &aheadClock{Clock: contract.SystemClock}
				a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
				a.write("proj/a.txt", "one\n")
				a.gitIn("proj", "init", "-q", "-b", "main")
				a.commitIn("proj", "one")
				a.flush()
				b, srv := c.device("Beta", contract.DeviceLaptop, withClock(clk)), c.device("Server", contract.DeviceMachine, withClock(clk))
				r := &repo{t: t, c: c, devs: []*device{a, b, srv}}
				r.settle()
				yesterday := c.base.Copy()
				b.gitIn("proj", "clone", "-q", "--no-local", b.abs("proj"), "../cl")
				n := at
				var up []string
				b.onCommit(func(req contract.CommitRequest) error {
					if n--; n >= 0 {
						for _, ch := range req.Changes {
							up = append(up, ch.Path)
						}
						return nil
					} else if n == -1 && lost {
						_, _ = b.st.Storage.Commit(testCtx(t), testNS, req)
					}
					return contract.NewError(contract.CodeUnavailable, "the hub is away")
				})
				_, err := b.s.Flush(testCtx(t), testNS)
				b.onCommit(nil)
				t.Logf("the first upload: %v; %d paths were up: %.600q", err, len(up), up)
				c.base = yesterday
				for _, d := range r.devs {
					d.reconnects(c.base)
				}
				if bad := healsBy(t, clk, "cl", b, a, srv); len(bad) > 0 {
					t.Errorf("broken for good: %q", bad)
				}
				late := c.device("Late", contract.DeviceLaptop, withClock(clk))
				r.devs = append(r.devs, late)
				if bad := healsBy(t, clk, "cl", r.devs...); len(bad) > 0 {
					t.Errorf("broken for good, with a new computer: %q", bad)
				}
				if t.Failed() {
					t.Log((&gitWorld{repo: r}).waits())
				}
			})
		}
	}
}

// A computer's last sync ends in the middle, and it leaves. The one that removed it has committed on the same branch. What came of it is whole on
// every machine.
func TestMeetAHalfLastSync(t *testing.T) {
	needsGit(t)
	for at := range 7 {
		for _, pulled := range []bool{false, true} {
			t.Run(fmt.Sprintf("commit %d, pulled %v", at, pulled), func(t *testing.T) {
				c := newCluster(t)
				c.ownList()
				clk := &aheadClock{Clock: contract.SystemClock}
				c.gitAuth = "dev_alpha"
				a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
				a.write("proj/a.txt", "one\n")
				a.gitIn("proj", "init", "-q", "-b", "main")
				a.commitIn("proj", "one")
				a.flush()
				old, srv := c.device("Old", contract.DeviceLaptop, withClock(clk)), c.device("Server", contract.DeviceMachine, withClock(clk))
				r := &repo{t: t, c: c, devs: []*device{a, old, srv}}
				r.settle()
				old.write("proj/b.txt", "the first\n")
				old.commitIn("proj", "before the last work")
				old.flush()
				if pulled {
					a.apply()
					srv.apply()
				}
				old.write("proj/c.txt", "the last\n")
				old.commitIn("proj", "the last work")
				n := at
				old.onCommit(func(contract.CommitRequest) error {
					if n--; n >= 0 {
						return nil
					}
					return contract.NewError(contract.CodeUnavailable, "the lid is closed")
				})
				_, err := old.s.Flush(testCtx(t), testNS)
				t.Logf("the last sync: %v, %d commits of it were not sent", err, -n)
				old.onCommit(nil)
				old.stop()
				own := a.commitIn("proj", "own work")
				if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
					t.Fatal(err)
				}
				c.signs.takeOff(a.id, old.id)
				a.s.ListsChanged()
				srv.s.ListsChanged()
				r.devs = []*device{a, srv}
				if bad := healsBy(t, clk, "proj", r.devs...); len(bad) > 0 {
					t.Errorf("broken for good: %q", bad)
				}
				late := c.device("Late", contract.DeviceLaptop, withClock(clk))
				r.devs = append(r.devs, late)
				if bad := healsBy(t, clk, "proj", r.devs...); len(bad) > 0 {
					t.Errorf("broken for good, with a new computer: %q", bad)
				}
				for _, d := range r.devs {
					if out, err := d.tryGit("proj", "for-each-ref", "--contains", own, "--format=%(refname)"); err != nil || out == "" {
						t.Errorf("%s: no ref leads to the own work (%v %.80s)", d.name, err, out)
					}
				}
				if t.Failed() {
					t.Log((&gitWorld{repo: r}).waits())
				}
			})
		}
	}
}

// Objects of a computer that leaves come to the one that removed it only after it has looked once at what to sign again. When does a third
// machine have them?
func TestMeetObjectsThatCameLate(t *testing.T) {
	needsGit(t)
	for fails := range 4 {
		t.Run(fmt.Sprintf("%d fetches fail", fails), func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := &aheadClock{Clock: contract.SystemClock}
			c.gitAuth = "dev_alpha"
			a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
			a.write("proj/a.txt", "one\n")
			a.gitIn("proj", "init", "-q", "-b", "main")
			a.commitIn("proj", "one")
			a.flush()
			old, srv := c.device("Old", contract.DeviceLaptop, withClock(clk)), c.device("Server", contract.DeviceMachine, withClock(clk))
			r := &repo{t: t, c: c, devs: []*device{a, old, srv}}
			r.settle()
			for i := range 3 {
				old.write(fmt.Sprintf("proj/b%d.txt", i), fmt.Sprintf("text %d\n", i))
				old.commitIn("proj", fmt.Sprint("work ", i))
			}
			old.flush()
			old.stop()
			fail := func() { a.st.FailNext("GetBlob", contract.NewError(contract.CodeUnavailable, "the hub is away")) }
			if fails > 0 {
				fail()
				_, _ = a.s.Apply(testCtx(t), testNS)
			}
			if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
				t.Fatal(err)
			}
			c.signs.takeOff(a.id, old.id)
			a.s.ListsChanged()
			srv.s.ListsChanged()
			for range fails {
				fail()
				_, _ = a.s.Apply(testCtx(t), testNS)
				_, _ = a.s.Flush(testCtx(t), testNS)
			}
			r.devs = []*device{a, srv}
			if bad := healsBy(t, clk, "proj", r.devs...); len(bad) > 0 {
				t.Errorf("broken for good: %q", bad)
			}
			if by := time.Duration(clk.by.Load()); by > 0 {
				t.Errorf("a third machine had a broken repository for %v", by)
			}
		})
	}
}

// Another computer commits on a branch that this one has in packed-refs alone, and git packs the refs here once more in the middle of a sync. At
// rest both have the new commit.
func TestMeetAPackedBranchThatMoved(t *testing.T) {
	needsGit(t)
	for v := range 32 {
		t.Run(fmt.Sprintf("gc %v, fetch fails %v, feed expired %v, own commit of a third %v, packed on both %v", v&1 > 0, v&2 > 0, v&4 > 0, v&8 > 0, v&16 > 0), func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := &aheadClock{Clock: contract.SystemClock}
			c.gitAuth = "dev_other"
			a := c.device("Mac", contract.DeviceLaptop, withClock(clk))
			a.write("proj/a.txt", "one\n")
			a.gitIn("proj", "init", "-q", "-b", "main")
			a.commitIn("proj", "one")
			a.flush()
			o, third := c.device("Other", contract.DeviceLaptop, withClock(clk)), c.device("Third", contract.DeviceLaptop, withClock(clk))
			r := &repo{t: t, c: c, devs: []*device{a, o, third}}
			r.settle()
			o.gitIn("proj", "pack-refs", "--all")
			if v&16 > 0 {
				a.gitIn("proj", "pack-refs", "--all")
			}
			a.write("proj/b.txt", "two\n")
			id := a.commitIn("proj", "two")
			away := contract.NewError(contract.CodeUnavailable, "the hub is away")
			a.flush()
			if v&8 > 0 {
				third.write("proj/c.txt", "three\n")
				third.commitIn("proj", "three")
			}
			if o.write("x.txt", "x\n"); v&1 > 0 {
				done := false
				o.onCommit(func(contract.CommitRequest) error {
					if !done {
						done = true
						o.gitIn("proj", "gc", "-q", "--prune=now")
					}
					return nil
				})
			}
			_, _ = o.s.Flush(testCtx(t), testNS)
			o.onCommit(nil)
			if v&2 > 0 {
				o.st.FailNext("GetBlob", away)
				_, _ = o.s.Apply(testCtx(t), testNS)
			}
			if v&4 > 0 {
				o.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "too old"))
				_, _ = o.s.Apply(testCtx(t), testNS)
			}
			for _, more := range []time.Duration{0, 65 * time.Minute, 7 * time.Hour} {
				clk.by.Add(int64(more))
				for range 6 {
					for _, d := range r.devs {
						_, _ = d.s.Flush(testCtx(t), testNS)
						_, _ = d.s.Apply(testCtx(t), testNS)
					}
				}
			}
			for _, d := range r.devs {
				if at := strings.TrimSpace(d.gitIn("proj", "rev-parse", "refs/heads/main")); at != id {
					t.Errorf("%s has main at %.8s, and the commit of Mac is %.8s", d.name, at, id)
				}
			}
		})
	}
}
