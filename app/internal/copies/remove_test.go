//go:build unix

package copies

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// forgetful makes git delete everything in the project that no ref names.
func (r *rig) forgetful() {
	r.t.Helper()
	r.git(r.dir, "reflog", "expire", "--expire=now", "--all")
	r.git(r.dir, "gc", "-q", "--prune=now")
}

// saved are the commits that the project keeps of a copy, by the number of the ref.
func (r *rig) saved(id string) map[string]string {
	r.t.Helper()
	refs := map[string]string{}
	for line := range strings.Lines(r.git(r.dir, "for-each-ref", "--format=%(refname) %(objectname)", savedRefs+id)) {
		ref, commit, _ := strings.Cut(strings.TrimSpace(line), " ")
		refs[filepath.Base(ref)] = commit
	}
	return refs
}

// keeps reports whether one of these refs names commit.
func (r *rig) keeps(id, commit string) bool {
	r.t.Helper()
	return slices.Contains(slices.Collect(maps.Values(r.saved(id))), commit)
}

// discardAndRestore calls Remove(false), lets git forget what it can, and calls Restore.
func (r *rig) discardAndRestore(c contract.LocalCopy) contract.LocalCopy {
	r.t.Helper()
	gone, err := r.e.Remove(ctx, c.CopyID, false)
	if err != nil {
		r.t.Fatal(err)
	}
	if gone.State != contract.CopyStateSaved || gone.SavedUntil == nil || *gone.SavedUntil != r.clock.Now().Add(30*24*time.Hour).UnixMilli() {
		r.t.Errorf("saved: %+v", gone)
	}
	if exists(c.Path) || exists(r.path("shop/.git/worktrees")) || r.git(r.dir, "for-each-ref", "refs/heads/"+c.Branch) != "" {
		r.t.Error("its folder, its worktree or its branch is still there")
	}
	r.forgetful()
	back, err := r.e.Restore(ctx, c.CopyID)
	if err != nil {
		r.t.Fatal(err)
	}
	if back.State != contract.CopyStateWorking || back.SavedUntil != nil || back.Path != c.Path || back.Branch != c.Branch || back.CopyID != c.CopyID {
		r.t.Errorf("back: %+v", back)
	}
	if got := r.git(back.Path, "symbolic-ref", "HEAD"); got != "refs/heads/"+c.Branch {
		r.t.Errorf("on %s", got)
	}
	if exists(filepath.Join(filepath.Dir(c.Path), ".saved-"+filepath.Base(c.Path))) || exists(filepath.Join(filepath.Dir(c.Path), ".gone-"+filepath.Base(c.Path))) {
		r.t.Error("something is left beside it")
	}
	return back
}

// Every byte and every commit comes back, except folders that a command makes again.
func TestNothingIsLost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/.env", "KEY=1\n")
	r.write("shop/.env.local", "SAME=1\n")
	r.write("shop/api/.env", "SAME=2\n")
	r.write("shop/both.db", "the same in both, and no value file\n")
	r.write("shop/c.txt", "c1\n")
	r.git(r.dir, "add", "c.txt")
	r.git(r.dir, "commit", "-q", "-m", "two")
	c := r.newCopy("Fix login")
	at := func(name string) string { return c.Path + "/" + name }
	r.write(at("w.txt"), "committed\n")
	r.commit(c.Path, "work")
	r.write(at("a.txt"), "edited\n")
	r.write(at("b.txt"), "staged\n")
	r.git(c.Path, "add", "b.txt")
	if err := os.Remove(at("c.txt")); err != nil {
		t.Fatal(err)
	}
	r.write(at("src/new.txt"), "new\n")
	if err := os.Symlink("new.txt", at("src/link")); err != nil {
		t.Fatal(err)
	}
	r.write(at(".env"), "KEY=changed\n")
	r.write(at("both.db"), "the same in both, and no value file\n")
	r.write(at("data/users.db"), "ignored\n")
	r.write(at("private.pem"), "a value that nobody ignored\n")
	r.write(at("deep/er/x.db"), "ignored too\n")
	r.write(at("run.sh.db"), "a mode\n")
	r.write(at("read-only.db/x"), "x\n") // a folder that git ignores as a whole
	modes := map[string]os.FileMode{"deep": 0o700, "data": 0o777, "run.sh.db": 0o750, "read-only.db": 0o555, "api/.env": 0o600}
	for name, mode := range modes {
		if err := os.Chmod(at(name), mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.Chmod(at("read-only.db"), 0o755) })
	big, err := os.Create(at("video.mov")) // too large for a commit, without its bytes on the disk
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(contract.CopyCommitFileMaxBytes + 1); err != nil {
		t.Fatal(err)
	}
	big.Close()
	want := r.tree(c.Path)
	r.write(at("node_modules/x/i.js"), "x\n")
	r.write(at("web/node_modules/y/i.js"), "y\n")

	back := r.discardAndRestore(c)
	if got := r.tree(back.Path); !maps.Equal(got, want) {
		for name := range want {
			if got[name] != want[name] {
				t.Errorf("%s: %.80q, want %.80q", name, got[name], want[name])
			}
		}
		t.Errorf("now %q", slices.Sorted(maps.Keys(got)))
	}
	for name, mode := range modes {
		if fi, err := os.Stat(at(name)); err != nil || fi.Mode().Perm() != mode {
			t.Errorf("the mode of %s: %v %v", name, fi, err)
		}
	}
	if got := r.git(back.Path, "log", "--format=%s%n%b", "main..HEAD"); got != "Fix login\nSaved by Lunafold.\n\nwork" {
		t.Errorf("commits: %q", got)
	}
	for _, name := range []string{".env", "private.pem", "video.mov"} {
		if got := r.git(r.dir, "log", "--all", "--format=%h", "--", name); got != "" {
			t.Errorf("%s went into the history", name)
		}
	}
}

