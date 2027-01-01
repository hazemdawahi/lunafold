package sync

import (
	"context"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Two or three devices with one real repository, and the real git on each: when they move one branch
// at once, every commit stays on a branch that `git branch` lists on all of them (state.md §12.3,
// D-400), and an ordinary move leaves no branch behind.

// gitProgram is git itself, past the shim macOS puts before it.
var gitProgram = gosync.OnceValue(func() string {
	if out, err := exec.Command("git", "--exec-path").Output(); err == nil {
		if p := filepath.Join(strings.TrimSpace(string(out)), "git"); exec.Command(p, "--version").Run() == nil {
			return p
		}
	}
	return "git"
})

// tryGit runs git in folder dir of d, without the owner's settings.
func (d *device) tryGit(dir string, args ...string) (string, error) {
	cmd := exec.Command(gitProgram(), args...)
	cmd.Dir = d.abs(dir)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_EDITOR=true", "HOME="+d.stateDir,
		"GIT_AUTHOR_NAME="+d.name, "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME="+d.name, "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (d *device) git(args ...string) string {
	d.t.Helper()
	return d.gitIn("", args...)
}

func (d *device) gitIn(dir string, args ...string) string {
	d.t.Helper()
	out, err := d.tryGit(dir, args...)
	if err != nil {
		d.t.Fatalf("%s: git %v in %q: %v\n%s", d.name, args, dir, err, out)
	}
	return out
}

// relativePaths has git write the paths between the repository dir and its worktrees relative to each other. An older git than 2.48
// cannot, and the test ends.
func (d *device) relativePaths(dir string) {
	d.t.Helper()
	if usage, _ := d.tryGit(dir, "worktree", "add", "-h"); !strings.Contains(usage, "relative-paths") {
		d.t.Skip("this git writes no relative paths of worktrees")
	}
	d.gitIn(dir, "config", "worktree.useRelativePaths", "true")
}

// commitIn commits everything in the repository dir, with a file of its own named what.
func (d *device) commitIn(dir, what string) string {
	d.t.Helper()
	d.write(dir+"/"+what+".txt", what+"\n")
	d.gitIn(dir, "add", "-A")
	d.gitIn(dir, "commit", "-q", "-m", what)
	return d.gitIn(dir, "rev-parse", "HEAD")
}

// onCommit and onGetBlob set the hooks of the device's storage while its engine runs.
func (d *device) onCommit(fn func(contract.CommitRequest) error) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	d.st.onCommit = fn
}

func (d *device) onGetBlob(fn func(sha string) error) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	d.st.onGetBlob = fn
}

// onEngine runs fn on the goroutine of d's engine.
func (d *device) onEngine(fn func(ctx context.Context, e *engine) error) {
	d.t.Helper()
	e := d.s.engine(testNS)
	if err := e.call(testCtx(d.t), func(ctx context.Context) error { return fn(ctx, e) }); err != nil {
		d.t.Fatal(err)
	}
}

// commit makes a commit with a file of its own on the branch d has checked out.
func (d *device) commit(what string) string {
	d.t.Helper()
	d.write(what+".txt", what+"\n")
	d.git("add", what+".txt")
	d.git("commit", "-q", "-m", what)
	return d.git("rev-parse", "HEAD")
}

// repo is one real repository, synced to every device; base is its first commit, on main.
type repo struct {
	t    *testing.T
	c    *cluster
	devs []*device
	base string
}

// newRepo makes the repository on the first device; the git authority is the device named authority.
// The test runs beside the others of its kind: most of it is waiting for git and the disk.
func newRepo(t *testing.T, authority string, names ...string) *repo {
	t.Helper()
	return newRepoWith(t, authority, nil, names...)
}

func newRepoWith(t *testing.T, authority string, opts []deviceOption, names ...string) *repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Parallel()
	r := &repo{t: t, c: newCluster(t)}
	for _, n := range names {
		r.devs = append(r.devs, r.c.device(n, contract.DeviceLaptop, opts...))
	}
	a := r.devs[0]
	a.git("init", "-q", "-b", "main")
	r.base = a.commit("base")
	r.settle()
	r.c.mu.Lock()
	r.c.gitAuth = "dev_" + strings.ToLower(authority)
	r.c.mu.Unlock()
	return r
}

// settle syncs every device until nothing moves and nothing waits.
func (r *repo) settle() {
	r.t.Helper()
	deadline := time.Now().Add(time.Minute)
	for rest := 0; rest < 2; {
		head, waiting := r.c.base.Head(testNS), int64(0)
		for _, d := range r.devs {
			d.flush()
			d.apply()
			st := d.s.Status()[0]
			waiting += st.PendingUploads + st.PendingDownloads
		}
		if rest++; waiting > 0 || r.c.base.Head(testNS) != head {
			rest = 0
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("the devices do not come to rest: %d changes wait", waiting)
		}
		if waiting > 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// want fails unless `git branch` lists exactly these branches (name → commit) on every device, and
// each repository is whole.
func (r *repo) want(branches map[string]string) {
	r.t.Helper()
	for _, d := range r.devs {
		got := map[string]string{}
		for _, l := range strings.Split(d.git("branch", "--format=%(refname:short) %(objectname)"), "\n") {
			if name, id, ok := strings.Cut(l, " "); ok && !strings.HasPrefix(l, "(") {
				got[name] = id
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(branches) {
			r.t.Errorf("%s: `git branch` lists\n%v\nwant\n%v", d.name, got, branches)
		}
		d.git("fsck", "--connectivity-only")
	}
}

// told fails unless the warnings of all devices together are one conflict_branch for each of names,
// which it names.
func (r *repo) told(names ...string) {
	r.t.Helper()
	var all []string
	for _, d := range r.devs {
		for _, w := range d.report().Warnings {
			all = append(all, string(w.Code)+": "+w.Message)
		}
	}
	ok := len(all) == len(names)
	for _, n := range names {
		ok = ok && slices.ContainsFunc(all, func(m string) bool { return strings.HasPrefix(m, "conflict_branch: ") && strings.Contains(m, n) })
	}
	if !ok {
		r.t.Errorf("the devices say %q, want one line for each of %q", all, names)
	}
}

func from(branch, device, id string) string { return branch + "-from-" + device + "-" + id[:8] }

// orders are the two devices in the order in which their commits reach the router.
var orders = map[string][2]int{"the authority is first": {0, 1}, "the other one is first": {1, 0}}

func TestGitTwoDevicesCommitOnOneBranch(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server", "Laptop")
			mac, server := r.devs[0], r.devs[1]
			mine, theirs := mac.commit("mac"), server.commit("server")
			for _, i := range order {
				r.devs[i].flush()
			}
			// A device may be gone right after its flush: both commits are on a branch by then.
			r.c.mustEntry(".git/refs/heads/" + from("main", "Server", theirs))
			if got := r.c.remoteContent(".git/refs/heads/main"); got != mine+"\n" {
				t.Fatalf("main is %s after the flushes", got)
			}
			var lost []contract.FlushConflict
			if order[0] == 0 { // the server's own flush found the other commit there
				lost = []contract.FlushConflict{{Path: ".git/refs/heads/main", Copy: ".git/refs/heads/" + from("main", "Server", theirs)}}
			}
			if got, none := server.s.Conflicts(testNS), mac.s.Conflicts(testNS); !slices.Equal(got, lost) || len(none) != 0 {
				t.Errorf("the server's versions that lost their name: %+v, want %+v; the Mac's: %+v", got, lost, none)
			}
			r.settle()
			r.want(map[string]string{"main": mine, from("main", "Server", theirs): theirs})
			r.told(from("main", "Server", theirs))
			// The files of both are there, and the server's branch merges like any other.
			server.mustRead("mac.txt", "mac\n")
			mac.git("add", "-A")
			mac.git("commit", "-q", "-m", "the files")
			mac.git("merge", "-q", "-m", "both", from("main", "Server", theirs))
			mac.git("branch", "-D", from("main", "Server", theirs))
			r.settle()
			r.want(map[string]string{"main": mac.git("rev-parse", "HEAD")})
			r.told()
		})
	}
}

func TestGitThreeDevicesCommitAtOnce(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server", "Laptop")
	ids := map[string]string{}
	for _, d := range r.devs {
		ids[d.name] = d.commit(d.name)
	}
	for _, i := range []int{1, 2, 0} { // the authority's commit is the last to arrive
		r.devs[i].flush()
	}
	r.settle()
	r.want(map[string]string{"main": ids["Mac"], from("main", "Server", ids["Server"]): ids["Server"], from("main", "Laptop", ids["Laptop"]): ids["Laptop"]})
	r.told(from("main", "Server", ids["Server"]), from("main", "Laptop", ids["Laptop"]))
}

// Ordinary work, one device after the other, with all that git does to its files: no branch is kept
// and nobody is told anything.
func TestGitOrdinaryMovesKeepNothing(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac, server := r.devs[0], r.devs[1]
	turn := func(d *device, cmds ...string) {
		t.Helper()
		d.flush()
		d.apply()
		for _, c := range cmds {
			if name, ok := strings.CutPrefix(c, "+"); ok {
				d.commit(name)
				continue
			}
			d.git(strings.Fields(c)...)
		}
		d.flush()
	}
	turn(mac, "+one")
	turn(server, "+two", "gc -q", "+three")
	turn(mac, "commit -q --amend --allow-empty -m three-again", "pack-refs --all")
	turn(server, "checkout -q -b fix/login", "+login")
	turn(mac, "gc -q", "checkout -q main", "+four")
	turn(server, "checkout -q fix/login", "rebase -q main", "pack-refs --all")
	turn(mac, "checkout -q main", "merge -q --no-ff -m merged fix/login", "branch -d fix/login", "gc -q")
	turn(server, "checkout -q --detach", "commit -q --allow-empty -m loose", "checkout -q main", "tag v1", "+five", "pack-refs --all")
	turn(mac, "tag -f v1", "reset -q --hard HEAD~1", "+six")
	r.settle()
	r.want(map[string]string{"main": mac.git("rev-parse", "main")})
	r.told()
	for _, d := range r.devs {
		if refs := d.git("for-each-ref", "--format=%(refname)"); refs != "refs/heads/main\nrefs/tags/v1" {
			t.Errorf("%s: refs %q", d.name, refs)
		}
	}
}

// A commit that git packs away at once (git commit starts gc by itself) moves with one flush, a tag
// too, and packing alone sends no branch file.
func TestGitOneFlushTakesAPackedCommit(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac, server := r.devs[0], r.devs[1]
	mac.git("branch", "fix/login")
	mac.git("tag", "v1")
	r.settle()
	id := mac.commit("mac")
	mac.git("branch", "new", id)
	mac.git("tag", "-f", "v1", id)
	mac.git("gc", "-q")
	mac.flush()
	server.apply()
	want := fmt.Sprintf("%s fix/login\n%s main\n%s new\n%s v1", r.base, id, id, id)
	if got := server.git("for-each-ref", "--format=%(objectname) %(refname:short)"); got != want {
		t.Fatalf("after one flush the server has\n%s\nwant\n%s", got, want)
	}
	n := len(mac.st.requests())
	mac.git("pack-refs", "--all")
	r.settle()
	for _, req := range mac.st.requests()[n:] {
		for _, ch := range req.Changes {
			if ch.Path != ".git/packed-refs" {
				t.Errorf("packing sent %s %s", ch.Op, ch.Path)
			}
		}
	}
	r.want(map[string]string{"main": id, "new": id, "fix/login": r.base})
	r.told()
}

// A packed-refs comes from another device: it never makes this one write anything but a ref, the
// first one of a repository and a later one.
func TestGitPackedRefsNameNoOtherFile(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop)
	d.gitRepo(objectID("x"))
	d.flush()
	for _, id := range []string{objectID("x"), objectID("y")} {
		d.write(".git/packed-refs", id+" shallow\n"+id+" refs/../commondir\n"+id+" refs/heads//x\n"+id+" /refs/y\n"+id+" refs/heads/"+id[:4]+"\n")
		d.flush()
		d.mustRead(".git/refs/heads/"+id[:4], id+"\n")
		if got := d.names(".git"); !slices.Equal(got, []string{"HEAD", "config", "index", "objects", "packed-refs", "refs"}) {
			t.Fatalf(".git holds %v", got)
		}
	}
}

