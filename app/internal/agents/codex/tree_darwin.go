package codex

import "golang.org/x/sys/unix"

// treeList are the running processes, by number.
func treeList() map[int]treeProcess {
	list, _ := unix.SysctlKinfoProcSlice("kern.proc.all")
	out := make(map[int]treeProcess, len(list))
	for i := range list {
		if p := &list[i]; p.Proc.P_stat != 5 { // SZOMB: it has ended
			out[int(p.Proc.P_pid)] = treeProcess{parent: int(p.Eproc.Ppid), group: int(p.Eproc.Pgid), began: p.Proc.P_starttime.Nano()}
		}
	}
	return out
}
