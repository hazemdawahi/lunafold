package sync

import (
	"fmt"
	"testing"
)

// The case "branch main, the new one has a commit false" of TestGitOlderPackedRefsHideNoBranch, with a look of the other one between rm -rf and git init.
func TestZZGap(t *testing.T) {
	for _, gap := range []bool{true, false} {
		for i := range 6 {
			t.Run(fmt.Sprintf("a look in between %v, %d", gap, i), func(t *testing.T) {
				r, here, there := anewRepo(t, "Mac", 1)
				r.settle()
				here.stop()
				there.gitIn("proj", "checkout", "-q", "main")
				id := there.commitIn("proj", "more")
				want := there.history("proj", id)
				there.flush()
				here.gitIn("proj", "gc", "-q")
				there.rmRepo("proj/.git")
				if gap {
					there.flush()
				}
				there.gitIn("proj", "init", "-q", "-b", "main")
				here.start()
				here.flush()
				there.apply()
				r.settle()
				r.joins()
				r.hasHistory("proj", id, want)
			})
		}
	}
}
