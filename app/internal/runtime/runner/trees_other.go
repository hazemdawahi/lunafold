//go:build !linux

package runner

import (
	"errors"
	"os"
)

// bindMount is Linux-only: a Fly machine, the only one that mounts its trees, runs Linux.
func bindMount(_, dst string) error {
	return &os.PathError{Op: "mount", Path: dst, Err: errors.ErrUnsupported}
}

func unbindMount(dst string) error {
	return &os.PathError{Op: "umount", Path: dst, Err: errors.ErrUnsupported}
}
