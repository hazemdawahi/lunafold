package datasync

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// calm lets the disk serve every other program first while the goroutine reads, until back is called. The processor stays as it is:
// a thread that hardly gets any would hold up the whole program.
func calm() (back func()) {
	runtime.LockOSThread()
	const thisThread, last = 1, 2<<13 | 7 // ioprio_set(2): the last of the usual ones
	was, _, err := unix.RawSyscall(unix.SYS_IOPRIO_GET, thisThread, 0, 0)
	if err != 0 {
		return runtime.UnlockOSThread
	}
	unix.RawSyscall(unix.SYS_IOPRIO_SET, thisThread, 0, last)
	return func() {
		unix.RawSyscall(unix.SYS_IOPRIO_SET, thisThread, 0, was)
		runtime.UnlockOSThread()
	}
}
