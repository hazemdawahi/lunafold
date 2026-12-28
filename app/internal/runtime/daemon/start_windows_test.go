package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/starts"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/winstart"
)

// This program is also the tools of a test: a copy of it knows by its own name what it is.
func init() {
	self, _ := os.Executable()
	switch strings.ToLower(filepath.Base(self)) {
	case "uv.exe": // makes the Python of the project around the folder, as `uv sync` does
		dir, _ := os.Getwd()
		for ; ; dir = filepath.Dir(dir) {
			if _, err := os.Stat(filepath.Join(dir, "pyproject.toml")); err == nil {
				break
			}
			if dir == filepath.Dir(dir) {
				os.Exit(1)
			}
		}
		b, err := os.ReadFile(self)
		to := filepath.Join(dir, ".venv", "Scripts", "python.exe")
		if err := errors.Join(err, os.MkdirAll(filepath.Dir(to), 0o755), os.WriteFile(to, b, 0o755)); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	case "python.exe":
		fmt.Println(self)
		os.Exit(0)
	case "codex.exe": // says the version that stands beside it, and writes down how it was called
		version, err := os.ReadFile(filepath.Join(filepath.Dir(self), "version"))
		f, ferr := os.OpenFile(filepath.Join(filepath.Dir(self), "calls"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err := errors.Join(err, ferr); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
		fmt.Printf("codex-cli %s\n", version)
		os.Exit(0)
	case taskProgram: // what a daemon knows of itself, one line for each start
		f, err := os.OpenFile(filepath.Join(filepath.Dir(self), "says"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			os.Exit(1)
		}
		kind, kerr := elevationType()
		id, serr := signIn()
		fmt.Fprintf(f, "%d|%s|%v\n", kind, id, errors.Join(kerr, serr))
		os.Exit(0)
	}
}

const (
	taskProgram = "lunafold-task-test.exe"
	exeEnd      = ".exe"
	// longRun writes a line when it begins, and one when the test lets it end.
	longRun = "echo began>>starts.log& (for /L %i in (1,1,1200) do @if not exist go ping -n 2 127.0.0.1 >nul)& echo over>>starts.log"
)

func daemonEnv(home string) []string { return append(os.Environ(), "HOME="+home, "TEMP="+home) }

func askToStop(f *far) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return control.NewClient(config.PathsIn(filepath.Join(f.home, ".lunafold")).Socket).Shutdown(ctx)
}

func copyOfThis(t *testing.T, to string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err := errors.Join(err, os.MkdirAll(filepath.Dir(to), 0o755), os.WriteFile(to, b, 0o755)); err != nil {
		t.Fatal(err)
	}
}

// unreadable makes a file one that nobody can read until the test ends. Chmod takes no such right here, so this holds the file
// open and shares it with nobody, as some programs do.
func unreadable(t *testing.T, file string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) { // a virus scanner can still read it
		h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			t.Cleanup(func() { _ = windows.CloseHandle(h) })
			return
		}
		if time.Now().After(end) {
			t.Fatal(err)
		}
	}
}

// codexStandIn puts a codex into dir that says version and writes down how it was called, and gives the Path that finds it, by
// the name that Windows has for it. It is a program: a daemon never starts npm's codex.cmd (D-866).
func codexStandIn(t *testing.T, dir, version string) (path string) {
	t.Helper()
	copyOfThis(t, filepath.Join(dir, "codex.exe"))
	if err := os.WriteFile(filepath.Join(dir, "version"), []byte(version), 0o600); err != nil {
		t.Fatal(err)
	}
	return "Path=" + dir + ";" + filepath.Join(os.Getenv("SystemRoot"), "System32")
}

// userVariable sets a variable of this user in the registry, as Settings and an installer do, until the test ends.
func userVariable(t *testing.T, name, value string) (remove func()) {
	t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	remove = func() {
		if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			t.Error(err)
		}
	}
	t.Cleanup(func() { remove(); _ = k.Close() })
	if err := k.SetStringValue(name, value); err != nil {
		t.Fatal(err)
	}
	return remove
}

// A command has the variables that a new terminal would have now, not those of the daemon's start.
func TestWindowsTheVariablesOfANewTerminal(t *testing.T) {
	h := startHere(t, startOptions{})
	name := "LFTEST_" + rand.Text()[:8]
	have := func() string {
		t.Helper()
		env, first, err := h.d.commands.env(t.Context(), h.start("shop"))
		if err != nil || first != "" || valueOf(env, "USERPROFILE") == "" || valueOf(env, "SystemRoot") == "" {
			t.Fatalf("%q %v, %d variables", first, err, len(env))
		}
		if path := valueOf(env, "path"); !strings.HasPrefix(path, filepath.Join(h.work, "shop", ".venv", "Scripts")+";") || !strings.Contains(strings.ToLower(path), `\system32`) {
			t.Fatalf("Path is %q", path)
		}
		if slices.ContainsFunc(env, func(kv string) bool { n, _, _ := strings.Cut(kv, "="); return ours(n) }) {
			t.Fatal("it has a variable of Lunafold's")
		}
		return valueOf(env, name)
	}
	if got := have(); got != "" {
		t.Fatalf("before it is set: %q", got)
	}
	remove := userVariable(t, name, "one")
	userVariable(t, "lunafold_"+name, "two") // in small letters it is ours as well
	if got := have(); got != "one" {
		t.Fatalf("a moment after it was set: %q", got)
	}
	remove()
	if got := have(); got != "" {
		t.Fatalf("after it was deleted: %q", got)
	}
}

