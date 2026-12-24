package gitwork

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const saveRef = "refs/lunafold/work/cpy_1"

// rig is a project with one commit, and a copy of it: a worktree on its own branch, in which a session works.
type rig struct {
	t                testing.TB
	root, main, copy string
	env              []string
	others           int
}

func newRig(t testing.TB, initArgs ...string) *rig {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, root: root, main: filepath.Join(root, "shop"), copy: filepath.Join(root, "copy")}
	r.write("gitconfig", "[init]\n\tdefaultBranch = main\n[user]\n\tname = Ann\n\temail = ann@example.com\n[gc]\n\tauto = 0\n[maintenance]\n\tauto = false\n[protocol \"file\"]\n\tallow = always\n")
	r.env = []string{"HOME=" + root, "GIT_CONFIG_GLOBAL=" + filepath.Join(root, "gitconfig"), "GIT_CONFIG_NOSYSTEM=1"}
	if out, err := r.try(root, append([]string{"init", "-q", "shop"}, initArgs...)...); err != nil {
		t.Skipf("this git cannot make it: %s", out)
	}
	for name, text := range map[string]string{".gitignore": ".env\nnode_modules/\n*.log\n", "a.txt": "one\n", "b.txt": "1\n2\n3\n4\n5\n", "dir/c.txt": "c\n", "dir/deep/d.txt": "d\n", "run.sh": "run\n", "gone.txt": "gone\n"} {
		r.write("shop/"+name, text)
	}
	r.do(os.Chmod(filepath.Join(r.main, "run.sh"), 0o755))
	r.do(os.Symlink("a.txt", filepath.Join(r.main, "link")))
	r.commit("one")
	return r
}

// begin makes the copy of what the project has committed by now.
func (r *rig) begin() *rig {
	r.t.Helper()
	r.git(r.main, "worktree", "add", "-q", "-b", "fix", r.copy)
	return r
}

func (r *rig) do(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) write(name, text string) {
	r.t.Helper()
	if !filepath.IsAbs(name) {
		name = filepath.Join(r.root, name)
	}
	r.do(os.MkdirAll(filepath.Dir(name), 0o755))
	r.do(os.WriteFile(name, []byte(text), 0o644))
}

// at is a path in the copy, edit writes a file there.
func (r *rig) at(name string) string  { return filepath.Join(r.copy, name) }
func (r *rig) edit(name, text string) { r.t.Helper(); r.write(r.at(name), text) }

// run is the Git under test: the real one, with no setting of this machine.
func (r *rig) run(ctx context.Context, run Run) ([]byte, error) {
	run.Env = slices.Concat(r.env, run.Env)
	return Command(ctx, run)
}

func (r *rig) try(dir string, args ...string) (string, error) {
	out, err := r.run(context.Background(), Run{Dir: dir, Args: args})
	if e := (*Error)(nil); errors.As(err, &e) {
		return string(out) + e.Stderr, err
	}
	return strings.TrimSuffix(string(out), "\n"), err
}

func (r *rig) git(dir string, args ...string) string {
	r.t.Helper()
	out, err := r.try(dir, args...)
	if err != nil {
		r.t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return out
}

func (r *rig) commit(message string) {
	r.t.Helper()
	r.git(r.main, "add", "-A")
	r.git(r.main, "commit", "-q", "-m", message)
}

// state is every file and folder of a working tree, of its part of the repository, and of the repository but its objects,
// the refs of the saves and the other worktrees, with times. Git itself gives an object that it finds again, and the shared
// part of a split index, a new time.
func (r *rig) state(dir string) map[string]string {
	r.t.Helper()
	all := map[string]string{}
	common := filepath.Join(r.main, ".git")
	skip := []string{filepath.Join(common, "objects"), filepath.Join(common, "refs", "lunafold"), filepath.Join(common, "worktrees")}
	for _, top := range []string{dir, r.git(dir, "rev-parse", "--absolute-git-dir"), common} {
		r.do(filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil && !errors.Is(err, fs.ErrPermission) {
				return err
			}
			if d.IsDir() && slices.Contains(skip, p) {
				return fs.SkipDir
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			line := fi.Mode().String()
			// A ref of a save is made below the folders common and refs.
			if p != common && p != filepath.Join(common, "refs") && !strings.Contains(p, "/.git/objects/") && !strings.HasPrefix(d.Name(), "sharedindex.") {
				line += " " + fi.ModTime().Format(time.RFC3339Nano)
			}
			if fi.Mode().IsRegular() && fi.Size() < 1<<24 {
				text, _ := os.ReadFile(p)
				line += fmt.Sprintf(" %x", sha256.Sum256(text))
			} else if d.Type() == fs.ModeSymlink {
				to, _ := os.Readlink(p)
				line += " " + to
			}
			all[p] = line
			return nil
		}))
	}
	return all
}

func (r *rig) same(what string, before, after map[string]string) {
	r.t.Helper()
	names := maps.Clone(before)
	maps.Copy(names, after)
	for _, p := range slices.Sorted(maps.Keys(names)) {
		if before[p] != after[p] {
			r.t.Errorf("%s changed %s\n  before: %q\n  after:  %q", what, p, before[p], after[p])
		}
	}
}

// files is the content of a working tree as git can hold it: "x", "-" or "l" for the mode, and the text.
func (r *rig) files(dir string) map[string]string {
	r.t.Helper()
	all := map[string]string{}
	r.do(filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return err
		}
		if rel, _ := filepath.Rel(dir, p); d.Name() != ".git" {
			all[filepath.ToSlash(rel)] = fileText(p)
		}
		return nil
	}))
	return all
}

func fileText(p string) string {
	fi, err := os.Lstat(p)
	if err != nil {
		return ""
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		to, _ := os.Readlink(p)
		return "l" + to
	}
	if fi.Size() > 1<<24 {
		return fmt.Sprintf("large %d", fi.Size())
	}
	text, _ := os.ReadFile(p)
	if fi.Mode()&0o100 != 0 {
		return "x" + string(text)
	}
	return "-" + string(text)
}

// work is what a save of dir has to hold, by git's own lists: all that it tracks and all new files that it does not ignore.
func (r *rig) work(dir string, leftOut []string) map[string]string {
	r.t.Helper()
	all := map[string]string{}
	beyond := func(name string) bool { // a link or a file where a folder was: what is behind it is no file of this folder
		for up := path.Dir(name); up != "."; up = path.Dir(up) {
			if above, err := os.Lstat(filepath.Join(dir, up)); err == nil && !above.IsDir() || slices.Contains(leftOut, up+"/") {
				return true
			}
		}
		return strings.HasPrefix(path.Base(name), ".lunafold-tmp-") // of the file sync, never worth a word
	}
	out, err := r.try(dir, "ls-files", "-z", "-c", "-o", "--exclude-standard")
	r.do(err)
	for _, name := range fields([]byte(out)) {
		fi, err := os.Lstat(filepath.Join(dir, name))
		if err == nil && !beyond(name) && !fi.IsDir() && !slices.Contains(leftOut, name) {
			all[name] = fileText(filepath.Join(dir, name))
		}
	}
	// A file outside a sparse checkout is still a part of the project.
	out, err = r.try(dir, "ls-files", "-z", "-v", "-s")
	r.do(err)
	for _, line := range fields([]byte(out)) {
		info, name, _ := strings.Cut(line, "\t")
		if w := strings.Fields(info); strings.EqualFold(w[0], "S") && !exists(filepath.Join(dir, name)) && !beyond(name) {
			args := []string{"cat-file", "--filters", ":" + name}
			if w[1] == "120000" {
				args = []string{"cat-file", "blob", w[2]}
			}
			text, err := r.run(context.Background(), Run{Dir: dir, Args: args})
			r.do(err)
			all[name] = map[string]string{"100644": "-", "100755": "x", "120000": "l"}[w[1]] + string(text)
		}
	}
	return all
}

func (r *rig) save(g Git, o SaveOptions) (Saved, error) {
	o.Dir, o.Ref = cmp.Or(o.Dir, r.copy), cmp.Or(o.Ref, saveRef)
	o.Message = cmp.Or(o.Message, "Fix login\n\nSaved by Lunafold.\n")
	if o.LeaveOut == nil {
		o.LeaveOut = func(_ string, _ int64, kind Kind) bool { return kind == Ignored } // no rule but git's own
	}
	return Save(context.Background(), g, o)
}

// other is another folder of the project at a commit, as another machine has it.
func (r *rig) other(commit string) string {
	r.t.Helper()
	r.others++
	dir := filepath.Join(r.root, fmt.Sprintf("other-%d", r.others))
	r.git(r.main, "worktree", "add", "-q", "--detach", dir, commit)
	return dir
}

