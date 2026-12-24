//go:build !windows

package values

import (
	"os"

	"golang.org/x/sys/unix"
)

// flock locks f for this open of it alone; EWOULDBLOCK while another holds it.
func flock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }
