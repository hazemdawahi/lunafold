//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// ownSession gives a command a session of its own, as Claude Code does. So it lives on when the agent's group is killed.
func ownSession(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// signalGroup sends a signal to a command and to what it started in its group; an error when nobody is left there.
func signalGroup(cmd *exec.Cmd, s syscall.Signal) error { return syscall.Kill(-cmd.Process.Pid, s) }
