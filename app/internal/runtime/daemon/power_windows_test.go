package daemon

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
)

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	procSendMessage = user32.NewProc("SendMessageW")
	procGetClass    = user32.NewProc("GetClassNameW")
	ntdll           = windows.NewLazySystemDLL("ntdll.dll")
)

// powerWindows are the hidden windows of the daemons that this process ran and runs.
func powerWindows(t *testing.T) (found []uintptr) {
	t.Helper()
	each := windows.NewCallback(func(w windows.HWND, _ uintptr) uintptr {
		var pid uint32
		_, _ = windows.GetWindowThreadProcessId(w, &pid)
		var class [64]uint16
		_, _, _ = procGetClass.Call(uintptr(w), uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
		if pid == uint32(os.Getpid()) && strings.HasPrefix(windows.UTF16ToString(class[:]), "Lunafold ") {
			found = append(found, uintptr(w))
		}
		return 1
	})
	if err := windows.EnumWindows(each, nil); err != nil {
		t.Fatal(err)
	}
	return found
}

// At a sign-out Windows asks the daemon's window whether the session may end, then says that it does (D-429).
func TestSignOutInTheMiddleOfAReply(t *testing.T) {
	const (
		queryEndSession, endSession, closeWindow = 0x0011, 0x0016, 0x0010
		closeApp, logoff                         = 0x1, 0x80000000
	)
	budget := time.Duration(contract.WindowsShutdownBudgetMs) * time.Millisecond
	begin := func(t *testing.T) (r *reply, send func(msg, wparam, lparam uintptr) uintptr) {
		before := powerWindows(t)
		r = startReply(t, power.Start)
		after := slices.DeleteFunc(powerWindows(t), func(w uintptr) bool { return slices.Contains(before, w) })
		if len(after) != 1 {
			t.Fatalf("the daemon opened %d windows", len(after))
		}
		window := after[0]
		return r, func(msg, wparam, lparam uintptr) uintptr {
			answer, _, _ := procSendMessage.Call(window, msg, wparam, lparam)
			return answer
		}
	}
	ask := func(t *testing.T, send func(msg, wparam, lparam uintptr) uintptr) {
		t.Helper()
		began := time.Now()
		if answer := send(queryEndSession, 0, logoff); answer != 1 {
			t.Fatalf("the session may not end: %d", answer)
		}
		if took := time.Since(began); took > 2*time.Second {
			t.Fatalf("the question was answered after %s", took)
		}
	}
	t.Run("the session ends", func(t *testing.T) {
		r, send := begin(t)
		ask(t, send)
		began := time.Now()
		if answer := send(endSession, 1, logoff); answer != 0 {
			t.Fatalf("WM_ENDSESSION was answered with %d", answer)
		}
		took := time.Since(began)
		t.Logf("saved in %s", took)
		if took > budget {
			t.Fatalf("the end of the session took %s, more than the %s that Windows gives", took, budget)
		}
		r.saved(t)
	})
	t.Run("it is called off", func(t *testing.T) {
		r, send := begin(t)
		ask(t, send)
		if answer := send(endSession, 0, logoff); answer != 0 {
			t.Fatalf("WM_ENDSESSION was answered with %d", answer)
		}
		r.saved(t)
		waitFor(t, func() bool {
			st, err := r.c.Status(context.Background())
			return err == nil && st.Awake && st.Router.Connected
		})
		// The hub is told right after the daemon counts itself as awake.
		waitFor(t, func() bool {
			return len(fakews.OfType[*contract.PresenceAwakeMsg](r.e.router))+len(r.e.router.Hellos()) >= 2
		})
	})
	t.Run("an installer asks", func(t *testing.T) {
		r, send := begin(t)
		if answer := send(queryEndSession, 0, closeApp); answer != 1 {
			t.Fatalf("the installer was answered with %d", answer)
		}
		send(endSession, 1, closeApp)
		send(closeWindow, 0, 0)
		time.Sleep(time.Second)
		if len(r.sleepings()) != 0 || r.released() != 0 || !r.replying() {
			t.Fatalf("%d sleepings, %d releases; the agent replies: %v", len(r.sleepings()), r.released(), r.replying())
		}
	})
}

const (
	hubEnv   = "LUNAFOLD_DAEMON_TEST_HUB"   // the hub of the daemon that TestFrozenDaemonProgram is
	agentEnv = "LUNAFOLD_DAEMON_TEST_AGENT" // a folder: this program is a daemon with an agent, or that agent
)

// TestFrozenDaemonProgram is no test: it is the daemon that the next one suspends, with an agent that replies.
func TestFrozenDaemonProgram(t *testing.T) {
	hub := os.Getenv(hubEnv)
	if hub == "" {
		t.Skip("only as a program")
	}
	r := newReply(t, power.Start)
	if err := config.Update(r.e.paths.ConfigFile, func(c *contract.LaptopConfig) error { c.RouterURL = hub; return nil }); err != nil {
		t.Fatal(err)
	}
	r.e.start(t)
	fmt.Println(r.e.spaceID)
	waitFor(t, r.replying)
	fmt.Println("replies")
	go func() {
		for r.replying() {
			time.Sleep(20 * time.Millisecond)
		}
		fmt.Println("stopped")
	}()
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// Modern Standby pauses the daemon's process, sometimes without a word, and lets it run again. The daemon notices the
// pause, says hello again, and does what the hub says of its session (D-186, D-429): it goes on with a lease that it still
// has, and ends the agent of one that ran out meanwhile.
func TestDaemonAfterItsProcessWasSuspended(t *testing.T) {
	for _, c := range []struct {
		pause time.Duration
		kept  bool
	}{{20 * time.Second, true}, {90 * time.Second, false}} {
		t.Run(c.pause.String(), func(t *testing.T) {
			t.Parallel()
			hub := fakews.New(t)
			cmd := exec.Command(os.Args[0], "-test.run=^TestFrozenDaemonProgram$")
			cmd.Env, cmd.Stderr = append(os.Environ(), hubEnv+"="+hub.URL), os.Stderr
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
			lines := make(chan string, 16)
			go func() {
				for sc := bufio.NewScanner(out); sc.Scan(); {
					lines <- sc.Text()
				}
				close(lines)
			}()
			line := func(want string) string {
				t.Helper()
				select {
				case got := <-lines:
					if want != "" && got != want {
						t.Fatalf("the daemon said %q, want %q", got, want)
					}
					return got
				case <-time.After(30 * time.Second):
					t.Fatalf("the daemon did not say %q", want)
					return ""
				}
			}
			create := replyRequest(line(""))
			if err := hub.Push(create); err != nil {
				t.Fatal(err)
			}
			line("replies")
			registered := func() *contract.SessionRegisterMsg {
				if l := fakews.OfType[*contract.SessionRegisterMsg](hub); len(l) > 0 {
					return l[0]
				}
				return nil
			}
			waitFor(t, func() bool { return registered() != nil })
			hub.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
				if c.kept {
					l := create.Lease
					l.SessionID, l.ExpiresAt = registered().Session.SessionID, time.Now().Add(contract.LeaseTtlMs*time.Millisecond).UnixMilli()
					w.Leases = []contract.Lease{l}
				}
			})
			h, err := windows.OpenProcess(windows.PROCESS_SUSPEND_RESUME, false, uint32(cmd.Process.Pid))
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(h)
			if status, _, _ := ntdll.NewProc("NtSuspendProcess").Call(uintptr(h)); status != 0 {
				t.Fatalf("NtSuspendProcess: %#x", status)
			}
			time.Sleep(c.pause)
			if n := len(hub.Hellos()); n != 1 {
				t.Fatalf("%d hellos from a suspended daemon", n)
			}
			if status, _, _ := ntdll.NewProc("NtResumeProcess").Call(uintptr(h)); status != 0 {
				t.Fatalf("NtResumeProcess: %#x", status)
			}
			began := time.Now()
			waitFor(t, func() bool { return len(hub.Hellos()) > 1 })
			t.Logf("hello again %s after the pause", time.Since(began))
			if !c.kept {
				line("stopped")
				return
			}
			select {
			case got := <-lines:
				t.Fatalf("the daemon %s although it kept its session", got)
			case <-time.After(3 * time.Second):
			}
		})
	}
}

