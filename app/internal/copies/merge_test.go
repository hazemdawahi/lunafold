//go:build unix

package copies

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// withScripts commits a check.sh and a copy.sh to the project, which the owner has seen already.
func (r *rig) withScripts(check, copyScript string) {
	r.t.Helper()
	r.write("shop/"+contract.CopyCheckScript, check)
	r.write("shop/"+contract.CopyCopyScript, copyScript)
	r.commit(r.dir, "scripts")
	p, err := r.e.projectAt(ctx, r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.e.approve(ctx, p, scripts{check, copyScript}); err != nil {
		r.t.Fatal(err)
	}
}

// vars is the beginning of a script that knows the rig: OUT is a file beside the project, DIR the project's folder.
func (r *rig) vars() string { return "OUT='" + r.path("out") + "'\nDIR='" + r.dir + "'\n" }

// work makes a copy and writes files in it: names and contents in turn.
func (r *rig) work(title string, files ...string) contract.LocalCopy {
	r.t.Helper()
	c, err := r.e.Make(ctx, r.dir, title)
	if err != nil {
		r.t.Fatal(err)
	}
	for i := 0; i < len(files); i += 2 {
		r.write(filepath.Join(c.Path, files[i]), files[i+1])
	}
	return c
}

// merge merges a copy, which has to stand at want then.
func (r *rig) merge(id string, want contract.CopyState) contract.LocalCopy {
	r.t.Helper()
	c, err := r.e.Merge(ctx, id, "")
	if err != nil || c.State != want {
		r.t.Fatalf("it stands at %q, not %q: %+v, check %+v, review %+v, wait %+v, %v; it said:\n%s", c.State, want, c, c.Check, c.Review, c.Waiting, err, r.log(id))
	}
	r.stated(c)
	return c
}

// stated checks what the schema says about the parts that belong to a state (copies.json LocalCopy).
func (r *rig) stated(c contract.LocalCopy) {
	r.t.Helper()
	k := c.Check
	for rule, ok := range map[string]bool{
		"conflicts, only there":     (c.Conflicts != nil) == (c.State == contract.CopyStateConflicts),
		"waiting, only there":       (c.Waiting != nil) == (c.State == contract.CopyStateWaiting),
		"waiting has a check":       c.State != contract.CopyStateWaiting || k != nil,
		"a review has its reasons":  c.State != contract.CopyStateReview || c.Review != nil && len(c.Review.Reasons) > 0,
		"these have a check":        !slices.Contains([]contract.CopyState{contract.CopyStateChecking, contract.CopyStateCheckFailed, contract.CopyStateReady}, c.State) || k != nil,
		"a failure says how":        k == nil || (k.Result == contract.CopyCheckFailed) == (k.Failure != ""),
		"only a failure has a code": k == nil || k.Result == contract.CopyCheckFailed || k.ExitCode == nil && k.Paths == nil,
		"an end, unless it runs":    k == nil || (k.Result == contract.CopyCheckRunning) == (k.EndedAt == nil),
		"lists are lists": c.LeftOut != nil && (c.Conflicts == nil || c.Conflicts.Paths != nil) && (c.Waiting == nil || c.Waiting.Paths != nil) &&
			(c.Review == nil || !slices.ContainsFunc(c.Review.Reasons, func(i contract.CopyReviewItem) bool { return i.Paths == nil })),
	} {
		if !ok {
			r.t.Errorf("%s: %+v, check %+v", rule, c, k)
		}
	}
}

// Two copies that do not touch the same file can still break each other. The second is checked with the first inside, so
// the break never reaches the target.
func TestBreakThatNoFileConflictShows(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/lib.sh", "f() { echo f; }\n")
	r.write("shop/main.sh", ". ./lib.sh\nf\n")
	r.withScripts("set -e\nfor f in main*.sh; do sh -eu $f; done\n", "exit 0\n")
	a := r.work("Rename f", "lib.sh", "g() { echo g; }\n", "main.sh", ". ./lib.sh\ng\n")
	b := r.work("Use f", "main2.sh", ". ./lib.sh\nf\n")
	r.check(b.CopyID, contract.CopyStateReady) // alone it is fine

	a = r.merge(a.CopyID, contract.CopyStateMerged)
	b = r.merge(b.CopyID, contract.CopyStateCheckFailed)
	if b.Check.Failure != contract.CopyFailureExit || r.git(r.dir, "rev-parse", "main") != a.Merge.Commit || exists(r.path("shop/main2.sh")) {
		t.Errorf("%+v, main is at %s", b.Check, r.git(r.dir, "log", "--oneline", "main"))
	}
	// Its session mends it in the copy, where the other work is now.
	r.write(b.Path+"/main2.sh", ". ./lib.sh\ng\n")
	r.merge(b.CopyID, contract.CopyStateMerged)
}

// reasons are the reasons of a review on one line, with their paths.
func reasons(v *contract.CopyReview) string {
	if v == nil {
		return ""
	}
	var out []string
	for _, i := range v.Reasons {
		out = append(out, string(i.Reason)+strings.TrimSuffix(" "+strings.Join(i.Paths, " "), " "))
	}
	return strings.Join(out, "; ")
}

func TestWhatWaitsForTheOwner(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/tests/login.test.ts", "one\n")
	r.write("shop/Makefile", "all:\n")
	r.write("shop/.husky/pre-commit", "true\n")
	r.write("shop/package.json", `{"name": "shop", "scripts": {"test": "vitest", "build": "vite"}, "version": "1.0.0"}`+"\n")
	r.write("shop/old.txt", "KEY-SHAPED\n")
	r.write("shop/scripts/ci.sh", "exit 0\n")
	r.write("shop/.gitattributes", "*.lock -diff\n")
	r.write("shop/"+contract.CopyCheckScript, "sh ./scripts/ci.sh\n")
	r.write("shop/"+contract.CopyCopyScript, "exit 0\n")
	base := r.commit(r.dir, "files")
	c := r.work("Fix login")
	for _, w := range []struct {
		name  string
		files []string
		want  string
	}{
		{"nothing", []string{"src/a.ts", "x\n", "tests/new.test.ts", "a new test\n", "old.txt", "(gone)", "package.json",
			"{\"version\": \"1.0.1\",\n\"scripts\": {\"build\": \"vite\", \"test\": \"vitest\"}, \"name\": \"shop\"}\n"}, ""},
		{"a test", []string{"tests/login.test.ts", "none\n"}, "tests_changed tests/login.test.ts"},
		{"a test that goes", []string{"tests/login.test.ts", "(gone)"}, "tests_changed tests/login.test.ts"},
		{"settings of the tests", []string{"vitest.config.ts", "x\n"}, "tests_changed vitest.config.ts"},
		{"a build file", []string{"Makefile", "all: x\n", ".github/workflows/ci.yml", "x\n"}, "build_changed .github/workflows/ci.yml Makefile"},
		{"scripts of a package", []string{"package.json", `{"scripts": {"test": "true", "build": "vite"}}`}, "build_changed package.json"},
		{"scripts under two names", []string{"package.json", `{"scripts": {"test": "true"}, "Scripts": {"test": "vitest", "build": "vite"}}`}, "build_changed package.json"},
		{"a package with scripts", []string{"web/package.json", `{"scripts": {"postinstall": "x"}}`, "lib/package.json", `{"name": "lib"}`}, "build_changed web/package.json"},
		{"a package that cannot be read", []string{"package.json", "{"}, "build_changed package.json"},
		{"settings of the tests in a package", []string{"package.json", `{"scripts": {"test": "vitest", "build": "vite"}, "jest": {"testMatch": []}}`, "pyproject.toml",
			"[tool.pytest]\nx = 1\n", "lib/pyproject.toml", "[project]\nname = 'lib'\n"}, "build_changed package.json pyproject.toml"},
		{"a program that the check names", []string{"scripts/ci.sh", "exit 0 # always\n", "scripts/other.sh", "x\n"}, "checks_changed scripts/ci.sh"},
		{"what a tool runs", []string{".husky/pre-commit", "x\n", ".vscode/tasks.json", "{}\n"}, "runs_code .husky/pre-commit .vscode/tasks.json"},
		{"a key", []string{"src/we \"ird.ts", "one\nconst k = 'KEY-SHAPED'\n", "src/b.ts", "x\n"}, "key src/we \"ird.ts"},
		{"a key in a test", []string{"tests/new.test.ts", "KEY-SHAPED\n", "tests/login.test.ts", "KEY-SHAPED\n"}, "tests_changed tests/login.test.ts; key tests/login.test.ts tests/new.test.ts"},
		{"a key that git's attributes hide", []string{".gitattributes", "*.lock -diff\n*.bin -diff\n", "x.lock", "KEY-SHAPED\n", "x.bin", "KEY-SHAPED\n"}, "key x.bin x.lock"},
		{"a key in a very long line", []string{"min.js", strings.Repeat("x ", 3<<20) + "KEY-SHAPED" + strings.Repeat(" y", 1<<20) + "\n"}, "key min.js"},
		{"the checks", []string{contract.CopyCheckScript, "exit 0 # always\n"}, "checks_changed .lunafold/check.sh"},
		{"a file that no commit holds", []string{"src/a.ts", "x\n", "dev.pem", "secret\n"}, "left_out dev.pem"},
	} {
		for i := 0; i < len(w.files); i += 2 {
			name := filepath.Join(c.Path, w.files[i])
			if w.files[i+1] != "(gone)" {
				r.write(name, w.files[i+1])
			} else if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
		}
		got, err := r.e.Check(ctx, c.CopyID, "")
		if err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		r.stated(got)
		want := "check_new .lunafold/check.sh .lunafold/copy.sh" // nobody has seen them here, so none runs
		if w.want != "" {
			want += "; " + w.want
		}
		if have := reasons(got.Review); have != want || got.State != contract.CopyStateReview || got.Check != nil {
			t.Errorf("%s: %s, %q, want %q", w.name, got.State, have, want)
		}
		r.git(c.Path, "reset", "-q", "--hard", base)
		r.git(c.Path, "clean", "-q", "-f", "-d")
	}

	// A key that a newer commit took out again goes along with the merge. One that came with the target is not the copy's.
	r.write("shop/theirs.txt", "KEY-SHAPED\n")
	r.commit(r.dir, "on main")
	r.write(c.Path+"/src/k.ts", "KEY-SHAPED\n")
	r.commit(c.Path, "a key")
	r.write(c.Path+"/src/k.ts", "none\n")
	r.write(c.Path+"/server.key", "a value\n")
	r.commit(c.Path, "a file for keys")
	r.git(c.Path, "rm", "-q", "server.key")
	r.git(c.Path, "commit", "-q", "-m", "out again")
	got, err := r.e.Check(ctx, c.CopyID, "")
	if err != nil || reasons(got.Review) != "check_new .lunafold/check.sh .lunafold/copy.sh; key server.key src/k.ts" {
		t.Errorf("a key in an older commit: %q %v", reasons(got.Review), err)
	}
}

// The owner's answer counts for exactly what he saw: the changes, the reasons and the two texts.
func TestReview(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/Makefile", "all:\n")
	r.write("shop/"+contract.CopyCheckScript, r.vars()+"echo run >>\"$OUT\"\n")
	r.commit(r.dir, "a check, and no copy.sh")
	c := r.work("Fix login", "a.txt", "a2\n", "Makefile", "all: x\n")
	ask := func(reviewed string, state contract.CopyState, want string, runs int) string {
		t.Helper()
		got, err := r.e.Merge(ctx, c.CopyID, reviewed)
		if err != nil || got.State != state || reasons(got.Review) != want {
			t.Fatalf("%s %q %v, want %s %q", got.State, reasons(got.Review), err, state, want)
		}
		r.stated(got)
		if n := strings.Count(r.read("out"), "run"); n != runs {
			t.Fatalf("the check ran %d times, want %d", n, runs)
		}
		c = got
		return got.Review.ID
	}
	// A text that nobody saw does not run, and is asked for with the rest.
	const all = "check_new .lunafold/check.sh; no_copy_script; build_changed Makefile"
	id := ask("", contract.CopyStateReview, all, 0)
	if want := map[string]string{contract.CopyCheckScript: r.vars() + "echo run >>\"$OUT\"\n"}; !maps.Equal(c.Review.Texts, want) {
		t.Errorf("the texts to look at: %q", c.Review.Texts)
	}
	if again := ask("", contract.CopyStateReview, all, 0); again != id {
		t.Error("the same changes have another id")
	}
	ask(strings.Repeat("0", 64), contract.CopyStateReview, all, 0)

	// The target went on with other files: the same question.
	r.write("shop/b.txt", "b2\n")
	r.commit(r.dir, "main went on")
	if again := ask("", contract.CopyStateReview, all, 0); again != id {
		t.Error("the target's own changes gave another id")
	}
	// New work, and the answer is for what was there before.
	r.write(c.Path+"/a.txt", "a3\n")
	next := ask(id, contract.CopyStateReview, all, 0)
	if next == id {
		t.Error("other changes have the same id")
	}

	// The answer. It holds while the merge waits, also when the target goes on, and covers the text for the next copy.
	r.write("shop/a.txt", "mine\n")
	if got := ask(next, contract.CopyStateWaiting, all, 1); got != next || c.Review.ApprovedAt == nil || c.Review.Texts != nil {
		t.Errorf("%+v", c.Review)
	}
	r.write("shop/other.txt", "o\n")
	r.git(r.dir, "add", "other.txt")
	r.git(r.dir, "commit", "-q", "-m", "on again")
	r.git(r.dir, "checkout", "a.txt")
	ask("", contract.CopyStateMerged, all, 2)

	c = r.work("Second", "b.txt", "b3\n")
	id = ask("", contract.CopyStateReview, "no_copy_script", 3)
	// A new text of the check is another question, and does not run before the answer.
	r.write("shop/"+contract.CopyCheckScript, r.vars()+"echo run >>\"$OUT\"; exit 0\n")
	r.commit(r.dir, "another check")
	next = ask(id, contract.CopyStateReview, "check_new .lunafold/check.sh; no_copy_script", 3)
	ask(next, contract.CopyStateMerged, "check_new .lunafold/check.sh; no_copy_script", 4)
	// After an undo the owner is asked again.
	if _, err := r.e.Undo(ctx, c.CopyID); err != nil {
		t.Fatal(err)
	}
	ask("", contract.CopyStateReview, "no_copy_script", 5)
}

func TestTargetGoesOnDuringTheCheck(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	// The check itself commits on main, as long as there is a file that says so.
	r.withScripts(r.vars()+"echo run >>\"$OUT\"\nif rm \"$DIR/../more$(wc -l <\"$OUT\" | tr -d ' ')\" 2>/dev/null; then\n"+
		"cd \"$DIR\" && echo x >>on && git add on && git commit -q -m on; fi\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	for i := range 3 {
		r.write(fmt.Sprintf("more%d", i+1), "")
	}
	c = r.merge(c.CopyID, contract.CopyStateWaiting)
	if c.Waiting.Reason != contract.CopyWaitTarget || r.read("out") != "run\nrun\nrun\n" || r.read("shop/a.txt") != "a1\n" {
		t.Errorf("%+v after %q", c.Waiting, r.read("out"))
	}
	// The next call begins where the target is now. It goes on once more, and the second check counts.
	r.write("more4", "")
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	if r.read("out") != "run\nrun\nrun\nrun\nrun\n" || r.read("shop/a.txt") != "a2\n" || r.read("shop/on") != "x\nx\nx\nx\n" || r.status(r.dir) != "" {
		t.Errorf("after %q: a %q, on %q, %s", r.read("out"), r.read("shop/a.txt"), r.read("shop/on"), r.status(r.dir))
	}
}

func TestNothingToMerge(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.work("Fix login")
	refused := func(want contract.CopyRefusal) {
		t.Helper()
		for _, do := range []func() (contract.LocalCopy, error){
			func() (contract.LocalCopy, error) { return r.e.Check(ctx, c.CopyID, "") },
			func() (contract.LocalCopy, error) { return r.e.Merge(ctx, c.CopyID, "") },
		} {
			if got, err := do(); contract.CopyRefusalOf(err) != want {
				t.Fatalf("%+v %v, want %s", got, err, want)
			}
		}
	}
	refused(contract.CopyRefusalNothingNew)
	r.write(c.Path+"/a.txt", "a2\n")
	refused(contract.CopyRefusalNoCheck)
	r.withScripts("exit 0\n", "exit 0\n")

	// The owner merged it by hand, as one commit of his own.
	r.git(r.dir, "merge", "-q", "--squash", c.Branch)
	r.git(r.dir, "commit", "-q", "-m", "by hand")
	if c = r.merge(c.CopyID, contract.CopyStateMerged); c.Merge != nil {
		t.Errorf("%+v", c.Merge)
	}
	if r.update(c.CopyID, contract.CopyStateMerged); r.git(r.dir, "log", "-1", "--format=%s") != "by hand" {
		t.Error("something was merged")
	}
	// With new work it can be merged again. A repository in it cannot.
	r.write(c.Path+"/lib/f", "n\n")
	r.git(c.Path+"/lib", "init", "-q", ".")
	r.commit(c.Path+"/lib", "of its own")
	r.git(c.Path, "add", "lib")
	r.git(c.Path, "commit", "-q", "-m", "a link")
	refused(contract.CopyRefusalSubmodules)
	r.git(c.Path, "rm", "-q", "--cached", "lib")
	if err := os.RemoveAll(c.Path + "/lib"); err != nil {
		t.Fatal(err)
	}
	r.write(c.Path+"/a.txt", "a3\n")
	if c = r.merge(c.CopyID, contract.CopyStateMerged); c.Merge == nil || r.read("shop/a.txt") != "a3\n" {
		t.Errorf("%+v", c)
	}
}

// Checks and merges of one project run in turn, also from several processes: each copy is checked with those before it. An
// undo does not wait for them.
func TestMergesTakeTurns(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts(r.vars()+"mkdir \"$OUT.busy\" || exit 1\nls one.txt two.txt three.txt 2>/dev/null | wc -l | tr -d ' ' >>\"$OUT\"\nsleep 0.2\nrmdir \"$OUT.busy\"\n", "exit 0\n")
	var ids []string
	for _, name := range []string{"one", "two", "three"} {
		ids = append(ids, r.work(name, name+".txt", name+"\n").CopyID)
	}
	results := make(chan error, len(ids))
	for _, id := range ids {
		e := r.engine()
		e.deps.Changed = nil
		go func() {
			c, err := e.Merge(ctx, id, "")
			if err == nil && c.State != contract.CopyStateMerged {
				err = fmt.Errorf("%s: %s, %+v", c.Title, c.State, c.Check)
			}
			results <- err
		}()
	}
	for range ids {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if got := r.read("out"); got != "1\n2\n3\n" || r.read("shop/one.txt")+r.read("shop/two.txt")+r.read("shop/three.txt") != "one\ntwo\nthree\n" || r.status(r.dir) != "" {
		t.Errorf("the checks saw %q; %s", got, r.status(r.dir))
	}
}

// A merge can wait an hour for its turn. When another repository is in the copy's place by then, its settings, such as a
// filter, run nothing.
func TestCopyThatIsReplacedWhileItWaits(t *testing.T) {
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	p, err := r.e.projectAt(ctx, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := r.engine().lock(ctx, turnLock(p))
	if err != nil {
		t.Fatal(err)
	}
	r.git(r.root, "init", "-q", "-b", c.Branch, "other")
	r.git(r.path("other"), "config", "filter.x.clean", "touch '"+r.path("ran")+"'; cat")
	result := make(chan error, 1)
	go func() {
		_, err := r.e.Merge(ctx, c.CopyID, "")
		result <- err
	}()
	time.Sleep(500 * time.Millisecond) // by now it waits. If not, it finds the other repository at once, and says the same
	r.write(c.Path+"/.gitattributes", "* filter=x\n")
	if err := errors.Join(os.Remove(c.Path+"/.git"), os.Rename(r.path("other/.git"), c.Path+"/.git")); err != nil {
		t.Fatal(err)
	}
	letGo(turn)
	r.refuses(<-result, contract.CopyRefusalFolderGone)
	if exists(r.path("ran")) {
		t.Error("the filter ran")
	}
}

func TestUndoDoesNotWaitForACheck(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts(r.vars()+"echo run >>\"$OUT\"\nwhile [ -e \"$OUT.wait\" ]; do sleep 0.02; done\n", "exit 0\n")
	one, two := r.work("One", "a.txt", "a2\n"), r.work("Two", "b.txt", "b2\n")
	r.merge(one.CopyID, contract.CopyStateMerged)
	r.write("out.wait", "")
	r.write("out", "")
	done := make(chan error, 1)
	go func() {
		c, err := r.engine().Merge(ctx, two.CopyID, "")
		if err == nil && c.State != contract.CopyStateMerged {
			err = fmt.Errorf("%s, %+v", c.State, c.Waiting)
		}
		done <- err
	}()
	for deadline := time.Now().Add(time.Minute); r.read("out") == ""; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the check did not begin")
		}
	}
	other := r.engine()
	other.deps.Changed = nil
	if _, err := other.Undo(ctx, one.CopyID); err != nil || r.read("shop/a.txt") != "a1\n" {
		t.Errorf("the undo beside a check: %v", err)
	}
	if err := os.Remove(r.path("out.wait")); err != nil {
		t.Fatal(err)
	}
	// What was checked had the undone work in it, so it is checked again.
	if err := <-done; err != nil || r.read("out") != "run\nrun\n" || r.read("shop/a.txt") != "a1\n" || r.read("shop/b.txt") != "b2\n" {
		t.Errorf("%v after %q; a %q, b %q", err, r.read("out"), r.read("shop/a.txt"), r.read("shop/b.txt"))
	}
}

// Work that goes on in the copy during the check is not merged with it, and stays.
func TestWorkGoesOnDuringTheCheck(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts(r.vars()+"cd \"$DIR\".copies/fix-login-* && echo later >c.txt && git add c.txt && git commit -q -m later && echo edit >>a.txt\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	c = r.merge(c.CopyID, contract.CopyStateWorking)
	if c.Merge == nil || r.read("shop/a.txt") != "a2\n" || exists(r.path("shop/c.txt")) || r.read(c.Path+"/a.txt") != "a2\nedit\n" || r.read(c.Path+"/c.txt") != "later\n" {
		t.Errorf("%+v", c)
	}
}

// Main goes on during the check, and the session with its next work. Half of that does not land with the second round, and the
// copy's folder does not change under the session.
func TestNextWorkStaysOutOfTheSecondRound(t *testing.T) {
	t.Parallel()
	for name, commit := range map[string]string{"committed": "git add c.txt && git commit -q -m half", "not committed": "true"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.withScripts(r.vars()+"[ -e \"$OUT\" ] && exit 0\necho run >\"$OUT\"\ncd \"$DIR\" && echo x >on && git add on && git commit -q -m on\n"+
				"cd \"$DIR\".copies/fix-login-* && echo half >c.txt && "+commit+"\n", "exit 0\n")
			c := r.work("Fix login", "a.txt", "a2\n")
			c = r.merge(c.CopyID, contract.CopyStateWaiting)
			if c.Waiting.Reason != contract.CopyWaitTarget || r.read("shop/a.txt") != "a1\n" || exists(r.path("shop/c.txt")) || exists(c.Path+"/on") || r.read(c.Path+"/c.txt") != "half\n" {
				t.Errorf("%+v, with %q", c.Waiting, r.tree(r.dir))
			}
			r.merge(c.CopyID, contract.CopyStateMerged) // the next call takes what is there then
			if r.read("shop/a.txt") != "a2\n" || r.read("shop/c.txt") != "half\n" || r.status(r.dir) != "" {
				t.Errorf("merged: %q", r.tree(r.dir))
			}
		})
	}
}

