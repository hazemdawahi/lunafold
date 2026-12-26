//go:build darwin || linux

package cowcopy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/diskimage"
	"github.com/hazemdawahi/lunafold/app/internal/gitwork"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, p, text string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(p), 0o755))
	must(t, os.WriteFile(p, []byte(text), 0o644))
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

// onlyThisGit keeps the owner's settings of git out.
func onlyThisGit(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "Test")
		t.Setenv("GIT_"+who+"_EMAIL", "test@localhost")
	}
}

// project makes a repository below dir with these files committed, and a worktree of it. It is one of bun, which leaves no
// sign that an install has ended, unless a lock file of npm is among the files.
func project(t *testing.T, dir string, files map[string]string) (from, to string) {
	t.Helper()
	onlyThisGit(t)
	from, to = filepath.Join(dir, "shop"), filepath.Join(dir, "copies", "one")
	write(t, filepath.Join(from, ".gitignore"), "node_modules\nvendor/\nPods/\n.venv/\nout/\n")
	if files["package-lock.json"] == "" {
		write(t, filepath.Join(from, "bun.lock"), `{"lockfileVersion":1}`)
	}
	for p, text := range files {
		write(t, filepath.Join(from, p), text)
	}
	git(t, from, "init", "-q")
	git(t, from, "add", "-A", "-f")
	git(t, from, "commit", "-q", "-m", "first")
	git(t, from, "worktree", "add", "-q", "--detach", to)
	return from, to
}

// folder is a temporary one on a disk that can share blocks.
func folder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() { sweep(dir) }) // also what nobody may write in
	if !shares(t, dir) {
		if runtime.GOOS == "darwin" {
			t.Fatal("this Mac's disk does not clone")
		}
		t.Skip("this disk cannot share blocks: set TMPDIR to a folder on btrfs or XFS")
	}
	return dir
}

func shares(t *testing.T, dir string) bool {
	t.Helper()
	at, err := openDir(unix.AT_FDCWD, dir)
	must(t, err)
	defer unix.Close(at)
	write(t, filepath.Join(dir, "a"), "a")
	_, err = cloneFile(at, "a", at, "b")
	os.Remove(filepath.Join(dir, "a"))
	os.Remove(filepath.Join(dir, "b"))
	if err != nil && reason(err) != CannotShare {
		t.Fatal(err)
	}
	return err == nil
}

// everything is what a folder holds, with modes and times. With changes it has the time of the last change as well, which
// nobody can set back.
func everything(t *testing.T, dir string, changes bool) map[string]string {
	t.Helper()
	at, err := openDir(unix.AT_FDCWD, dir)
	must(t, err)
	defer unix.Close(at)
	all := map[string]string{}
	must(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		is, err := stateOf(at, rel)
		if err != nil {
			return err
		}
		text := fmt.Sprint(d.Type(), is.mode, is.mtime)
		if changes {
			text += fmt.Sprint(is.inode, is.ctime)
		}
		switch {
		case d.Type().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			text += fmt.Sprintf(" %x", sha256.Sum256(data))
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			text += " " + target
		}
		all[rel] = text
		return nil
	}))
	return all
}

func same(t *testing.T, got, want map[string]string) {
	t.Helper()
	bad := 0
	for p := range want {
		if got[p] != want[p] {
			if bad++; bad < 5 {
				t.Errorf("%q: got %q, want %q", p, got[p], want[p])
			}
		}
	}
	if len(got) != len(want) || bad > 0 {
		t.Fatalf("%d things, %d wanted, %d differ", len(got), len(want), bad)
	}
}

func folders(t *testing.T, from, to string, o Options) []Result {
	t.Helper()
	if o.Max == 0 {
		o.Max = 5 * time.Minute // the disk of a busy computer can need 10 ms for each file
	}
	all, err := Folders(t.Context(), from, to, o)
	must(t, err)
	return all
}

// said is one line for each result: the place, and why it was left out or how many files it has.
func said(all []Result) string {
	var lines []string
	for _, r := range all {
		if r.Skipped != "" && (r.Files != 0 || r.Bytes != 0) {
			lines = append(lines, "files in what was left out:")
		}
		if r.Skipped == "" {
			r.Skipped = strconv.FormatInt(r.Files, 10)
		}
		lines = append(lines, r.Path+" "+r.Skipped)
	}
	return strings.Join(lines, ", ")
}

func want(t *testing.T, all []Result, line string) {
	t.Helper()
	if got := said(all); got != line {
		t.Fatalf("got  %s\nwant %s", got, line)
	}
}

