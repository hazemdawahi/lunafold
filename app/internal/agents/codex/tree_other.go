//go:build !windows && !darwin

package codex

import (
	"bytes"
	"os"
	"strconv"
	"strings"
)

// treeList are the running processes, by number (proc_pid_stat(5)).
func treeList() map[int]treeProcess {
	names, _ := os.ReadDir("/proc")
	out := make(map[int]treeProcess, len(names))
	for _, n := range names {
		pid, err := strconv.Atoi(n.Name())
		if err != nil {
			continue
		}
		stat, _ := os.ReadFile("/proc/" + n.Name() + "/stat")
		// after the name, which can hold spaces and brackets: state, parent, group, and as the 20th when it began
		f := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
		if len(f) < 20 || f[0] == "Z" || f[0] == "X" { // it has ended
			continue
		}
		parent, _ := strconv.Atoi(f[1])
		group, _ := strconv.Atoi(f[2])
		began, _ := strconv.ParseInt(f[19], 10, 64)
		out[pid] = treeProcess{parent: parent, group: group, began: began + 1} // never 0, which says that there is none
	}
	return out
}
