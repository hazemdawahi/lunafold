//go:build unix

package copies

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var ctx = context.Background()

// A git that changes something holds the copy's lock too. So when the process that started it is killed, the next one does
// not get the lock before that git is gone.
func TestGitHoldsTheLock(t *testing.T) {
	const dies = "COPIES_TEST_DIES"
	if state := os.Getenv(dies); state != "" { // the process that is killed
		e, err := newEngine(contract.CopiesDeps{StateDir: state, HasKey: func(string) bool { return false }})
		if err != nil {
			t.Fatal(err)
		}
		lock, err := e.tryLock("one")
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.gitWith(ctx, gitRun{dir: state, hold: lock}, "merge")
		t.Fatalf("it was not killed: %v", err)
	}
	r := newRig(t)
	mark := filepath.Join(r.root, "mark")
	r.standIn("git", `echo began >"`+mark+`"; sleep 1; echo ended >"`+mark+`"`)
	cmd := exec.Command(os.Args[0], "-test.run=^TestGitHoldsTheLock$")
	cmd.Env = append(os.Environ(), dies+"="+filepath.Join(r.root, "state"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); r.read(mark) != "began\n"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("git did not start")
		}
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if f, err := r.e.tryLock("one"); f != nil || err != nil {
		t.Fatalf("the lock is free while git runs (%v)", err)
	}
	f, err := r.e.lock(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got := r.read(mark); got != "ended\n" {
		t.Errorf("the lock was free before git ended: %q", got)
	}
}

func TestGitEndsWithItsCaller(t *testing.T) {
	r := newRig(t)
	mark := filepath.Join(r.root, "mark")
	r.standIn("git", `sleep 1; echo ended >"`+mark+`"`)
	soon, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := r.e.git(soon, r.dir, "status"); !errors.Is(err, context.DeadlineExceeded) || r.read(mark) != "(none)" {
		t.Errorf("a git that only reads: %v", err)
	}
	lock, err := r.e.tryLock("one")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := r.e.gitWith(soon, gitRun{dir: r.dir, hold: lock}, "merge"); err != nil || r.read(mark) != "ended\n" {
		t.Errorf("a git that changes something was cut: %v", err)
	}
}

func TestGitTellsWhatWentWrong(t *testing.T) {
	r := newRig(t)
	r.git(r.dir, "checkout", "-q", "-b", "work")
	r.write("shop/a.txt", "a2\n")
	r.write("shop/new/ü.txt", "n\n")
	r.commit(r.dir, "two")
	r.git(r.dir, "checkout", "-q", "main")
	r.write("shop/a.txt", "mine\n")
	r.write("shop/new/ü.txt", "mine\n")
	_, err := r.e.git(ctx, r.dir, "-c", "core.quotePath=false", "merge", "--ff-only", "work")
	var g *gitError
	if !errors.As(err, &g) || exitCode(err) != 1 || !slices.Equal(g.paths(), []string{"a.txt", "new/ü.txt"}) {
		t.Errorf("%v", err)
	}
	for words, cause := range map[string]string{"warning: a list\n\ta.txt\nfatal: the cause\n": "fatal: the cause", "Schwerwiegend: X\nY\n": "Schwerwiegend: X", "": ""} {
		if got := (&gitError{args: []string{"merge"}, code: 128, stderr: words}).Error(); got != "git merge ended with 128: "+cause {
			t.Errorf("%q", got)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := r.e.git(ctx, r.dir, "status"); contract.CopyRefusalOf(err) != contract.CopyRefusalNoGit {
		t.Errorf("no git: %v", err)
	}
}

// A git that puts an object into the repository just when the end of a `git gc` takes that folder away fails, and works when
// it runs once more. So does one that lists the worktrees or the branches while another is made or goes. No other command
// runs again: what one changed before it failed could be in its way.
func TestGitRunsAgain(t *testing.T) {
	r := newRig(t)
	r.git(r.dir, "checkout", "-q", "-b", "side")
	r.write("shop/a.txt", "side\n")
	r.commit(r.dir, "side")
	r.git(r.dir, "checkout", "-q", "main")
	r.write("shop/a.txt", "main\n")
	log := r.path("git.log")
	r.standIn("git", `name=$(while [ "$1" = -c ]; do shift 2; done; [ "$1" = worktree ] && echo "$1-$2" || echo "$1")
echo "$name" >>"`+log+`"
[ "$(grep -cx -- "$name" "`+log+`")" -gt 1 ] || { echo "error: unable to create temporary file: Invalid argument" >&2; exit 128; }
exec "$REAL" "$@"`)
	for _, args := range [][]string{{"add", "-u"}, {"write-tree"}, {"commit", "-q", "-m", "main"}, {"commit-tree", "HEAD^{tree}", "-m", "x"},
		{"rev-list", "--branches"}, {"worktree", "list"}} {
		if _, err := r.e.git(ctx, r.dir, args...); err != nil {
			t.Error(err)
		}
	}
	for range 2 {
		if _, fits, paths, err := r.e.mergeTrees(ctx, r.dir, "main", "side"); fits || !slices.Equal(paths, []string{"a.txt"}) || err != nil {
			t.Errorf("a merge with a conflict: %t %v %v", fits, paths, err)
		}
	}
	for _, args := range [][]string{{"rev-parse", "HEAD"}, {"worktree", "add", "../new"}} {
		if _, err := r.e.git(ctx, r.dir, args...); exitCode(err) != 128 {
			t.Errorf("%v: %v", args, err)
		}
	}
	runs := map[string]int{}
	for _, name := range strings.Fields(r.read(log)) {
		runs[name]++
	}
	want := map[string]int{"add": 2, "write-tree": 2, "commit": 2, "commit-tree": 2, "rev-list": 2, "worktree-list": 2, "merge-tree": 3, "rev-parse": 1, "worktree-add": 1}
	if !maps.Equal(runs, want) {
		t.Errorf("runs %v, want %v", runs, want)
	}
}

// A hook of another repository that runs lunafold does not lead it there.
func TestGitEnv(t *testing.T) {
	got := gitEnv([]string{"PATH=/bin", "GIT_DIR=/elsewhere/.git", "GIT_INDEX_FILE=/elsewhere/index", "GIT_AUTHOR_NAME=Sam", "GIT_SSH_COMMAND=ssh -q",
		"GIT_NO_REPLACE_OBJECTS=", "LUNAFOLD_MACHINE_TOKEN=a-token"})
	want := []string{"PATH=/bin", "GIT_AUTHOR_NAME=Sam", "GIT_SSH_COMMAND=ssh -q", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_LFS_SKIP_DOWNLOAD_ERRORS=1",
		"GIT_NO_REPLACE_OBJECTS=1"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestGitTooOld(t *testing.T) {
	for version, old := range map[string]bool{
		"git version 2.34.1": true, "git version 2.37.9": true, "git version 1.8.3.1": true, "no number": true,
		"git version 2.38.0": false, "git version 2.38": false, "git version 2.54.0 (Apple Git-157)": false,
		"git version 2.47.1.windows.2": false, "git version 3.0.0-rc1": false,
	} {
		if err := gitTooOld(version); (contract.CopyRefusalOf(err) == contract.CopyRefusalGitTooOld) != old {
			t.Errorf("%q: %v", version, err)
		}
	}
}

// Git takes a folder of a cloned project for a repository, with settings of its own, when it has the files of one. Lunafold's
// git does not: a filter there would run a program.
func TestRepositoryInTheContent(t *testing.T) {
	r := newRig(t)
	r.write("other/a.txt", "a\n")
	r.git(r.path("other"), "init", "-q", "-b", "main", ".")
	r.commit(r.path("other"), "one")
	if err := os.Rename(r.path("other/.git"), r.path("shop/sub")); err != nil {
		t.Fatal(err)
	}
	r.write("shop/sub/config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n[filter \"x\"]\n\tclean = \"touch '"+r.path("ran")+"'; cat\"\n")
	r.write("shop/sub/.gitattributes", "* filter=x\n")
	r.write("shop/sub/a.txt", "a\n") // the same, and newer than the index: git has to compare it, through the filter
	r.commit(r.dir, "content")
	c, err := r.e.Make(ctx, r.path("shop/sub"), "Fix login")
	if exists(r.path("ran")) || err == nil && c.Project != r.dir {
		t.Errorf("the filter ran: %t; made for %q (%v)", exists(r.path("ran")), c.Project, err)
	}
}

func TestProjectAt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	common := filepath.Join(r.dir, ".git")
	r.write("shop/src/deep/x.go", "package deep\n")
	r.git(r.dir, "worktree", "add", "-q", "-b", "side", "../side")
	r.git(r.dir, "worktree", "add", "-q", "-b", "lunafold/fix", "../shop.copies/fix-96h9j4")
	c := contract.LocalCopy{CopyID: contract.NewID(contract.IDPrefixCopy, r.clock.Now()), Project: r.dir, Path: filepath.Join(r.root, "shop.copies", "fix-96h9j4")}
	if err := r.e.store(&record{Copy: c}); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{
		"shop": "shop", "shop/src/deep": "shop", "side": "side", // the owner's own worktree is a project of its own
		"shop.copies/fix-96h9j4": "shop",
	} {
		p, err := r.e.projectAt(ctx, r.path(dir))
		if err != nil || p.dir != r.path(want) || p.common != common {
			t.Errorf("%s: %+v %v", dir, p, err)
		}
	}
	r.git(r.root, "init", "-q", "--bare", "bare.git")
	for _, dir := range []string{".", "bare.git", "nowhere"} {
		if _, err := r.e.projectAt(ctx, r.path(dir)); contract.CopyRefusalOf(err) != contract.CopyRefusalNoRepository {
			t.Errorf("%s: %v", dir, err)
		}
	}
	r.git(r.root, "clone", "-q", "shop", "side\nbeside") // git prints its answers one on a line: this would be the project side
	if p, err := r.e.projectAt(ctx, r.path("side\nbeside")); contract.CopyRefusalOf(err) != contract.CopyRefusalNoPlace {
		t.Errorf("a line break in the name: %+v %v", p, err)
	}
}

func TestRecords(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	var ids []string
	for i := range 3 {
		r.clock.Advance(time.Second)
		ids = append(ids, contract.NewID(contract.IDPrefixCopy, r.clock.Now()))
		rec := &record{Copy: contract.LocalCopy{CopyID: ids[i], Title: "Fix login", State: contract.CopyStateWorking}, Step: &step{Kind: stepUpdate, From: "a", To: "b"}}
		if err := r.e.store(rec); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.changed) != 3 {
		t.Errorf("told %d changes", len(r.changed))
	}
	r.write("state/copies/"+contract.NewID(contract.IDPrefixCopy, r.clock.Now())+".json", "{half")
	recs, err := r.engine().all()
	if err != nil || len(recs) != 3 {
		t.Fatalf("%d records, %v", len(recs), err)
	}
	for i, rec := range recs { // newest first
		if rec.Copy.CopyID != ids[2-i] || rec.Step.To != "b" || rec.Copy.UpdatedAt == 0 {
			t.Errorf("%d: %+v", i, rec)
		}
	}
	if err := r.e.forget(ids[0]); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{ids[0], "", "cpy_", "cpy_../../config", strings.Replace(ids[1], "cpy_", "", 1)} {
		if _, err := r.e.load(id); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("%q: %v", id, err)
		}
	}
	if st, err := os.Stat(filepath.Join(r.root, "state", "copies", ids[1]+".json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", st, err)
	}
}

// Two commands do not work on one copy at a time. The second is told so at once.
func TestOpenIsForOne(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	id := r.newCopy("Fix login").CopyID
	rec, p, done, err := r.e.open(ctx, id)
	if err != nil || p.dir != r.dir || rec.lock == nil {
		t.Fatalf("%+v %+v %v", rec, p, err)
	}
	if _, _, _, err := r.engine().open(ctx, id); contract.CopyRefusalOf(err) != contract.CopyRefusalBusy {
		t.Errorf("a second command: %v", err)
	}
	done()
	if _, _, done, err := r.engine().open(ctx, id); err != nil {
		t.Errorf("after it: %v", err)
	} else {
		done()
	}
}
