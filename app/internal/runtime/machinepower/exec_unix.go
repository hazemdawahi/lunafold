//go:build !windows

package machinepower

import (
	"os/exec"
	"syscall"
)

// apart gives cmd a session of its own, which is asked to end when cmd's context ends.
func apart(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
}

// endLeft kills what is left of cmd's session.
func endLeft(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
