package sync

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Two devices commit at once in a submodule, whose repository lies in .git/modules of the one around it: on its branch, or on a
// commit without a branch, as `git submodule update` leaves it. Both commits have a name on both devices afterwards, whoever the git
// authority is, and the warning says in which submodule (state.md §12.3).
func TestBothCommitInASubmoduleAtOnce(t *testing.T) {
	for _, on := range []string{"a branch", "no branch"} {
		for _, other := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
			for _, auth := range []string{"Mac", "Other"} {
				t.Run(on+", with a "+string(other)+", the authority is "+auth, func(t *testing.T) {
					t.Parallel()
					c := newCluster(t)
					mac, oth := c.device("Mac", contract.DeviceLaptop), c.device("Other", other)
					mac.write("proj/a.txt", "one\n")
					mac.gitIn("proj", "init", "-q", "-b", "main")
					mac.mkdir("../src")
					mac.gitIn("../src", "init", "-q", "-b", "main")
					mac.commitIn("../src", "src")
					mac.gitIn("proj", "-c", "protocol.file.allow=always", "submodule", "add", "-q", mac.abs("../src"), "lib/sub")
					if on == "no branch" {
						mac.gitIn("proj/lib/sub", "checkout", "-q", "--detach")
					}
					mac.commitIn("proj", "with a submodule")
					r := &repo{t: t, c: c, devs: []*device{mac, oth}}
					r.settle()
					c.mu.Lock()
					c.gitAuth = map[string]string{"Mac": mac.id, "Other": oth.id}[auth]
					c.mu.Unlock()
					ids := map[string]string{"Mac": mac.commitIn("proj/lib/sub", "of the Mac"), "Other": oth.commitIn("proj/lib/sub", "of the other")}
					mac.flush()
					oth.flush()
					r.settle()
					said := false
					for _, d := range r.devs {
						for _, it := range d.s.Reviews(testNS) { // a server's change of a protected file waits for the owner's yes
							if err := d.s.AcceptReview(testCtx(t), testNS, it.Path); err != nil {
								t.Errorf("%s: accept %s: %v", d.name, it.Path, err)
							}
						}
						for _, w := range d.warnings(contract.WarnConflictBranch) {
							said = said || strings.Contains(w.Message, "in the submodule lib/sub")
						}
					}
					if !said {
						t.Error("no device says in which submodule the other branch is")
					}
					r.settle()
					for _, d := range r.devs {
						for by, id := range ids {
							names, err := d.tryGit("proj/lib/sub", "for-each-ref", "--contains", id, "--format=%(refname)")
							if _, no := d.tryGit("proj/lib/sub", "merge-base", "--is-ancestor", id, "HEAD"); err != nil || strings.TrimSpace(names) == "" && no != nil {
								t.Errorf("%s: nothing leads to the commit of %s any more (%v)", d.name, by, err)
							}
						}
					}
				})
			}
		}
	}
}
