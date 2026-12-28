package proc

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// What a command that outlives the daemon needs of Windows (D-1140, D-1142): its keeper is started apart, is known by its
// number and its beginning, and holds the command in a job object, on a console that both share.

// StartApart starts a program that lives on when this one, its console and its job object end. It has a console of its own
// without a window, and of this program's handles only files: its input, its output and its errors.
func StartApart(path string, argv []string, dir string, env []string, files [3]*os.File) (*os.Process, error) {
	env = sortedEnv((&exec.Cmd{Env: env}).Environ()) // completes it
	start := func(flags uint32) (*os.Process, error) {
		return os.StartProcess(path, argv, &os.ProcAttr{Dir: dir, Env: env, Files: files[:],
			Sys: &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | flags}})
	}
	p, err := start(windows.CREATE_BREAKAWAY_FROM_JOB)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) { // the job object around this program lets nobody go, as Task Scheduler's
		p, err = start(0)
	}
	return p, err
}

// Myself is this process: its number, and the moment in which it began as the system tells it, which is only ever compared.
func Myself() (pid int, began uint64, err error) {
	began, err = beganAt(windows.CurrentProcess())
	return os.Getpid(), began, err
}

// Runs reports whether the process with this number and exactly this beginning runs. Unlike AliveSince it says no where
// this user may not open the process: who asks looks for a program of his own, and the number is a service's by now.
func Runs(pid int, began uint64) (bool, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_ACCESS_DENIED) { // the first: nobody has it
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, 0)
	if err != nil || ev != uint32(windows.WAIT_TIMEOUT) {
		return false, err
	}
	is, err := beganAt(h)
	return err == nil && is == began, err
}

func beganAt(h windows.Handle) (uint64, error) {
	var start, exit, kernel, user windows.Filetime
	err := windows.GetProcessTimes(h, &start, &exit, &kernel, &user)
	return uint64(start.HighDateTime)<<32 | uint64(start.LowDateTime), err
}

// Kept is a command in a job object of this process, on this process's console. What it starts cannot leave the job object,
// and all of it ends when this process ends, unless LetGo came first. Not safe for concurrent use, but for Exit.
type Kept struct {
	Pid          int
	process, job windows.Handle
}

// StartKept starts app with this command line, as it is, in dir. out takes its output and its errors.
func StartKept(app, line, dir string, env []string, in, out *os.File) (*Kept, error) {
	var args [3]*uint16
	for i, s := range []string{app, line, dir} {
		var err error
		if args[i], err = windows.UTF16PtrFromString(s); err != nil {
			return nil, err
		}
	}
	block, err := envBlock((&exec.Cmd{Env: env}).Environ()) // completes it
	if err != nil {
		return nil, err
	}
	job, err := newJob(0)
	if err != nil {
		return nil, err
	}
	var pi windows.ProcessInformation
	if err := createInJob(job, args[0], args[1], args[2], block, []*os.File{in, out, out}, 0, &pi); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	_ = windows.CloseHandle(pi.Thread)
	return &Kept{Pid: int(pi.ProcessId), process: pi.Process, job: job}, nil
}

// Exit waits for the command itself to end and gives its exit code. What it started can run on.
func (k *Kept) Exit() (code uint32, err error) {
	if _, err = windows.WaitForSingleObject(k.process, windows.INFINITE); err == nil {
		err = windows.GetExitCodeProcess(k.process, &code)
	}
	return code, err
}

// jobAccounting is JOBOBJECT_BASIC_ACCOUNTING_INFORMATION (winnt.h), which x/sys lacks. Its times are in 100 ns.
type jobAccounting struct {
	user, kernel, periodUser, periodKernel int64
	pageFaults, all, active, terminated    uint32
}

// Look is how many programs are in the job object now, and the processor time of all that ever were.
func (k *Kept) Look() (running int, used time.Duration, err error) {
	var a jobAccounting
	err = windows.QueryInformationJobObject(k.job, windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&a)), uint32(unsafe.Sizeof(a)), nil)
	return int(a.active), time.Duration(a.user+a.kernel) * 100, err
}

// Names are the files of the programs that are in the job object now.
func (k *Kept) Names() (names []string) {
	var list struct { // JOBOBJECT_BASIC_PROCESS_ID_LIST
		assigned, listed uint32
		pids             [1024]uintptr
	}
	err := windows.QueryInformationJobObject(k.job, windows.JobObjectBasicProcessIdList,
		uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil)
	if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
		return nil
	}
	for _, pid := range list.pids[:min(int(list.listed), len(list.pids))] {
		if name := programOf(uint32(pid)); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func programOf(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	path := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(path))
	if windows.QueryFullProcessImageName(h, 0, &path[0], &n) != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(path[:n]))
}

// Kill ends everything in the job object. It returns before the last of it is gone.
func (k *Kept) Kill() error { return windows.TerminateJobObject(k.job, 1) }

// LetGo has what is in the job object live on when this process ends.
func (k *Kept) LetGo() error {
	var none windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	_, err := windows.SetInformationJobObject(k.job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&none)), uint32(unsafe.Sizeof(none)))
	return err
}

var setConsoleCtrlHandler = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")

// HearCtrlC has this process, and what it starts from now on, hear Ctrl+C. Whoever started it can have switched that off,
// and it is inherited: a process group of its own does it.
func HearCtrlC() error {
	if ok, _, err := setConsoleCtrlHandler.Call(0, 0); ok == 0 {
		return err
	}
	return nil
}

// CtrlC presses Ctrl+C for every program on this process's console. This process hears it too: without signal.Notify for
// os.Interrupt it ends.
func CtrlC() error { return windows.GenerateConsoleCtrlEvent(windows.CTRL_C_EVENT, 0) }

// SpeakUTF8 has the programs on this process's console read and write UTF-8 where they ask the console for its code page.
func SpeakUTF8() error {
	const utf8 = 65001
	return errors.Join(windows.SetConsoleCP(utf8), windows.SetConsoleOutputCP(utf8))
}
