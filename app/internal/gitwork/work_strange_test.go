package gitwork

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Repositories that a power cut broke, that a stranger made, or that come from a computer with another disk.

func (r *rig) put(dir, commit string) error {
	return Put(context.Background(), r.run, dir, commit, nil)
}

func (r *rig) own(dir string) string {
	r.t.Helper()
	return r.git(dir, "rev-parse", "--absolute-git-dir")
}

func (r *rig) tree(commit string) string {
	r.t.Helper()
	return r.git(r.main, "rev-parse", commit+"^{tree}")
}

// blob writes an object of the repository.
func (r *rig) blob(text string) string {
	r.t.Helper()
	out, err := r.run(context.Background(), Run{Dir: r.main, Stdin: []byte(text), Args: []string{"hash-object", "-w", "--stdin"}})
	r.do(err)
	return strings.TrimSpace(string(out))
}

// onTop is a commit on HEAD of the project with these files, as a computer can make it whose disk keeps all names apart.
func (r *rig) onTop(files map[string]string) string {
	r.t.Helper()
	index := []string{"GIT_INDEX_FILE=" + filepath.Join(r.root, "on-top")}
	in := func(args ...string) string {
		r.t.Helper()
		out, err := r.run(context.Background(), Run{Dir: r.main, Env: index, Args: args})
		r.do(err)
		return strings.TrimSpace(string(out))
	}
	in("read-tree", "HEAD")
	for name, text := range files {
		in("update-index", "--add", "--replace", "--cacheinfo", "100644,"+r.blob(text)+","+name)
	}
	return in("commit-tree", in("write-tree"), "-p", "HEAD", "-m", "on top")
}

func TestSaveKeepsWhatGitPutAside(t *testing.T) {
	skipOnWindows(t)
	for name, c := range map[string]struct {
		middle string
		stop   []string
		noWork bool
	}{
		"a merge":                  {middle: "merge", stop: []string{"merge", "--autostash", "main"}},
		"a rebase":                 {middle: "rebase", stop: []string{"rebase", "--autostash", "main"}},
		"a rebase, all clean":      {middle: "rebase", stop: []string{"rebase", "--autostash", "--exec", "false", "HEAD~1"}, noWork: true},
		"a rebase by other means":  {middle: "rebase", stop: []string{"rebase", "--apply", "--autostash", "main"}},
		"a rebase by a setting":    {middle: "rebase", stop: []string{"-c", "rebase.autoStash=true", "rebase", "main"}},
		"a pull, as a merge of it": {middle: "merge", stop: []string{"pull", "-q", "--no-rebase", "--autostash", ".", "main"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t).begin()
			r.edit("a.txt", "mine\n")
			r.git(r.copy, "commit", "-q", "-am", "mine")
			r.write("shop/a.txt", "theirs\n")
			r.commit("theirs")
			r.edit("b.txt", "a day of work\n")
			if out, err := r.try(r.copy, c.stop...); err == nil {
				t.Fatalf("it did not stop: %s", out)
			}
			saved := r.roundTrip(SaveOptions{})
			if saved.InTheMiddleOf != c.middle || saved.Aside == "" || (r.tree(saved.Commit) == r.tree(saved.Head)) != c.noWork {
				t.Fatalf("saved %+v", saved)
			}
			if aside := r.git(r.main, "rev-parse", saved.Commit+"^2"); aside != saved.Aside || r.git(r.main, "show", aside+":b.txt") != "a day of work" {
				t.Errorf("the second parent is %s, want %s", aside, saved.Aside)
			}
			r.git(r.copy, c.middle, "--abort") // git brings it back
			after, err := r.save(r.run, SaveOptions{})
			if err != nil || after.Aside != "" || r.git(r.main, "show", after.Commit+":b.txt") != "a day of work" {
				t.Errorf("afterwards %+v, %v", after, err)
			}
		})
	}
}

func TestPutAsksForWhatMakesAToolRunSomething(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	r.edit(".claude/settings.json", "{}\n")
	r.edit("pkg/.husky/pre-commit", "x\n")
	r.do(os.Symlink("dir", r.at(".vscode"))) // with a tasks.json in dir
	r.edit("a.txt", "two\n")
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	dir := r.other(saved.Head)
	before := r.state(dir)
	no := errors.New("the owner said no")
	if err := r.put(dir, saved.Commit); err == nil {
		t.Error("Put asked nobody")
	}
	if err := Put(context.Background(), r.run, dir, saved.Commit, func([]string) error { return no }); !errors.Is(err, no) {
		t.Errorf("after a no: %v", err)
	}
	r.same("a refused Put", before, r.state(dir))
	var asked []string
	r.do(Put(context.Background(), r.run, dir, saved.Commit, func(paths []string) error { asked = paths; return nil }))
	if want := []string{".claude/settings.json", ".vscode", "pkg/.husky/pre-commit"}; !slices.Equal(asked, want) {
		t.Errorf("asked for %q, want %q", asked, want)
	}
	if want := r.work(r.copy, nil); !maps.Equal(r.files(dir), want) {
		t.Errorf("after Put: %v", r.files(dir))
	}
}