func (r *rig) objects() string {
	r.t.Helper()
	return r.git(r.main, "count-objects", "-v")
}

// roundTrip saves the copy, saves it again, puts the work into another folder, and looks at every promise of both.
func (r *rig) roundTrip(o SaveOptions) Saved {
	r.t.Helper()
	before := r.state(r.copy)
	saved, err := r.save(r.run, o)
	if err != nil {
		r.t.Fatalf("Save: %v", err)
	}
	r.same("Save", before, r.state(r.copy))
	if id := r.git(r.main, "rev-parse", saveRef); id != saved.Commit {
		r.t.Errorf("the ref names %s, not %s", id, saved.Commit)
	}

	objects := r.objects()
	again, err := r.save(r.run, o)
	if err != nil {
		r.t.Fatalf("the second Save: %v", err)
	}
	if again.Changed || again.Commit != saved.Commit || r.objects() != objects {
		r.t.Errorf("a second save without a change wrote something: %+v\nbefore %s\nafter %s", again, objects, r.objects())
	}
	r.same("the second Save", before, r.state(r.copy))

	r.putAndCompare(saved, r.work(r.copy, saved.LeftOut))
	return saved
}

func (r *rig) putAndCompare(saved Saved, want map[string]string) string {
	r.t.Helper()
	dir := r.other(saved.Head)
	before := r.gitPart(dir)
	if err := Put(context.Background(), r.run, dir, saved.Commit, nil); err != nil {
		r.t.Fatalf("Put: %v", err)
	}
	r.compare(dir, before, saved, want)
	return dir
}

// gitPart is what a Put leaves alone in the folder's own part of the repository.
func (r *rig) gitPart(dir string) map[string]string {
	r.t.Helper()
	own := r.git(dir, "rev-parse", "--absolute-git-dir")
	return maps.Collect(func(yield func(string, string) bool) {
		in, _ := os.ReadDir(own)
		for _, f := range in {
			text, _ := os.ReadFile(filepath.Join(own, f.Name()))
			if !yield(f.Name(), string(text)) {
				return
			}
		}
		text, _ := os.ReadFile(filepath.Join(own, "logs", "HEAD"))
		yield("logs/HEAD", string(text))
	})
}

// compareFiles looks at every file after a Put; compare also saves that folder, which has to give the same tree.
func (r *rig) compareFiles(dir string, before map[string]string, saved Saved, want map[string]string) {
	r.t.Helper()
	after := r.gitPart(dir)
	// The index names a new file that git ignores there, and has a link that stands where a repository was.
	if r.git(dir, "diff-files", "--name-only", "--diff-filter=A") != "" || r.git(dir, "diff-index", "--cached", "--name-only", "HEAD") != "" {
		delete(before, "index")
		delete(after, "index")
	}
	if !maps.Equal(before, after) {
		r.t.Errorf("Put changed the folder's own part of the repository: %v, before %v", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(before)))
	}
	got := r.files(dir)
	for name, text := range want {
		if got[name] != text {
			r.t.Errorf("after Put %q is %.80q, want %.80q", name, got[name], text)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok && !slices.Contains(saved.LeftOut, name) && !slices.Contains(saved.LeftOut, name+"/") { // left out: as the head has it
			r.t.Errorf("after Put there is also %q", name)
		}
	}
}

func (r *rig) compare(dir string, before map[string]string, saved Saved, want map[string]string) {
	r.t.Helper()
	r.compareFiles(dir, before, saved, want)
	there, err := r.save(r.run, SaveOptions{Dir: dir, Ref: saveRef + "-there"})
	if err != nil {
		r.t.Fatalf("Save of the folder of the Put: %v", err)
	}
	tree := func(commit string) string { return r.git(r.main, "rev-parse", commit+"^{tree}") }
	if there.Head != saved.Head || tree(there.Commit) != tree(saved.Commit) {
		r.t.Errorf("a save after the Put is another one:\n%s", r.git(r.main, "diff", "--stat", saved.Commit, there.Commit))
	}
	if status := r.git(dir, "status", "--porcelain"); (status != "") != (tree(saved.Commit) != tree(saved.Head)) {
		r.t.Errorf("git status after the Put: %q", status)
	}
}

func skipOnWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs modes and links")
	}
}

