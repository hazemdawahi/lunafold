//go:build unix

package gitwork

import (
	"os/exec"
	"syscall"
)

// ownSession gives git a session of its own: no terminal to ask in, and one signal for git and the filters it started. The
// first signal is one at which git takes its lock files away.
func ownSession(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
}
