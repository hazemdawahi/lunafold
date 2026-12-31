//go:build darwin

package sync

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// dataFileAt describes the entry name of the folder dirfd, or what dirfd itself is for "". root is the device number of the
// space's folder.
func dataFileAt(dirfd int, name string, root uint64) (d dataFile, err error) {
	var st unix.Stat_t
	if name == "" {
		err = unix.Fstat(dirfd, &st)
	} else {
		err = unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	}
	if errors.Is(err, unix.ENOENT) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	const locked = unix.UF_IMMUTABLE | unix.UF_APPEND | unix.SF_IMMUTABLE | unix.SF_APPEND
	return newDataFile(&st, st.Btim.Nano(), st.Flags&locked != 0, root), nil
}

// volumeID names the volume that the folder fd is on, "" when it has no name of its own (a network volume). The number that
// macOS gives a disk is another one after a restart, or when a drive comes back (getattrlist(2), ATTR_VOL_UUID).
func volumeID(fd int) string {
	want := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Volattr: unix.ATTR_VOL_INFO | unix.ATTR_VOL_UUID}
	var got struct {
		size uint32
		uuid [16]byte
	}
	if _, _, errno := syscall.Syscall6(unix.SYS_FGETATTRLIST, uintptr(fd), uintptr(unsafe.Pointer(&want)), uintptr(unsafe.Pointer(&got)),
		unsafe.Sizeof(got), 0, 0); errno != 0 || got.uuid == [16]byte{} {
		return ""
	}
	return fmt.Sprintf("%x", got.uuid)
}