// git gc, run by hand or by git itself after a commit, moves branches into packed-refs.
func TestGitPackedBranches(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		for _, base := range []string{"a loose main", "a packed main"} {
			start := func(t *testing.T) (r *repo, mac, server *device, sync func()) {
				r = newRepo(t, "Mac", "Mac", "Server")
				if base == "a packed main" {
					r.devs[0].git("gc", "-q")
					r.settle()
					// As a device from before this rule leaves it: main in packed-refs only, everywhere.
					for _, d := range r.devs {
						d.stop()
						_ = os.Remove(d.abs(".git/refs/heads/main"))
					}
					e := r.c.mustEntry(".git/refs/heads/main")
					r.c.commitAs("dev_old", "Old", contract.Delete(e.Path, contract.BaseVersion(e.Version), false))
					for _, d := range r.devs {
						d.start()
					}
				}
				return r, r.devs[0], r.devs[1], func() {
					for _, i := range order {
						r.devs[i].flush()
					}
					r.settle()
				}
			}
			t.Run(base+", both commit and pack, "+name, func(t *testing.T) {
				r, mac, server, sync := start(t)
				mine, theirs := mac.commit("mac"), server.commit("server")
				mac.git("gc", "-q")
				server.git("pack-refs", "--all")
				sync()
				r.want(map[string]string{"main": mine, from("main", "Server", theirs): theirs})
				r.told(from("main", "Server", theirs))
			})
			for i, who := range []string{"the authority", "the other one"} {
				t.Run(base+", "+who+" only packs, "+name, func(t *testing.T) {
					r, _, _, sync := start(t)
					packs, commits := r.devs[i], r.devs[1-i]
					id := commits.commit("work")
					packs.git("branch", "old", "main~0")
					packs.git("gc", "-q")
					sync()
					r.want(map[string]string{"main": id, "old": r.base})
					r.told()
				})
			}
		}
	}
}

// Both rewrite packed-refs at once, and the one that stays still has the old commit of a branch, as
// git leaves it there while the branch has a file: the branch does not go back to it.
func TestGitBothRewritePackedRefs(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			mac.git("branch", "fix")
			mac.git("branch", "old")
			mac.git("pack-refs", "--all")
			r.settle()
			mac.git("checkout", "-q", "fix")
			id := mac.commit("fix")
			r.settle()
			server.git("branch", "-D", "old")
			mac.git("pack-refs", "--all")
			for _, i := range order {
				r.devs[i].flush()
			}
			r.settle()
			want := map[string]string{"main": r.base, "fix": id}
			if order[0] == 0 {
				want["old"] = r.base // the packed-refs that came first has it
			}
			r.want(want)
			r.told()
		})
	}
}

// The repository is on a drive that is mounted in the workspace. A branch that git had packed gets its file back when the
// other computer's packed-refs comes without it; that file is on the drive like the others, so its delete goes up.
func TestGitAPackedBranchOnADrive(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	newInsideDrive(a, "repo", true)
	a.gitIn("repo", "init", "-q", "-b", "main")
	a.commitIn("repo", "base")
	a.gitIn("repo", "branch", "side")
	for range 2 {
		a.flush()
		b.apply()
	}
	c.mu.Lock()
	c.gitAuth = "dev_beta"
	c.mu.Unlock()
	b.gitIn("repo", "tag", "v1")
	b.gitIn("repo", "pack-refs", "--no-all")
	b.flush()
	a.gitIn("repo", "pack-refs", "--all")
	a.flush()
	a.gitIn("repo", "branch", "-D", "side")
	for range 2 {
		a.flush()
		b.apply()
	}
	for _, d := range []*device{a, b} {
		if got := d.gitIn("repo", "branch", "--format=%(refname:short)"); got != "main" {
			t.Errorf("%s has the branches %q", d.name, got)
		}
	}
}

// A file that names a commit nobody else has is never replaced unseen, whatever git is doing at that
// moment.
func TestGitCommitsWhileTheOtherOneArrives(t *testing.T) {
	t.Parallel()
	t.Run("the losing device commits again while git holds its lock", func(t *testing.T) {
		r := newRepo(t, "Mac", "Mac", "Server")
		mac, server := r.devs[0], r.devs[1]
		mine := mac.commit("mac")
		mac.flush()
		first := server.commit("first")
		server.onCommit(func(req contract.CommitRequest) error { // git starts its next command as the refusal comes back
			if slices.ContainsFunc(req.Changes, func(ch contract.Change) bool { return ch.Path == ".git/refs/heads/main" }) {
				server.write(".git/index.lock", "")
			}
			return nil
		})
		server.flush()
		server.onCommit(nil)
		server.remove(".git/index.lock")
		second := server.commit("second")
		if parent := server.git("rev-parse", second+"~1"); parent != first {
			t.Fatalf("the replacement did not wait: the second commit is on %s", parent)
		}
		r.settle()
		r.want(map[string]string{"main": mine, from("main", "Server", first): first, from("main", "Server", second): second})
	})
	t.Run("the other device commits again while the authority replaces its first commit", func(t *testing.T) {
		r := newRepo(t, "Mac", "Mac", "Server")
		mac, server := r.devs[0], r.devs[1]
		first := server.commit("first")
		server.flush()
		mine := mac.commit("mac")
		var second string
		mac.onCommit(func(req contract.CommitRequest) error {
			for _, ch := range req.Changes {
				if second == "" && ch.Path == ".git/refs/heads/"+from("main", "Server", first) {
					second = server.commit("second")
					server.flush()
				}
			}
			return nil
		})
		mac.flush()
		mac.onCommit(nil)
		r.settle()
		if second == "" {
			t.Fatal("the Mac kept nothing")
		}
		r.want(map[string]string{"main": mine, from("main", "Server", first): first, from("main", "Server", second): second})
	})
	t.Run("git is in the middle of a commit", func(t *testing.T) {
		r := newRepo(t, "Mac", "Mac", "Server")
		mac, server := r.devs[0], r.devs[1]
		// git on the server has checked that main did not move and holds its lock, its new commit in it.
		theirs := server.git("commit-tree", "-p", "main", "-m", "server", "main^{tree}")
		server.write(".git/refs/heads/main.lock", theirs+"\n")
		mine := mac.commit("mac")
		mac.flush()
		server.apply()
		if err := os.Rename(server.abs(".git/refs/heads/main.lock"), server.abs(".git/refs/heads/main")); err != nil {
			t.Fatal(err)
		}
		r.settle()
		r.want(map[string]string{"main": mine, from("main", "Server", theirs): theirs})
	})
	t.Run("the same, for a branch that was deleted elsewhere", func(t *testing.T) {
		r := newRepo(t, "Mac", "Mac", "Server")
		mac, server := r.devs[0], r.devs[1]
		mac.git("branch", "fix")
		r.settle()
		theirs := server.git("commit-tree", "-p", "fix", "-m", "server", "fix^{tree}")
		server.write(".git/refs/heads/fix.lock", theirs+"\n")
		mac.git("branch", "-D", "fix")
		mac.flush()
		server.apply()
		if !server.exists(".git/refs/heads/fix") {
			t.Fatal("the branch went while git held its lock")
		}
		if err := os.Rename(server.abs(".git/refs/heads/fix.lock"), server.abs(".git/refs/heads/fix")); err != nil {
			t.Fatal(err)
		}
		r.settle()
		r.want(map[string]string{"main": r.base, "fix": theirs})
	})
	t.Run("the same, for a branch that became a folder of branches elsewhere", func(t *testing.T) {
		r := newRepo(t, "Mac", "Mac", "Server")
		mac, server := r.devs[0], r.devs[1]
		mac.git("branch", "fix")
		r.settle()
		theirs := server.git("commit-tree", "-p", "fix", "-m", "server", "fix^{tree}")
		server.write(".git/refs/heads/fix.lock", theirs+"\n")
		mac.git("branch", "-D", "fix")
		mac.git("branch", "fix/login")
		mac.flush()
		server.apply()
		if err := os.Rename(server.abs(".git/refs/heads/fix.lock"), server.abs(".git/refs/heads/fix")); err != nil {
			t.Fatal(err) // the folder came while git held the lock of the branch
		}
		r.settle()
		r.want(map[string]string{"main": r.base, "fix/login": r.base, from("fix", "Server", theirs): theirs})
	})
	t.Run("a branch moves again before a folder of branches takes its place", func(t *testing.T) {
		r := newRepo(t, "Mac", "Mac", "Server")
		mac, server := r.devs[0], r.devs[1]
		one := mac.git("commit-tree", "-p", "main", "-m", "one", "main^{tree}")
		mac.git("branch", "fix", one)
		two := server.git("commit-tree", "-p", "main", "-m", "two", "main^{tree}")
		server.git("branch", "fix/login", two)
		server.flush()
		mac.onCommit(func(req contract.CommitRequest) error { // git starts its next command as the refusal comes back
			if slices.ContainsFunc(req.Changes, func(ch contract.Change) bool { return ch.Path == ".git/refs/heads/fix" }) {
				mac.write(".git/index.lock", "")
			}
			return nil
		})
		mac.flush()
		mac.onCommit(nil)
		// git has its next commit in the lock of the branch when the folder is let in, and in the branch
		// right after.
		three := mac.git("commit-tree", "-p", one, "-m", "three", one+"^{tree}")
		mac.write(".git/refs/heads/fix.lock", three+"\n")
		mac.remove(".git/index.lock")
		mac.onEngine(func(ctx context.Context, e *engine) error { // in one go: no scan sees the commit first
			letIn := func() error {
				e.deferAt = e.clock().Now()
				return e.retryDeferred(ctx)
			}
			if err := letIn(); err != nil {
				return err
			}
			if err := os.Rename(mac.abs(".git/refs/heads/fix.lock"), mac.abs(".git/refs/heads/fix")); err != nil {
				return err // the folder came while git held the lock of the branch
			}
			return letIn()
		})
		r.settle()
		r.want(map[string]string{"main": r.base, "fix/login": two, from("fix", "Mac", one): one, from("fix", "Mac", three): three})
	})
}

