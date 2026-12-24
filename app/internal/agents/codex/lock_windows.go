package codex

import (
	"errors"
	"math"
	"os"

	"golang.org/x/sys/windows"
)

// lockTake takes f for this process alone, without waiting; false: another one has it. Codex locks its files in this way:
// the whole of them, from the first byte.
func lockTake(f *os.File) (bool, error) {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0,
		math.MaxUint32, math.MaxUint32, new(windows.Overlapped))
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return false, nil
	}
	return err == nil, err
}

// lockDrop lets go of f and closes it.
func lockDrop(f *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, math.MaxUint32, math.MaxUint32, new(windows.Overlapped))
	_ = f.Close()
}
