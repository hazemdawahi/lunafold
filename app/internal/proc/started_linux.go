package proc

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// Started is when pid began, by this computer's clock; false for a pid that nobody has. The system tells it in
// hundredths of a second since it started itself, with the time that it slept: https://man7.org/linux/man-pages/man5/proc_pid_stat.5.html
func Started(pid int) (time.Time, bool) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if pid <= 0 || err != nil {
		return time.Time{}, false
	}
	// The second field is the program's name in brackets, and a name can hold a space and a bracket. Behind it the
	// first field is the third, and the start is the 22nd.
	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(fields) < 20 {
		return time.Time{}, false
	}
	ticks, err := strconv.ParseInt(string(fields[19]), 10, 64)
	var up unix.Timespec
	if err != nil || unix.ClockGettime(unix.CLOCK_BOOTTIME, &up) != nil {
		return time.Time{}, false
	}
	// The end of its hundredth: nobody is told to have begun earlier than it did.
	since := time.Duration(up.Nano()) - time.Duration(ticks+1)*(time.Second/100)
	return time.Now().Add(-since), true
}