func TestSaveAndPutBringEveryKindOfWork(t *testing.T) {
	skipOnWindows(t)
	big := func(_ string, size int64, kind Kind) bool { return kind == Ignored || size > 100<<20 }
	keeps := func(names ...string) func(string, int64, Kind) bool { // the rules of a file sync that keeps these here
		return func(name string, _ int64, _ Kind) bool { return slices.Contains(names, name) }
	}
	for name, c := range map[string]struct {
		before  func(r *rig) // in the project, before the copy is made
		work    func(r *rig)
		options SaveOptions
		leftOut []string
		middle  string
		noWork  bool
	}{
		"no work": {noWork: true},
		"edited":  {work: func(r *rig) { r.edit("a.txt", "two\n"); r.edit("dir/deep/d.txt", "") }},
		"edited with the same size and time": {work: func(r *rig) {
			at := time.Now().Add(-time.Hour).Truncate(time.Second)
			r.do(os.Chtimes(r.at("a.txt"), at, at))
			r.git(r.copy, "update-index", "a.txt")
			own := r.git(r.copy, "rev-parse", "--absolute-git-dir")
			r.do(os.Chtimes(filepath.Join(own, "index"), at, at))
			r.edit("a.txt", "two\n")
			r.do(os.Chtimes(r.at("a.txt"), at, at))
			r.git(r.copy, "config", "core.trustctime", "false")
		}},
		"only a new time": {noWork: true, work: func(r *rig) { r.do(os.Chtimes(r.at("a.txt"), time.Now(), time.Now().Add(-time.Hour))) }},
		"staged":          {work: func(r *rig) { r.edit("a.txt", "two\n"); r.edit("new.txt", "new\n"); r.git(r.copy, "add", "-A") }},
		"partly staged": {work: func(r *rig) {
			r.edit("b.txt", "0\n2\n3\n4\n5\n")
			r.edit("new.txt", "new\n")
			r.git(r.copy, "add", "-A")
			r.edit("b.txt", "0\n2\n3\n4\n6\n")
			r.edit("new.txt", "newer\n")
		}},
		"added by name only": {work: func(r *rig) {
			r.edit("new.txt", "new\n")
			r.edit("empty", "")
			r.git(r.copy, "add", "-N", "new.txt", "empty")
		}},
		"staged and then deleted":  {noWork: true, work: func(r *rig) { r.edit("n", "n"); r.git(r.copy, "add", "n"); r.do(os.Remove(r.at("n"))) }},
		"deleted":                  {work: func(r *rig) { r.do(os.Remove(r.at("gone.txt"))); r.do(os.RemoveAll(r.at("dir"))) }},
		"deleted, staged":          {work: func(r *rig) { r.git(r.copy, "rm", "-q", "-r", "gone.txt", "dir") }},
		"taken out of the index":   {noWork: true, work: func(r *rig) { r.git(r.copy, "rm", "-q", "--cached", "a.txt") }},
		"new, in a new folder too": {work: func(r *rig) { r.edit("new.txt", "new\n"); r.edit("x/y/z.txt", "z\n"); r.edit("x/empty", "") }},
		"renamed":                  {work: func(r *rig) { r.do(os.Rename(r.at("b.txt"), r.at("dir/moved.txt"))) }},
		"a mode":                   {work: func(r *rig) { r.do(os.Chmod(r.at("a.txt"), 0o755)); r.do(os.Chmod(r.at("run.sh"), 0o644)) }},
		"a new mode and a new file that runs": {work: func(r *rig) {
			r.edit("tool", "tool\n")
			r.do(os.Chmod(r.at("tool"), 0o700))
		}},
		"links": {work: func(r *rig) {
			r.do(os.Remove(r.at("link")))
			r.do(os.Symlink("b.txt", r.at("link")))
			r.do(os.Symlink("nowhere", r.at("dangling")))
			r.do(os.Symlink("dir", r.at("to-dir")))
		}},
		"a link that points outside": {work: func(r *rig) {
			r.write("outside/secret", "s\n")
			r.do(os.Symlink(filepath.Join(r.root, "outside"), r.at("out")))
			r.do(os.Symlink("../../outside/secret", r.at("dir/out")))
		}},
		"a file for a folder": {work: func(r *rig) { r.do(os.RemoveAll(r.at("dir"))); r.edit("dir", "file\n") }},
		"a folder for a file": {work: func(r *rig) { r.do(os.Remove(r.at("a.txt"))); r.edit("a.txt/in/it", "in\n") }},
		"a link for a file":   {work: func(r *rig) { r.do(os.Remove(r.at("a.txt"))); r.do(os.Symlink("b.txt", r.at("a.txt"))) }},
		"a file for a link":   {work: func(r *rig) { r.do(os.Remove(r.at("link"))); r.edit("link", "file\n") }},
		"a link to the same files for a folder": {work: func(r *rig) {
			r.write("outside/c.txt", "c\n")
			r.write("outside/deep/d.txt", "changed outside\n")
			r.do(os.RemoveAll(r.at("dir")))
			r.do(os.Symlink(filepath.Join(r.root, "outside"), r.at("dir")))
		}},
		"unusual names": {work: func(r *rig) {
			for _, n := range []string{"tab\there", "line\nbreak", "-x", "日本語.txt", "sp ace", "st*r", "quote\"", ":(top)x", "back\\slash", "#x", "!x", " lead", "é"} {
				r.edit(n, n)
				r.edit("sub "+n+"/"+n, n)
			}
			r.git(r.copy, "add", "--", "-x")
		}},
		"line ends by .gitattributes": {
			before: func(r *rig) {
				r.write("shop/.gitattributes", "*.bat text eol=crlf\n*.sh text eol=lf\n")
				r.write("shop/go.bat", "a\r\nb\r\n")
				r.commit("attributes")
			},
			work: func(r *rig) {
				r.edit("go.bat", "a\r\nb\r\nc\r\n")
				r.edit("new.bat", "n\r\n")
				r.edit("mixed.txt", "a\r\nb\n")
				r.git(r.copy, "config", "core.safecrlf", "true")
			},
		},
		"new .gitattributes": {work: func(r *rig) { r.edit(".gitattributes", "*.bat text eol=crlf\n"); r.edit("new.bat", "n\r\n") }},
		"a clean filter": {
			before: func(r *rig) {
				r.git(r.main, "config", "filter.rot.clean", "tr a-m n-z")
				r.git(r.main, "config", "filter.rot.smudge", "tr n-z a-m")
				r.write("shop/.gitattributes", "*.rot filter=rot\n")
				r.write("shop/x.rot", "abc\n")
				r.commit("filter")
			},
			work: func(r *rig) { r.edit("x.rot", "abcd\n"); r.edit("y.rot", "kl\n") },
		},
		"files that LFS holds": {
			before: func(r *rig) {
				store := filepath.Join(r.root, "store")
				r.do(os.Mkdir(store, 0o755))
				r.git(r.main, "config", "filter.lfs.clean", `f=$(mktemp "`+store+`/t.XXXXXX") && cat >"$f" && h=$(git hash-object --no-filters "$f") && mv "$f" "`+store+`/$h" && echo "oid $h"`)
				r.git(r.main, "config", "filter.lfs.smudge", `read -r _ h && cat "`+store+`/$h"`)
				r.git(r.main, "config", "filter.lfs.required", "true")
				r.write("shop/.gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
				r.write("shop/x.bin", "\x00\x01")
				r.commit("lfs")
			},
			work: func(r *rig) { r.edit("x.bin", "\x00\x02"); r.edit("y.bin", strings.Repeat("\x00\x03", 9999)) },
		},
		"a required filter that is not installed": {
			work: func(r *rig) {
				r.git(r.copy, "config", "filter.lfs.clean", "no-such-program-here")
				r.git(r.copy, "config", "filter.lfs.required", "true")
				r.edit(".gitattributes", "*.bin filter=lfs\n")
				r.edit("x.bin", "x")
				r.edit("z.txt", "z\n")
			},
			leftOut: []string{"x.bin"},
		},
		"a sparse checkout": {
			work: func(r *rig) {
				r.git(r.copy, "sparse-checkout", "set", "--no-cone", "/*", "!/dir/")
				r.edit("a.txt", "two\n")
				r.edit("dir/new.txt", "outside the patterns\n")
				r.edit("dir/c.txt", "changed outside the patterns\n")
			},
			options: SaveOptions{Message: "sparse"},
		},
		"a sparse checkout with a sparse index": {
			before: func(r *rig) { r.write("shop/far/off/x.txt", "x\n"); r.write("shop/far/y.txt", "y\n"); r.commit("far") },
			work: func(r *rig) {
				r.git(r.copy, "sparse-checkout", "set", "--cone", "--sparse-index", "dir")
				r.edit("dir/c.txt", "two\n")
				r.edit("far/new.txt", "outside the patterns\n")
				r.do(os.Remove(r.at("dir/deep/d.txt")))
			},
		},
		"hidden from git": {leftOut: []string{"a.txt", "b.txt"}, work: func(r *rig) {
			r.git(r.copy, "update-index", "--assume-unchanged", "a.txt")
			r.git(r.copy, "update-index", "--skip-worktree", "b.txt", "run.sh")
			r.edit("a.txt", "a password for this computer\n")
			r.edit("b.txt", "hidden too\n")
			r.edit("dir/c.txt", "two\n")
		}},
		"hidden from git and deleted": {noWork: true, leftOut: []string{"a.txt"}, work: func(r *rig) {
			r.git(r.copy, "update-index", "--assume-unchanged", "a.txt")
			r.do(os.Remove(r.at("a.txt")))
		}},
		"a split index": {work: func(r *rig) {
			r.git(r.copy, "config", "core.splitIndex", "true")
			r.edit("a.txt", "two\n")
			r.git(r.copy, "add", "a.txt")
			r.edit("b.txt", "two\n")
		}},
		"no branch": {work: func(r *rig) { r.git(r.copy, "checkout", "-q", "--detach"); r.edit("a.txt", "two\n") }},
		"commits of its own": {work: func(r *rig) {
			r.edit("a.txt", "two\n")
			r.git(r.copy, "commit", "-q", "-am", "two")
			r.edit("a.txt", "three\n")
		}},
		"a rebase half way": {middle: "rebase", work: func(r *rig) {
			r.edit("a.txt", "mine\n")
			r.git(r.copy, "commit", "-q", "-am", "mine")
			r.write("shop/a.txt", "theirs\n")
			r.commit("theirs")
			if _, err := r.try(r.copy, "rebase", "main"); err == nil {
				r.t.Fatal("no conflict")
			}
			r.edit("new.txt", "new\n")
		}},
		"a merge with conflicts": {middle: "merge", work: func(r *rig) {
			r.edit("a.txt", "mine\n")
			r.git(r.copy, "rm", "-q", "gone.txt")
			r.git(r.copy, "commit", "-q", "-am", "mine")
			r.write("shop/a.txt", "theirs\n")
			r.write("shop/gone.txt", "changed\n")
			r.commit("theirs")
			_, _ = r.try(r.copy, "merge", "main")
			r.do(os.Remove(r.at("gone.txt")))
		}},
		"a repository where a conflict is": {middle: "merge", noWork: true, leftOut: []string{"a.txt/"}, work: func(r *rig) {
			r.edit("a.txt", "mine\n")
			r.git(r.copy, "commit", "-q", "-am", "mine")
			r.write("shop/a.txt", "theirs\n")
			r.commit("theirs")
			_, _ = r.try(r.copy, "merge", "main")
			r.do(os.Remove(r.at("a.txt")))
			r.git(r.root, "clone", "-q", "shop", r.at("a.txt"))
		}},
		"conflicts of a stash": {middle: "conflicts", work: func(r *rig) {
			r.edit("a.txt", "stashed\n")
			r.git(r.copy, "stash", "-q")
			r.edit("a.txt", "mine\n")
			r.git(r.copy, "commit", "-q", "-am", "mine")
			_, _ = r.try(r.copy, "stash", "pop")
		}},
		"a cherry-pick with conflicts": {middle: "cherry-pick", work: func(r *rig) {
			r.edit("a.txt", "mine\n")
			r.git(r.copy, "commit", "-q", "-am", "mine")
			r.write("shop/a.txt", "theirs\n")
			r.commit("theirs")
			_, _ = r.try(r.copy, "cherry-pick", "main")
		}},
		"a revert with conflicts": {middle: "revert", work: func(r *rig) {
			r.edit("a.txt", "2\n")
			r.git(r.copy, "commit", "-q", "-am", "2")
			r.edit("a.txt", "3\n")
			r.git(r.copy, "commit", "-q", "-am", "3")
			_, _ = r.try(r.copy, "revert", "HEAD~1")
		}},
		"a bisect":      {middle: "bisect", noWork: true, work: func(r *rig) { r.git(r.copy, "bisect", "start") }},
		".env, ignored": {noWork: true, work: func(r *rig) { r.edit(".env", "KEY=1\n"); r.edit("node_modules/x/i.js", "x"); r.edit("x.log", "x") }},
		".env, not ignored": {leftOut: []string{".env", "dir/.env.local"}, work: func(r *rig) {
			r.edit(".gitignore", "node_modules/\n")
			r.edit(".env", "KEY=1\n")
			r.edit("dir/.env.local", "KEY=1\n")
		}},
		".env, staged": {leftOut: []string{".env"}, work: func(r *rig) {
			r.edit(".env", "KEY=1\n")
			r.git(r.copy, "add", "-f", ".env")
			r.edit("a.txt", "two\n")
		}},
		".env, which the project has": {
			before: func(r *rig) {
				r.write("shop/.env", "KEY=\n")
				r.write("shop/.env.local", "KEY=\n")
				r.git(r.main, "add", "-f", ".env", ".env.local")
				r.commit("env")
			},
			work: func(r *rig) {
				r.edit(".env", "KEY=1\n")
				r.edit(".env.local", "KEY=1\n")
				r.git(r.copy, "add", "-f", ".env.local")
				r.edit("a.txt", "two\n")
			},
			leftOut: []string{".env", ".env.local"},
		},
		".env in a conflict": {
			before: func(r *rig) { r.write("shop/.env", "KEY=\n"); r.git(r.main, "add", "-f", ".env"); r.commit("env") },
			work: func(r *rig) {
				r.git(r.copy, "rm", "-q", ".env")
				r.git(r.copy, "commit", "-q", "-m", "no env")
				r.write("shop/.env", "KEY=\nOTHER=\n")
				r.commit("theirs")
				_, _ = r.try(r.copy, "cherry-pick", "main")
				r.edit(".env", "KEY=1\n")
				r.edit("a.txt", "two\n")
			},
			leftOut: []string{".env"},
			middle:  "cherry-pick",
		},
		"what the file sync keeps here": {
			options: SaveOptions{LeaveOut: keeps("customers/", "deep/customers/", "secrets.json.bak", "staged.bak", "a.txt", "node_modules/", "x.log")},
			work: func(r *rig) {
				for _, name := range []string{"customers/1.txt", "customers/in/2.txt", "deep/customers/3.txt", "deep/n.txt", "secrets.json.bak", "staged.bak",
					"a.txt", "b.txt", "node_modules/i.js", "x.log", ".lunafold-tmp-1", "dir/.lunafold-tmp-2"} {
					r.edit(name, "changed\n")
				}
				r.git(r.copy, "add", "staged.bak", "customers/1.txt", "a.txt", "dir/.lunafold-tmp-2")
				r.git(r.root, "clone", "-q", "shop", r.at("customers/repository"))
			},
			leftOut: []string{"a.txt", "customers/", "deep/customers/", "secrets.json.bak", "staged.bak"},
		},
		"what git ignores and the file sync has": {
			options: SaveOptions{LeaveOut: keeps("node_modules/", ".claude/cache/")},
			work: func(r *rig) {
				r.edit(".gitignore", ".env\nnode_modules/\n.claude/\n*.local.md\n")
				for _, name := range []string{".env", "node_modules/i.js", ".claude/plans/one.md", ".claude/cache/x", "dir/notes.local.md"} {
					r.edit(name, "x\n")
				}
				r.git(r.root, "clone", "-q", "shop", r.at(".claude/repository"))
				r.git(r.copy, "worktree", "add", "-q", "-b", "helper", ".claude/helper")
			},
			leftOut: []string{".claude/plans/one.md", ".claude/repository/", "dir/notes.local.md"},
		},
		"an ignored file, staged": {work: func(r *rig) { r.edit("x.log", "x"); r.git(r.copy, "add", "-f", "x.log") }},
		"a large file that the caller refuses": {options: SaveOptions{LeaveOut: big}, leftOut: []string{"data.bin", "staged.bin"}, work: func(r *rig) {
			r.edit("data.bin", "")
			r.do(os.Truncate(r.at("data.bin"), 200<<20))
			r.edit("staged.bin", "small")
			r.git(r.copy, "add", "staged.bin")
			r.do(os.Truncate(r.at("staged.bin"), 200<<20))
			r.edit("a.txt", "two\n")
		}},
		"a file that may not be read": {leftOut: []string{"closed", "run.sh"}, work: func(r *rig) {
			if os.Getuid() == 0 {
				r.t.Skip("root reads every file")
			}
			for i := range 9 {
				r.edit(fmt.Sprintf("n%d", i), "n")
			}
			r.edit("closed", "x")
			r.do(os.Chmod(r.at("closed"), 0))
			r.edit("run.sh", "changed\n")
			r.do(os.Chmod(r.at("run.sh"), 0))
		}},
		"a folder that nobody can open": {leftOut: []string{"it's/closed/"}, work: func(r *rig) {
			if os.Getuid() == 0 {
				r.t.Skip("root opens every folder")
			}
			r.edit("it's/closed/data", "x")
			r.edit("a.txt", "two\n")
			r.do(os.Chmod(r.at("it's/closed"), 0))
			r.t.Cleanup(func() { _ = os.Chmod(r.at("it's/closed"), 0o755) })
		}},
		"a pipe where a file was": {leftOut: []string{"a.txt"}, work: func(r *rig) {
			r.do(os.Remove(r.at("a.txt")))
			r.do(exec.Command("mkfifo", r.at("a.txt")).Run())
			r.edit("b.txt", "two\n")
		}},
		"a file that is not in its encoding": {leftOut: []string{"app.strings"}, work: func(r *rig) {
			r.edit(".gitattributes", "*.strings working-tree-encoding=UTF-16\n*.rc working-tree-encoding=UTF-16LE-BOM\n")
			for _, name := range []string{"app.strings", "b.txt", "n1", "n2"} {
				r.edit(name, "two\n")
			}
			r.edit("good.rc", "\xff\xfea\x00\n\x00")
		}},
		"a filter that drops something": {leftOut: []string{"new.nb", "old.nb"}, work: func(r *rig) {
			r.git(r.copy, "config", "filter.strip.clean", "sed /result/d")
			r.git(r.copy, "config", "filter.strip.smudge", "cat")
			r.edit(".gitattributes", "*.nb filter=strip\n*.txt text eol=lf\n")
			r.edit("old.nb", "code\nresult 42\n")
			r.git(r.copy, "add", "old.nb")
			r.edit("new.nb", "code\nresult 42\n")
			r.edit("plain.nb", "code\n")
			r.do(os.Symlink("new.nb", r.at("link.nb")))
		}},
		"names that are rules for git": {work: func(r *rig) {
			for _, name := range []string{":!x", ":(top)x", ":/x", ":^x.log", "-n", "#x", "!x", "s*", "\"q\""} {
				r.edit(name, name)
			}
			r.git(r.copy, "add", "-f", "./:^x.log")
		}},
		"a program, new, where git shall not look at modes": {
			before: func(r *rig) { r.git(r.main, "config", "core.fileMode", "false") },
			work: func(r *rig) {
				r.edit("new.sh", "x\n")
				r.do(os.Chmod(r.at("new.sh"), 0o755))
				r.edit("run.sh", "changed\n")
				r.do(os.Chmod(r.at("run.sh"), 0o755))
			},
		},
		"links, where the project comes from a disk without": {
			before: func(r *rig) { r.git(r.main, "config", "core.symlinks", "false") },
			work: func(r *rig) {
				r.do(os.Symlink("a.txt", r.at("new link")))
				r.do(os.Remove(r.at("b.txt")))
				r.do(os.Symlink("dir", r.at("b.txt")))
			},
		},
		"a read-only file": {work: func(r *rig) {
			r.edit("a.txt", "two\n")
			r.do(os.Chmod(r.at("a.txt"), 0o444))
			r.edit("ro", "ro")
			r.do(os.Chmod(r.at("ro"), 0o444))
		}},
		"a name that git does not take": {leftOut: []string{"dir/git~1"}, work: func(r *rig) { r.edit("dir/git~1", "x"); r.edit("n", "n") }},
		"a repository inside": {leftOut: []string{"inner/"}, work: func(r *rig) {
			r.git(r.root, "clone", "-q", "shop", r.at("inner"))
			r.edit("a.txt", "two\n")
		}},
		"a repository inside, staged": {noWork: true, leftOut: []string{"inner/"}, work: func(r *rig) {
			r.git(r.root, "clone", "-q", "shop", r.at("inner"))
			r.git(r.copy, "-c", "advice.addEmbeddedRepo=false", "add", "inner")
		}},
		"a repository where a file was": {noWork: true, leftOut: []string{"a.txt/"}, work: func(r *rig) {
			r.do(os.Remove(r.at("a.txt")))
			r.git(r.root, "clone", "-q", "shop", r.at("a.txt"))
		}},
		"worktrees inside": {noWork: true, leftOut: []string{"work/helper/"}, work: func(r *rig) {
			for _, name := range []string{"helper", "done"} {
				r.git(r.copy, "worktree", "add", "-q", "-b", name, "work/"+name)
				r.edit("work/"+name+"/a.txt", "of the helper\n")
			}
			r.git(r.at("work/done"), "commit", "-q", "-am", "its branch has it")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			if c.before != nil {
				c.before(r)
			}
			r.begin()
			if c.work != nil {
				c.work(r)
			}
			saved := r.roundTrip(c.options)
			if !slices.Equal(saved.LeftOut, c.leftOut) {
				t.Errorf("LeftOut = %q, want %q", saved.LeftOut, c.leftOut)
			}
			if saved.InTheMiddleOf != c.middle {
				t.Errorf("InTheMiddleOf = %q, want %q", saved.InTheMiddleOf, c.middle)
			}
			if !saved.Changed || (saved.Commit == saved.Head) != c.noWork {
				t.Errorf("saved %+v, want no work: %t", saved, c.noWork)
			}
		})
	}
}

func TestSaveOfTheProjectsOwnFolder(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t)
	r.copy = r.main
	r.edit("a.txt", "two\n")
	if saved := r.roundTrip(SaveOptions{}); saved.Branch != "main" || saved.LeftOut != nil {
		t.Errorf("saved %+v", saved)
	}
}