// downloadHook sees what a download is about to put in place, after the look at what it replaces.
type downloadHook func(data []byte)

func (h downloadHook) Write(p []byte) (int, error) { h(p); return len(p), nil }

// onDownload is the hook, when set. The writer is swapped once, before any engine runs, as for diskFull.
var onDownload atomic.Pointer[downloadHook]

func init() {
	plain := downloadWriter
	downloadWriter = func(w io.Writer) io.Writer {
		if h := onDownload.Load(); h != nil {
			return io.MultiWriter(*h, plain(w))
		}
		return plain(w)
	}
}

// git moves a branch after its replacement was prepared and looked at, and before it is in place: the
// second try looks again.
func TestGitBranchMovesWhileItsReplacementIsWritten(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	x, y, w, u := objectID("x"), objectID("alpha work"), objectID("beta work"), objectID("beta again")
	a.gitRepo(x)
	a.flush()
	b.apply()
	c.mu.Lock()
	c.gitAuth = "dev_alpha"
	c.mu.Unlock()
	a.writeObject(y)
	a.write(".git/refs/heads/main", y+"\n")
	a.flush()
	b.writeObject(w)
	b.writeObject(u)
	b.write(".git/refs/heads/main", w+"\n")
	var once gosync.Once
	commit := downloadHook(func(data []byte) {
		if string(data) != y+"\n" {
			return
		}
		once.Do(func() { // as git does it: the new commit into the lock, the lock onto the branch
			lock := b.abs(".git/refs/heads/main.lock")
			if err := os.WriteFile(lock, []byte(u+"\n"), 0o644); err != nil {
				t.Error(err)
			}
			if err := os.Rename(lock, b.abs(".git/refs/heads/main")); err != nil {
				t.Error(err)
			}
		})
	})
	onDownload.Store(&commit)
	t.Cleanup(func() { onDownload.Store(nil) })
	for range 3 {
		b.flush()
	}
	b.mustRead(".git/refs/heads/main", y+"\n")
	for _, id := range []string{w, u} {
		if got := c.remoteContent(".git/refs/heads/main-from-Beta-" + id[:8]); got != id+"\n" {
			t.Fatalf("main-from-Beta-%s holds %q", id[:8], got)
		}
	}
}

func TestGitDetachedHead(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		both := func(r *repo) {
			for _, i := range order {
				r.devs[i].flush()
			}
			r.settle()
		}
		t.Run("a commit without a branch, "+name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			mac.git("checkout", "-q", "-b", "fix")
			server.git("checkout", "-q", "--detach")
			theirs := server.commit("server")
			both(r)
			r.want(map[string]string{"main": r.base, "fix": r.base, from("detached", "Server", theirs): theirs})
			r.told(from("detached", "Server", theirs))
		})
		t.Run("a commit without a branch in a linked worktree, "+name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			mac.relativePaths("") // so that the entry leads to the same folder on both
			mac.git("worktree", "add", "-q", "--detach", "side")
			r.settle()
			mac.git("-C", "side", "commit", "-q", "--allow-empty", "-m", "mac")
			mine := mac.git("-C", "side", "rev-parse", "HEAD")
			theirs := server.git("commit-tree", "-p", "main", "-m", "server", "main^{tree}")
			server.write(".git/worktrees/side/HEAD", theirs+"\n")
			both(r)
			for _, d := range r.devs {
				d.mustRead(".git/worktrees/side/HEAD", mine+"\n")
			}
			r.want(map[string]string{"main": r.base, from("detached", "Server", theirs): theirs})
		})
		t.Run("two HEADs at one commit without a branch, "+name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			mac.relativePaths("") // so that the entry leads to the same folder on both
			mac.git("worktree", "add", "-q", "--detach", "side")
			r.settle()
			mac.git("checkout", "-q", "-b", "fix")
			mac.git("-C", "side", "commit", "-q", "--allow-empty", "-m", "mac")
			server.git("checkout", "-q", "--detach")
			theirs := server.commit("server")
			server.write(".git/worktrees/side/HEAD", theirs+"\n")
			both(r)
			r.want(map[string]string{"main": r.base, "fix": r.base, from("detached", "Server", theirs): theirs})
		})
		for _, at := range []string{"v1", "main"} {
			t.Run("a checkout of "+at+" names nothing new, "+name, func(t *testing.T) {
				r := newRepo(t, "Mac", "Mac", "Server")
				mac, server := r.devs[0], r.devs[1]
				mac.git("tag", "-a", "v1", "-m", "v1")
				mac.git("pack-refs", "--all")
				main := mac.commit("later")
				r.settle()
				mac.git("checkout", "-q", "-b", "fix")
				server.git("checkout", "-q", "--detach", at)
				both(r)
				r.want(map[string]string{"main": main, "fix": main})
				r.told()
			})
		}
	}
}

func TestGitRebaseAgainstACommit(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			mac.git("checkout", "-q", "-b", "fix")
			mac.commit("one")
			mac.commit("two")
			mac.git("checkout", "-q", "main")
			main := mac.commit("three")
			mac.git("checkout", "-q", "fix")
			r.settle()
			// The server rebases the branch while the Mac commits on it.
			server.git("reset", "-q", "--hard")
			server.git("rebase", "-q", "main")
			rebased := server.git("rev-parse", "fix")
			mine := mac.commit("four")
			for _, i := range order {
				r.devs[i].flush()
			}
			r.settle()
			r.want(map[string]string{"main": main, "fix": mine, from("fix", "Server", rebased): rebased})
			r.told(from("fix", "Server", rebased))
			if n := mac.git("rev-list", "--count", main+".."+from("fix", "Server", rebased)); n != "2" {
				t.Errorf("the kept branch has %s commits after main, want both rebased ones", n)
			}
		})
	}
}

// Both work with one repository elsewhere too, and get a commit from there before the sync brings it:
// that is an ordinary move.
func TestGitBothPull(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T, authority string) (r *repo, origin string) {
		r = newRepo(t, authority, "Mac", "Server")
		origin = filepath.Join(t.TempDir(), "origin.git")
		r.devs[0].git("clone", "-q", "--bare", ".", origin)
		r.devs[0].git("remote", "add", "origin", origin)
		r.settle()
		return r, origin
	}
	for name, order := range orders {
		t.Run("the same commit, "+name, func(t *testing.T) {
			r, origin := start(t, "Mac")
			id := r.devs[0].git("-C", origin, "commit-tree", "-p", "main", "-m", "pushed", "main^{tree}")
			r.devs[0].git("-C", origin, "update-ref", "refs/heads/main", id)
			for _, d := range r.devs {
				d.git("pull", "-q", "--ff-only", "origin", "main")
			}
			first, second := r.devs[order[0]], r.devs[order[1]]
			var once gosync.Once // the first one's commit lands between the second one's pull and its commit
			second.onCommit(func(contract.CommitRequest) error { once.Do(func() { first.flush() }); return nil })
			second.flush()
			second.onCommit(nil)
			r.settle()
			r.want(map[string]string{"main": id})
			r.told()
		})
	}
	t.Run("the authority goes on from the commit it pulled", func(t *testing.T) {
		r, _ := start(t, "Server")
		mac, server := r.devs[0], r.devs[1]
		mac.commit("mac")
		mac.git("push", "-q", "origin", "main")
		server.git("pull", "-q", "--ff-only", "origin", "main")
		id := server.commit("server")
		mac.flush()
		server.flush()
		r.settle()
		r.want(map[string]string{"main": id})
		r.told()
	})
}

