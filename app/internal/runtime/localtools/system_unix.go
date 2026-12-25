//go:build unix

package localtools

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// binFolder is where npm links the commands of its global folder.
func binFolder(folder string) string { return filepath.Join(folder, "..", "..", "bin") }

// mayWrite reports whether this user may write in dir, or make it.
func mayWrite(dir string) bool {
	for {
		err := unix.Access(dir, unix.W_OK|unix.X_OK)
		if !errors.Is(err, unix.ENOENT) || dir == filepath.Dir(dir) {
			return err == nil
		}
		dir = filepath.Dir(dir)
	}
}

// disk is the free and the whole space of the disk of dir, in bytes.
var disk = func(dir string) (free, whole int64) {
	var fs unix.Statfs_t
	for unix.Statfs(dir, &fs) != nil && dir != filepath.Dir(dir) {
		dir = filepath.Dir(dir)
	}
	return int64(fs.Bavail) * int64(fs.Bsize), int64(fs.Blocks) * int64(fs.Bsize)
}

// diskHasRoom reports whether more than the reserve of the disk of dir is free (data.md §5.5).
func diskHasRoom(dir string) bool {
	free, whole := disk(dir)
	return free > contract.DiskReserve(whole)
}

var errBusy = errors.New("another npm of Lunafold is at work")

// takeLock opens the file and takes its lock, or says errBusy. The lock belongs to the open file, so a program that got
// the file keeps the lock when this one dies.
func takeLock(file string) (*os.File, error) {
	for {
		f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, err
		}
		if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			f.Close()
			if errors.Is(err, unix.EWOULDBLOCK) {
				err = errBusy
			}
			return nil, err
		}
		mine, err := f.Stat()
		if err == nil {
			if now, serr := os.Lstat(file); serr == nil && os.SameFile(mine, now) {
				return f, nil
			}
		}
		f.Close() // the one before took the file away as it ended
		if err != nil {
			return nil, err
		}
	}
}

// inOwnGroup makes the end of cmd's context end what cmd started too, and gives cmd the lock.
func inOwnGroup(cmd *exec.Cmd, lock *os.File) {
	if lock != nil {
		cmd.ExtraFiles = []*os.File{lock}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = contract.NpmKillGraceMs * time.Millisecond
}

// endGroup ends what is left of cmd's group.
func endGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	for end := time.Now().Add(contract.NpmKillGraceMs * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(-cmd.Process.Pid, 0) != nil {
			return
		}
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
