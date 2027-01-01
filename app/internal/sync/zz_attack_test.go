package sync

import (
	"fmt"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func (d *device) forgetsCommits() {
	d.st.mu.Lock()
	d.st.commits = nil
	d.st.mu.Unlock()
}

// writers counts the objects that d has a record of, by who wrote them.
func (d *device) writers() map[string]int {
	out := map[string]int{}
	d.inEngine(func(e *engine) {
		for p, r := range e.recs {
			if holdsObjects(p) {
				out[fmt.Sprintf("%s alone=%v", r.Writer, r.Alone)]++
			}
		}
	})
	return out
}

// times counts how often d named each object in a commit.
func (d *device) times(t *testing.T) {
	n := map[string]int{}
	for _, r := range d.st.requests() {
		for _, c := range r.Changes {
			if isObject(c.Path) {
				n[fmt.Sprint(c.Path, " ", c.Op)]++
			}
		}
	}
	by := map[int]int{}
	for _, k := range n {
		by[k]++
	}
	t.Logf("%s: objects by the times that it named them: %v; commits %d; writers now %v", d.name, by, len(d.st.requests()), d.writers())
}

// A repository that a removed machine wrote into stays private.
func TestAttackPrivateRepository(t *testing.T) {
	needsGit(t)
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, edited := range []bool{false, true} {
			t.Run(fmt.Sprint(kind, " edited ", edited), func(t *testing.T) {
				c := newCluster(t)
				c.ownList()
				a, b := c.device("Alpha", contract.DeviceLaptop, withKeeping()), c.device("Beta", contract.DeviceLaptop, withKeeping())
				box := c.device("Old", kind)
				c.gitAuth = a.id
				a.write("paper/a.txt", "one\n")
				a.gitIn("paper", "init", "-q", "-b", "main")
				a.commitIn("paper", "one")
				(&repo{t: t, c: c, devs: []*device{a, b, box}}).settle()
				box.write("paper/made.txt", "a secret of this project\n")
				box.gitIn("paper", "add", "-A")
				box.commitIn("paper", "made")
				(&repo{t: t, c: c, devs: []*device{box, a, b}}).settle()
				box.stop()
				ofA, ofB := a.keep("paper"), b.closed("paper")
				if edited {
					a.write("paper/made.txt", "changed here\n")
					a.rescan()
				}
				t.Log("writers at Alpha", a.writers())
				a.forgetsCommits()
				b.forgetsCommits()
				c.signs.takeOff(a.id, box.id)
				a.s.ListsChanged()
				b.s.ListsChanged()
				rounds(1, a, b)
				a.write("other/note.txt", "an ordinary file of another folder\n")
				a.rescan()
				a.signsNow(t)
				b.signsNow(t)
				rounds(1, a, b)
				a.rescan()
				b.rescan()
				rounds(2, a, b)
				t.Log("writers at Alpha after it", a.writers())
				if n := a.writers()["dev_old alone=false"]; n != 4 {
					t.Errorf("Alpha does not know any more what the hub has of the private project: %d of 4 records are left", n)
				}
				for _, d := range []*device{a, b} {
					st := d.s.Status()[0]
					t.Logf("%s: uploads that wait %d, downloads %d, first copies %v", d.name, st.PendingUploads, st.PendingDownloads, st.Waiting)
					if st.PendingUploads != 0 {
						t.Errorf("%s: %d files of the private project wait to go up, and never do", d.name, st.PendingUploads)
					}
				}
				defer func() {
					a.gitIn("paper", "gc", "-q", "--prune=now")
					a.mustLift(ofA)
					b.mustLift(ofB)
					for range 2 {
						a.signsNow(t)
						b.signsNow(t)
						rounds(1, a, b)
					}
					n := c.device("Neu", contract.DeviceLaptop)
					(&repo{t: t, c: c, devs: []*device{a, b, n}}).settle()
					for _, d := range []*device{a, b, n} {
						if out, err := d.tryGit("paper", "fsck", "--full", "--no-dangling"); err != nil {
							t.Errorf("%s after Sync again: %v %.300s", d.name, err, out)
						}
						t.Log(d.name, "after Sync again", d.writers(), d.gitIn("paper", "count-objects"))
					}
				}()
				for _, d := range []*device{a, b} {
					if n := d.named(); strings.Contains(n, "paper") {
						t.Errorf("%s sent %d changes of the private project to the hub, such as %.300s", d.name, strings.Count(n, "paper"), n)
					}
				}
			})
		}
	}
}

