package winstart

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// startTask names the task that this program only starts, instead of running tests.
const startTask = "LUNAFOLD_TEST_START_TASK"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "daemon" {
		os.Exit(pretend())
	}
	if task := os.Getenv(startTask); task != "" {
		if err := (places{task: task}).start(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// pretend is what a copy of this program does as lunafoldw.exe: it writes its number and its arguments beside itself, and
// runs until a file "stop" is there.
func pretend() int {
	me, err := os.Executable()
	if err != nil {
		return 1
	}
	dir := filepath.Dir(me)
	text := strconv.Itoa(os.Getpid()) + " " + strings.Join(os.Args[1:], " ")
	if os.WriteFile(filepath.Join(dir, "part"), []byte(text), 0o600) != nil || os.Rename(filepath.Join(dir, "part"), filepath.Join(dir, "runs")) != nil {
		return 1
	}
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			return 0
		}
	}
	return 1
}

// copyOfMe puts this program into a folder with a space and an umlaut.
func copyOfMe(t *testing.T) string {
	t.Helper()
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "Jörg Müller")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(dir, "lunafoldw.exe")
	copyFile(t, me, to)
	return to
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err != nil || cerr != nil {
		t.Fatal(err, cerr)
	}
}

// waitFor waits up to a minute: a machine at GitHub is slow.
func waitFor(ok func() bool) bool {
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

// running waits until the copy at program runs and gives its number and arguments; the test's end stops it.
func running(t *testing.T, program string) (int, string, bool) {
	t.Helper()
	dir := filepath.Dir(program)
	var raw []byte
	ok := waitFor(func() (ok bool) {
		var err error
		raw, err = os.ReadFile(filepath.Join(dir, "runs"))
		return err == nil
	})
	if !ok {
		return 0, "", false
	}
	number, args, _ := strings.Cut(string(raw), " ")
	pid, err := strconv.Atoi(number)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600)
		waitFor(func() bool { return !proc.Alive(pid) })
	})
	return pid, args, true
}

// testPlaces are keys and a task of this test's own.
func testPlaces(t *testing.T) places {
	t.Helper()
	p, err := own()
	if err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf(`Software\LunafoldTest-%d-%d`, os.Getpid(), time.Now().UnixNano())
	p.run, p.chosen, p.env, p.task = base+`\Run`, base+`\Chosen`, base+`\Environment`, "LunafoldTest-"+filepath.Base(base)
	t.Cleanup(func() {
		for _, k := range []string{p.run, p.chosen, p.env, base} {
			_ = registry.DeleteKey(registry.CURRENT_USER, k)
		}
		_ = schtasks(context.Background(), "/delete", "/tn", p.task, "/f")
	})
	return p
}

func value(t *testing.T, key, name string) (string, uint32) {
	t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	v, kind, err := k.GetStringValue(name)
	if err != nil {
		t.Fatal(err)
	}
	return v, kind
}

func TestWindowsPathKeepsItsKind(t *testing.T) {
	const dir = `C:\Users\Jörg Müller\.lunafold\bin`
	long := strings.Repeat(`%USERPROFILE%\a folder;`, 300) + `C:\Users\Jörg\bin` // past what setx keeps
	for _, kind := range []uint32{registry.SZ, registry.EXPAND_SZ} {
		p := testPlaces(t)
		if err := p.setPath(long, kind); err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			if changed, err := p.pathAdd(dir); err != nil || changed != (i == 0) {
				t.Fatalf("call %d: %v, %v", i, changed, err)
			}
			if v, k := value(t, p.env, "Path"); v != dir+";"+long || k != kind {
				t.Fatalf("kind %d became %d: %.80q", kind, k, v)
			}
		}
		for range 2 {
			if err := p.pathRemove(dir); err != nil {
				t.Fatal(err)
			}
			if v, k := value(t, p.env, "Path"); v != long || k != kind {
				t.Fatalf("kind %d became %d: %.80q", kind, k, v)
			}
		}
	}
	p := testPlaces(t) // a user without a Path of his own
	if _, err := p.pathAdd(dir); err != nil {
		t.Fatal(err)
	}
	if v, k := value(t, p.env, "Path"); v != dir || k != registry.EXPAND_SZ {
		t.Fatalf("kind %d: %q", k, v)
	}
}

