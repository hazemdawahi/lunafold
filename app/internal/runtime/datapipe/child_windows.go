package datapipe

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// The data pipe is switched on nowhere, and on Windows least: what ssh starts is not ended with it here.

func apart(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

func endAll(cmd *exec.Cmd) { _ = cmd.Process.Kill() }