// When Windows gives nothing, the daemon's own variables have to do, and the output says so first.
func TestWindowsGivesNoVariables(t *testing.T) {
	h := startHere(t, startOptions{})
	c := h.d.commands
	c.shell.own = func() []string { return []string{"Path=C:\\tools", "MARKED=1", "Lunafold_Token=x"} }
	for _, ask := range []func() ([]string, error){func() ([]string, error) { return nil, windows.ERROR_ACCESS_DENIED }, func() ([]string, error) { return nil, nil }} {
		c.shell.ask = ask
		env, first, err := c.env(t.Context(), h.start("shop"))
		if err != nil || first != "[Lunafold: Windows did not give your current variables, so this runs with the ones of your last sign-in.]" ||
			valueOf(env, "MARKED") != "1" || valueOf(env, "LUNAFOLD_TOKEN") != "" || !strings.HasSuffix(valueOf(env, "PATH"), `\.venv\Scripts;C:\tools`) {
			t.Errorf("%q %v %q", first, err, env)
		}
	}
}

// cmdLine runs a line as the keeper gives it to cmd.exe.
func cmdLine(t *testing.T, dir string, env []string, line string) string {
	t.Helper()
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(system, "cmd.exe"))
	cmd.Dir, cmd.Env = dir, env
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + line + `"`, CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("%s: %v %s", line, err, out)
	}
	return strings.TrimSpace(string(out))
}

// The first half of the first training makes the Python, and the second half takes it: from the project's folder and below it.
func TestWindowsAPythonThatTheFirstHalfMakes(t *testing.T) {
	h := startHere(t, startOptions{})
	tools := t.TempDir()
	copyOfThis(t, filepath.Join(tools, "uv.exe"))
	copyOfThis(t, filepath.Join(tools, "python.exe")) // the one that he has already
	ask := h.d.commands.shell.ask
	h.d.commands.shell.ask = func() ([]string, error) { env, err := ask(); return inFront(env, []string{tools}), err }
	for project, cwd := range map[string]string{"one": "one", "two": "two/api"} {
		h.write(t, project+"/.git/HEAD", "ref: refs/heads/main\n")
		h.write(t, project+"/pyproject.toml", "")
		h.write(t, cwd+"/x.py", "")
		env, _, err := h.d.commands.env(t.Context(), h.start(cwd))
		if err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(h.work, project, ".venv", "Scripts", "python.exe")
		if got := cmdLine(t, filepath.Join(h.work, filepath.FromSlash(cwd)), env, "uv sync && python x.py"); !strings.EqualFold(got, want) {
			t.Errorf("from %s it is %s, want %s", cwd, got, want)
		}
	}
}