// What only the copy's own part of the repository named has a ref after it.
func TestCommitsOutsideTheBranchAreKept(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	r.write(c.Path+"/w.txt", "1\n")
	r.commit(c.Path, "on the branch")
	r.git(c.Path, "checkout", "-q", "--detach")
	r.write(c.Path+"/w.txt", "2\n")
	r.commit(c.Path, "on none")
	r.write(c.Path+"/w.txt", "3\n")
	lost := r.commit(c.Path, "on none either")
	r.git(c.Path, "checkout", "-q", c.Branch)
	r.write(c.Path+"/w.txt", "4\n")
	amended := r.commit(c.Path, "to be amended")
	r.git(c.Path, "commit", "-q", "--amend", "-m", "amended")
	tip := r.git(c.Path, "rev-parse", "HEAD")

	for range 2 { // what was kept once is kept when the copy goes again
		r.discardAndRestore(c)
		if saved := r.saved(c.CopyID); saved["0"] != tip || len(saved) != 3 || !r.keeps(c.CopyID, lost) || !r.keeps(c.CopyID, amended) {
			t.Errorf("%v; the branch is at %s, on none was %s, amended was %s", saved, tip, lost, amended)
		}
	}
}

// Git ends with 0 and says nothing of what is in a folder that it cannot open: what it does not see would go with the folder.
func TestRemoveOfAFolderThatIsClosed(t *testing.T) {
	r := newRig(t)
	c := r.newCopy("Fix login")
	r.write(c.Path+"/part/c.txt", "c\n")
	r.commit(c.Path, "a part")
	want := map[string]string{"/part/c.txt": "edited\n", "/part/deep/new.txt": "new\n", "/part/.env": "a value\n", "/apart/only.txt": "a folder of its own\n"}
	for file, text := range want {
		r.write(c.Path+file, text)
	}
	for _, dir := range []string{"/part/deep", "/part", "/apart"} {
		if err := os.Chmod(c.Path+dir, 0); err != nil {
			t.Fatal(err)
		}
	}
	back := r.discardAndRestore(c)
	for file, text := range want {
		if got := r.read(back.Path + file); got != text {
			t.Errorf("%s is %q", file, got)
		}
	}
	if got := r.git(r.dir, "log", "--all", "--format=%h", "--", "part/.env"); got != "" {
		t.Errorf("a commit has the value file: %s", got)
	}
}

// The copy is in the middle of something, or somewhere else: its files become a commit beside the branch. A value file never
// gets into one, also when the session staged it with all the rest: it is in the folder again.
func TestRemoveInTheMiddleOfSomething(t *testing.T) {
	t.Parallel()
	const key = "a value\n"
	stageAll := func(r *rig, c contract.LocalCopy) {
		r.write(c.Path+"/server.key", key)
		r.git(c.Path, "add", "-A")
	}
	for name, c := range map[string]struct {
		set func(r *rig, c contract.LocalCopy)
		// want are files that one of the kept commits has.
		want map[string]string
	}{
		"half a rebase": {func(r *rig, c contract.LocalCopy) {
			r.git(r.dir, "config", "rebase.autoStash", "true")
			r.write("shop/a.txt", "main\n")
			r.commit(r.dir, "main went on")
			r.write(c.Path+"/a.txt", "copy\n")
			r.commit(c.Path, "in the way")
			r.write(c.Path+"/b.txt", "put aside by the rebase\n")
			if out, err := gitFails(c.Path, "rebase", "main"); err == nil {
				r.t.Fatalf("the rebase ended: %s", out)
			}
			r.write(c.Path+"/new.txt", "during it\n")
			stageAll(r, c)
		}, map[string]string{"new.txt": "during it\n", "b.txt": "put aside by the rebase\n", "a.txt": "copy\n"}},
		"another branch": {func(r *rig, c contract.LocalCopy) {
			r.git(c.Path, "checkout", "-q", "-b", "mine")
			r.write(c.Path+"/new.txt", "elsewhere\n")
			stageAll(r, c)
		}, map[string]string{"new.txt": "elsewhere\n"}},
		"a branch without a commit": {func(r *rig, c contract.LocalCopy) {
			r.git(c.Path, "checkout", "-q", "--orphan", "fresh")
			r.write(c.Path+"/new.txt", "the first\n")
			stageAll(r, c)
		}, map[string]string{"new.txt": "the first\n"}},
		"a conflict behind a link that leads to itself": {func(r *rig, c contract.LocalCopy) { // git cannot even see that it is gone
			for dir, text := range map[string]string{c.Path: "copy\n", r.dir: "main\n"} {
				r.write(dir+"/part/c.txt", text)
				r.commit(dir, "both have it")
			}
			if out, err := gitFails(c.Path, "merge", "main"); err == nil {
				r.t.Fatalf("the merge ended: %s", out)
			}
			if err := errors.Join(os.RemoveAll(c.Path+"/part"), os.Symlink("part", c.Path+"/part")); err != nil {
				r.t.Fatal(err)
			}
			r.write(c.Path+"/new.txt", "during it\n")
		}, map[string]string{"part/c.txt": "copy\n", "new.txt": "during it\n"}},
		"edits that the index hides": {func(r *rig, c contract.LocalCopy) {
			r.write(c.Path+"/a.txt", "assumed unchanged\n")
			r.git(c.Path, "update-index", "--assume-unchanged", "a.txt")
			r.write(c.Path+"/b.txt", "skipped\n")
			r.git(c.Path, "update-index", "--skip-worktree", "b.txt")
		}, map[string]string{"a.txt": "assumed unchanged\n", "b.txt": "skipped\n"}},
		"an edit in the moment in which git wrote the index": {func(r *rig, c contract.LocalCopy) {
			for _, set := range [][]string{{"core.trustctime", "false"}, {"core.checkStat", "minimal"}} { // as on a disk that keeps little
				r.git(r.dir, "config", set[0], set[1])
			}
			r.git(c.Path, "checkout", "-q", "--detach")
			file, moment := c.Path+"/a.txt", r.clock.Now()
			then := func(path string) {
				if err := os.Chtimes(path, moment, moment); err != nil {
					r.t.Fatal(err)
				}
			}
			then(file)
			r.git(c.Path, "update-index", "-q", "--refresh")
			r.write(file, "A1\n") // as large as before, and as old
			then(file)
			then(link(c.Path) + "/index")
			if got := r.git(c.Path, "--no-optional-locks", "status", "--porcelain"); got != "M a.txt" { // else git writes a new index
				r.t.Fatalf("git itself does not see it: %q", got)
			}
		}, map[string]string{"a.txt": "A1\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			made := r.newCopy("Fix login")
			c.set(r, made)
			tip, staged := r.git(made.Path, "rev-parse", made.Branch), exists(made.Path+"/server.key")
			back := r.discardAndRestore(made)
			if at := r.git(back.Path, "rev-parse", "HEAD"); at != tip {
				t.Errorf("the branch was at %s and is at %s", tip, at)
			}
			if staged && (r.read(back.Path+"/server.key") != key || r.git(r.dir, "log", "--all", "--format=%h", "--", "server.key") != "") {
				t.Errorf("the value file is %q, and these commits have it: %q", r.read(back.Path+"/server.key"), r.git(r.dir, "log", "--all", "--format=%h", "--", "server.key"))
			}
			for file, content := range c.want {
				found := false
				for _, commit := range r.saved(made.CopyID) {
					out, err := gitFails(r.dir, "show", commit+":"+file)
					found = found || err == nil && out == content
				}
				if !found {
					t.Errorf("no kept commit has %s with %q: %v", file, content, r.saved(made.CopyID))
				}
			}
		})
	}
}

