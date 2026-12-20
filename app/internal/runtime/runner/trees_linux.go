//go:build linux

package runner

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// bindMount is mount(2) with MS_BIND and no other flag: dst becomes the directory src itself, so the kernel names
// every path below dst as before (machine.md §1.3). A mount after which dst is not src is undone and fails.
func bindMount(src, dst string) error {
	if err := unix.Mount(src, dst, "", unix.MS_BIND, ""); err != nil {
		return &os.PathError{Op: "mount", Path: dst, Err: err}
	}
	if !sameDir(src, dst) {
		_ = unix.Unmount(dst, 0)
		return &os.PathError{Op: "mount", Path: dst, Err: errors.New("the target is not the tree")}
	}
	return nil
}

// unbindMount is umount(2).
func unbindMount(dst string) error {
	if err := unix.Unmount(dst, 0); err != nil {
		return &os.PathError{Op: "umount", Path: dst, Err: err}
	}
	return nil
}
