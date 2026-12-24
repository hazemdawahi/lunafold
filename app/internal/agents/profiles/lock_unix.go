//go:build unix

package profiles

import (
	"context"
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// errDiskFull is what a write says when nothing more fits.
const errDiskFull = syscall.ENOSPC

// tryLock takes the lock of an open file, for itself or shared. It belongs to that open file, so it orders the goroutines of
// one process too, and it ends with the process.
func tryLock(f *os.File, shared bool) (taken bool, err error) {
	how := syscall.LOCK_EX
	if shared {
		how = syscall.LOCK_SH
	}
	err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
		return false, nil
	}
	return err == nil, err
}

func rename(_ context.Context, from, to string) error { return os.Rename(from, to) }

// toDisk writes everything that waits to its disk, program included.
func toDisk(string) error {
	syscall.Sync()
	return nil
}

func diskFree(dir string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil //nolint:unconvert // the types differ by system
}

func npmCommand(paths string) ([]string, error) {
	npm, err := programIn(paths, "npm")
	return []string{npm}, err
}

// npmConfigArgs keep every settings file of npm out: the person's can name another registry or a proxy with a password.
func npmConfigArgs(string) []string { return contract.MachineNpmConfigArgs() }

func npmHome(dir string) []string { return []string{"HOME=" + dir} }