// The same for a folder that a rule file leaves out since.
func TestAttackRuledOutRepository(t *testing.T) {
	needsGit(t)
	c := newCluster(t)
	c.ownList()
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	box := c.device("Old", contract.DeviceLaptop)
	c.gitAuth = a.id
	a.write("paper/a.txt", "one\n")
	a.gitIn("paper", "init", "-q", "-b", "main")
	a.commitIn("paper", "one")
	(&repo{t: t, c: c, devs: []*device{a, b, box}}).settle()
	box.write("paper/made.txt", "a text\n")
	box.gitIn("paper", "add", "-A")
	box.commitIn("paper", "made")
	(&repo{t: t, c: c, devs: []*device{box, a, b}}).settle()
	box.stop()
	a.write(".lunafoldignore", "paper/\n")
	(&repo{t: t, c: c, devs: []*device{a, b}}).settle()
	t.Logf("the hub has of it %q, writers at Alpha %v", c.remotePaths("paper"), a.writers())
	a.forgetsCommits()
	b.forgetsCommits()
	c.signs.takeOff(a.id, box.id)
	a.s.ListsChanged()
	a.write("other/note.txt", "an ordinary file of another folder\n")
	a.rescan()
	a.signsNow(t)
	b.signsNow(t)
	a.rescan()
	rounds(2, a, b)
	t.Logf("after it the hub has %q, writers %v; Alpha named %.600s", c.remotePaths("paper"), a.writers(), a.named())
	if !a.exists("paper/made.txt") || !b.exists("paper/made.txt") {
		t.Error("the files went")
	}
}

// Who sends the objects of the one that left, and how often: one computer that removed it, and another one that commits after it.
func TestAttackHowOften(t *testing.T) {
	needsGit(t)
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprint("at once ", both), func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := &aheadClock{Clock: contract.SystemClock}
			a, old, third := c.device("Alpha", contract.DeviceLaptop, withClock(clk)), c.device("Old", contract.DeviceLaptop, withClock(clk)), c.device("Third", contract.DeviceLaptop, withClock(clk))
			c.gitAuth = a.id
			a.write("proj/a.txt", "one\n")
			a.gitIn("proj", "init", "-q", "-b", "main")
			a.commitIn("proj", "one")
			r := &repo{t: t, c: c, devs: []*device{a, old, third}}
			r.settle()
			var ids []string
			for i := range 5 {
				ids = append(ids, old.commitIn("proj", fmt.Sprint("old ", i)))
			}
			r.settle()
			old.stop()
			r.devs = []*device{a, third}
			a.forgetsCommits()
			third.forgetsCommits()
			t.Log("before", a.writers(), third.writers())
			c.signs.takeOff(a.id, old.id)
			a.s.ListsChanged()
			third.s.ListsChanged()
			if both {
				a.commitIn("proj", "a at once")
				third.gitIn("proj", "switch", "-q", "-c", "side")
				third.commitIn("proj", "third at once")
				var wg gosync.WaitGroup
				for _, d := range r.devs {
					wg.Go(func() {
						for range 4 {
							_, _ = d.s.Flush(testCtx(t), testNS)
						}
					})
				}
				wg.Wait()
			}
			r.settle()
			a.times(t)
			third.times(t)
			third.commitIn("proj", "third")
			r.settle()
			clk.by.Add(int64(80 * time.Minute))
			r.settle()
			t.Log("an hour later")
			a.times(t)
			third.times(t)
			head := c.base.Head(testNS)
			for i := range 3 {
				third.commitIn("proj", fmt.Sprint("more ", i))
				r.settle()
			}
			t.Logf("three more commits took %d", c.base.Head(testNS)-head)
			third.times(t)
			r.devs = append(r.devs, c.device("Late", contract.DeviceLaptop, withClock(clk)))
			wholeWith(t, clk, "proj", ids, r.devs...)
		})
	}
}

// The case of the repair, with a hub that is away or a program that starts again in the middle.
func TestAttackStopsInTheMiddle(t *testing.T) {
	needsGit(t)
	for at := range 4 {
		for _, how := range []string{"away", "away and a new start", "the answer is lost, and a new start"} {
			t.Run(fmt.Sprint(at, " ", how), func(t *testing.T) {
				c := newCluster(t)
				c.ownList()
				clk := &aheadClock{Clock: contract.SystemClock}
				a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
				c.gitAuth = a.id
				a.write("proj/a.txt", "one\n")
				a.gitIn("proj", "init", "-q", "-b", "main")
				a.commitIn("proj", "one")
				a.flush()
				old, third := c.device("Old", contract.DeviceLaptop, withClock(clk)), c.device("Third", contract.DeviceLaptop, withClock(clk))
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
				n := at
				a.onCommit(func(req contract.CommitRequest) error {
					if n--; n >= 0 {
						return nil
					}
					if strings.HasPrefix(how, "the answer") && n == -1 {
						_, _ = a.st.Storage.Commit(testCtx(t), testNS, req)
					}
					return contract.NewError(contract.CodeUnavailable, "the hub is away")
				})
				_, _ = a.s.Flush(testCtx(t), testNS)
				a.remove("proj/.git/index.lock")
				_, _ = a.s.Flush(testCtx(t), testNS)
				clk.by.Add(int64(11 * time.Minute))
				_, _ = a.s.Flush(testCtx(t), testNS)
				a.onCommit(nil)
				if how != "away" {
					a.restart()
				}
				r.devs = []*device{a, third}
				wholeWith(t, clk, "proj", []string{last, own}, r.devs...)
				r.devs = append(r.devs, c.device("Late", contract.DeviceLaptop, withClock(clk)))
				wholeWith(t, clk, "proj", []string{last, own}, r.devs...)
			})
		}
	}
}

