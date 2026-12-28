package proc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A Ctrl+C reaches every program on a console, so no test sends one itself: it starts a program as a terminal starts the
// daemon, without a console and with Ctrl+C switched off, and that one starts the program that keeps the command.
const (
	keptDir   = "LUNAFOLD_PROC_TEST_DIR"   // where the output and the report go
	keptChild = "LUNAFOLD_PROC_TEST_CHILD" // the command
	keptAct   = "LUNAFOLD_PROC_TEST_ACT"   // what its keeper does with it
)

// report is what the keeper saw.
type report struct {
	Keeper, Command int
	Code            uint32
	Heard           int // how often it heard its own Ctrl+C
	Left            int
	Names           []string
	After           int // what was there when all was over
	Used            time.Duration
	Err             string
}

func init() {
	programs["daemon"] = func() {
		null := must(os.OpenFile(os.DevNull, os.O_RDWR, 0))
		must(StartApart(os.Args[0], []string{os.Args[0]}, os.TempDir(), asProgram("keeper"), [3]*os.File{null, null, null}))
	}
	programs["keeper"] = func() {
		var r report
		err := keepOne(&r)
		if err != nil {
			r.Err = err.Error()
		}
		dir := os.Getenv(keptDir)
		b := must(json.Marshal(r))
		if err := errors.Join(os.WriteFile(filepath.Join(dir, "part"), b, 0o600),
			os.Rename(filepath.Join(dir, "part"), filepath.Join(dir, "report"))); err != nil {
			panic(err)
		}
		if os.Getenv(keptAct) == "wait" {
			time.Sleep(time.Hour)
		}
	}
	programs["saves"] = func() {
		hears := make(chan os.Signal, 4)
		signal.Notify(hears, os.Interrupt)
		fmt.Println("ready")
		<-hears
		select {
		case <-hears:
			fmt.Println("gave up")
			os.Exit(4)
		case <-time.After(time.Second):
		}
		page, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleOutputCP").Call()
		fmt.Println("saved on page", page, "window", consoleWindow())
		os.Exit(3)
	}
	programs["works"] = func() { // a batch that has used some time: Windows counts it in steps of about 16 ms
		var made, gone, kernel, user windows.Filetime
		for kernel == (windows.Filetime{}) && user == (windows.Filetime{}) {
			if err := windows.GetProcessTimes(windows.CurrentProcess(), &made, &gone, &kernel, &user); err != nil {
				panic(err)
			}
		}
		programs["batch"]()
	}
	programs["leaves"] = func() { fmt.Println(startChild("sleep", nil).Process.Pid) }
	programs["raw"] = func() {
		in, err := io.ReadAll(os.Stdin)
		fmt.Printf("%q %q %v", os.Args, in, err)
		fmt.Fprint(os.Stderr, " and errors")
		os.Exit(int(windows.STATUS_CONTROL_C_EXIT))
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

const rawLine = ` "a b" c\d \"e\" %PATH%` // behind the program's own name

func keepOne(r *report) error {
	r.Keeper = os.Getpid()
	if err := HearCtrlC(); err != nil {
		return err
	}
	hears := make(chan os.Signal, 8)
	signal.Notify(hears, os.Interrupt)
	if err := SpeakUTF8(); err != nil {
		return err
	}
	dir := os.Getenv(keptDir)
	out, err := os.Create(filepath.Join(dir, "out"))
	if err != nil {
		return err
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	k, err := StartKept(os.Args[0], `"`+os.Args[0]+`"`+rawLine, dir, asProgram(os.Getenv(keptChild)), null, out)
	if err != nil {
		return err
	}
	r.Command = k.Pid
	said := func() bool { st, err := out.Stat(); return err == nil && st.Size() > 0 }
	for end := time.Now().Add(20 * time.Second); !said() && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	switch os.Getenv(keptAct) {
	case "wait":
		return nil
	case "press":
		if err := CtrlC(); err != nil {
			return err
		}
	case "kill":
		if err := k.Kill(); err != nil {
			return err
		}
	}
	if r.Code, err = k.Exit(); err != nil {
		return err
	}
	if os.Getenv(keptAct) == "let go" {
		// Windows can count the command itself for a moment after its end. The keeper looks again too (jobs/keeper).
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if r.Left, _, err = k.Look(); err != nil {
				return err
			}
			if r.Left <= 1 || time.Now().After(end) {
				break
			}
		}
		r.Names = k.Names()
		return k.LetGo()
	}
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if r.After, r.Used, err = k.Look(); err != nil || r.After == 0 {
			break
		}
	}
	r.Heard = len(hears)
	return err
}

// keptBy runs a command behind a daemon and a keeper, and gives what the keeper saw and what the command wrote.
func keptBy(t *testing.T, child, act string) (r report, out string) {
	t.Helper()
	dir := t.TempDir()
	daemon := exec.Command(os.Args[0])
	daemon.Env = append(asProgram("daemon"), keptDir+"="+dir, keptChild+"="+child, keptAct+"="+act, "GORACE=atexit_sleep_ms=0")
	daemon.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
	if b, err := daemon.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	for end := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(dir, "report"))
		if err == nil {
			if err := json.Unmarshal(b, &r); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatal("the keeper says nothing")
		}
	}
	if act != "wait" {
		waitGone(t, []int{r.Keeper}) // the folder is free then
	}
	b, err := os.ReadFile(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Err != "" {
		t.Fatalf("the keeper: %s; the command: %s", r.Err, b)
	}
	return r, string(b)
}

