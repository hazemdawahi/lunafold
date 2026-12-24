package sync

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// After a lost lease, time tells what the lost run wrote from what a person changed (state.md §8.2,
// D-407): the run's writes after the last acknowledged renew and until its agent was gone.

// tick lets the times of files move past the current time: some disks round them.
func tick() time.Time {
	time.Sleep(20 * time.Millisecond)
	now := time.Now()
	time.Sleep(20 * time.Millisecond)
	return now
}

// offline makes every pull of d fail until online runs.
func offline(d *device) (online func()) {
	d.t.Helper()
	for range 5000 {
		d.st.Storage.FailNext("Changes", routerDown())
	}
	if !d.stopped { // a round that pulled before this would still commit: it is over now
		d.onEngine(func(context.Context, *engine) error { return nil })
	}
	return func() {
		for {
			if _, err := d.st.Storage.Changes(testCtx(d.t), testNS, 0, contract.ChangesOptions{}); err == nil {
				return
			}
		}
	}
}

// lostPaths are the paths the one lease_lost_edits warning names, "" when there is none.
func (d *device) lostPaths() string {
	d.t.Helper()
	ws := d.warnings(contract.WarnLeaseLostEdits)
	if len(ws) == 0 {
		return ""
	}
	if len(ws) > 1 {
		d.t.Fatalf("lease_lost_edits warnings: %+v", ws)
	}
	paths, _ := ws[0].Details["paths"].([]string)
	return strings.Join(paths, ",")
}

// A computer that lost its lease offline: the folder stays as it is until the router answers. What a
// person changed meanwhile then goes up as it is; only the agent's writes become conflict copies, and
// only its deletes are undone.
func TestSyncEditsAfterAHandledLossCommitNormally(t *testing.T) {
	for _, cut := range []bool{true, false} {
		t.Run(map[bool]string{true: "a cut reply", false: "a reply that was over"}[cut], func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop)
			for _, p := range []string{"agent.go", "both.go", "dropped.go", "gone.go", "hand.go"} {
				r.d.write("proj/"+p, "v0")
			}
			r.d.flush()
			r.d.apply() // so that no pull is due but for the loss
			online := offline(r.d)
			lastAck := tick()
			for _, p := range []string{"agent.go", "both.go", "made.go"} {
				r.d.write("proj/"+p, "agent")
			}
			if cut {
				r.d.s.OnLeaseLost(testNS, "proj", lastAck, time.Time{})
				r.settle()
				r.d.write("proj/late.go", "agent, while it is stopped")
			}
			r.d.remove("proj/dropped.go")
			r.d.s.OnLeaseLost(testNS, "proj", lastAck, tick())

			// Two hours by hand.
			r.settle()
			r.d.write("proj/both.go", "by hand, on top of the agent's")
			r.d.write("proj/hand.go", "by hand")
			r.d.write("proj/new.go", "by hand")
			r.d.remove("proj/gone.go")
			r.e.notify([]string{"proj/both.go", "proj/hand.go", "proj/new.go", "proj/gone.go"}, false)
			want, warned := []string{"agent.go", "both.go", "hand.go", "late.go", "made.go", "new.go"}, "proj/agent.go,proj/dropped.go,proj/late.go,proj/made.go"
			if !cut {
				want, warned = slices.Delete(want, 3, 4), "proj/agent.go,proj/dropped.go,proj/made.go"
			}
			n := len(r.d.st.requests())
			r.advance(2*time.Hour, time.Minute)
			if got := r.d.names("proj"); !slices.Equal(got, want) || len(r.d.st.requests()) != n {
				t.Fatalf("offline the folder holds %v, want %v; %d commits sent", got, want, len(r.d.st.requests())-n)
			}

			online()
			r.d.flush()
			for p, content := range map[string]string{"both.go": "by hand, on top of the agent's", "hand.go": "by hand", "new.go": "by hand", "agent.go": "v0", "dropped.go": "v0"} {
				if got := r.c.remoteContent("proj/" + p); got != content {
					t.Errorf("remote %s %q, want %q", p, got, content)
				}
				r.d.mustRead("proj/"+p, content)
			}
			r.c.noEntry("proj/gone.go")
			for _, p := range strings.Split(warned, ",") {
				if p == "proj/dropped.go" {
					continue
				}
				if _, content := r.c.conflictCopy(p, "Alpha"); !strings.HasPrefix(content, "agent") {
					t.Errorf("the conflict copy of %s holds %q", p, content)
				}
			}
			if got := r.d.lostPaths(); got != warned {
				t.Errorf("the warning names %q, want %q", got, warned)
			}
			for _, p := range r.d.names("proj") {
				if strings.Contains(p, "conflict from") && !strings.HasPrefix(p, "agent ") && !strings.HasPrefix(p, "late ") && !strings.HasPrefix(p, "made ") {
					t.Errorf("a conflict copy of a person's edit: %s", p)
				}
			}
		})
	}
}

