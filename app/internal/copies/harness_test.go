//go:build unix

package copies

import (
	"encoding/json"
	"io/fs"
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
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// TestMain gives git a home without settings and a name, and the usual umask, with which it gives files their modes: nothing
// of this computer's reaches it. A test sets no variable for that, so it can run beside others.
func TestMain(m *testing.M) {
	syscall.Umask(0o022)
	const known = "COPIES_TEST_HOME" // set in a process that a test started
	home := ""
	if os.Getenv(known) == "" {
		var err error
		if home, err = os.MkdirTemp("", "copies-home-"); err != nil {
			panic(err)
		}
		for k, v := range map[string]string{
			known: home, "HOME": home, "GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_SYSTEM": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
			"GIT_AUTHOR_NAME": "Sam", "GIT_AUTHOR_EMAIL": "sam@example.invalid", "GIT_COMMITTER_NAME": "Sam", "GIT_COMMITTER_EMAIL": "sam@example.invalid",
		} {
			_ = os.Setenv(k, v)
		}
	}
	code := m.Run()
	if home != "" {
		_ = os.RemoveAll(home)
	}
	os.Exit(code)
}

// rig is a project of the real git in a temporary folder, with an engine beside it.
type rig struct {
	t     *testing.T
	e     *Engine
	clock *fakes.Clock
	// root is the folder above the project (dir), as git names it.
	root, dir string
	// changed are the states that CopiesDeps.Changed told, in order.
	changed []contract.CopyState
}

// newRig makes a project "shop" on main with one commit of a.txt, b.txt and a .gitignore.
func newRig(t *testing.T) *rig {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir()) // on macOS the temporary folder is behind a link
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, clock: fakes.NewClock(time.UnixMilli(1797431405000)), root: root, dir: filepath.Join(root, "shop")}
	r.write("shop/a.txt", "a1\n")
	r.write("shop/b.txt", "b1\n")
	r.write("shop/.gitignore", ".env\nnode_modules/\n*.db\n")
	r.git(r.dir, "init", "-q", "-b", "main", ".")
	for _, tidies := range []string{"maintenance.autoDetach", "gc.autoDetach"} { // git tidies up while its command runs, not while a test copies the folder
		r.git(r.dir, "config", tidies, "false")
	}
	r.commit(r.dir, "one")
	r.e = r.engine()
	return r
}

// engine is another engine on the same state folder, as another process has it.
func (r *rig) engine() *Engine {
	r.t.Helper()
	e, err := newEngine(contract.CopiesDeps{StateDir: filepath.Join(r.root, "state"), Clock: r.clock,
		HasKey:  func(line string) bool { return strings.Contains(line, "KEY-SHAPED") },
		Changed: func(c contract.LocalCopy) { r.changed = append(r.changed, c.State) }})
	if err != nil {
		r.t.Fatal(err)
	}
	return e
}

