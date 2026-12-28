//go:build !windows

package cli

import (
	"os"

	"golang.org/x/sys/unix"
)

// flock locks f for this open of it, alone or with others; EWOULDBLOCK while another holds it.
func flock(f *os.File, alone bool) error {
	how := unix.LOCK_SH
	if alone {
		how = unix.LOCK_EX
	}
	return unix.Flock(int(f.Fd()), how|unix.LOCK_NB)
}
