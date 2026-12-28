package datapipe

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// A Windows PC has no pipe to a server (data-moves.md §3.4), so nothing here is ever started. It gives and takes through the relay.

func apart(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

func endAll(cmd *exec.Cmd) { _ = cmd.Process.Kill() }
