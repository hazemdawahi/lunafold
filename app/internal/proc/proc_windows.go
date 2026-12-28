package proc

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Alive reports whether pid still runs. A process this user may not open runs as another user. The
// wait tells one that ended from one that runs; its exit status does not, since 259 means both
// "still active" and an exit with 259.
func Alive(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER) // what a pid that nobody has gives
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, 0)
	return err != nil || ev == uint32(windows.WAIT_TIMEOUT)
}

// AliveSince is Alive for a pid that was written down at written: Windows gives a pid out again soon,
// so the process must have started before (D-428).
func AliveSince(pid int, written time.Time) bool {
	if !Alive(pid) {
		return false
	}
	start, err := started(pid)
	return err != nil || sameProcess(start, written, time.Now())
}

// Started is when pid began, by this PC's clock; false for a pid that nobody has, and for a process that has ended: Windows
// goes on naming its times while another program, such as the virus scanner, still has it open.
func Started(pid int) (time.Time, bool) {
	at, err := started(pid)
	return at, err == nil && pid > 0 && Alive(pid)
}

func started(pid int) (time.Time, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return time.Time{}, err
	}
	defer windows.CloseHandle(h)
	var start, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &start, &exit, &kernel, &user); err != nil {
		return time.Time{}, err
	}
	return time.Unix(0, start.Nanoseconds()), nil
}

// Parent is the process that started pid, while it runs. Windows keeps the number of a parent that
// ended, which can be another process's by now.
func Parent(pid int) (int, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if int(e.ProcessID) != pid {
			continue
		}
		start, err := started(pid)
		if err != nil {
			return 0, err
		}
		if parent := int(e.ParentProcessID); AliveSince(parent, start) {
			return parent, nil
		}
		return 0, errors.New("the parent process ended")
	}
	return 0, err
}

// Command is exec.CommandContext for a program that shows nothing: it gets no window. A daemon has
// no console that its children could share, so each console program would open one (D-428). The end of
// ctx ends the program and not what it started: npm, and a claude that npm installed, are batch files
// whose node runs on and keeps their output open, which is waited for agentExitWaitMs more at most.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = contract.AgentExitWaitMs * time.Millisecond
	cmd.Cancel = func() (err error) {
		// No program ends with this status by itself, as with a signal elsewhere. Go's own Kill gives 1,
		// which is "not signed in" from claude auth status.
		const killed = 1<<32 - 1
		if herr := cmd.Process.WithHandle(func(h uintptr) { err = windows.TerminateProcess(windows.Handle(h), killed) }); herr != nil {
			return herr
		}
		return err
	}
	return cmd
}
