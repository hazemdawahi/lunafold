package profiles

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// inOwnGroup keeps cmd from opening a console window. The end of its context ends cmd alone, not what it started.
func inOwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// ntResumeProcess lets a process go on that was started suspended: os/exec does not give away its thread.
var ntResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// startOwned starts cmd in a job object, so that end stops it and what it started. The end of its context and of this
// process, however it comes, do the same. The caller still waits for cmd, and calls end also after that.
func startOwned(cmd *exec.Cmd) (end func(), err error) {
	job, err := windows.CreateJobObject(nil, nil) // no child inherits the handle, so its end is the job's
	if err != nil {
		return nil, err
	}
	end = sync.OnceFunc(func() { _ = windows.CloseHandle(job) })
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		end()
		return nil, err
	}
	inOwnGroup(cmd)
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED // it starts nothing before it is in the job
	if cmd.Cancel != nil {                                    // it has a context
		cmd.Cancel = func() error { end(); return nil }
	}
	if err := cmd.Start(); err != nil {
		end()
		return nil, err
	}
	if err := intoJob(job, uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		end()
		return nil, err
	}
	return end, nil
}

func intoJob(job windows.Handle, pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return err
	}
	if status, _, _ := ntResumeProcess.Call(uintptr(process)); status != 0 {
		return windows.NTStatus(status)
	}
	return nil
}

// asOwnerOfHome changes nothing: no runner runs here.
func asOwnerOfHome(*exec.Cmd) error { return nil }
