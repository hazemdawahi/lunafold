//go:build unix

package homebrew

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// mayWrite reports whether this person may write in dir, or make it.
func mayWrite(dir string) bool {
	for {
		err := unix.Access(dir, unix.W_OK|unix.X_OK)
		if !errors.Is(err, unix.ENOENT) || dir == filepath.Dir(dir) {
			return err == nil
		}
		dir = filepath.Dir(dir)
	}
}
