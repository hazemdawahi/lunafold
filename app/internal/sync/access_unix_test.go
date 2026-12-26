//go:build !windows

package sync

import "os"

// setWritable gives this user the right to change the folder p, or takes it.
func setWritable(p string, on bool) error {
	if on {
		return os.Chmod(p, 0o755)
	}
	return os.Chmod(p, 0o555)
}

// setClosed takes from this user the right to look into the folder p, or gives it back.
func setClosed(p string, closed bool) error {
	if closed {
		return os.Chmod(p, 0)
	}
	return os.Chmod(p, 0o755)
}

// grow gives the file p a size and takes no room for it.
func grow(p string, size int64) error { return os.Truncate(p, size) }

// createShared makes the empty file p and keeps it open for a program's save.
func createShared(p string) (*os.File, error) { return os.Create(p) }