// The git of a session that was stopped leaves its lock files. What was not committed comes back in the folder all the same,
// and a copy whose branch cannot be deleted is kept.
func TestRemoveBehindALock(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	r.write(c.Path+"/new.txt", "not committed\n")
	r.write(link(c.Path)+"/index.lock", "")
	if back := r.discardAndRestore(c); r.read(back.Path+"/new.txt") != "not committed\n" || r.status(back.Path) != "" {
		t.Errorf("new.txt is %q, status %q", r.read(back.Path+"/new.txt"), r.status(back.Path))
	}
	r.git(c.Path, "checkout", "-q", "--detach") // now an index of Lunafold's own is needed, in which a git died too
	r.write(c.Path+"/a.txt", "on no branch\n")
	r.write("state/copies/"+c.CopyID+".index.lock", "")
	r.discardAndRestore(c)
	if kept := r.git(r.dir, "show", r.saved(c.CopyID)["1"]+":a.txt"); kept != "on no branch" {
		t.Errorf("kept is %q", kept)
	}

	lock, before := r.path("shop/.git/refs/heads/"+c.Branch+".lock"), r.clock.Now().Add(-time.Hour)
	r.write(lock, "")
	if err := os.Chtimes(lock, before, before); err != nil {
		t.Fatal(err)
	}
	if gone, err := r.e.Remove(ctx, c.CopyID, false); err != nil || gone.State != contract.CopyStateKept || exists(c.Path) || !exists(lock) {
		t.Fatalf("%+v %v", gone, err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if gone, err := r.e.Remove(ctx, c.CopyID, false); err != nil || gone.State != contract.CopyStateSaved || r.git(r.dir, "for-each-ref", "refs/heads/"+c.Branch) != "" {
		t.Errorf("without the lock: %+v %v", gone, err)
	}
}

// Git's part of a worktree goes in one step. A call that was cut in the deleting leaves nothing that git or the next call
// takes for a worktree, and the next call ends it.
func TestWorktreeGoesInOneStep(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	r.write(c.Path+"/x.db", "ignored\n")
	own := link(c.Path)
	half := r.path("shop/.git/lunafold-gone-" + filepath.Base(own))
	for i := range 600 { // so that the deleting takes a moment
		r.write(fmt.Sprintf("%s/many-%d/%d", own, i%6, i), "x\n")
	}
	cmd := r.other("discard", c.CopyID)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); exists(own+"/HEAD") && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	r.free()
	if exists(own) {
		t.Errorf("%s is there again", own)
	}
	if got := states(r.list(r.dir)); !slices.Equal(got, []string{"fix-login saved"}) || exists(half) || exists(r.path("shop/.git/worktrees")) {
		t.Errorf("%v; half of it is left: %t", got, exists(half))
	}
	if back, err := r.e.Restore(ctx, c.CopyID); err != nil || r.read(back.Path+"/x.db") != "ignored\n" || r.status(back.Path) != "" {
		t.Errorf("%+v %v", back, err)
	}
}

// Repositories inside the copy keep their own commits, also where a commit of the copy has only their name.
func TestRepositoriesInsideACopy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.git(r.root, "clone", "-q", "shop", "lib")
	c := r.newCopy("Fix login")
	commits := map[string]string{}
	for _, name := range []string{"cloned", "added", "libs/ignored.db", "sub"} {
		dir := c.Path + "/" + name
		if name == "sub" {
			r.git(c.Path, "-c", "protocol.file.allow=always", "submodule", "add", "-q", r.path("lib"), name)
		} else {
			r.git(r.root, "clone", "-q", "lib", dir)
		}
		r.write(dir+"/a.txt", "patched\n")
		commits[name] = r.commit(dir, "a patch that nobody else has")
		r.write(dir+"/b.txt", "not committed\n")
		if name == "added" {
			r.git(c.Path, "add", name)
			r.git(c.Path, "commit", "-q", "-m", "only its name")
		}
	}
	back := r.discardAndRestore(c)
	for name, commit := range commits {
		dir := back.Path + "/" + name
		if got := r.git(dir, "rev-parse", "HEAD"); got != commit || r.status(dir) != "M b.txt" || r.read(dir+"/a.txt") != "patched\n" {
			t.Errorf("%s: at %s, want %s; status %q", name, got, commit, r.status(dir))
		}
	}
}