// The hub goes back to before the computer was removed: its objects are there with its signature alone once more.
func TestAttackHubBackToBeforeTheRemoval(t *testing.T) {
	needsGit(t)
	for _, later := range []bool{false, true} {
		t.Run(fmt.Sprint("a commit after it ", later), func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := &aheadClock{Clock: contract.SystemClock}
			a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
			c.gitAuth = a.id
			a.write("proj/a.txt", "one\n")
			a.gitIn("proj", "init", "-q", "-b", "main")
			a.commitIn("proj", "one")
			a.flush()
			old, third := c.device("Old", contract.DeviceLaptop, withClock(clk)), c.device("Third", contract.DeviceLaptop, withClock(clk))
			r := &repo{t: t, c: c, devs: []*device{a, old, third}}
			r.settle()
			last := old.commitIn("proj", "the last work")
			r.settle()
			old.stop()
			yesterday := c.base.Copy()
			c.signs.takeOff(a.id, old.id)
			a.s.ListsChanged()
			third.s.ListsChanged()
			r.devs = []*device{a, third}
			a.signsNow(t)
			third.signsNow(t)
			r.settle()
			t.Log("signed again", a.writers(), third.writers())
			c.base = yesterday
			for _, d := range r.devs {
				d.reconnects(c.base)
			}
			ids := []string{last}
			if later {
				ids = append(ids, a.commitIn("proj", "after the hub went back"))
			}
			wholeWith(t, clk, "proj", ids, r.devs...)
			r.devs = append(r.devs, c.device("Late", contract.DeviceLaptop, withClock(clk)))
			wholeWith(t, clk, "proj", ids, r.devs...)
			t.Log("at the end", a.writers(), third.writers())
		})
	}
}

// A server has the objects of the last commit and not its branch, git there throws them away, and then the branch comes from the one that removed
// the computer.
func TestAttackServerPrunesWhatTheBranchNeeds(t *testing.T) {
	needsGit(t)
	for _, first := range []string{"server", "computer", "computer with a lock"} {
		for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
			t.Run(fmt.Sprint(first, " ", kind), func(t *testing.T) {
				c := newCluster(t)
				c.ownList()
				clk := &aheadClock{Clock: contract.SystemClock}
				a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
				c.gitAuth = a.id
				a.write("proj/a.txt", "one\n")
				a.gitIn("proj", "init", "-q", "-b", "main")
				a.commitIn("proj", "one")
				a.flush()
				old, srv := c.device("Old", contract.DeviceLaptop, withClock(clk)), c.device("Box", kind, withClock(clk))
				r := &repo{t: t, c: c, devs: []*device{a, old, srv}}
				r.settle()
				last := old.commitIn("proj", "the last work")
				n := 0
				old.onCommit(func(req contract.CommitRequest) error {
					for _, ch := range req.Changes {
						if strings.Contains(ch.Path, "/refs/") && n == 0 {
							n++
							_, _ = srv.s.Apply(testCtx(t), testNS)
						}
					}
					return nil
				})
				old.flush()
				old.stop()
				_, here := srv.tryGit("proj", "cat-file", "-e", last)
				t.Log("the other one has the commit:", here == nil)
				own := a.commitIn("proj", "own work")
				if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
					t.Fatal(err)
				}
				c.signs.takeOff(a.id, old.id)
				a.s.ListsChanged()
				srv.s.ListsChanged()
				prune := func() {
					srv.gitIn("proj", "gc", "-q", "--prune=now")
					_, _ = srv.s.Flush(testCtx(t), testNS)
				}
				switch first {
				case "server":
					prune()
				case "computer":
					_, _ = a.s.Flush(testCtx(t), testNS)
					prune()
				default:
					a.write("proj/.git/index.lock", "")
					_, _ = a.s.Flush(testCtx(t), testNS)
					prune()
					a.remove("proj/.git/index.lock")
				}
				r.devs = []*device{a, srv}
				wholeWith(t, clk, "proj", []string{last, own}, r.devs...)
				r.devs = append(r.devs, c.device("Late", contract.DeviceLaptop, withClock(clk)))
				wholeWith(t, clk, "proj", []string{last, own}, r.devs...)
			})
		}
	}
}
