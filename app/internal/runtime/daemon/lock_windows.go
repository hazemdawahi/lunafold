package daemon

import (
	"errors"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// flock locks f for this open of it alone; EWOULDBLOCK while another holds it. Windows can free the
// lock of a process only a while after that ended, so a held lock is tried again for
// daemonLockRetryMs (D-427):
// https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-lockfileex#remarks
func flock(f *os.File) error {
	return waitLock(func() error {
		err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0, 1, 0, new(windows.Overlapped))
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return syscall.EWOULDBLOCK
		}
		return err
	}, time.Duration(contract.DaemonLockRetryMs)*time.Millisecond)
}
