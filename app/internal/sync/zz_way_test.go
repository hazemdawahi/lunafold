package sync

import (
	"fmt"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A folder gets other capitals on a computer, in both directions of the alphabet, while a Linux server takes each commit as it comes.
func TestZZOtherWayRound(t *testing.T) {
	needsGit(t)
	for _, pr := range [][2]string{{"Work", "work"}, {"work", "Work"}, {"\u0130\u015f", "i\u015f"}, {"i\u015f", "\u0130\u015f"}} {
		for _, what := range []string{"above", "repository", "above, with build"} {
			for _, how := range []string{"at once", "one by one", "one by one, with a look"} {
				t.Run(fmt.Sprintf("%+q to %+q, %s, %s", pr[0], pr[1], what, how), func(t *testing.T) {
					t.Parallel()
					c := newCluster(t)
					mac, box := c.device("Mac", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
					r := &repo{t: t, c: c, devs: []*device{mac, box}}
					from, to := pr[0], pr[1]
					in := from + "/proj"
					if what == "repository" {
						in = from
					}
					mac.write(from+"/notes.txt", "notes\n")
					mac.write(in+"/.gitignore", "build/\n")
					mac.write(in+"/src/deep/a.txt", "one\n")
					mac.gitIn(in, "init", "-q", "-b", "main")
					mac.gitIn(in, "add", "-A")
					mac.commitIn(in, "one")
					mac.gitIn(in, "branch", "old")
					mac.commitIn(in, "two")
					r.settle()
					if what == "above, with build" {
						box.write(in+"/build/out.bin", "made on the server\n")
					}
					want := mac.history(in, mac.gitIn(in, "rev-parse", "HEAD"))
					hook := func(fn func(contract.CommitRequest, contract.CommitResult)) {
						mac.st.mu.Lock()
						mac.st.onCommitted = fn
						mac.st.mu.Unlock()
					}
					if how != "at once" {
						hook(func(contract.CommitRequest, contract.CommitResult) {
							if box.apply(); how != "one by one" {
								box.rescan()
							}
						})
					}
					mac.mv(from, to)
					mac.flush()
					hook(nil)
					for range 6 {
						box.apply()
						box.flush()
						mac.apply()
						mac.flush()
					}
					noConflictCopies(t, c, mac)
					noConflictCopies(t, c, box)
					now := to + in[len(from):]
					for _, d := range r.devs {
						if got, err := d.tryGit(now, "log", "--format=%H"); err != nil || got == "" {
							t.Errorf("%s has no history at %s: %v %s (want %s)", d.name, now, err, got, want)
						}
					}
					t.Logf("the hub has %d paths, its number is %d", len(c.remotePaths("")), c.base.Head(testNS))
				})
			}
		}
	}
}
