package store

import (
	"time"

	"golang.org/x/sys/unix"
)

// BootedAt is when this machine started.
func BootedAt() (time.Time, error) {
	at, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(at.Unix()), nil
}