// Nothing waits for somebody who writes into a pipe, where Lunafold expects a file.
func TestRemoveWithAPipe(t *testing.T) {
	r := newRig(t)
	c := r.newCopy("Fix login")
	if err := errors.Join(os.Remove(c.Path+"/.git"), syscall.Mkfifo(c.Path+"/.git", 0o644)); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() {
		_, err := r.e.Remove(ctx, c.CopyID, false)
		ended <- err
	}()
	select {
	case err := <-ended:
		t.Logf("Remove: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("Remove waits")
	}
}

// A session links the project's own submodule into its copy, so that its build works. What a link leads to is not the copy's:
// it stays where it is when the copy goes.
func TestLinkInPlaceOfARepository(t *testing.T) {
	t.Parallel()
	for name, linked := range map[string]string{"the submodule": "third/lib", "the folder around it": "third"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.git(r.root, "clone", "-q", "shop", "lib")
			c := r.newCopy("Fix login") // a project that has submodules already gets no copy
			r.git(r.dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", r.path("lib"), "third/lib")
			r.commit(r.dir, "a submodule")
			r.write("shop/third/lib/notes.txt", "not committed\n")
			if _, err := r.e.Update(ctx, c.CopyID); err != nil {
				t.Fatal(err)
			}
			r.git(c.Path, "switch", "-q", "-c", "mine") // here save does not put the link into the index first
			if err := errors.Join(os.RemoveAll(c.Path+"/"+linked), os.Symlink(r.path("shop/"+linked), c.Path+"/"+linked)); err != nil {
				t.Fatal(err)
			}
			before := r.tree(r.path("shop/third"))
			r.discardAndRestore(c)
			if after := r.tree(r.path("shop/third")); !maps.Equal(after, before) {
				t.Errorf("the project's own submodule has %q, had %q", after, before)
			}
		})
	}
}

// An agent can make worktrees of the project inside its copy, for the agents that it starts. They come back with it.
func TestWorktreeInsideACopy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	inner := c.Path + "/.claude/worktrees/tests"
	r.git(c.Path, "worktree", "add", "-q", "-b", "worktree-tests", inner)
	r.write(inner+"/a.txt", "patched\n")
	commit := r.commit(inner, "a patch")
	r.write(inner+"/b.txt", "not committed\n")
	if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil || exists(c.Path) {
		t.Fatalf("%v", err)
	}
	r.forgetful()
	if _, err := r.e.Restore(ctx, c.CopyID); err != nil {
		t.Fatal(err)
	}
	if got := r.git(inner, "rev-parse", "worktree-tests"); got != commit || r.git(inner, "rev-parse", "HEAD") != commit || r.status(inner) != "M b.txt" {
		t.Errorf("at %s, want %s; status %q", got, commit, r.status(inner))
	}
}

// The project moved with its copies, so the link of such a worktree leads nowhere: git takes it for a folder of files, and
// dies over it when a commit has its name. No file of it gets into a commit of the copy, and it goes and comes back whole.
func TestWorktreeInsideACopyThatMoved(t *testing.T) {
	t.Parallel()
	for name, commit := range map[string]bool{"it is untracked": false, "a commit has its name": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			c := r.newCopy("Fix login")
			const inner = ".claude/worktrees/tests"
			r.git(c.Path, "worktree", "add", "-q", "-b", "worktree-tests", c.Path+"/"+inner)
			r.write(c.Path+"/"+inner+"/c.txt", "not committed\n")
			if commit {
				r.commit(c.Path, "git add -A takes its name")
			}
			r.write(c.Path+"/w.txt", "w\n")
			r.mv("shop", "store")
			r.mv("shop.copies", "store.copies")
			r.dir = r.path("store")
			if c = r.list(r.dir)[0]; filepath.Dir(c.Path) != r.path("store.copies") {
				t.Fatalf("the copy is at %s", c.Path)
			}

			if !commit { // with its name in a commit nothing is merged: copies.md §4, submodules
				if c = r.update(c.CopyID, contract.CopyStateWorking); !slices.Equal(c.LeftOut, []string{inner + "/"}) {
					t.Errorf("left out: %q", c.LeftOut)
				}
				if got := r.git(c.Path, "show", "--format=", "--name-only", "HEAD"); got != "w.txt" {
					t.Errorf("the commit has %q", got)
				}
			}
			for range 2 {
				if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
					t.Fatal(err)
				}
				back, err := r.e.Restore(ctx, c.CopyID)
				if err != nil {
					t.Fatal(err)
				}
				if dir := back.Path + "/" + inner; !exists(dir+"/.git") || r.read(dir+"/c.txt") != "not committed\n" || r.read(dir+"/a.txt") != "a1\n" || r.read(back.Path+"/w.txt") != "w\n" {
					t.Errorf("it came back with %q", r.tree(back.Path))
				}
			}
		})
	}
}

func TestKeepAndExpiry(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	kept, discarded := r.newCopy("Kept"), r.newCopy("Discarded")
	for _, c := range []contract.LocalCopy{kept, discarded} {
		r.write(c.Path+"/w.txt", c.Name+"\n")
		r.commit(c.Path, "work")
		r.write(c.Path+"/x.db", "ignored\n")
	}
	k, err := r.e.Remove(ctx, kept.CopyID, true)
	if err != nil || k.State != contract.CopyStateKept || exists(kept.Path) || r.git(r.dir, "show", kept.Branch+":w.txt") != "kept" {
		t.Fatalf("%+v %v", k, err)
	}
	r.git(r.dir, "checkout", "-q", kept.Branch) // it is a branch like any other
	if _, err := r.e.Restore(ctx, kept.CopyID); err == nil || !strings.Contains(err.Error(), r.dir) {
		t.Errorf("another folder has the branch: %v", err)
	}
	if got := states(r.list(r.dir)); !slices.Contains(got, "kept kept") {
		t.Errorf("after that: %v", got)
	}
	if d, err := r.e.Remove(ctx, kept.CopyID, false); err != nil || d.State != contract.CopyStateKept {
		t.Errorf("a branch in use was discarded: %+v %v", d, err)
	}
	r.git(r.dir, "checkout", "-q", "main")
	if _, err := r.e.Remove(ctx, discarded.CopyID, false); err != nil {
		t.Fatal(err)
	}

	r.clock.Advance(30*24*time.Hour - time.Minute)
	if err := r.e.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range []contract.LocalCopy{kept, discarded} {
		back, err := r.e.Restore(ctx, c.CopyID)
		if err != nil || r.read(back.Path+"/w.txt") != c.Name+"\n" || r.read(back.Path+"/x.db") != "ignored\n" {
			t.Fatalf("a minute before the end: %+v %v", back, err)
		}
	}
	if _, err := r.e.Remove(ctx, kept.CopyID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.Remove(ctx, discarded.CopyID, false); err != nil {
		t.Fatal(err)
	}

	r.clock.Advance(30*24*time.Hour - time.Minute)
	broken := &record{Copy: contract.LocalCopy{CopyID: contract.NewID(contract.IDPrefixCopy, r.clock.Now()), Title: "Broken", Name: "broken", Project: r.path("state/copies/new.lock"),
		Path: r.path("nowhere/broken"), State: contract.CopyStateSaved, SavedUntil: new(int64(1)), Lacks: []string{}, LeftOut: []string{}}}
	if err := r.e.store(broken); err != nil { // one that fails, and is swept first
		t.Fatal(err)
	}
	r.clock.Advance(time.Minute)
	if err := r.e.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range []contract.LocalCopy{kept, discarded} {
		if _, err := r.e.Restore(ctx, c.CopyID); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("%s after its time: %v", c.Name, err)
		}
	}
	if err := r.e.forget(broken.Copy.CopyID); err != nil {
		t.Fatal(err)
	}
	if got := r.git(r.dir, "for-each-ref", "--format=%(refname)"); got != "refs/heads/"+kept.Branch+"\nrefs/heads/main" {
		t.Errorf("refs: %s", got)
	}
	if exists(r.path("shop.copies")) {
		t.Error("the copies folder is left")
	}
	if left, _ := filepath.Glob(r.path("state/copies/cpy_*")); len(left) > 0 {
		t.Errorf("left: %v", left)
	}
}

