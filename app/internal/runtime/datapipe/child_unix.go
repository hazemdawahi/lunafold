//go:build !windows

package datapipe

import (
	"os/exec"
	"syscall"
)

// apart gives cmd a session of its own.
func apart(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// endAll kills cmd with everything it started.
func endAll(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