func TestSaveInAReftable(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t, "--ref-format=reftable").begin()
	r.edit("a.txt", "mine\n")
	r.git(r.copy, "commit", "-q", "-am", "mine")
	r.edit("b.txt", "two\n")
	before := r.files(r.copy)
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	if saved.Head != r.git(r.copy, "rev-parse", "HEAD") || saved.Branch != "fix" || !maps.Equal(before, r.files(r.copy)) {
		t.Errorf("saved %+v", saved)
	}
	if head, logged, err := FolderHead(context.Background(), r.run, r.copy); head != saved.Head || !logged || err != nil {
		t.Errorf("FolderHead = %s, %t, %v", head, logged, err)
	}
	if again, err := r.save(r.run, SaveOptions{}); err != nil || again.Changed {
		t.Errorf("again: %+v, %v", again, err)
	}
	dir := r.other(saved.Head)
	r.do(Put(context.Background(), r.run, dir, saved.Commit, nil))
	if got := r.files(dir); !maps.Equal(got, before) {
		t.Errorf("after Put: %v", got)
	}
}

// With a disk that ignores case, git takes the old name for the new one.
func TestSaveAfterARenameOnlyInCase(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	r.do(os.Rename(r.at("b.txt"), r.at("B.txt")))
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	names := strings.Fields(r.git(r.main, "ls-tree", "--name-only", saved.Commit))
	folds := r.git(r.main, "config", "--default", "false", "core.ignorecase") == "true"
	if slices.Contains(names, "b.txt") != folds || slices.Contains(names, "B.txt") == folds {
		t.Errorf("ignorecase %t: %v", folds, names)
	}
	// A commit of a machine that keeps them apart can come here.
	blob := r.git(r.main, "rev-parse", "HEAD:b.txt")
	r.git(r.main, "update-index", "--force-remove", "b.txt")
	r.git(r.main, "update-index", "--add", "--cacheinfo", "100644,"+blob+",B.txt")
	commit := r.git(r.main, "commit-tree", r.git(r.main, "write-tree"), "-p", saved.Head, "-m", "case")
	r.git(r.main, "reset", "-q")
	dir := r.other(saved.Head)
	r.do(Put(context.Background(), r.run, dir, commit, nil))
	if files := r.files(dir); files["B.txt"] == "" || files["b.txt"] != "" {
		t.Errorf("after Put: %v", slices.Sorted(maps.Keys(files)))
	}
}