// What git's log of a branch says about the commit the router has (a) and the one here (b).
func TestGitBranchLog(t *testing.T) {
	d := newCluster(t).device("Mac", contract.DeviceLaptop)
	none, a, b, x := strings.Repeat("0", 40), objectID("a"), objectID("b"), objectID("x")
	for _, tc := range []struct {
		what string
		log  []string // the commit before and the commit after
		want string
		did  []string // what git did in the last steps; the others are commits
	}{
		{"no log", nil, "unsure", nil},
		{"from a to b", []string{none, a, a, x, x, b}, "yes", nil},
		{"never at a", []string{none, x, x, b}, "no", nil},
		{"a came with the log of another device", []string{none, a, x, b}, "no", nil},
		{"b was written without the log", []string{none, a, a, x}, "unsure", nil},
		{"a pull, then commits", []string{none, x, x, a, a, b}, "yes", []string{"pull: Fast-forward", "merge side: Merge made by the 'ort' strategy."}},
		{"the commit after a was amended", []string{none, a, a, x, x, b}, "yes", []string{"commit (amend): work"}},
		// Another device chose a again, which this one had left: only this device's own a is an old one then.
		{"a was amended", []string{none, a, a, x, x, b}, "unsure", []string{"commit (amend): work", "commit: work"}},
		{"a reset", []string{none, a, a, x, x, b}, "unsure", []string{"reset: moving to HEAD~1", "commit: work"}},
		{"a rebase", []string{none, a, a, b}, "unsure", []string{"rebase (finish): refs/heads/main onto " + x}},
		{"a pull that rebased", []string{none, a, a, b}, "unsure", []string{"pull --rebase (finish): refs/heads/main onto " + x}},
	} {
		d.remove(".git/logs")
		var log strings.Builder
		for i := 0; i < len(tc.log); i += 2 {
			did := "commit: work"
			if n := i/2 - (len(tc.log)/2 - len(tc.did)); n >= 0 {
				did = tc.did[n]
			}
			fmt.Fprintf(&log, "%s %s Mac <t@example.com> 1700000000 +0000\t%s\n", tc.log[i], tc.log[i+1], did)
		}
		if tc.log != nil {
			d.write(".git/logs/refs/heads/main", log.String())
		}
		d.onEngine(func(_ context.Context, e *engine) error {
			_, old := refFile(a)
			_, now := refFile(b)
			for _, own := range []bool{false, true} {
				if got := e.wentOn(".git", "refs/heads/main", old, now, own); got != (tc.want == "yes" || tc.want == "unsure" && own) {
					t.Errorf("%s: %v, want %s (own: %v)", tc.what, got, tc.want, own)
				}
			}
			return nil
		})
	}
}

// git never moves a branch that a rebase holds, and `git rebase --abort` sets it back to where the rebase
// began. A commit that another device made on it meanwhile goes on a branch beside it; a rebase that
// another device ends is an ordinary move.
func TestGitBranchThatIsBeingRebased(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"it is given up", "it goes on", "it ends first", "it goes on elsewhere"} {
		t.Run(how, func(t *testing.T) {
			clk := fakes.NewClock(time.Now())
			r := newRepoWith(t, "Mac", []deviceOption{withClock(clk)}, "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			mac.git("checkout", "-q", "-b", "fix")
			mac.write("base.txt", "fix\n")
			mac.git("commit", "-qam", "fix")
			fix := mac.git("rev-parse", "HEAD")
			mac.git("checkout", "-q", "main")
			mac.write("base.txt", "main\n")
			mac.git("commit", "-qam", "main")
			main := mac.git("rev-parse", "HEAD")
			mac.git("checkout", "-q", "fix")
			r.settle()
			server.git("reset", "-q", "--hard")
			if out, err := server.tryGit("", "rebase", "main"); err == nil {
				t.Fatalf("the rebase does not stop: %s", out)
			}
			ends := func(d *device) string {
				d.write("base.txt", "both\n")
				d.git("add", "base.txt")
				d.git("rebase", "--continue")
				return d.git("rev-parse", "HEAD")
			}
			rest := func() { // what waits is tried again on the fake clock
				for range 6 {
					clk.Advance(20 * time.Second)
					server.apply()
				}
				r.settle()
			}
			if how == "it goes on elsewhere" {
				r.settle()
				done := ends(mac)
				mac.flush()
				rest()
				r.want(map[string]string{"main": main, "fix": done})
				r.told()
				return
			}
			mine := mac.commit("mac") // before the server's rebase comes here
			mac.flush()
			server.apply()
			if got, _ := server.read(".git/refs/heads/fix"); got != fix+"\n" {
				t.Fatalf("fix moved under the rebase to %s", got)
			}
			want := map[string]string{"main": main, "fix": fix, from("fix", "Mac", mine): mine}
			if how == "it ends first" {
				done := ends(server)
				want = map[string]string{"main": main, "fix": mine, from("fix", "Server", done): done}
			}
			rest()
			switch how {
			case "it is given up":
				server.git("rebase", "--abort")
			case "it goes on":
				want["fix"] = ends(server)
			}
			r.settle()
			r.want(want)
			r.told(slices.DeleteFunc(slices.Collect(maps.Keys(want)), func(b string) bool { return !strings.Contains(b, "-from-") })...)
		})
	}
}

// A merge that waits for its commit belongs to its index. When that index loses, so does the merge: the
// other side's next commit would count the branch as merged and have none of its files.
func TestGitAMergeGoesWithItsIndex(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T, authority string) (r *repo, mac, server *device) {
		r = newRepo(t, authority, "Mac", "Server")
		mac, server = r.devs[0], r.devs[1]
		mac.git("checkout", "-q", "-b", "side")
		mac.write("side.txt", "the work on side\n")
		mac.write("base.txt", "side\n")
		mac.git("add", "-A")
		mac.git("commit", "-qm", "side")
		mac.git("checkout", "-q", "main")
		mac.write("base.txt", "main\n")
		mac.git("commit", "-qam", "main")
		r.settle()
		server.git("reset", "-q", "--hard")
		if out, err := server.tryGit("", "merge", "side"); err == nil {
			t.Fatalf("the merge does not stop: %s", out)
		}
		return r, mac, server
	}
	for first, order := range map[string][2]int{"the Mac": {0, 1}, "the server": {1, 0}} {
		for _, authority := range []string{"Mac", "Server"} {
			t.Run(first+" first, authority "+authority, func(t *testing.T) {
				r, mac, _ := start(t, authority)
				mac.commit("mac")
				for _, i := range order {
					r.devs[i].flush()
				}
				r.settle()
				for _, d := range r.devs {
					for _, f := range operation {
						if d.exists(".git/" + f) {
							t.Errorf("%s still has %s", d.name, f)
						}
					}
				}
				mac.write("again.txt", "x")
				mac.git("add", "again.txt")
				mac.git("commit", "-q", "-m", "the Mac goes on")
				if parents := strings.Fields(mac.git("log", "-1", "--format=%P")); len(parents) != 1 || mac.git("rev-list", "--count", "main..side") != "1" {
					t.Fatalf("side counts as merged: parents %v, files %s", parents, mac.git("ls-tree", "--name-only", "HEAD"))
				}
				mac.git("add", "-A") // the server's files lie here
				mac.git("commit", "-q", "-m", "the files")
				mac.git("merge", "-q", "-m", "both", "-X", "ours", "side")
				r.settle()
			})
		}
	}
	t.Run("another device ends it", func(t *testing.T) {
		r, mac, _ := start(t, "Mac")
		r.settle()
		mac.write("base.txt", "both\n")
		mac.git("add", "base.txt")
		mac.git("commit", "-q", "-m", "merged")
		if parents := strings.Fields(mac.git("log", "-1", "--format=%P")); len(parents) != 2 || !strings.Contains(mac.git("ls-tree", "--name-only", "HEAD"), "side.txt") {
			t.Fatalf("parents %v, files %s", parents, mac.git("ls-tree", "--name-only", "HEAD"))
		}
		r.settle()
		r.want(map[string]string{"main": mac.git("rev-parse", "main"), "side": mac.git("rev-parse", "side")})
	})
}

// One device commits, or checks out another branch, while the other one stages a change. Only one side moved
// the branch, so it moves everywhere, and its index comes with it, whoever the git authority is: beside the
// other index the next commit would take the committed files out again.
func TestGitTheIndexGoesWithWhatIsCheckedOut(t *testing.T) {
	t.Parallel()
	for first, order := range map[string][2]int{"the Mac": {0, 1}, "the server": {1, 0}} {
		for _, authority := range []string{"Mac", "Server"} {
			for _, does := range []string{"commits", "switches"} {
				t.Run("the Mac "+does+", "+first+" first, authority "+authority, func(t *testing.T) {
					r := newRepo(t, authority, "Mac", "Server")
					mac, server := r.devs[0], r.devs[1]
					mac.git("branch", "other", mac.git("commit-tree", "-p", "main", "-m", "other", "main^{tree}"))
					r.settle()
					server.write("agent.txt", "staged\n")
					server.git("add", "agent.txt")
					if does == "switches" {
						mac.git("switch", "-q", "other")
					}
					mine := mac.commit("mac")
					for _, i := range order {
						r.devs[i].flush()
					}
					r.settle()
					for _, d := range r.devs {
						if st := d.git("status", "--short"); st != "?? agent.txt" || d.git("rev-parse", "HEAD") != mine {
							t.Errorf("%s: HEAD %s, git status %q", d.name, d.git("rev-parse", "HEAD"), st)
						}
					}
					server.git("add", "agent.txt")
					server.git("commit", "-q", "-m", "agent")
					if files := server.git("ls-tree", "--name-only", "HEAD"); files != "agent.txt\nbase.txt\nmac.txt" {
						t.Fatalf("the agent's commit holds %q", files)
					}
					r.settle()
					r.told()
				})
			}
		}
	}
}