// A conda that is not on Path works from its own list, for `conda run` and for `conda activate`.
func TestWindowsConda(t *testing.T) {
	base := os.Getenv("CONDA") // GitHub's machine says it so
	if _, err := os.Stat(filepath.Join(base, "condabin", "conda.bat")); base == "" || err != nil {
		t.Skip("no Miniconda on this machine")
	}
	h := startHere(t, startOptions{})
	h.write(t, "../.conda/environments.txt", filepath.Join(base, "envs", "gone")+"\r\n"+base+"\r\n")
	env, _, err := h.d.commands.env(t.Context(), h.start("shop"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h.work, "shop")
	// An environment is a folder with conda's history. Made by hand, since without a network `conda create` fails on a machine
	// that has no list of the packages yet.
	empty := filepath.Join(t.TempDir(), "lf-empty")
	if err := errors.Join(os.MkdirAll(filepath.Join(empty, "conda-meta"), 0o755), os.WriteFile(filepath.Join(empty, "conda-meta", "history"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{`conda activate "` + empty + `" && set CONDA_PREFIX`, `conda run -p "` + empty + `" cmd /d /c set CONDA_PREFIX`} {
		if got := cmdLine(t, dir, env, line); !strings.Contains(strings.ToLower(got), strings.ToLower("CONDA_PREFIX="+empty)) {
			t.Errorf("%s says %q", line, got)
		}
	}
	if got := cmdLine(t, dir, env, `conda activate base && python -c "import sys; print(sys.prefix)"`); !strings.EqualFold(got, base) {
		t.Errorf("the Python of the base is in %q, want %q", got, base)
	}
}

// The command has a variable of the user, and no file below ~/.lunafold has its value.
func TestWindowsTheEnvironmentIsInNoFile(t *testing.T) {
	mark, name := "Zq7-marked-"+rand.Text(), "LFTEST_"+rand.Text()[:8]
	userVariable(t, name, mark)
	f := newFar(t)
	f.write("applied", "5")
	f.run()
	f.ask(jobA, "echo %"+name+"%>>starts.log")
	f.wait("the command", func() bool { return f.lines() != "" })
	f.wait("the note of its end", func() bool { return f.note(jobA, "started").EndedAt > 0 }) // now the keeper moves no file any more
	f.stop()
	if f.lines() != mark+"\n" {
		t.Fatalf("the command did not have it: %q", f.lines())
	}
	files := 0
	if err := filepath.WalkDir(filepath.Join(f.home, ".lunafold"), func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		if files++; bytes.Contains(b, []byte(mark)) {
			t.Errorf("%s has it", path)
		}
		return err
	}); err != nil || files < 5 {
		t.Fatal(files, err)
	}
}

// An update puts a new lunafold.exe in the place of the one that keeps a command. The old one stays for as long as it runs.
func TestWindowsAnUpdateBesideACommand(t *testing.T) {
	f := newFar(t)
	f.write("applied", "5")
	f.run()
	f.ask(jobA, longRun)
	f.wait("the command", func() bool { return f.lines() == "began\n" })
	f.is(jobA, "started")
	f.stop()
	f.install()
	old := func() (names []string) {
		names, _ = filepath.Glob(f.program + ".old-*")
		return names
	}
	was := old()
	winstart.RemoveOld(f.program)
	if left := old(); len(was) == 0 || len(left) == 0 {
		t.Fatalf("the program that keeps the command is gone: %v, then %v", was, left)
	}
	f.run()
	if r := f.ask(jobA, longRun); r.State != contract.JobStartRuns {
		t.Fatalf("after the update: %+v", r)
	}
	f.write("work/shop/go", "")
	f.wait("its end", func() bool { return strings.HasSuffix(f.lines(), "over\n") })
	f.wait("the end of the old program", func() bool { winstart.RemoveOld(f.program); return len(old()) == 0 })
	if ids := f.ids(); f.lines() != "began\nover\n" || !slices.Equal(ids, []string{jobA}) {
		t.Fatalf("%q, jobs %v", f.lines(), ids)
	}
}

// A daemon with an administrator's full rights takes no command, says none of the four capabilities, and doctor says why.
func TestWindowsAnAdministratorTakesNoCommands(t *testing.T) {
	four := []contract.Capability{contract.CapabilityJobs, contract.CapabilityJobStart, contract.CapabilityData, contract.CapabilityDataRelay}
	for _, full := range []bool{false, true} {
		e := newEnv(t)
		e.opts.rights = func() (bool, error) { return full, nil }
		c, _ := e.start(t)
		said := 0
		for _, one := range e.router.Hellos()[0].Capabilities {
			if slices.Contains(four, one) {
				said++
			}
		}
		checks, err := c.Doctor(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		line, there := checksByID(checks)["commands"]
		if want := map[bool]int{false: 4, true: 0}[full]; said != want || there != full {
			t.Fatalf("full rights %v: it says %d of the four, and doctor %+v", full, said, line)
		}
	}
}

// Windows says of this program which rights it has and in which sign-in it runs, the same each time.
func TestWindowsWhoThisIs(t *testing.T) {
	kind, err := elevationType()
	if err != nil || kind < 1 || kind > 3 {
		t.Fatalf("the type of the token is %d, %v", kind, err)
	}
	full, err := fullRights()
	if err != nil || full != (kind == elevationFull) {
		t.Fatal(full, err)
	}
	id, err := signIn()
	if err != nil || strings.HasPrefix(id, "0:0 ") || strings.HasSuffix(id, " 0") {
		t.Fatalf("the sign-in is %q, %v", id, err)
	}
	if again, _ := signIn(); again != id || lifeID() != lifeID() {
		t.Fatalf("the sign-in is %q, then %q", id, again)
	}
	t.Logf("the type of this token is %d, the sign-in %s", kind, id)
}

// What the scheduled task starts never has full rights, and it is in the same sign-in when the task starts it again.
func TestWindowsADaemonOfTheTask(t *testing.T) {
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	program := filepath.Join(dir, taskProgram)
	copyOfThis(t, program)
	xml := filepath.Join(dir, "task.xml")
	if err := os.WriteFile(xml, winstart.TaskXML(me.User.Sid.String(), program), 0o600); err != nil {
		t.Fatal(err)
	}
	tasks := func(args ...string) error {
		out, err := exec.Command("schtasks.exe", args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	name := "Lunafold-test-" + rand.Text()
	if err := tasks("/create", "/tn", name, "/xml", xml, "/f"); err != nil {
		t.Skipf("Windows refuses this user a task: %v", err)
	}
	t.Cleanup(func() { _ = tasks("/delete", "/tn", name, "/f") })
	var said []string
	for n := 1; n <= 2; n++ {
		if err := tasks("/run", "/tn", name); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(time.Minute); len(said) < n; time.Sleep(100 * time.Millisecond) {
			b, _ := os.ReadFile(filepath.Join(dir, "says"))
			if said = strings.Split(strings.TrimSpace(string(b)), "\n"); said[0] == "" {
				said = nil
			}
			if len(said) < n && time.Now().After(end) {
				if n == 1 {
					t.Skip("Windows took the task and did not start it: is this user signed in at the screen?")
				}
				t.Fatal("the task did not start it a second time")
			}
		}
	}
	t.Logf("the type of the token, the sign-in and the error: %q", said)
	kind, rest, _ := strings.Cut(said[0], "|")
	if kind == strconv.Itoa(elevationFull) || !strings.HasSuffix(rest, "|<nil>") || said[1] != said[0] {
		t.Fatalf("a daemon of the task says %q", said)
	}
}

// allData is a data layer whose big files the router all knows.
type allData struct{ node.BigFiles }

func (allData) Said(context.Context, string, string) ([]contract.FreshFile, error) { return nil, nil }

// Windows names Lunafold while a command runs, also after a wake, and no longer when its results are home. Only an
// administrator may ask Windows for it.
func TestWindowsStaysAwakeForACommand(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	var said []byte // what powercfg said last
	named := func() bool {
		t.Helper()
		out, err := exec.Command(filepath.Join(system, "powercfg.exe"), "/requests").CombinedOutput()
		if err != nil {
			t.Skipf("powercfg does not say it: %v %s", err, out)
		}
		said = out
		return strings.Contains(string(out), "One of your other computers needs this PC now.")
	}
	named()
	e := newEnv(t)
	e.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"devices":[{"deviceId":"`+askerID+`","name":"MacBook Air","kind":"laptop"}]}`)
	})
	e.router.Handle("GET /v1/data/missing", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"files":0,"bytes":0}`) })
	e.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"projects":[]}`) })
	s := &startSyncer{Syncer: e.syncer}
	s.applied.Store(5)
	e.opts.TestHooks = false // else nothing holds this computer
	e.opts.Components.Syncer = func(contract.SyncDeps) (contract.Syncer, error) { return s, nil }
	var d *Daemon
	e.opts.commands = func(of *Daemon) (h starts.Host, o startOptions) { d = of; return of.jobs.ForStarts(), o }
	shop := filepath.Join(filepath.Dir(e.paths.Root), "work", "shop")
	if err := os.MkdirAll(shop, 0o755); err != nil {
		t.Fatal(err)
	}
	e.start(t)
	d.data = allData{BigFiles: d.data}
	t.Cleanup(func() { _ = d.jobs.Store.Stop(context.Background(), nil, contract.JobStopperOwner, 0) })
	if err := e.router.Push(&contract.JobStartMsg{JobID: jobA, SpaceID: e.spaceID, Cwd: "shop", Command: longRun, Seq: 5,
		From: contract.JobFrom{DeviceID: askerID}}); err != nil {
		t.Fatal(err)
	}
	wait := func(what string, is func() bool) {
		t.Helper()
		for end := time.Now().Add(2 * time.Minute); !is(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				note, err := os.ReadFile(filepath.Join(e.paths.StateDir, "starts", jobA+".json"))
				t.Fatalf("it did not come: %s. The start says %s %v, and powercfg %s", what, note, err, said)
			}
		}
	}
	wait("the command", func() bool { _, err := os.Stat(filepath.Join(shop, "starts.log")); return err == nil })
	wait("the name in powercfg", named)
	d.Hub.Dispatch(contract.PowerDidWake, 0)
	time.Sleep(time.Second)
	if !named() {
		t.Fatal("after a wake nothing holds this PC")
	}
	if err := os.WriteFile(filepath.Join(shop, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wait("the end of it", func() bool { return !named() })
	if start, ok := d.commands.starts.Of(jobA); !ok || start.EndSeq == 0 {
		t.Fatalf("it let go before the results were said: %+v %v", start, ok)
	}
	wait("the end in its note", func() bool { // which is saved a moment after everybody here heard of it
		var n struct{ EndSeq int64 }
		b, err := os.ReadFile(filepath.Join(e.paths.StateDir, "starts", jobA+".json"))
		return err == nil && json.Unmarshal(b, &n) == nil && n.EndSeq > 0
	})
}