// While the agent may still write, nothing in its folder is committed, renamed, restored or deleted,
// also by a flush of another session; the rest of the space syncs on.
func TestSyncNothingMovesInAFolderWhoseAgentMayStillWrite(t *testing.T) {
	c, a, b := syncedPair(t, map[string]string{"proj/a.txt": "v0", "proj/b.txt": "v0", "proj/old/c.txt": "v0", "other.txt": "v0"})
	lastAck, n := time.Now().Add(-time.Second), len(a.st.committedPaths())
	a.s.OnLeaseLost(testNS, "proj", lastAck, time.Time{})
	a.write("proj/a.txt", "agent")
	a.write("proj/new.txt", "agent")
	a.remove("proj/old")
	a.write("other.txt", "elsewhere")
	b.write("proj/b.txt", "new holder")
	b.flush()
	a.flush()
	a.rescan()
	if got := c.remoteContent("other.txt"); got != "elsewhere" {
		t.Fatalf("remote other.txt %q", got)
	}
	for _, p := range a.st.committedPaths()[n:] {
		if strings.HasPrefix(p, "proj") {
			t.Fatalf("committed %s while the agent may still write", p)
		}
	}
	a.mustRead("proj/a.txt", "agent")
	a.mustRead("proj/b.txt", "v0")
	if got := a.names("proj"); !slices.Equal(got, []string{"a.txt", "b.txt", "new.txt"}) {
		t.Fatalf("the folder holds %v", got)
	}

	a.s.OnLeaseLost(testNS, "proj", lastAck, tick())
	a.flush()
	a.mustRead("proj/a.txt", "v0")
	a.mustRead("proj/b.txt", "new holder")
	a.mustRead("proj/old/c.txt", "v0")
	for _, p := range []string{"proj/a.txt", "proj/new.txt"} {
		if _, content := c.conflictCopy(p, "Alpha"); content != "agent" {
			t.Fatalf("the conflict copy of %s holds %q", p, content)
		}
	}
	if got := a.lostPaths(); got != "proj/a.txt,proj/new.txt,proj/old" {
		t.Fatalf("the warning names %q", got)
	}
}

// A loss is kept with the sync state: a restarted device goes on with it, and one whose agent could
// still write ends at that start.
func TestSyncALossGoesOnAfterARestart(t *testing.T) {
	t.Run("its agent could still write", func(t *testing.T) {
		c, a, _ := syncedPair(t, map[string]string{"proj/a.txt": "v0"})
		lastAck := time.Now().Add(-time.Second)
		a.s.OnLeaseLost(testNS, "proj", lastAck, time.Time{})
		a.stop()
		a.write("proj/a.txt", "agent")
		tick()
		online := offline(a)
		a.start()
		tick()
		a.write("proj/hand.txt", "by hand")
		online()
		a.flush()
		if got := c.remoteContent("proj/hand.txt"); got != "by hand" {
			t.Fatalf("remote hand.txt %q", got)
		}
		if _, content := c.conflictCopy("proj/a.txt", "Alpha"); content != "agent" || c.remoteContent("proj/a.txt") != "v0" {
			t.Fatalf("the conflict copy holds %q, the remote file %q", content, c.remoteContent("proj/a.txt"))
		}
	})
	t.Run("its agent was gone", func(t *testing.T) {
		c, a, _ := syncedPair(t, map[string]string{"proj/dropped.txt": "v0", "proj/gone.txt": "v0", "proj/late.txt": "v0", "proj/x.txt": "v0"})
		lastAck := tick()
		online := offline(a)
		a.write("proj/late.txt", "agent")
		a.remove("proj/dropped.txt")
		a.s.OnLeaseLost(testNS, "proj", lastAck, tick())
		a.stop() // right after the report
		a.remove("proj/gone.txt")
		a.write("proj/x.txt", "by hand, while the daemon is stopped")
		a.start()
		a.write("proj/hand.txt", "by hand")
		online()
		a.flush()
		c.noEntry("proj/gone.txt")
		if c.remoteContent("proj/x.txt") != "by hand, while the daemon is stopped" || c.remoteContent("proj/hand.txt") != "by hand" {
			t.Fatal("a person's edits did not go up")
		}
		a.mustRead("proj/dropped.txt", "v0")
		if got := a.lostPaths(); got != "proj/dropped.txt,proj/late.txt" {
			t.Fatalf("the warning names %q", got)
		}
	})
}

