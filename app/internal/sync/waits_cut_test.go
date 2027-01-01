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

// A command ends, one step was seen while it ran and two were not, and the line breaks in the round that lets all in: the next round still asks the feed before
// anything counts as hidden (state.md §18.5).
func TestTheLineBreaksWhenACommandEnds(t *testing.T) {
	needsGit(t)
	for _, git := range []bool{false, true} {
		for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for at := range 10 {
				t.Run(fmt.Sprintf("git %v, %s, after %d requests", git, kind, at), func(t *testing.T) {
					t.Parallel()
					r, a, b, cmd := jobPair(t, kind)
					a.write("proj/a.txt", "one\n")
					a.write("proj/b.txt", "one\n")
					if git {
						a.gitIn("proj", "init", "-q", "-b", "main")
						a.commitIn("proj", "base")
					}
					r.settle()
					cmd.begin("proj")
					for i := range 3 {
						a.write("proj/a.txt", fmt.Sprintf("edit %d\n", i))
						if i == 0 {
							a.write("proj/b.txt", "two\n")
						}
						if git {
							a.commitIn("proj", fmt.Sprint("edit ", i))
						}
						a.flush()
						if i == 0 {
							b.apply()
						}
					}
					left := at
					b.st.mu.Lock()
					b.st.onAsk = func() error {
						if left--; left < 0 {
							return contract.NewError(contract.CodeUnavailable, "the line broke")
						}
						return nil
					}
					b.st.mu.Unlock()
					cmd.end("proj")
					_, err := b.s.Apply(testCtx(t), testNS)
					b.st.mu.Lock()
					b.st.onAsk = nil
					b.st.mu.Unlock()
					t.Logf("the round that broke: %v", err)
					r.settleAll()
					same(t, "", a, b)
					b.mustRead("proj/a.txt", "edit 2\n")
					b.putsNothingAway()
					a.putsNothingAway()
				})
			}
		}
	}
}
