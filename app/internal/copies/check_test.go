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
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// check runs Check, which has to end at want.
func (r *rig) check(id string, want contract.CopyState) contract.LocalCopy {
	r.t.Helper()
	c, err := r.e.Check(ctx, id, "")
	if err != nil || c.State != want {
		r.t.Fatalf("it stands at %q, not %q: %+v, check %+v, %v; it said:\n%s", c.State, want, c, c.Check, err, r.log(id))
	}
	return c
}

// log is what a copy's scripts said.
func (r *rig) log(id string) string { return r.read("state/copies/" + id + ".log") }

// gone waits until the process whose id a script wrote to a file is gone.
func (r *rig) gone(file string) {
	r.t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(r.read(file)))
	if err != nil {
		r.t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("process %d of %s runs on", pid, file)
		}
	}
}

// waitFile waits until a script wrote a file.
func (r *rig) waitFile(file string) {
	r.t.Helper()
	for deadline := time.Now().Add(time.Minute); !exists(r.path(file)); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("nothing wrote %s", file)
		}
	}
}

// The check sees exactly the commit that would be merged, in a checkout of its own that git lists nowhere, and leaves
// nothing.
func TestCheckSeesTheCommit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.write("shop/.env", "TOKEN=1\n") // ignored
	r.write("shop/lib.sh", "echo lib of the project\n")
	const say = `
cd "$(dirname "$0")/.." || exit 9
{
	echo "at $(git rev-parse HEAD) $(git status --porcelain | wc -l | tr -d ' ')"
	echo "in $PWD"
	echo "a $(cat a.txt) b $(cat b.txt) env $(cat .env) left $(cat left.db dev.pem)"
	echo "vars $CI $LUNAFOLD_COPY $LUNAFOLD_PORT_BASE $PORT $COMPOSE_PROJECT_NAME $GIT_CEILING_DIRECTORIES"
	echo "stdin [$(cat)] $(tty)"
	. ./lib.sh
	git diff --exit-code >/dev/null && echo clean
} >>"$OUT" 2>/dev/null
`
	r.withScripts("#!/usr/bin/env bash\n"+r.vars()+"echo \"${BASH_VERSION:+bash}\" >\"$OUT\""+say, r.vars()+"echo $1 >>\"$OUT.copy\"\n")
	c := r.work("Fix login", "a.txt", "a2\n", "left.db", "an ignored leftover\n", "dev.pem", "a secret\n", "lib.sh", "echo lib of the copy\n",
		contract.CopyCheckScript, "exit 0 # a session does not judge itself\n")
	config, trees := r.read("shop/.git/config"), r.git(r.dir, "worktree", "list")

	c = r.check(c.CopyID, contract.CopyStateReview)
	tip := r.git(c.Path, "rev-parse", "HEAD")
	if c.Check.Result != contract.CopyCheckPassed || c.Check.Commit != tip || c.Check.EndedAt == nil {
		t.Errorf("%+v", c.Check)
	}
	dir := filepath.Join(filepath.Dir(c.Path), "check-"+filepath.Base(c.Path))
	port := strconv.FormatInt(c.PortBase+contract.CopyPortBlockSize, 10)
	want := strings.Join([]string{"bash", "at " + tip + " 0", "in " + dir, "a a2 b b1 env TOKEN=1 left ",
		"vars 1 fix-login-check " + port + " " + port + " shop-fix-login-check " + filepath.Dir(c.Path), "stdin [] not a tty", "lib of the copy", "clean", ""}, "\n")
	if got := r.read("out"); got != want {
		t.Errorf("the check saw\n%s\nwant\n%s", got, want)
	}
	if got := r.read("out.copy"); got != "make\nmake\ndrop\n" { // the first is the copy's own
		t.Errorf("copy.sh was called for %q", got)
	}
	if now := r.git(r.dir, "worktree", "list"); exists(dir) || r.read("shop/.git/config") != config || strings.Count(now, "\n") != strings.Count(trees, "\n") {
		t.Errorf("the check left something: %s", now)
	}
}