// clean: git sees nothing in the copy, and nothing of the work is left.
func clean(t *testing.T, to string) {
	t.Helper()
	if out := git(t, to, "status", "--porcelain"); out != "" {
		t.Fatalf("git sees %q", out)
	}
	if _, err := os.Lstat(filepath.Join(to, workName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the folder to work in is still there: %v", err)
	}
}

// packages fills a folder with small files, ten in each folder.
func packages(t testing.TB, dir string, files, size int) {
	t.Helper()
	data := make([]byte, size)
	random := rand.NewChaCha8([32]byte{1})
	for i := range files {
		p := filepath.Join(dir, fmt.Sprintf("p%d", i/1000), fmt.Sprintf("lib%d", i/10%100), fmt.Sprintf("f%d.js", i%10))
		if i%10 == 0 {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		random.Read(data)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestACloneIsTheSameAndItsOwn(t *testing.T) {
	from, to := project(t, folder(t), map[string]string{"package-lock.json": "{}"})
	mine := filepath.Join(from, "node_modules")
	packages(t, mine, 5000, 300)
	large := make([]byte, 40<<20)
	rand.NewChaCha8([32]byte{2}).Read(large)
	must(t, os.WriteFile(filepath.Join(mine, "large.node"), large, 0o755))
	write(t, filepath.Join(mine, "empty"), "")
	write(t, filepath.Join(mine, "names", "a b\n\"ü\".js"), "x")
	must(t, os.Chmod(filepath.Join(mine, "p0", "lib0", "f0.js"), 0o444))
	must(t, os.Chmod(filepath.Join(mine, "p0", "lib0", "f1.js"), 0o711))
	must(t, os.Link(filepath.Join(mine, "empty"), filepath.Join(mine, "hard")))
	must(t, os.Mkdir(filepath.Join(mine, ".bin"), 0o755))
	must(t, os.Symlink("../p0/lib0/f1.js", filepath.Join(mine, ".bin", "tool")))
	must(t, os.Symlink("nowhere", filepath.Join(mine, "dangling")))
	must(t, os.Mkdir(filepath.Join(mine, "no files"), 0o750))
	write(t, filepath.Join(mine, ".package-lock.json"), "{}")
	old := time.Unix(1_000_000_000, 123_456_789)
	must(t, os.Chtimes(filepath.Join(mine, "p1"), old, old))
	must(t, os.Chtimes(filepath.Join(mine, "large.node"), old, old))
	must(t, os.Chmod(filepath.Join(mine, "p2", "lib3"), 0o555))
	must(t, os.Chmod(mine, 0o555))
	before := everything(t, from, true)

	all := folders(t, from, to, Options{})
	want(t, all, "node_modules 5005")
	if n := int64(5000*300 + len(large) + 3); all[0].Bytes != n {
		t.Errorf("%d bytes, want %d", all[0].Bytes, n)
	}
	same(t, everything(t, from, true), before)
	theirs := filepath.Join(to, "node_modules")
	same(t, everything(t, theirs, false), everything(t, mine, false))
	clean(t, to)

	// A write on one side stays there: in the middle of the large file, and in one of two names that were one file.
	poke := func(p string) {
		f, err := os.OpenFile(p, os.O_WRONLY, 0)
		must(t, err)
		_, err = f.WriteAt([]byte("changed"), 10<<20)
		must(t, errors.Join(err, f.Close()))
	}
	poke(filepath.Join(theirs, "large.node"))
	if got, err := os.ReadFile(filepath.Join(mine, "large.node")); err != nil || !bytes.Equal(got, large) {
		t.Fatal("a write in the copy changed the project", err)
	}
	changed, err := os.ReadFile(filepath.Join(theirs, "large.node"))
	must(t, err)
	must(t, os.WriteFile(filepath.Join(mine, "large.node"), []byte("new"), 0o755))
	must(t, os.WriteFile(filepath.Join(mine, "empty"), []byte("full"), 0o644))
	if got, err := os.ReadFile(filepath.Join(theirs, "large.node")); err != nil || !bytes.Equal(got, changed) {
		t.Fatal("a write in the project changed the copy", err)
	}
	for _, p := range []string{"empty", "hard"} {
		if st, err := os.Stat(filepath.Join(theirs, p)); err != nil || st.Size() != 0 {
			t.Fatal("a write in the project changed the copy", p, err)
		}
	}
}

func TestSocketsAndPipesStayOut(t *testing.T) {
	dir := folder(t)
	from, to := project(t, dir, nil)
	mine := filepath.Join(from, "node_modules")
	write(t, filepath.Join(mine, "a.js"), "a")
	must(t, unix.Mkfifo(filepath.Join(mine, "pipe"), 0o600))
	t.Chdir(mine) // the full path is too long for a socket
	l, err := net.Listen("unix", "socket")
	must(t, err)
	defer l.Close()
	want(t, folders(t, from, to, Options{}), "node_modules 1")
	in, err := os.ReadDir(filepath.Join(to, "node_modules"))
	must(t, err)
	if len(in) != 1 || in[0].Name() != "a.js" {
		t.Fatal(in)
	}
}

func TestLinksOfAMonorepoLeadIntoTheCopy(t *testing.T) {
	from, to := project(t, folder(t), map[string]string{
		"packages/x/index.js": "x", "packages/y/index.js": "y", "packages/y/package.json": "{}",
	})
	write(t, filepath.Join(from, "node_modules", "left", "index.js"), "left")
	must(t, os.Mkdir(filepath.Join(from, "node_modules", "@shop"), 0o755))
	must(t, os.Symlink("../../packages/x", filepath.Join(from, "node_modules", "@shop", "x")))
	write(t, filepath.Join(from, "packages", "y", "node_modules", "right", "index.js"), "right")
	must(t, os.Symlink("../../x", filepath.Join(from, "packages", "y", "node_modules", "x")))
	want(t, folders(t, from, to, Options{}), "node_modules 1, packages/y/node_modules 1")
	clean(t, to)
	write(t, filepath.Join(to, "packages", "x", "index.js"), "changed in the copy")
	for _, p := range []string{"node_modules/@shop/x", "packages/y/node_modules/x"} {
		if got, err := os.ReadFile(filepath.Join(to, p, "index.js")); err != nil || string(got) != "changed in the copy" {
			t.Errorf("%s leads to %q, %v", p, got, err)
		}
		if got, err := os.ReadFile(filepath.Join(from, p, "index.js")); err != nil || string(got) != "x" {
			t.Errorf("the project's %s leads to %q, %v", p, got, err)
		}
	}
}

// pnpm keeps each package once below .pnpm, as hard links to its store, and everything else is links between them.
func TestTheLayoutOfPnpm(t *testing.T) {
	dir := folder(t)
	from, to := project(t, dir, map[string]string{"pnpm-lock.yaml": "lockfileVersion: '9.0'", "apps/web/package.json": "{}"})
	store := filepath.Join(dir, "store", "abc")
	write(t, store, "module.exports = 1")
	inside := filepath.Join(from, "node_modules", ".pnpm", "is@1.0.0", "node_modules", "is")
	must(t, os.MkdirAll(inside, 0o755))
	must(t, os.Link(store, filepath.Join(inside, "index.js")))
	needs := filepath.Join(from, "node_modules", ".pnpm", "has@2.0.0", "node_modules")
	write(t, filepath.Join(needs, "has", "index.js"), "require('is')")
	must(t, os.Symlink("../../is@1.0.0/node_modules/is", filepath.Join(needs, "is")))
	must(t, os.Symlink(".pnpm/has@2.0.0/node_modules/has", filepath.Join(from, "node_modules", "has")))
	write(t, filepath.Join(from, "node_modules", ".modules.yaml"), "virtualStoreDir: .pnpm")
	must(t, os.Mkdir(filepath.Join(from, "apps", "web", "node_modules"), 0o755))
	must(t, os.Symlink("../../../node_modules/.pnpm/has@2.0.0/node_modules/has", filepath.Join(from, "apps", "web", "node_modules", "has")))

	want(t, folders(t, from, to, Options{}), "apps/web/node_modules 0, node_modules 3")
	clean(t, to)
	copied, err := filepath.EvalSymlinks(filepath.Join(to, "node_modules"))
	must(t, err)
	for _, p := range []string{"node_modules/has", "apps/web/node_modules/has", "node_modules/.pnpm/has@2.0.0/node_modules/is"} {
		if real, err := filepath.EvalSymlinks(filepath.Join(to, p, "index.js")); err != nil || !strings.HasPrefix(real, copied+"/.pnpm/") {
			t.Errorf("%s leads to %s, %v", p, real, err)
		}
	}
	must(t, os.WriteFile(filepath.Join(to, "node_modules", ".pnpm", "is@1.0.0", "node_modules", "is", "index.js"), []byte("patched"), 0o644))
	if got, err := os.ReadFile(store); err != nil || string(got) != "module.exports = 1" {
		t.Errorf("a write in the copy changed the store: %q %v", got, err)
	}
}

func TestWhichFolders(t *testing.T) {
	from, to := project(t, folder(t), map[string]string{
		"apps/a/a.js": "a", "lib/vendor/kept.php": "kept", "sub/.gitignore": "!vendor/\n", "sub/s.js": "s",
		":!not/a.js": "a", "Gemfile.lock": "GEM", "Podfile.lock": "PODS:",
	})
	for _, p := range []string{
		"node_modules/a/i.js", "node_modules/a/node_modules/b/i.js", "node_modules/a/vendor/i.js", // the outer one is enough
		"apps/a/node_modules/i.js", "apps/a/vendor/i.rb", "Pods/Manifest.lock",
		":!not/node_modules/i.js", // git would take the name for a pattern
		"lib/vendor/more/i.php",   // git tracks a file of it
		"sub/vendor/i.go",         // git does not ignore it
		"out/node_modules/i.js",   // in a folder that is ignored as a whole and that no copy has
		".venv/node_modules/i.js", ".git/node_modules/i.js",
	} {
		write(t, filepath.Join(from, p), p)
	}
	must(t, os.Symlink("../node_modules", filepath.Join(from, "sub", "node_modules")))
	want(t, folders(t, from, to, Options{}), ":!not/node_modules 1, Pods 1, apps/a/node_modules 1, apps/a/vendor 1, node_modules 3")
	clean(t, to)
	if _, err := Folders(t.Context(), from, from, Options{}); err == nil {
		t.Error("the project was taken as its own copy")
	}
	if _, err := Folders(t.Context(), filepath.Join(from, "apps"), to, Options{}); err == nil {
		t.Error("a repository above was taken")
	}
}

func TestWhyAFolderIsLeftOut(t *testing.T) {
	const here = "node_modules"
	for name, c := range map[string]struct {
		files map[string]string // committed
		at    string            // "": node_modules
		do    func(t *testing.T, from, to string)
		o     func(from, to string) Options
		why   string // "": it is cloned
	}{
		"nothing": {},
		"another lock file": {
			do: func(t *testing.T, _, to string) { write(t, filepath.Join(to, "bun.lock"), "{}") }, why: OtherLockfile},
		"a lock file only here": {
			do: func(t *testing.T, from, _ string) { write(t, filepath.Join(from, "yarn.lock"), "") }, why: OtherLockfile},
		"a lock file only there": {
			do: func(t *testing.T, _, to string) { write(t, filepath.Join(to, "bun.lockb"), "") }, why: OtherLockfile},
		"no lock file": {
			do: func(t *testing.T, from, to string) {
				must(t, errors.Join(os.Remove(filepath.Join(from, "bun.lock")), os.Remove(filepath.Join(to, "bun.lock"))))
			}, why: OtherLockfile},
		"another lock file above": {
			files: map[string]string{"apps/a/a.js": "a"}, at: "apps/a/node_modules",
			do: func(t *testing.T, _, to string) { write(t, filepath.Join(to, "bun.lock"), "{}") }, why: OtherLockfile},
		"a lock file of another kind": {
			do: func(t *testing.T, _, to string) { write(t, filepath.Join(to, "composer.lock"), "{}") }},
		"another go.sum": {
			files: map[string]string{"go.mod": "module a", "go.sum": "a"}, at: "vendor",
			do: func(t *testing.T, _, to string) { write(t, filepath.Join(to, "go.sum"), "b") }, why: OtherLockfile},
		"another Gemfile.lock": {
			files: map[string]string{"Gemfile.lock": "a"}, at: "vendor",
			do: func(t *testing.T, _, to string) { write(t, filepath.Join(to, "Gemfile.lock"), "b") }, why: OtherLockfile},
		"another Cargo.lock": {
			files: map[string]string{"Cargo.lock": "a"}, at: "vendor",
			do: func(t *testing.T, _, to string) { write(t, filepath.Join(to, "Cargo.lock"), "b") }, why: OtherLockfile},
		"another Podfile.lock": {
			files: map[string]string{"ios/Podfile.lock": "a"}, at: "ios/Pods",
			do: func(t *testing.T, _, to string) { write(t, filepath.Join(to, "ios", "Podfile.lock"), "b") }, why: OtherLockfile},
		"the lock file changes meanwhile": {
			o: func(from, _ string) Options {
				return Options{cloned: func(string) { _ = os.WriteFile(filepath.Join(from, "bun.lock"), nil, 0o644) }}
			}, why: OtherLockfile},
		"a link by a full path": {
			do: func(t *testing.T, from, _ string) {
				must(t, os.Symlink(filepath.Join(from, "packages"), filepath.Join(from, here, "x")))
			}, why: LinkIntoProject},
		"a link by the full path without links": {
			do: func(t *testing.T, from, _ string) {
				real, err := filepath.EvalSymlinks(from)
				must(t, err)
				must(t, os.Symlink(real, filepath.Join(from, here, "x")))
			}, why: LinkIntoProject},
		"a link to a folder around the project": {
			do: func(t *testing.T, from, _ string) {
				must(t, os.Symlink(filepath.Dir(from), filepath.Join(from, here, "x")))
			}, why: LinkIntoProject},
		"a link by another name to a place that is not there yet": {
			do: func(t *testing.T, from, _ string) {
				must(t, os.Symlink(filepath.Dir(from), filepath.Dir(from)+"-too"))
				must(t, os.Symlink(filepath.Dir(from)+"-too/shop/dist", filepath.Join(from, here, "x")))
			}, why: LinkIntoProject},
		"a link that goes round": {
			do: func(t *testing.T, from, _ string) {
				must(t, os.Symlink("../../shop/packages", filepath.Join(from, here, "x")))
			}, why: LinkIntoProject},
		"a link that leaves the project": {
			do: func(t *testing.T, from, _ string) {
				must(t, os.Symlink("../../other", filepath.Join(from, here, "x")))
			}, why: LinkIntoProject},
		"a link to another place of this machine": {
			do: func(t *testing.T, from, _ string) {
				must(t, os.Mkdir(from+"-other", 0o755))
				must(t, os.Symlink(from+"-other", filepath.Join(from, here, "x")))
			}},
		"a file": {
			do: func(t *testing.T, _, to string) { write(t, filepath.Join(to, here), "mine") }, why: IsThere},
		"an empty folder": {
			do: func(t *testing.T, _, to string) { must(t, os.Mkdir(filepath.Join(to, here), 0o755)) }, why: IsThere},
		"a dangling link": {
			do: func(t *testing.T, _, to string) { must(t, os.Symlink("nowhere", filepath.Join(to, here))) }, why: IsThere},
		"an install in the copy begins meanwhile": {
			o: func(_, to string) Options {
				return Options{cloned: func(string) { _ = os.Mkdir(filepath.Join(to, here), 0o755) }}
			}, why: IsThere},
		"nothing above it": {
			at: "apps/b/node_modules", why: NoPlace},
		"a link above it": {
			files: map[string]string{"apps/a/a.js": "a"}, at: "apps/a/node_modules",
			do: func(t *testing.T, from, to string) {
				must(t, os.RemoveAll(filepath.Join(to, "apps")))
				must(t, os.Symlink("../../shop/apps", filepath.Join(to, "apps")))
			}, why: NoPlace},
		"git would list it there": {
			do: func(t *testing.T, _, to string) { write(t, filepath.Join(to, ".gitignore"), "") }, why: NoPlace},
		"no room": {
			o: func(string, string) Options { return Options{Reserve: 1 << 60} }, why: NoRoom},
		"too slow": {
			o: func(string, string) Options {
				return Options{Max: 200 * time.Millisecond, cloned: func(string) { time.Sleep(300 * time.Millisecond) }}
			}, why: TooSlow},
		"an install adds a file": {
			o: func(from, _ string) Options {
				return Options{cloned: func(string) { _ = os.WriteFile(filepath.Join(from, here, "lib", "new.js"), nil, 0o644) }}
			}, why: ChangedMeanwhile},
		"a script goes on writing a program": {
			o: func(from, _ string) Options {
				return Options{cloned: func(string) {
					f, _ := os.OpenFile(filepath.Join(from, here, "lib", "index.js"), os.O_WRONLY|os.O_APPEND, 0)
					_, _ = f.WriteString("more")
					_ = f.Close()
				}}
			}, why: ChangedMeanwhile},
		"an install ends": {
			do: func(t *testing.T, from, _ string) { write(t, filepath.Join(from, here, ".package-lock.json"), "{}") },
			o: func(from, _ string) Options {
				return Options{cloned: func(string) {
					_ = os.WriteFile(filepath.Join(from, here, ".package-lock.json"), []byte("{ }"), 0o644)
				}}
			}, why: ChangedMeanwhile},
		"the folder goes": {
			o: func(from, _ string) Options {
				return Options{cloned: func(string) { _ = os.Rename(filepath.Join(from, here), filepath.Join(from, "out")) }}
			}, why: ChangedMeanwhile},
	} {
		t.Run(name, func(t *testing.T) {
			from, to := project(t, folder(t), c.files)
			if c.at == "" {
				c.at = here
			}
			write(t, filepath.Join(from, c.at, "lib", "index.js"), "x")
			if c.do != nil {
				c.do(t, from, to)
			}
			o := Options{}
			if c.o != nil {
				o = c.o(from, to)
			}
			before := everything(t, to, false)
			got := folders(t, from, to, o)
			if c.why == "" {
				want(t, got, c.at+" 1")
				return
			}
			want(t, got, c.at+" "+c.why)
			if name != "an install in the copy begins meanwhile" {
				delete(before, ".") // the time of the folder itself
				after := everything(t, to, false)
				delete(after, ".")
				same(t, after, before)
			}
		})
	}
}

// While a package's own script fetches a program, an install stands still for minutes. A clone of that would stay broken: the
// manager says in it that all is there.
func TestAnInstallThatHasNotEnded(t *testing.T) {
	const npm, end = "package-lock.json", "node_modules/.package-lock.json"
	for name, c := range map[string]struct {
		lock, end string   // the end is what the manager wrote last, an hour ago
		young     []string // folders that changed after that
		want      string
	}{
		"the first one of npm":     {npm, "", nil, "node_modules changed_meanwhile, packages/x/node_modules changed_meanwhile"},
		"npm has ended":            {npm, end, nil, "node_modules 6, packages/x/node_modules 1"},
		"a build and a dev server": {npm, end, []string{"node_modules", "node_modules/.vite", "node_modules/a/dist"}, "node_modules 6, packages/x/node_modules 1"},
		"one more package":         {npm, end, []string{"node_modules/a"}, "node_modules changed_meanwhile, packages/x/node_modules 1"},
		"one with a scope":         {npm, end, []string{"node_modules/@s/b"}, "node_modules changed_meanwhile, packages/x/node_modules 1"},
		"one below another":        {npm, end, []string{"node_modules/a/node_modules/c"}, "node_modules changed_meanwhile, packages/x/node_modules 1"},
		"one of a workspace":       {npm, end, []string{"packages/x/node_modules/d"}, "node_modules 6, packages/x/node_modules changed_meanwhile"},
		"another manager's end":    {npm, "node_modules/.modules.yaml", nil, "node_modules changed_meanwhile, packages/x/node_modules changed_meanwhile"},
		"pnpm has ended":           {"pnpm-lock.yaml", "node_modules/.modules.yaml", []string{"node_modules/.pnpm"}, "node_modules 6, packages/x/node_modules 1"},
		"pnpm, one more package":   {"pnpm-lock.yaml", "node_modules/.modules.yaml", []string{"node_modules/.pnpm/a@1"}, "node_modules changed_meanwhile, packages/x/node_modules 1"},
		"yarn":                     {"yarn.lock", "node_modules/.yarn-integrity", nil, "node_modules 6, packages/x/node_modules 1"},
		"yarn 4":                   {"yarn.lock", "node_modules/.yarn-state.yml", nil, "node_modules 6, packages/x/node_modules 1"},
		"bun does not say":         {"bun.lock", "", []string{"node_modules/a"}, "node_modules 5, packages/x/node_modules 1"},
	} {
		t.Run(name, func(t *testing.T) {
			from, to := project(t, folder(t), map[string]string{npm: "{}", "packages/x/x.js": "x"})
			for _, dir := range []string{from, to} {
				must(t, os.Rename(filepath.Join(dir, npm), filepath.Join(dir, c.lock)))
			}
			for _, p := range []string{
				"node_modules/a/dist/i.js", "node_modules/a/node_modules/c/i.js", "node_modules/@s/b/i.js", "node_modules/.pnpm/a@1/i.js",
				"node_modules/.vite/i.js", "packages/x/node_modules/d/i.js",
			} {
				write(t, filepath.Join(from, p), p)
			}
			age := func(p string, hours time.Duration) {
				at := time.Now().Add(-hours * time.Hour)
				must(t, os.Chtimes(p, at, at))
			}
			for _, top := range []string{"node_modules", "packages/x/node_modules"} {
				must(t, filepath.WalkDir(filepath.Join(from, top), func(p string, _ fs.DirEntry, err error) error { age(p, 2); return err }))
			}
			if c.end != "" {
				write(t, filepath.Join(from, c.end), "end")
				age(filepath.Join(from, c.end), 1)
			}
			for _, p := range c.young {
				age(filepath.Join(from, p), 0)
			}
			want(t, folders(t, from, to, Options{}), c.want)
		})
	}
	for _, c := range [][3]string{
		{"go.mod", "vendor", "modules.txt"}, {"composer.lock", "vendor", "composer/installed.json"}, {"Podfile.lock", "Pods", "Manifest.lock"},
	} {
		from, to := project(t, folder(t), map[string]string{c[0]: "x"})
		write(t, filepath.Join(from, c[1], "a", "a.c"), "a")
		want(t, folders(t, from, to, Options{}), c[1]+" changed_meanwhile")
		write(t, filepath.Join(from, c[1], c[2]), "end")
		must(t, os.Mkdir(filepath.Join(from, c[1], "Pods.xcodeproj"), 0o755)) // others write there later
		want(t, folders(t, from, to, Options{}), c[1]+" 2")
	}
}

// A file that is locked in the Finder has a mark that its clone gets too: nobody can delete that one.
func TestALockedFile(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only a Mac's clone gets the mark")
	}
	from, to := project(t, folder(t), nil)
	locked := filepath.Join(from, "node_modules", "a.js")
	write(t, locked, "a")
	if out, err := exec.Command("/usr/bin/chflags", "uchg", locked).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	want(t, folders(t, from, to, Options{cloned: func(string) { write(t, filepath.Join(from, "node_modules", "b.js"), "b") }}), "node_modules changed_meanwhile")
	clean(t, to)
	want(t, folders(t, from, to, Options{}), "node_modules 2")
	clean(t, to)
}

// A lock file can name a package of the project by its full path. A neighbour whose name begins the same is another place.
func TestALockFileThatNamesTheProject(t *testing.T) {
	from, to := project(t, folder(t), nil)
	write(t, filepath.Join(from, "node_modules", "i.js"), "x")
	for _, c := range [][2]string{ // in this order: the second one makes the copy
		{`{"x":"file:` + from + `/packages/x"}`, "node_modules link_into_project"},
		{`{"x":"file:` + from + `-2/x"}`, "node_modules 1"},
	} {
		write(t, filepath.Join(from, "package-lock.json"), c[0])
		write(t, filepath.Join(to, "package-lock.json"), c[0])
		want(t, folders(t, from, to, Options{}), c[1])
	}
}

func TestASecondCallAtTheSameTime(t *testing.T) {
	from, to := project(t, folder(t), nil)
	write(t, filepath.Join(from, "node_modules", "i.js"), "x")
	want(t, folders(t, from, to, Options{cloned: func(string) {
		want(t, folders(t, from, to, Options{}), "node_modules busy")
	}}), "node_modules 1")
	clean(t, to)
	want(t, folders(t, from, to, Options{}), "node_modules is_there")
}

// One folder that is left out half way does not hold up the next one.
func TestTheNextFolderGoesOn(t *testing.T) {
	from, to := project(t, folder(t), map[string]string{"a/a.js": "a", "b/b.js": "b"})
	for _, p := range []string{"a", "b"} {
		write(t, filepath.Join(from, p, "node_modules", "i.js"), p)
	}
	want(t, folders(t, from, to, Options{Max: 3 * time.Second, cloned: func(p string) {
		if p == "a/node_modules" {
			time.Sleep(3100 * time.Millisecond)
		}
	}}), "a/node_modules too_slow, b/node_modules 1")
	clean(t, to)
}

func TestAStopInTheMiddle(t *testing.T) {
	from, to := project(t, folder(t), map[string]string{"a/a.js": "a", "b/b.js": "b"})
	for _, p := range []string{"a", "b"} {
		write(t, filepath.Join(from, p, "node_modules", "i.js"), p)
	}
	stopped := errors.New("the session ended")
	ctx, stop := context.WithCancelCause(t.Context())
	all, err := Folders(ctx, from, to, Options{cloned: func(p string) {
		if p == "b/node_modules" {
			stop(stopped)
		}
	}})
	if !errors.Is(err, stopped) {
		t.Fatal(err)
	}
	want(t, all, "a/node_modules 1")
	if _, err := os.Lstat(filepath.Join(to, "b", "node_modules")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("half a folder", err)
	}
	if out := git(t, to, "status", "--porcelain"); out != "" {
		t.Fatalf("git sees %q", out)
	}
	want(t, folders(t, from, to, Options{}), "a/node_modules is_there, b/node_modules 1")
	clean(t, to)
}

// TestKilledHere is the other process of TestAKillInTheMiddle.
func TestKilledHere(t *testing.T) {
	from, to := os.Getenv("LUNAFOLD_COWCOPY_FROM"), os.Getenv("LUNAFOLD_COWCOPY_TO")
	if from == "" {
		t.Skip("runs only for TestAKillInTheMiddle")
	}
	_, err := Folders(t.Context(), from, to, Options{})
	fmt.Println("ended", err)
}

func TestAKillInTheMiddle(t *testing.T) {
	from, to := project(t, folder(t), nil)
	packages(t, filepath.Join(from, "node_modules"), 3000, 100)
	must(t, os.Chmod(filepath.Join(from, "node_modules", "p0", "lib0"), 0o555)) // the next call must delete it all the same
	half := filepath.Join(to, workName, "half", "p0")
	killed := 0
	for range 5 {
		cmd := exec.Command(os.Args[0], "-test.run=^TestKilledHere$", "-test.v")
		cmd.Env = append(os.Environ(), "LUNAFOLD_COWCOPY_FROM="+from, "LUNAFOLD_COWCOPY_TO="+to)
		must(t, cmd.Start())
		ended := make(chan struct{})
		go func() { _ = cmd.Wait(); close(ended) }()
		for wait := true; wait; {
			select {
			case <-ended:
				wait = false
			default:
				if in, _ := os.ReadDir(filepath.Join(half, "lib"+strconv.Itoa(killed*18))); len(in) > 0 {
					_ = cmd.Process.Kill()
					<-ended
					wait = false
				}
			}
		}
		if _, err := os.Lstat(filepath.Join(to, "node_modules")); err == nil {
			same(t, everything(t, filepath.Join(to, "node_modules"), false), everything(t, filepath.Join(from, "node_modules"), false))
			sweep(filepath.Join(to, "node_modules"))
			continue
		}
		if out := git(t, to, "status", "--porcelain"); out != "" {
			t.Fatalf("git sees %q", out)
		}
		killed++
	}
	if killed == 0 {
		t.Fatal("no kill came in the middle")
	}
	want(t, folders(t, from, to, Options{}), "node_modules 3000")
	same(t, everything(t, filepath.Join(to, "node_modules"), false), everything(t, filepath.Join(from, "node_modules"), false))
	clean(t, to)
}

// The folder to work in can be there from somebody else: a link in its place is taken away and not followed.
func TestTheFolderToWorkInIsNotFollowed(t *testing.T) {
	dir := folder(t)
	from, to := project(t, dir, nil)
	write(t, filepath.Join(from, "node_modules", "i.js"), "x")
	write(t, filepath.Join(dir, "other", "kept"), "kept")
	must(t, os.Symlink(filepath.Join(dir, "other"), filepath.Join(to, workName)))
	want(t, folders(t, from, to, Options{}), "node_modules 1")
	clean(t, to)
	if in, err := os.ReadDir(filepath.Join(dir, "other")); err != nil || len(in) != 1 {
		t.Fatal(in, err)
	}
}

func TestGitThatFails(t *testing.T) {
	from, to := project(t, folder(t), nil)
	write(t, filepath.Join(from, "node_modules", "i.js"), "x")
	broken := errors.New("no git")
	for _, call := range []string{"ls-files", "check-ignore"} {
		all, err := Folders(t.Context(), from, to, Options{Git: func(ctx context.Context, r gitwork.Run) ([]byte, error) {
			if slices.Contains(r.Args, call) {
				return nil, broken
			}
			return gitwork.Command(ctx, r)
		}})
		if !errors.Is(err, broken) || len(all) != 0 {
			t.Errorf("%s: %v %v", call, all, err)
		}
		clean(t, to)
	}
}

func cannotShare(t *testing.T, dir string) {
	from, to := project(t, dir, map[string]string{"a/a.js": "a"})
	packages(t, filepath.Join(from, "node_modules"), 100, 10)
	write(t, filepath.Join(from, "a", "node_modules", "i.js"), "x")
	mine, theirs := everything(t, from, true), everything(t, to, false)
	want(t, folders(t, from, to, Options{}), "a/node_modules cannot_share, node_modules cannot_share")
	same(t, everything(t, from, true), mine)
	after := everything(t, to, false)
	delete(theirs, ".")
	delete(after, ".")
	same(t, after, theirs)
	clean(t, to)
}

func TestADiskThatCannotShare(t *testing.T) {
	dir := t.TempDir()
	if runtime.GOOS == "darwin" {
		dir = image(t, "HFS+", "40m")
	}
	if shares(t, dir) {
		t.Skip("this disk can share blocks")
	}
	cannotShare(t, dir)
}

// The project's packages can be on another disk than the copy.
func TestAnotherDisk(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a disk image of a Mac")
	}
	from, to := project(t, folder(t), nil)
	other := image(t, "APFS", "40m")
	git(t, from, "worktree", "add", "-q", "--detach", filepath.Join(other, "copy2"))
	write(t, filepath.Join(from, "node_modules", "i.js"), "x")
	want(t, folders(t, from, filepath.Join(other, "copy2"), Options{}), "node_modules cannot_share")
	clean(t, filepath.Join(other, "copy2"))
	want(t, folders(t, from, to, Options{}), "node_modules 1")
}

// image mounts a small disk of its own.
func image(t *testing.T, kind, size string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	file, on := filepath.Join(dir, "disk.sparseimage"), filepath.Join(dir, "drive")
	must(t, os.Mkdir(on, 0o755))
	for _, args := range [][]string{
		{"create", "-quiet", "-size", size, "-type", "SPARSE", "-fs", kind, "-volname", "LFTEST", file},
		{"attach", "-quiet", "-nobrowse", "-noautoopen", "-mountpoint", on, file},
	} {
		if out, err := exec.Command("/usr/bin/hdiutil", args...).CombinedOutput(); err != nil {
			t.Skipf("no disk image here: hdiutil %s: %v %s", args[0], err, out)
		}
	}
	t.Cleanup(func() {
		detach := func() error { return exec.Command("/usr/bin/hdiutil", "detach", "-quiet", "-force", on).Run() }
		if err := diskimage.LetGo(on, detach); err != nil {
			t.Errorf("detaching %s: %v", on, err)
		}
	})
	return on
}

func disk(t *testing.T, dir string) (free, total int64) {
	t.Helper()
	unix.Sync()
	var st unix.Statfs_t
	must(t, unix.Statfs(dir, &st))
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize) //nolint:unconvert // the types differ by system
}

// spaceOf clones a folder of that many files and bytes on a disk of its own and says how long it took and what it cost.
func spaceOf(t *testing.T, on string, files, size int) (took time.Duration, cost int64) {
	from, to := project(t, on, nil)
	packages(t, filepath.Join(from, "node_modules"), files, size/files)
	before, _ := disk(t, on)
	start := time.Now()
	want(t, folders(t, from, to, Options{}), "node_modules "+strconv.Itoa(files))
	took = time.Since(start)
	after, _ := disk(t, on)
	t.Logf("%d files, %d MB: %v, %.1f MB of the disk (%.2f %%)", files, size>>20, took, float64(before-after)/(1<<20), 100*float64(before-after)/float64(size))
	return took, before - after
}

func TestItCostsNoDiskSpace(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a disk image of a Mac; LUNAFOLD_COWCOPY_BIG measures on any disk")
	}
	const size = 40 << 20
	if _, cost := spaceOf(t, image(t, "APFS", "95m"), 1000, size); cost > size/20 {
		t.Errorf("it took %d bytes", cost)
	}
}

