//go:build !windows

package diskimage

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func device(i os.FileInfo) uint64 {
	st, _ := i.Sys().(*syscall.Stat_t)
	if st == nil {
		return 0
	}
	return uint64(st.Dev)
}

// alone waits until no other test of this user is in here.
func alone() (done func(), err error) {
	f, err := os.OpenFile(filepath.Join(os.TempDir(), "lunafold-test-disks"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err == nil {
			return func() { _ = f.Close() }, nil // the lock goes with it
		} else if !errors.Is(err, syscall.EINTR) {
			return nil, errors.Join(err, f.Close())
		}
	}
}
