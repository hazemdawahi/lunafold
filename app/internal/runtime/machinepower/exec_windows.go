package machinepower

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// apart gives cmd no window. The end of its context ends cmd alone, not what it started.
func apart(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

func endLeft(*exec.Cmd) {}
