package sync

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A new linked worktree of a project with a committed .npmrc comes to another computer with that file (state.md §12.4).
func TestGitListedFilesInANewWorktree(t *testing.T) {
	for how, kind := range map[string]contract.DeviceKind{"-b side, a computer": contract.DeviceLaptop, "-b side, a server": contract.DeviceMachine, "--detach, a server": contract.DeviceMachine} {
		t.Run(how, func(t *testing.T) {
			needsGit(t)
			c := newCluster(t)
			mac := c.device("Mac", contract.DeviceLaptop)
			mac.mkdir("proj")
			mac.gitIn("proj", "init", "-q", "-b", "main")
			mac.relativePaths("proj")
			mac.write("proj/"+npmrc, "//registry/one\n")
			mac.gitIn("proj", "add", "-f", npmrc)
			mac.commitIn("proj", "base")
			oth := c.device("Other", kind)
			r := &repo{t: t, c: c, devs: []*device{mac, oth}}
			r.settleAll()
			as, _, _ := strings.Cut(how, ",")
			mac.gitIn("proj", append(append([]string{"worktree", "add", "-q"}, strings.Fields(as)...), "../wt")...)
			r.settleAll()
			r.devs = append(r.devs, c.device("Late", contract.DeviceLaptop))
			r.settleAll()
			for _, d := range r.devs {
				for _, in := range []string{"proj", "wt"} {
					if out := d.gitIn(in, "--no-optional-locks", "status", "--porcelain"); out != "" {
						t.Errorf("git says in %s on %s: %q", in, d.name, out)
					}
				}
			}
			oth.write("wt/work.txt", "work\n")
			oth.gitIn("wt", "add", "-A")
			oth.gitIn("wt", "commit", "-q", "-m", "work")
			r.settleAll()
			for _, d := range r.devs {
				d.mustRead("wt/"+npmrc, "//registry/one\n")
				if d.gitIn("wt", "ls-files", npmrc) == "" {
					t.Errorf("the commit took the file out of the branch on %s", d.name)
				}
			}
		})
	}
}

// wholeWith plays rounds and wants every repository at in to be whole on each machine, with each of commits in it. It moves the clock by no more than
// the time that a branch waits for its commit (gitLockMaxWaitMs): a walk that waits an hour does not count.
func wholeWith(t *testing.T, clk *aheadClock, in string, commits []string, devs ...*device) {
	t.Helper()
	var bad []string
	for range 2 {
		for range 8 {
			rounds(1, devs...)
			time.Sleep(100 * time.Millisecond)
		}
		bad = nil
		for _, d := range devs {
			if !d.exists(in + "/.git") {
				bad = append(bad, d.name+": no repository")
			} else if out, err := d.tryGit(in, "fsck", "--full", "--no-dangling", "--no-progress"); err != nil {
				bad = append(bad, fmt.Sprintf("%s: %.300s", d.name, out))
			}
			for _, id := range commits {
				if out, err := d.tryGit(in, "for-each-ref", "--contains", id, "--format=%(refname)"); err != nil || out == "" {
					bad = append(bad, fmt.Sprintf("%s: no ref leads to %s (%v %.120s)", d.name, id, err, out))
				}
			}
		}
		clk.by.Add(int64((contract.GitLockMaxWaitMs + 60_000) * time.Millisecond))
	}
	if len(bad) > 0 {
		t.Errorf("not whole: %q", bad)
	}
}

// The last commit of a computer that was removed gets a branch, and the computer that removed it was in the middle of a git command when it read that
// commit. The branch goes up with its commit, signed by who is still on the list (state.md §18.11).
func TestGitLastCommitOfARemovedComputerGoesWithItsBranch(t *testing.T) {
	needsGit(t)
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := &aheadClock{Clock: contract.SystemClock}
			c.gitAuth = "dev_alpha"
			a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
			a.write("proj/a.txt", "one\n")
			a.gitIn("proj", "init", "-q", "-b", "main")
			a.commitIn("proj", "one")
			a.flush()
			old, third := c.device("Old", contract.DeviceLaptop, withClock(clk)), c.device("Third", kind, withClock(clk))
			r := &repo{t: t, c: c, devs: []*device{a, old, third}}
			r.settle()
			last := old.commitIn("proj", "the last work")
			old.flush()
			old.stop()
			own := a.commitIn("proj", "own work")
			if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
				t.Fatal(err)
			}
			c.signs.takeOff(a.id, old.id)
			a.s.ListsChanged()
			third.s.ListsChanged()
			a.write("proj/.git/index.lock", "")
			_, _ = a.s.Flush(testCtx(t), testNS)
			a.remove("proj/.git/index.lock")
			r.devs = []*device{a, third}
			wholeWith(t, clk, "proj", []string{last, own}, r.devs...)
			r.devs = append(r.devs, c.device("Late", contract.DeviceLaptop, withClock(clk)))
			wholeWith(t, clk, "proj", []string{last, own}, r.devs...)
			if t.Failed() {
				t.Log((&gitWorld{repo: r}).waits())
			}
		})
	}
}

// A computer makes a clone, the answer to a commit of its first upload is lost, and the hub's storage goes back to before it. Every machine gets a
// whole repository after that (state.md §18.11).
func TestGitHalfACloneAndAHubThatWentBack(t *testing.T) {
	needsGit(t)
	for at := range 4 {
		for _, others := range []int{0, 1, 4} {
			t.Run(fmt.Sprintf("commit %d, %d of others", at, others), func(t *testing.T) {
				c := newCluster(t)
				c.ownList()
				clk := &aheadClock{Clock: contract.SystemClock}
				a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
				a.write("proj/a.txt", "one\n")
				a.gitIn("proj", "init", "-q", "-b", "main")
				id := a.commitIn("proj", "one")
				a.flush()
				b, srv := c.device("Beta", contract.DeviceLaptop, withClock(clk)), c.device("Server", contract.DeviceMachine, withClock(clk))
				r := &repo{t: t, c: c, devs: []*device{a, b, srv}}
				r.settle()
				yesterday := c.base.Copy()
				b.gitIn("proj", "clone", "-q", "--no-local", b.abs("proj"), "../cl")
				n := at
				b.onCommit(func(req contract.CommitRequest) error {
					if n--; n != -1 {
						return nil
					}
					_, _ = b.st.Storage.Commit(testCtx(t), testNS, req)
					return contract.NewError(contract.CodeUnavailable, "the answer was lost")
				})
				_, _ = b.s.Flush(testCtx(t), testNS)
				b.onCommit(nil)
				c.base = yesterday // with the pieces of that time
				for _, d := range r.devs {
					d.reconnects(c.base)
				}
				for i := range others {
					srv.write(fmt.Sprintf("notes/%d.txt", i), "text\n")
					srv.flush()
				}
				wholeWith(t, clk, "cl", []string{id}, r.devs...)
				r.devs = append(r.devs, c.device("Late", contract.DeviceLaptop, withClock(clk)))
				wholeWith(t, clk, "cl", []string{id}, r.devs...)
				if t.Failed() {
					t.Log((&gitWorld{repo: r}).waits())
				}
			})
		}
	}
}
