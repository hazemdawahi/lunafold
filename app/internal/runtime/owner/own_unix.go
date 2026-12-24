//go:build !windows

package owner

import (
	"os"
	"syscall"
)

// openOwn opens the file at path, and no link to one.
func openOwn(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

// mine reports whether this user owns the file.
func mine(st os.FileInfo) bool {
	sys, _ := st.Sys().(*syscall.Stat_t)
	return sys != nil && int(sys.Uid) == euid()
}
