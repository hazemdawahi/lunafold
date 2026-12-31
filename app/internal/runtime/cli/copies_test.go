//go:build !windows

package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// copiesRig is a project of the real git, ~/dev/shop, in a home folder where Lunafold was never set up.
type copiesRig struct {
	*rig
	t *testing.T
}

func newCopiesRig(t *testing.T) *copiesRig {
	t.Helper()
	r := &copiesRig{newRig(t, false), t}
	home, err := filepath.EvalSymlinks(r.home) // on macOS the temporary folder is behind a link
	if err != nil {
		t.Fatal(err)
	}
	r.home = home
	r.write("dev/shop/a.txt", "a1\n")
	r.write("dev/shop/.gitignore", ".env\nnode_modules/\n")
	r.write("dev/shop/.lunafold/check.sh", "echo \"checking $LUNAFOLD_COPY\"\ntest ! -e broken # \x1b[2K\x1b[1A\n")
	r.write("dev/shop/.lunafold/copy.sh", "exit 0\n")
	r.git("dev/shop", "init", "-q", "-b", "main", ".")
	r.commit("dev/shop")
	t.Chdir(r.path("dev/shop"))
	return r
}

func (r *copiesRig) path(rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(r.home, rel)
}

func (r *copiesRig) write(rel, content string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(r.path(rel)), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.path(rel), []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// read gives "" for a file that is not there.
func (r *copiesRig) read(rel string) string {
	text, _ := os.ReadFile(r.path(rel))
	return string(text)
}

func (r *copiesRig) environ() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + r.home, "TMPDIR=" + os.TempDir(), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Sam", "GIT_AUTHOR_EMAIL=sam@example.invalid", "GIT_COMMITTER_NAME=Sam", "GIT_COMMITTER_EMAIL=sam@example.invalid"}
}

func (r *copiesRig) git(rel string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = r.path(rel), r.environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *copiesRig) commit(rel string) {
	r.t.Helper()
	r.git(rel, "add", "-A")
	r.git(rel, "commit", "-q", "-m", "work")
}

// call is `lunafold copies` as an agent runs it, or with a person at a terminal who gives that answer. It fails the test
// when the command ends with another status than want, or does not say all of words, on stdout or stderr.
func (r *copiesRig) call(want int, answer io.Reader, args string, words ...string) string {
	r.t.Helper()
	e, out, errOut := r.env("", append([]string{"copies"}, strings.Fields(args)...)...)
	e.Environ = append(r.environ(), "LUNAFOLD_TEST_HOOKS=1", contract.EnvAwake+"=all") // copies sleep in this version (launch.md)
	if answer != nil {
		e.Stdin, e.Interactive, e.Live = answer, true, true
	}
	code := Run(context.Background(), e)
	all := out.String() + errOut.String()
	if code != want {
		r.t.Fatalf("copies %s: status %d, want %d\n%s", args, code, want, all)
	}
	for _, w := range words {
		if !strings.Contains(all, w) {
			r.t.Errorf("copies %s does not say %q:\n%s", args, w, all)
		}
	}
	if strings.ContainsAny(all, "\x1b\x00") {
		r.t.Errorf("copies %s sends a control character to the terminal: %q", args, all)
	}
	return out.String()
}

// copy is one of the project's copies, as `list --json` has it.
func (r *copiesRig) copy(name string) contract.LocalCopy {
	r.t.Helper()
	var list contract.CopyList
	r.decode(r.call(0, nil, "list --json"), &list)
	for _, c := range list.Copies {
		if c.Name == name {
			return c
		}
	}
	r.t.Fatalf("no copy %q in %+v", name, list)
	return contract.LocalCopy{}
}

// decode takes one JSON value without unknown fields, and nothing beside it.
func (r *copiesRig) decode(text string, v any) {
	r.t.Helper()
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		r.t.Fatalf("%v in %s", err, text)
	}
	if _, err := d.Token(); err != io.EOF {
		r.t.Errorf("more than one value: %s", text)
	}
}