func TestSaveLooksIntoRepositoriesInside(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t)
	r.git(r.root, "clone", "-q", "shop", "lib")
	r.git(r.main, "submodule", "--quiet", "add", filepath.Join(r.root, "lib"), "lib")
	r.git(r.main, "config", "-f", ".gitmodules", "submodule.lib.ignore", "all") // git says nothing about it
	r.commit("submodule")
	r.begin()
	expect := func(when string, leftOut []string, work bool) {
		t.Helper()
		saved := r.roundTrip(SaveOptions{Ref: saveRef})
		if !slices.Equal(saved.LeftOut, leftOut) || (saved.Commit != saved.Head) != work {
			t.Errorf("%s: %+v", when, saved)
		}
		r.git(r.main, "update-ref", "-d", saveRef)
	}
	expect("never fetched", nil, false)
	r.edit("lib/lost.txt", "git does not look here\n")
	expect("files without a repository", []string{"lib/"}, false)
	r.do(os.Remove(r.at("lib/lost.txt")))
	r.git(r.copy, "submodule", "--quiet", "update", "--init")
	expect("as committed", nil, false)
	r.edit("lib/a.txt", "changed\n")
	expect("changed inside", []string{"lib/"}, false)
	r.git(r.at("lib"), "commit", "-q", "-am", "inside")
	expect("a commit inside", []string{"lib/"}, false)
	r.git(r.copy, "update-index", "--cacheinfo", "160000,"+r.git(r.at("lib"), "rev-parse", "HEAD")+",lib")
	r.edit("a.txt", "two\n")
	expect("its commit staged", []string{"lib/"}, true)
	r.git(r.copy, "rm", "-q", "-f", "lib")
	expect("taken out", nil, true)
	r.do(os.Symlink("dir", r.at("lib")))
	expect("a link in its place", nil, true)
}

func TestSaveSaysWhereTheFolderIs(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	one := r.git(r.copy, "rev-parse", "HEAD")
	r.write("shop/a.txt", "of another machine\n")
	r.commit("two")
	two := r.git(r.main, "rev-parse", "HEAD")
	r.edit("b.txt", "work\n")

	check := func(when string) {
		t.Helper()
		if head, logged, err := FolderHead(context.Background(), r.run, r.copy); head != one || !logged || err != nil {
			t.Errorf("%s: FolderHead = %s, %t, %v", when, head, logged, err)
		}
		saved, err := r.save(r.run, SaveOptions{})
		if err != nil || saved.Head != one || saved.Branch != "fix" {
			t.Fatalf("%s: %+v, %v", when, saved, err)
		}
		if names := r.git(r.main, "diff", "--name-only", saved.Head, saved.Commit); names != "b.txt" {
			t.Errorf("%s: the work is %q", when, names)
		}
	}
	check("as it was made")
	branch := filepath.Join(r.main, ".git", "refs", "heads", "fix")
	r.write(branch, two+"\n")
	check("the branch moved")
	r.write(branch, strings.Repeat("12", len(two)/2)+"\n")
	check("the branch names a commit that is not here")
	r.do(os.Remove(branch))
	check("the branch is gone")

	r.write(branch, two+"\n")
	r.do(os.Truncate(filepath.Join(r.git(r.copy, "rev-parse", "--absolute-git-dir"), "logs", "HEAD"), 0))
	if head, logged, err := FolderHead(context.Background(), r.run, r.copy); head != two || logged || err != nil {
		t.Errorf("without a log: FolderHead = %s, %t, %v", head, logged, err)
	}
	if saved, err := r.save(r.run, SaveOptions{Head: one[:12]}); err != nil || saved.Head != one {
		t.Errorf("with the head of the caller: %+v, %v", saved, err)
	}
}

