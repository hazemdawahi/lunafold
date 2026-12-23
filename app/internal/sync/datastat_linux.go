//go:build linux

package sync

import (
	"errors"

	"golang.org/x/sys/unix"
)

// dataFileAt describes the entry name of the folder dirfd, or what dirfd itself is for "". root is the device number of the
// space's folder.
func dataFileAt(dirfd int, name string, root uint64) (d dataFile, err error) {
	var x unix.Statx_t
	err = unix.Statx(dirfd, name, unix.AT_SYMLINK_NOFOLLOW|unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &x)
	if errors.Is(err, unix.ENOENT) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	st := unix.Stat_t{Mode: uint32(x.Mode), Size: int64(x.Size), Ino: x.Ino, Dev: unix.Mkdev(x.Dev_major, x.Dev_minor)}
	st.Mtim.Sec, st.Mtim.Nsec = x.Mtime.Sec, int64(x.Mtime.Nsec)
	birth := int64(0)
	if x.Mask&unix.STATX_BTIME != 0 {
		birth = x.Btime.Sec*1e9 + int64(x.Btime.Nsec)
	}
	return newDataFile(&st, birth, x.Attributes&(unix.STATX_ATTR_IMMUTABLE|unix.STATX_ATTR_APPEND) != 0, root), nil
}

// volumeID: the file system id is a disk's own here.
func volumeID(int) string { return "" }