// Two sessions in one folder: the reply of one was over before the lease was lost, so its report ends
// nothing for the other, whose agent may still write.
func TestSyncAReplyThatWasOverEndsNoOtherLoss(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"proj/a.txt": "v0"})
	lastAck := time.Now().Add(-time.Second)
	a.s.OnLeaseLost(testNS, "proj", lastAck, time.Time{})
	a.s.OnLeaseLost(testNS, "proj", lastAck, lastAck.Add(100*time.Millisecond))
	a.write("proj/a.txt", "agent")
	a.flush()
	a.mustRead("proj/a.txt", "agent")
	a.s.OnLeaseLost(testNS, "proj", lastAck, tick())
	a.flush()
	if _, content := c.conflictCopy("proj/a.txt", "Alpha"); content != "agent" {
		t.Fatalf("the conflict copy holds %q", content)
	}
}

// What a person deleted after the agent was gone stays deleted, also when the agent had deleted a part
// of it before.
func TestSyncADeleteAfterALossStays(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"team/proj/a.txt": "v0", "team/proj/dir/x.txt": "v0", "team/proj/dir/y.txt": "v0", "team/z.txt": "v0", "other.txt": "v0"})
	for _, by := range []string{"team/proj/dir", "team"} {
		online := offline(a)
		lastAck := tick()
		if a.exists("team/proj/dir/x.txt") {
			a.remove("team/proj/dir/x.txt")
		}
		a.s.OnLeaseLost(testNS, "team/proj", lastAck, tick())
		eventually(t, 5*time.Second, "the loss to be noted", func() bool {
			a.s.engine(testNS).mu.Lock()
			defer a.s.engine(testNS).mu.Unlock()
			return len(a.s.engine(testNS).lostReports) == 0
		})
		a.remove(by)
		online()
		a.flush()
		if got := c.remotePaths(by); len(got) != 0 || a.exists(by) {
			t.Fatalf("%s came back: the router holds %v", by, got)
		}
	}
}

// git gc of the lost run moved a branch's file into packed-refs: the branch is there, so nothing was
// deleted and nothing comes back.
func TestSyncABranchThatALostRunPackedIsNoDelete(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	x := objectID("x")
	a.gitRepo(x)
	a.flush()
	lastAck := tick()
	a.write(".git/packed-refs", "# pack-refs with: peeled fully-peeled sorted \n"+x+" refs/heads/main\n")
	a.remove(".git/refs/heads/main")
	a.s.OnLeaseLost(testNS, "", lastAck, tick())
	a.flush()
	if got := a.lostPaths(); got != "" {
		t.Fatalf("the warning names %q", got)
	}
}

