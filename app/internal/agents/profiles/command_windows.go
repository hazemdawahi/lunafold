package profiles

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// inOwnGroup keeps cmd from opening a console window. The end of its context ends cmd alone, not what it started.
func inOwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// asOwnerOfHome changes nothing: no runner runs here.
func asOwnerOfHome(*exec.Cmd) error { return nil }
