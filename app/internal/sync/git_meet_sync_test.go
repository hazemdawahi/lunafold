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
	for how, kind := range map[string]contract.DeviceKind{"-b side, a computer": contract.DeviceLaptop, "-b side, a server": contract.DeviceMachine, "--detach, a server": contract.DeviceMachine,
		"-b side, a server makes it": contract.DeviceMachine} {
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
			by := mac
			if strings.HasSuffix(how, "makes it") {
				by = oth
			}
			by.gitIn("proj", append(append([]string{"worktree", "add", "-q"}, strings.Fields(as)...), "../wt")...)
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

// What says where the folder of a worktree is can come after the index of it. The files that git tracks are made once the last of it is there,
// and not once more when somebody deleted one since.
func TestGitListedFilesInAWorktreeThatComesInPieces(t *testing.T) {
	for _, late := range []string{"wt/.git", "proj/.git/worktrees/wt/gitdir", "proj/.git/worktrees/wt/HEAD"} {
		for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			t.Run(baseOf(late)+" comes last, "+string(kind), func(t *testing.T) {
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
				oth.lie(func(l *lies) { l.instead[late] = shown{} })
				mac.gitIn("proj", "worktree", "add", "-q", "-b", "side", "../wt")
				mac.flush()
				oth.apply()
				if oth.exists(late) || oth.exists("proj/.git/worktrees/wt/index") == (baseOf(late) == "gitdir") { // without its gitdir nothing of an entry lands (leadsAway)
					t.Fatalf("%s is there, or the index is not", late)
				}
				oth.truth()
				oth.relists()
				r.settleAll()
				oth.mustRead("wt/"+npmrc, "//registry/one\n")
				if out := oth.gitIn("wt", "--no-optional-locks", "status", "--porcelain"); out != "" {
					t.Errorf("git says %q", out)
				}
				oth.remove("wt/" + npmrc)
				oth.relists()
				r.settleAll()
				if oth.exists("wt/" + npmrc) {
					t.Error("the file that somebody deleted there came back")
				}
			})
		}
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

// `git worktree move` changes no index, so the committed .npmrc comes to the new folder with what git says of its place (state.md §12.4).
func TestGitListedFilesInAMovedWorktree(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) {
			needsGit(t)
			c := newCluster(t)
			mac := c.device("Mac", contract.DeviceLaptop)
			mac.mkdir("proj")
			mac.gitIn("proj", "init", "-q", "-b", "main")
			mac.relativePaths("proj")
			mac.write("proj/"+npmrc, "//registry/one\n")
			mac.gitIn("proj", "add", "-f", npmrc)
			mac.commitIn("proj", "base")
			mac.gitIn("proj", "worktree", "add", "-q", "-b", "side", "../wt")
			r := &repo{t: t, c: c, devs: []*device{mac, c.device("Other", kind)}}
			r.settleAll()
			mac.gitIn("proj", "worktree", "move", "../wt", "../moved")
			r.settleAll()
			for _, d := range r.devs {
				d.mustRead("moved/"+npmrc, "//registry/one\n")
				if out := d.gitIn("moved", "--no-optional-locks", "status", "--porcelain"); out != "" {
					t.Errorf("git says on %s: %q", d.name, out)
				}
			}
		})
	}
}

// The computer that removes another one has the objects of its last commit and not the branch yet, and git there throws them away in between. They
// come again, although their writer is on the list no more (state.md §18.11).
func TestGitPrunesWhatARemovedComputerWrote(t *testing.T) {
	needsGit(t)
	for _, sends := range []bool{false, true} {
		for _, own := range []bool{false, true} {
			t.Run(fmt.Sprintf("looks in between %v, a commit of its own %v", sends, own), func(t *testing.T) {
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
				(&repo{t: t, c: c, devs: []*device{a, old, srv}}).settle()
				ids := []string{old.commitIn("proj", "the last work")}
				pruned := false
				old.onCommit(func(req contract.CommitRequest) error {
					for _, ch := range req.Changes {
						if strings.Contains(ch.Path, "/refs/") && !pruned {
							pruned = true
							a.apply()
							a.gitIn("proj", "cat-file", "-e", ids[0])
							a.gitIn("proj", "gc", "-q", "--prune=now")
							if sends {
								a.flush()
							}
						}
					}
					return nil
				})
				old.flush()
				old.onCommit(nil)
				if !pruned {
					t.Fatal("nothing was thrown away")
				}
				if own {
					ids = append(ids, a.commitIn("proj", "own work"))
				}
				old.stop()
				if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
					t.Fatal(err)
				}
				c.signs.takeOff(a.id, old.id)
				a.s.ListsChanged()
				srv.s.ListsChanged()
				first := ids
				if !own { // the last commit is on the removed computer's own branch, which the server gets later: that one waits for the walk of §18.8
					first = nil
				}
				wholeWith(t, clk, "proj", first, a, srv)
				wholeWith(t, clk, "proj", ids, a, srv, c.device("Late", contract.DeviceLaptop, withClock(clk)))
			})
		}
	}
}

// A computer removes a server that wrote into a project that stays on this computer: it still knows what the router has of it (keep-here.md).
func TestGitAPrivateProjectKeepsItsRecords(t *testing.T) {
	needsGit(t)
	c := newCluster(t)
	c.ownList()
	a, srv := c.device("Alpha", contract.DeviceLaptop, withKeeping()), c.device("Server", contract.DeviceMachine)
	c.gitAuth = a.id
	a.write("paper/a.txt", "one\n")
	a.gitIn("paper", "init", "-q", "-b", "main")
	a.commitIn("paper", "one")
	(&repo{t: t, c: c, devs: []*device{a, srv}}).settle()
	srv.write("paper/made.txt", "two\n")
	srv.gitIn("paper", "add", "-A")
	srv.commitIn("paper", "made")
	(&repo{t: t, c: c, devs: []*device{srv, a}}).settle()
	srv.stop()
	a.keep("paper")
	records := func() (n int) {
		a.inEngine(func(e *engine) {
			for p, r := range e.recs {
				if holdsObjects(p) && r.Writer == srv.id {
					n++
				}
			}
		})
		return n
	}
	had := records()
	if had == 0 {
		t.Fatal("the server wrote no object")
	}
	c.signs.takeOff(a.id, srv.id)
	a.s.ListsChanged()
	rounds(1, a)
	a.write("other/note.txt", "a file of another folder\n")
	a.rescan()
	a.signsNow(t)
	rounds(2, a)
	if n := records(); n != had {
		t.Errorf("%d of %d records are left", n, had)
	}
}
