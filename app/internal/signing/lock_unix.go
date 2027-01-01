//go:build !windows

package signing

import (
	"os"

	"golang.org/x/sys/unix"
)

// flock locks f for this open of it alone, and waits while another holds it.
func flock(f *os.File) error {
	for {
		if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != unix.EINTR {
			return err
		}
	}
}