func TestCopiesForADay(t *testing.T) {
	r := newCopiesRig(t)
	r.call(0, nil, "", "no copies\n")
	r.write("dev/shop/b.txt", "not committed\n")
	r.write("dev/shop/node_modules/x/index.js", "x\n")

	r.call(0, nil, "make Fix login", "fix-login is at ~/dev/shop.copies/fix-login-", ", on the branch lunafold/fix-login. It merges into main.\n",
		"Not in it: 1 file not committed in ~/dev/shop\n", "Not in it: node_modules\n")
	fix := r.copy("fix-login")
	r.call(0, nil, "list", "fix-login has nothing new yet. ~/dev/shop.copies/fix-login-")
	r.write(fix.Path+"/login.txt", "in\n")
	r.call(0, nil, "", "fix-login has 1 file not committed. ~/dev/shop.copies/fix-login-")

	// The project's scripts are new here. An agent is only told why. A person sees the texts, and nothing in them hides.
	seen := []string{"Before fix-login goes into main:\n", "- The project's own check runs, which you did not see here yet\n",
		"  .lunafold/check.sh\n  | echo \"checking $LUNAFOLD_COPY\"\n  | test ! -e broken # \\x1b[2K\\x1b[1A\n", "  .lunafold/copy.sh\n  | exit 0\n"}
	r.call(3, nil, "merge fix-login", append(seen, "The owner answers in a terminal: `lunafold copies merge fix-login`\n")...)
	r.call(0, nil, "list", "fix-login waits for you: `lunafold copies merge fix-login` shows why. ~/dev/")
	r.call(3, strings.NewReader("n\n"), "merge fix-login", append(seen, "merge fix-login into main when it passes?", "for every copy of this project", "Nothing changed.")...)
	r.call(3, strings.NewReader(""), "merge fix-login")
	if r.read("dev/shop/login.txt") != "" {
		t.Fatal("it was merged without a yes")
	}
	r.call(0, strings.NewReader("y\n"), "merge fix-login", "Checking fix-login together with main. Its output: ~/.lunafold/state/copies/"+fix.CopyID+".log\n",
		"fix-login is merged into main. `lunafold copies undo fix-login` takes it back.\n")
	if r.read("dev/shop/login.txt") != "in\n" || r.read("dev/shop/b.txt") != "not committed\n" {
		t.Error("the project's folder does not have the work, or lost its own")
	}

	// From then on a copy whose check passes merges by itself.
	r.call(0, nil, "make Dark mode", "dark-mode is at")
	dark := r.copy("dark-mode")
	r.write(dark.Path+"/dark.txt", "d\n")
	r.call(0, nil, "check dark-mode", "dark-mode passed its check together with main.\n")
	r.call(0, nil, "list", "dark-mode passed its check. ~/dev/")
	r.call(0, nil, "merge dark-mode", "dark-mode is merged into main.")

	r.call(0, nil, "undo fix-login", "The merge of fix-login is taken back from main. The copy keeps its work.\n")
	if r.read("dev/shop/login.txt") != "" || r.read("dev/shop/dark.txt") != "d\n" || r.read(fix.Path+"/login.txt") != "in\n" {
		t.Error("undo took the wrong work, or the copy lost its own")
	}
	r.call(1, nil, "undo fix-login", "lunafold: Fix login has no merge on main that can be undone (invalid_state)\n")
	r.call(0, nil, "update fix-login", "fix-login has everything from main.\n")
	r.call(0, nil, "merge fix-login", "fix-login is merged into main.")

	r.call(0, nil, "keep dark-mode", "dark-mode has no folder any more, only its branch lunafold/dark-mode. `lunafold copies restore dark-mode` brings it back until ")
	r.call(0, nil, "discard fix-login", "fix-login is gone. `lunafold copies restore fix-login` brings it back until ")
	if r.read(fix.Path+"/a.txt") != "" || r.read(dark.Path+"/a.txt") != "" {
		t.Error("a folder is still there")
	}
	r.call(0, nil, "list", "fix-login is gone. ", "dark-mode has no folder any more")
	r.call(0, nil, "restore fix-login", "fix-login is back at ~/dev/shop.copies/fix-login-")
	if r.read(fix.Path+"/login.txt") != "in\n" {
		t.Error("it came back without its work")
	}
}

