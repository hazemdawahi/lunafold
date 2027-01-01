package sync

import (
	"fmt"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A person saves twice more while the other computer is in the middle of a pull, and twice more before its next one. No command, nothing waits, an honest hub.
func TestWaitsInTheMiddleOfAPull(t *testing.T) {
	needsGit(t)
	for _, what := range []string{"a file", "a folder that is deleted and made anew", "a commit", "a database"} {
		for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for at := range 24 {
				t.Run(fmt.Sprintf("%s, %s, at request %d", what, kind, at), func(t *testing.T) {
					t.Parallel()
					r, a, b, _ := jobPair(t, kind)
					n := 0
					save := func() {
						n++
						switch what {
						case "a file":
							a.write("proj/a.txt", fmt.Sprintf("edit %d\n", n))
						case "a folder that is deleted and made anew":
							if n%2 == 0 {
								a.write("proj/out/a.txt", fmt.Sprintf("edit %d\n", n))
							} else if a.exists("proj/out/a.txt") {
								a.remove("proj/out/a.txt")
							}
						case "a commit":
							a.write("proj/a.txt", fmt.Sprintf("edit %d\n", n))
							a.commitIn("proj", fmt.Sprint("edit ", n))
						case "a database":
							a.putDB("proj/x.db", fmt.Sprint("rows ", n), fmt.Sprint("more ", n))
							a.remove("proj/x.db-shm") // it stays on its machine
						}
						a.flush()
					}
					a.write("proj/stays.txt", "stays\n")
					if what == "a commit" {
						a.write("proj/a.txt", "base\n")
						a.gitIn("proj", "init", "-q", "-b", "main")
						a.commitIn("proj", "base")
					}
					save()
					save()
					r.settle()
					save()
					left := at
					hook := func() error {
						if left--; left == -1 {
							save()
							save()
						}
						return nil
					}
					b.st.mu.Lock()
					b.st.onAsk = hook
					b.st.mu.Unlock()
					_, err := b.s.Apply(testCtx(t), testNS)
					b.st.mu.Lock()
					b.st.onAsk = nil
					b.st.mu.Unlock()
					if left >= 0 {
						return // the pull asks less than this
					}
					t.Logf("the pull in whose middle it was: %v; put away by then: %v", err, b.keptIn())
					save()
					save()
					b.apply()
					r.settleAll()
					same(t, "", a, b)
					b.putsNothingAway()
					a.putsNothingAway()
				})
			}
		}
	}
}