func TestSaveWithoutACommitOrAName(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.git(r.root, "init", "-q", "empty")
	r.write("empty/a", "a")
	if _, err := r.save(r.run, SaveOptions{Dir: filepath.Join(r.root, "empty")}); !errors.Is(err, ErrNoCommit) {
		t.Errorf("a folder without a commit: %v", err)
	}
	if _, err := r.save(r.run, SaveOptions{Dir: filepath.Join(r.main, "dir")}); err == nil {
		t.Error("a folder below the top was saved")
	}
	for _, ref := range []string{"refs/heads/main", "HEAD", "-d"} {
		if _, err := r.save(r.run, SaveOptions{Dir: r.main, Ref: ref}); err == nil {
			t.Errorf("Save wrote %s", ref)
		}
	}

	r.write("shop/a.txt", "two\n")
	now := time.Date(2026, 12, 24, 5, 6, 7, 0, time.FixedZone("", 3600))
	saved, err := r.save(r.run, SaveOptions{Dir: r.main, Now: now, Message: "Größe\n"})
	r.do(err)
	const format = "--format=%an <%ae> %cn %aI %cI %B"
	if got := r.git(r.main, "log", "-1", format, saved.Commit); got != "Ann <ann@example.com> Ann 2026-12-24T05:06:07+01:00 2026-12-24T05:06:07+01:00 Größe\n" {
		t.Errorf("the commit says %q", got)
	}
	r.write("gitconfig", "[user]\n\tuseConfigOnly = true\n")
	r.write("shop/a.txt", "three\n")
	saved, err = r.save(r.run, SaveOptions{Dir: r.main, Now: now})
	r.do(err)
	if got := r.git(r.main, "log", "-1", "--format=%an <%ae> %cn", saved.Commit); got != "Lunafold <lunafold@localhost> Lunafold" {
		t.Errorf("without a name the commit says %q", got)
	}
}

// Hooks and logs of the owner: none runs, none is written.
func TestSaveAndPutRunNoHook(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	ran := filepath.Join(r.root, "ran")
	for _, hook := range []string{"post-index-change", "reference-transaction", "post-checkout", "pre-commit"} {
		p := filepath.Join(r.main, ".git", "hooks", hook)
		r.write(p, "#!/bin/sh\necho "+hook+" >>'"+ran+"'\n")
		r.do(os.Chmod(p, 0o755))
		r.git(r.main, "config", "hook.a=b."+hook+".command", "echo config >>'"+ran+"'; :")
		r.git(r.main, "config", "hook.a=b."+hook+".event", hook)
	}
	r.edit("a.txt", "two\n")
	r.edit("n", "n")
	config, err := os.OpenFile(filepath.Join(r.main, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	r.do(err)
	_, err = config.WriteString("[hook \"odd\xff\"]\n\tcommand = echo odd >>'" + ran + "'; :\n\tevent = post-index-change\n\tevent = reference-transaction\n")
	r.do(errors.Join(err, config.Close()))
	r.env = append(r.env, "LC_ALL=en_US.UTF-8") // where git does not find a name that is no text
	r.git(r.main, "config", "core.logAllRefUpdates", "always")
	r.git(r.main, "config", "core.fsmonitor", "echo fsmonitor >>'"+ran+"'; :")
	before := r.state(r.copy)
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	r.same("Save", before, r.state(r.copy))
	r.git(r.main, "-c", "core.hooksPath=/dev/null", "config", "--unset", "core.fsmonitor")
	f, err := open(context.Background(), r.run, r.main)
	r.do(err)
	dir := filepath.Join(r.root, "other")
	_, err = f.git(context.Background(), "", "worktree", "add", "-q", "--detach", dir, saved.Head)
	r.do(err)
	r.do(Put(context.Background(), r.run, dir, saved.Commit, nil))
	if text, err := os.ReadFile(ran); err == nil {
		t.Errorf("ran: %s", text)
	}
}

// ---------------------------------------------------------------------------------------------
// Cuts, a gc and a session that writes meanwhile
// ---------------------------------------------------------------------------------------------

var errCut = errors.New("cut")

// cutAt ends everything at one call of git: before it, after it, or while it runs, as when the machine loses its power.
// calls counts them.
func (r *rig) cutAt(n int, how string, calls *int) Git {
	return func(ctx context.Context, run Run) ([]byte, error) {
		*calls++
		if *calls > n {
			return nil, errCut
		}
		if *calls < n || how == "before" {
			if *calls == n {
				return nil, errCut
			}
			return r.run(ctx, run)
		}
		if how == "after" {
			_, _ = r.run(ctx, run)
			return nil, errCut
		}
		cmd := exec.Command("git", run.Args...)
		cmd.Dir, cmd.Env, cmd.Stdin = run.Dir, environment(slices.Concat(r.env, run.Env)), strings.NewReader(string(run.Stdin))
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		time.Sleep(time.Duration(n%5) * time.Millisecond)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errCut
	}
}

// severalKinds is work of every kind that a cut can leave half done.
func (r *rig) severalKinds() {
	r.edit("a.txt", "two\n")
	r.git(r.copy, "add", "a.txt")
	r.edit("a.txt", "three\n")
	r.do(os.RemoveAll(r.at("dir")))
	r.edit("dir", "a file now\n")
	r.do(os.Remove(r.at("gone.txt")))
	r.edit("gone.txt/in/it", "a folder now\n")
	r.do(os.Chmod(r.at("run.sh"), 0o644))
	r.do(os.Remove(r.at("link")))
	r.do(os.Symlink("b.txt", r.at("link")))
	for i := range 20 {
		r.edit(fmt.Sprintf("new/%d.txt", i), strings.Repeat(fmt.Sprint(i), 5000))
	}
	r.edit(".env", "KEY=1\n")
	r.git(r.copy, "add", "-f", ".env")
}

func TestSaveCutAtEveryGitCall(t *testing.T) {
	skipOnWindows(t)
	for _, how := range []string{"before", "after", "while"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			r := newRig(t).begin()
			r.severalKinds()
			index := filepath.Join(r.root, "state.index")
			before := r.state(r.copy)
			for n := 1; ; n++ {
				ref := fmt.Sprintf("refs/lunafold/work/%d", n)
				calls := 0
				_, err := r.save(r.cutAt(n, how, &calls), SaveOptions{Ref: ref, Index: index})
				if calls < n {
					r.do(err)
					break // it needed no more calls
				}
				if !errors.Is(err, errCut) {
					t.Fatalf("call %d: %v", n, err)
				}
				if lock := filepath.Join(r.main, ".git", ref+".lock"); exists(lock) {
					old := time.Now().Add(-time.Minute) // the next save comes later, or after the machine started again
					r.do(os.Chtimes(lock, old, old))
				}
				if id, err := r.try(r.main, "rev-parse", "-q", "--verify", ref); err == nil {
					r.git(r.main, "rev-list", "--objects", "--quiet", id) // a ref that is there names a whole commit
				}
				saved, err := r.save(r.run, SaveOptions{Ref: ref, Index: index})
				if err != nil {
					t.Fatalf("call %d: the next save: %v", n, err)
				}
				if id := r.git(r.main, "rev-parse", ref); id != saved.Commit || !slices.Equal(saved.LeftOut, []string{".env"}) {
					t.Errorf("call %d: the ref names %s, saved %+v", n, id, saved)
				}
				if n == 1 {
					r.putAndCompare(saved, r.work(r.copy, saved.LeftOut))
				}
			}
			r.same("a cut save", before, r.state(r.copy))
			if exists(index) || exists(index+".lock") {
				t.Error("the private index stayed")
			}
		})
	}
}

func TestPutCutAtEveryGitCall(t *testing.T) {
	skipOnWindows(t)
	for _, how := range []string{"before", "after", "while"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			r := newRig(t).begin()
			r.severalKinds()
			r.edit("x.log", "ignored, but staged\n")
			r.git(r.copy, "add", "-f", "x.log")
			saved, err := r.save(r.run, SaveOptions{})
			r.do(err)
			want := r.work(r.copy, saved.LeftOut)
			r.edit("a.txt", "four\n") // the session goes on, and there is a newer save
			r.do(os.Remove(r.at("new/3.txt")))
			r.do(os.Remove(r.at("dir")))
			r.git(r.copy, "checkout", "-q", "--", "dir")
			r.edit("new/3.txt/late.txt", "late\n")
			r.git(r.copy, "rm", "-q", "--cached", "x.log")
			r.edit("y.log", "ignored, but staged\n")
			r.git(r.copy, "add", "-f", "y.log")
			newer, err := r.save(r.run, SaveOptions{Ref: saveRef + "-newer"})
			r.do(err)
			for n := 1; ; n++ {
				dir := r.other(saved.Head)
				part, project, calls := r.gitPart(dir), r.files(dir), 0
				err := Put(context.Background(), r.cutAt(n, how, &calls), dir, saved.Commit, nil)
				if calls < n {
					r.do(err)
					break
				}
				if !errors.Is(err, errCut) {
					t.Fatalf("call %d: %v", n, err)
				}
				if n%4 == 1 {
					if err := Put(context.Background(), r.run, dir, newer.Commit, nil); err != nil {
						t.Fatalf("call %d: Put of a newer save: %v", n, err)
					}
					r.compare(dir, part, newer, r.work(r.copy, newer.LeftOut))
					continue
				}
				if n%4 == 3 { // as when the session has nothing left that is not committed
					if err := Put(context.Background(), r.run, dir, saved.Head, nil); err != nil {
						t.Fatalf("call %d: Put of no work: %v", n, err)
					}
					if got := r.files(dir); !maps.Equal(got, project) || r.git(dir, "status", "--porcelain") != "" {
						t.Errorf("call %d: after a Put of no work: %v", n, r.git(dir, "status", "--porcelain"))
					}
					continue
				}
				if err := Put(context.Background(), r.run, dir, saved.Commit, nil); err != nil {
					t.Fatalf("call %d: the next Put: %v", n, err)
				}
				if n%8 != 0 {
					r.compareFiles(dir, part, saved, want)
					continue
				}
				if err := Put(context.Background(), r.run, dir, saved.Commit, nil); err != nil { // its caller can be cut too
					t.Fatalf("call %d: the third Put: %v", n, err)
				}
				r.compare(dir, part, saved, want)
			}
		})
	}
}

