package sync

import (
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A new linked worktree of a project with a committed .npmrc comes to another computer with that file (state.md §12.4).
func TestMeetNpmrcInANewWorktree(t *testing.T) {
	needsGit(t)
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) {
			c := newCluster(t)
			mac := c.device("Mac", contract.DeviceLaptop)
			mac.mkdir("proj")
			mac.gitIn("proj", "init", "-q", "-b", "main")
			mac.relativePaths("proj")
			mac.write("proj/.npmrc", "//registry/one\n")
			mac.gitIn("proj", "add", "-f", ".npmrc")
			mac.commitIn("proj", "base")
			oth := c.device("Other", kind)
			r := &repo{t: t, c: c, devs: []*device{mac, oth}}
			r.settleAll()
			mac.gitIn("proj", "worktree", "add", "-q", "-b", "side", "../wt")
			r.settleAll()
			rounds(3, mac, oth)
			for _, in := range []string{"proj", "wt"} {
				if out := oth.gitIn(in, "--no-optional-locks", "status", "--porcelain"); out != "" {
					t.Errorf("git says in %s on the other one: %q", in, out)
				}
			}
			late := c.device("Late", contract.DeviceLaptop)
			r.devs = append(r.devs, late)
			r.settleAll()
			if out := late.gitIn("wt", "--no-optional-locks", "status", "--porcelain"); out != "" {
				t.Errorf("git says in wt on a new computer: %q", out)
			}
			// what it does to a person: the next commit there takes the file out of the branch, and then out of the worktree of its maker
			oth.write("wt/work.txt", "work\n")
			oth.gitIn("wt", "add", "-A")
			oth.gitIn("wt", "commit", "-q", "-m", "work")
			r.settleAll()
			if out := mac.gitIn("wt", "ls-files", ".npmrc"); out == "" {
				t.Errorf("one commit on the other computer took .npmrc out of the branch side; in the worktree of its maker it is there: %v", mac.exists("wt/.npmrc"))
			}
		})
	}
}

// A computer leaves after a whole last sync, and the one that removed it has committed on the same branch. Its last commit is on a branch beside
// the other one on every machine, and nothing waits.
func TestMeetTheLastCommitBesideAnother(t *testing.T) {
	needsGit(t)
	for _, told := range []bool{true, false} {
		t.Run(map[bool]string{true: "told", false: "not told"}[told], func(t *testing.T) {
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
			r := &repo{t: t, c: c, devs: []*device{a, old, srv}}
			r.settle()
			id := old.commitIn("proj", "the last work")
			old.flush()
			old.stop()
			if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
				t.Fatal(err)
			}
			c.signs.takeOff(a.id, old.id)
			if told {
				a.s.ListsChanged()
				srv.s.ListsChanged()
			}
			own := a.commitIn("proj", "own work")
			r.devs = []*device{a, srv}
			for i := range 24 {
				rounds(1, a, srv)
				time.Sleep(200 * time.Millisecond)
				if i == 8 || i == 16 {
					clk.by.Add(int64(7 * time.Hour))
				}
			}
			r.devs = append(r.devs, c.device("Late", contract.DeviceLaptop, withClock(clk)))
			rounds(4, r.devs...)
			for _, d := range r.devs {
				st := d.s.Status()[0]
				for name, id := range map[string]string{"the last work": id, "own work": own} {
					if out, err := d.tryGit("proj", "for-each-ref", "--contains", id, "--format=%(refname)"); err != nil || out == "" {
						t.Errorf("%s: no ref leads to %s (%v %.80s); %d changes wait", d.name, name, err, out, st.PendingUploads+st.PendingDownloads)
					}
				}
			}
			if t.Failed() {
				t.Log((&gitWorld{repo: r}).waits())
			}
		})
	}
}
