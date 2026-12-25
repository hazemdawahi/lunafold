//go:build unix

package copies

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// folder is everything in a working tree and its index, to compare: git's status with ignored files, HEAD, the index and
// every file with its mode.
func (r *rig) folder(dir string) string {
	r.t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n%s\n", r.git(dir, "rev-parse", "HEAD"), r.git(dir, "status", "--porcelain", "--ignored", "--untracked-files=all"),
		r.git(dir, "ls-files", "-s", "-t"))
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() == ".git" {
			if err == nil && d.IsDir() {
				return filepath.SkipDir
			}
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		what := ""
		switch {
		case fi.Mode().IsRegular():
			what = r.read(path)
		case fi.Mode()&fs.ModeSymlink != 0:
			what, _ = os.Readlink(path)
		}
		rel, _ := filepath.Rel(dir, path)
		fmt.Fprintf(&b, "%s %v %q\n", rel, fi.Mode(), what)
		return nil
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return b.String()
}

// stops runs a git that has to fail, such as a merge with conflicts.
func (r *rig) stops(dir string, args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err == nil {
		r.t.Fatalf("git %s did not fail: %s", strings.Join(args, " "), out)
	}
}

func TestMergeKeepsOtherWork(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/edited.txt", "1\n")
	r.write("shop/staged.txt", "1\n")
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n", "new/x.txt", "x\n")
	if err := os.Remove(filepath.Join(c.Path, "b.txt")); err != nil {
		t.Fatal(err)
	}
	r.write("shop/edited.txt", "mine\n")
	r.write("shop/staged.txt", "mine\n")
	r.git(r.dir, "add", "staged.txt")
	r.write("shop/staged.txt", "mine, and more\n")
	r.write("shop/untracked.txt", "mine\n")
	r.write("shop/local.db", "mine\n") // ignored
	status, index := r.status(r.dir), r.git(r.dir, "ls-files", "-s", "edited.txt", "staged.txt")

	c = r.merge(c.CopyID, contract.CopyStateMerged)
	if got := r.git(r.dir, "rev-parse", "HEAD"); got != c.Merge.Commit {
		t.Errorf("the folder is at %s", got)
	}
	if got := r.status(r.dir); got != status || r.git(r.dir, "ls-files", "-s", "edited.txt", "staged.txt") != index {
		t.Errorf("status %q, was %q", got, status)
	}
	for file, want := range map[string]string{"a.txt": "a2\n", "b.txt": "(none)", "new/x.txt": "x\n", "edited.txt": "mine\n",
		"staged.txt": "mine, and more\n", "untracked.txt": "mine\n", "local.db": "mine\n"} {
		if got := r.read("shop/" + file); got != want {
			t.Errorf("%s: %q", file, got)
		}
	}
}

// A merge waits for the files that it changes, and for nothing else. It names them, changes nothing, and goes on from the
// check that passed once they are out of the way. In a sparse checkout git itself would write over what it does not track.
func TestMergeWaits(t *testing.T) {
	for _, sparse := range []bool{false, true} {
		t.Run(fmt.Sprintf("sparse %t", sparse), func(t *testing.T) {
			t.Parallel()
			testMergeWaits(t, sparse)
		})
	}
}

