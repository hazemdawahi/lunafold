//go:build unix

package sync

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// SetMtime gives the open file f the modification time t.
func SetMtime(f *os.File, t time.Time) error {
	tv := unix.NsecToTimeval(t.UnixNano())
	return unix.Futimes(int(f.Fd()), []unix.Timeval{tv, tv})
}