func TestWindowsPathThatIsNoText(t *testing.T) {
	p := testPlaces(t)
	k, _, err := registry.CreateKey(registry.CURRENT_USER, p.env, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if err := k.SetBinaryValue("Path", []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pathAdd(`C:\x`); err == nil {
		t.Error("written over")
	}
	if raw, _, err := k.GetBinaryValue("Path"); err != nil || len(raw) != 3 {
		t.Errorf("now % x, %v", raw, err)
	}
}

// Installed twice and removed twice. The task's program gets its arguments and outlives the job of the one that started it.
func TestWindowsStart(t *testing.T) {
	ctx := t.Context()
	p, program := testPlaces(t), copyOfMe(t)
	var task bool
	for range 2 {
		var err error
		if task, err = p.install(ctx, program); err != nil {
			t.Fatal(err)
		}
		if _, err := p.pathAdd(filepath.Dir(program)); err != nil {
			t.Fatal(err)
		}
	}
	if v, kind := value(t, p.run, runName); kind != registry.SZ || v != `"`+program+`" daemon --supervise` {
		t.Fatalf("kind %d: %s", kind, v)
	}
	if v, _ := value(t, p.env, "Path"); v != filepath.Dir(program) {
		t.Fatalf("Path is %q", v)
	}
	if there, err := p.hasTask(ctx); err != nil || there != task {
		t.Fatalf("the task is there: %t, %v", there, err)
	}
	if task {
		outlives(t, p, program)
	}
	chosen, _, err := registry.CreateKey(registry.CURRENT_USER, p.chosen, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer chosen.Close()
	if err := errors.Join(chosen.SetBinaryValue(runName, []byte{3, 0}), chosen.SetBinaryValue("OneDrive", []byte{3, 0})); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := p.remove(ctx, program); err != nil {
			t.Fatal(err)
		}
		run, err := p.runValue()
		path, _, perr := p.path()
		there, terr := p.hasTask(ctx)
		if err := errors.Join(err, perr, terr); err != nil || run != "" || path != "" || there {
			t.Fatalf("left the value %q, Path %q, the task: %t, %v", run, path, there, err)
		}
		if names, err := chosen.ReadValueNames(-1); err != nil || !slices.Equal(names, []string{"OneDrive"}) {
			t.Fatalf("under Startup apps are now %q, %v", names, err)
		}
	}
	if err := p.start(ctx); err == nil {
		t.Error("started a task that is not there")
	}
	if !task {
		t.Skip("Windows refuses this user a task: only the Run value, Path and the direct start are left")
	}
}

func outlives(t *testing.T, p places, program string) {
	t.Helper()
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	starter, err := proc.StartJob([]string{me}, t.TempDir(), append(os.Environ(), startTask+"="+p.task), null, null, null)
	if err != nil {
		t.Fatal(err)
	}
	if err := starter.Wait(); err != nil { // ends its job with everything in it
		t.Fatal(err)
	}
	pid, args, ok := running(t, program)
	if !ok {
		t.Skip("Windows took the task and did not start it: is this user signed in at the screen?")
	}
	time.Sleep(time.Second)
	if args != "daemon --supervise" || !proc.Alive(pid) {
		t.Errorf("runs with %q, alive: %t", args, proc.Alive(pid))
	}
}

func TestWindowsRemoveLeavesAnother(t *testing.T) {
	p := testPlaces(t)
	if _, err := p.install(t.Context(), `C:\other\lunafoldw.exe`); err != nil {
		t.Fatal(err)
	}
	if err := p.removeRun(program); err != nil {
		t.Fatal(err)
	}
	if v, _ := value(t, p.run, runName); !strings.Contains(v, `C:\other\`) {
		t.Errorf("the value is now %q", v)
	}
}

func TestWindowsReplacesARunningProgram(t *testing.T) {
	program := copyOfMe(t)
	cmd := exec.Command(program, "daemon")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	pid, _, ok := running(t, program)
	if !ok {
		t.Fatal("the copy does not run")
	}
	if err := os.Rename(program, program+asideMark+"1"); err != nil { // what setup does
		t.Fatal(err)
	}
	write(t, program, "new")
	RemoveOld(program)
	if raw, err := os.ReadFile(program); err != nil || string(raw) != "new" || !proc.Alive(pid) {
		t.Fatalf("%d bytes in its place, %v, the old one runs: %t", len(raw), err, proc.Alive(pid))
	}
	write(t, filepath.Join(filepath.Dir(program), "stop"), "")
	gone := waitFor(func() bool {
		RemoveOld(program)
		_, err := os.Lstat(program + asideMark + "1")
		return os.IsNotExist(err)
	})
	if !gone {
		t.Error("the old program is still there after its end")
	}
}
