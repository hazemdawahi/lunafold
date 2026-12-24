//go:build !windows

package machine

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

const lockShared, lockAlone = syscall.LOCK_SH, syscall.LOCK_EX

// flock takes the lock of an open file without waiting; EWOULDBLOCK while another holds it.
func flock(f *os.File, how int) error { return syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB) }

// inOwnGroup gives cmd a process group of its own and, when this process is root, that user.
func inOwnGroup(cmd *exec.Cmd, uid, gid int) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if os.Getuid() == 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	}
}

// Changed is when the entry at path changed last (its ctime), 0 when nobody can tell.
func Changed(path string) (ns int64) {
	var st unix.Stat_t
	if unix.Lstat(path, &st) == nil {
		ns = st.Ctim.Nano()
	}
	return ns
}

func signalGroup(pgid int, s syscall.Signal) error { return syscall.Kill(-pgid, s) }