// git gc puts the objects into a pack. The pack goes up before the objects go, so that the lid can close at
// any time and the other device still has its history.
func TestGitGcSendsItsPackFirst(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac := r.devs[0]
	for i := range 4 {
		mac.commit(fmt.Sprint("c", i))
	}
	r.settle()
	n := len(mac.st.requests())
	mac.git("gc", "-q")
	mac.flush()
	pack, gone := -1, -1
	for i, req := range mac.st.requests()[n:] {
		for _, ch := range req.Changes {
			switch {
			case ch.Op == contract.OpPut && strings.HasSuffix(ch.Path, ".pack"):
				pack = i
			case ch.Op == contract.OpDelete && strings.HasPrefix(ch.Path, ".git/objects/") && gone < 0:
				gone = i
			}
		}
	}
	if pack < 0 || gone <= pack {
		t.Fatalf("the pack went up in commit %d, the first object went in commit %d", pack, gone)
	}
	r.settle()
	r.want(map[string]string{"main": mac.git("rev-parse", "main")})
}

// git's own list of its packs stays on each computer (state.md §12.1): beside a list with a pack that the other one deleted, git
// does not find the objects in the packs that are there.
func TestGitPackListStaysHome(t *testing.T) {
	t.Parallel()
	for _, list := range []string{"multi-pack-index write", "multi-pack-index write --incremental"} {
		t.Run(list, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Linux")
			mac, linux := r.devs[0], r.devs[1]
			for i := range 3 {
				mac.commit(fmt.Sprint("in pack ", i))
				mac.git("repack", "-q")
			}
			r.settle()
			old, err := filepath.Glob(linux.abs(".git/objects/pack/pack-*.idx"))
			if err != nil || len(old) != 3 {
				t.Fatalf("Linux has the packs %q, %v", old, err)
			}
			mac.git("repack", "-q", "-a")
			r.settle()
			args := append(strings.Fields(list), "--preferred-pack="+filepath.Base(old[0]))
			if out, err := linux.tryGit("", args...); err != nil {
				t.Skipf("this git cannot do that: %s", out)
			}
			mac.git("repack", "-q", "-a", "-d")
			r.settle()
			for _, d := range r.devs {
				d.git("rev-list", "--objects", "--all")
				if got := d.git("fsck", "--no-dangling", "--no-progress"); got != "" {
					t.Errorf("%s: git fsck says\n%s", d.name, got)
				}
			}
			for _, p := range r.c.remotePaths(".git/objects/pack") {
				if strings.Contains(p, "multi-pack-index") {
					t.Errorf("the router has %s", p)
				}
			}
		})
	}
}

// git commit packs by itself in the background. When two of those run at once, or one is stopped, git goes on with a pack that has
// its working name still, and deletes the objects that are in it.
func TestGitPackWithItsWorkingName(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Linux")
	mac, linux := r.devs[0], r.devs[1]
	id := mac.commit("packed at once")
	r.settle()
	whole := func(when string) {
		t.Helper()
		r.settle()
		for _, d := range r.devs {
			if got := d.git("fsck", "--no-dangling", "--no-progress"); got != "" {
				t.Errorf("%s: %s, git fsck says\n%s", when, d.name, got)
			}
			d.git("cat-file", "-e", id)
		}
	}
	mac.git("repack", "-q", "-a", "-d")
	packs, err := filepath.Glob(mac.abs(".git/objects/pack/pack-*"))
	if err != nil || len(packs) < 2 {
		t.Fatalf("the Mac has the packs %q, %v", packs, err)
	}
	for _, p := range packs {
		if err := os.Rename(p, filepath.Join(filepath.Dir(p), ".tmp-412-"+filepath.Base(p))); err != nil {
			t.Fatal(err)
		}
	}
	whole("the pack has its working name")
	linux.git("multi-pack-index", "write")
	mac.git("gc", "-q")
	whole("the next gc took it away")
}

// A deleted repository goes as a whole: its folders after the objects, also when another device writes at the
// same moment, so that its entries go one by one. Objects of the other device are no exception.
func TestGitADeletedRepositoryGoesAsAWhole(t *testing.T) {
	for _, alone := range []bool{true, false} {
		t.Run(fmt.Sprint("alone ", alone), func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			mac.write("proj/a.txt", "a\n")
			for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "one"}} {
				if out, err := mac.tryGit("proj", args...); err != nil {
					t.Fatal(out)
				}
			}
			r.settle()
			if out, err := server.tryGit("proj", "commit", "-q", "--allow-empty", "-m", "two"); err != nil {
				t.Fatal(out)
			}
			r.settle()
			if !alone {
				mac.st.mu.Lock()
				n := 0
				mac.st.onChanges = func() {
					n++
					mac.s.OnHead(testNS, r.c.commitAs("dev_other", "Other", r.c.fileChange(fmt.Sprintf("other%d.txt", n), "x", contract.BaseAbsent())).Seq)
				}
				mac.st.mu.Unlock()
			}
			mac.remove("proj")
			mac.flush()
			if left := r.c.remotePaths("proj"); len(left) != 0 {
				t.Fatalf("the router still has %v", left)
			}
			r.told()
		})
	}
}

// putAnother gives the place of the repository foo to the one at ui, or to a clone of it.
func (d *device) putAnother(how string) {
	d.t.Helper()
	switch how {
	case "replaced":
		d.remove("foo")
		d.mv("ui", "foo")
	case "swapped":
		d.mv("foo", "../t")
		d.mv("ui", "foo")
		d.mv("../t", "ui")
	default:
		d.remove("foo")
		d.gitIn("", "clone", "-q", "--no-hardlinks", "ui", "foo")
	}
}

// Another repository takes the place of one, or the two swap names, with their refs packed or not: the branches at that
// place are those of the one that is there now, and none that only stood in the packed-refs of the other one stays.
func TestGitAnotherRepositoryInItsPlace(t *testing.T) {
	for _, how := range []string{"replaced", "swapped", "cloned again"} {
		for _, packed := range []bool{false, true} {
			for _, away := range []bool{false, true} { // the first round finds the router away
				t.Run(fmt.Sprintf("%s, packed %v, away %v", how, packed, away), func(t *testing.T) {
					r := newRepo(t, "Mac", "Mac", "Server")
					mac, server := r.devs[0], r.devs[1]
					for dir, branches := range map[string][]string{"foo": {"both", "old", "fix/old"}, "ui": {"both", "new", "fix/new"}} {
						server.mkdir(dir)
						server.gitIn(dir, "init", "-q", "-b", "main")
						server.commitIn(dir, dir)
						for _, b := range branches {
							server.gitIn(dir, "branch", b)
						}
					}
					r.settle()
					if packed {
						mac.gitIn("foo", "pack-refs", "--all")
						mac.gitIn("ui", "pack-refs", "--all")
						r.settle()
					}
					mac.putAnother(how)
					refs := map[string]string{}
					for _, dir := range []string{"foo", "ui"} {
						if mac.exists(dir) {
							refs[dir] = mac.gitIn(dir, "show-ref", "--heads")
						}
					}
					if away {
						mac.away(true)
						_, _ = mac.s.Flush(testCtx(t), testNS)
						mac.away(false)
					}
					r.settle()
					for dir, want := range refs {
						for _, d := range r.devs {
							if got := d.gitIn(dir, "show-ref", "--heads"); got != want {
								t.Errorf("%s: %s has the branches\n%s\nwant\n%s", d.name, dir, got, want)
							}
							if st := d.gitIn(dir, "status", "--short"); st != "" {
								t.Errorf("%s: git status in %s says %q", d.name, dir, st)
							}
						}
					}
				})
			}
		}
	}
}

// Meanwhile the other device commits in the repository that was there, whose objects it wrote. Its commit stays, on the
// branch or on the one kept beside it, with all that is before it.
func TestGitAnotherRepositoryWhileTheOtherDeviceCommits(t *testing.T) {
	for _, how := range []string{"replaced", "swapped", "cloned again"} {
		for _, authority := range []string{"Mac", "Server"} {
			t.Run(how+", authority "+authority, func(t *testing.T) {
				r := newRepo(t, authority, "Mac", "Server")
				mac, server := r.devs[0], r.devs[1]
				for _, dir := range []string{"foo", "ui"} {
					server.mkdir(dir)
					server.gitIn(dir, "init", "-q", "-b", "main")
					server.commitIn(dir, dir)
				}
				r.settle()
				mac.putAnother(how)
				mac.commitIn("foo", "mac")
				server.commitIn("foo", "server")
				server.flush()
				r.settle()
				for _, d := range r.devs {
					log := strings.Fields(d.gitIn("foo", "log", "--branches", "--format=%s"))
					if slices.Sort(log); !slices.Equal(log, []string{"foo", "mac", "server", "ui"}) {
						t.Errorf("%s: the branches of foo have the commits %q", d.name, log)
					}
				}
			})
		}
	}
}

// Two devices rename one repository alike, or clone the same one, and commit in it before either has heard of the other:
// no version of its files is known to both. The index goes with the commit that stays checked out, so the next commit
// does not undo that one.
func TestGitARepositoryThatBothPutThere(t *testing.T) {
	for _, how := range []string{"renamed", "cloned"} {
		for _, authority := range []string{"Mac", "Server"} {
			for first, order := range orders {
				t.Run(fmt.Sprintf("%s, authority %s, %s", how, authority, first), func(t *testing.T) {
					r := newRepo(t, authority, "Mac", "Server")
					if authority == "Server" { // orders counts from it
						order = [2]int{1 - order[0], 1 - order[1]}
					}
					mac := r.devs[0]
					mac.mkdir("../first")
					mac.gitIn("../first", "init", "-q", "-b", "main")
					mac.commitIn("../first", "first")
					if how == "renamed" {
						mac.mv("../first", "foo")
						r.settle()
					}
					ids := map[string]string{}
					for _, d := range r.devs {
						if how == "renamed" {
							d.mv("foo", "app")
						} else {
							d.gitIn("", "clone", "-q", "--no-hardlinks", mac.abs("../first"), "app")
						}
						ids[d.name] = d.commitIn("app", d.name)
					}
					for _, i := range order {
						r.devs[i].flush()
					}
					r.settle()
					loser := map[string]string{"Mac": "Server", "Server": "Mac"}[authority]
					for _, d := range r.devs {
						if got := d.gitIn("app", "rev-parse", "main", from("main", loser, ids[loser])); got != ids[authority]+"\n"+ids[loser] {
							t.Errorf("%s: main and the kept branch are at %q, want %q and %q", d.name, got, ids[authority], ids[loser])
						}
						if st := d.gitIn("app", "status", "--short"); st != "?? "+loser+".txt" {
							t.Errorf("%s: git status says %q, want the file of the %s, which its branch has", d.name, st, loser)
						}
					}
				})
			}
		}
	}
}