// The new holder deletes a folder above the lost one: nothing goes until the loss is handled, then
// everything but the lost run's conflict copy, and with none the folder itself.
func TestSyncADeleteAboveALostFolderWaits(t *testing.T) {
	for _, wrote := range []bool{true, false} {
		c, a, b := syncedPair(t, map[string]string{"team/proj/a.txt": "v0", "team/proj/b.txt": "v0", "team/z.txt": "v0", "other.txt": "v0"})
		lastAck, want := time.Now().Add(-time.Second), "v0"
		a.s.OnLeaseLost(testNS, "team/proj", lastAck, time.Time{})
		if wrote {
			want = "agent"
			a.write("team/proj/a.txt", want)
		}
		b.remove("team")
		b.flush()
		a.apply()
		a.mustRead("team/proj/a.txt", want)
		a.mustRead("team/proj/b.txt", "v0")
		a.s.OnLeaseLost(testNS, "team/proj", lastAck, tick())
		a.flush()
		a.flush()
		if !wrote {
			if got := c.remotePaths("team"); len(got) != 0 || a.exists("team") {
				t.Fatalf("the deleted folder came back: the router holds %v", got)
			}
			continue
		}
		copyPath, content := c.conflictCopy("team/proj/a.txt", "Alpha")
		if content != "agent" {
			t.Fatalf("the conflict copy holds %q", content)
		}
		for _, p := range []string{"team/proj/a.txt", "team/proj/b.txt", "team/z.txt"} {
			c.noEntry(p)
			if a.exists(p) {
				t.Fatalf("%s is still here", p)
			}
		}
		a.mustRead(copyPath, "agent")
	}
}

// The lost run commits, and the person goes on with git before the router answers: he commits on top, or
// makes a branch of it. His git state has the run's commit in it, so the files of that commit stay too; put
// back, they would be changes that undo it with his next commit.
func TestSyncAPersonGoesOnWithGitAfterALostRun(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"a commit on top", "a branch of it", "nothing"} {
		t.Run(how, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac := r.devs[0]
			for _, f := range []string{"a.txt", "b.txt", "old.txt"} {
				mac.write(f, f+" v0\n")
			}
			mac.git("add", "-A")
			mac.git("commit", "-q", "-m", "files")
			before := mac.git("rev-parse", "HEAD")
			r.settle()
			lastAck := tick()
			mac.write("a.txt", "the agent's work\n")
			mac.git("mv", "old.txt", "new.txt")
			mac.git("commit", "-qam", "agent")
			agent := mac.git("rev-parse", "HEAD")
			mac.write("loose.txt", "never committed\n")
			until := tick()
			switch how {
			case "a commit on top":
				mac.write("b.txt", "by hand\n")
				mac.git("commit", "-qam", "by hand")
			case "a branch of it":
				mac.git("switch", "-q", "-c", "mywork")
				mac.write("b.txt", "by hand\n")
			}
			mac.s.OnLeaseLost(testNS, "", lastAck, until)
			mac.flush()
			r.settle()
			if how == "nothing" { // it all goes back together, with the commit on a branch of its own
				r.want(map[string]string{"main": before, from("main", "Mac", agent): agent})
				if st := mac.git("status", "--short", "--untracked-files=no"); st != "" {
					t.Fatalf("git status: %s", st)
				}
				return
			}
			for _, d := range r.devs {
				d.mustRead("a.txt", "the agent's work\n")
				d.mustRead("new.txt", "old.txt v0\n")
				if d.exists("old.txt") {
					t.Errorf("%s: the file that the agent moved is there twice", d.name)
				}
			}
			if got := mac.lostPaths(); got != "loose.txt" {
				t.Errorf("the warning names %q", got)
			}
			mac.git("add", "b.txt")
			mac.git("commit", "-q", "--allow-empty", "-m", "mine")
			if diff := mac.git("diff", "--stat", agent, "HEAD", "--", "a.txt", "new.txt", "old.txt"); diff != "" {
				t.Fatalf("the person's commits undo the agent's: %s", diff)
			}
		})
	}
}

// A session in a folder of a repository: its commits are above that folder, where a loss takes nothing back,
// so the files they have stay as well.
func TestSyncALostRunInAFolderOfARepository(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac := r.devs[0]
	mac.write("sub/a.txt", "v0\n")
	mac.write("sub/b.txt", "v0\n")
	mac.git("add", "-A")
	mac.git("commit", "-q", "-m", "files")
	r.settle()
	lastAck := tick()
	mac.write("sub/a.txt", "the agent's work\n")
	mac.git("commit", "-qam", "agent")
	mac.write("sub/b.txt", "not committed\n")
	mac.s.OnLeaseLost(testNS, "sub", lastAck, tick())
	mac.flush()
	r.settle()
	r.want(map[string]string{"main": mac.git("rev-parse", "main")})
	for _, d := range r.devs {
		d.mustRead("sub/a.txt", "the agent's work\n")
		d.mustRead("sub/b.txt", "v0\n")
	}
	if got := mac.lostPaths(); got != "sub/b.txt" {
		t.Errorf("the warning names %q", got)
	}
}

