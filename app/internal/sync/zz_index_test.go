package sync

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A commit in a linked worktree lands without its index at first (the line breaks at that file), and somebody commits there in between.
func TestAttackBetweenTheBranchAndItsIndex(t *testing.T) {
	needsGit(t)
	for _, in := range []string{"wt", "proj"} {
		for _, commits := range []bool{true, false} {
			for _, anew := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, commits in between %v, a new start %v", in, commits, anew), func(t *testing.T) {
					c := newCluster(t)
					mac, oth := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)
					mac.write("proj/a.txt", "one\n")
					mac.gitIn("proj", "init", "-q", "-b", "main")
					mac.relativePaths("proj")
					mac.commitIn("proj", "base")
					mac.gitIn("proj", "worktree", "add", "-q", "-b", "side", "../wt")
					r := &repo{t: t, c: c, devs: []*device{mac, oth}}
					r.settle()
					mac.write(in+"/new.txt", "a new file\n")
					mac.write(in+"/a.txt", "two\n")
					mac.gitIn(in, "add", "-A")
					mac.gitIn(in, "commit", "-q", "-m", "a new file")
					mac.flush()
					index := "proj/.git/worktrees/wt/index"
					if in == "proj" {
						index = "proj/.git/index"
					}
					e := c.mustEntry(index)
					oth.onGetBlob(func(sha string) error {
						if len(e.Chunks) > 0 && sha == e.Chunks[0].SHA256 {
							return contract.NewError(contract.CodeUnavailable, "the line broke")
						}
						return nil
					})
					_, err := oth.s.Apply(testCtx(t), testNS)
					head := oth.gitIn(in, "log", "-1", "--format=%s")
					t.Logf("the apply: %v; HEAD there %q; git says %q", err, head, oth.gitIn(in, "--no-optional-locks", "status", "--porcelain"))
					if anew {
						oth.restart()
						oth.onGetBlob(nil)
					}
					if commits {
						oth.write(in+"/mine.txt", "mine\n")
						oth.gitIn(in, "add", "mine.txt")
						out, err := oth.tryGit(in, "commit", "-q", "-a", "-m", "in between")
						t.Logf("the commit in between: %v %q", err, out)
					}
					oth.onGetBlob(nil)
					r.settle()
					for _, d := range r.devs {
						files := d.gitIn(in, "ls-files")
						t.Logf("%s: %q, last %q, git says %q", d.name, strings.Fields(files), d.gitIn(in, "log", "-3", "--format=%s"), d.gitIn(in, "--no-optional-locks", "status", "--porcelain"))
						if !strings.Contains(files, "new.txt") {
							t.Errorf("%s: the commit in between took new.txt out of the branch", d.name)
						}
						d.mustRead(in+"/new.txt", "a new file\n")
					}
				})
			}
		}
	}
}
