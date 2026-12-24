package keeper

import (
	"bytes"
	"os"
	"os/exec"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// macOS lets no program keep its environment from another one of its user, picks by itself who goes when the memory runs out,
// and gives what a command leaves behind to process 1, which alone hears how it ends.
func private() {}

const tellsAll = false

func threads() error { return nil } // macOS limits a user's processes, not their threads

func nameProcess(string) {} // macOS has no call for it: the process keeps the name of the program's file

func startLower(c *exec.Cmd, _ bool) error { return c.Start() }

func oomKills() int { return 0 }

func names([]int) []string { return nil }

func parent(pid int) int {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0
	}
	return int(p.Eproc.Ppid)
}

const zombie = 5 // SZOMB, <sys/proc.h>

// processes are those of the command's session. Nobody can tell which ones it started in sessions of their own.
func processes(sid int) (session, below []int) {
	all, _ := unix.SysctlKinfoProcSlice("kern.proc.all")
	for i := range all {
		pid := int(all[i].Proc.P_pid)
		if all[i].Proc.P_stat == zombie || pid <= 0 {
			continue
		}
		if s, err := unix.Getsid(pid); err == nil && s == sid {
			session = append(session, pid)
		}
	}
	return session, nil
}

// cpuTime is the processor time that these processes and their children, and the command itself once it has ended, have used.
func cpuTime(pids []int) (sum time.Duration) {
	var ended unix.Rusage
	if unix.Getrusage(unix.RUSAGE_CHILDREN, &ended) == nil {
		sum = time.Duration(ended.Utime.Nano() + ended.Stime.Nano())
	}
	perSecond, err := unix.SysctlUint64("hw.tbfrequency")
	if err != nil || perSecond == 0 {
		return sum
	}
	for _, pid := range pids {
		const pidRusage, version = 9, 1 // PROC_INFO_CALL_PIDRUSAGE of libproc, RUSAGE_INFO_V1
		var u struct {                  // struct rusage_info_v1, <sys/resource.h>
			uuid                   [16]byte
			user, system           uint64
			_                      [8]uint64
			childUser, childSystem uint64
			_                      [4]uint64
		}
		if _, _, e := unix.Syscall6(unix.SYS_PROC_INFO, pidRusage, uintptr(pid), version, 0, uintptr(unsafe.Pointer(&u)), 0); e == 0 {
			sum += time.Duration(float64(u.user+u.system+u.childUser+u.childSystem) / float64(perSecond) * float64(time.Second))
		}
	}
	return sum
}

// punch gives a part of a file back to the disk. Everything behind it keeps its position.
func punch(f *os.File, from, length int64) error {
	hole := struct { // struct fpunchhole, <sys/fcntl.h>
		flags, reserved uint32
		offset, length  int64
	}{offset: from, length: length}
	if _, _, e := unix.Syscall(unix.SYS_FCNTL, f.Fd(), unix.F_PUNCHHOLE, uintptr(unsafe.Pointer(&hole))); e != 0 {
		return e
	}
	return nil
}

// pathOf is the path of an open file.
func pathOf(f *os.File) string {
	var path [1024]byte // PATH_MAX
	if _, _, e := unix.Syscall(unix.SYS_FCNTL, f.Fd(), unix.F_GETPATH, uintptr(unsafe.Pointer(&path))); e != 0 {
		return ""
	}
	end := bytes.IndexByte(path[:], 0)
	return string(path[:max(end, 0)])
}
