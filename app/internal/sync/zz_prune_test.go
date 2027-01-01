package sync

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The computer that removes another one has the objects of its last commit and not its branch, and git there throws them away before that one comes.
func TestAttackTheRemoverPrunes(t *testing.T) {
	needsGit(t)
	for _, removed := range []bool{true, false} {
		for _, sends := range []bool{false, true} {
			for _, own := range []bool{true, false} {
				t.Run(fmt.Sprintf("removed %v, sends the delete first %v, own commit %v", removed, sends, own), func(t *testing.T) {
					c := newCluster(t)
					c.ownList()
					clk := &aheadClock{Clock: contract.SystemClock}
					a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
					c.gitAuth = a.id
					a.write("proj/a.txt", "one\n")
					a.gitIn("proj", "init", "-q", "-b", "main")
					a.commitIn("proj", "one")
					a.flush()
					old, srv := c.device("Old", contract.DeviceLaptop, withClock(clk)), c.device("Box", contract.DeviceMachine, withClock(clk))
					r := &repo{t: t, c: c, devs: []*device{a, old, srv}}
					r.settle()
					last := old.commitIn("proj", "the last work")
					n := 0
					old.onCommit(func(req contract.CommitRequest) error {
						for _, ch := range req.Changes {
							if strings.Contains(ch.Path, "/refs/") && n == 0 {
								n++
								_, _ = a.s.Apply(testCtx(t), testNS)
								_, err := a.tryGit("proj", "cat-file", "-e", last)
								a.gitIn("proj", "gc", "-q", "--prune=now")
								_, err2 := a.tryGit("proj", "cat-file", "-e", last)
								t.Log("the remover had the commit:", err == nil, "and after git gc:", err2 == nil)
								if sends {
									_, _ = a.s.Flush(testCtx(t), testNS)
								}
							}
						}
						return nil
					})
					_, _ = old.s.Flush(testCtx(t), testNS)
					old.onCommit(nil)
					ids := []string{last}
					if own {
						ids = append(ids, a.commitIn("proj", "own work"))
					}
					if removed {
						old.stop()
						if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
							t.Fatal(err)
						}
						c.signs.takeOff(a.id, old.id)
						a.s.ListsChanged()
						srv.s.ListsChanged()
						r.devs = []*device{a, srv}
					}
					wholeWith(t, clk, "proj", ids, r.devs...)
					clk.by.Add(int64(80 * time.Minute))
					r.devs = append(r.devs, c.device("Late", contract.DeviceLaptop, withClock(clk)))
					wholeWith(t, clk, "proj", ids, r.devs...)
				})
			}
		}
	}
}
