package proc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// tree is what the program "tree" prints: the processes below it, how a child that asked to leave
// the job was refused, and its console's window.
type tree struct {
	Pids      []int
	Breakaway string
	Window    uintptr
}

func init() {
	programs["tree"] = func() {
		var out tree
		out.Pids = append(out.Pids, startChild("wait", nil).Process.Pid)
		// As node does with every child (libuv's src/win/process.c): a job that lets the child's own
		// children go.
		inner, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			panic(err)
		}
		limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK | windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
		if _, err := windows.SetInformationJobObject(inner, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
			panic(err)
		}
		shell := startChild("shell", &inner)
		out.Pids = append(out.Pids, shell.Process.Pid, readPid(shell))
		leaving := exec.Command(os.Args[0])
		leaving.Env = asProgram("wait")
		leaving.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
		if err := leaving.Start(); err != nil {
			out.Breakaway = err.Error()
		} else {
			out.Pids = append(out.Pids, leaving.Process.Pid)
		}
		out.Window = consoleWindow()
		_ = json.NewEncoder(os.Stdout).Encode(out)
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
	// shell starts a child once it is in the inner job, and names it.
	programs["shell"] = func() {
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Println(startChild("sleep", nil).Process.Pid)
		time.Sleep(time.Hour)
	}
	programs["owner"] = func() {
		null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
		if err != nil {
			panic(err)
		}
		in, hold, err := os.Pipe()
		if err != nil {
			panic(err)
		}
		j, err := StartJob([]string{os.Args[0]}, os.TempDir(), asProgram("tree"), in, os.Stdout, null)
		if err != nil {
			panic(err)
		}
		time.Sleep(time.Hour)
		_ = hold.Close() // open until here: the program ends with its owner, not with its input
		_ = j.Kill()
	}
	programs["orphan"] = func() { fmt.Println(startChild("sleep", nil).Process.Pid) }
	programs["say"] = func() {
		dir, _ := os.Getwd()
		in, _ := io.ReadAll(os.Stdin)
		fmt.Printf("%q %s %s %s", os.Args[1:], os.Getenv("SAY"), dir, in)
		fmt.Fprint(os.Stderr, "to the log")
		os.Exit(3)
	}
}

// startChild starts one of the programs; in a job it waits for a line on its input first.
func startChild(name string, job *windows.Handle) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = asProgram(name)
	in, err := cmd.StdinPipe()
	if err != nil {
		panic(err)
	}
	if job != nil {
		out, err := cmd.StdoutPipe()
		if err != nil {
			panic(err)
		}
		pipes[cmd] = out
	}
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	if job != nil {
		h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
		if err != nil {
			panic(err)
		}
		if err := windows.AssignProcessToJobObject(*job, h); err != nil {
			panic(err)
		}
		_, _ = io.WriteString(in, "in the job\n")
	}
	return cmd
}

var pipes = map[*exec.Cmd]io.Reader{}

func readPid(cmd *exec.Cmd) (pid int) {
	if _, err := fmt.Fscan(pipes[cmd], &pid); err != nil {
		panic(err)
	}
	return pid
}

func consoleWindow() uintptr {
	w, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	return w
}

// startJob starts a program in a job, with pipes for its input and output.
func startJob(t *testing.T, name string, args ...string) (j *Job, in, out, log *os.File) {
	t.Helper()
	childIn, in, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	out, childOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	log, childLog, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	j, err = StartJob(append([]string{os.Args[0]}, args...), t.TempDir(), append(asProgram(name), "SAY=hello"), childIn, childOut, childLog)
	for _, f := range []*os.File{childIn, childOut, childLog} {
		_ = f.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Kill() })
	return j, in, out, log
}