// Keep after discard brings the branch back, discard after keep takes it away.
func TestKeepOrDiscardLater(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	r.write(c.Path+"/w.txt", "w\n")
	tip := r.commit(c.Path, "work")
	for _, keep := range []bool{false, true, true, false, false, true} {
		got, err := r.e.Remove(ctx, c.CopyID, keep)
		state, branch := contract.CopyStateSaved, ""
		if keep {
			state, branch = contract.CopyStateKept, tip
		}
		if err != nil || got.State != state || r.git(r.dir, "for-each-ref", "--format=%(objectname)", "refs/heads/"+c.Branch) != branch {
			t.Fatalf("keep %t: %+v %v", keep, got, err)
		}
		r.clock.Advance(time.Hour)
	}
	if back, err := r.e.Restore(ctx, c.CopyID); err != nil || r.git(back.Path, "rev-parse", "HEAD") != tip {
		t.Errorf("%+v %v", back, err)
	}
	if again, err := r.e.Restore(ctx, c.CopyID); err != nil || again.State != contract.CopyStateWorking {
		t.Errorf("a copy that is there: %+v %v", again, err)
	}
}

// Somebody deletes the folder by hand: the copy is kept, and its commits come back.
func TestFolderDeletedByHand(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	r.write(c.Path+"/w.txt", "w\n")
	r.commit(c.Path, "work")
	r.git(c.Path, "checkout", "-q", "--detach")
	r.write(c.Path+"/w.txt", "on no branch\n")
	lost := r.commit(c.Path, "lost")
	r.mv(c.Path, "bin")
	got := r.list(r.dir)
	if len(got) != 1 || got[0].State != contract.CopyStateKept || got[0].SavedUntil == nil || got[0].Work != nil {
		t.Fatalf("%+v", got)
	}
	r.mv("bin", c.Path) // back from the bin: as before
	if got := r.list(r.dir); got[0].State != contract.CopyStateWorking || got[0].SavedUntil != nil || got[0].Work == nil {
		t.Errorf("back again: %+v", got[0])
	}
	r.git(c.Path, "checkout", "-q", c.Branch)
	r.write(c.Path+"/staged.txt", "only the index has it\n")
	r.git(c.Path, "add", "staged.txt")
	if err := removeAll(c.Path); err != nil {
		t.Fatal(err)
	}
	if got := r.list(r.dir); got[0].State != contract.CopyStateKept || r.git(r.dir, "show", c.Branch+":staged.txt") != "only the index has it" {
		t.Errorf("deleted: %+v", got[0])
	}
	r.write(c.Path+"/.cache/x", "written by a program that still runs\n")
	r.forgetful()
	back, err := r.e.Restore(ctx, c.CopyID)
	if err != nil || r.read(back.Path+"/w.txt") != "w\n" || r.read(back.Path+"/.cache/x") == "(none)" {
		t.Errorf("%+v %v", back, err)
	}
	if !r.keeps(c.CopyID, lost) {
		t.Errorf("the commit on no branch is lost: %v", r.saved(c.CopyID))
	}

	// Its branch went too, and its worktree: nothing is left that could come back.
	r.git(r.dir, "worktree", "remove", "-f", "-f", c.Path)
	r.git(r.dir, "branch", "-q", "-D", c.Branch)
	for ref := range r.saved(c.CopyID) {
		r.git(r.dir, "update-ref", "-d", savedRefs+c.CopyID+"/"+ref)
	}
	if got := r.list(r.dir); len(got) != 0 {
		t.Errorf("%v", states(got))
	}
}

// A copy was discarded, and somebody made its branch again, as `git switch` does from what the session had pushed. The copy
// comes back with its newest work in any case, and the branch loses nothing.
func TestRestoreWhereItsBranchWasMadeAgain(t *testing.T) {
	t.Parallel()
	for name, w := range map[string]struct {
		again  func(r *rig, branch, older string)
		branch string
	}{
		"an older one":              {func(r *rig, branch, older string) { r.git(r.dir, "branch", branch, older) }, "lunafold/fix-login"},
		"an older one, checked out": {func(r *rig, branch, older string) { r.git(r.dir, "checkout", "-q", "-b", branch, older) }, "lunafold/fix-login-2"},
		"it went another way": {func(r *rig, branch, older string) {
			r.git(r.dir, "checkout", "-q", "-b", branch, older)
			r.write("shop/theirs.txt", "theirs\n")
			r.commit(r.dir, "theirs")
			r.git(r.dir, "checkout", "-q", "main")
		}, "lunafold/fix-login-2"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			c := r.newCopy("Fix login")
			r.write(c.Path+"/w.txt", "pushed\n")
			older := r.commit(c.Path, "pushed")
			r.write(c.Path+"/w.txt", "newer\n")
			newest := r.commit(c.Path, "newer")
			if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
				t.Fatal(err)
			}
			w.again(r, c.Branch, older)
			theirs := r.git(r.dir, "rev-parse", c.Branch)
			back, err := r.e.Restore(ctx, c.CopyID)
			if err != nil || back.Branch != w.branch || back.State != contract.CopyStateWorking {
				t.Fatalf("%+v %v", back, err)
			}
			if r.read(back.Path+"/w.txt") != "newer\n" || r.git(back.Path, "rev-parse", "HEAD") != newest || r.git(back.Path, "symbolic-ref", "--short", "HEAD") != w.branch {
				t.Errorf("it came back at %s with %q", r.git(back.Path, "log", "-1", "--format=%h %s"), r.tree(back.Path))
			}
			if w.branch != c.Branch && r.git(r.dir, "rev-parse", c.Branch) != theirs {
				t.Error("the branch that somebody made has moved")
			}
			r.write(back.Path+"/w.txt", "newest\n")
			r.discardAndRestore(back) // and as often as it is asked for
		})
	}
}