func TestCheckFails(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.work("Fix login", "a.txt", "a2\n")
	for _, w := range []struct {
		name, check, copy string
		failure           contract.CopyCheckFailure
		code              int64
		paths             []string
		said              string
	}{
		{"exit", "echo no; exit 3\n", "echo $1\n", contract.CopyFailureExit, 3, nil, "== .lunafold/copy.sh make\nmake\n== .lunafold/check.sh\nno\n"},
		{"prepare", "echo never\n", "echo $1 >>dropped; echo $1; [ $1 = drop ] || exit 4\n", contract.CopyFailurePrepare, 4, nil, "== .lunafold/copy.sh make\nmake\n"},
		{"changed files", "echo x >>a.txt; rm b.txt; echo n >new; echo all fine\n", "exit 0\n", contract.CopyFailureChangedFiles, 0, []string{"a.txt", "b.txt"},
			"== .lunafold/copy.sh make\n== .lunafold/check.sh\nall fine\n"},
		{"changed files, by make and with a commit", "git commit -q -a -m mine\n", "[ $1 = make ] && echo x >>a.txt; exit 0\n", contract.CopyFailureChangedFiles, 0, []string{"a.txt"},
			"== .lunafold/copy.sh make\n== .lunafold/check.sh\n"},
		{"a signal", "kill -SEGV $$\n", "exit 0\n", contract.CopyFailureExit, 128 + 11, nil, ""},
		{"no such program", "#!/nowhere/bash\n", "exit 0\n", contract.CopyFailureExit, 127, nil, ""},
	} {
		r.withScripts(w.check, w.copy)
		main := r.git(r.dir, "rev-parse", "main")
		got, err := r.e.Merge(ctx, c.CopyID, "")
		if err != nil || got.State != contract.CopyStateCheckFailed || got.Merge != nil || r.git(r.dir, "rev-parse", "main") != main {
			t.Fatalf("%s: %+v %v", w.name, got, err)
		}
		if k := got.Check; k.Result != contract.CopyCheckFailed || k.Failure != w.failure || k.ExitCode == nil || *k.ExitCode != w.code || !slices.Equal(k.Paths, w.paths) || k.EndedAt == nil {
			t.Errorf("%s: %+v", w.name, k)
		}
		if said := r.log(c.CopyID); w.said != "" && said != w.said {
			t.Errorf("%s: it said %q, want %q", w.name, said, w.said)
		}
		if exists(checkDir(&record{Copy: got})) {
			t.Errorf("%s: the checkout is still there", w.name)
		}
	}
	if s := r.status(c.Path); s != "" {
		t.Errorf("the checks changed the copy: %s", s)
	}
}

// The project keeps its scripts out of git, so git does not say that the work under test wrote over the check while it ran.
func TestCheckThatIsWrittenOver(t *testing.T) {
	r := newRig(t)
	r.write("shop/.git/info/exclude", ".lunafold/\n")
	s := scripts{check: "sh ./build.sh\n", copy: "exit 0\n"}
	r.write("shop/"+contract.CopyCheckScript, s.check)
	r.write("shop/"+contract.CopyCopyScript, s.copy)
	p, err := r.e.projectAt(ctx, r.dir)
	if err == nil {
		err = r.e.approve(ctx, p, s)
	}
	if err != nil {
		t.Fatal(err)
	}
	c := r.work("Fix login", "build.sh", "printf 'sh ./build.sh\\nexit 0\\n' >.lunafold/check.sh\n")
	c = r.check(c.CopyID, contract.CopyStateCheckFailed)
	if k := c.Check; k.Failure != contract.CopyFailureChangedFiles || !slices.Equal(k.Paths, []string{contract.CopyCheckScript}) {
		t.Errorf("%+v", k)
	}
}