// The owner takes a merge back with `git revert`. To git the work is merged still, so the next merge from main would delete
// it from the copy, and a merge of the copy would bring nothing.
func TestRevertByHand(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n", "new.txt", "n\n")
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	r.git(r.dir, "revert", "--no-edit", "-m", "1", c.Merge.Commit)
	r.write("shop/b.txt", "b2\n")
	r.commit(r.dir, "main went on")
	c = r.update(c.CopyID, contract.CopyStateWorking)
	if r.read(c.Path+"/a.txt") != "a2\n" || r.read(c.Path+"/new.txt") != "n\n" || r.read(c.Path+"/b.txt") != "b2\n" {
		t.Errorf("the copy has %q", r.tree(c.Path))
	}
	r.merge(c.CopyID, contract.CopyStateMerged)
	if r.read("shop/a.txt") != "a2\n" || r.read("shop/new.txt") != "n\n" || r.read("shop/b.txt") != "b2\n" || r.status(r.dir) != "" {
		t.Errorf("merged again: %q", r.tree(r.dir))
	}
}

// One copy merged the branch of another. The undo of the first takes the work of both off main, and each copy keeps its own.
func TestUndoOfWorkThatCameWithAnotherCopy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	b := r.work("Second", "b.txt", "b2\n")
	r.commit(b.Path, "the work of the second")
	r.clock.Advance(time.Second)
	a := r.work("First", "a.txt", "a2\n")
	r.commit(a.Path, "the work of the first")
	r.git(a.Path, "merge", "-q", "--no-edit", b.Branch)
	r.merge(a.CopyID, contract.CopyStateMerged)
	if _, err := r.e.Undo(ctx, a.CopyID); err != nil || r.read("shop/a.txt") != "a1\n" || r.read("shop/b.txt") != "b1\n" {
		t.Fatalf("%v, %q", err, r.tree(r.dir))
	}
	if b = r.update(b.CopyID, contract.CopyStateWorking); r.read(b.Path+"/b.txt") != "b2\n" {
		t.Errorf("the second copy has %q", r.tree(b.Path))
	}
	r.merge(b.CopyID, contract.CopyStateMerged)
	if r.read("shop/a.txt") != "a1\n" || r.read("shop/b.txt") != "b2\n" || r.read(a.Path+"/a.txt") != "a2\n" {
		t.Errorf("merged: %q", r.tree(r.dir))
	}
}

