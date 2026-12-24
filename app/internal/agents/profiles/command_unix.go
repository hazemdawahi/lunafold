//go:build unix

package profiles

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// inOwnGroup makes the end of cmd's context end what cmd started too: many agents are a script in front of the program.
func inOwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

// startOwned starts cmd so that end stops it and what it started. The caller still waits for cmd.
func startOwned(cmd *exec.Cmd) (end func(), err error) {
	inOwnGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := cmd.Process.Pid
	return func() { _ = syscall.Kill(-pid, syscall.SIGKILL) }, nil
}

// asOwnerOfHome makes a cmd that root starts run as the owner of the home folder in its environment. A machine's runner is
// root: an agent never is, and could not use what root wrote into its home. In root's own home, the person is root.
func asOwnerOfHome(cmd *exec.Cmd) error {
	if os.Geteuid() != 0 {
		return nil
	}
	var home string
	for _, kv := range cmd.Env {
		if dir, ok := strings.CutPrefix(kv, "HOME="); ok {
			home = dir
		}
	}
	st, err := os.Stat(home)
	if err != nil {
		return errors.New("it has no home folder")
	}
	owner := st.Sys().(*syscall.Stat_t)
	if owner.Uid == 0 {
		if own, _ := os.UserHomeDir(); own != home {
			return errors.New("its home folder belongs to root")
		}
		return nil
	}
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: owner.Uid, Gid: owner.Gid}
	return nil
}
