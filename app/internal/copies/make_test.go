//go:build unix

package copies

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A copy is a locked worktree beside the project, and nothing of the project changes for it.
func TestMake(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.git(r.root, "init", "-q", ".") // a repository around it
	r.write(".gitignore", "/state/\n/shop/\n")
	r.commit(r.root, "outer")
	r.write("shop/new.txt", "mine\n")
	if err := os.Chmod(r.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	config, tree, status := r.read("shop/.git/config"), r.tree(r.dir), r.status(r.dir)

	c := r.newCopy("  Fix\n login ")
	id6 := c.CopyID[len(c.CopyID)-6:]
	want := contract.LocalCopy{CopyID: c.CopyID, Project: r.dir, Path: filepath.Join(r.root, "shop.copies", "fix-login-"+id6), Title: "Fix login",
		Name: "fix-login", Branch: "lunafold/fix-login", Target: "main", Base: r.git(r.dir, "rev-parse", "main"), State: contract.CopyStateWorking,
		PortBase: contract.CopyPortBase, Uncommitted: 1, Lacks: []string{}, LeftOut: []string{}, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
	if fmt.Sprintf("%+v", c) != fmt.Sprintf("%+v", want) {
		t.Errorf("got  %+v\nwant %+v", c, want)
	}
	if got := r.git(c.Path, "symbolic-ref", "HEAD"); got != "refs/heads/"+c.Branch {
		t.Errorf("on %s", got)
	}
	if got := r.read(c.Path + "/a.txt"); got != "a1\n" || r.status(c.Path) != "" {
		t.Errorf("a.txt %q, status %q", got, r.status(c.Path))
	}
	if got := r.read("shop/.git/worktrees/fix-login-" + id6 + "/locked"); strings.TrimSpace(got) != "lunafold copy "+c.CopyID {
		t.Errorf("the lock says %q", got)
	}
	if fi, err := os.Stat(filepath.Dir(c.Path)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the copies folder: %v %v", fi, err)
	}
	if got := r.read("shop.copies/.gitignore"); got != contract.CopiesFolderIgnore {
		t.Errorf("its .gitignore: %q", got)
	}
	if got := r.status(r.root); got != "" {
		t.Errorf("the repository around it shows %q", got)
	}
	if r.read("shop/.git/config") != config || !maps.Equal(r.tree(r.dir), tree) || r.status(r.dir) != status {
		t.Errorf("the project changed: status %q, was %q", r.status(r.dir), status)
	}
	if want := []contract.CopyState{contract.CopyStateMaking, contract.CopyStateWorking}; !slices.Equal(r.changed, want) {
		t.Errorf("told %v", r.changed)
	}
	r.git(r.dir, "worktree", "prune", "--expire", "now")
	r.git(r.dir, "gc", "-q", "--prune=now")
	if got := r.status(c.Path); got != "" {
		t.Errorf("after gc: %q", got)
	}
}

func TestCopyName(t *testing.T) {
	for title, want := range map[string]string{
		"Fix login": "fix-login", "  --Fix   the LOGIN!  ": "fix-the-login", "修正": "copy", "v2.0 (beta)": "v2-0-beta", "über": "ber",
		"con": "con-copy", "LPT1": "lpt1-copy", "console": "console", "com0": "com0", "../../etc": "etc",
		strings.Repeat("abcdefghi ", 6): "abcdefghi-abcdefghi-abcdefghi-abcdefghi",
		strings.Repeat("x", 60):         strings.Repeat("x", 40),
	} {
		if got := copyName(title, 1); got != want {
			t.Errorf("%q: %q, want %q", title, got, want)
		}
	}
	for n, want := range map[int]string{2: strings.Repeat("x", 38) + "-2", 10: strings.Repeat("x", 37) + "-10"} {
		if got := copyName(strings.Repeat("x", 60), n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
	if got := copyName("con", 2); got != "con-copy-2" {
		t.Errorf("con again: %q", got)
	}
}

// A name that a branch has, here or on a remote, or a copy that can come back, is taken.
func TestMakeFindsAFreeName(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	first := r.newCopy("Fix login")
	if _, err := r.e.Remove(ctx, first.CopyID, false); err != nil {
		t.Fatal(err)
	}
	r.git(r.dir, "branch", "lunafold/Fix-Login-2")
	r.git(r.dir, "branch", "lunafold/fix-login-3/x")
	r.git(r.dir, "update-ref", "refs/remotes/origin/lunafold/Fix-Login-4", "main") // pushed by a session that is long gone
	if c := r.newCopy("fix LOGIN"); c.Name != "fix-login-5" || c.Branch != "lunafold/fix-login-5" {
		t.Errorf("%s on %s", c.Name, c.Branch)
	}
	r.git(r.root, "clone", "-q", "shop", "other") // another project has names of its own
	if c, err := r.e.Make(ctx, r.path("other"), "Fix login"); err != nil || c.Name != "fix-login" {
		t.Errorf("in another project: %s %v", c.Name, err)
	}
}

func TestMakeBesideABranchNamedLunafold(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.git(r.dir, "branch", "lunafold")
	for _, want := range []string{"fix-login", "fix-login-2"} {
		if c := r.newCopy("Fix login"); c.Name != want || c.Branch != "lunafold-copy/"+want {
			t.Errorf("%s on %s", c.Name, c.Branch)
		}
	}
}

// What is not Lunafold's stays as it is, and the copies go next to it.
func TestMakeLeavesOtherFoldersAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop.copies/mine.txt", "mine\n")
	r.write("shop.copies-2", "a file\n")
	r.write("elsewhere/x", "x\n")
	if err := os.Symlink("elsewhere", r.path("shop.copies-3")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.path("shop.copies-4"), 0o755); err != nil { // empty: what a cut making leaves
		t.Fatal(err)
	}
	for _, title := range []string{"One", "Two"} {
		if c := r.newCopy(title); filepath.Dir(c.Path) != r.path("shop.copies-4") {
			t.Errorf("%s went to %s", title, c.Path)
		}
	}
	if r.read("shop.copies/mine.txt") != "mine\n" || r.read("shop.copies/.gitignore") != "(none)" || r.read("shop.copies-2") != "a file\n" || r.read("elsewhere/.gitignore") != "(none)" {
		t.Error("something of somebody else changed")
	}
}

func TestMakeLeavesUncommittedWork(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/a.txt", "edited\n")
	r.write("shop/b.txt", "staged\n")
	r.git(r.dir, "add", "b.txt")
	r.write("shop/new.txt", "new\n")
	status := r.status(r.dir)
	c := r.newCopy("Fix login")
	if c.Uncommitted != 3 || r.status(r.dir) != status {
		t.Errorf("%d not committed; the folder has %q, had %q", c.Uncommitted, r.status(r.dir), status)
	}
	if r.read(c.Path+"/a.txt") != "a1\n" || r.read(c.Path+"/b.txt") != "b1\n" || r.read(c.Path+"/new.txt") != "(none)" {
		t.Error("the copy does not start from the last commit")
	}
}

// The copy gets values and instructions that git does not carry (copies.md §3 step 3).
func TestMakeBringsWhatGitDoesNotCarry(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/.gitignore", ".env\nnode_modules/\n*.db\nignored/\n*.tfstate\n.lunafold/\nCLAUDE.local.md\n")
	r.write("shop/api/main.go", "package main\n")
	r.write("outside/x", "x\n")
	for link, to := range map[string]string{"shop/out": "../outside", "shop/linked.pem": "../outside/x"} {
		if err := os.Symlink(to, r.path(link)); err != nil {
			t.Fatal(err)
		}
	}
	r.commit(r.dir, "two")
	r.write("shop/.env", "KEY=1\n")
	if err := os.Chmod(r.path("shop/.env"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.write("shop/api/.env", "KEY=2\n")
	r.write("shop/only/values/here/.env", "KEY=3\n")
	r.write("shop/untracked.key", "a key that nobody ignored\n")
	r.write("shop/big.pem", strings.Repeat("x", contract.CopyIncludeFileMaxBytes+1))
	r.write("shop/infra/prod.tfstate", "{}")
	r.write("shop/notes.db", "not a value\n")
	r.write("shop/ignored/.env", "KEY=4\n")
	r.write("shop/node_modules/x/.env", "KEY=5\n")
	r.write("shop/AGENTS.md", "rules\n")
	r.write("shop/CLAUDE.local.md", "mine\n")
	r.write("shop/.lunafold/check.sh", "exit 0\n")
	if err := os.Symlink("../outside/x", r.path("shop/private.pem")); err != nil {
		t.Fatal(err)
	}
	have := r.tree(r.dir)
	got := r.tree(r.newCopy("Without a list").Path)
	for _, name := range []string{".env", "api/.env", "only/values/here/.env", "untracked.key", "AGENTS.md", "CLAUDE.local.md", ".lunafold/check.sh"} {
		if got[name] != have[name] {
			t.Errorf("%s: %q, want %q", name, got[name], have[name])
		}
		delete(got, name)
	}
	if !strings.HasPrefix(have[".env"], "-rw-------") {
		t.Errorf("the mode of .env is %s", have[".env"])
	}
	if want := []string{".gitignore", "a.txt", "api/main.go", "b.txt", "linked.pem", "out"}; !slices.Equal(slices.Sorted(maps.Keys(got)), want) {
		t.Errorf("besides, the copy has %q", slices.Sorted(maps.Keys(got)))
	}

	r.write("shop/.worktreeinclude", "*.db\n.env\n!api/.env\nignored/\nuntracked.key\na.txt\n")
	got = r.tree(r.newCopy("With a list").Path)
	for _, name := range []string{".env", "only/values/here/.env", "notes.db", "ignored/.env", "node_modules/x/.env", "AGENTS.md", ".lunafold/check.sh"} {
		if got[name] != have[name] {
			t.Errorf("with .worktreeinclude, %s: %q, want %q", name, got[name], have[name])
		}
	}
	for _, name := range []string{"api/.env", "untracked.key"} {
		if got[name] != "" {
			t.Errorf("with .worktreeinclude, the copy has %s", name)
		}
	}
}

// Nothing is written over, and nothing goes through a link that the commit has: out of the copy, or to another place in it.
func TestIncludeStaysInTheCheckout(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	if err := os.MkdirAll(r.path("shop/secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.write("shop/secrets/dev.pem", "k\n")
	r.write("shop/.env", "project's\n")
	p, err := r.e.projectAt(ctx, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	r.write("checkout/.env", "its own\n")
	r.write("outside/x", "x\n")
	if err := os.Symlink("../outside", r.path("checkout/secrets")); err != nil {
		t.Fatal(err)
	}
	if err := r.e.include(ctx, p, r.path("checkout")); err != nil {
		t.Fatal(err)
	}
	if got := r.tree(r.path("outside")); len(got) != 1 || r.read("checkout/.env") != "its own\n" {
		t.Errorf("outside: %v; .env: %q", got, r.read("checkout/.env"))
	}
	if err := os.Remove(r.path("checkout/secrets")); err != nil {
		t.Fatal(err)
	}
	if err := r.e.include(ctx, p, r.path("checkout")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(r.path("checkout/secrets")); err != nil || fi.Mode().Perm() != 0o700 || r.read("checkout/secrets/dev.pem") != "k\n" {
		t.Errorf("a folder of values: %v %v", fi, err)
	}
}

// scripts commits a check.sh and a copy.sh to the project. The owner approved them.
func (r *rig) scripts(check, copyScript string) {
	r.t.Helper()
	r.write("shop/"+contract.CopyCheckScript, check)
	r.write("shop/"+contract.CopyCopyScript, copyScript)
	r.commit(r.dir, "scripts")
	if err := r.e.approve(ctx, project{dir: r.dir, common: r.path("shop/.git")}, scripts{check, copyScript}); err != nil {
		r.t.Fatal(err)
	}
}

// The copy says which folders a command has to make again, but not one that the project's copy script made.
func TestMakeSaysWhatIsMissing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	const makes = `[ "$1" = drop ] || { mkdir -p node_modules && echo "$LUNAFOLD_COPY $PORT" >made.db; }`
	r.write("shop/vendor/lib.go", "package lib\n")
	r.write("shop/web/app.ts", "let a = 1\n")
	r.write("shop/.lunafold/check.sh", "exit 0\n")
	r.write("shop/.lunafold/copy.sh", makes)
	r.commit(r.dir, "two")
	r.write("shop/node_modules/x/dist/i.js", "x\n")
	r.write("shop/web/node_modules/y/i.js", "y\n")
	r.write("shop/coverage/not-ignored.txt", "c\n")
	r.write("shop/vendor/new.go", "package lib\n")
	if c := r.newCopy("One"); !slices.Equal(c.Lacks, []string{"node_modules", "coverage"}) || r.read(c.Path+"/made.db") != "(none)" {
		t.Errorf("before the script is approved: %v, made %q", c.Lacks, r.read(c.Path+"/made.db"))
	}
	if err := os.RemoveAll(r.path("shop/web/node_modules")); err != nil {
		t.Fatal(err)
	}
	r.write("shop/.gitignore", ".env\nnode_modules/\ncoverage/\n*.db\n")
	r.scripts("exit 0\n", makes)
	if c := r.newCopy("Two"); !slices.Equal(c.Lacks, []string{"coverage"}) || r.read(c.Path+"/made.db") != "two 20010\n" {
		t.Errorf("with the script: %v, made %q", c.Lacks, r.read(c.Path+"/made.db"))
	}
	r.scripts("exit 0\n", "exit 7\n") // it fails: the copy stays all the same
	if c := r.newCopy("Three"); c.State != contract.CopyStateWorking || !slices.Contains(c.Lacks, "node_modules") {
		t.Errorf("with a script that fails: %s, lacks %v", c.State, c.Lacks)
	}
}

// The project's copy script is told the copy's name and its ports where the copy is made, where it goes and where it comes
// back, with a name that Docker Compose takes (copies.md §6).
func TestCopyScriptIsToldNamesAndPorts(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	const check = "exit 0\n"
	tells := `echo "$1 in $(pwd -P): $LUNAFOLD_COPY $LUNAFOLD_PORT_BASE $PORT $COMPOSE_PROJECT_NAME $GIT_CEILING_DIRECTORIES" >>"` + r.path("told") + "\"\n"
	r.scripts(check, tells)
	r.git(r.root, "clone", "-q", "shop", "My Shop.v2") // another repository: the owner approves its scripts as well
	p, err := r.e.projectAt(ctx, r.path("My Shop.v2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.e.approve(ctx, p, scripts{check, tells}); err != nil {
		t.Fatal(err)
	}
	other := r.newCopy("Other")
	c, err := r.e.Make(ctx, p.dir, "Fix Login!")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.Restore(ctx, c.CopyID); err != nil {
		t.Fatal(err)
	}
	mine := " in " + c.Path + ": fix-login 20010 20010 myshopv2-fix-login " + filepath.Dir(c.Path) + "\n"
	want := "make in " + other.Path + ": other 20000 20000 shop-other " + filepath.Dir(other.Path) + "\nmake" + mine + "drop" + mine + "make" + mine
	if got := r.read("told"); got != want {
		t.Errorf("the script was told\n%s\nwant\n%s", got, want)
	}
}

// nothingMade fails the test when anything of a copy is left in the project or in Lunafold's state.
func (r *rig) nothingMade() {
	r.t.Helper()
	if branches := r.git(r.dir, "for-each-ref", "--format=%(refname)"); branches != "" && branches != "refs/heads/main" {
		r.t.Errorf("branches left: %q", branches)
	}
	for _, left := range []string{"shop.copies", "shop/.git/worktrees"} {
		if exists(r.path(left)) {
			r.t.Errorf("%s is left", left)
		}
	}
	files, err := filepath.Glob(r.path("state/copies/cpy_*"))
	if err != nil || len(files) > 0 {
		r.t.Errorf("records left: %v %v", files, err)
	}
}

func TestMakeRefuses(t *testing.T) {
	const disk = 20 << 30 // all of it
	free := diskFree
	t.Cleanup(func() { diskFree = free })
	for _, c := range []struct {
		name  string
		want  contract.CopyRefusal
		paths []string
		set   func(r *rig)
	}{
		{"no git", contract.CopyRefusalNoGit, nil, func(r *rig) { r.t.Setenv("PATH", r.t.TempDir()) }},
		{"a git that is only a stand-in", contract.CopyRefusalNoGit, nil, func(r *rig) { r.standIn("git", "echo 'No developer tools were found' >&2; exit 1") }},
		{"an old git", contract.CopyRefusalGitTooOld, nil, func(r *rig) {
			r.standIn("git", `case "$*" in *version) echo git version 2.34.1;; *) exec "$REAL" "$@";; esac`)
		}},
		{"no repository", contract.CopyRefusalNoRepository, nil, func(r *rig) {
			if err := os.RemoveAll(r.path("shop/.git")); err != nil {
				r.t.Fatal(err)
			}
		}},
		{"no commit", contract.CopyRefusalNoCommit, nil, func(r *rig) { r.git(r.dir, "update-ref", "-d", "refs/heads/main") }},
		{"on no branch", contract.CopyRefusalNoBranch, nil, func(r *rig) { r.git(r.dir, "checkout", "-q", "--detach") }},
		{"a submodule", contract.CopyRefusalSubmodules, []string{"libs/one"}, func(r *rig) {
			r.git(r.root, "clone", "-q", "shop", "one")
			r.git(r.dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", r.path("one"), "libs/one")
			r.commit(r.dir, "two")
		}},
		{"no place beside it", contract.CopyRefusalNoPlace, nil, func(r *rig) {
			if os.Getuid() == 0 {
				r.t.Skip("root writes everywhere")
			}
			if err := os.Chmod(r.root, 0o500); err != nil {
				r.t.Fatal(err)
			}
			r.t.Cleanup(func() { _ = os.Chmod(r.root, 0o700) })
		}},
		{"a full disk", contract.CopyRefusalDiskFull, nil, func(r *rig) {
			diskFree = func(string) (int64, int64, error) { return contract.DiskReserve(disk) + 3*4096 - 1, disk, nil } // three small files
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			c.set(r)
			_, err := r.e.Make(ctx, r.dir, "Fix login")
			r.refused(err, c.want)
			var e *contract.Error
			if errors.As(err, &e) {
				if paths, _ := e.Details["paths"].([]string); !slices.Equal(paths, c.paths) {
					t.Errorf("paths %v", paths)
				}
			}
			diskFree = free
			if c.want == contract.CopyRefusalNoGit || c.want == contract.CopyRefusalNoRepository {
				if exists(r.path("shop.copies")) {
					t.Error("a folder is left")
				}
				return
			}
			r.nothingMade()
		})
	}
	r := newRig(t)
	diskFree = func(string) (int64, int64, error) { return contract.DiskReserve(disk) + 3*4096, disk, nil }
	r.newCopy("Just enough")
	diskFree = free
	if _, err := r.e.Make(ctx, r.dir, " \n"); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Errorf("no title: %v", err)
	}
}

// Git fails half way: its own words, and nothing left.
func TestMakeThatFails(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/.gitattributes", "b.txt filter=broken\n")
	r.commit(r.dir, "two")
	r.git(r.dir, "config", "filter.broken.clean", "cat")
	r.git(r.dir, "config", "filter.broken.smudge", "false")
	r.git(r.dir, "config", "filter.broken.required", "true")
	_, err := r.e.Make(ctx, r.dir, "Fix login")
	if err == nil || !strings.Contains(err.Error(), "external filter 'false' failed") {
		t.Errorf("%v", err)
	}
	r.nothingMade()
	r.git(r.dir, "config", "filter.broken.smudge", "cat")
	if c := r.newCopy("Fix login"); c.Name != "fix-login" {
		t.Errorf("the same title again: %s", c.Name)
	}
}

// What a copy script writes down that is told to make or to drop the first copy "Fix login".
const toldMake, toldDrop = "make fix-login 20000\n", "drop fix-login 20000\n"

// slowScript gives the project a copy script that writes down what it is told. The word in the file "slow" takes it long.
func (r *rig) slowScript() {
	r.t.Helper()
	r.scripts("exit 0\n", `echo "$1 $LUNAFOLD_COPY $PORT" >>"`+r.path("told")+`"; [ "$(cat "`+r.path("slow")+`")" != "$1" ] || sleep 30`)
}

// told waits until the script was told want in all.
func (r *rig) told(want string) {
	r.t.Helper()
	for deadline := time.Now().Add(time.Minute); r.read("told") != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("the script was told %q, want %q", r.read("told"), want)
		}
	}
}

// stopped makes a call that its caller gives up while the script does what slow says; it was told want in all by then.
func (r *rig) stopped(slow, want string, call func(context.Context) error) {
	r.t.Helper()
	r.write("slow", slow)
	soon, stop := context.WithCancel(ctx)
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- call(soon) }()
	r.told(want)
	stop()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		r.t.Errorf("%v", err)
	}
	r.write("slow", "")
}

// The caller gives up: nothing is left either, and the copy script takes back what it began.
func TestMakeThatIsStopped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.slowScript()
	r.stopped("make", toldMake, func(ctx context.Context) error {
		_, err := r.e.Make(ctx, r.dir, "Fix login")
		return err
	})
	r.told(toldMake + toldDrop)
	r.nothingMade()
}

// Lunafold is killed while the copy script runs in a copy that is made or brought back: the next call has the script take
// back what it began.
func TestCutInTheCopyScript(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.slowScript()
	cut := func(do, on, told string) {
		t.Helper()
		r.write("slow", "make")
		cmd := r.other(do, on)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		r.told(told)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		r.write("slow", "")
	}
	cut("make", r.dir, toldMake)
	if got := r.list(r.dir); len(got) > 0 {
		t.Errorf("a making: %v", states(got))
	}
	r.told(toldMake + toldDrop)
	r.nothingMade()

	c := r.newCopy("Fix login")
	if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
		t.Fatal(err)
	}
	before := toldMake + toldDrop + toldMake + toldDrop
	cut("restore", c.CopyID, before+toldMake)
	if got := states(r.list(r.dir)); !slices.Equal(got, []string{"fix-login saved"}) || exists(c.Path) {
		t.Errorf("a restore: %v", got)
	}
	r.told(before + toldMake + toldDrop)
}

// The project's hooks are for its people: none of them runs, wherever git's configuration names them.
func TestNoHookRuns(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	log := r.path("hooks.log")
	hook := "#!/bin/sh\necho \"$0 $*\" >>\"" + log + "\"\n"
	names := []string{"post-checkout", "reference-transaction", "post-index-change", "pre-commit", "commit-msg", "post-commit", "post-merge"}
	for _, dir := range []string{"shop/.git/hooks/", "shop/.husky/"} {
		for _, name := range names {
			r.write(dir+name, hook)
			if err := os.Chmod(r.path(dir+name), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, set := range [][]string{nil, {"core.hooksPath", ".husky"}, {"hook.mine.command", r.path("shop/.husky/post-checkout")}} {
		if set != nil {
			r.git(r.dir, "config", set[0], set[1])
		}
		if len(set) > 0 && set[0] == "hook.mine.command" { // git 2.54 reads hooks from its configuration too
			for _, name := range names {
				r.git(r.dir, "config", "--add", "hook.mine.event", name)
			}
		}
		_ = os.Remove(log)
		c := r.newCopy("Fix login")
		r.write(c.Path+"/a.txt", "a2\n")
		if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
			t.Fatal(err)
		}
		if _, err := r.e.Restore(ctx, c.CopyID); err != nil {
			t.Fatal(err)
		}
		if got := r.read(log); got != "(none)" {
			t.Errorf("with %v these ran: %s", set, got)
		}
	}
}

// Inside a copy, a new one is made of its project, and the project's are listed.
func TestMakeAndListInsideACopy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/src/deep/x.go", "package deep\n")
	r.commit(r.dir, "two")
	one := r.newCopy("One")
	two, err := r.e.Make(ctx, one.Path+"/src/deep", "Two")
	if err != nil || two.Project != r.dir || filepath.Dir(two.Path) != filepath.Dir(one.Path) || two.Target != "main" {
		t.Errorf("%+v %v", two, err)
	}
	if got := states(r.list(one.Path + "/src")); !slices.Equal(got, []string{"one working", "two working"}) {
		t.Errorf("%v", got)
	}
}

// These projects get copies like any other (copies.md §4).
func TestMakeOfUnusualProjects(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/p1/f", "1\n")
	r.write("shop/p2/f", "2\n")
	r.commit(r.dir, "two")
	t.Run("a worktree of the owner's", func(t *testing.T) {
		r.git(r.dir, "worktree", "add", "-q", "-b", "side", "../side")
		c, err := r.e.Make(ctx, r.path("side"), "Fix login")
		if err != nil || c.Project != r.path("side") || c.Target != "side" || filepath.Dir(c.Path) != r.path("side.copies") {
			t.Errorf("%+v %v", c, err)
		}
		if got := states(r.list(r.path("side"))); !slices.Equal(got, []string{"fix-login working"}) || len(r.list(r.dir)) != 0 {
			t.Errorf("in it %v, in the other folder %v", got, states(r.list(r.dir)))
		}
	})
	t.Run("a worktree of a bare repository", func(t *testing.T) {
		r.git(r.root, "clone", "-q", "--bare", "shop", "bare/.git")
		r.git(r.path("bare"), "worktree", "add", "-q", "main")
		c, err := r.e.Make(ctx, r.path("bare/main"), "Fix login")
		if err != nil || r.status(c.Path) != "" || r.read(c.Path+"/p1/f") != "1\n" {
			t.Errorf("%+v %v", c, err)
		}
	})
	t.Run("a shallow clone", func(t *testing.T) {
		r.git(r.root, "clone", "-q", "--depth=1", "file://"+r.dir, "shallow")
		if c, err := r.e.Make(ctx, r.path("shallow"), "Fix login"); err != nil || r.read(c.Path+"/p1/f") != "1\n" {
			t.Errorf("%+v %v", c, err)
		}
	})
	t.Run("a sparse checkout", func(t *testing.T) {
		r.git(r.root, "clone", "-q", "shop", "sparse")
		r.git(r.path("sparse"), "sparse-checkout", "set", "p1")
		c, err := r.e.Make(ctx, r.path("sparse"), "Fix login")
		if err != nil || r.read(c.Path+"/p1/f") != "1\n" || r.read(c.Path+"/p2/f") != "(none)" || r.status(c.Path) != "" {
			t.Errorf("%+v %v", c, err)
		}
	})
	t.Run("a folder with odd letters", func(t *testing.T) {
		r.git(r.root, "clone", "-q", "shop", "Büro [neu] *")
		c, err := r.e.Make(ctx, r.path("Büro [neu] *"), "Fix login")
		if err != nil || c.Path != filepath.Join(r.root, "Büro [neu] *.copies", filepath.Base(c.Path)) {
			t.Errorf("%+v %v", c, err)
		}
		if got := states(r.list(r.path("Büro [neu] *"))); !slices.Equal(got, []string{c.Name + " working"}) {
			t.Errorf("%v", got)
		}
	})
	t.Run("settings for relative links", func(t *testing.T) {
		r.git(r.dir, "config", "worktree.useRelativePaths", "true")
		config := r.read("shop/.git/config")
		c := r.newCopy("Relative")
		if text := r.read(c.Path + "/.git"); r.read("shop/.git/config") != config || !strings.HasPrefix(text, "gitdir: /") {
			t.Errorf("the settings of the repository changed, or the link is %q", text)
		}
	})
}

// No two copies and no running check share ports, and those of a copy that went are free again.
func TestPorts(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a, b := r.newCopy("A"), r.newCopy("B")
	if a.PortBase != 20000 || b.PortBase != 20010 {
		t.Errorf("%d %d", a.PortBase, b.PortBase)
	}
	rec, err := r.e.load(b.CopyID)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.e.takePorts(ctx, func(port int64) error {
		rec.CheckPort = port
		return r.e.store(rec)
	}); err != nil || rec.CheckPort != 20020 {
		t.Fatalf("a check: %d %v", rec.CheckPort, err)
	}
	if _, err := r.e.Remove(ctx, a.CopyID, false); err != nil {
		t.Fatal(err)
	}
	if c := r.newCopy("C"); c.PortBase != 20000 {
		t.Errorf("the lowest free block: %d", c.PortBase)
	}
	if a, err = r.e.Restore(ctx, a.CopyID); err != nil || a.PortBase != 20030 {
		t.Errorf("brought back: %d %v", a.PortBase, err)
	}
}

// Sessions can start and end at the same time, each in a process of its own.
func TestMakeAtOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	const n = 6
	together := func(call func(e *Engine, i int) error) {
		t.Helper()
		var all sync.WaitGroup
		errs := make([]error, n)
		for i := range n {
			e, err := newEngine(contract.CopiesDeps{StateDir: r.path("state"), HasKey: func(string) bool { return false }})
			if err != nil {
				t.Fatal(err)
			}
			all.Go(func() { errs[i] = call(e, i) })
		}
		all.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	made := make([]contract.LocalCopy, n)
	together(func(e *Engine, i int) (err error) {
		made[i], err = e.Make(ctx, r.dir, "Fix login")
		return err
	})
	names, ports := map[string]bool{}, map[int64]bool{}
	for _, c := range made {
		names[c.Name], ports[c.PortBase] = true, true
	}
	if len(names) != n || len(ports) != n || len(r.list(r.dir)) != n {
		t.Errorf("names %v, ports %v", names, ports)
	}
	together(func(e *Engine, i int) error { // all of these go, and so does git's folder for worktrees each time none is left
		_, err := e.Remove(ctx, made[i].CopyID, false)
		if err == nil && i%2 == 0 {
			_, err = e.Make(ctx, r.dir, "Dark mode")
		}
		return err
	})
	count := map[contract.CopyState]int{}
	for _, c := range r.list(r.dir) {
		count[c.State]++
	}
	if count[contract.CopyStateSaved] != n || count[contract.CopyStateWorking] != n/2 {
		t.Errorf("%v", count)
	}
}

// A making that was cut, at each step: the next call takes away what is left, and the same title works again.
func TestMakeCut(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/.env", "KEY=1\n")
	check := func(what string) {
		t.Helper()
		t.Log(what)
		r.free()
		if got := r.list(r.dir); len(got) > 0 {
			t.Fatalf("%s: %v", what, states(got))
		}
		r.nothingMade()
	}
	commands := r.cutEach("make", r.dir, check)
	if commands < 12 {
		t.Errorf("only %d git commands", commands)
	}
	c := r.list(r.dir)[0] // the last call was not cut
	if c.Name != "fix-login" || c.State != contract.CopyStateWorking || r.status(c.Path) != "" || r.read(c.Path+"/.env") != "KEY=1\n" {
		t.Errorf("%+v", c)
	}
	if err := r.e.unmake(ctx, project{dir: r.dir, common: r.path("shop/.git")}, &record{Copy: c}); err != nil {
		t.Fatal(err)
	}
	for i := range 200 { // so that git is not done at once
		r.write(fmt.Sprintf("shop/many/%d.txt", i), strings.Repeat("x\n", 2000))
	}
	r.commit(r.dir, "many")
	for _, step := range []string{"worktree add", "read-tree"} {
		for _, after := range []time.Duration{3, 10, 30} {
			if r.killed("make", r.dir, "* "+step+" *", after*time.Millisecond) {
				check(fmt.Sprintf("git %s killed %d ms into its work", step, after))
			}
		}
	}
}

// ---------------------------------------------------------------------------------------------
// List
// ---------------------------------------------------------------------------------------------

func TestList(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.git(r.root, "clone", "-q", "shop", "other")
	one, two := r.newCopy("One"), r.newCopy("Two")
	if _, err := r.e.Make(ctx, r.path("other"), "Three"); err != nil {
		t.Fatal(err)
	}
	r.write(one.Path+"/w1.txt", "1\n")
	r.commit(one.Path, "w1")
	r.write(one.Path+"/w2.txt", "2\n")
	r.write(one.Path+"/a.txt", "a2\n")
	r.write(one.Path+"/.env.local", "a value that is not committed\n")
	r.write("shop/later.txt", "l\n")
	r.commit(r.dir, "later")

	copies := r.list(r.dir)
	if len(copies) != 2 || copies[0].CopyID != two.CopyID || copies[1].CopyID != one.CopyID { // newest first
		t.Fatalf("%v", states(copies))
	}
	if *copies[1].Work != (contract.CopyWork{Commits: 1, Files: 2}) || *copies[0].Work != (contract.CopyWork{}) {
		t.Errorf("work %+v and %+v", *copies[1].Work, *copies[0].Work)
	}
	if got := states(r.list("")); !slices.Equal(got, []string{"one working", "two working", "three working"}) {
		t.Errorf("of every project: %v", got)
	}
	if got := states(r.list(r.path("other"))); !slices.Equal(got, []string{"three working"}) {
		t.Errorf("of the other: %v", got)
	}
	if _, err := r.e.List(ctx, r.root); contract.CopyRefusalOf(err) != contract.CopyRefusalNoRepository {
		t.Errorf("outside: %v", err)
	}

	// While a command works on a copy it is shown as it stands.
	_, _, done, err := r.e.open(ctx, two.CopyID)
	if err != nil {
		t.Fatal(err)
	}
	if got := states(r.list(r.dir)); !slices.Equal(got, []string{"one working", "two working"}) {
		t.Errorf("busy: %v", got)
	}
	done()
}

// New work after a merge makes a copy working again. A value file that no commit takes is no work.
func TestListAfterAMerge(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	rec, err := r.e.load(c.CopyID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Copy.State = contract.CopyStateMerged
	if err := r.e.store(rec); err != nil {
		t.Fatal(err)
	}
	r.write(c.Path+"/.env.local", "a value\n")
	if got := states(r.list(r.dir)); !slices.Equal(got, []string{"fix-login merged"}) {
		t.Errorf("%v", got)
	}
	r.write(c.Path+"/new.txt", "n\n")
	for range 2 {
		if got := r.list(r.dir); got[0].State != contract.CopyStateWorking || got[0].Work.Files != 1 {
			t.Errorf("%+v", got[0])
		}
	}
}

// ---------------------------------------------------------------------------------------------
// Another place
// ---------------------------------------------------------------------------------------------

func (r *rig) mv(from, to string) {
	r.t.Helper()
	if err := os.Rename(r.path(from), r.path(to)); err != nil {
		r.t.Fatal(err)
	}
}

// works fails the test when git does not work in the only live copy of the project at dir, or the two do not share it.
func (r *rig) works(dir, copiesFolder string) {
	r.t.Helper()
	for _, c := range r.list(dir) {
		if c.State != contract.CopyStateWorking {
			continue
		}
		if c.Project != dir || filepath.Dir(c.Path) != copiesFolder {
			r.t.Errorf("%s of %s", c.Path, c.Project)
		}
		r.write(c.Path+"/moved.txt", dir+"\n")
		if at := r.commit(c.Path, "after the move"); at != r.git(dir, "rev-parse", c.Branch) {
			r.t.Errorf("the project does not see the copy's commit %s", at)
		}
		if c, err := r.engine().Make(ctx, dir, "Another"); err != nil || c.Project != dir {
			r.t.Errorf("a new one: %+v %v", c, err)
		}
		return
	}
	r.t.Errorf("no copy of %s works: %v", dir, states(r.list(dir)))
}

func TestRenamedProject(t *testing.T) {
	t.Parallel()
	const clone = "another clone in its place"
	type place struct{ project, copies string }
	for name, c := range map[string]struct {
		move func(r *rig)
		at   place
	}{
		"renamed":       {func(r *rig) { r.mv("shop", "store") }, place{"store", "shop.copies"}},
		"in upper case": {func(r *rig) { r.mv("shop", "SHOP") }, place{"SHOP", "shop.copies"}}, // on a Mac both names lead there
		"renamed with its copies": {func(r *rig) {
			r.mv("shop", "store")
			r.mv("shop.copies", "store.copies")
		}, place{"store", "store.copies"}},
		"the folder above moved": {func(r *rig) {
			r.write("dev/x", "")
			r.mv("shop", "dev/shop")
			r.mv("shop.copies", "dev/shop.copies")
		}, place{"dev/shop", "dev/shop.copies"}},
		"renamed, beside worktrees that are closed": {func(r *rig) {
			for i := range 5 { // git takes them in the order of the disk
				dir := r.path(fmt.Sprintf("closed-%d", i))
				r.git(r.dir, "worktree", "add", "-q", "--detach", dir)
				if err := os.Chmod(dir, 0); err != nil {
					r.t.Fatal(err)
				}
				r.t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			}
			r.mv("shop", "store")
		}, place{"store", "shop.copies"}},
		clone: {func(r *rig) {
			r.mv("shop", "old")
			r.git(r.root, "clone", "-q", "old", "shop")
		}, place{"old", "shop.copies"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.newCopy("Fix login")
			saved := r.newCopy("Dark mode")
			r.write(saved.Path+"/dark.txt", "d\n")
			r.write(saved.Path+"/dark.db", "ignored\n")
			if _, err := r.e.Remove(ctx, saved.CopyID, false); err != nil {
				t.Fatal(err)
			}
			c.move(r)
			r.works(r.path(c.at.project), r.path(c.at.copies))
			back, err := r.engine().Restore(ctx, saved.CopyID)
			if err != nil || back.Project != r.path(c.at.project) || r.read(back.Path+"/dark.txt") != "d\n" || r.read(back.Path+"/dark.db") != "ignored\n" {
				t.Errorf("the saved one: %+v %v", back, err)
			}
			if name == clone && len(r.list(r.dir)) != 0 {
				t.Errorf("the new clone has %v", states(r.list(r.dir)))
			}
		})
	}
}

// A project that was renamed is found also by a call that is not made in it: with the copy's id, or in the copy.
func TestRenamedProjectIsFoundFromAnywhere(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	r.mv("shop", "store")
	if _, err := r.engine().List(ctx, c.Path); contract.CopyRefusalOf(err) != contract.CopyRefusalNoRepository {
		t.Fatalf("git finds the project again by itself: %v", err)
	}
	if err := r.engine().Sweep(ctx); err != nil { // the command calls it first
		t.Fatal(err)
	}
	r.works(r.path("store"), r.path("shop.copies"))
	if got := r.list(c.Path); len(got) != 2 || got[1].Project != r.path("store") {
		t.Errorf("in the copy: %v", states(got))
	}

	// Two folders name the copy now, and one is a duplicate.
	r.mv("store", "one")
	if out, err := exec.Command("cp", "-Rp", r.path("one"), r.path("another")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if err := r.engine().Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.list(""); got[1].Project != r.path("one") {
		t.Errorf("it was given to %s", got[1].Project)
	}
	// The project went to another place, and the duplicate is still here: nobody takes it for the project.
	r.write("work/x", "")
	r.mv("one", "work/shop")
	_, err := r.engine().Restore(ctx, c.CopyID)
	r.refused(err, contract.CopyRefusalNoRepository)
	if got := r.list(""); got[1].Project != r.path("one") {
		t.Errorf("it was given to %s", got[1].Project)
	}
	if got := r.list(r.path("work/shop")); len(got) != 2 || got[1].Project != r.path("work/shop") {
		t.Errorf("called in the right one: %v", states(got))
	}
}

// A project that was duplicated with its .git has the same names in it. The copies stay with the original.
func TestDuplicatedProject(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	if out, err := exec.Command("cp", "-Rp", r.dir, r.path("shop2")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if got := r.list(r.path("shop2")); len(got) != 0 {
		t.Errorf("the duplicate has %v", states(got))
	}
	if n, err := r.e.Make(ctx, r.path("shop2"), "Fix login"); err != nil || n.Name != "fix-login-2" {
		t.Errorf("a copy of the duplicate: %s %v", n.Name, err)
	}
	if got := r.list(r.dir); len(got) != 1 || got[0].Path != c.Path {
		t.Errorf("the original has %v", got)
	}
	r.works(r.dir, r.path("shop.copies"))
}

// Somebody moves the copy's folder: by hand it is found by a call in it, with git from anywhere.
func TestMovedCopy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.newCopy("Fix login")
	r.mv(c.Path, "elsewhere")
	if got := states(r.list(r.dir)); !slices.Equal(got, []string{"fix-login kept"}) {
		t.Errorf("without a call in it: %v", got)
	}
	if got := r.status(r.path("elsewhere")); got != "" {
		t.Errorf("git in it: %q", got)
	}
	if got := r.list(r.path("elsewhere")); len(got) != 1 || got[0].Path != r.path("elsewhere") || got[0].State != contract.CopyStateWorking || got[0].SavedUntil != nil {
		t.Fatalf("%+v", got)
	}
	r.git(r.dir, "worktree", "move", "-f", "-f", r.path("elsewhere"), r.path("again"))
	if got := r.list(r.dir); len(got) != 1 || got[0].Path != r.path("again") || got[0].State != contract.CopyStateWorking {
		t.Errorf("%+v", got)
	}
	if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil || exists(r.path("again")) {
		t.Errorf("removed: %v", err)
	}
	if back, err := r.e.Restore(ctx, c.CopyID); err != nil || back.Path != r.path("again") {
		t.Errorf("%+v %v", back, err)
	}
}