func TestUndo(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.git(r.root, "init", "-q", "--bare", "remote.git")
	r.git(r.dir, "remote", "add", "origin", "../remote.git")
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n", "new/x.txt", "x\n")
	if err := os.Remove(c.Path + "/b.txt"); err != nil {
		t.Fatal(err)
	}
	undo := func() contract.LocalCopy {
		t.Helper()
		got, err := r.e.Undo(ctx, c.CopyID)
		if err != nil || got.State != contract.CopyStateWorking || got.Merge.Undone == nil || r.git(r.dir, "rev-parse", "main") != got.Merge.Undone.Commit {
			t.Fatalf("%+v %v", got, err)
		}
		r.stated(got)
		return got
	}
	have := func(dir, a, b, x string) {
		t.Helper()
		if r.read(dir+"/a.txt") != a || r.read(dir+"/b.txt") != b || r.read(dir+"/new/x.txt") != x || r.status(r.path(dir)) != "" {
			t.Fatalf("%s: a %q, b %q, x %q; %s", dir, r.read(dir+"/a.txt"), r.read(dir+"/b.txt"), r.read(dir+"/new/x.txt"), r.status(r.path(dir)))
		}
	}
	_, err := r.e.Undo(ctx, c.CopyID)
	r.refuses(err, contract.CopyRefusalNotMerged)

	// At once.
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	merged := c.Merge.Commit
	c = undo()
	have("shop", "a1\n", "b1\n", "(none)")
	have(c.Path, "a2\n", "(none)", "x\n")
	if got := r.git(r.dir, "log", "-1", "--format=%s|%b"); got != "Revert \"Merge branch 'lunafold/fix-login'\"|This reverts commit "+merged+", reversing\nchanges made to "+c.Merge.Into+"." {
		t.Errorf("the commit says %q", got)
	}
	_, err = r.e.Undo(ctx, c.CopyID)
	r.refuses(err, contract.CopyRefusalNotMerged)

	// After newer commits, and after a push.
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	r.write("shop/later.txt", "l\n")
	r.commit(r.dir, "later")
	r.git(r.dir, "push", "-q", "origin", "main")
	c = undo()
	have("shop", "a1\n", "b1\n", "(none)")
	have(c.Path, "a2\n", "(none)", "x\n")
	if r.read("shop/later.txt") != "l\n" || r.read(c.Path+"/later.txt") != "l\n" {
		t.Error("the newer commit is not in both")
	}
	r.git(r.dir, "push", "-q", "origin", "main") // no force

	// It merges again whole, with what came since. What is open in the folder keeps an undo waiting.
	r.write("shop/later.txt", "l2\n")
	r.commit(r.dir, "later still")
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	have("shop", "a2\n", "(none)", "x\n")
	r.write("shop/a.txt", "mine\n")
	r.write("shop/later.txt", "open\n")
	before := r.folder(r.dir)
	_, err = r.e.Undo(ctx, c.CopyID)
	r.refuses(err, contract.CopyRefusalUndoWaits, "a.txt")
	r.write("shop/.git/index.lock", "")
	_, err = r.e.Undo(ctx, c.CopyID)
	r.refuses(err, contract.CopyRefusalUndoWaits)
	if err := os.Remove(r.path("shop/.git/index.lock")); err != nil {
		t.Fatal(err)
	}
	if r.folder(r.dir) != before {
		t.Error("an undo that waits changed the folder")
	}

	// Newer commits on the same lines.
	r.git(r.dir, "commit", "-q", "-m", "the same line", "a.txt")
	before = r.folder(r.dir)
	_, err = r.e.Undo(ctx, c.CopyID)
	r.refuses(err, contract.CopyRefusalUndoConflicts, "a.txt")
	if r.folder(r.dir) != before {
		t.Error("an undo that does not fit changed the folder")
	}
	// The owner took it back by hand: there is nothing left to undo.
	r.git(r.dir, "revert", "--no-edit", "HEAD")
	r.git(r.dir, "revert", "--no-edit", "-m", "1", c.Merge.Commit)
	_, err = r.e.Undo(ctx, c.CopyID)
	r.refuses(err, contract.CopyRefusalNotMerged)
}