// A git that is killed in the middle of the files, at each of them in turn: the filter kills the git that runs it.
func TestKilledBetweenTwoFiles(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t)
	flag := filepath.Join(r.root, "flag")
	kill := filepath.Join(r.root, "kill.sh")
	r.write(kill, "if [ \"$(cat '"+flag+"' 2>/dev/null)\" = \"$1 $2\" ]; then rm '"+flag+"'; kill -9 $PPID; exit 1; fi\nexec cat\n")
	r.git(r.main, "config", "filter.kill.clean", "exec sh '"+kill+"' clean %f")
	r.git(r.main, "config", "filter.kill.smudge", "exec sh '"+kill+"' smudge %f")
	r.write("shop/.gitattributes", "*.k filter=kill\n")
	r.write("shop/0.k", "0\n")
	r.write("shop/d/1.k", "1\n")
	r.commit("filter")
	r.begin()
	r.edit("0.k", "zero\n")
	r.edit("d/1.k", "one\n")
	r.edit("d/2.k", "two\n")
	r.edit("a.txt", "two\n")
	r.edit("z.k", "z\n")
	r.do(os.RemoveAll(r.at("dir")))
	names := []string{"0.k", "d/1.k", "d/2.k", "z.k"}
	before := r.state(r.copy)
	index := filepath.Join(r.root, "state.index")
	saved := r.roundTrip(SaveOptions{Index: index})
	for i, name := range names { // it takes the file at the next try
		r.write(flag, "clean "+name)
		again, err := r.save(r.run, SaveOptions{Index: index, Ref: fmt.Sprintf("%s-%d", saveRef, i)})
		if err != nil || exists(flag) || again.LeftOut != nil || r.git(r.main, "rev-parse", again.Commit+"^{tree}") != r.git(r.main, "rev-parse", saved.Commit+"^{tree}") {
			t.Fatalf("killed at %s: %+v, %v", name, again, err)
		}
	}
	r.same("a killed save", before, r.state(r.copy))
	want := r.work(r.copy, nil)
	for _, name := range names {
		dir := r.other(saved.Head)
		part := r.gitPart(dir)
		r.write(flag, "smudge "+name)
		if err := Put(context.Background(), r.run, dir, saved.Commit, nil); err == nil || exists(flag) {
			t.Fatalf("killed at %s: %v", name, err)
		}
		if maps.Equal(r.files(dir), want) {
			t.Errorf("killed at %s: all was there", name)
		}
		// Something that is not of this work still counts.
		mine := filepath.Join(dir, "b.txt")
		r.write(mine, "of the owner\n")
		if err := Put(context.Background(), r.run, dir, saved.Commit, nil); err == nil {
			t.Errorf("killed at %s: Put went over an own change", name)
		}
		r.write(mine, "1\n2\n3\n4\n5\n")
		r.write(filepath.Join(r.git(dir, "rev-parse", "--absolute-git-dir"), "index.lock"), "") // of the git that was killed
		if err := Put(context.Background(), r.run, dir, saved.Commit, nil); err != nil {
			t.Fatalf("killed at %s: the next Put: %v", name, err)
		}
		r.compare(dir, part, saved, want)
	}
}

func TestSaveDuringAGitGC(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	r.severalKinds()
	before := r.files(r.copy)
	for n := 1; ; n++ {
		calls := 0
		ref := fmt.Sprintf("refs/lunafold/work/gc-%d", n)
		saved, err := r.save(func(ctx context.Context, run Run) ([]byte, error) {
			if calls++; calls == n {
				r.git(r.main, "gc", "-q", "--prune=now")
			}
			return r.run(ctx, run)
		}, SaveOptions{Ref: ref})
		if err != nil {
			t.Fatalf("a gc before call %d: %v", n, err)
		}
		if calls < n {
			break
		}
		r.git(r.main, "rev-list", "--objects", "--quiet", ref)
		if n%4 == 0 {
			r.putAndCompare(saved, r.work(r.copy, saved.LeftOut))
		}
		r.git(r.main, "update-ref", "-d", ref) // so the next one has to write its objects again
		_, _ = r.try(r.main, "update-ref", "-d", saveRef+"-there")
	}
	if !maps.Equal(before, r.files(r.copy)) {
		t.Error("files changed")
	}
}

// Where git cannot write, as on a full disk, the save fails as a whole: no file is called left out.
func TestSaveWhereGitCannotWrite(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	r := newRig(t).begin()
	r.edit("a.txt", "two\n")
	r.edit("n", "n")
	mode := func(m fs.FileMode) {
		r.do(filepath.WalkDir(filepath.Join(r.main, ".git", "objects"), func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				err = os.Chmod(p, m)
			}
			return err
		}))
	}
	before := r.state(r.copy)
	mode(0o555)
	saved, err := r.save(r.run, SaveOptions{})
	mode(0o755)
	if err == nil || saved.LeftOut != nil {
		t.Errorf("saved %+v, %v", saved, err)
	}
	r.same("a failed save", before, r.state(r.copy))
	r.roundTrip(SaveOptions{})
}

// What the session does between two calls of git: the save has the last state, or a later one has it.
func TestSaveWhileTheSessionWrites(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	for i := range 6 {
		r.edit(fmt.Sprintf("n%d", i), "new\n")
	}
	r.edit("a.txt", "two\n")
	during := func(command string, do func()) Saved {
		t.Helper()
		done := false
		saved, err := r.save(func(ctx context.Context, run Run) ([]byte, error) {
			if !done && command != "" && strings.Contains(strings.Join(run.Args, " "), command) {
				done = true
				do()
			}
			return r.run(ctx, run)
		}, SaveOptions{})
		if err != nil {
			t.Fatalf("during %s: %v", command, err)
		}
		if !done && command != "" {
			t.Fatalf("no git %s", command)
		}
		return saved
	}
	show := func(s Saved, name string) string {
		out, _ := r.try(r.main, "show", s.Commit+":"+name)
		return out
	}
	s := during("update-index --add", func() { r.do(os.Remove(r.at("n0"))); r.do(os.Remove(r.at("b.txt"))); r.edit("a.txt", "three\n") })
	if names := r.git(r.main, "ls-tree", "--name-only", s.Commit); strings.Contains(names, "n0") || strings.Contains(names, "b.txt") || !strings.Contains(names, "n5") || s.LeftOut != nil {
		t.Errorf("files that went: %+v\n%s", s, names)
	}
	if got := show(s, "a.txt"); got != "three" {
		t.Errorf("a file that changed: %q", got)
	}
	r.edit("n1", "newer\n")
	s = during("ls-files -z -o", func() { r.edit("late", "late\n"); r.edit("n1", "newest\n") })
	if show(s, "late") != "late" || show(s, "n1") != "newest" {
		t.Errorf("a file that came: %q, %q", show(s, "late"), show(s, "n1"))
	}
	r.edit("n2", "x\n")
	during("write-tree", func() { r.edit("n2", "after\n") })
	if s = during("", nil); show(s, "n2") != "after" {
		t.Errorf("the next save has %q", show(s, "n2"))
	}
}

// ---------------------------------------------------------------------------------------------
// What Put refuses
// ---------------------------------------------------------------------------------------------

