package sync

import (
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A git that was killed left a lock on a server, and a commit from the computer finds it: after five tries the server goes on without that
// change (state.md §12.2). Nor does anything that comes later wait for it: neither the deletes of a git gc on the computer, nor a command
// that needs all of the project.
func TestGitLeftLockHoldsNoLaterDeleteUp(t *testing.T) {
	for _, lock := range []string{"refs/heads/old.lock", "packed-refs.lock", "HEAD.lock"} {
		t.Run(lock, func(t *testing.T) {
			c := newCluster(t)
			mac := c.device("Mac", contract.DeviceLaptop)
			r := newRetryRigIn(t, c, "Server", contract.DeviceMachine) // its clock is a fake one, so that minutes pass at once
			mac.write("proj/a.txt", "one")
			mac.gitIn("proj", "init", "-q", "-b", "main")
			mac.gitIn("proj", "config", "gc.auto", "0")
			mac.commitIn("proj", "one")
			mac.gitIn("proj", "branch", "old")
			mac.commitIn("proj", "two")
			mac.flush()
			r.d.apply()
			goesOn := func(what string) {
				t.Helper()
				head := mac.flush()
				r.d.s.OnHead(testNS, head)
				r.settle()
				r.until(what, 2*time.Second, 5*time.Minute, func() bool { return r.d.s.AppliedSeq(testNS) >= head })
			}
			r.d.write("proj/.git/"+lock, "")
			mac.gitIn("proj", "checkout", "-q", "old")
			mac.commitIn("proj", "three")
			goesOn("the server to go on without what the lock holds")
			mac.gitIn("proj", "gc", "-q")
			goesOn("the deletes of git gc")
			r.advance(12*time.Minute, 2*time.Second)
			if head := mac.flush(); r.d.s.AppliedSeq(testNS) < head {
				t.Error("the server waits again")
			}
		})
	}
}

// A server commits in a linked worktree or in a submodule, and something of it is what git can run: so a computer asks its owner before it
// takes that (state.md §10.4), and the owner may never answer. The deletes of a git gc wait for no such answer, wherever it ran.
func TestGitReviewHoldsNoLaterDeleteUp(t *testing.T) {
	for _, what := range []string{"a linked worktree", "a submodule"} {
		for _, where := range []string{"the server", "the computer"} {
			t.Run(what+", git gc on "+where, func(t *testing.T) {
				c := newCluster(t)
				srv := c.device("Srv", contract.DeviceMachine)
				r := newRetryRigIn(t, c, "PC", contract.DeviceLaptop) // its clock is a fake one
				pc, in := r.d, "wt"
				pc.write("proj/a.txt", "one\n")
				pc.gitIn("proj", "init", "-q", "-b", "main")
				if what == "a linked worktree" {
					pc.relativePaths("proj") // so that the entry leads to the same folder on both
				}
				pc.commitIn("proj", "one")
				if what == "a submodule" {
					in = "proj/sub"
					pc.mkdir("../src")
					pc.gitIn("../src", "init", "-q", "-b", "main")
					pc.commitIn("../src", "src")
					pc.gitIn("proj", "-c", "protocol.file.allow=always", "submodule", "add", "-q", pc.abs("../src"), "sub")
					pc.commitIn("proj", "with a submodule")
					pc.gitIn(in, "switch", "-q", "-c", "config") // git can read settings from such a name, so the server's commit waits
				} else {
					pc.gitIn("proj", "worktree", "add", "-q", "-b", "train", "../wt")
				}
				srv.s.OnHead(testNS, pc.flush())
				srv.apply()
				c.mu.Lock()
				c.gitAuth = pc.id
				c.mu.Unlock()
				comes := func(what string, limit time.Duration) {
					t.Helper()
					head := srv.flush()
					pc.s.OnHead(testNS, head)
					r.settle()
					r.until(what, 2*time.Second, limit, func() bool { return pc.s.AppliedSeq(testNS) >= head })
				}

				srv.commitIn(in, "an agent on the server")
				if what == "a linked worktree" {
					srv.write("proj/.git/worktrees/wt/config.worktree", "[user]\n\tname = Agent\n") // its commit comes at once, this waits
				}
				comes("the commit of the server", 5*time.Minute)
				if len(pc.s.Reviews(testNS)) == 0 {
					t.Fatal("nobody asks the owner")
				}
				if where == "the server" {
					srv.gitIn(in, "gc", "-q")
					comes("the deletes of the server's git gc", 5*time.Minute)
				} else {
					pc.gitIn(in, "gc", "-q")
					pc.flush()
					r.until("the deletes of the own git gc to go", 2*time.Second, 5*time.Minute, func() bool { pc.flush(); return pc.s.Status()[0].PendingUploads == 0 })
				}
				for _, it := range pc.s.Reviews(testNS) {
					if err := pc.s.AcceptReview(testCtx(t), testNS, it.Path); err != nil {
						t.Fatal(err)
					}
				}
				r.advance(10*time.Second, 2*time.Second)
				pc.flush()
				if got := strings.TrimSpace(pc.gitIn(in, "log", "--format=%s", "-1")); got != "an agent on the server" {
					t.Errorf("after the owner's yes the computer has %q", got)
				}
				pc.gitIn(in, "fsck", "--strict")
			})
		}
	}
}