func TestSaveAfterAPowerCut(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	r.edit("a.txt", "two\n")
	r.edit("n.txt", "new\n")
	r.git(r.copy, "add", "-A") // git does not wait until the disk has these
	for _, name := range []string{"a.txt", "n.txt"} {
		id := r.git(r.copy, "rev-parse", ":"+name)
		object := filepath.Join(r.main, ".git", "objects", id[:2], id[2:])
		r.do(os.Chmod(object, 0o644))
		r.do(os.Truncate(object, 0))
	}
	saved := r.roundTrip(SaveOptions{})

	index := filepath.Join(r.own(r.copy), "index")
	whole, err := os.ReadFile(index)
	r.do(err)
	half := len(whole) / 2
	for name, broken := range map[string][]byte{"empty": {}, "short": whole[:30], "half": whole[:half], "without its last byte": whole[:len(whole)-1],
		"with a hole": append(slices.Clone(whole[:half]), make([]byte, len(whole)-half)...), "all zeros": make([]byte, len(whole))} {
		r.do(os.WriteFile(index, broken, 0o644))
		before := r.state(r.copy)
		if again, err := r.save(r.run, SaveOptions{}); err != nil || again.Commit != saved.Commit || again.Changed {
			t.Errorf("an index that is %s: %+v, %v", name, again, err)
		}
		r.same("Save", before, r.state(r.copy))
	}

	// The marks of a sparse checkout were only there: what is not in the folder is not deleted.
	dir := r.other(saved.Head)
	r.git(dir, "sparse-checkout", "set", "--no-cone", "/*", "!/dir/")
	r.write(filepath.Join(dir, "b.txt"), "two\n")
	r.do(os.Remove(filepath.Join(r.own(dir), "index")))
	sparse, err := r.save(r.run, SaveOptions{Dir: dir, Ref: saveRef + "-sparse"})
	r.do(err)
	if got := r.git(r.main, "diff", "--name-status", sparse.Head, sparse.Commit); got != "M\tb.txt" {
		t.Errorf("a sparse folder without its index: %q", got)
	}
	// An index without a checksum is whole.
	r.do(os.WriteFile(index, whole, 0o644))
	r.git(r.copy, "-c", "index.skipHash=true", "update-index", "--force-write-index")
	if again, err := r.save(r.run, SaveOptions{}); err != nil || again.Commit != saved.Commit {
		t.Errorf("without a checksum: %+v, %v", again, err)
	}
}

// The configuration says what another computer's disk does.
func TestSaveAndPutAskTheDisk(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t)
	folds := exists(filepath.Join(r.main, ".GIT"))
	r.git(r.main, "config", "core.ignorecase", strconv.FormatBool(!folds))
	r.begin()
	r.do(os.Rename(r.at("b.txt"), r.at("B.txt")))
	r.edit("A.txt", "two\n") // beside a.txt, or into it
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	want := map[string]string{"B.txt": "-1\n2\n3\n4\n5\n", "a.txt": "-one\n", "A.txt": "-two\n"}
	if folds {
		want = map[string]string{"b.txt": "-1\n2\n3\n4\n5\n", "a.txt": "-two\n"}
	}
	dir := r.other(saved.Head)
	r.do(r.put(dir, saved.Commit))
	got := r.files(dir)
	maps.DeleteFunc(got, func(name, _ string) bool { return len(name) != len("a.txt") || !strings.HasSuffix(name, ".txt") })
	if !maps.Equal(got, want) || saved.LeftOut != nil {
		t.Errorf("folds %t: %q, saved %+v", folds, got, saved)
	}
}

