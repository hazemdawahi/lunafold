//go:build !windows

package runner

import (
	"os"
	"syscall"
)

// flock locks f for this open of it alone; EWOULDBLOCK while another holds it.
func flock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }

// ofRoot reports whether root owns the file.
func ofRoot(st os.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && sys.Uid == 0
}

func syncDisks() { syscall.Sync() }