// Objects travel before the branch that names them. git prunes them on another device in between: they
// are fetched again there, and nothing is deleted.
func TestGitPruneBeforeTheBranchArrives(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac, server := r.devs[0], r.devs[1]
	mac.write("junk", "what no commit names")
	junk := mac.git("hash-object", "-w", "junk")
	r.settle()
	server.git("cat-file", "-e", junk)
	theirs := server.commit("server")
	pruned := false
	server.onCommit(func(req contract.CommitRequest) error {
		if !pruned && slices.ContainsFunc(req.Changes, func(ch contract.Change) bool { return ch.Path == ".git/refs/heads/main" }) {
			pruned = true
			mac.apply()
			mac.git("gc", "-q", "--prune=now")
			mac.flush()
		}
		return nil
	})
	server.flush()
	server.onCommit(nil)
	r.settle()
	if !pruned {
		t.Fatal("the branch came with its objects")
	}
	r.want(map[string]string{"main": theirs})
	r.told()
	if _, err := server.tryGit("", "cat-file", "-e", junk); err == nil {
		t.Error("what the Mac itself made and pruned is still on the server")
	}
}

// git was killed and left its lock on a branch that another device deletes or moves. After a few tries the
// device goes on without that change and names the lock; once it is gone, a full rescan makes the change,
// also after a restart.
func TestGitALockThatWasLeftBehind(t *testing.T) {
	for _, what := range []string{"deleted", "moved"} {
		t.Run(what, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop)
			x, y := objectID("x"), objectID("y")
			const branch = ".git/refs/heads/old"
			r.d.gitRepo(x)
			r.d.write(branch, x+"\n")
			r.d.flush()
			r.d.write(branch+".lock", "")
			change := contract.Delete(branch, contract.BaseVersion(r.c.mustEntry(branch).Version), false)
			if what == "moved" {
				r.c.commitAs("dev_other", "Other", r.c.fileChange(objectPath(y), "object", contract.BaseAbsent()))
				change = r.c.fileChange(branch, y+"\n", contract.BaseVersion(r.c.mustEntry(branch).Version))
			}
			res := r.c.commitAs("dev_other", "Other", change)
			r.d.s.OnHead(testNS, res.Seq)
			r.until("the applied position", 2*time.Second, time.Minute, func() bool { return r.d.s.AppliedSeq(testNS) >= res.Seq })
			r.d.mustRead(branch, x+"\n")
			r.d.restart()
			r.e = r.d.s.engine(testNS)
			if ws := r.d.warnings(contract.WarnUnsafePath); len(ws) != 1 || ws[0].Details["rule"] != "git_locked" || !strings.HasSuffix(ws[0].Message, branch+".lock") {
				t.Fatalf("warnings %+v", ws)
			}
			r.d.remove(branch + ".lock")
			r.advance(2*time.Hour, 10*time.Minute)
			if got, ok := r.d.read(branch); ok != (what == "moved") || ok && got != y+"\n" {
				t.Fatalf("the branch is %q (exists %v)", got, ok)
			}
			if ws := r.d.report().Warnings; len(ws) != 0 {
				t.Fatalf("warnings %+v", ws)
			}
		})
	}
}

// A fetch and a force push move the branches that stand for another repository: those are never kept,
// since the next fetch writes them again.
func TestGitForcePush(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			origin := filepath.Join(t.TempDir(), "origin.git")
			mac.git("clone", "-q", "--bare", ".", origin)
			mac.git("remote", "add", "origin", origin)
			mac.git("push", "-q", "-u", "origin", "main")
			r.settle()
			// Both rewrite the last commit; the second push wins over the first one, on GitHub too.
			mac.git("commit", "-q", "--amend", "-m", "mac")
			mac.git("push", "-q", "--force", "origin", "main")
			server.git("commit", "-q", "--amend", "-m", "server")
			server.git("push", "-q", "--force", "origin", "main")
			mine, theirs := mac.git("rev-parse", "main"), server.git("rev-parse", "main")
			for _, i := range order {
				r.devs[i].flush()
			}
			r.settle()
			r.want(map[string]string{"main": mine, from("main", "Server", theirs): theirs})
			r.told(from("main", "Server", theirs)) // one line: nothing about origin/main
			for _, d := range r.devs {
				if refs := d.git("for-each-ref", "--format=%(refname)", "refs/remotes", "refs/lunafold"); refs != "refs/remotes/origin/main" {
					t.Errorf("%s: %q", d.name, refs)
				}
			}
			mac.git("fetch", "-q")
			if got := mac.git("rev-parse", "origin/main"); got != theirs {
				t.Errorf("origin/main is %s after a fetch, want %s", got, theirs)
			}
		})
	}
}

// Tags and every entry of the stash are kept too, under refs/lunafold/conflicts/, by whichever side sees
// the conflict.
func TestGitTagsAndStash(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			want := map[string]string{}
			told := []string{"refs/tags/v1"}
			for _, d := range []*device{mac, server} {
				d.git("tag", "-a", "v1", "-m", d.name)
				d.write("base.txt", d.name)
				d.git("stash", "-q")
				if d == server {
					want["refs/tags/v1"] = d.git("rev-parse", "refs/tags/v1")
					first := d.git("rev-parse", "refs/stash")
					d.write("base.txt", "once more")
					d.git("stash", "-q")
					for _, id := range []string{first, d.git("rev-parse", "refs/stash")} {
						want["refs/stash-"+id[:8]], told = id, append(told, "refs/stash-"+id[:8])
					}
				}
			}
			for _, i := range order {
				r.devs[i].flush()
			}
			r.settle()
			r.want(map[string]string{"main": r.base})
			for _, d := range r.devs {
				for ref, id := range want {
					got := ""
					for _, l := range strings.Split(d.git("for-each-ref", "--format=%(refname) %(objectname)", "refs/lunafold/conflicts/Server"), "\n") {
						if n, v, _ := strings.Cut(l, " "); strings.HasSuffix(n, "/"+ref) {
							got = v
						}
					}
					if got != id {
						t.Errorf("%s: the server's %s is kept as %q, want %s", d.name, ref, got, id)
					}
				}
			}
			r.told(told...)
		})
	}
}

// A branch deleted on one side and moved on the other stays, with the commit. A branch deleted by one
// side only is gone.
func TestGitDeletedBranch(t *testing.T) {
	t.Parallel()
	for i, who := range []string{"the authority", "the other one"} {
		for _, when := range []string{"first", "last", "at the same time"} {
			t.Run(who+" deletes "+when, func(t *testing.T) {
				r := newRepo(t, "Mac", "Mac", "Server")
				r.devs[0].git("branch", "fix")
				r.devs[0].git("branch", "done")
				r.settle()
				deletes, works := r.devs[i], r.devs[1-i]
				deletes.git("branch", "-D", "fix", "done")
				works.git("checkout", "-q", "fix")
				id := works.commit("work")
				switch when {
				case "last":
					works.flush()
				case "at the same time": // the commit lands between the pull and the commit of the delete
					var once gosync.Once
					deletes.onCommit(func(contract.CommitRequest) error { once.Do(func() { works.flush() }); return nil })
				}
				deletes.flush()
				deletes.onCommit(nil)
				r.settle()
				r.want(map[string]string{"main": r.base, "fix": id})
				r.told()
			})
		}
	}
}

// git has no branch "fix" beside "fix/login": the single one moves aside, whoever has it.
func TestGitBranchAgainstAFolderOfBranches(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		for _, authority := range []string{"Mac", "Server"} {
			t.Run(authority+" is the authority, "+name, func(t *testing.T) {
				r := newRepo(t, authority, "Mac", "Server")
				mac, server := r.devs[0], r.devs[1]
				one := mac.git("commit-tree", "-p", "main", "-m", "one", "main^{tree}")
				mac.git("branch", "fix", one)
				two := server.git("commit-tree", "-p", "main", "-m", "two", "main^{tree}")
				server.git("branch", "fix/login", two)
				for _, i := range order {
					r.devs[i].flush()
				}
				r.settle()
				r.want(map[string]string{"main": r.base, "fix/login": two, from("fix", "Mac", one): one})
				r.told(from("fix", "Mac", one))
			})
		}
	}
}

// The lid closed before the answer to the Mac's commit came, and the server or the Mac went on from
// it: that is an ordinary move, whoever is the authority.
func TestGitCommitWhoseAnswerWasLost(t *testing.T) {
	t.Parallel()
	for _, authority := range []string{"Mac", "Server"} {
		for _, next := range []string{"Mac", "Server"} {
			t.Run(authority+" is the authority, "+next+" goes on", func(t *testing.T) {
				r := newRepo(t, authority, "Mac", "Server")
				mac, server := r.devs[0], r.devs[1]
				first := mac.commit("mac")
				mac.git("tag", "v1") // git keeps no log for it
				mac.onCommit(func(req contract.CommitRequest) error {
					if _, err := mac.st.Storage.Commit(testCtx(t), testNS, req); err != nil {
						return nil
					}
					return contract.NewError(contract.CodeUnavailable, "the answer was lost")
				})
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				for r.c.remoteContent(".git/refs/heads/main") != first+"\n" {
					_, _ = mac.s.Flush(ctx, testNS)
				}
				mac.stop()
				mac.onCommit(nil)
				var id string
				if next == "Mac" {
					id = mac.commit("again")
					mac.git("tag", "-f", "v1")
				} else {
					server.apply()
					server.git("reset", "-q", "--hard")
					id = server.commit("server")
					server.flush()
					w, _ := mac.router.Welcome()
					w.Heads = contract.SeqMap{testNS: r.c.base.Head(testNS)} // the router's welcome after the wake
					mac.router.SetWelcome(w)
				}
				mac.start()
				r.settle()
				r.want(map[string]string{"main": id})
				r.told()
			})
		}
	}
}

