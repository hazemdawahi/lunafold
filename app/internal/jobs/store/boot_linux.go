package store

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// BootedAt is when this machine started; in a container, when the container did: the start of process 1.
func BootedAt() (time.Time, error) {
	b, err := os.ReadFile("/proc/1/stat")
	if err != nil {
		return time.Time{}, err
	}
	// proc(5): the fields count from 1, the second is a name in brackets, and 22 is the start, in hundredths of a second
	// after the system's own.
	fields := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	if len(fields) < 20 {
		return time.Time{}, fmt.Errorf("/proc/1/stat: %q", b)
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("/proc/1/stat: %w", err)
	}
	var up unix.Timespec // not btime of /proc/stat: that has whole seconds, and a container is up again within one
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &up); err != nil {
		return time.Time{}, err
	}
	return time.Now().Add(time.Duration(ticks)*10*time.Millisecond - time.Duration(up.Nano())), nil
}