func waitGone(t *testing.T, pids []int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for slices.ContainsFunc(pids, Alive) {
		if time.Now().After(deadline) {
			t.Fatalf("of %v some still run", pids)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// D-428: a job holds the program, what it starts and what that starts from a job which lets it go,
// as node's children do; ending the job, or the program, ends all of them. None has a window.
func TestJobEndsEverythingInIt(t *testing.T) {
	for name, end := range map[string]func(j *Job, in *os.File){
		"killed":                       func(j *Job, _ *os.File) { _ = j.Kill() },
		"the program ended on its own": func(_ *Job, in *os.File) { _ = in.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			j, in, out, _ := startJob(t, "tree")
			var got tree
			if err := json.NewDecoder(out).Decode(&got); err != nil {
				t.Fatal(err)
			}
			if len(got.Pids) != 3 || got.Breakaway == "" {
				t.Fatalf("a child left the job: %+v", got)
			}
			if got.Window != 0 {
				t.Fatalf("the program has a window: %#x", got.Window)
			}
			for _, pid := range got.Pids {
				if !Alive(pid) {
					t.Fatalf("pid %d of %v does not run", pid, got.Pids)
				}
			}
			end(j, in)
			err := j.Wait()
			if killed := name == "killed"; (err != nil) != killed {
				t.Fatalf("Wait: %v", err)
			}
			waitGone(t, append(got.Pids, j.Pid))
			if err := j.Kill(); err != nil {
				t.Fatalf("Kill after the end: %v", err)
			}
		})
	}
}

// The job ends with the process that holds it, however that ends: no agent outlives a daemon that
// crashed, nor does the agent's claude or the tool that it runs.
func TestJobEndsWithItsOwner(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = asProgram("owner")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var got tree
	if err := json.NewDecoder(out).Decode(&got); err != nil {
		t.Fatal(err)
	}
	for _, pid := range got.Pids {
		if !Alive(pid) {
			t.Fatalf("pid %d of %v does not run", pid, got.Pids)
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	waitGone(t, got.Pids)
}

func TestJobPassesArgumentsEnvironmentAndHandles(t *testing.T) {
	args := []string{"-test.run=none", `with "quotes" and \`, "", "ü"}
	j, in, out, log := startJob(t, "say", args...)
	if _, err := io.WriteString(in, "input"); err != nil {
		t.Fatal(err)
	}
	_ = in.Close()
	said, _ := io.ReadAll(out)
	logged, _ := io.ReadAll(log)
	if err := j.Wait(); err == nil || !strings.Contains(err.Error(), "3") {
		t.Fatalf("Wait: %v, want exit status 3", err)
	}
	if s := string(said); !strings.HasPrefix(s, fmt.Sprintf("%q hello ", args)) || !strings.HasSuffix(s, " input") {
		t.Fatalf("said %s", s)
	}
	if string(logged) != "to the log" {
		t.Fatalf("logged %s", logged)
	}
	if _, err := StartJob([]string{"no-such-program"}, t.TempDir(), nil, nil, nil, nil); err == nil {
		t.Fatal("a missing program started")
	}
}

// A program that ran out of time leaves the child it started, which still has its output. Nobody waits
// for that child, and the program's exit status is not one of its own.
func TestCommandEndsAtItsTimeLimit(t *testing.T) {
	const limit = 2 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := Command(ctx, os.Args[0])
	cmd.Env = asProgram("batch")
	began := time.Now()
	out, err := cmd.Output()
	took := time.Since(began)
	var pid int
	if _, serr := fmt.Sscan(string(out), &pid); serr != nil {
		t.Fatalf("no child in %q: %v", out, serr)
	}
	defer func() {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	}()
	var ended *exec.ExitError
	if !errors.As(err, &ended) || ended.ExitCode() == 1 || !Alive(pid) {
		t.Fatalf("%v; the child runs: %v", err, Alive(pid))
	}
	if most := limit + contract.AgentExitWaitMs*time.Millisecond + 10*time.Second; took > most {
		t.Fatalf("it took %s, more than %s", took, most)
	}
}

// A process that ended counts as gone while somebody still holds a handle on it, and a pid counts
// only for the process that had it when it was written down.
func TestAliveIsAboutTheProcess(t *testing.T) {
	cmd, end := startWaiting(t)
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	end()
	if Alive(cmd.Process.Pid) {
		t.Fatal("a process that ended is alive")
	}
	if AliveSince(os.Getpid(), time.Now().Add(-24*time.Hour)) {
		t.Fatal("this process had its pid before it started")
	}
}

func TestParent(t *testing.T) {
	cmd, end := startWaiting(t)
	defer end()
	if pid, err := Parent(cmd.Process.Pid); err != nil || pid != os.Getpid() {
		t.Fatalf("parent %d %v, want %d", pid, err, os.Getpid())
	}
	orphan := Command(context.Background(), os.Args[0])
	orphan.Env = asProgram("orphan")
	out, err := orphan.Output()
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscan(string(out), &pid); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	}()
	if parent, err := Parent(pid); err == nil {
		t.Fatalf("parent %d of a process whose parent ended", parent)
	}
}