// What finds something else in its place goes beside it, where no commit takes it either.
func TestRestoreWritesOverNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/.gitignore", "*.db\n/local.json\n") // local.json by its place, so not in another folder
	r.commit(r.dir, "ignored")
	c := r.newCopy("Fix login")
	r.write(c.Path+"/local.json", "ignored here\n")
	r.write(c.Path+"/deep/x.db", "beside a link\n")
	r.write(c.Path+"/notes.db", "ignored\n")
	r.write(c.Path+"/conf/x.db", "in a folder\n")
	r.write(c.Path+"/server.key", "a value that nobody ignored\n")
	if err := os.Symlink("a.txt", c.Path+"/same.db"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.Remove(ctx, c.CopyID, true); err != nil {
		t.Fatal(err)
	}
	r.git(r.dir, "checkout", "-q", c.Branch) // the kept branch goes on, and has files there now
	r.write("shop/notes.db", "committed\n")
	r.write("shop/local.json", "committed\n")
	r.write("shop/server.key", "committed too\n")
	r.write("shop/deep/x.db", "committed\n")
	r.write("outside/y", "y\n")
	if err := errors.Join(os.Symlink(r.path("outside"), r.path("shop/conf")), os.Symlink("a.txt", r.path("shop/same.db")),
		os.Symlink(r.path("outside"), r.path("shop/deep/lunafold-saved"))); err != nil {
		t.Fatal(err)
	}
	r.git(r.dir, "add", "-f", "notes.db", "local.json", "deep", "conf", "server.key", "same.db")
	r.git(r.dir, "commit", "-q", "-m", "went on")
	r.git(r.dir, "checkout", "-q", "main")
	back, err := r.e.Restore(ctx, c.CopyID)
	if err != nil {
		t.Fatal(err)
	}
	aside := back.Path + "/lunafold-saved/"
	if r.read(back.Path+"/notes.db") != "committed\n" || r.read(back.Path+"/server.key") != "committed too\n" ||
		r.read(aside+"notes.db") != "ignored\n" || r.read(aside+"conf/x.db") != "in a folder\n" || r.read(aside+"server.key") != "a value that nobody ignored\n" ||
		r.read(back.Path+"/deep/lunafold-saved-2/x.db") != "beside a link\n" {
		t.Errorf("%v", r.tree(back.Path))
	}
	if exists(aside + "same.db") { // a link that is there already
		t.Error("a link to the same place went beside it")
	}
	named := []string{"lunafold-saved/local.json", "lunafold-saved/server.key"}
	if !slices.Equal(back.LeftOut, named) {
		t.Errorf("Restore names %q", back.LeftOut)
	}
	if c, err := r.e.Update(ctx, c.CopyID); err != nil || r.git(back.Path, "ls-files", "lunafold-saved") != "" || !slices.Equal(c.LeftOut, named) {
		t.Errorf("a commit took them: left out are only %q (%v)", c.LeftOut, err)
	}
	if got := r.tree(r.path("outside")); len(got) != 1 {
		t.Errorf("outside the copy: %v", got)
	}
}

// Not everything in the copy can be kept: then nothing of it goes, and it can go once the reason is gone.
func TestRemoveThatFails(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	r.write(c.Path+"/a.txt", "a2\n")
	r.write(c.Path+"/x.db", "ignored\n")
	want := r.tree(c.Path)
	inTheWay := filepath.Join(filepath.Dir(c.Path), ".saved-"+filepath.Base(c.Path))
	r.write(inTheWay, "somebody's file\n")
	if _, err := r.e.Remove(ctx, c.CopyID, false); err == nil {
		t.Fatal("the ignored file had no place")
	}
	if got := r.list(r.dir); got[0].State != contract.CopyStateWorking || !maps.Equal(r.tree(c.Path), want) || r.status(c.Path) != "" || r.read(inTheWay) != "somebody's file\n" {
		t.Errorf("%+v, with %q", got[0], r.tree(c.Path))
	}
	if err := os.Remove(inTheWay); err != nil {
		t.Fatal(err)
	}
	if back := r.discardAndRestore(c); !maps.Equal(r.tree(back.Path), want) {
		t.Errorf("%q", r.tree(back.Path))
	}
}

// The same, while a program that still runs writes into the copy by its full path, and so makes the folder again at its
// place: the copy comes back with that file in it, and the next call deletes nothing of the copy.
func TestRemoveThatFailsWhileAProgramWrites(t *testing.T) {
	r := newRig(t)
	c := r.newCopy("Fix login")
	r.write(c.Path+"/x.db", "ignored\n")
	r.write(c.Path+"/private.pem", "a value that nobody ignored\n")
	want := r.tree(c.Path)
	beside := func(prefix string) string { return filepath.Join(filepath.Dir(c.Path), prefix+filepath.Base(c.Path)) }
	r.write(beside(".saved-"), "somebody's file\n")
	// It writes as soon as git looks at the folder at its other place.
	r.standIn("git", `[ -z "$GIT_WORK_TREE" ] || [ -e "`+c.Path+`" ] || { mkdir -p "`+c.Path+`/.cache" && echo x >"`+c.Path+`/.cache/x"; }
exec "$REAL" "$@"`)
	if _, err := r.e.Remove(ctx, c.CopyID, false); err == nil {
		t.Fatal("the ignored file had no place")
	}
	for range 2 {
		got, tree := r.list(r.dir), r.tree(c.Path)
		if r.read(c.Path+"/.cache/x") != "x\n" {
			t.Errorf("the program's file: %q", r.read(c.Path+"/.cache/x"))
		}
		delete(tree, ".cache/x")
		if got[0].State != contract.CopyStateWorking || !maps.Equal(tree, want) || exists(beside(".gone-")) {
			t.Fatalf("%+v, with %q", got[0], tree)
		}
	}
	if err := os.Remove(beside(".saved-")); err != nil {
		t.Fatal(err)
	}
	if gone, err := r.e.Remove(ctx, c.CopyID, false); err != nil || gone.State != contract.CopyStateSaved {
		t.Fatalf("once the reason is gone: %+v %v", gone, err)
	}
	back, err := r.e.Restore(ctx, c.CopyID)
	if err != nil {
		t.Fatal(err)
	}
	tree := r.tree(back.Path)
	delete(tree, ".cache/x")
	if !maps.Equal(tree, want) {
		t.Errorf("brought back with %q", tree)
	}
}