// A computer that was put back from a backup, or that is a copy, has the device id of a commit it
// never had: that is not its own commit whose answer was lost.
func TestGitComputerFromABackup(t *testing.T) {
	t.Parallel()
	for _, authority := range []string{"Mac", "Server"} {
		t.Run(authority+" is the authority", func(t *testing.T) {
			r := newRepo(t, authority, "Mac", "Server")
			mac, backup := r.devs[0], t.TempDir()
			replace := func(dir, with string) {
				t.Helper()
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
				if err := os.CopyFS(dir, os.DirFS(with)); err != nil {
					t.Fatal(err)
				}
			}
			mac.stop()
			replace(filepath.Join(backup, "root"), mac.root)
			replace(filepath.Join(backup, "state"), mac.stateDir)
			mac.start()
			before := mac.commit("before")
			r.settle()
			mac.stop()
			replace(mac.root, filepath.Join(backup, "root"))
			replace(mac.stateDir, filepath.Join(backup, "state"))
			after := mac.commit("after")
			mac.start()
			r.settle()
			r.want(map[string]string{"main": after, from("main", "Mac", before): before})
			r.told(from("main", "Mac", before))
		})
	}
}

// A router from before this rule names no authority: the authority overwrites as before, any other
// device keeps its commit on a branch.
func TestGitOlderRouter(t *testing.T) {
	withoutBook(t, "a hub that takes signatures names the authority, and one that does not is asked for none: TestHubNamesNoAuthorityForGit")
	t.Parallel()
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			r.c.mu.Lock()
			r.c.oldHub = true
			r.c.mu.Unlock()
			mac, server := r.devs[0], r.devs[1]
			mine, theirs := mac.commit("mac"), server.commit("server")
			for _, i := range order {
				r.devs[i].flush()
			}
			r.settle()
			want := map[string]string{"main": mine}
			if order[0] == 0 {
				want[from("main", "Server", theirs)] = theirs
			}
			r.want(want)
		})
	}
}

// The authority names a kept branch only once the commit is on its disk: git calls a branch whose
// commit is missing broken, and gc stops at it.
func TestGitKeptBranchWaitsForItsCommit(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac, server := r.devs[0], r.devs[1]
	theirs := server.commit("server")
	server.flush()
	object := r.c.mustEntry(objectPath(theirs)).Chunks[0].SHA256
	mac.commit("mac")
	mac.onGetBlob(func(sha string) error {
		if sha == object {
			return contract.NewError(contract.CodeDigestMismatch, "corrupt in transit")
		}
		return nil
	})
	mac.flush()
	kept := ".git/refs/heads/" + from("main", "Server", theirs)
	r.c.mustEntry(kept)
	mac.apply()
	if mac.exists(kept) || mac.exists(objectPath(theirs)) {
		t.Fatal("the branch came before its commit")
	}
	mac.git("gc", "-q")
	mac.onGetBlob(nil)
	r.settle()
	r.want(map[string]string{"main": mac.git("rev-parse", "main"), from("main", "Server", theirs): theirs})
}

// The device stopped between the loss and the replacement.
func TestGitLossGoesOnAfterARestart(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac, server := r.devs[0], r.devs[1]
	mine := mac.commit("mac")
	mac.flush()
	theirs := server.commit("server")
	server.write(".git/index.lock", "")
	server.flush()
	server.remove(".git/index.lock")
	server.onGetBlob(func(string) error { return contract.NewError(contract.CodeUnavailable, "cut off") })
	_, _ = server.s.Flush(testCtx(t), testNS)
	server.stop()
	server.onGetBlob(nil)
	server.start()
	r.settle()
	r.want(map[string]string{"main": mine, from("main", "Server", theirs): theirs})
}

// A computer that links the folder where it already has a clone, with commits of its own in
// packed-refs: they stay, and so do the ones it finds.
func TestGitLinkedCloneKeepsItsCommits(t *testing.T) {
	r := newRepo(t, "Mac", "Mac")
	mac := r.devs[0]
	clone := filepath.Join(t.TempDir(), "clone")
	mac.git("clone", "-q", ".", clone)
	mine := mac.commit("mac")
	mac.git("branch", "shared")
	r.settle()
	files := map[string]string{}
	laptop := &device{t: t, name: "Laptop", root: clone, stateDir: t.TempDir()}
	theirs := laptop.commit("laptop")
	laptop.git("branch", "own")
	laptop.git("branch", "shared")
	laptop.git("tag", "v1")
	laptop.git("gc", "-q")
	if err := filepath.WalkDir(clone, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(clone, p)
		files[rel] = string(data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r.devs = append(r.devs, r.c.device("Laptop", contract.DeviceLaptop, withFiles(files)))
	r.settle()
	r.want(map[string]string{"main": mine, "shared": mine, "own": theirs,
		from("main", "Laptop", theirs): theirs, from("shared", "Laptop", theirs): theirs})
	// The tags of the clone, thousands in some, come along in its packed-refs.
	if mac.git("rev-parse", "v1") != theirs || mac.exists(".git/refs/tags/v1") {
		t.Errorf("tags on the Mac: %v, files %v", mac.git("tag"), mac.names(".git/refs/tags"))
	}
}

// Both make the same new branch, and one of them packs it into the first packed-refs of the
// repository.
func TestGitSameNewBranch(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		for i, packs := range []string{"Mac", "Server"} {
			t.Run(packs+" packs, "+name, func(t *testing.T) {
				r := newRepo(t, "Mac", "Mac", "Server")
				ids := map[string]string{}
				for _, d := range r.devs {
					d.git("checkout", "-q", "-b", "fix")
					ids[d.name] = d.commit(d.name)
				}
				r.devs[i].git("pack-refs", "--all")
				for _, i := range order {
					r.devs[i].flush()
				}
				r.settle()
				r.want(map[string]string{"main": r.base, "fix": ids["Mac"], from("fix", "Server", ids["Server"]): ids["Server"]})
				r.told(from("fix", "Server", ids["Server"]))
			})
		}
	}
}

// stillClock is a clock that shows one time while at is set. What waits goes on.
type stillClock struct {
	contract.Clock
	at atomic.Int64
}

func (c *stillClock) Now() time.Time {
	if at := c.at.Load(); at != 0 {
		return time.Unix(0, at)
	}
	return c.Clock.Now()
}

// `git pack-refs` writes packed-refs, gives its lock back, and takes the files of the branches away after that. Another device's
// packed-refs that comes in between waits, so that each branch stands in the one or in the other (D-1201).
func TestGitPacksWhileAnotherPackedRefsComes(t *testing.T) {
	clock := &stillClock{Clock: contract.SystemClock}
	r := newRepoWith(t, "Mac", []deviceOption{withClock(clock)}, "Mac", "Second")
	mac, second := r.devs[0], r.devs[1]
	second.git("switch", "-q", "-c", "work")
	id := second.commit("mine")
	second.git("switch", "-q", "main")
	r.settle()
	mac.git("branch", "other")
	mac.git("pack-refs", "--all")
	mac.git("branch", "-D", "work") // git takes it out of packed-refs again
	mac.git("branch", "work", id)
	mac.flush()
	second.git("pack-refs", "--all", "--no-prune") // git's first step
	clock.at.Store(time.Now().UnixNano())
	second.flush()
	second.apply()
	if second.s.Status()[0].PendingDownloads == 0 {
		t.Fatal("the Mac's packed-refs does not wait")
	}
	for _, b := range []string{"main", "work"} { // and its second one
		second.remove(".git/refs/heads/" + b)
	}
	clock.at.Store(0)
	r.settle()
	r.want(map[string]string{"main": r.base, "work": id, "other": r.base})
	r.told()
}

// A record written before record.Refs learns the refs at the first scan that finds packed-refs as it
// was synced, and until then no old branch counts as moved.
func TestGitRecordFromBeforeRefs(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac, server := r.devs[0], r.devs[1]
	mac.git("branch", "old")
	mac.git("pack-refs", "--all")
	r.settle()
	mac.onEngine(func(_ context.Context, e *engine) error {
		for _, p := range []string{".git/refs/heads/old", ".git/refs/heads/main"} {
			e.delRec(p) // the version before this deleted what git had packed
		}
		nr := *e.recs[".git/packed-refs"]
		nr.Refs = nil
		e.recs[".git/packed-refs"], e.dirtyRecs[".git/packed-refs"] = &nr, true
		return nil
	})
	mac.stop()
	mac.git("branch", "new")
	mac.git("pack-refs", "--all") // while the new version is installed
	id := server.commit("server")
	server.flush()
	mac.start()
	r.settle()
	r.want(map[string]string{"main": id, "old": r.base, "new": r.base})
	r.told()
	mac.onEngine(func(_ context.Context, e *engine) error {
		if got := e.recs[".git/packed-refs"].Refs["refs/heads/old"]; got != r.base {
			t.Errorf("the record has old at %q", got)
		}
		return nil
	})
}

func TestGitKeptNames(t *testing.T) {
	const device = "Ada's Mac Book"
	at, id := time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("X", 3600)), objectID("x")
	for _, tc := range [][2]string{
		{"refs/heads/main", "refs/heads/main-from-Adas-Mac-Book-" + id[:8]},
		{"refs/heads/fix/login", "refs/heads/fix/login-from-Adas-Mac-Book-" + id[:8]},
		{"HEAD", "refs/heads/detached-from-Adas-Mac-Book-" + id[:8]},
		{"worktrees/side/HEAD", "refs/heads/detached-from-Adas-Mac-Book-" + id[:8]},
	} {
		if got := keptRef(tc[0], device, id, keptDigits, at); got != tc[1] {
			t.Errorf("%s is kept as %s, want %s", tc[0], got, tc[1])
		}
	}
	long := keptRef("refs/heads/fix/"+strings.Repeat("é", 125), device, id, len(id), at)
	if pathRule(".git/"+long) != "" || !strings.HasSuffix(long, "-"+id) {
		t.Errorf("a long name gives %q", long)
	}
	if got := keptRef("refs/tags/v1", device, id, keptDigits, at); got != "refs/lunafold/conflicts/Adas-Mac-Book/20260304T040607Z/refs/tags/v1" {
		t.Errorf("a tag is kept as %s", got)
	}
	if got := keptRef("refs/stash", device, id, keptDigits, at); got != "refs/lunafold/conflicts/Adas-Mac-Book/20260304T040607Z/refs/stash-"+id[:8] {
		t.Errorf("an entry of the stash is kept as %s", got)
	}
}