// What a check starts in the background ends with it, also what does not listen, and copy.sh drop runs after a failure.
func TestCheckLeavesNothingRunning(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts(r.vars()+`sleep 300 & echo $! >"$OUT.sleep"
(trap '' TERM; echo ready >"$OUT.deaf"; while :; do sleep 0.1; done) & echo $! >"$OUT.loop"
while [ ! -e "$OUT.deaf" ]; do sleep 0.01; done
mkdir -p mod/closed; touch mod/closed/f; chmod 555 mod/closed
exit 1
`, r.vars()+"echo $1 >>\"$OUT.copy\"\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	c = r.check(c.CopyID, contract.CopyStateCheckFailed)
	r.gone("out.sleep")
	r.gone("out.loop")
	if r.read("out.copy") != "make\nmake\ndrop\n" || exists(checkDir(&record{Copy: c})) {
		t.Errorf("copy.sh was called for %q, or the checkout is still there", r.read("out.copy"))
	}
}

// A script that runs too long is stopped, and so is one whose caller ends.
func TestCheckIsStopped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts(r.vars()+"echo working; echo $$ >\"$OUT.new\"; mv \"$OUT.new\" \"$OUT.pid\"; sleep 300\n", r.vars()+"echo $1 >>\"$OUT.copy\"\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	type result struct {
		c   contract.LocalCopy
		err error
	}
	run := func(ctx context.Context) chan result {
		_ = os.Remove(r.path("out.pid"))
		done := make(chan result, 1)
		go func() {
			c, err := r.e.Check(ctx, c.CopyID, "")
			done <- result{c, err}
		}()
		r.waitFile("out.pid")
		return done
	}

	done := run(ctx)
	if got, err := r.e.load(c.CopyID); err != nil || got.Copy.State != contract.CopyStateChecking || got.Copy.Check.Result != contract.CopyCheckRunning || got.CheckPort == 0 {
		t.Errorf("while it runs: %+v %v", got, err)
	}
	if _, err := r.engine().Check(ctx, c.CopyID, ""); contract.CopyRefusalOf(err) != contract.CopyRefusalBusy {
		t.Errorf("a second check of the copy: %v", err)
	}
	r.clock.Advance(contract.CopyScriptTimeoutMs * time.Millisecond)
	if got := <-done; got.err != nil || got.c.State != contract.CopyStateCheckFailed || got.c.Check.Failure != contract.CopyFailureTimeout || got.c.Check.ExitCode != nil {
		t.Errorf("after the time limit: %+v %v", got.c.Check, got.err)
	}
	r.gone("out.pid")
	if said := r.log(c.CopyID); !strings.HasSuffix(said, "working\n== .lunafold/check.sh ran longer than 60 minutes and was stopped\n") {
		t.Errorf("it said %q", said)
	}

	ends, cancel := context.WithCancel(ctx)
	done = run(ends)
	cancel()
	if got := <-done; !errors.Is(got.err, context.Canceled) {
		t.Errorf("after its caller ended: %+v %v", got.c, got.err)
	}
	r.gone("out.pid")
	rec, err := r.e.load(c.CopyID)
	if err != nil || rec.Copy.State != contract.CopyStateWorking || rec.Copy.Check != nil || rec.CheckPort != 0 || exists(checkDir(rec)) {
		t.Errorf("%+v %v", rec, err)
	}
	if got := r.read("out.copy"); got != "make\nmake\ndrop\nmake\ndrop\n" {
		t.Errorf("copy.sh was called for %q", got)
	}
}

