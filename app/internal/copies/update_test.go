//go:build unix

package copies

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// refuses fails the test unless err is that refusal with these paths.
func (r *rig) refuses(err error, want contract.CopyRefusal, paths ...string) {
	r.t.Helper()
	var e *contract.Error
	if contract.CopyRefusalOf(err) != want || !errors.As(err, &e) {
		r.t.Fatalf("%v, want %s", err, want)
	}
	if got, _ := e.Details["paths"].([]string); !slices.Equal(got, paths) {
		r.t.Fatalf("%s names %q, want %q", want, got, paths)
	}
}

// objects are all objects of the project's repository, also those that nothing names.
func (r *rig) objects() []string {
	return strings.Fields(r.git(r.dir, "cat-file", "--batch-check=%(objectname)", "--batch-all-objects", "--unordered"))
}

// update runs Update, which has to end at want.
func (r *rig) update(id string, want contract.CopyState) contract.LocalCopy {
	r.t.Helper()
	c, err := r.e.Update(ctx, id)
	if err != nil || c.State != want {
		r.t.Fatalf("it stands at %q, not %q: %+v %+v, %v", c.State, want, c, c.Conflicts, err)
	}
	return c
}

func TestSave(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/AGENTS.md", "for agents\n") // that nobody committed
	r.write("shop/.env.local", "TOKEN=one\n")
	c := r.work("# Fix login", "a.txt", "a2\n", "new/we \"ird\tü.txt", "n\n", ".env.local", "TOKEN=one\n", "certs/dev.pem", "secret\n",
		".env.example", "TOKEN=\n", "ignored.db", "i\n", "nested/f", "nested\n", "AGENTS.md", "for agents\n", ":(top)odd", "o\n")
	in := func(name string) string { return filepath.Join(c.Path, name) }
	r.git(in("nested"), "init", "-q", ".")
	r.commit(in("nested"), "of its own")
	r.git(c.Path, "worktree", "add", "-q", "-b", "helper", ".claude/worktrees/helper")
	r.git(c.Path, "add", "certs/dev.pem", "a.txt") // as a session does that adds everything
	if err := errors.Join(os.Remove(in("b.txt")), os.Symlink("/nowhere", in("link"))); err != nil {
		t.Fatal(err)
	}
	large, err := os.Create(in("large.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(large.Truncate(contract.CopyCommitFileMaxBytes+1), large.Close()); err != nil {
		t.Fatal(err)
	}

	c = r.update(c.CopyID, contract.CopyStateWorking)
	if want := []string{"certs/dev.pem", "large.bin", "nested/"}; !slices.Equal(c.LeftOut, want) {
		t.Errorf("left out %q, want %q", c.LeftOut, want)
	}
	if got, want := r.git(c.Path, "-c", "core.quotePath=false", "show", "--name-status", "--no-renames", "--format=%an <%ae>|%s|%b", "HEAD"),
		"Sam <sam@example.invalid>|# Fix login|Saved by Lunafold.\n\n\nA\t.env.example\nA\t:(top)odd\nM\ta.txt\nD\tb.txt\nA\tlink\nA\t\"new/we \\\"ird\\tü.txt\""; got != want {
		t.Errorf("the commit is\n%s\nwant\n%s", got, want)
	}
	for _, name := range []string{".env.local", "nested/f"} {
		if id := r.git(c.Path, "hash-object", name); slices.Contains(r.objects(), id) {
			t.Errorf("%s is in the repository", name)
		}
	}
	if got := r.status(c.Path); got != "?? .claude/; ?? .env.local; ?? AGENTS.md; ?? certs/; ?? large.bin; ?? nested/" {
		t.Errorf("status after it: %s", got)
	}
	tip := r.git(c.Path, "rev-parse", "HEAD")
	if r.update(c.CopyID, contract.CopyStateWorking); r.git(c.Path, "rev-parse", "HEAD") != tip {
		t.Error("nothing was new, and there is another commit")
	}

	// An instruction file that the copy changed is its own work, but the project does not track it: a merge could not land.
	r.write(in("AGENTS.md"), "for agents, and more\n")
	r.write(in(".env.local"), "TOKEN=two\n")
	if c = r.update(c.CopyID, contract.CopyStateWorking); !slices.Equal(c.LeftOut, []string{".env.local", "AGENTS.md", "certs/dev.pem", "large.bin", "nested/"}) {
		t.Errorf("left out %q", c.LeftOut)
	}
	// Once the project has it, it is merged like any other.
	r.git(r.dir, "add", "AGENTS.md")
	r.git(r.dir, "commit", "-q", "-m", "for agents")
	if c = r.update(c.CopyID, contract.CopyStateConflicts); !slices.Equal(c.Conflicts.Paths, []string{"AGENTS.md"}) || slices.Contains(c.LeftOut, "AGENTS.md") {
		t.Errorf("%+v, left out %q", c.Conflicts, c.LeftOut)
	}
}

// What a command wrote into a folder that the project forgot to ignore is no work, also when the session staged it. Its name
// is told only where a person can have made such a folder.
func TestSaveLeavesOutputAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/vendor/lib.js", "ours\n")
	r.commit(r.dir, "a folder of that name with work in it")
	r.write("shop/dist/app.js", "built here too\n")
	c := r.work("Fix login", "w.txt", "w\n", "vendor/more.js", "ours\n", "web/__pycache__/x.pyc", "p\n", "web/target/out", "o\n", "build/app.js", "b\n", "dist/app.js", "d\n")
	for _, staged := range []bool{true, false} {
		if staged {
			r.git(c.Path, "add", "-A")
		}
		c = r.update(c.CopyID, contract.CopyStateWorking)
		if !slices.Equal(c.LeftOut, []string{"build/", "web/target/"}) {
			t.Errorf("staged %t: left out %q", staged, c.LeftOut)
		}
		if got := r.git(c.Path, "diff", "--name-only", "main", "HEAD"); got != "vendor/more.js\nw.txt" {
			t.Errorf("staged %t: the commit has %q", staged, got)
		}
		if r.read(c.Path+"/web/__pycache__/x.pyc") != "p\n" || r.read(c.Path+"/build/app.js") != "b\n" {
			t.Errorf("staged %t: the copy has %q", staged, r.tree(c.Path))
		}
	}
}

