//go:build !windows

package toolentry

import (
	"io/fs"
	"os"
	"syscall"
)

// mine reports whether the file is this user's. A new file in the place of another one's would change its owner.
func mine(st fs.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return !ok || int(sys.Uid) == os.Geteuid()
}