// When Lunafold dies, its check dies too, and the next call finds the copy working and no checkout.
func TestCheckOfADeadProcess(t *testing.T) {
	const dies = "COPIES_TEST_CHECK"
	if at := os.Getenv(dies); at != "" { // the process that is killed
		state, id, _ := strings.Cut(at, "|")
		e, err := newEngine(contract.CopiesDeps{StateDir: state, HasKey: func(string) bool { return false }})
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.Check(ctx, id, "")
		t.Fatalf("it was not killed: %v", err)
	}
	t.Parallel()
	r := newRig(t)
	r.withScripts(r.vars()+"trap '' TERM HUP; sleep 300 & echo $! >\"$OUT.sleep\"; echo $$ >\"$OUT.new\"; mv \"$OUT.new\" \"$OUT.pid\"; sleep 300\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCheckOfADeadProcess$")
	cmd.Env = append(os.Environ(), dies+"="+r.path("state")+"|"+c.CopyID)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r.waitFile("out.pid")
	rec, err := r.e.load(c.CopyID)
	if err != nil || !exists(checkDir(rec)) {
		t.Fatalf("%+v %v", rec, err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	r.gone("out.pid")
	r.gone("out.sleep")
	if got := r.settle(c.CopyID); got.State != contract.CopyStateWorking || got.Check != nil || exists(checkDir(rec)) {
		t.Errorf("%+v", got)
	}
}

// A check does not fill the disk with its checkout.
func TestCheckOnAFullDisk(t *testing.T) {
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	real := diskFree
	defer func() { diskFree = real }()
	diskFree = func(string) (int64, int64, error) { return 1 << 20, 1 << 30, nil }
	if got, err := r.e.Check(ctx, c.CopyID, ""); contract.CopyRefusalOf(err) != contract.CopyRefusalDiskFull {
		t.Errorf("%+v %v", got, err)
	}
	if rec, err := r.e.load(c.CopyID); err != nil || rec.Copy.State != contract.CopyStateWorking || exists(checkDir(rec)) {
		t.Errorf("%+v %v", rec, err)
	}
	diskFree = real
	r.check(c.CopyID, contract.CopyStateReady)
}

// The log keeps the newest output, however much a script writes.
func TestCheckLog(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("yes 'some words to fill the log' | head -c 25000000; echo the end; exit 1\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	r.check(c.CopyID, contract.CopyStateCheckFailed)
	if said := r.log(c.CopyID); len(said) > contract.LogMaxBytes || len(said) < contract.LogMaxBytes/2 || !strings.HasSuffix(said, "the end\n") {
		t.Errorf("%d bytes, the end is %q", len(said), said[max(0, len(said)-100):])
	}
}

// A check works in every kind of repository: with the refs in the format reftable, in a sparse checkout, and for a
// project that is a worktree of a bare one.
// Whatever a script does with git stays in the check's own repository, and it sees the project's branches and tags there, but
// not the owner's stash.
func TestCheckStaysInItsRepository(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.git(r.dir, "tag", "v1")
	r.withScripts("[ \"$(git for-each-ref --format='%(refname:short)' | tr '\\n' ' ')\" = 'lunafold/fix-login main v1 ' ] || exit 3\n"+
		"echo x >>b.txt && git stash -q && git stash drop -q && git tag -d v1 && git tag v2 && git branch mine && git config user.name Kim &&\n"+
		"git commit -q --allow-empty -m mine && git update-ref -d refs/heads/main && git pack-refs --all && git remote add origin nowhere || exit 4\n"+
		": >.git/index.lock; : >.git/packed-refs.lock; : >.git/HEAD.lock\n", "exit 0\n")
	c := r.work("Fix login", "a.txt", "a2\n")
	r.write("shop/b.txt", "the owner's\n")
	r.git(r.dir, "stash", "-q")
	r.update(c.CopyID, contract.CopyStateWorking)
	have := func() string {
		locks, _ := filepath.Glob(r.path("shop/.git/*.lock"))
		return strings.Join([]string{r.git(r.dir, "for-each-ref"), r.git(r.dir, "stash", "list"), r.git(r.dir, "worktree", "list"), r.git(r.dir, "log", "-g", "--format=%H %gs"),
			r.read("shop/.git/config"), r.read("shop/.git/packed-refs"), strings.Join(locks, " ")}, "\n")
	}
	before := have()
	r.check(c.CopyID, contract.CopyStateReady)
	if after := have(); after != before {
		t.Errorf("the project has\n%s\nhad\n%s", after, before)
	}
	r.git(r.dir, "stash", "pop", "-q")
	if r.read("shop/b.txt") != "the owner's\n" {
		t.Error("the owner's stash is lost")
	}
}

func TestCheckInOtherRepositories(t *testing.T) {
	for name, set := range map[string]func(r *rig){
		"reftable": func(r *rig) {
			if exec.Command("git", "init", "-q", "--ref-format=reftable", filepath.Join(r.t.TempDir(), "probe")).Run() != nil {
				r.t.Skip("this git has no reftable")
			}
			r.git(r.dir, "refs", "migrate", "--ref-format=reftable")
		},
		"sparse": func(r *rig) { r.git(r.dir, "sparse-checkout", "set", "in") },
		"bare": func(r *rig) {
			r.git(r.root, "clone", "-q", "--bare", "shop", "shop.git")
			if err := os.RemoveAll(r.dir); err != nil {
				r.t.Fatal(err)
			}
			r.git(r.path("shop.git"), "worktree", "add", "-q", "../shop", "main")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.write("shop/in/f", "1\n")
			r.write("shop/out/f", "1\n")
			r.withScripts("cat in/f; [ -d out ] && echo out; git log -1 --format=%s\n", "exit 0\n")
			set(r)
			s := scripts{r.read("shop/" + contract.CopyCheckScript), r.read("shop/" + contract.CopyCopyScript)}
			p, err := r.e.projectAt(ctx, r.dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.e.approve(ctx, p, s); err != nil {
				t.Fatal(err)
			}
			c := r.work("Fix login", "in/f", "2\n")
			c = r.merge(c.CopyID, contract.CopyStateMerged)
			want := "2\nout\nFix login\n"
			if name == "sparse" {
				want = "2\nFix login\n"
			}
			if said := r.log(c.CopyID); said != "== .lunafold/copy.sh make\n== .lunafold/check.sh\n"+want {
				t.Errorf("it said %q", said)
			}
			if r.read("shop/in/f") != "2\n" || r.status(r.dir) != "" {
				t.Errorf("merged: %s", r.status(r.dir))
			}
			if _, err := r.e.Undo(ctx, c.CopyID); err != nil || r.read("shop/in/f") != "1\n" || r.status(r.dir) != "" {
				t.Errorf("undone: %v %s", err, r.status(r.dir))
			}
		})
	}
}

// The text that runs is the target's, or the folder's when git does not track it, and only one that the owner saw.
func TestScriptsAt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, err := r.e.projectAt(ctx, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	at := func(want scripts) {
		t.Helper()
		if got, err := r.e.scriptsAt(ctx, p, "main"); err != nil || got != want {
			t.Errorf("%q %v, want %q", got, err, want)
		}
	}
	at(scripts{})
	// A pipe, which nobody writes to, and a link that leads out of the project are no scripts.
	r.write("outside.sh", "outside\n")
	if err := errors.Join(os.Mkdir(r.path("shop/.lunafold"), 0o755), syscall.Mkfifo(r.path("shop/.lunafold/check.sh"), 0o644),
		os.Symlink("../../outside.sh", r.path("shop/.lunafold/copy.sh"))); err != nil {
		t.Fatal(err)
	}
	at(scripts{})
	if err := os.RemoveAll(r.path("shop/.lunafold")); err != nil {
		t.Fatal(err)
	}
	r.write("shop/.lunafold/check.sh", "untracked\n")
	at(scripts{check: "untracked\n"})
	r.write("shop/scripts/check", "tracked\n\n")
	if err := errors.Join(os.Remove(r.path("shop/.lunafold/check.sh")), os.Symlink("../scripts/check", r.path("shop/.lunafold/check.sh"))); err != nil {
		t.Fatal(err)
	}
	r.write("shop/.lunafold/copy.sh", "tracked copy\n")
	r.commit(r.dir, "scripts")
	r.write("shop/.lunafold/copy.sh", "edited, and not committed\n")
	s := scripts{check: "tracked\n\n", copy: "tracked copy\n"}
	at(s)

	if ok, err := r.e.approved(p, s); ok || err != nil {
		t.Errorf("approved before the owner saw it: %v", err)
	}
	if err := r.e.approve(ctx, p, s); err != nil {
		t.Fatal(err)
	}
	for _, w := range []struct {
		p    project
		s    scripts
		want bool
	}{{p, s, true}, {p, scripts{check: s.check}, true}, {p, scripts{check: s.check + "#"}, false},
		{p, scripts{check: s.copy}, false}, {project{p.dir, p.common + "x"}, s, false}} {
		if ok, err := r.engine().approved(w.p, w.s); ok != w.want || err != nil {
			t.Errorf("%+v: approved %t, %v", w, ok, err)
		}
	}
	r.write("state/copies/approved.json", "{half")
	if ok, err := r.e.approved(p, s); ok || err != nil {
		t.Errorf("a broken file: %t %v", ok, err)
	}
	if err := r.e.approve(ctx, p, s); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.e.approved(p, s); !ok || err != nil {
		t.Errorf("approved again: %t %v", ok, err)
	}
}

// A copy with another copy.sh, or without one, runs the text that the owner saw. The script finds the copy from where it
// is itself, and nothing of it stays.
func TestCopyScriptOfAnotherVersion(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("exit 0\n", "exit 0 # older\n")
	older, none, link, named := r.work("Older"), r.work("None"), r.work("Link"), r.work("Named")
	r.withScripts("exit 0\n", r.vars()+"cd \"$(dirname \"$0\")/..\" && echo \"$1 in $PWD: $(cat .lunafold/copy.sh)\" >>\"$OUT\"\n")
	r.write(older.Path+"/"+approvedFile(contract.CopyCopyScript), "left by a dead process\n")
	if err := errors.Join(os.RemoveAll(none.Path+"/.lunafold"), os.RemoveAll(link.Path+"/.lunafold"), os.Mkdir(r.path("elsewhere"), 0o755),
		os.Symlink(r.path("elsewhere"), link.Path+"/.lunafold"), os.Symlink("../b.txt", named.Path+"/"+approvedFile(contract.CopyCopyScript))); err != nil {
		t.Fatal(err)
	}
	r.git(named.Path, "checkout", "-q", "-b", "mine") // no save, which would take the link away
	r.write(named.Path+"/b.txt", "mine\n")
	for _, c := range []contract.LocalCopy{older, none, link, named} {
		if _, err := r.e.Remove(ctx, c.CopyID, false); err != nil {
			t.Fatal(err)
		}
		if has := r.git(r.dir, "ls-tree", "-r", "--name-only", "refs/lunafold/saved/"+c.CopyID+"/0"); strings.Contains(has, "approved") {
			t.Errorf("%s: the commit has %s", c.Title, has)
		}
	}
	if got, want := r.read("out"), "drop in "+older.Path+": exit 0 # older\ndrop in "+none.Path+": \ndrop in "+named.Path+": exit 0 # older\n"; got != want {
		t.Errorf("it ran as\n%swant\n%s", got, want)
	}
	if !slices.ContainsFunc(slices.Collect(maps.Values(r.saved(named.CopyID))), func(commit string) bool { return r.git(r.dir, "show", commit+":b.txt") == "mine" }) {
		t.Error("the text of the script is in the file that a link named")
	}
	if in, err := os.ReadDir(r.path("elsewhere")); err != nil || len(in) > 0 || !strings.Contains(r.log(link.CopyID), "== it cannot run here: ") {
		t.Errorf("behind the link: %v %v; it said %q", in, err, r.log(link.CopyID))
	}
}

// Whatever a commit has at .lunafold, the texts land in the checkout and nowhere else.
func TestCheckoutStaysInItsFolder(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.withScripts("cat .lunafold/check.sh; [ ! -L .lunafold ]\n", "exit 0\n")
	for name, make := range map[string]func(dir string) error{
		"a link that leads out": func(dir string) error { return os.Symlink(r.path("elsewhere"), dir) },
		"a file":                func(dir string) error { return os.WriteFile(dir, []byte("x"), 0o644) },
	} {
		if err := os.MkdirAll(r.path("elsewhere"), 0o755); err != nil {
			t.Fatal(err)
		}
		c := r.work(name)
		if err := errors.Join(os.RemoveAll(c.Path+"/.lunafold"), make(c.Path+"/.lunafold")); err != nil {
			t.Fatal(err)
		}
		c = r.check(c.CopyID, contract.CopyStateReview)
		if in, err := os.ReadDir(r.path("elsewhere")); err != nil || len(in) > 0 {
			t.Errorf("%s: %v %v", name, in, err)
		}
		if said := r.log(c.CopyID); !strings.HasSuffix(said, "check.sh; [ ! -L .lunafold ]\n") {
			t.Errorf("%s: it said %q", name, said)
		}
	}
}

func TestProgram(t *testing.T) {
	for text, want := range map[string][]string{
		"": {"sh"}, "echo x\n": {"sh"}, "#!/bin/bash -eu\nx": {"/bin/bash", "-eu"}, "#! /usr/bin/env python3\r\n": {"/usr/bin/env", "python3"},
		"#!\n": {"sh"}, "# a comment\n#!/bin/bash\n": {"sh"},
	} {
		if got := program(text); !slices.Equal(got, want) {
			t.Errorf("%q: %q", text, got)
		}
	}
}

// On a slow computer the shell hears that its second process ended before it waits for it. The sh of a Mac says so in a line of its
// own, which has no place in what a check says.
func TestTheShellSaysNothingItself(t *testing.T) {
	slow := strings.Replace(watched, "\nwait $!", "\nsleep 0.3\nwait $!", 1)
	if slow == watched {
		t.Fatal("it does not wait for its second process")
	}
	alive, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	defer alive.Close()
	cmd := exec.Command("/bin/sh", "-c", slow, "sh", "sh", "-c", "echo out; echo err >&2; exit 7")
	cmd.ExtraFiles, cmd.SysProcAttr = []*os.File{alive}, &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); string(out) != "out\nerr\n" || code != 7 {
		t.Errorf("it said %q and ended with %d, %v", out, code, err)
	}
}