// What keeps a copy from its merge: the status is 3, and the words name the files and the way on.
func TestCopiesThatDoNotMerge(t *testing.T) {
	r := newCopiesRig(t)
	r.call(0, nil, "make Fix login")
	fix := r.copy("fix-login")
	r.write(fix.Path+"/broken", "x\n")
	r.call(3, strings.NewReader("y\n"), "merge fix-login", "fix-login failed its check: .lunafold/check.sh ended with 1.\n", "  | checking fix-login-check\n",
		"All of its output: ~/.lunafold/state/copies/"+fix.CopyID+".log\n")
	r.call(0, nil, "list", "fix-login failed its check. ~/dev/")

	r.git(fix.Path, "rm", "-q", "broken")
	r.write(fix.Path+"/a.txt", "from the copy\n")
	r.write("dev/shop/a.txt", "from the owner\n")
	r.call(3, nil, "merge fix-login", "These files are changed, or in the way, where main is checked out:\n  a.txt\nCommit them or put them away, then try again.\n")
	r.commit("dev/shop")
	main := r.git("dev/shop", "rev-parse", "HEAD")
	r.call(3, nil, "update fix-login", "fix-login and main do not fit together, so nothing is merged:\n  a.txt\nIn ~/dev/shop.copies/", "run `git merge "+main+"`, put that right and commit.")
	r.call(0, nil, "list", "fix-login does not fit together with main. ~/dev/")

	r.call(0, nil, "make Two")
	two := r.copy("two")
	r.write(two.Path+"/big test.txt", "t\n")
	r.write(two.Path+"/id_rsa", "in no commit\n")
	r.write(two.Path+"/Makefile", "all:\n")
	r.write(two.Path+"/conf.ini", "token = ghp_"+strings.Repeat("a1B2c3", 6)+"\n")
	r.write(two.Path+"/names.py", "from hub import hf_hub_download\n")
	out := r.call(3, nil, "merge two", "- It changes how the project is built\n  Makefile\n", "- It adds something shaped like a key, or changes a file for keys\n  conf.ini\n",
		"- These files are in no commit, so they are neither checked nor merged\n  id_rsa\n")
	if strings.Contains(out, "names.py") || strings.Contains(out, "- The project's own check") {
		t.Errorf("it names what does not wait:\n%s", out)
	}
	r.call(0, strings.NewReader("y\n"), "check two", "Is that all right? [y/N] ", "two passed its check together with main.\n")
	r.call(0, nil, "merge two", "two is merged into main.")
}

// The yes of a person is for what he saw: when the copy changed since, he is shown the new one and asked again.
func TestCopiesAskAgain(t *testing.T) {
	r := newCopiesRig(t)
	r.call(0, nil, "make Fix login")
	fix := r.copy("fix-login")
	r.write(fix.Path+"/login.txt", "in\n")
	asked := 0
	answers := readerFunc(func(p []byte) (int, error) {
		if asked++; asked == 1 {
			r.write(fix.Path+"/Makefile", "all:\n")
		}
		return copy(p, "y\n"), nil
	})
	out := r.call(0, answers, "merge fix-login", "fix-login is merged into main.")
	if first, second, ok := strings.Cut(out, "- It changes how the project is built\n  Makefile\n"); asked != 2 || !ok || strings.Count(first, "Before fix-login goes") != 2 ||
		strings.Contains(second, "Before") {
		t.Errorf("asked %d times:\n%s", asked, out)
	}
}

