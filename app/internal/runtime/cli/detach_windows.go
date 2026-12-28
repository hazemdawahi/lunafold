package cli

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// detached starts a program without this terminal's console, so closing it does not end the program.
// A job around this process still can (D-427).
func detached() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
}

// away are the ways to start the daemon, the best one first: out of the job object of this terminal or agent, so that the
// daemon and the commands that it keeps outlive it. A job object that lets nobody go refuses that.
func away() []*syscall.SysProcAttr {
	free := detached()
	free.CreationFlags |= windows.CREATE_BREAKAWAY_FROM_JOB
	return []*syscall.SysProcAttr{free, detached()}
}