// The caller gives up while the project's script runs: a copy that was to go stays, one that was to come back stays saved.
func TestRemoveAndRestoreThatAreStopped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.slowScript()
	c := r.newCopy("Fix login")
	r.write(c.Path+"/a.txt", "a2\n")
	r.write(c.Path+"/x.db", "ignored\n")
	want := r.tree(c.Path)
	r.stopped("drop", toldMake+toldDrop, func(ctx context.Context) error {
		_, err := r.e.Remove(ctx, c.CopyID, false)
		return err
	})
	if got := r.list(r.dir); got[0].State != contract.CopyStateWorking || !maps.Equal(r.tree(c.Path), want) {
		t.Errorf("a removal: %+v, with %q", got[0], r.tree(c.Path))
	}
	if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
		t.Fatal(err)
	}
	before := toldMake + toldDrop + toldDrop
	r.stopped("make", before+toldMake, func(ctx context.Context) error {
		_, err := r.e.Restore(ctx, c.CopyID)
		return err
	})
	r.told(before + toldMake + toldDrop)
	if got := r.list(r.dir); got[0].State != contract.CopyStateSaved || exists(c.Path) {
		t.Errorf("a restore: %+v", got[0])
	}
	if back, err := r.e.Restore(ctx, c.CopyID); err != nil || !maps.Equal(r.tree(back.Path), want) {
		t.Errorf("%+v %v, with %q", back, err, r.tree(back.Path))
	}
}

func TestRestoreNeedsRoom(t *testing.T) {
	r := newRig(t)
	c := r.newCopy("Fix login")
	if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
		t.Fatal(err)
	}
	free := diskFree
	t.Cleanup(func() { diskFree = free })
	diskFree = func(string) (int64, int64, error) { return contract.DiskReserve(1 << 30), 1 << 30, nil }
	_, err := r.e.Restore(ctx, c.CopyID)
	r.refused(err, contract.CopyRefusalDiskFull)
	diskFree = free
	if _, err := r.e.Restore(ctx, c.CopyID); err != nil {
		t.Errorf("%v", err)
	}
}

// ---------------------------------------------------------------------------------------------
// Cut
// ---------------------------------------------------------------------------------------------

// whole makes a copy with work of every kind and returns it with everything that must come back.
func (r *rig) whole() (c contract.LocalCopy, want map[string]string, lost string) {
	r.t.Helper()
	r.write("shop/.env", "KEY=1\n")
	c = r.newCopy("Fix login")
	r.git(c.Path, "checkout", "-q", "--detach")
	r.write(c.Path+"/w.txt", "on no branch\n")
	lost = r.commit(c.Path, "lost")
	r.git(c.Path, "checkout", "-q", c.Branch)
	r.write(c.Path+"/w.txt", "w\n")
	r.commit(c.Path, "work")
	r.write(c.Path+"/a.txt", "edited\n")
	r.write(c.Path+"/new.txt", "new\n")
	r.write(c.Path+"/.env", "KEY=changed\n")
	for i := range 20 {
		r.write(fmt.Sprintf("%s/d%d/%d.db", c.Path, i%3, i), "ignored\n")
	}
	return c, r.tree(c.Path), lost
}

func (r *rig) wholeAndGone() (c contract.LocalCopy, want map[string]string, lost string) {
	r.t.Helper()
	c, want, lost = r.whole()
	if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
		r.t.Fatal(err)
	}
	return c, want, lost
}

// afterCut makes the calls that follow after a cut, and fails the test when anything of the copy is missing in the end.
func (r *rig) afterCut(what string, c contract.LocalCopy, want map[string]string, lost string) {
	r.t.Helper()
	r.t.Log(what)
	r.free()
	got := r.list(r.dir)
	if len(got) != 1 || got[0].State != contract.CopyStateSaved && got[0].State != contract.CopyStateWorking {
		r.t.Fatalf("%s: %v", what, states(got))
	}
	if exists(filepath.Join(filepath.Dir(c.Path), ".gone-"+filepath.Base(c.Path))) {
		r.t.Errorf("%s: the deleting was not ended", what)
	}
	if got[0].State == contract.CopyStateSaved {
		if exists(c.Path) || exists(r.path("shop/.git/worktrees")) || r.git(r.dir, "for-each-ref", "refs/heads/lunafold") != "" {
			r.t.Errorf("%s: it is saved, but not all of it went", what)
		}
		if !r.keeps(c.CopyID, lost) {
			r.t.Errorf("%s: the commit on no branch is not kept: %v", what, r.saved(c.CopyID))
		}
	}
	back, err := r.engine().Restore(ctx, c.CopyID)
	if err != nil {
		r.t.Fatalf("%s: %v", what, err)
	}
	if tree := r.tree(back.Path); !maps.Equal(tree, want) {
		r.t.Errorf("%s: it has %q\nand had %q", what, tree, want)
	}
}

// cutAtCommands cuts a call at its git commands (cutEach). Each time the copy is as it was before.
func (r *rig) cutAtCommands(do string, c contract.LocalCopy, want map[string]string, lost string) {
	r.t.Helper()
	thaw := r.frozen()
	commands := r.cutEach(do, c.CopyID, func(what string) {
		r.afterCut(what, c, want, lost)
		thaw()
	})
	if commands < 12 {
		r.t.Errorf("only %d git commands", commands)
	}
}

