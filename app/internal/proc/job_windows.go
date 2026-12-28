package proc

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// procThreadAttributeJobList is PROC_THREAD_ATTRIBUTE_JOB_LIST (winbase.h), which x/sys lacks.
const procThreadAttributeJobList = 0x0002000d

// Job is a program in a job object of its own (D-428). Whatever it starts is in the job too and
// cannot leave it, and all of it ends with the job: at Kill, when the program ended, and when this
// process ends, however it ends. What it has a service start for it (a scheduled task, the Linux side
// of wsl.exe) never was in the job.
type Job struct {
	Pid     int
	process windows.Handle

	mu  sync.Mutex
	job windows.Handle // 0 once the job is over
}

// StartJob starts argv in dir with env and these standard handles, without a window.
func StartJob(argv []string, dir string, env []string, stdin, stdout, stderr *os.File) (*Job, error) {
	// os/exec cannot start a program in a job. It still finds the program and completes env.
	cmd := exec.Command(argv[0], argv[1:]...)
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	cmd.Env = env
	app, err := windows.UTF16PtrFromString(cmd.Path)
	if err != nil {
		return nil, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(argv))
	if err != nil {
		return nil, err
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, err
	}
	block, err := envBlock(cmd.Environ())
	if err != nil {
		return nil, err
	}
	job, err := newJob(0)
	if err != nil {
		return nil, err
	}
	var pi windows.ProcessInformation
	if err := createInJob(job, app, line, cwd, block, []*os.File{stdin, stdout, stderr}, windows.CREATE_NO_WINDOW, &pi); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	_ = windows.CloseHandle(pi.Thread)
	return &Job{Pid: int(pi.ProcessId), process: pi.Process, job: job}, nil
}

// alone is newJob's flag for a job that holds one program and nothing that it starts.
const alone = windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK

// newJob is a job whose processes end when its last handle closes. Without a flag it allows no breakaway:
// node puts each child into a job of its own that lets go of the child's children, and those then leave
// every job above it that allows that too.
// https://learn.microsoft.com/en-us/windows/win32/procthread/nested-jobs#creating-a-nested-job-hierarchy
func newJob(flags uint32) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil) // no child inherits the handle, so it is the last one
	if err != nil {
		return 0, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | flags}}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// EndWithThis has pid, a program that this one just started and still waits for, end when this one ends, however it ends
// (D-869). A browser that pid opened lives on. done is for afterwards.
func EndWithThis(pid int) (done func(), err error) {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	job, err := newJob(alone)
	if err != nil {
		return nil, err
	}
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	return func() { _ = windows.CloseHandle(job) }, nil
}

// createInJob creates the process inside job, so that nothing it starts can come before the job. Of
// this process's handles it inherits only its copies of files, which are its standard handles. console is
// CREATE_NO_WINDOW, or 0 for a program on this process's own console.
func createInJob(job windows.Handle, app, line, cwd *uint16, block []uint16, files []*os.File, console uint32, pi *windows.ProcessInformation) error {
	self := windows.CurrentProcess()
	std := make([]windows.Handle, len(files))
	for i, f := range files {
		if err := windows.DuplicateHandle(self, windows.Handle(f.Fd()), self, &std[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return err
		}
		defer windows.CloseHandle(std[i])
	}
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return err
	}
	defer attrs.Delete()
	jobs := []windows.Handle{job}
	if err := attrs.Update(procThreadAttributeJobList, unsafe.Pointer(&jobs[0]), unsafe.Sizeof(job)); err != nil {
		return err
	}
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&std[0]), uintptr(len(std))*unsafe.Sizeof(std[0])); err != nil {
		return err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = std[0], std[1], std[2]
	return windows.CreateProcess(app, line, nil, nil, true,
		console|windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT,
		&block[0], cwd, &si.StartupInfo, pi)
}

// envBlock is env as CreateProcess takes it: each entry ends with a NUL, the block with one more.
func envBlock(env []string) ([]uint16, error) {
	var block []uint16
	for _, kv := range sortedEnv(env) {
		u, err := windows.UTF16FromString(kv)
		if err != nil {
			return nil, err
		}
		block = append(block, u...)
	}
	return append(block, 0, 0), nil // two: an empty block needs both
}

// Wait waits for the program to end, then ends what it left running. It is called once.
func (j *Job) Wait() error {
	_, err := windows.WaitForSingleObject(j.process, windows.INFINITE)
	var code uint32
	if err == nil {
		err = windows.GetExitCodeProcess(j.process, &code)
	}
	_ = windows.CloseHandle(j.process)
	j.mu.Lock()
	_ = windows.CloseHandle(j.job)
	j.job = 0
	j.mu.Unlock()
	if err == nil && code != 0 {
		err = fmt.Errorf("exit status %d", code)
	}
	return err
}

// Kill ends the program and everything it started.
func (j *Job) Kill() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.job == 0 {
		return nil
	}
	return windows.TerminateJobObject(j.job, 1)
}

// Output runs a program without input and returns what it wrote to its standard output. The end of ctx ends it with all
// that it started: nothing leaves its job, so no program is left that could keep the output open.
func Output(ctx context.Context, _ time.Duration, env []string, name string, args ...string) ([]byte, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer null.Close()
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	job, err := StartJob(append([]string{name}, args...), dir, env, null, w, null)
	w.Close()
	if err != nil {
		return nil, err
	}
	defer context.AfterFunc(ctx, func() { _ = job.Kill() })()
	read := make(chan []byte, 1)
	go func() {
		out, _ := io.ReadAll(r)
		read <- out
	}()
	err = job.Wait()
	return <-read, err
}
