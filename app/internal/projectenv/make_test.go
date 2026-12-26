//go:build !windows

package projectenv

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// mixed is a project with one unit of each language and a setup script.
func mixed(t testing.TB, dir string) (*machinetest.World, Needs) {
	w := machinetest.New(t, dir)
	w.Managers()
	w.Package("pnpm", "9.1.0")
	n := Needs{Root: w.Root, Setup: true, Units: []needs.Unit{
		{Language: needs.Node, Asked: "22", Manager: needs.Npm, Members: []string{"packages/*"}, Lock: "package-lock.json", Reads: []string{"package-lock.json", "package.json"}},
		{Folder: "api", Language: needs.Python, Asked: ">=3.14", Manager: needs.Pip, Reads: []string{"api/requirements.txt"}},
		{Folder: "cli", Language: needs.Go, Asked: "1.24.0", Manager: needs.GoMod, Reads: []string{"cli/go.mod"}},
		{Folder: "web", Language: needs.Node, Manager: needs.Pnpm, ManagerVersion: "9.1.0", Reads: []string{"web/package.json"}},
	}}
	return w, n
}

func write(w *machinetest.World) {
	w.Project(map[string]string{".gitignore": "node_modules\n.venv\n.env\n", ".env": "PASSWORD=of-the-project\n", "package.json": "{}", "package-lock.json": "{}",
		"api/requirements.txt": "idna\n", "cli/go.mod": "module x\n", "web/package.json": "{}",
		".lunafold/setup.sh": "echo done >> '" + w.Dir + "/setup'; env > '" + w.Dir + "/env-setup'\n"})
}

func names(steps []Step) (out []string) {
	for _, s := range steps {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s: %s %s", s.What, s.Folder, s.State, s.Why)))
	}
	return out
}

func TestMakeAProject(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "a-credential")
	w, n := mixed(t, t.TempDir())
	write(w)
	w.File(filepath.Join(w.Dir, "hook"), 0o644, `env > "$W/env-$$"`)
	var said []Step
	r, err := Make(context.Background(), w.Machine, n, func(s Step) { said = append(said, s) })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Node 22 : made", "Packages (npm) : made", "Python 3.15 api: made", "Packages (pip) api: made", "Go 1.27 cli: made", "Packages (go) cli: made",
		"Node 24 web: made", "Packages (pnpm) web: made", "Setup script : made"}
	if got := names(r.Steps); !slices.Equal(got, want) {
		t.Errorf("steps\n%s", strings.Join(got, "\n"))
	}
	if len(said) != 2*len(want) || said[0].State != machine.Running || said[0].What != "Node 22" {
		t.Errorf("said %+v", said)
	}
	tools := filepath.Join(w.Data, "tools")
	path := []string{filepath.Join(w.Root, "api/.venv/bin"), tools + "/node/22.22.1/bin", tools + "/python/cpython-3.15.0-test/bin", tools + "/go/1.27.5/bin", tools + "/pnpm/9.1.0/.bin"}
	if !slices.Equal(r.Path, path) {
		t.Errorf("path %v", r.Path)
	}
	if env := strings.Join(r.Env, " "); !strings.Contains(env, "npm_config_store_dir="+tools+"/cache/pnpm") || strings.Count(env, "npm_config_cache=") != 1 {
		t.Errorf("env %v", r.Env)
	}
	if len(r.NotDone) != 1 || !strings.HasPrefix(r.NotDone[0], "Another node, 24.11.0, is needed in web: it is the machine's own") {
		t.Errorf("not done %q", r.NotDone)
	}
	w.Clean()
	seen, _ := filepath.Glob(filepath.Join(w.Dir, "env-*"))
	if len(seen) != 5 {
		t.Errorf("%d environments", len(seen))
	}
	for _, f := range seen {
		if b, _ := os.ReadFile(f); len(b) == 0 || strings.Contains(string(b), "a-credential") || strings.Contains(string(b), "of-the-project") {
			t.Errorf("%s:\n%s", f, b)
		}
	}
	// The second time nothing is made, fetched or run.
	asked := len(w.Web.Asked())
	again, err := Make(context.Background(), w.Machine, n, nil)
	if err != nil || !slices.Equal(again.Path, r.Path) || !slices.Equal(again.Env, r.Env) || len(w.Web.Asked()) != asked || w.Read("setup") != "done" {
		t.Errorf("again %+v %v", again, err)
	}
	for _, s := range again.Steps {
		if s.State != machine.There {
			t.Errorf("again %+v", s)
		}
	}
}