// cutAnyTime cuts a call at moments spread over the time it takes: so also between two changes of its own.
func (r *rig) cutAnyTime(do string, c contract.LocalCopy, want map[string]string, lost string) (thaw func()) {
	r.t.Helper()
	thaw = r.frozen()
	began := time.Now()
	r.killed(do, c.CopyID, "", time.Hour)
	took := time.Since(began)
	thaw()
	const cuts = 6
	for i := range cuts {
		after := took * time.Duration(2*i+1) / (2 * cuts)
		r.killed(do, c.CopyID, "", after)
		r.afterCut(fmt.Sprintf("killed after %v of %v", after, took), c, want, lost)
		thaw()
	}
	return thaw
}

// A removal that was cut, at each step: the next call ends it, and nothing is lost.
func TestRemoveCut(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c, want, lost := r.whole()
	r.cutAtCommands("discard", c, want, lost)
}

func TestRemoveCutAnyTime(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c, want, lost := r.whole()
	r.cutAnyTime("discard", c, want, lost)
}

// The same for a copy that is brought back: it is saved again, and the next Restore has everything.
func TestRestoreCut(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c, want, lost := r.wholeAndGone()
	r.cutAtCommands("restore", c, want, lost)
}

func TestRestoreCutAnyTime(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c, want, lost := r.wholeAndGone()
	thaw := r.cutAnyTime("restore", c, want, lost)
	for _, step := range []string{"worktree add", "read-tree"} {
		for _, after := range []time.Duration{2, 10} {
			r.killed("restore", c.CopyID, "* "+step+" *", after*time.Millisecond)
			r.afterCut(fmt.Sprintf("git %s killed %d ms into its work", step, after), c, want, lost)
			thaw()
		}
	}
}

// A restore is killed while it copies a value file from the project's folder: the copy does not keep half of it.
func TestRestoreCutInAFile(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/.worktreeinclude", "*.db\n")
	r.commit(r.dir, "two")
	const size = 64 << 20 // so that the copying takes a moment
	r.write("shop/values.db", strings.Repeat("0123456789abcdef", size/16))
	c := r.newCopy("Fix login")
	if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
		t.Fatal(err)
	}
	values, cmd := c.Path+"/values.db", r.other("restore", c.CopyID)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); !exists(values) && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	r.free()
	if _, err := r.engine().Restore(ctx, c.CopyID); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(values); err != nil || fi.Size() != size || exists(c.Path+"/lunafold-saved") {
		t.Errorf("%+v %v, and beside it: %t", fi, err, exists(c.Path+"/lunafold-saved"))
	}
}

// A git that is killed leaves its lock files. Those of the copy's refs are not in the way of the next call.
func TestLocksOfAKilledGit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c, want, lost := r.whole()
	leave := func(refs ...string) {
		t.Helper()
		for _, ref := range refs {
			lock := r.path("shop/.git/" + ref + ".lock")
			r.write(lock, "")
			if err := os.Chtimes(lock, r.clock.Now(), r.clock.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !r.killed("discard", c.CopyID, "* update-ref *", 0) {
		t.Fatal("it was not cut")
	}
	leave("packed-refs", "refs/heads/"+c.Branch, savedRefs+c.CopyID+"/0", savedRefs+c.CopyID+"/1")
	r.afterCut("a removal", c, want, lost)
	if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
		t.Fatal(err)
	}
	if !r.killed("restore", c.CopyID, "* worktree add *", 0) {
		t.Fatal("it was not cut")
	}
	leave("packed-refs", "refs/heads/"+c.Branch)
	r.write(c.Path+"/.git", "") // git makes the file before it writes the link into it
	r.afterCut("a restore", c, want, lost)
	if !r.killed("make", r.dir, "* worktree add *", 0) {
		t.Fatal("it was not cut")
	}
	r.free()
	leave("packed-refs", "refs/heads/lunafold/fix-login-2")
	recs, err := r.e.all()
	if err != nil {
		t.Fatal(err)
	}
	half := recs[0].Copy.Path // the newest
	r.write(half+"/.git", "")
	if c := r.newCopy("Fix login"); c.Name != "fix-login-2" || c.Path == half || exists(half) {
		t.Errorf("after a making: %s in %s; %s is there: %t", c.Name, c.Path, half, exists(half))
	}
}

// A copy of a project that somebody deleted goes when its time is over, one whose disk is away waits.
func TestDeletedProject(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.git(r.root, "clone", "-q", "shop", "disk/other")
	var copies []contract.LocalCopy
	for _, dir := range []string{"shop", "shop", "disk/other"} {
		c, err := r.e.Make(ctx, r.path(dir), "Fix login")
		if err != nil {
			t.Fatal(err)
		}
		r.clock.Advance(time.Second)
		r.write(c.Path+"/x.db", "ignored\n")
		copies = append(copies, c)
	}
	for _, c := range copies[1:] {
		if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeAll(r.dir); err != nil {
		t.Fatal(err)
	}
	r.mv("disk", "away")
	r.clock.Advance(31 * 24 * time.Hour)
	if err := r.e.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got := states(r.list("")); !slices.Equal(got, []string{"fix-login working", "fix-login saved"}) {
		t.Errorf("the folder of one is there, the disk of the other is away: %v", got)
	}
	if err := removeAll(r.path("shop.copies")); err != nil {
		t.Fatal(err)
	}
	r.mv("away", "disk")
	if err := r.e.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got := states(r.list("")); len(got) != 0 || exists(r.path("disk/other.copies")) || r.git(r.path("disk/other"), "for-each-ref", savedRefs) != "" {
		t.Errorf("left: %v", got)
	}
}

func TestWorthKeeping(t *testing.T) {
	// As git prints it: "web/" and "deep/" hold nothing but ignored files, "vendor" holds tracked ones as well.
	got := worthKeeping([]string{".env", "data/", "deep/", "deep/er/", "deep/er/x.db", "node_modules/", "pkg/__pycache__/", "pkg/__pycache__/a.pyc",
		"vendor/x.db", "web/", "web/node_modules/", "web/x.log"})
	if want := []string{".env", "data/", "deep/er/x.db", "vendor/x.db", "web/x.log"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
