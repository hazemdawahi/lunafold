package signing

import (
	"os"

	"golang.org/x/sys/windows"
)

// flock locks f for this open of it alone, and waits while another holds it.
func flock(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, new(windows.Overlapped))
}