func init() {
	dir := os.Getenv(agentEnv)
	if dir == "" {
		return
	}
	switch os.Args[1] {
	case "daemon":
		daemonWithAgent(dir)
	case "agent":
		tool := exec.Command(os.Args[0], "tool")
		if err := tool.Start(); err != nil {
			panic(err)
		}
		fmt.Println(os.Getpid(), tool.Process.Pid)
	}
	time.Sleep(time.Hour)
}

// daemonWithAgent is a daemon whose agent runs a tool: it writes the pids of all three down.
func daemonWithAgent(dir string) {
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		panic(err)
	}
	out, childOut, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	if _, err := proc.StartJob([]string{os.Args[0], "agent"}, dir, os.Environ(), null, childOut, null); err != nil {
		panic(err)
	}
	var agent, tool int
	if _, err := fmt.Fscan(out, &agent, &tool); err != nil {
		panic(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "runs"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		panic(err)
	}
	now := time.Now().UnixNano()
	fmt.Fprintf(f, "%d %d\n%d %d\n%d %d\n", os.Getpid(), now, agent, now, tool, now)
	_ = f.Close()
	for {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			os.Exit(0)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Somebody ends lunafold.exe in the Task Manager while an agent runs a tool: the agent and its tool end with it, the
// supervisor starts the daemon again, and no second supervisor gets in (D-427, D-428).
func TestDaemonEndedInTheTaskManager(t *testing.T) {
	dir := t.TempDir()
	o := SuperviseOptions{Paths: config.PathsIn(filepath.Join(dir, ".lunafold")), Program: os.Args[0], Env: append(os.Environ(), agentEnv+"="+dir)}
	done := make(chan error, 1)
	go func() { done <- Supervise(context.Background(), o) }()
	runs := filepath.Join(dir, "runs")
	waitFor(t, func() bool { return len(pidsIn(runs)) == 3 })
	first := runsIn(runs)
	for _, r := range first {
		if !r.alive() {
			t.Fatalf("pid %d of %v does not run", r.pid, first)
		}
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(first[0].pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if err := windows.TerminateProcess(h, 1); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !slices.ContainsFunc(first, programRun.alive) })
	waitFor(t, func() bool { return len(pidsIn(runs)) == 6 })
	if err := Supervise(context.Background(), o); !contract.IsCode(err, contract.CodeAlreadyExists) {
		t.Fatalf("a second supervisor: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the supervisor outlives the daemon")
	}
	waitFor(t, func() bool { return !slices.ContainsFunc(runsIn(runs), programRun.alive) })
}