func TestPutChangesNothingWhereItDoesNotFit(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	r.edit("a.txt", "two\n")
	r.edit("made/x.log", "ignored, but staged\n")
	r.edit("deep/er/n.txt", "new\n")
	r.do(os.RemoveAll(r.at("dir")))
	r.edit("dir", "a file now\n")
	r.git(r.copy, "add", "-f", "made/x.log")
	r.write("outside/n.txt", "outside\n")
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	want := r.work(r.copy, nil)

	for name, c := range map[string]struct {
		do   func(dir string)
		fits bool
	}{
		"another commit":                {do: func(dir string) { r.write(dir+"/b.txt", "x"); r.git(dir, "commit", "-q", "-am", "x") }},
		"an edit":                       {do: func(dir string) { r.write(dir+"/b.txt", "x") }},
		"an edit of a file of the work": {do: func(dir string) { r.write(dir+"/a.txt", "two\n") }},
		"an edit that is hidden": {do: func(dir string) {
			r.git(dir, "update-index", "--assume-unchanged", "b.txt")
			r.write(dir+"/b.txt", "x")
		}},
		"something staged": {do: func(dir string) {
			r.write(dir+"/b.txt", "x")
			r.git(dir, "add", "b.txt")
			r.write(dir+"/b.txt", "1\n2\n3\n4\n5\n")
		}},
		"a new file":                 {do: func(dir string) { r.write(dir+"/own", "x") }},
		"a file that is gone":        {do: func(dir string) { r.do(os.Remove(dir + "/b.txt")) }},
		"an ignored file in the way": {do: func(dir string) { r.write(dir+"/made/x.log", "other\n") }},
		"an ignored link in the way": {do: func(dir string) {
			r.do(os.Mkdir(dir+"/made", 0o755))
			r.do(os.Symlink("../../outside/n.txt", dir+"/made/x.log"))
		}},
		"an ignored link where a folder comes": {do: func(dir string) {
			r.write(r.main+"/.git/info/exclude", "/deep\n")
			r.do(os.Symlink(filepath.Join(r.root, "outside"), dir+"/deep"))
		}},
		"an ignored file in a folder that goes": {do: func(dir string) { r.write(dir+"/dir/x.log", "mine\n") }},
		"the same ignored file":                 {fits: true, do: func(dir string) { r.write(dir+"/made/x.log", "ignored, but staged\n") }},
		"an ignored file elsewhere":             {fits: true, do: func(dir string) { r.write(dir+"/y.log", "x"); r.write(dir+"/node_modules/i.js", "x") }},
		"only a new time":                       {fits: true, do: func(dir string) { now := time.Now().Add(time.Hour); r.do(os.Chtimes(dir+"/a.txt", now, now)) }},
	} {
		t.Run(name, func(t *testing.T) {
			_ = os.Remove(filepath.Join(r.main, ".git", "info", "exclude"))
			dir := r.other(saved.Head)
			c.do(dir)
			before := r.state(dir)
			err := Put(context.Background(), r.run, dir, saved.Commit, nil)
			if (err == nil) != c.fits {
				t.Fatalf("Put: %v", err)
			}
			if !c.fits {
				r.same("a refused Put", before, r.state(dir))
				return
			}
			got := r.files(dir)
			for name, text := range want {
				if got[name] != text {
					t.Errorf("%s is %q, want %q", name, got[name], text)
				}
			}
		})
	}
	if text := fileText(filepath.Join(r.root, "outside/n.txt")); text != "-outside\n" {
		t.Errorf("Put wrote outside: %q", text)
	}

	t.Run("a commit that is not whole", func(t *testing.T) {
		dir := r.other(saved.Head)
		before := r.state(dir)
		id := r.git(r.main, "rev-parse", saved.Commit+":a.txt")
		object := filepath.Join(r.main, ".git", "objects", id[:2], id[2:])
		r.do(os.Rename(object, filepath.Join(r.root, "object")))
		if err := Put(context.Background(), r.run, dir, saved.Commit, nil); err == nil {
			t.Error("Put took it")
		}
		r.same("a refused Put", before, r.state(dir))
		r.do(os.Rename(filepath.Join(r.root, "object"), object))
		r.do(Put(context.Background(), r.run, dir, saved.Commit, nil))
	})
	t.Run("a save without work", func(t *testing.T) {
		dir := r.other(saved.Head)
		before := r.state(dir)
		r.do(Put(context.Background(), r.run, dir, saved.Head, nil))
		r.same("a Put of no work", before, r.state(dir))
	})
}

// Git calls a file of the project changed right after it wrote it, when the file does not follow .gitattributes.
func TestPutWhereANewFolderIsNotClean(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t)
	for _, name := range []string{"x.odd", "y.odd", "z.odd"} {
		r.write("shop/"+name, "a\r\nb\r\n")
	}
	r.commit("line ends")
	r.write("shop/.gitattributes", "*.odd text eol=crlf\n")
	r.git(r.main, "add", ".gitattributes") // not the others: that would put them right
	r.git(r.main, "commit", "-q", "-m", "attributes")
	r.begin()
	r.edit("x.odd", "a\r\nb\r\nc\r\n")
	r.edit("a.txt", "two\n")
	r.do(os.Remove(r.at("y.odd")))
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	want := r.work(r.copy, nil)

	fresh := func() string {
		dir := r.other(saved.Head)
		for _, name := range []string{"x.odd", "y.odd", "z.odd"} { // else git trusts the time, and sees it only now and then
			now := time.Now().Add(-time.Hour)
			r.do(os.Chtimes(filepath.Join(dir, name), now, now))
		}
		if status := r.git(dir, "status", "--porcelain"); status == "" {
			t.Fatal("the folder is clean")
		}
		return dir
	}
	dir := fresh()
	for range 2 {
		r.do(Put(context.Background(), r.run, dir, saved.Commit, nil))
		if got := r.files(dir); !maps.Equal(got, want) {
			t.Errorf("after Put: %q, want %q", got, want)
		}
	}
	for _, name := range []string{"x.odd", "z.odd"} {
		dir = fresh()
		r.write(filepath.Join(dir, name), "own\r\n")
		before := r.state(dir)
		if err := Put(context.Background(), r.run, dir, saved.Commit, nil); err == nil {
			t.Errorf("Put went over an own %s", name)
		}
		r.same("a refused Put", before, r.state(dir))
	}
}

func TestPutIntoASparseFolder(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	r.edit("a.txt", "two\n")
	r.edit("dir/c.txt", "changed\n")
	r.do(os.Remove(r.at("dir/deep/d.txt")))
	r.edit("dir/new.txt", "new\n")
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	dir := r.other(saved.Head)
	r.git(dir, "sparse-checkout", "set", "--no-cone", "/*", "!/dir/", "!/b.txt")
	r.do(Put(context.Background(), r.run, dir, saved.Commit, nil))
	want := r.work(r.copy, nil)
	delete(want, "b.txt") // outside the patterns, and no change of the work
	if got := r.files(dir); !maps.Equal(got, want) {
		t.Errorf("after Put: %v\nwant %v", got, want)
	}
	there, err := r.save(r.run, SaveOptions{Dir: dir, Ref: saveRef + "-there"})
	r.do(err)
	if diff := r.git(r.main, "diff", "--name-status", saved.Commit, there.Commit); diff != "" {
		t.Errorf("a save after the Put differs: %s", diff)
	}
}

// ---------------------------------------------------------------------------------------------
// What a save costs
// ---------------------------------------------------------------------------------------------

func TestSaveWritesFewObjects(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	files := 2_000
	if n, err := strconv.Atoi(os.Getenv("WORK_FILES")); err == nil { // by hand: WORK_FILES=20000, and read the time with -v
		files = n
	}
	for i := range files {
		r.write(fmt.Sprintf("shop/src/%d/%d/f%d.txt", i%20, i%400, i), fmt.Sprintf("file %d\n", i))
	}
	r.commit("many")
	r.begin()
	for i := range 5 {
		r.edit(fmt.Sprintf("src/%d/%d/f%d.txt", i, i, i), "changed\n"+fmt.Sprint(i))
	}
	count := func() (n int) {
		_, _ = fmt.Sscanf(r.objects(), "count: %d", &n)
		return n
	}
	before, calls, began := count(), 0, time.Now()
	saved, err := r.save(func(ctx context.Context, run Run) ([]byte, error) { calls++; return r.run(ctx, run) }, SaveOptions{})
	took := time.Since(began)
	r.do(err)
	// 5 files, their folders one and two up, src, the top, the commit.
	if n := count() - before; n != 18 || !saved.Changed {
		t.Errorf("a save of 5 changed files wrote %d objects", n)
	}
	began = time.Now()
	saved, err = r.save(r.run, SaveOptions{})
	r.do(err)
	t.Logf("%d files, 5 changed: %v with %d calls of git; without a change %v", files, took, calls, time.Since(began))
	if saved.Changed || count()-before != 18 {
		t.Errorf("a save without a change: %+v", saved)
	}
}