// D-1142: a daemon that a terminal started has no console and does not hear Ctrl+C, and its children inherit that. All the
// same one Ctrl+C, and only one, reaches a command that its keeper holds, on a console without a window that speaks UTF-8.
func TestWindowsCtrlCReachesTheCommand(t *testing.T) {
	r, out := keptBy(t, "saves", "press")
	if r.Code != 3 || r.Heard != 1 || r.After != 0 || strings.TrimSpace(strings.ReplaceAll(out, "\r", "")) != "ready\nsaved on page 65001 window 0" {
		t.Fatalf("%+v\n%s", r, out)
	}
}

// Its line reaches the command as it is. Its input is empty, its output and its errors are one file, and its exit code has 32 bits.
func TestWindowsKeptGetsItsLineAsItIs(t *testing.T) {
	r, out := keptBy(t, "raw", "")
	want := fmt.Sprintf("%q %q <nil> and errors", []string{os.Args[0], "a b", `c\d`, `"e"`, "%PATH%"}, "")
	if out != want || r.Code != 3221225786 {
		t.Fatalf("%+v\n%s\nwant\n%s", r, out, want)
	}
}

func TestWindowsKillEndsAllThatIsKept(t *testing.T) {
	r, out := keptBy(t, "works", "kill")
	var below int
	if _, err := fmt.Sscan(out, &below); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if r.Code != 1 || r.After != 0 || r.Used <= 0 || r.Used > time.Minute {
		t.Fatalf("%+v", r)
	}
	waitGone(t, []int{r.Command, below})
}

// D-1140: nothing runs that nobody can stop.
func TestWindowsKeptEndsWithItsKeeper(t *testing.T) {
	r, out := keptBy(t, "batch", "wait")
	var below int
	if _, err := fmt.Sscan(out, &below); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !Alive(r.Command) || !Alive(below) {
		t.Fatal("the command does not run")
	}
	keeper, err := os.FindProcess(r.Keeper)
	if err != nil {
		t.Fatal(err)
	}
	defer keeper.Release()
	began := time.Now()
	if err := keeper.Kill(); err != nil {
		t.Fatal(err)
	}
	waitGone(t, []int{r.Keeper, r.Command, below})
	t.Logf("STATUS a command is gone %s after its keeper", time.Since(began).Round(time.Millisecond))
}

func TestWindowsLetGoLivesOn(t *testing.T) {
	r, out := keptBy(t, "leaves", "let go")
	var below int
	if _, err := fmt.Sscan(out, &below); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	left, err := os.FindProcess(below)
	if err != nil {
		t.Fatalf("what the command left behind ended with its keeper: %v", err)
	}
	defer waitGone(t, []int{below})
	defer left.Release()
	defer left.Kill()
	time.Sleep(time.Second)
	if name := filepath.Base(os.Args[0]); !Alive(below) || r.Code != 0 || r.Left != 1 || !slices.Equal(r.Names, []string{name}) {
		t.Fatalf("alive: %t, %+v", Alive(below), r)
	}
}

// D-1140: a process is known by its number and its beginning. A number that a service has now is not the keeper's.
func TestWindowsRunsIsExact(t *testing.T) {
	me, began, err := Myself()
	if err != nil {
		t.Fatal(err)
	}
	cmd, end := startWaiting(t)
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid)) // its number stays taken
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	its, err := beganAt(h)
	if err != nil {
		t.Fatal(err)
	}
	if is, err := Runs(cmd.Process.Pid, its); err != nil || !is {
		t.Errorf("a program that runs: %t, %v", is, err)
	}
	end()
	for name, c := range map[string]struct {
		pid   int
		began uint64
		want  bool
	}{
		"this process":               {me, began, true},
		"it began a moment later":    {me, began - 1, false},
		"it began a moment earlier":  {me, began + 1, false},
		"a program that has ended":   {cmd.Process.Pid, its, false},
		"one of the system":          {4, began, false},
		"the number of nobody":       {0, began, false},
		"a number that nobody gives": {1<<32 - 4, began, false},
	} {
		if is, err := Runs(c.pid, c.began); err != nil || is != c.want {
			t.Errorf("%s: %t, %v", name, is, err)
		}
	}
}