// What the loss puts back comes before a person's work of hours goes up, and after a restart in between too.
func TestSyncWhatALossPutsBackSurvivesARestart(t *testing.T) {
	c, a, _ := syncedPair(t, map[string]string{"proj/agent.go": "v0", "proj/dropped.go": "v0", "proj/hand.go": "v0"})
	online := offline(a)
	lastAck := tick()
	a.write("proj/agent.go", "agent")
	a.remove("proj/dropped.go")
	a.s.OnLeaseLost(testNS, "proj", lastAck, tick())
	a.write("proj/hand.go", "by hand")
	a.onGetBlob(func(string) error { return routerDown() }) // the link goes again as they are fetched
	online()
	if _, err := a.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("the files were fetched")
	}
	a.stop()
	a.onGetBlob(nil)
	a.start()
	a.flush()
	a.mustRead("proj/agent.go", "v0")
	a.mustRead("proj/dropped.go", "v0")
	if got := c.remoteContent("proj/hand.go"); got != "by hand" {
		t.Fatalf("remote hand.go %q", got)
	}
}

// Deletes and moves around the end of a lost run, told apart by when they were made. The files have an old
// time, which a move keeps.
func TestSyncDeletesAndMovesAroundALostRun(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(20*time.Millisecond))
	for _, p := range []string{"before.go", "agent.go", "moved.go", "dir/x.go", "dir/y.go", "hand.go"} {
		a.write("proj/"+p, p)
		a.setMtime("proj/"+p, time.Now().Add(-time.Hour))
	}
	a.flush()
	hang := make(chan struct{})
	started := make(chan struct{}, 1)
	a.st.mu.Lock()
	a.st.onCommitCtx = func(ctx context.Context, _ contract.CommitRequest) error { // the connection is dead
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-hang:
		case <-ctx.Done():
		}
		return routerDown()
	}
	a.st.mu.Unlock()
	a.remove("proj/before.go") // under the lease still; its commit hangs
	<-started
	a.write("proj/later.txt", "under the lease")
	time.Sleep(time.Second) // the watcher tells late
	lastAck := tick()
	a.write("proj/agent.go", "agent")
	for from, to := range map[string]string{"moved.go": "new.go", "dir": "folder"} {
		if err := os.Rename(a.abs("proj/"+from), a.abs("proj/"+to)); err != nil {
			t.Fatal(err)
		}
	}
	until := tick()
	a.s.OnLeaseLost(testNS, "proj", lastAck, until)
	time.Sleep(300 * time.Millisecond)
	a.remove("proj/hand.go") // by hand, while the engine would still wait for its request
	if err := os.Rename(a.abs("proj/later.txt"), a.abs("proj/mine.txt")); err != nil {
		t.Fatal(err)
	}
	a.st.mu.Lock()
	a.st.onCommitCtx = nil
	a.st.mu.Unlock()
	close(hang)
	a.flush()
	for _, p := range []string{"before.go", "hand.go", "new.go", "folder/x.go", "folder/y.go", "later.txt"} {
		c.noEntry("proj/" + p)
	}
	for _, p := range []string{"agent.go", "moved.go", "dir/x.go", "dir/y.go"} {
		a.mustRead("proj/"+p, p)
	}
	a.mustRead("proj/mine.txt", "under the lease")
	for _, p := range []string{"agent.go", "new.go", "folder/x.go", "folder/y.go"} {
		c.conflictCopy("proj/"+p, "Alpha")
	}
	if got := a.lostPaths(); got != "proj/agent.go,proj/dir,proj/folder/x.go,proj/folder/y.go,proj/moved.go,proj/new.go" {
		t.Errorf("the warning names %q", got)
	}
}