// A project without a copy.sh asks at every merge, and says what ends that.
func TestCopiesWithoutACopyScript(t *testing.T) {
	r := newCopiesRig(t)
	r.git("dev/shop", "rm", "-q", ".lunafold/copy.sh")
	r.commit("dev/shop")
	add := func(name string) {
		r.call(0, nil, "make "+name)
		r.write(r.copy(name).Path+"/"+name+".txt", "x\n")
	}
	add("one")
	r.call(0, strings.NewReader("y\n"), "merge one", "one is merged into main.")
	add("two")
	r.call(3, nil, "merge two", "If it uses none, add one that only says `exit 0`: then nobody asks this again\nNothing is merged.")
	r.write("dev/shop/.lunafold/copy.sh", "exit 0\n")
	r.commit("dev/shop")
	r.call(0, strings.NewReader("y\n"), "merge two", "two is merged into main.")
	add("three")
	r.call(0, nil, "merge three", "three is merged into main.")
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestCopiesAsJSON(t *testing.T) {
	r := newCopiesRig(t)
	one := func(want int, answer io.Reader, args string) (c contract.LocalCopy) {
		t.Helper()
		r.decode(r.call(want, answer, args+" --json"), &c)
		return c
	}
	fix := one(0, nil, "make Fix login")
	r.write(fix.Path+"/login.txt", "in\n")
	// With --json nobody is asked, also at a terminal.
	if c := one(3, strings.NewReader("y\n"), "merge fix-login"); c.State != contract.CopyStateReview || len(c.Review.Texts) != 2 || c.Check != nil {
		t.Errorf("the review: %+v", c)
	}
	r.call(0, strings.NewReader("y\n"), "merge fix-login")

	// A name counts in its project, or in a copy of it. An id counts anywhere.
	t.Chdir(fix.Path)
	if c := one(0, nil, "undo fix-login"); c.State != contract.CopyStateWorking || c.Merge == nil || c.Merge.Undone == nil {
		t.Errorf("the undo: %+v", c)
	}
	t.Chdir(r.home)
	r.call(1, nil, "undo fix-login", "is in no folder of a git repository (invalid_state)")
	if c := one(0, nil, "discard "+fix.CopyID); c.State != contract.CopyStateSaved {
		t.Errorf("the end: %+v", c)
	}
	var list contract.CopyList
	if r.decode(r.call(0, nil, "list --all --json"), &list); len(list.Copies) != 1 || list.Copies[0].CopyID != fix.CopyID {
		t.Errorf("every project's: %+v", list)
	}
	r.call(0, nil, "list --all", "fix-login is gone. `lunafold copies restore "+fix.CopyID+"` brings it back until ", " ("+fix.CopyID+" of ~/dev/shop)\n")
}

func TestCopiesUsage(t *testing.T) {
	r := newCopiesRig(t)
	for _, args := range []string{"merge", "make", "fix-login", "list x", "merge x --all", "merge x --yes"} {
		r.call(2, nil, args, "usage: lunafold copies ")
	}
	r.call(1, nil, "merge fix-login", "lunafold: no copy is called \"fix-login\" here: `lunafold copies` lists them\n")
	r.call(1, nil, "merge cpy_01ARZ3NDEKTSV4RRFFQ69G5FAV", "(not_found)")
	for _, args := range [][]string{{"help"}, {"help", "--all"}} {
		if _, _, help := r.run(t, "", args...); strings.Contains(help, "copies") {
			t.Errorf("%v names what is not switched on:\n%s", args, help)
		}
	}
	for text, want := range map[string]string{"a\tb é 世": "a\tb é 世", "a\x1b[2Kb\r": `a\x1b[2Kb\r`, "a\u202eb\u200b\u00a0": `a\u202eb\u200b\u00a0`, "\xff�\n": `\xff�\n`} {
		if got := visible(text); got != want {
			t.Errorf("%q is shown as %q, want %q", text, got, want)
		}
	}
}