// LUNAFOLD_COWCOPY_BIG=60000 clones that many files of 500 MB together, where TMPDIR is. Only a disk that nobody else uses says
// what it cost.
func TestBig(t *testing.T) {
	files, _ := strconv.Atoi(os.Getenv("LUNAFOLD_COWCOPY_BIG"))
	if files == 0 {
		t.Skip("LUNAFOLD_COWCOPY_BIG is not set")
	}
	spaceOf(t, folder(t), files, 500<<20)
}

func TestAFullDisk(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a disk image of a Mac")
	}
	on := image(t, "APFS", "60m")
	from, to := project(t, on, nil)
	packages(t, filepath.Join(from, "node_modules"), 2000, 10)
	if _, total := disk(t, on); total > 1<<30 {
		t.Fatalf("this is a disk of %d bytes: it is not filled", total)
	}
	f, err := os.Create(filepath.Join(on, "full"))
	must(t, err)
	// APFS gives room back a moment later than it says that there is none: full is what stays full.
	for full := 0; full < 3; full++ {
		for size := 1 << 16; size >= 1<<12; size >>= 2 {
			for err = nil; err == nil; {
				var n int
				if n, err = f.Write(make([]byte, size)); n > 0 && size > 1<<12 {
					full = 0
				}
			}
			if !errors.Is(err, unix.ENOSPC) {
				t.Fatal(err)
			}
		}
		unix.Sync()
		time.Sleep(200 * time.Millisecond)
	}
	want(t, folders(t, from, to, Options{}), "node_modules no_room")
	if _, err := os.Lstat(filepath.Join(to, "node_modules")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("half a folder", err)
	}
	must(t, errors.Join(f.Close(), os.Remove(f.Name())))
	want(t, folders(t, from, to, Options{}), "node_modules 2000")
	clean(t, to)
}
