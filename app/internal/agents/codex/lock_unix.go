//go:build !windows

package codex

import (
	"errors"
	"os"
	"syscall"
)

// lockTake takes f for this process alone, without waiting; false: another one has it. Codex locks its files in this way.
func lockTake(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

// lockDrop lets go of f and closes it. A close alone would not do: a child that this process starts at that moment has a
// copy of the descriptor until its program runs, and the lock with it.
func lockDrop(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}