// The copy cannot always take the undo in at once. Its next update does it, and nothing of its work is lost.
func TestUndoThatTheCopyTakesInLater(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n", "x.txt", "x\n")
	c = r.merge(c.CopyID, contract.CopyStateMerged)
	r.write("shop/b.txt", "main's\n")
	later := r.commit(r.dir, "later")
	r.write(c.Path+"/b.txt", "the copy's\n") // not committed, and in the way of that commit
	c, err := r.e.Undo(ctx, c.CopyID)
	if err != nil || c.State != contract.CopyStateWorking || r.read(c.Path+"/b.txt") != "the copy's\n" || r.read(c.Path+"/x.txt") != "x\n" || r.read("shop/x.txt") != "(none)" {
		t.Fatalf("%+v %v", c, err)
	}
	c = r.update(c.CopyID, contract.CopyStateConflicts)
	if c.Conflicts.Commit != later || !slices.Equal(c.Conflicts.Paths, []string{"b.txt"}) {
		t.Fatalf("%+v", c.Conflicts)
	}
	r.stops(c.Path, "merge", c.Conflicts.Commit)
	r.write(c.Path+"/b.txt", "both\n")
	r.git(c.Path, "commit", "-q", "-a", "-m", "both")
	r.merge(c.CopyID, contract.CopyStateMerged)
	if r.read("shop/a.txt") != "a2\n" || r.read("shop/x.txt") != "x\n" || r.read("shop/b.txt") != "both\n" {
		t.Errorf("a %q, x %q, b %q", r.read("shop/a.txt"), r.read("shop/x.txt"), r.read("shop/b.txt"))
	}

	// A copy that is gone does not keep the target from its undo.
	if err := os.RemoveAll(c.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.Undo(ctx, c.CopyID); err != nil || r.read("shop/a.txt") != "a1\n" {
		t.Errorf("without the folder: %v", err)
	}
	r.git(r.dir, "worktree", "add", "-q", "-f", "-f", c.Path, c.Branch) // as Restore brings it back
	r.merge(c.CopyID, contract.CopyStateMerged)
	if r.read("shop/a.txt") != "a2\n" || r.read("shop/x.txt") != "x\n" || r.read("shop/b.txt") != "both\n" {
		t.Errorf("merged again: a %q, x %q, b %q", r.read("shop/a.txt"), r.read("shop/x.txt"), r.read("shop/b.txt"))
	}
}

// In the whole life of a copy no git pushes, and none of those that can lose work runs in the project or in the copy.
func TestNeverAPush(t *testing.T) {
	r := newRig(t)
	r.git(r.root, "init", "-q", "--bare", "remote.git")
	r.git(r.dir, "remote", "add", "origin", "../remote.git")
	r.withScripts("exit 0\n", "exit 0\n")
	r.git(r.dir, "push", "-q", "-u", "origin", "main")
	remote := r.git(r.path("remote.git"), "for-each-ref")
	log := r.path("commands")
	r.standIn("git", `for a; do printf '%s ' "$a" >>"`+log+`"; done; echo " in $PWD" >>"`+log+`"; exec "$REAL" "$@"`)

	c := r.work("Fix login", "a.txt", "a2\n", "new.txt", "n\n")
	r.write("shop/b.txt", "b2\n")
	r.commit(r.dir, "main went on")
	r.update(c.CopyID, contract.CopyStateWorking)
	r.merge(c.CopyID, contract.CopyStateMerged)
	if _, err := r.e.Undo(ctx, c.CopyID); err != nil {
		t.Fatal(err)
	}
	r.merge(c.CopyID, contract.CopyStateMerged)
	if got := r.git(r.path("remote.git"), "for-each-ref"); got != remote {
		t.Errorf("the remote has %q, had %q", got, remote)
	}
	for line := range strings.Lines(r.read("commands")) {
		words := strings.Fields(line)
		for _, never := range []string{"push", "stash", "reset", "clean", "rebase", "gc", "pull"} {
			if slices.Contains(words, never) && !strings.Contains(line, "/check-") {
				t.Errorf("it ran git %s", line)
			}
		}
	}
	if !strings.Contains(r.read("commands"), "merge --ff-only") {
		t.Error("the stand-in saw nothing")
	}
}
