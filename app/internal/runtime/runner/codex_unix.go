//go:build !windows

package runner

import (
	"os/exec"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// asUser makes cmd run as owner (nil: as the runner's own user), without any other group, and end with all it started when
// its context ends.
func asUser(cmd *exec.Cmd, owner *contract.FileOwner) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if owner != nil {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(owner.UID), Gid: uint32(owner.GID)}
	}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
