package proc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// programEnv names what the test binary does when a test starts it as a program.
const programEnv = "LUNAFOLD_PROC_TEST_PROGRAM"

var programs = map[string]func(){
	"wait":  func() { _, _ = io.Copy(io.Discard, os.Stdin) }, // until its input ends
	"sleep": func() { time.Sleep(time.Hour) },
	"batch": func() { // as cmd.exe runs node for npm: the child has its output too
		child := exec.Command(os.Args[0])
		child.Env, child.Stdout = asProgram("sleep"), os.Stdout
		if err := child.Start(); err != nil {
			panic(err)
		}
		fmt.Println(child.Process.Pid)
		time.Sleep(time.Hour)
	},
	"answer": func() {
		in, _ := io.ReadAll(os.Stdin)
		fmt.Printf("%q %s %q", os.Args[1:], os.Getenv("SAY"), in)
		fmt.Fprint(os.Stderr, "no answer")
		os.Exit(3)
	},
}

func TestMain(m *testing.M) {
	if run := programs[os.Getenv(programEnv)]; run != nil {
		run()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func asProgram(name string) []string { return append(os.Environ(), programEnv+"="+name) }

// startWaiting starts a program that runs until end is called; end returns once it is gone.
func startWaiting(t *testing.T) (cmd *exec.Cmd, end func()) {
	t.Helper()
	cmd = Command(context.Background(), os.Args[0])
	cmd.Env = asProgram("wait")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd, func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAlive(t *testing.T) {
	now := time.Now()
	if !Alive(os.Getpid()) || !AliveSince(os.Getpid(), now) {
		t.Fatal("this process does not run")
	}
	cmd, end := startWaiting(t)
	pid := cmd.Process.Pid
	if !Alive(pid) || !AliveSince(pid, time.Now()) {
		t.Fatalf("pid %d does not run", pid)
	}
	end()
	if Alive(pid) || AliveSince(pid, time.Now()) {
		t.Fatalf("pid %d still runs after its end", pid)
	}
}

// A process began between the moments before and after its start, as far as the clocks of the systems tell it.
func TestStarted(t *testing.T) {
	const near = 100 * time.Millisecond
	before := time.Now()
	cmd, end := startWaiting(t)
	after := time.Now()
	if at, ok := Started(cmd.Process.Pid); !ok || at.Before(before.Add(-near)) || at.After(after.Add(near)) {
		t.Errorf("it began at %s (%v), want between %s and %s", at, ok, before, after)
	}
	if at, ok := Started(os.Getpid()); !ok || at.After(before) {
		t.Errorf("this process began at %s (%v), before %s", at, ok, before)
	}
	end()
	for _, pid := range []int{cmd.Process.Pid, 0, -1} {
		if at, ok := Started(pid); ok {
			t.Errorf("pid %d, that nobody has, began at %s", pid, at)
		}
	}
}

func TestSortedEnv(t *testing.T) {
	env := []string{"PATH=b", "ComSpec=c", `=D:=D:\y`, "A_B=3", "path2=x=y", `=C:=C:\x`, "AB=1", "a=2"}
	want := []string{`=D:=D:\y`, `=C:=C:\x`, "a=2", "AB=1", "A_B=3", "ComSpec=c", "PATH=b", "path2=x=y"}
	if got := sortedEnv(env); !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
	if env[0] != "PATH=b" {
		t.Fatal("the caller's list was sorted")
	}
}

// D-428: a pid that Windows gave out again belongs to a process that started after it was written down.
func TestSameProcess(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 21, h, m, 0, 0, time.UTC) }
	for _, c := range []struct {
		name                string
		start, written, now time.Time
		want                bool
	}{
		{"it started, then its pid was written down", at(9, 0), at(9, 1), at(12, 0), true},
		{"written down in the moment it started", at(9, 0), at(9, 0), at(12, 0), true},
		{"written down right after it started, by a clock that moves in steps", at(9, 0).Add(15 * time.Millisecond), at(9, 0), at(12, 0), true},
		{"another process has the pid a moment later", at(9, 0).Add(50 * time.Millisecond), at(9, 0), at(12, 0), false},
		{"another process has the pid now", at(11, 0), at(9, 1), at(12, 0), false},
		{"the clock was two hours fast at the start and was set right since", at(14, 0), at(12, 5), at(12, 10), true},
	} {
		if got := sameProcess(c.start, c.written, c.now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// The end of the time ends a program with the child that it started, which still has its output, and what it wrote
// until then is there. One that ends by itself gives its output and its exit status.
func TestOutput(t *testing.T) {
	out, err := Output(context.Background(), time.Second, append(asProgram("answer"), "SAY=hello"), os.Args[0], "a b", "c")
	if want := `["a b" "c"] hello ""`; string(out) != want || err == nil || !strings.Contains(err.Error(), "3") {
		t.Fatalf("%q, %v, want %q and exit status 3", out, err, want)
	}

	const limit = 2 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	began := time.Now()
	out, err = Output(ctx, time.Second, asProgram("batch"), os.Args[0])
	took := time.Since(began)
	var pid int
	if _, serr := fmt.Sscan(string(out), &pid); serr != nil || err == nil {
		t.Fatalf("%q, %v, want the pid of a child", out, err)
	}
	if took > limit+10*time.Second {
		t.Errorf("it took %s", took)
	}
	for end := time.Now().Add(10 * time.Second); Alive(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the child still runs")
		}
	}

	if _, err := Output(context.Background(), time.Second, nil, "no-such-program"); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("a program that is not there: %v", err)
	}
}
