//go:build darwin

package disk

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// cloneFile makes to a clone of src: it takes no room until one of the two changes, and neither changes with the other.
func cloneFile(src *os.File, to string) error {
	if err := unix.Fclonefileat(int(src.Fd()), unix.AT_FDCWD, to, 0); err != nil {
		return &os.PathError{Op: "clone", Path: to, Err: err}
	}
	// The clone of a file that is locked in Finder is locked too, and could not be moved. Its other flags stay: without its
	// own, a compressed file is empty.
	const locked = unix.UF_IMMUTABLE | unix.UF_APPEND
	var st unix.Stat_t
	if err := unix.Lstat(to, &st); err != nil || st.Flags&locked == 0 {
		return err
	}
	return unix.Chflags(to, int(st.Flags&^locked))
}

// flushDisk forces changed, files and folders below dir, to disk, and then what the drive itself still holds.
func flushDisk(dir string, changed []string) error {
	for _, p := range changed {
		if err := syncPath(p, func(fd int) error { return unix.Fsync(fd) }); err != nil {
			return err
		}
	}
	return syncPath(dir, func(fd int) error {
		_, err := unix.FcntlInt(uintptr(fd), unix.F_FULLFSYNC, 0)
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.EINVAL) {
			return unix.Fsync(fd) // a network volume has no drive to ask
		}
		return err
	})
}

// leaveOutOfBackups tells Time Machine to leave a data folder out: it has these files from the space itself. This is the
// attribute that `tmutil addexclusion` sets, which can take ten seconds for it (tmutil(8)).
func leaveOutOfBackups(dir string) error {
	const backupd = "bplist00_\x10\x11com.apple.backupd\x08\x00\x00\x00\x00\x00\x00\x01\x01\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x1c"
	return unix.Setxattr(dir, "com.apple.metadata:com_apple_backup_excludeItem", []byte(backupd), 0)
}

// inodes: no disk of a Mac has a fixed number of files. exFAT says that it takes none more.
func inodes(string) (free, total int64, err error) { return 0, 0, nil }

type devID = int32 // of unix.Stat_t.Dev
