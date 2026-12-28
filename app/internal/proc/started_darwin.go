package proc

import (
	"time"

	"golang.org/x/sys/unix"
)

// Started is when pid began, by this computer's clock; false for a pid that nobody has.
func Started(pid int) (time.Time, bool) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if pid <= 0 || err != nil {
		return time.Time{}, false
	}
	return time.Unix(info.Proc.P_starttime.Unix()), true
}
