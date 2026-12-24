//go:build !windows

package diskimage

import (
	"os"
	"syscall"
)

func device(i os.FileInfo) uint64 {
	st, _ := i.Sys().(*syscall.Stat_t)
	if st == nil {
		return 0
	}
	return uint64(st.Dev)
}