func testMergeWaits(t *testing.T, sparse bool) {
	r := newRig(t)
	r.withScripts(r.vars()+"echo run >>\"$OUT\"\n", "exit 0\n")
	r.write("shop/z.txt", "z1\n") // that no copy changes
	r.write("shop/folder/f", "1\n")
	r.commit(r.dir, "z")
	r.git(r.dir, "branch", "z", "main")
	r.git(r.dir, "worktree", "add", "-q", "../z", "z")
	r.write("z/z.txt", "z2\n")
	other := r.commit(r.path("z"), "z2")
	r.write("shop/z.txt", "z3\n")
	r.commit(r.dir, "z3")
	c := r.work("Fix login", "a.txt", "a2\n", "new/ü.txt", "n\n", "new/more.txt", "n\n", "kept.db", "n\n")
	if err := errors.Join(os.Remove(filepath.Join(c.Path, "b.txt")), os.RemoveAll(filepath.Join(c.Path, "folder"))); err != nil {
		t.Fatal(err)
	}
	r.write(filepath.Join(c.Path, "folder"), "now a file\n")
	r.git(c.Path, "add", "-A", "-f")
	r.git(c.Path, "commit", "-q", "-m", "work")
	from, to := r.ready(c)
	if sparse {
		r.git(r.dir, "sparse-checkout", "set", "new", "folder")
	}

	files := func(paths ...string) *contract.CopyWait {
		return &contract.CopyWait{Reason: contract.CopyWaitFiles, Paths: paths}
	}
	remove := func(name string) func() {
		return func() {
			if err := os.RemoveAll(r.path("shop/" + name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	git := func(args ...string) func() { return func() { r.git(r.dir, args...) } }
	for _, w := range []struct {
		name string
		do   func()
		want *contract.CopyWait
		back func()
	}{
		{"edited", func() { r.write("shop/a.txt", "mine\n") }, files("a.txt"), git("checkout", "a.txt")},
		{"edited and it goes", func() { r.write("shop/b.txt", "mine\n") }, files("b.txt"), git("checkout", "b.txt")},
		{"staged", func() { r.write("shop/a.txt", "mine\n"); r.git(r.dir, "add", "a.txt") }, files("a.txt"), git("checkout", "HEAD", "a.txt")},
		{"deleted", remove("a.txt"), files("a.txt"), git("checkout", "a.txt")},
		{"deleted and staged", git("rm", "-q", "a.txt"), files("a.txt"), git("checkout", "HEAD", "a.txt")},
		{"no longer tracked", func() { r.git(r.dir, "rm", "-q", "--cached", "b.txt"); r.write("shop/b.txt", "mine\n") }, files("b.txt"), git("checkout", "HEAD", "b.txt")},
		{"untracked", func() { r.write("shop/new/ü.txt", "mine\n") }, files("new/ü.txt"), remove("new")},
		{"ignored", func() { r.write("shop/kept.db", "mine\n") }, files("kept.db"), remove("kept.db")},
		{"new and staged", func() { r.write("shop/kept.db", "mine\n"); r.git(r.dir, "add", "-f", "kept.db") }, files("kept.db"), git("rm", "-q", "-f", "kept.db")},
		{"a file for a folder", func() { r.write("shop/new", "mine\n") }, files("new"), remove("new")},
		{"a file for a folder, staged", func() { r.write("shop/new", "mine\n"); r.git(r.dir, "add", "new") }, files("new"), git("rm", "-q", "-f", "new")},
		{"a link for a folder", func() {
			if err := os.Symlink("folder", r.path("shop/new")); err != nil {
				t.Fatal(err)
			}
		}, files("new"), remove("new")},
		{"a folder for a file", func() { r.write("shop/folder/deep/mine", "mine\n") }, files("folder"), remove("folder/deep/mine")},
		{"a folder for a file, staged", func() { r.write("shop/folder/mine", "mine\n"); r.git(r.dir, "add", "folder/mine") }, files("folder"),
			git("rm", "-q", "-f", "folder/mine")},
		{"a folder for a file that goes, staged", func() {
			remove("b.txt")()
			r.write("shop/b.txt/mine", "mine\n")
			r.git(r.dir, "add", "-A", "--sparse", "b.txt")
		}, files("b.txt"), func() {
			r.git(r.dir, "rm", "-q", "-f", "--sparse", "b.txt/mine")
			r.git(r.dir, "checkout", "HEAD", "b.txt")
		}},
		{"staged in a folder for a file, and gone from the disk", func() {
			r.write("shop/folder/mine", "mine\n")
			r.git(r.dir, "add", "folder/mine")
			remove("folder/mine")()
		}, files("folder"), git("rm", "-q", "--cached", "folder/mine")},
		{"a file for a folder, staged, and gone from the disk", func() {
			r.write("shop/new", "mine\n")
			r.git(r.dir, "add", "new")
			remove("new")()
		}, files("new"), git("rm", "-q", "--cached", "new")},
		{"assume-unchanged", func() { r.git(r.dir, "update-index", "--assume-unchanged", "a.txt"); r.write("shop/a.txt", "mine\n") }, files("a.txt"),
			func() {
				r.git(r.dir, "update-index", "--no-assume-unchanged", "a.txt")
				r.git(r.dir, "checkout", "a.txt")
			}},
		{"one of each kind", func() {
			r.write("shop/a.txt", "mine\n")
			r.write("shop/b.txt", "mine\n")
			r.git(r.dir, "add", "b.txt")
			r.write("shop/new", "mine\n")
			r.write("shop/folder/deep/mine", "mine\n")
			r.write("shop/kept.db", "mine\n")
		}, files("a.txt", "b.txt", "folder", "kept.db", "new"), func() {
			r.git(r.dir, "reset", "-q", "--hard")
			for _, name := range []string{"new", "folder/deep/mine", "kept.db"} {
				remove(name)()
			}
		}},
		{"another git", func() { r.write("shop/.git/index.lock", "") }, waitFor(contract.CopyWaitBusy), remove(".git/index.lock")},
		{"another git that commits", func() { r.write("shop/.git/refs/heads/main.lock", "") }, waitFor(contract.CopyWaitBusy), remove(".git/refs/heads/main.lock")},
		{"a merge", func() { r.stops(r.dir, "merge", "z") }, waitFor(contract.CopyWaitBusy), git("merge", "--abort")},
		{"a cherry-pick", func() { r.stops(r.dir, "cherry-pick", other) }, waitFor(contract.CopyWaitBusy), git("cherry-pick", "--abort")},
		{"a revert", func() { r.stops(r.dir, "revert", other) }, waitFor(contract.CopyWaitBusy), git("revert", "--abort")},
		{"a rebase", func() { r.stops(r.dir, "rebase", "z") }, waitFor(contract.CopyWaitBusy), git("rebase", "--abort")},
		{"a bisect", func() { r.git(r.dir, "bisect", "start", "HEAD", "HEAD~2") }, waitFor(contract.CopyWaitBusy), git("bisect", "reset")},
		{"conflicts of a stash", func() {
			r.write("z/z.txt", "z4\n")
			r.git(r.path("z"), "stash", "-q")
			r.stops(r.dir, "stash", "pop")
		}, waitFor(contract.CopyWaitBusy), git("reset", "-q", "--hard")},
	} {
		w.do()
		before := r.folder(r.dir)
		if got, err := r.move(c.CopyID, from, to); err != nil || got == nil || got.Reason != w.want.Reason || !slices.Equal(got.Paths, w.want.Paths) {
			t.Fatalf("%s: %+v %v", w.name, got, err)
		}
		if after := r.folder(r.dir); after != before {
			t.Fatalf("%s: the folder changed:\n%s\nwas\n%s", w.name, after, before)
		}
		w.back()
	}
	if s := r.status(r.dir); s != "" {
		t.Fatalf("the test left %s", s)
	}
	r.write("shop/a.txt", "mine\n")
	if c = r.merge(c.CopyID, contract.CopyStateWaiting); !slices.Equal(c.Waiting.Paths, []string{"a.txt"}) || c.Merge != nil {
		t.Errorf("%+v", c.Waiting)
	}
	r.git(r.dir, "checkout", "a.txt") // the empty folder in "folder" keeps nobody
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	if r.read("shop/a.txt") != "a2\n" || r.read("shop/new/ü.txt") != "n\n" || r.read("shop/folder") != "now a file\n" || r.read("out") != "run\n" || r.status(r.dir) != "" {
		t.Errorf("merged %+v after these checks: %q; %s", c.Merge, r.read("out"), r.status(r.dir))
	}

	// An undo brings files back, and waits for the same.
	r.write("shop/b.txt", "mine\n")
	before := r.folder(r.dir)
	_, err := r.e.Undo(ctx, c.CopyID)
	r.refuses(err, contract.CopyRefusalUndoWaits, "b.txt")
	if after := r.folder(r.dir); after != before {
		t.Errorf("an undo that waits changed the folder:\n%s\nwas\n%s", after, before)
	}
	remove("b.txt")()
	if _, err := r.e.Undo(ctx, c.CopyID); err != nil || r.read("shop/b.txt") != "b1\n" || r.read("shop/folder/f") != "1\n" || r.status(r.dir) != "" {
		t.Errorf("undone: %v, b %q; %s", err, r.read("shop/b.txt"), r.status(r.dir))
	}
}

// move is what Merge does once a copy is ready.
func (r *rig) move(id, from, to string) (*contract.CopyWait, error) {
	rec, p, done, err := r.e.open(ctx, id)
	if err != nil {
		return nil, err
	}
	defer done()
	return r.e.move(ctx, p, rec, stepMerge, "main", from, to)
}

// A failure half way, here a folder that nobody may write, leaves nothing behind. In a sparse checkout git also warns of a
// file outside that is there and edited, in the form in which it refuses.
func TestMergeThatFailsHalfWay(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	for _, sparse := range []bool{false, true} {
		t.Run(fmt.Sprintf("sparse %t", sparse), func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.write("shop/closed/f", "1\n")
			r.write("shop/out/f", "1\n")
			r.withScripts("exit 0\n", "exit 0\n")
			c := r.work("Fix login", "a.txt", "a2\n", "closed/new", "n\n", "open/new", "n\n")
			if sparse {
				r.git(r.dir, "sparse-checkout", "set", "closed", "open")
				r.write("shop/out/f", "mine\n")
			}
			closed := r.path("shop/closed")
			if err := os.Chmod(closed, 0o555); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(closed, 0o755)
			before := r.folder(r.dir)
			if got, err := r.e.Merge(ctx, c.CopyID, ""); err == nil || contract.CopyRefusalOf(err) != "" || !strings.Contains(err.Error(), "closed/new") {
				t.Fatalf("%+v %v", got.Waiting, err)
			}
			if after := r.folder(r.dir); after != before {
				t.Errorf("the folder changed:\n%s\nwas\n%s", after, before)
			}
			if err := os.Chmod(closed, 0o755); err != nil {
				t.Fatal(err)
			}
			r.merge(c.CopyID, contract.CopyStateMerged)
		})
	}
}

// Main has a link to a folder outside, and the copy a folder of its own with the same file. A merge that fails half way takes
// nothing back behind the link.
func TestMergeThatFailsBesideALink(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	r := newRig(t)
	r.write("shared/a.txt", "the same\n")
	if err := os.Symlink("../shared", r.path("shop/docs")); err != nil {
		t.Fatal(err)
	}
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.newCopy("Own docs")
	if err := os.Remove(c.Path + "/docs"); err != nil {
		t.Fatal(err)
	}
	r.write(c.Path+"/docs/a.txt", "the same\n")
	r.check(c.CopyID, contract.CopyStateReady)
	if err := os.Chmod(r.dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(r.dir, 0o755)
	if got, err := r.e.Merge(ctx, c.CopyID, ""); err == nil {
		t.Fatalf("it did not fail: %s %+v", got.State, got.Waiting)
	}
	if err := os.Chmod(r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := r.read("shared/a.txt"); got != "the same\n" || r.status(r.dir) != "" {
		t.Errorf("behind the link: %q; status %q", got, r.status(r.dir))
	}
	r.merge(c.CopyID, contract.CopyStateMerged)
	if got, has := r.read("shared/a.txt"), r.git(r.dir, "ls-tree", "-r", "--name-only", "main", "docs"); got != "the same\n" || has != "docs/a.txt" {
		t.Errorf("behind the link after the merge: %q; main has %q", got, has)
	}
}

// The project gets a submodule after the copy was made, and the owner's git steps into submodules by itself. Lunafold's does
// not: it would fail for good, and his edit in there is not its business.
func TestSubmoduleThatComesLater(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	r.git(r.root, "clone", "-q", "shop", "lib")
	r.git(r.dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", r.path("lib"), "third/lib")
	r.commit(r.dir, "a submodule")
	r.git(r.dir, "config", "submodule.recurse", "true")
	r.write("shop/third/lib/a.txt", "an edit of the owner\n")
	r.merge(c.CopyID, contract.CopyStateMerged)
	if _, err := r.e.Undo(ctx, c.CopyID); err != nil {
		t.Errorf("undo: %v", err)
	}
	r.discardAndRestore(c)
	if got := r.read("shop/third/lib/a.txt"); got != "an edit of the owner\n" {
		t.Errorf("his edit is %q", got)
	}
}

// Only a lock file that is there means a git at work. On a full disk git cannot make one either.
func TestLockedOut(t *testing.T) {
	for said, want := range map[string]bool{
		"fatal: Unable to create '/x/.git/index.lock': File exists.\n":                                     true,
		"fatal: Unable to create '/x/.git/index.lock': No space left on device\n":                          false,
		"error: cannot lock ref: Unable to create '/x/.git/refs/heads/main.lock': File exists.\n":          true,
		"error: cannot lock ref: Unable to create '/x/.git/refs/heads/of/another.lock': File exists.\n":    false,
		"error: cannot lock ref: Unable to create '/x/.git/refs/heads/main.lock': Read-only file system\n": false,
	} {
		if got := lockedOut(&gitError{stderr: said}, "main"); got != want {
			t.Errorf("%q: %t", said, got)
		}
	}
}

// Another git takes a lock right when the merge begins, or when it has written every file and is about to move the branch.
// The merge waits, the folder is as before, and the lock of the other one stays.
func TestAnotherGitIsFaster(t *testing.T) {
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n", "new.txt", "n\n")
	r.check(c.CopyID, contract.CopyStateReady)
	r.clock.Advance(time.Since(r.clock.Now())) // so that the lock is as young as one of Lunafold's git
	before := r.folder(r.dir)
	t.Setenv("LOCK", "")
	// As git takes a lock: only where there is none.
	r.standIn("git", `for a; do if [ "$a" = "$AT" ] && [ "$LOCK" ]; then (set -C; : >"$LOCK") 2>/dev/null; fi; done; exec "$REAL" "$@"`)
	for name, at := range map[string]string{"index.lock": "-t", "refs/heads/main.lock": "merge"} { // -t: as Lunafold looks at the folder
		lock := r.path("shop/.git/" + name)
		t.Setenv("LOCK", lock)
		t.Setenv("AT", at)
		r.e = r.engine()
		for range 2 { // the second call finds the lock before it begins
			if w := r.merge(c.CopyID, contract.CopyStateWaiting).Waiting; w.Reason != contract.CopyWaitBusy || !exists(lock) {
				t.Errorf("%s: %+v", name, w)
			}
		}
		t.Setenv("LOCK", "")
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		if after := r.folder(r.dir); after != before {
			t.Errorf("%s: the folder is\n%s\nwas\n%s", name, after, before)
		}
	}
	// A git that comes while Lunafold moves the branch is the one that waits.
	t.Setenv("LOCK", r.path("shop/.git/index.lock"))
	t.Setenv("AT", "merge")
	r.e = r.engine()
	r.merge(c.CopyID, contract.CopyStateMerged)
	if left, _ := filepath.Glob(r.path("shop/.git/index.*")); len(left) > 0 || r.status(r.dir) != "" {
		t.Errorf("left: %s; %s", left, r.status(r.dir))
	}
}

// A person switches or commits in the project's folder at the moment in which git merges. The merge lands on main and on no
// other branch, and no half of it is in his commit. Who needs the index is told that it is locked, as by any other git.
func TestMergeWhileSomebodyWorksInTheFolder(t *testing.T) {
	for _, w := range []struct{ name, types, told, on, status string }{
		{"to a new branch", "git switch -q -c feature", "", "feature", ""},
		{"to another branch", "git switch -q release", "index.lock", "main", ""},
		{"to no branch", "git checkout -q --detach", "index.lock", "main", ""},
		{"a commit", "echo mine >>b.txt; git commit -q -a -m mine", "index.lock", "main", "M b.txt"},
	} {
		t.Run(w.name, func(t *testing.T) {
			r := newRig(t)
			r.withScripts("exit 0\n", "exit 0\n")
			r.git(r.dir, "branch", "release", "main~1")
			c := r.work("Fix login", "a.txt", "a2\n", "new.txt", "n\n")
			r.check(c.CopyID, contract.CopyStateReady)
			main, release := r.git(r.dir, "rev-parse", "main"), r.git(r.dir, "rev-parse", "release")
			r.somebody("merge", w.types)
			c = r.merge(c.CopyID, contract.CopyStateMerged)
			if told := r.read("told"); !strings.Contains(told, w.told) || (told == "") != (w.told == "") {
				t.Errorf("his git said %q", told)
			}
			if on, s := r.git(r.dir, "rev-parse", "--abbrev-ref", "HEAD"), r.status(r.dir); on != w.on || s != w.status {
				t.Errorf("the folder is on %s: %s", on, s)
			}
			if at := r.git(r.dir, "rev-parse", "main"); at != c.Merge.Commit || c.Merge.Into != main || r.git(r.dir, "rev-parse", "release") != release {
				t.Errorf("main is at %s: %+v", at, c.Merge)
			}
			if w.on != "main" && r.git(r.dir, "rev-parse", w.on) != main {
				t.Error("the merge moved the new branch")
			}
			if left, _ := filepath.Glob(r.path("shop/.git/index.*")); len(left) > 0 {
				t.Errorf("left: %s", left)
			}
		})
	}
}

// somebody types this in the project's folder at the moment in which Lunafold's git gets the argument at there.
func (r *rig) somebody(at, types string) {
	r.standIn("git", `for a; do if [ "$a" = '`+at+`' ] && [ "$PWD" = '`+r.dir+`' ] && mkdir '`+r.path("once")+`' 2>/dev/null; then
	(unset GIT_INDEX_FILE GIT_CONFIG_COUNT; PATH="${PATH#*:}"; `+types+`) >'`+r.path("told")+`' 2>&1; fi; done; exec "$REAL" "$@"`)
}

// Somebody is faster than Lunafold: it has looked at the folder, and does not hold it yet. So it looks again: the merge lands on
// no other branch, and what he staged is not taken for its own when git fails half way.
func TestMergeAfterSomebodyWasFaster(t *testing.T) {
	for _, w := range []struct {
		name, types string
		state       contract.CopyState
		on, status  string
	}{
		{"he switches", "git switch -q -c feature", contract.CopyStateMerged, "feature", ""},
		{"he stages the same change, and another git has the branch", "echo a2 >a.txt; git add a.txt; : >.git/refs/heads/main.lock",
			contract.CopyStateWaiting, "main", "M  a.txt"},
	} {
		t.Run(w.name, func(t *testing.T) {
			r := newRig(t)
			r.withScripts("exit 0\n", "exit 0\n")
			c := r.work("Fix login", "a.txt", "a2\n", "new.txt", "n\n")
			r.check(c.CopyID, contract.CopyStateReady)
			main := r.git(r.dir, "rev-parse", "main")
			r.somebody("--get-regexp", w.types) // the last git before the hold
			if c = r.merge(c.CopyID, w.state); c.Merge != nil {
				main = c.Merge.Commit
			}
			if on, s := r.git(r.dir, "rev-parse", "--abbrev-ref", "HEAD"), r.status(r.dir); on != w.on || s != w.status || r.read("told") != "" {
				t.Errorf("the folder is on %s: %s; his git said %q", on, s, r.read("told"))
			}
			if at := r.git(r.dir, "rev-parse", "main"); at != main {
				t.Errorf("main is at %s: %+v", at, c.Merge)
			}
		})
	}
}

// The branch moves alone, and just then somebody's switch to it ends: git lets go of the index before HEAD says so. The files
// that his folder has are the old ones, and it gets the new ones.
func TestMergeWhileSomebodyComesToTheBranch(t *testing.T) {
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n", "new.txt", "n\n")
	r.check(c.CopyID, contract.CopyStateReady)
	r.git(r.dir, "switch", "-q", "-c", "feature")
	r.standIn("git", `"$REAL" "$@"; code=$?; for a; do if [ "$a" = fetch ]; then "$REAL" symbolic-ref HEAD refs/heads/main; fi; done; exit $code`)
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	if at, s := r.git(r.dir, "rev-parse", "HEAD", "--abbrev-ref", "HEAD"), r.status(r.dir); at != c.Merge.Commit+"\nmain" || s != "" || r.read("shop/a.txt") != "a2\n" {
		t.Errorf("the folder is at %q with %q; %s", at, r.read("shop/a.txt"), s)
	}
}

// On a Mac `git switch Main` goes to main, and HEAD says Main from then on: the folder still has the copies' target.
func TestMergeWhereHeadSpellsTheBranchInAnotherWay(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	if !exists(r.path("SHOP")) {
		t.Skip("this disk tells the two names apart")
	}
	r.withScripts("exit 0\n", "exit 0\n")
	first := r.work("First", "a.txt", "a2\n")
	r.git(r.dir, "switch", "-q", "Main")
	second := r.work("Second", "b.txt", "b2\n")
	for _, c := range []contract.LocalCopy{first, second} {
		if c = r.merge(c.CopyID, contract.CopyStateMerged); c.Target != "main" || r.git(r.dir, "rev-parse", "HEAD") != c.Merge.Commit || r.status(r.dir) != "" {
			t.Errorf("%+v; %s", c, r.status(r.dir))
		}
	}
	if got := r.git(r.dir, "for-each-ref", "--format=%(refname)", "refs/heads/M*", "refs/heads/m*"); got != "refs/heads/main" {
		t.Errorf("the branches: %s", got)
	}
}

// Whatever the owner's settings are, exactly the checked commit lands.
func TestMergeUnderTheOwnersSettings(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	r.git(r.dir, "config", "gpg.program", "false")
	r.write("shop/b.txt", "mine\n") // another file is edited
	for i, settings := range [][]string{
		{"branch.main.mergeOptions=-s ours", "merge.ff=false", "merge.verifySignatures=true", "commit.gpgSign=true", "core.abbrev=5"},
		{"branch.main.mergeOptions=--squash", "merge.autoStash=true", "submodule.recurse=true", "status.showUntrackedFiles=no", "diff.noprefix=true"},
		{"branch.main.mergeOptions=--no-ff --autostash --overwrite-ignore", "commit.cleanup=strip", "merge.renames=false", "core.quotePath=true"},
	} {
		for _, setting := range settings {
			name, value, _ := strings.Cut(setting, "=")
			r.git(r.dir, "config", name, value)
		}
		c := r.work(fmt.Sprintf("# Setting %d", i), "a.txt", fmt.Sprintf("a%d\n", i), fmt.Sprintf("ü%d.txt", i), "n\n")
		c = r.merge(c.CopyID, contract.CopyStateMerged)
		for _, setting := range settings {
			name, _, _ := strings.Cut(setting, "=")
			r.git(r.dir, "config", "--unset", name)
		}
		head := r.git(r.dir, "log", "-1", "--format=%H %P %T %s")
		want := strings.Join([]string{c.Merge.Commit, c.Merge.Into, c.Check.Commit, r.git(r.dir, "rev-parse", c.Check.Commit+"^{tree}"), "Merge branch '" + c.Branch + "'"}, " ")
		if s := r.status(r.dir); head != want || s != "M b.txt" || r.read("shop/a.txt") != fmt.Sprintf("a%d\n", i) || r.read(fmt.Sprintf("shop/ü%d.txt", i)) != "n\n" {
			t.Errorf("%s: %s, want %s; status %q", settings, head, want, s)
		}
		if got := r.git(r.dir, "log", "-1", "--format=%B", c.Check.Commit); got != fmt.Sprintf("# Setting %d\n\nSaved by Lunafold.", i) {
			t.Errorf("%s: saved as %q", settings, got)
		}
	}
	if got := r.git(r.dir, "reflog", "-1", "--format=%gs", "main"); !strings.HasPrefix(got, "lunafold:") {
		t.Errorf("the reflog says %q", got)
	}
}

// No hook of the project or of the owner runs, neither as a file nor by git's configuration (git 2.54).
func TestNoHookRunsInAMerge(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n", "new.txt", "n\n")
	alone := r.work("Alone", "b.txt", "b2\n")
	r.git(r.dir, "branch", "other")
	log := r.path("hooks")
	for _, event := range []string{"post-merge", "post-checkout", "pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "post-index-change", "reference-transaction"} {
		r.write("shop/.git/hooks/"+event, "#!/bin/sh\necho file "+event+" >>'"+log+"'\nexit 1\n")
		if err := os.Chmod(r.path("shop/.git/hooks/"+event), 0o755); err != nil {
			t.Fatal(err)
		}
		r.write("shop/.git/config", r.read("shop/.git/config")+"[hook \"my="+event+"\"]\n\tcommand = \"echo config "+event+" >>'"+log+"'; false\"\n\tevent = "+event+"\n")
	}
	r.merge(c.CopyID, contract.CopyStateMerged)
	if _, err := r.e.Undo(ctx, c.CopyID); err != nil {
		t.Fatal(err)
	}
	r.write("shop/.git/HEAD", "ref: refs/heads/other\n") // now a branch moves alone
	r.merge(alone.CopyID, contract.CopyStateMerged)
	if got := r.read("hooks"); got != "(none)" {
		t.Errorf("hooks ran:\n%s", got)
	}
}

// The target need not be checked out in the project's folder. A branch that no folder has moves alone.
func TestMergeWhereTheBranchIs(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	r.git(r.dir, "checkout", "-q", "-b", "feat=x")
	r.git(r.dir, "config", "branch.feat=x.mergeOptions", "-s ours")
	one, two, three := r.work("One", "a.txt", "a2\n"), r.work("Two", "b.txt", "b2\n"), r.work("Three", "c.txt", "c\n")

	r.git(r.dir, "checkout", "-q", "main")
	r.write("shop/a.txt", "mine\n")
	before := r.folder(r.dir)
	// A git that works in the project's folder can be on its way to the branch: HEAD says so only when it has all files.
	r.write("shop/.git/index.lock", "")
	if w := r.merge(one.CopyID, contract.CopyStateWaiting).Waiting; w.Reason != contract.CopyWaitBusy {
		t.Errorf("another git in the project's folder: %+v", w)
	}
	if err := os.Remove(r.path("shop/.git/index.lock")); err != nil {
		t.Fatal(err)
	}
	one = r.merge(one.CopyID, contract.CopyStateMerged)
	if at := r.git(r.dir, "rev-parse", "feat=x"); at != one.Merge.Commit || r.folder(r.dir) != before {
		t.Errorf("alone: at %s, folder\n%s", at, r.folder(r.dir))
	}

	// A folder that somebody deleted still has the branch for git, which says how to free it.
	r.git(r.dir, "worktree", "add", "-q", "../gone", "feat=x")
	if err := os.RemoveAll(r.path("gone")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.Merge(ctx, two.CopyID, ""); err == nil || !strings.Contains(err.Error(), "git worktree prune") {
		t.Errorf("a folder that is gone: %v", err)
	}
	r.git(r.dir, "worktree", "prune")

	r.git(r.dir, "worktree", "add", "-q", "../side", "feat=x")
	two = r.merge(two.CopyID, contract.CopyStateMerged)
	if at := r.git(r.path("side"), "rev-parse", "HEAD"); at != two.Merge.Commit || r.read("side/b.txt") != "b2\n" || r.status(r.path("side")) != "" || r.folder(r.dir) != before {
		t.Errorf("in another folder: at %s, %s", at, r.status(r.path("side")))
	}

	// In the middle of a rebase the folder is on no branch, and git moves the branch when the rebase ends.
	r.git(r.dir, "checkout", "-q", "a.txt")
	r.write("shop/later.txt", "l\n")
	r.commit(r.dir, "later")
	r.write("stop", "")
	r.stops(r.path("side"), "rebase", "--exec", "test -e later.txt && test ! -e '"+r.path("stop")+"' && exit 0; rm '"+r.path("stop")+"'; false", "main")
	if w := r.merge(three.CopyID, contract.CopyStateWaiting).Waiting; w.Reason != contract.CopyWaitBusy {
		t.Errorf("%+v", w)
	}
	r.git(r.path("side"), "rebase", "--continue")
	r.merge(three.CopyID, contract.CopyStateMerged)
	for file, want := range map[string]string{"a.txt": "a2\n", "b.txt": "b2\n", "c.txt": "c\n", "later.txt": "l\n"} {
		if got := r.read("side/" + file); got != want {
			t.Errorf("after the rebase: %s is %q", file, got)
		}
	}
	if s := r.status(r.path("side")); s != "" {
		t.Errorf("after the rebase: %s", s)
	}
}

// ---------------------------------------------------------------------------------------------
// Moves that were cut
// ---------------------------------------------------------------------------------------------

// ready checks a copy, which then can be merged: from and to are the commits of main before and after it.
func (r *rig) ready(c contract.LocalCopy) (from, to string) {
	r.t.Helper()
	c = r.check(c.CopyID, contract.CopyStateReady)
	from = r.git(r.dir, "rev-parse", "main")
	to, err := r.e.commitTree(ctx, r.dir, c.Check.Commit+"^{tree}", "Merge\n", from, c.Check.Commit)
	if err != nil {
		r.t.Fatal(err)
	}
	return from, to
}

// cutMerge is a copy whose merge was about to begin when its process died: its record has the step, the folder is still
// as before.
func (r *rig) cutMerge(c contract.LocalCopy) (from, to string) {
	r.t.Helper()
	r.clock.Advance(time.Since(r.clock.Now())) // lock files have real times
	from, to = r.ready(c)
	rec, err := r.e.load(c.CopyID)
	if err != nil {
		r.t.Fatal(err)
	}
	p, err := r.e.projectAt(ctx, r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	files, err := r.e.changes(ctx, r.dir, from, to)
	if err != nil {
		r.t.Fatal(err)
	}
	wait, was, err := r.e.blocked(ctx, p, r.dir, "main", files)
	if err != nil || wait != nil {
		r.t.Fatalf("%+v %v", wait, err)
	}
	rec.Step = &step{Kind: stepMerge, Dir: r.dir, Branch: "main", From: from, To: to, StartedAt: r.clock.Now().UnixMilli(), Was: was}
	if err := r.e.store(rec); err != nil {
		r.t.Fatal(err)
	}
	return from, to
}

// cutHeld is what a merge that began leaves behind: Lunafold's lock, and a second index beside the folder's own. whole makes
// the files and that index as git has them right before it moves the branch.
func (r *rig) cutHeld(from, to string) (h held, whole func()) {
	r.t.Helper()
	h = heldIn(r.path("shop/.git"))
	if ok, err := h.take(); !ok || err != nil {
		r.t.Fatalf("%v %v", ok, err)
	}
	return h, func() {
		r.t.Helper()
		if _, err := r.e.gitWith(ctx, gitRun{dir: r.dir, env: []string{h.env()}}, "read-tree", "-m", "-u", from, to); err != nil {
			r.t.Fatal(err)
		}
	}
}

// settle lets another process open the copy, which puts right what is left of the dead one.
func (r *rig) settle(id string) contract.LocalCopy {
	r.t.Helper()
	rec, _, done, err := r.engine().open(ctx, id)
	if err != nil {
		r.t.Fatal(err)
	}
	defer done()
	if rec.Step != nil {
		r.t.Errorf("the step is still there: %+v", rec.Step)
	}
	return rec.Copy
}

func TestCutMerge(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, f := range []string{"changes.txt", "goes.txt", "gone.txt", "file-to-folder", "folder-to-file/x", "to-link", "mode.sh", "outside/f"} {
		r.write("shop/"+f, "old "+f+"\n")
	}
	r.write("shop/.gitattributes", "*.crlf text eol=lf\n")
	r.write("shop/text.crlf", "one\n")
	r.write("shop/Case.txt", "the same\n")
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "changes.txt", "old changes.txt\nand new\n", "new.txt", "new\n", "deep/er/new.txt", "new\n", "outside/f", "new\n",
		"same.txt", "new\n", ".gitattributes", "*.crlf text eol=crlf\n", "text.crlf", "two\r\nthree\r\n")
	in := func(name string) string { return filepath.Join(c.Path, name) }
	r.git(c.Path, "rm", "-q", "goes.txt", "gone.txt", "file-to-folder", "folder-to-file/x", "to-link")
	r.write(in("file-to-folder/x"), "new\n")
	r.write(in("folder-to-file"), "new\n")
	r.git(c.Path, "mv", "Case.txt", "case.txt")
	if err := errors.Join(os.Symlink("a.txt", in("to-link")), os.Chmod(in("mode.sh"), 0o755)); err != nil {
		t.Fatal(err)
	}
	c, err := r.e.Update(ctx, c.CopyID)
	if err != nil {
		t.Fatal(err)
	}
	// What the owner has open in the folder is no part of the merge, or already as the merge has it.
	r.write("shop/a.txt", "mine\n")
	r.write("shop/staged.txt", "mine\n")
	r.write("shop/same.txt", "new\n")
	r.git(r.dir, "add", "staged.txt", "same.txt")
	r.write("shop/untracked.txt", "mine\n")
	if err := os.Remove(r.path("shop/gone.txt")); err != nil {
		t.Fatal(err)
	}
	before := r.folder(r.dir)
	from, to := r.cutMerge(c)

	var h held
	var whole func()
	lock := func(name string, age time.Duration) string {
		path := r.path("shop/.git/" + name)
		r.write(path, "")
		at := time.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	record := r.read("state/copies/" + c.CopyID + ".json")
	for name, cut := range map[string]func(){
		"nothing began": func() {
			if err := h.drop(); err != nil {
				t.Fatal(err)
			}
		},
		"only the lock": func() {},
		"every file":    func() { whole() },
		"every file, not the index": func() {
			whole()
			if err := h.again(); err != nil {
				t.Fatal(err)
			}
		},
		"files that go, first": func() {
			for _, f := range []string{"goes.txt", "file-to-folder", "folder-to-file/x", "to-link", "changes.txt"} {
				if err := os.Remove(r.path("shop/" + f)); err != nil {
					t.Fatal(err)
				}
			}
		},
		"a folder for a file, still empty": func() {
			if err := errors.Join(os.Remove(r.path("shop/file-to-folder")), os.Mkdir(r.path("shop/file-to-folder"), 0o755)); err != nil {
				t.Fatal(err)
			}
		},
		"a file cut in its writing": func() {
			r.write("shop/changes.txt", "old changes.txt\nand n")
			r.write("shop/new.txt", "")
		},
		"line ends of the new attributes": func() { r.write("shop/text.crlf", "two\r\nthree\r\n") },
		"line ends, and cut":              func() { r.write("shop/text.crlf", "two\r\nth") },
		"with lock files": func() {
			whole()
			for _, f := range []string{"index.lunafold.lock", "HEAD.lock", "ORIG_HEAD.lock", "refs/heads/main.lock", "packed-refs.lock"} {
				lock(f, 0)
			}
		},
	} {
		if name == "line ends, and cut" && semver.Compare("v"+gitVersionRe.FindString(r.git(r.dir, "version")), "v2.41") < 0 {
			continue // that git cannot read the attributes of the other commit, so the rest of a file passes for somebody's
		}
		h, whole = r.cutHeld(from, to)
		cut()
		got := r.settle(c.CopyID)
		if after := r.folder(r.dir); after != before {
			t.Errorf("%s: the folder is\n%s\nwas\n%s", name, after, before)
			r.git(r.dir, "checkout", "-q", from, "--", ".")
		}
		if got.State != contract.CopyStateReady || got.Merge != nil {
			t.Errorf("%s: %+v", name, got)
		}
		if left, _ := filepath.Glob(r.path("shop/.git/*[.]l*")); len(left) > 0 || exists(r.path("shop/.git/refs/heads/main.lock")) {
			t.Errorf("%s: %s", name, left)
		}
		r.write("state/copies/"+c.CopyID+".json", record)
	}

	// What somebody changed after the crash stays, and the rest goes back.
	_, whole = r.cutHeld(from, to)
	whole()
	r.write("shop/new.txt", "mine\n")
	r.write("shop/changes.txt", "mine\n")
	if err := os.RemoveAll(r.path("shop/file-to-folder")); err != nil {
		t.Fatal(err)
	}
	r.write("shop/file-to-folder", "mine\n")
	old, much := lock("HEAD.lock", time.Hour), lock("packed-refs.lock", -contract.GitLockMaxWaitMs*time.Millisecond-time.Hour)
	r.settle(c.CopyID)
	if s := r.status(r.dir); s != "M a.txt;  M changes.txt;  M file-to-folder;  D gone.txt; A  same.txt; A  staged.txt; ?? new.txt; ?? untracked.txt" ||
		r.read("shop/new.txt")+r.read("shop/changes.txt")+r.read("shop/file-to-folder") != "mine\nmine\nmine\n" {
		t.Errorf("after somebody's change: %s", s)
	}
	if !exists(old) || !exists(much) { // from before the merge, and from long after
		t.Error("a lock file of somebody else is gone")
	}
	if err := errors.Join(os.Remove(old), os.Remove(much), os.Remove(r.path("shop/new.txt"))); err != nil {
		t.Fatal(err)
	}
	r.git(r.dir, "checkout", "changes.txt", "file-to-folder")

	// Somebody committed after the crash: what the commit has stays.
	r.write("state/copies/"+c.CopyID+".json", record)
	r.write("shop/changes.txt", "old changes.txt\nand new\n") // as the merge would have it
	r.git(r.dir, "commit", "-q", "-m", "mine", "changes.txt", "staged.txt")
	r.settle(c.CopyID)
	if s := r.status(r.dir); s != "M a.txt;  D gone.txt; A  same.txt; ?? untracked.txt" || r.read("shop/changes.txt") != "old changes.txt\nand new\n" {
		t.Errorf("after somebody's commit: %s", s)
	}
	if c = r.merge(c.CopyID, contract.CopyStateMerged); r.status(r.dir) != "M a.txt; ?? untracked.txt" {
		t.Errorf("merged: %s", r.status(r.dir))
	}
}

// A sparse checkout has no files outside its patterns, and has none after a cut merge that changes them.
func TestCutMergeInASparseCheckout(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/in/f", "1\n")
	r.write("shop/out/f", "1\n")
	r.write("shop/out/goes", "1\n")
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "in/f", "2\n", "out/f", "2\n", "out/new", "2\n")
	r.git(c.Path, "rm", "-q", "out/goes")
	r.git(r.dir, "sparse-checkout", "set", "in")
	before := r.folder(r.dir)
	from, to := r.cutMerge(c)
	record := r.read("state/copies/" + c.CopyID + ".json")
	for name, cut := range map[string]func(whole func()){
		"files":           func(func()) { r.write("shop/in/f", "2\n") },
		"files and index": func(whole func()) { whole() },
	} {
		_, whole := r.cutHeld(from, to)
		cut(whole)
		r.settle(c.CopyID)
		if after := r.folder(r.dir); after != before {
			t.Errorf("%s: the folder is\n%s\nwas\n%s", name, after, before)
		}
		r.write("state/copies/"+c.CopyID+".json", record)
	}

	// What is staged outside the patterns git takes from the disk when it merges, also by hand. It stays in the index, and does
	// not pass for deleted.
	r.write("shop/away/staged", "s\n")
	r.git(r.dir, "add", "--sparse", "away/staged")
	_, whole := r.cutHeld(from, to)
	whole()
	r.settle(c.CopyID)
	if s := r.status(r.dir); s != "A  away/staged" || r.git(r.dir, "show", ":away/staged") != "s" {
		t.Errorf("staged outside the patterns: %s", s)
	}
	r.merge(c.CopyID, contract.CopyStateMerged)
	if r.read("shop/in/f") != "2\n" || exists(r.path("shop/out")) || r.status(r.dir) != "A  away/staged" || r.git(r.dir, "show", ":away/staged") != "s" {
		t.Errorf("merged: %s", r.folder(r.dir))
	}
}

// The branch moved and the process died before it wrote that down: the next call knows the merge, also with a newer commit
// on top, and Undo takes it back. The same for an undo and an update.
func TestCutAfterTheBranchMoved(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	from, to := r.cutMerge(c)
	r.git(r.dir, "merge", "-q", "--ff-only", to)
	r.write("shop/b.txt", "b2\n")
	r.commit(r.dir, "later")
	if got := r.settle(c.CopyID); got.State != contract.CopyStateMerged || got.Merge == nil || got.Merge.Commit != to || got.Merge.Into != from {
		t.Fatalf("%+v", got)
	}

	// The undo, cut at the same place.
	record := r.read("state/copies/" + c.CopyID + ".json")
	if _, err := r.e.Undo(ctx, c.CopyID); err != nil {
		t.Fatal(err)
	}
	undo, onto := r.git(r.dir, "rev-parse", "main"), r.git(r.dir, "rev-parse", "main~1")
	r.git(c.Path, "reset", "-q", "--hard", "HEAD~1^1") // the copy as it was before it took the undo in
	r.write("state/copies/"+c.CopyID+".json", record)
	rec, err := r.e.load(c.CopyID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Step = &step{Kind: stepUndo, Dir: r.dir, Branch: "main", From: onto, To: undo, StartedAt: r.clock.Now().UnixMilli()}
	if err := r.e.store(rec); err != nil {
		t.Fatal(err)
	}
	got := r.settle(c.CopyID)
	if got.State != contract.CopyStateWorking || got.Merge.Undone == nil || got.Merge.Undone.Commit != undo || got.Merge.Undone.Onto != onto {
		t.Fatalf("%+v", got.Merge)
	}
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	if r.read("shop/a.txt") != "a2\n" || r.read("shop/b.txt") != "b2\n" {
		t.Errorf("merged again: a %q, b %q", r.read("shop/a.txt"), r.read("shop/b.txt"))
	}

	// An update, cut at the same place: the copy has the target in it, and its check was for the commit before.
	two := r.work("Two", "c.txt", "c\n")
	two = r.check(two.CopyID, contract.CopyStateReady)
	r.write("shop/d.txt", "d\n")
	r.commit(r.dir, "later still")
	record, was := r.read("state/copies/"+two.CopyID+".json"), r.git(two.Path, "rev-parse", "HEAD")
	r.update(two.CopyID, contract.CopyStateWorking)
	r.write("state/copies/"+two.CopyID+".json", record)
	if rec, err = r.e.load(two.CopyID); err != nil {
		t.Fatal(err)
	}
	rec.Step = &step{Kind: stepUpdate, Dir: two.Path, Branch: two.Branch, From: was, To: r.git(two.Path, "rev-parse", "HEAD"), StartedAt: r.clock.Now().UnixMilli()}
	if err := r.e.store(rec); err != nil {
		t.Fatal(err)
	}
	if got := r.settle(two.CopyID); got.State != contract.CopyStateWorking || r.read(two.Path+"/d.txt") != "d\n" || r.status(two.Path) != "" {
		t.Fatalf("%+v", got)
	}
	r.merge(two.CopyID, contract.CopyStateMerged)
}

// Real merges are killed at random moments, with Lunafold or without it. Afterwards the folder is as it was or done, never
// between, and what else is open in it stays. COPIES_TEST_KILLS=500 kills that many, with 2,000 files.
func TestKilledMerges(t *testing.T) {
	const dies = "COPIES_TEST_MERGE"
	if at := os.Getenv(dies); at != "" { // the process that is killed
		a := strings.Split(at, "|")
		e, err := newEngine(contract.CopiesDeps{StateDir: a[0], HasKey: func(string) bool { return false }})
		if err != nil {
			t.Fatal(err)
		}
		rec, p, done, err := e.open(ctx, a[1])
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		if _, err := e.move(ctx, p, rec, stepMerge, "main", a[2], a[3]); err == nil {
			_ = e.store(rec)
		}
		return
	}
	r := newRig(t)
	files, runs, limit := 300, 50, 30*time.Second // a computer that is busy does fewer
	if n, err := strconv.Atoi(os.Getenv("COPIES_TEST_KILLS")); err == nil {
		files, runs, limit = 2000, n, time.Hour
	}
	for i := range files {
		r.write(fmt.Sprintf("shop/s%d/f%d", i%40, i), strings.Repeat(fmt.Sprintf("one %d\n", i), 20))
	}
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login")
	for i := range files {
		name := filepath.Join(c.Path, fmt.Sprintf("s%d/f%d", i%40, i))
		if i%5 != 0 {
			r.write(name, strings.Repeat(fmt.Sprintf("two %d\n", i), 20))
		} else if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	for i := range files / 10 {
		r.write(filepath.Join(c.Path, fmt.Sprintf("new%d/n%d", i%7, i)), "new\n")
	}
	open := func() { // what the owner has open in the folder; the merge has the last two as well
		r.write("shop/a.txt", "mine\n")
		r.write("shop/staged.txt", "mine\n")
		r.write("shop/new0/n0", "new\n")
		r.git(r.dir, "add", "staged.txt", "new0/n0")
		if err := os.Remove(r.path("shop/s0/f0")); err != nil {
			t.Fatal(err)
		}
	}
	const mine = "M a.txt; A  staged.txt" // after the merge
	r.clock.Advance(time.Since(r.clock.Now()))
	from, to := r.ready(c)
	start := time.Now()
	r.git(r.dir, "merge", "-q", "--ff-only", to)
	took := time.Since(start)
	r.git(r.dir, "reset", "-q", "--hard", from)
	open()
	record, before := r.read("state/copies/"+c.CopyID+".json"), r.folder(r.dir)

	// The stand-in says who the git is that merges, and becomes it.
	mark := r.path("merging")
	r.standIn("git", `for a; do if [ "$a" = merge ]; then echo $$ >"`+mark+`.new"; mv "`+mark+`.new" "`+mark+`"; fi; done; exec "$REAL" "$@"`)
	began, seen := time.Now(), map[string]int{}
	for i := 0; i < runs && time.Since(began) < limit; i++ {
		_ = os.Remove(mark)
		cmd := exec.Command(os.Args[0], "-test.run=^TestKilledMerges$")
		cmd.Env = append(os.Environ(), dies+"="+strings.Join([]string{r.path("state"), c.CopyID, from, to}, "|"))
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(time.Minute); !exists(mark); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("git did not start")
			}
		}
		pid, err := strconv.Atoi(strings.TrimSpace(r.read(mark)))
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(rand.N(took * 5 / 4))
		if i%4 != 0 { // else Lunafold lives, and puts it right at once
			_ = cmd.Process.Kill()
		}
		_ = syscall.Kill(pid, []syscall.Signal{syscall.SIGKILL, syscall.SIGKILL, syscall.SIGTERM}[i%3])
		_ = cmd.Wait()
		if lock, err := r.e.lock(ctx, c.CopyID); err != nil { // git is gone too
			t.Fatal(err)
		} else {
			lock.Close()
		}

		got := r.settle(c.CopyID)
		status := r.status(r.dir)
		switch {
		case got.State == contract.CopyStateMerged:
			seen["done"]++
			if got.Merge.Commit != r.git(r.dir, "rev-parse", "main") || status != mine {
				t.Fatalf("run %d: done, and the folder has %.2000s", i, status)
			}
			r.git(r.dir, "reset", "-q", "--hard", from)
			open()
			r.write("state/copies/"+c.CopyID+".json", record)
		case got.State != contract.CopyStateReady || r.folder(r.dir) != before:
			t.Fatalf("run %d: %s, and the folder has %.2000s", i, got.State, status)
		default:
			seen["as before"]++
		}
	}
	t.Logf("%v; a whole merge takes %v", seen, took)
	if r.merge(c.CopyID, contract.CopyStateMerged); r.status(r.dir) != mine {
		t.Errorf("merged, and the folder has %.2000s", r.status(r.dir))
	}
}
