//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"reflect"
	"syscall"
)

// tryLock takes a lock on f without waiting, for itself alone or shared. It is false when another process is in the way. The lock
// goes with f.
func tryLock(f *os.File, alone bool) (bool, error) {
	how := syscall.LOCK_SH
	if alone {
		how = syscall.LOCK_EX
	}
	err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

// ownGroup gives a command a process group of its own, as Codex does: on a Mac it lives on when the agent's group is killed. On
// Linux Codex's sandbox ends with Codex.
func ownGroup(cmd *exec.Cmd) {
	attr := &syscall.SysProcAttr{Setpgid: true}
	if f := reflect.ValueOf(attr).Elem().FieldByName("Pdeathsig"); f.IsValid() { // only Linux has it
		f.SetInt(int64(syscall.SIGKILL))
	}
	cmd.SysProcAttr = attr
}

// killGroup ends a command and what it started.
func killGroup(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