// On a person's computer the same project gets its tools and what is allowed of its packages: no database, no setup script,
// and no manager for packages that may not come.
func TestMakeOnAComputer(t *testing.T) {
	w, n := mixed(t, t.TempDir())
	write(w)
	w.UvHere()
	n.Services = []needs.Service{{Kind: needs.Postgres, Port: 1, Database: "x"}}
	may := map[string]machine.Allowed{}
	broken := errors.New("the disk says no")
	w.Machine.Computer = &machine.Computer{Packages: func(_ context.Context, folder, manager string) (machine.Allowed, error) {
		if folder == "api" {
			return machine.Allowed{}, broken
		}
		one := may[folder]
		if one.Copy != "" { // the files of the project, for this install alone
			one.Copy = filepath.Join(t.TempDir(), "project")
			if err := os.CopyFS(one.Copy, os.DirFS(w.Root)); err != nil {
				t.Fatal(err)
			}
		}
		return one, nil
	}}
	make := func(want ...string) {
		t.Helper()
		r, err := Make(context.Background(), w.Machine, n, nil)
		if got := names(r.Steps); err != nil || !slices.Equal(got, want) {
			t.Errorf("%v, steps\n%s", err, strings.Join(got, "\n"))
		}
	}
	const api = "Packages (pip) api: failed the disk says no"
	make("Node 22 : made", api, "Python 3.15 api: made", "Go 1.27 cli: made", "Node 24 web: there")
	if w.Has("data/tools/pnpm") || w.Has("setup") || w.Has("project/node_modules") {
		t.Error("something came that waits")
	}
	may[""], may["web"] = machine.Allowed{Copy: "yes", Whole: true}, machine.Allowed{There: true}
	make("Node 22 : there", "Packages (npm) : made", api, "Python 3.15 api: there", "Go 1.27 cli: there", "Node 24 web: made")
	if !w.Has("project/node_modules/odd") || !w.Has("data/tools/pnpm") || w.Has("project/web/node_modules") {
		t.Error("the packages that may come, or the manager of those that are there, did not come")
	}
}

func TestMakeNothing(t *testing.T) {
	w := machinetest.New(t, t.TempDir())
	if r, err := Make(context.Background(), w.Machine, Needs{Root: w.Root}, nil); err != nil || len(r.Steps) > 0 {
		t.Errorf("%+v %v", r, err)
	}
	if entries, _ := os.ReadDir(w.Data); len(entries) > 0 {
		t.Errorf("made %v", entries)
	}
	if _, err := Make(context.Background(), Machine{}, Needs{Root: w.Root, Setup: true}, nil); err == nil {
		t.Error("a machine without anything was taken")
	}
}

func TestAStepThatFailsStopsNoOther(t *testing.T) {
	w, n := mixed(t, t.TempDir())
	write(w)
	n.Units[0].Asked = "99"
	n.Units[1].Folder = "gone"
	r, err := Make(context.Background(), w.Machine, n, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Node 99 : failed Node: nodejs.org has no Node 99 for this system", "Python gone: failed", "Go 1.27 cli: made", "Packages (go) cli: made",
		"Node 24 web: made", "Packages (pnpm) web: made", "Setup script : made"}
	got := names(r.Steps)
	for i := range got {
		if i >= len(want) || !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("steps\n%s", strings.Join(got, "\n"))
			break
		}
	}
	if len(r.NotDone) != 2 || !strings.HasPrefix(r.NotDone[0], "Node 99: ") {
		t.Errorf("not done %q", r.NotDone)
	}
}

