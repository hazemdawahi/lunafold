package sync

import (
	"fmt"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A change waits here, the next one comes, and the line breaks before that one is here: the next pull still knows the steps between (state.md §18.5).
func TestTheLineBreaksWhileAStepWaits(t *testing.T) {
	needsGit(t)
	for _, why := range []string{"git works there", "a full disk"} {
		for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for at := range 6 {
				t.Run(fmt.Sprintf("%s, %s, after %d requests", why, kind, at), func(t *testing.T) {
					t.Parallel()
					r, a, b, _ := jobPair(t, kind)
					git := why == "git works there"
					a.write("proj/a.txt", "one\n")
					if git {
						a.gitIn("proj", "init", "-q", "-b", "main")
						a.commitIn("proj", "base")
					}
					r.settle()
					save := func(i int) {
						a.write("proj/a.txt", fmt.Sprintf("edit %d\n", i))
						if git {
							a.commitIn("proj", fmt.Sprint("edit ", i))
						}
						a.flush()
					}
					if git {
						b.write("proj/.git/index.lock", "")
					} else {
						b.onGetBlob(func(string) error { return syscall.ENOSPC })
					}
					save(0)
					_, _ = b.s.Apply(testCtx(t), testNS)
					if git {
						b.remove("proj/.git/index.lock")
					}
					b.onGetBlob(nil)
					save(1)
					left := at
					b.st.mu.Lock()
					b.st.onAsk = func() error {
						if left--; left < 0 {
							return contract.NewError(contract.CodeUnavailable, "the line broke")
						}
						return nil
					}
					b.st.mu.Unlock()
					_, err := b.s.Apply(testCtx(t), testNS)
					b.st.mu.Lock()
					b.st.onAsk = nil
					b.st.mu.Unlock()
					t.Logf("the pull that broke: %v", err)
					r.settleAll()
					same(t, "", a, b)
					b.mustRead("proj/a.txt", "edit 1\n")
					b.putsNothingAway()
					a.putsNothingAway()
				})
			}
		}
	}
}