func TestSaveWithoutAName(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.git(r.dir, "config", "user.useConfigOnly", "true")
	r.e.env = slices.DeleteFunc(r.e.env, func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_AUTHOR_") || strings.HasPrefix(kv, "GIT_COMMITTER_")
	})
	c := r.work("Fix login", "a.txt", "a2\n")
	r.update(c.CopyID, contract.CopyStateWorking)
	if got := r.git(c.Path, "log", "-1", "--format=%an <%ae>, %cn <%ce>"); got != "Lunafold <lunafold@localhost>, Lunafold <lunafold@localhost>" {
		t.Error(got)
	}
	r.git(r.dir, "config", "user.name", "Kim")
	r.git(r.dir, "config", "user.email", "kim@example.invalid")
	r.write(c.Path+"/a.txt", "a3\n")
	r.update(c.CopyID, contract.CopyStateWorking)
	if got := r.git(c.Path, "log", "-1", "--format=%an <%ae>"); got != "Kim <kim@example.invalid>" {
		t.Error(got)
	}
}

// In a sparse copy the files outside are not gone, and a new one outside is saved.
func TestSaveInASparseCopy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/in/f", "1\n")
	r.write("shop/out/f", "1\n")
	r.commit(r.dir, "folders")
	r.git(r.dir, "sparse-checkout", "set", "in")
	c := r.work("Fix login", "in/f", "2\n", "out/new", "n\n")
	if exists(filepath.Join(c.Path, "out/f")) {
		t.Fatal("the copy is not sparse")
	}
	r.update(c.CopyID, contract.CopyStateWorking)
	if got := r.git(c.Path, "ls-tree", "-r", "--name-only", "HEAD"); got != ".gitignore\na.txt\nb.txt\nin/f\nout/f\nout/new" {
		t.Errorf("the commit has %q", got)
	}

	// Git would write over a file here that it does not track.
	r.write("shop/in/local.db", "main's\n")
	r.git(r.dir, "add", "-f", "in/local.db")
	r.git(r.dir, "commit", "-q", "-m", "a database")
	r.write(c.Path+"/in/local.db", "the copy's\n")
	if c = r.update(c.CopyID, contract.CopyStateConflicts); !slices.Equal(c.Conflicts.Paths, []string{"in/local.db"}) || r.read(c.Path+"/in/local.db") != "the copy's\n" {
		t.Errorf("%+v, and the file is %q", c.Conflicts, r.read(c.Path+"/in/local.db"))
	}
}

