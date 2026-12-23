//go:build linux

package disk

import (
	"os"

	"golang.org/x/sys/unix"
)

// cloneFile makes to a clone of src: it takes no room until one of the two changes, and neither changes with the other.
func cloneFile(src *os.File, to string) error {
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	err = unix.IoctlFileClone(int(dst.Fd()), int(src.Fd()))
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(to)
		return &os.PathError{Op: "clone", Path: to, Err: err}
	}
	return nil
}

// flushDisk forces all of dir's file system to disk, the files and folders in changed with it: one call for a batch, and not one
// for each of its files.
func flushDisk(dir string, _ []string) error { return syncPath(dir, unix.Syncfs) }

func leaveOutOfBackups(string) error { return nil }

// inodes is how many files the disk of dir still takes and how many it can have at all, 0 and 0 when it has no such number.
func inodes(dir string) (free, total int64, err error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		return 0, 0, &os.PathError{Op: "statfs", Path: dir, Err: err}
	}
	return int64(fs.Ffree), int64(fs.Files), nil
}

type devID = uint64 // of unix.Stat_t.Dev
