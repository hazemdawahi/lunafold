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
