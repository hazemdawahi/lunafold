package sync

import (
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// SetMtime gives the open file f the modification time t.
func SetMtime(f *os.File, t time.Time) error {
	at := windows.NsecToFiletime(t.UnixNano())
	return windows.SetFileTime(windows.Handle(f.Fd()), nil, nil, &at)
}