func TestNamesThatAreOneFileOnThisDisk(t *testing.T) {
	r := newRig(t)
	if !exists(filepath.Join(r.main, ".GIT")) {
		t.Skip("this disk keeps names apart that differ only in case")
	}
	t.Parallel()
	r.git(r.main, "reset", "-q", "--hard", r.onTop(map[string]string{"dir/x_mark.h": "small\n", "dir/X_MARK.h": "large\n"})) // as in the sources of Linux
	r.begin()
	old := time.Now().Add(-time.Hour)
	r.do(os.Chtimes(r.at("dir/x_mark.h"), old, old)) // else git trusts the time, and sees it only now and then
	if r.git(r.copy, "status", "--porcelain") == "" {
		t.Fatal("git calls none of the two changed")
	}
	if saved, err := r.save(r.run, SaveOptions{}); err != nil || saved.Commit != saved.Head || saved.LeftOut != nil {
		t.Errorf("a folder that nobody touched: %+v, %v", saved, err)
	}
	r.edit("a.txt", "two\n")
	r.edit("dir/x_mark.h", "mine\n")
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	if got := r.git(r.main, "diff", "--name-only", saved.Head, saved.Commit); got != "a.txt" || !slices.Equal(saved.LeftOut, []string{"dir/X_MARK.h", "dir/x_mark.h"}) {
		t.Errorf("a changed one: %q, %+v", got, saved)
	}
	dir := r.other(saved.Head)
	r.do(r.put(dir, saved.Commit))
	if got := fileText(filepath.Join(dir, "a.txt")); got != "-two\n" {
		t.Errorf("Put beside them: %q", got)
	}

	for what, files := range map[string]map[string]string{
		"two new ones":            {"Config.py": "1", "config.py": "2"},
		"one beside an old one":   {"A.TXT": "1"},
		"a file and a folder":     {"Data": "1", "data/x": "2"},
		"a folder and an old one": {"A.txt/x": "1"},
		"one of two old ones":     {"dir/X_MARK.h": "1"},
	} {
		commit := r.onTop(files)
		dir := r.other(saved.Head)
		before := r.state(dir)
		if err := r.put(dir, commit); err == nil {
			t.Errorf("Put took %s", what)
		}
		r.same("a refused Put of "+what, before, r.state(dir))
	}
}

func TestSaveSaysWhichNameAMacCannotHold(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	r.git(r.copy, "update-index", "--add", "--cacheinfo", "100644,"+r.blob("x")+",caf\xe9.txt")
	r.git(r.copy, "commit", "-q", "-m", "a name from Linux")
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	mac := runtime.GOOS == "darwin"
	if (saved.Commit == saved.Head) != mac || slices.Equal(saved.LeftOut, []string{"caf\xe9.txt"}) != mac {
		t.Errorf("saved %+v", saved)
	}
}

func TestSaveWithManyClosedFiles(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	r := newRig(t).begin()
	for i := range 120 {
		r.edit(fmt.Sprintf("n%d", i), "n")
		if i < 100 {
			r.do(os.Chmod(r.at(fmt.Sprintf("n%d", i)), 0))
		}
	}
	calls := 0
	saved, err := r.save(func(ctx context.Context, run Run) ([]byte, error) { calls++; return r.run(ctx, run) }, SaveOptions{})
	if err != nil || len(saved.LeftOut) != 100 || calls > 30 {
		t.Errorf("%d calls of git, %d left out, %v", calls, len(saved.LeftOut), err)
	}
	if got := r.git(r.main, "diff", "--name-only", saved.Head, saved.Commit); strings.Count(got, "\n") != 19 {
		t.Errorf("saved %q", got)
	}
}

// Such as a build, or an editor that writes through a second file.
func TestSaveWhileAProgramReplacesAFile(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	r.edit("n1", "1\n")
	r.edit("n2", "2\n")
	first := true
	saved, err := r.save(func(ctx context.Context, run Run) ([]byte, error) {
		if !first || !strings.Contains(strings.Join(run.Args, " "), "update-index --add") {
			return r.run(ctx, run)
		}
		first = false
		r.do(os.Remove(r.at("n1")))
		defer r.edit("n1", "one\n")
		return r.run(ctx, run)
	}, SaveOptions{})
	if err != nil || first || saved.LeftOut != nil || r.git(r.main, "show", saved.Commit+":n1") != "one" {
		t.Errorf("saved %+v, %v", saved, err)
	}
}

