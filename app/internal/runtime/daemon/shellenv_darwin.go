package daemon

import (
	"os"

	"golang.org/x/sys/unix"
)

// processes are the numbers of this user's processes.
func processes() (pids []int) {
	all, _ := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	for i := range all {
		pids = append(pids, int(all[i].Proc.P_pid))
	}
	return pids
}