func TestAnInstallThatHangsEndsWithTheSession(t *testing.T) {
	w, n := mixed(t, t.TempDir())
	write(w)
	w.File(filepath.Join(w.Dir, "hook"), 0o644, `sleep 300 & echo $! > "$W/child"; touch "$W/hangs"; wait`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for !w.Has("hangs") && ctx.Err() == nil {
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
	}()
	r, err := Make(ctx, w.Machine, n, nil)
	if !errors.Is(err, context.Canceled) || len(r.Steps) != 2 || r.Steps[1].State != machine.Failed {
		t.Errorf("%+v %v", r, err)
	}
	pid, _ := strconv.Atoi(w.Read("child"))
	if pid == 0 || syscall.Kill(pid, 0) == nil {
		t.Errorf("the child %d still runs", pid)
	}
	if w.Has("project/node_modules") {
		t.Error("node_modules is left")
	}
}

func TestAnInstallThatPrintsMuch(t *testing.T) {
	w, n := mixed(t, t.TempDir())
	write(w)
	n.Units = n.Units[:1]
	w.File(filepath.Join(w.Dir, "hook"), 0o644, `head -c 100000000 /dev/zero | tr '\0' x`)
	r, err := Make(context.Background(), w.Machine, n, nil)
	if err != nil || len(r.NotDone) > 0 {
		t.Fatalf("%+v %v", r, err)
	}
	st, err := os.Stat(filepath.Join(w.Data, "logs/project/packages.log"))
	if err != nil || st.Size() > contract.LogMaxBytes+10_000 {
		t.Errorf("log %v %v", st, err)
	}
}

func TestTwoSessionsAtOnce(t *testing.T) {
	w, n := mixed(t, t.TempDir())
	write(w)
	results := make([]Result, 3)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			var err error
			if results[i], err = Make(context.Background(), w.Machine, n, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	made := map[string]int{}
	for _, r := range results {
		for _, s := range r.Steps {
			if s.State == machine.Failed {
				t.Errorf("%+v", s)
			}
			if s.State == machine.Made {
				made[s.What+s.Folder]++
			}
		}
	}
	for what, count := range made {
		if count != 1 {
			t.Errorf("%s was made %d times", what, count)
		}
	}
	if len(made) != 9 || w.Read("setup") != "done" {
		t.Errorf("made %v", made)
	}
	w.Clean()
}

// killer makes the n-th program that a run starts, of those below, end the run and itself as a power cut would.
func killer(w *machinetest.World) {
	for _, name := range []string{"rm", "mkdir", "tar", "mv", "ln", "chmod", "find", "cp", "cat", "sync", "touch"} {
		w.File(filepath.Join(w.Bin, name), 0o755, "#!/bin/sh\nW='"+w.Dir+`'
if [ -f "$W/pid" ]; then
  n=$(($(/bin/cat "$W/n" 2>/dev/null || echo 0) + 1))
  echo $n > "$W/n"
  if [ "$n" = "$(/bin/cat "$W/kill")" ]; then kill -9 "$(/bin/cat "$W/pid")"; kill -9 0; fi
fi
PATH=/usr/bin:/bin
exec `+name+` "$@"
`)
	}
}

// TestChild is not a test: it is the run that is killed.
func TestChild(t *testing.T) {
	dir := os.Getenv("LUNAFOLD_TEST_PROJECTENV_WORLD")
	if dir == "" {
		t.Skip("only for TestKilledAnywhere")
	}
	w, n := mixed(t, dir)
	w.File(filepath.Join(dir, "pid"), 0o644, strconv.Itoa(os.Getpid()))
	if _, err := Make(context.Background(), w.Machine, n, nil); err != nil {
		t.Fatal(err)
	}
}

// killed runs Make for the world in dir in a process of its own, and ends that at its at-th program. at 0 ends it nowhere and
// says how many there are.
func killed(t *testing.T, dir string, at int) (places int) {
	w := machinetest.New(t, dir)
	killer(w)
	w.File(filepath.Join(dir, "kill"), 0o644, strconv.Itoa(at))
	_ = os.Remove(filepath.Join(dir, "n"))
	c := exec.Command(os.Args[0], "-test.run=^TestChild$")
	c.Env = append(os.Environ(), "LUNAFOLD_TEST_PROJECTENV_WORLD="+dir)
	out, err := c.CombinedOutput()
	if ended := err != nil && strings.Contains(err.Error(), "killed"); err != nil && !ended || ended == (at == 0) {
		t.Fatalf("%d: %v\n%s", at, err, out)
	}
	_ = os.Remove(filepath.Join(dir, "pid"))
	places, _ = strconv.Atoi(w.Read("n"))
	return places
}

// madeAfter makes the project once more after a kill, and looks at all of it.
func madeAfter(t *testing.T, dir string) {
	w, n := mixed(t, dir)
	r, err := Make(context.Background(), w.Machine, n, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range r.Steps {
		if s.State == machine.Failed {
			t.Errorf("%+v", s)
		}
	}
	for _, f := range []string{"node_modules/.lunafold", "node_modules/@s/esb/built", "api/.venv/lib/idna", "web/node_modules/@s/esb/built"} {
		if !w.Has("project/" + f) {
			t.Errorf("%s is not there: %q", f, r.NotDone)
		}
	}
	w.Clean()
	if again, err := Make(context.Background(), w.Machine, n, nil); err != nil || slices.ContainsFunc(again.Steps, func(s Step) bool { return s.State != machine.There }) {
		t.Errorf("again %+v %v", again, err)
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		for _, tmp := range []string{".new-", "fetch-", "go-", ".lunafold-tmp-", "old"} {
			if strings.HasPrefix(d.Name(), tmp) {
				t.Errorf("left: %s", path)
			}
		}
		return err
	})
}

func TestKilledAnywhere(t *testing.T) {
	begin := func(t *testing.T) string {
		w, _ := mixed(t, t.TempDir())
		write(w)
		return w.Dir
	}
	places := killed(t, begin(t), 0)
	if places < 40 {
		t.Fatalf("only %d places", places)
	}
	for at := 1; at <= places; at++ {
		t.Run(strconv.Itoa(at), func(t *testing.T) {
			t.Parallel()
			dir := begin(t)
			killed(t, dir, at)
			madeAfter(t, dir)
		})
	}
}

// The same while the folders of a project, which has other packages now, are made again.
func TestKilledWhileItIsMadeAgain(t *testing.T) {
	begin := func(t *testing.T) string {
		w, n := mixed(t, t.TempDir())
		write(w)
		w.File(filepath.Join(w.Dir, "with-workspace"), 0o644, "")
		if _, err := Make(context.Background(), w.Machine, n, nil); err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{"node_modules", "packages/a/node_modules", "api/.venv"} {
			w.File(filepath.Join(w.Root, d, "old"), 0o644, "x")
		}
		time.Sleep(2100 * time.Millisecond) // a manager writes its lock file up to 2 seconds later than the packages
		w.Project(map[string]string{"package-lock.json": `{"another":1}`, "api/requirements.txt": "idna\nattrs\n"})
		return w.Dir
	}
	places := killed(t, begin(t), 0)
	if places < 20 {
		t.Fatalf("only %d places", places)
	}
	for at := 1; at <= places; at++ {
		t.Run(strconv.Itoa(at), func(t *testing.T) {
			t.Parallel()
			dir := begin(t)
			killed(t, dir, at)
			madeAfter(t, dir)
		})
	}
}

// Packages of an old project that do not build with the newest Python install with an older one.
func TestAnOlderPythonForOldPackages(t *testing.T) {
	w := machinetest.New(t, t.TempDir())
	w.Managers()
	w.Project(map[string]string{".gitignore": ".venv\n", "requirements.txt": "multidict==6.0.4\n"})
	n := Needs{Root: w.Root, Units: []needs.Unit{{Language: needs.Python, Manager: needs.Pip, Reads: []string{"requirements.txt"}}}}
	fails := func(with, words string) {
		w.File(filepath.Join(w.Dir, "hook"), 0o644, "case $(cat .venv/pyvenv.cfg) in "+with+") echo '"+words+"'; exit 1 ;; esac")
	}
	made := func() (Result, string) {
		w.Calls()
		r, err := Make(context.Background(), w.Machine, n, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r, strings.Join(names(r.Steps), "\n")
	}
	fails("*", "error: Failed to build `multidict==6.0.4`")
	r, got := made()
	if got != "Python 3.13 : made\nPackages (pip) : failed it said \"error: Failed to build `multidict==6.0.4`\"" || w.Has("project/.venv") ||
		len(r.NotDone) != 2 || r.NotDone[0] != "They did not install with Python 3.12 and Python 3.10 either." {
		t.Errorf("%s\n%q", got, r.NotDone)
	}
	fails("*", "error: Failed to fetch https://pypi.org/x")
	if _, got = made(); !strings.Contains(got, "failed") || strings.Count(strings.Join(w.Calls(), "\n"), "uv venv") != 1 {
		t.Errorf("another reason: %s", got)
	}
	fails("*3.13*", "error: Failed to build `multidict==6.0.4`")
	r, got = made()
	if got != "Python 3.13 : there\nPackages (pip, Python 3.12) : made" || len(r.NotDone) > 0 || !strings.HasSuffix(r.Path[1], "/python/cpython-3.12.9-test/bin") {
		t.Errorf("%s\n%+v", got, r)
	}
	path := r.Path
	if r, got = made(); got != "Python 3.12 : there\nPackages (pip) : there" || !slices.Equal(r.Path, path) {
		t.Errorf("again %s\n%+v", got, r)
	}
}

// A server that takes the connection and says nothing is waited for once, not once for each unit.
func TestAServerThatNeverAnswers(t *testing.T) {
	w, n := mixed(t, t.TempDir())
	write(w)
	w.File(filepath.Join(w.Root, "more/package.json"), 0o644, "{}")
	n.Units = append(n.Units, needs.Unit{Folder: "more", Language: needs.Node, Manager: needs.Npm, Reads: []string{"more/package.json"}})
	asked, run := 0, w.Machine.Run
	w.Machine.Run = func(ctx context.Context, c Command) error {
		if c.Args[0] == "npm" && c.Args[1] != "query" {
			if asked++; c.Idle == 0 {
				t.Error("nobody watches it")
			}
			return &machine.ExitError{Name: c.Name, Err: machine.ErrIdle}
		}
		return run(ctx, c)
	}
	r, err := Make(context.Background(), w.Machine, n, nil)
	if err != nil {
		t.Fatal(err)
	}
	failed := 0
	for _, s := range r.Steps {
		if s.State == machine.Failed {
			failed++
			if s.What != "Packages (npm)" || s.Why != machine.ErrIdle.Error() {
				t.Errorf("%+v", s)
			}
		}
	}
	if asked != 1 || failed != 2 {
		t.Errorf("asked %d times, %d failed", asked, failed)
	}
}