// git runs the real git in dir as the person at the computer would, and fails the test when it fails.
func (r *rig) git(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit commits everything in dir and returns the commit.
func (r *rig) commit(dir, message string) string {
	r.t.Helper()
	r.git(dir, "add", "-A")
	r.git(dir, "commit", "-q", "-m", message)
	return r.git(dir, "rev-parse", "HEAD")
}

// status is `git status --porcelain` of dir on one line, "" for a clean folder.
func (r *rig) status(dir string) string {
	r.t.Helper()
	return strings.ReplaceAll(r.git(dir, "status", "--porcelain"), "\n", "; ")
}

// write writes a file; rel is below root, an absolute path stays.
func (r *rig) write(rel, content string) {
	r.t.Helper()
	p := r.path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// read is a file's content, "(none)" when there is no file.
func (r *rig) read(rel string) string {
	r.t.Helper()
	b, err := os.ReadFile(r.path(rel))
	if os.IsNotExist(err) {
		return "(none)"
	}
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func (r *rig) path(rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(r.root, filepath.FromSlash(rel))
}

// standIn puts a program of that name first on the PATH: a shell script with this text. $REAL is the program it hides.
func (r *rig) standIn(name, text string) {
	r.t.Helper()
	r.t.Setenv("PATH", r.standInPath(name, text))
	if r.e != nil {
		r.e = r.engine() // the scripts of this engine see the new PATH too
	}
}

// standInPath is the PATH with such a program first.
func (r *rig) standInPath(name, text string) string {
	r.t.Helper()
	hidden, err := exec.LookPath(name)
	if err != nil {
		hidden = "/nowhere/" + name
	}
	dir := r.t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nREAL="+hidden+"\n"+text+"\n"), 0o755); err != nil {
		r.t.Fatal(err)
	}
	return dir + string(os.PathListSeparator) + os.Getenv("PATH")
}

// newCopy makes a copy of the project, and fails the test when it cannot be made.
func (r *rig) newCopy(title string) contract.LocalCopy {
	r.t.Helper()
	c, err := r.e.Make(ctx, r.dir, title)
	if err != nil {
		r.t.Fatalf("Make %q: %v", title, err)
	}
	r.clock.Advance(time.Second) // an id begins with its time: the next copy is newer
	return c
}

// list is List of the project around dir ("" = of all) by an engine that knows nothing yet, as another process has it.
func (r *rig) list(dir string) []contract.LocalCopy {
	r.t.Helper()
	copies, err := r.engine().List(ctx, dir)
	if err != nil {
		r.t.Fatalf("List %s: %v", dir, err)
	}
	return copies
}

// refused fails the test when err is not that refusal.
func (r *rig) refused(err error, want contract.CopyRefusal) {
	r.t.Helper()
	if contract.CopyRefusalOf(err) != want {
		r.t.Errorf("refusal %q, want %q: %v", contract.CopyRefusalOf(err), want, err)
	}
}

// tree is everything below dir, by path: a file's mode and content, a link's target. The .git at its top is left out.
func (r *rig) tree(dir string) map[string]string {
	r.t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(dir, path)
		switch {
		case err != nil:
			return err
		case rel == ".git" && d.IsDir():
			return fs.SkipDir
		case rel == ".git" || d.IsDir():
			return nil
		case d.Type() == fs.ModeSymlink:
			files[rel], err = os.Readlink(path)
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		files[rel] = fi.Mode().String() + " "
		if fi.Size() > contract.CopyIncludeFileMaxBytes {
			files[rel] += strconv.FormatInt(fi.Size(), 10) + " bytes"
		} else {
			files[rel] += r.read(path)
		}
		return nil
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return files
}

// frozen keeps everything below root as it is now. Each call of what it returns brings that back.
func (r *rig) frozen() (thaw func()) {
	r.t.Helper()
	kept := filepath.Join(r.t.TempDir(), "root")
	run := func(args ...string) {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			r.t.Fatalf("%s: %v %s", args[0], err, out)
		}
	}
	run("cp", "-Rp", r.root, kept)
	return func() {
		r.t.Helper()
		if err := removeAll(r.root); err != nil {
			r.t.Fatal(err)
		}
		run("cp", "-Rp", kept, r.root)
	}
}

// inOther is the variable that makes TestInOther call the engine, in a process that a test can kill.
const inOther = "COPIES_TEST_IN_OTHER"

type otherCall struct {
	State, Do, On string
	Now           int64
}

func TestInOther(t *testing.T) {
	var c otherCall
	if json.Unmarshal([]byte(os.Getenv(inOther)), &c) != nil {
		t.Skip("only for other tests")
	}
	e, err := newEngine(contract.CopiesDeps{StateDir: c.State, Clock: fakes.NewClock(time.UnixMilli(c.Now)), HasKey: func(string) bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	switch c.Do {
	case "make":
		_, err = e.Make(ctx, c.On, "Fix login")
	case "discard":
		_, err = e.Remove(ctx, c.On, false)
	case "restore":
		_, err = e.Restore(ctx, c.On)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// other is a call of the engine in another process.
func (r *rig) other(do, on string) *exec.Cmd {
	call, _ := json.Marshal(otherCall{State: filepath.Join(r.root, "state"), Do: do, On: on, Now: r.clock.Now().UnixMilli()})
	cmd := exec.Command(os.Args[0], "-test.run=^TestInOther$")
	cmd.Env = append(os.Environ(), inOther+"="+string(call))
	return cmd
}

// killed calls the engine in another process that is killed, and reports false when the call ended before that. at is a
// shell pattern for "<number> <arguments>" of the git command at whose start both are killed, or, with after, that long
// into it. That git ends after the process: on a busy computer a killed one can run on for a moment, and would see a git
// that failed. Without at, only the process is killed after that time: the git that runs then goes on.
func (r *rig) killed(do, on, at string, after time.Duration) bool {
	r.t.Helper()
	cmd := r.other(do, on)
	if at != "" {
		cmd.Env = append(cmd.Env, "COUNT="+filepath.Join(r.t.TempDir(), "count"), "AT="+at, "HALF="+strconv.FormatFloat(after.Seconds(), 'f', 3, 64),
			"PATH="+r.standInPath("git", `n=$(($(cat "$COUNT" 2>/dev/null || echo 0) + 1)); echo $n >"$COUNT"
case "$n $*" in
$AT) [ "$HALF" = 0.000 ] || { "$REAL" "$@" & sleep "$HALF"; kill -9 $!; }
	kill -9 $PPID; while kill -0 $PPID 2>/dev/null; do sleep 0.01; done; exit 1 ;;
esac
exec "$REAL" "$@"`))
	}
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	if at == "" {
		time.AfterFunc(after, func() { _ = cmd.Process.Kill() })
	}
	_ = cmd.Wait()
	if status := cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signaled() {
		return true
	}
	if !cmd.ProcessState.Success() {
		r.t.Fatalf("%s in another process: %s", do, out.String())
	}
	return false
}

// cutEach makes a call again and again in another process, which is killed at the start of another git command each time,
// and calls after for what is left then. To save time, a run of the test takes every third command, and another run takes
// others; COPIES_TEST_EVERY_CUT takes all. It returns how many commands the call needs: in the end it is not killed.
func (r *rig) cutEach(do, on string, after func(what string)) (commands int) {
	r.t.Helper()
	step := 3
	if os.Getenv("COPIES_TEST_EVERY_CUT") != "" {
		step = 1
	}
	for n := 1 + int(time.Now().UnixNano()/1000)%step; ; n += step {
		if !r.killed(do, on, strconv.Itoa(n)+" *", 0) {
			return n
		}
		after("killed at git command " + strconv.Itoa(n))
	}
}

// free waits until no process holds the lock of a copy any more: a git goes on after its caller was killed.
func (r *rig) free() {
	r.t.Helper()
	recs, err := r.e.all()
	if err != nil {
		r.t.Fatal(err)
	}
	for _, rec := range recs {
		f, err := r.e.lock(ctx, rec.Copy.CopyID)
		if err != nil {
			r.t.Fatal(err)
		}
		letGo(f)
	}
}

// states are the states of copies, for a message.
func states(copies []contract.LocalCopy) (out []string) {
	for _, c := range slices.Backward(copies) {
		out = append(out, c.Name+" "+string(c.State))
	}
	return out
}

// gitFails runs the real git in dir and returns what it prints, also when it fails.
func gitFails(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return string(out), err
}