func TestSaveRefusals(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.work("Fix login", "a.txt", "a2\n")
	r.git(c.Path, "commit", "-q", "-a", "-m", "work")
	r.write("shop/a.txt", "a3\n")
	r.commit(r.dir, "main went on")
	update := func() error { _, err := r.e.Update(ctx, c.CopyID); return err }

	r.stops(c.Path, "rebase", "main")
	r.refuses(update(), contract.CopyRefusalInProgress)
	r.git(c.Path, "rebase", "--abort")
	r.stops(c.Path, "merge", "main")
	r.refuses(update(), contract.CopyRefusalInProgress)
	r.git(c.Path, "merge", "--abort")
	r.write("shop/a.txt", "a4\n")
	r.git(r.dir, "stash", "-q")
	r.stops(c.Path, "stash", "pop") // it leaves conflicts, and nothing that says so but the index
	r.refuses(update(), contract.CopyRefusalInProgress)
	r.git(c.Path, "reset", "-q", "--hard")

	r.git(c.Path, "checkout", "-q", "-b", "mine")
	r.refuses(update(), contract.CopyRefusalOtherBranch)
	r.git(c.Path, "checkout", "-q", "--detach")
	r.refuses(update(), contract.CopyRefusalOtherBranch)
	r.git(c.Path, "checkout", "-q", c.Branch)

	r.git(r.dir, "config", "extensions.worktreeConfig", "true")
	r.git(c.Path, "config", "--worktree", "core.worktree", r.dir) // git would take the project's own files for the copy's
	r.refuses(update(), contract.CopyRefusalNoRepository)
	r.git(r.dir, "--git-dir", link(c.Path), "config", "--worktree", "--unset", "core.worktree")

	r.write(c.Path+"/b.txt", "b2\n")
	lock := r.git(c.Path, "rev-parse", "--absolute-git-dir") + "/index.lock"
	r.clock.Advance(time.Since(r.clock.Now()))
	r.write(lock, "")
	for range 2 { // and the lock of the other git stays
		r.refuses(update(), contract.CopyRefusalBusy)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}

	r.write(c.Path+"/lib/f", "n\n")
	r.git(c.Path+"/lib", "init", "-q", ".")
	r.commit(c.Path+"/lib", "of its own")
	r.git(c.Path, "add", "lib") // git warns, and takes its name
	before := r.git(c.Path, "rev-parse", "HEAD")
	r.refuses(update(), contract.CopyRefusalSubmodules, "lib")
	if r.git(c.Path, "rev-parse", "HEAD") != before {
		t.Error("it was committed all the same")
	}
	r.git(c.Path, "rm", "-q", "--cached", "-f", "lib")
	r.update(c.CopyID, contract.CopyStateConflicts)

	// The work is saved before the target is found gone. That save is over then: the next call finds a lock of another
	// git, and leaves it.
	r.write(c.Path+"/b.txt", "b3\n")
	r.git(r.dir, "branch", "-m", "main", "trunk")
	r.clock.Advance(time.Since(r.clock.Now()))
	r.refuses(update(), contract.CopyRefusalNoBranch)
	r.write(lock, "")
	r.refuses(update(), contract.CopyRefusalNoBranch)
	if got := r.git(c.Path, "show", "HEAD:b.txt"); got != "b3" || !exists(lock) {
		t.Errorf("saved %q, the lock of the other git is there: %v", got, exists(lock))
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	r.git(r.dir, "branch", "-m", "trunk", "main")

	if err := os.RemoveAll(c.Path); err != nil {
		t.Fatal(err)
	}
	r.refuses(update(), contract.CopyRefusalFolderGone)
	// A folder in its place is not the copy: git must not find the repository around it.
	r.git(r.root, "init", "-q", ".")
	r.write(c.Path+"/x", "x\n")
	r.refuses(update(), contract.CopyRefusalFolderGone)
}

// What the owner takes off main does not come back with a copy that was made from it, and the copy keeps its own work: also
// when he takes the copy's own merge off.
func TestTargetThatWentBack(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	r.write("shop/secret.txt", "s\n")
	r.write("shop/big.txt", "b\n")
	r.commit(r.dir, "with too much")
	c := r.work("Fix login", "new.txt", "n\n")
	r.commit(c.Path, "work")
	r.git(r.dir, "rm", "-q", "secret.txt")
	r.git(r.dir, "commit", "-q", "--amend", "-m", "without the secret")
	c = r.update(c.CopyID, contract.CopyStateWorking)
	if exists(c.Path+"/secret.txt") || !exists(c.Path+"/big.txt") || r.read(c.Path+"/new.txt") != "n\n" {
		t.Errorf("amended: the copy has %q", r.tree(c.Path))
	}
	r.git(r.dir, "reset", "-q", "--hard", "HEAD~1")
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	if exists(r.path("shop/secret.txt")) || exists(r.path("shop/big.txt")) || r.read("shop/new.txt") != "n\n" || r.status(r.dir) != "" {
		t.Errorf("reset, and merged: %q", r.tree(r.dir))
	}

	r.git(r.dir, "reset", "-q", "--hard", c.Merge.Into)
	r.write("shop/b.txt", "b2\n")
	r.commit(r.dir, "main went another way")
	c = r.update(c.CopyID, contract.CopyStateWorking)
	if r.read(c.Path+"/new.txt") != "n\n" || r.read(c.Path+"/b.txt") != "b2\n" {
		t.Errorf("its merge was taken off: the copy has %q", r.tree(c.Path))
	}
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	if r.read("shop/new.txt") != "n\n" || r.read("shop/b.txt") != "b2\n" {
		t.Errorf("merged again: %q", r.tree(r.dir))
	}

	// Further back than main was at the merge: main's own commit stays off, and the copy's work before and after the merge counts.
	r.update(c.CopyID, contract.CopyStateMerged)
	r.git(r.dir, "reset", "-q", "--hard", c.Merge.Into+"~1")
	r.write(c.Path+"/later.txt", "l\n")
	r.merge(c.CopyID, contract.CopyStateMerged)
	if r.read("shop/new.txt") != "n\n" || r.read("shop/later.txt") != "l\n" || r.read("shop/b.txt") == "b2\n" {
		t.Errorf("merged after a reset to before the merge: %q", r.tree(r.dir))
	}
}

// `merge=ours` in a .gitattributes keeps main's version, as for an owner who merges the branch.
func TestUpdateKeepsWhatIsMarkedAsOurs(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.git(r.dir, "config", "merge.ours.driver", "true")
	r.write("shop/.gitattributes", "deploy.yml merge=ours\n")
	r.write("shop/deploy.yml", "1\n")
	r.commit(r.dir, "a file that stays")
	c := r.work("Fix login", "deploy.yml", "the copy's\n", "a.txt", "a2\n")
	r.write("shop/deploy.yml", "2\n")
	r.commit(r.dir, "main's newer one")
	c = r.update(c.CopyID, contract.CopyStateWorking)
	if r.read(c.Path+"/deploy.yml") != "2\n" || r.read(c.Path+"/a.txt") != "a2\n" {
		t.Errorf("the copy has %q", r.tree(c.Path))
	}
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	empty, c := r.work("Empty"), r.work("Fix login", "a.txt", "a2\n")
	r.write("shop/b.txt", "b2\n")
	first := r.commit(r.dir, "main went on")

	c = r.update(c.CopyID, contract.CopyStateWorking)
	if got := r.git(c.Path, "log", "-1", "--format=%P|%s"); got != r.git(c.Path, "rev-parse", "HEAD^1")+" "+first+"|Merge branch 'main' into lunafold/fix-login" {
		t.Errorf("the merge is %s", got)
	}
	if r.read(c.Path+"/a.txt") != "a2\n" || r.read(c.Path+"/b.txt") != "b2\n" || r.status(c.Path) != "" {
		t.Errorf("a %q, b %q, %s", r.read(c.Path+"/a.txt"), r.read(c.Path+"/b.txt"), r.status(c.Path))
	}
	// One without work of its own is as if it was made now.
	if empty = r.update(empty.CopyID, contract.CopyStateWorking); empty.Base != first || r.git(empty.Path, "rev-parse", "HEAD") != first {
		t.Errorf("the empty copy starts at %s", empty.Base)
	}
	if _, err := r.e.Merge(ctx, empty.CopyID, ""); contract.CopyRefusalOf(err) != contract.CopyRefusalNothingNew {
		t.Errorf("the empty copy: %v", err)
	}

	// Conflicts name the files and change nothing. The way on is a merge of that commit, by hand.
	r.write("shop/a.txt", "a3\n")
	second := r.commit(r.dir, "the same line")
	before := r.folder(c.Path)
	c = r.update(c.CopyID, contract.CopyStateConflicts)
	if c.Conflicts.Commit != second || !slices.Equal(c.Conflicts.Paths, []string{"a.txt"}) || r.folder(c.Path) != before {
		t.Errorf("%+v", c.Conflicts)
	}
	r.stops(c.Path, "merge", c.Conflicts.Commit)
	r.write(c.Path+"/a.txt", "both\n")
	r.git(c.Path, "commit", "-q", "-a", "-m", "both")
	tip := r.git(c.Path, "rev-parse", "HEAD")
	if c = r.update(c.CopyID, contract.CopyStateWorking); c.Conflicts != nil || r.git(c.Path, "rev-parse", "HEAD") != tip {
		t.Errorf("after the merge by hand: %+v", c.Conflicts)
	}

	// A file that no commit has can be in the way of one that the target brings.
	r.write("shop/local.db", "main's\n")
	r.git(r.dir, "add", "-f", "local.db")
	r.git(r.dir, "commit", "-q", "-m", "a database")
	r.write(c.Path+"/local.db", "the copy's\n")
	if c = r.update(c.CopyID, contract.CopyStateConflicts); !slices.Equal(c.Conflicts.Paths, []string{"local.db"}) || r.read(c.Path+"/local.db") != "the copy's\n" {
		t.Errorf("%+v", c.Conflicts)
	}
}

// Git can find that two commits do not fit without naming a file: one side split a folder, the other put a new file in it.
func TestConflictWithoutAFile(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, f := range []string{"1", "2", "3", "4"} {
		r.write("shop/d/f"+f, "line "+f+"\nmore "+f+"\nlast "+f+"\n")
	}
	r.commit(r.dir, "a folder")
	c := r.work("Split")
	if err := errors.Join(os.Mkdir(c.Path+"/x", 0o755), os.Mkdir(c.Path+"/y", 0o755)); err != nil {
		t.Fatal(err)
	}
	r.git(c.Path, "mv", "d/f1", "d/f2", "x/")
	r.git(c.Path, "mv", "d/f3", "d/f4", "y/")
	r.write("shop/d/new", "new\n")
	at := r.commit(r.dir, "a new file in it")
	c = r.update(c.CopyID, contract.CopyStateConflicts)
	if c.Conflicts.Commit != at || c.Conflicts.Paths == nil || len(c.Conflicts.Paths) > 0 {
		t.Errorf("%+v", c.Conflicts)
	}
}
