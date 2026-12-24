//go:build !windows

package basic

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const startsHere = true

// apart gives cmd a process group of its own, which ends with its context, and never runs it as root.
func apart(cmd *exec.Cmd, owner *contract.FileOwner) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if owner != nil && os.Geteuid() == 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(owner.UID), Gid: uint32(owner.GID)}
	}
}

// signalGroup sends s to a process group; one that is gone needs none.
func signalGroup(pgid int, s syscall.Signal) error {
	if err := syscall.Kill(-pgid, s); err != syscall.ESRCH {
		return err
	}
	return nil
}

// leadTerminal makes cmd the first program of a new terminal, in place of a group of its own.
func leadTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr.Setpgid, cmd.SysProcAttr.Setsid, cmd.SysProcAttr.Setctty = false, true, true
}
