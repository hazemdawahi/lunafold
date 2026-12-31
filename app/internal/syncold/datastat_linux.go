//go:build linux

package sync

import (
	"errors"
	"fmt"
	"unsafe"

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

// xfsGeometry is XFS_IOC_FSGEOMETRY_V1 of the kernel's xfs_fs.h. Its answer has 112 bytes, the volume's uuid from byte 64 on.
const xfsGeometry = 0x80705864

// volumeID names the volume that the folder fd is on, "" when nothing but its file system id does. That is the number of the
// disk on XFS, which knows a better one. ext4 and Btrfs make it from the disk's own id, Btrfs from the subvolume's too: a
// folder that came back with a snapshot is on another one.
func volumeID(fd int) string {
	var geometry [112]byte
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), xfsGeometry, uintptr(unsafe.Pointer(&geometry))); errno != 0 {
		return ""
	}
	return fmt.Sprintf("%x", geometry[64:80])
}