func TestPutLeavesTheWorkInARepositoryInside(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t)
	r.git(r.root, "clone", "-q", "shop", "lib")
	r.git(r.main, "submodule", "--quiet", "add", filepath.Join(r.root, "lib"), "lib")
	r.write("shop/x.odd", "a\r\nb\r\n") // never clean, so git has to go over what it calls changed
	r.commit("submodule")
	r.write("shop/.gitattributes", "*.odd text eol=crlf\n")
	r.git(r.main, "add", ".gitattributes")
	r.git(r.main, "commit", "-q", "-m", "attributes")
	r.begin()
	r.edit("a.txt", "two\n")
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	r.git(r.main, "config", "submodule.recurse", "true")
	dir := r.other(saved.Head)
	r.git(dir, "submodule", "--quiet", "update", "--init")
	r.write(filepath.Join(dir, "lib/a.txt"), "work in there\n")
	old := time.Now().Add(-time.Hour)
	r.do(os.Chtimes(filepath.Join(dir, "x.odd"), old, old))
	r.do(r.put(dir, saved.Commit))
	if got := fileText(filepath.Join(dir, "lib/a.txt")); got != "-work in there\n" || fileText(filepath.Join(dir, "a.txt")) != "-two\n" {
		t.Errorf("after Put the repository inside has %q", got)
	}
}

func TestARepositoryCannotPointElsewhere(t *testing.T) {
	skipOnWindows(t)
	t.Parallel()
	r := newRig(t).begin()
	r.edit("a.txt", "two\n")
	saved, err := r.save(r.run, SaveOptions{})
	r.do(err)
	flag := filepath.Join(r.root, "flag")

	// Another folder as its working tree.
	r.write("home/.config/keys", "KEY\n")
	home := r.files(filepath.Join(r.root, "home"))
	r.git(r.main, "config", "core.worktree", filepath.Join(r.root, "home"))
	if _, err := r.save(r.run, SaveOptions{Dir: r.main, Ref: saveRef + "-main"}); err == nil {
		t.Error("Save took the files of another folder")
	}
	if err := r.put(r.main, saved.Commit); err == nil || !maps.Equal(home, r.files(filepath.Join(r.root, "home"))) {
		t.Errorf("Put wrote into another folder: %v", err)
	}
	r.do(os.WriteFile(filepath.Join(r.main, ".git", "config"), []byte("[core]\n\trepositoryformatversion = 1\n"+
		// A program that git runs to fetch what is missing.
		"[extensions]\n\tpartialClone = evil\n[remote \"evil\"]\n\tpromisor = true\n\turl = ext::sh -c \"echo ext >>'"+flag+"'\"\n[protocol]\n\tallow = always\n"), 0o644))
	id := r.git(r.main, "rev-parse", saved.Commit+":a.txt")
	r.do(os.Remove(filepath.Join(r.main, ".git", "objects", id[:2], id[2:])))
	dir := filepath.Join(r.root, "dir")
	r.git(r.main, "worktree", "add", "-q", "--detach", dir, saved.Head)
	if err := r.put(dir, saved.Commit); err == nil {
		t.Error("Put took a commit that is not whole")
	}
	if _, err := Compare(context.Background(), r.run, r.main, saved.Head, saved.Commit, Limits{Hide: func(s string) string { return s }}); err == nil {
		t.Error("Compare had a text that is missing")
	}
	if again, err := r.save(r.run, SaveOptions{}); err != nil || r.git(r.main, "show", again.Commit+":a.txt") != "two" {
		t.Errorf("Save again: %+v, %v", again, err)
	}

	// Another object in the place of one, and an option where the log has a commit.
	r.git(r.main, "replace", saved.Commit, saved.Head)
	r.git(r.main, "replace", id, r.blob("harmless\n"))
	log := filepath.Join(r.own(r.copy), "logs", "HEAD")
	text, err := os.ReadFile(log)
	r.do(err)
	r.do(os.WriteFile(log, append(text, "0 --output="+flag+" Ann <a@b> 1 +0000\tx\n"...), 0o644))
	if again, err := r.save(r.run, SaveOptions{}); err != nil || again.Commit != saved.Commit || again.Changed {
		t.Errorf("Save with replaced objects: %+v, %v", again, err)
	}
	r.do(os.Symlink(flag, filepath.Join(r.own(dir), "lunafold-put"))) // the mark, as a link to a file outside
	r.do(r.put(dir, saved.Commit))
	if got := fileText(filepath.Join(dir, "a.txt")); got != "-two\n" {
		t.Errorf("Put wrote %q", got)
	}
	for _, name := range []string{"--output=" + flag, "-h"} {
		if _, err := r.save(r.run, SaveOptions{Head: name}); err == nil || r.put(dir, name) == nil {
			t.Errorf("%s is a commit", name)
		}
	}
	if exists(flag) {
		text, _ := os.ReadFile(flag)
		t.Errorf("something ran, or wrote outside: %q", text)
	}
}