// Another commit already has the short name: the whole id makes the name, on either side.
func TestGitKeptNameIsTaken(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			mine, theirs := mac.commit("mac"), server.commit("server")
			mac.git("branch", from("main", "Server", theirs), r.base)
			mac.flush()
			server.apply()
			for _, i := range order {
				r.devs[i].flush()
			}
			r.settle()
			r.want(map[string]string{"main": mine, from("main", "Server", theirs): r.base, "main-from-Server-" + theirs: theirs})
		})
	}
}

// gitWorld is a repository on which persons and agents do things at random. It knows every commit
// they made, and those that someone dropped who had them (an amend, a deleted branch).
type gitWorld struct {
	*repo
	mu            gosync.Mutex // an act may run inside a device's sync
	rnd           *rand.Rand
	made, dropped map[string]string
	before        map[string]string // of a commit: the one before it (commitOn)
	log           []string
	anew          bool // somebody also begins the repository anew (state.md §12.2)
}

func (w *gitWorld) pick(n int) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.rnd.IntN(n)
}

// has lists the commits that the branches and the HEAD of d have, with extra refs.
func (w *gitWorld) has(d *device, extra ...string) map[string]bool {
	ids := map[string]bool{}
	for _, head := range [][]string{{"HEAD"}, nil} { // no HEAD on a branch that is gone
		out, err := d.tryGit("", slices.Concat([]string{"rev-list", "--branches"}, extra, head)...)
		if err == nil && out != "" {
			for _, id := range strings.Split(out, "\n") {
				ids[id] = true
			}
			break
		}
	}
	return ids
}

// act runs one thing git does for the person or the agent on d.
func (w *gitWorld) act(d *device) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := fmt.Sprintf("%d-%s", len(w.log), d.name)
	heads, _ := d.tryGit("", "for-each-ref", "--format=%(refname:short)", "refs/heads")
	branches := strings.Split(heads, "\n")
	b := branches[w.rnd.IntN(len(branches))]
	cmds := [][]string{
		{"commit", "-q", "--allow-empty", "-m", n}, {"commit", "-q", "--allow-empty", "-m", n}, {"commit", "-q", "--allow-empty", "-m", n},
		{"commit", "-q", "--allow-empty", "-m", n}, {"commit", "-q", "--allow-empty", "--amend", "-m", n}, {"rebase", "-q", b},
		{"pack-refs", "--all"}, {"gc", "-q"}, {"branch", "fix" + fmt.Sprint(w.rnd.IntN(2))}, {"branch", "-D", b},
		{"symbolic-ref", "HEAD", "refs/heads/" + b}, {"update-ref", "--no-deref", "HEAD", "HEAD"}, {"tag", "-f", "v1"},
	}
	cmd := cmds[w.rnd.IntN(len(cmds))]
	before := w.has(d)
	if w.anew && w.rnd.IntN(5) == 0 {
		d.rmRepo(".git")
		d.git("init", "-q", "-b", "main")
		cmd = cmds[0]
		w.log = append(w.log, d.name+": begins anew")
	}
	out, err := d.tryGit("", cmd...)
	if err != nil {
		_, _ = d.tryGit("", "rebase", "--abort")
	}
	after := w.has(d)
	for id := range after {
		if _, known := w.made[id]; !known {
			w.made[id] = "on a branch"
			if head, _ := d.read(".git/HEAD"); !strings.HasPrefix(head, "ref:") {
				w.made[id] = "without a branch"
			}
		}
		if !before[id] {
			delete(w.dropped, id)
		}
	}
	for id := range before {
		if !after[id] {
			w.dropped[id] = d.name
		}
	}
	head, _ := d.tryGit("", "rev-parse", "--short=8", "HEAD")
	w.log = append(w.log, fmt.Sprintf("%s: git %v, %v %.80q, HEAD %s", d.name, cmd, err, out, head))
}

// sync is one sync of d, with something happening in the middle of it; alone: on d itself.
func (w *gitWorld) sync(d *device, alone bool) {
	other := w.devs[w.pick(len(w.devs))]
	at, kind := w.pick(3), w.pick(6)
	if kind == 0 {
		d.write(".git/index.lock", "")
	}
	d.onCommit(func(req contract.CommitRequest) error {
		if at--; at != -1 {
			return nil
		}
		switch {
		case kind == 1: // git goes on here between the scan and the commit
			w.act(d)
		case kind == 2 && other != d && !alone:
			w.act(other)
			_, _ = other.s.Flush(testCtx(w.t), testNS)
		case kind == 3: // the answer is lost
			if _, err := d.st.Storage.Commit(testCtx(w.t), testNS, req); err == nil {
				return contract.NewError(contract.CodeUnavailable, "the answer was lost")
			}
		}
		return nil
	})
	_, err := d.s.Flush(testCtx(w.t), testNS) // a lost answer ends it
	d.onCommit(nil)
	switch kind {
	case 0:
		d.remove(".git/index.lock")
	case 4:
		d.restart()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log = append(w.log, fmt.Sprintf("%s: sync, kind %d: %v", d.name, kind, err))
}

// catchUp syncs d until nothing waits there.
func (w *gitWorld) catchUp(d *device) {
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		d.flush()
		d.apply()
		if st := d.s.Status()[0]; st.PendingUploads+st.PendingDownloads == 0 {
			return
		}
	}
	w.t.Fatalf("%s does not catch up", d.name)
}

// Whatever two or three devices do at once, in whatever order they sync and wherever a sync is cut:
// in the end they agree, and every commit is on a branch or the HEAD of all of them, unless someone
// who had it dropped it. When only one device works at a time, no branch is kept.
// LUNAFOLD_GIT_TEST_SEEDS=<from>-<to> runs more than the few of every run.
func TestGitAnyOrderLosesNoCommit(t *testing.T) {
	gitStories(t, false)
}

func gitStories(t *testing.T, anew bool) {
	t.Parallel()
	first, last := uint64(1), uint64(2)
	if v := os.Getenv("LUNAFOLD_GIT_TEST_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &first, &last); err != nil {
			t.Fatal(err)
		}
	}
	for seed := first; seed <= last; seed++ {
		for _, alone := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d alone %v", seed, alone), func(t *testing.T) { gitStory(t, seed, alone, anew) })
		}
	}
}

// gitStory is one story of a gitWorld; anew: in which somebody also begins the repository anew. Then a device comes at the end that has
// only what the router has.
func gitStory(t *testing.T, seed uint64, alone, anew bool) {
	names := []string{"Mac", "Server", "Laptop"}[:2+seed%2]
	w := &gitWorld{repo: newRepo(t, names[seed%uint64(len(names))], names...), rnd: rand.New(rand.NewPCG(seed, 0)),
		made: map[string]string{}, dropped: map[string]string{}, anew: anew}
	defer func() {
		if t.Failed() {
			t.Log(strings.Join(w.log, "\n"))
		}
	}()
	for range 14 {
		d := w.devs[w.pick(len(w.devs))]
		switch {
		case alone:
			w.catchUp(d)
			w.act(d)
			w.act(d)
			w.sync(d, alone)
			w.catchUp(d)
		case w.pick(3) < 2:
			w.act(d)
		default:
			w.sync(d, alone)
		}
	}
	w.settle()
	if anew {
		w.devs = append(w.devs, w.c.device("Late", contract.DeviceLaptop))
		w.settle()
	}
	refs := map[string]bool{}
	for _, d := range w.devs {
		if out, err := d.fsck(d.root); anew && err != nil {
			t.Errorf("%s: the repository is not whole: %v\n%s", d.name, err, out)
		}
		out := d.git("for-each-ref", "--format=%(refname) %(objectname)")
		head, _ := d.read(".git/HEAD")
		refs[out+"\nHEAD "+head] = true
		has, tagged := w.has(d), w.has(d, "--tags")
		for id, how := range w.made {
			if w.dropped[id] == "" && !has[id] && !(how == "without a branch" && tagged[id]) {
				t.Errorf("%s lost %s, made %s", d.name, id, how)
				for _, o := range w.devs { // TRIAL
					kind, _ := o.tryGit("", "cat-file", "-t", id)
					on, _ := o.tryGit("", "for-each-ref", "--contains", id, "--format=%(refname)")
					logs, _ := o.tryGit("", "log", "-g", "--all", "--format=%H %gd %gs")
					raw, _ := exec.Command("sh", "-c", "cd '"+o.root+"/.git' && grep -rn "+id+" logs packed-refs refs HEAD ORIG_HEAD | cut -c1-400").CombinedOutput()
					t.Logf("WHERE %s: object %q, on refs %q, in the reflog %v\n%s", o.name, kind, on, strings.Contains(logs, id), raw)
				}
			}
		}
		if alone && (strings.Contains(out, "-from-") || strings.Contains(out, "refs/lunafold/") || len(d.warnings(contract.WarnConflictBranch)) > 0) {
			t.Errorf("%s keeps something after ordinary moves:\n%s", d.name, out)
		}
	}
	if len(refs) != 1 {
		t.Errorf("the devices differ: %v", refs)
	}
}
