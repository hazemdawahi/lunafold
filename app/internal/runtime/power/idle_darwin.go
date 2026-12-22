//go:build darwin

package power

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// terminalIdle is the time since the terminal of the process pid gave it input: the access time of its device.
func terminalIdle(pid int64) (time.Duration, bool) {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", int(pid))
	if err != nil || p.Eproc.Tdev == -1 {
		return 0, false
	}
	var st unix.Stat_t
	dev := fmt.Sprintf("/dev/ttys%03d", unix.Minor(uint64(p.Eproc.Tdev)))
	if unix.Stat(dev, &st) != nil || st.Rdev != p.Eproc.Tdev {
		return 0, false
	}
	return time.Since(time.Unix(st.Atim.Unix())), true
}
