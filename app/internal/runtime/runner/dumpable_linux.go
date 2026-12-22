//go:build linux

package runner

import "golang.org/x/sys/unix"

// setNotDumpable keeps uid 1000 out of the runner's /proc/<pid>/environ and memory (SEC-8).
func setNotDumpable() error { return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) }

// setNoCoreDumps lets this process and every program it starts write no core file: an agent's would hold its login or
// key, and lie in the project folder, which syncs (machine.md §1.2, D-358). No program of the agent user can raise it.
func setNoCoreDumps() error { return unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) }

// dumpable reports the current PR_GET_DUMPABLE value (tests).
func dumpable() (int, error) {
	v, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	return v, err
}
