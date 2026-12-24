package stay

import (
	"bytes"
	"log/slog"
	"os"
	"os/signal"
	"strconv"

	"golang.org/x/sys/unix"
)

// adopts: what loses its parent becomes a child of this process.
const adopts = true

// adopt makes this process the parent of what its descendants leave behind, and keeps its environment and memory from the
// agents' user. ended hears when a child has ended, until the returned function is called.
func adopt(ended chan os.Signal, log *slog.Logger) (stop func()) {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		log.Warn("cannot protect the memory of this process", "error", err)
	}
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		log.Warn("cannot take over what agents leave behind", "error", err)
	}
	signal.Notify(ended, unix.SIGCHLD)
	return func() { signal.Stop(ended) }
}

// children are the pids of this process's children, also of those that ended and that nobody has collected.
func children() (pids []int) {
	entries, _ := os.ReadDir("/proc")
	self := []byte(strconv.Itoa(os.Getpid()))
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, _ := os.ReadFile("/proc/" + e.Name() + "/stat")
		// pid (name) state parent: the name can hold anything.
		f := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
		if len(f) > 1 && bytes.Equal(f[1], self) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// collect takes the status of a child that has ended, so that no zombie stays, and says whether it had.
func collect(pid int) bool {
	got, _ := unix.Wait4(pid, nil, unix.WNOHANG, nil)
	return got == pid
}
