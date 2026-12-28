//go:build darwin || linux

package starts

import "golang.org/x/sys/unix"

// timesOf are when a file was written, and when the disk last changed it, its name or its rights, in ms.
func timesOf(path string) (written, changed int64, err error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return 0, 0, err
	}
	return st.Mtim.Nano() / 1e6, st.Ctim.Nano() / 1e6, nil
}
