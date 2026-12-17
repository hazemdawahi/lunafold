//go:build linux

package runner

import "golang.org/x/sys/unix"

// setNotDumpable keeps uid 1000 out of the runner's /proc/<pid>/environ and memory (SEC-8).
func setNotDumpable() error { return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) }

// dumpable reports the current PR_GET_DUMPABLE value (tests).
func dumpable() (int, error) {
	v, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	return v, err
}
