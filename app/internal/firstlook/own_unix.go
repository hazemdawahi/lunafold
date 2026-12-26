//go:build !windows

package firstlook

import (
	"io/fs"
	"syscall"

	"golang.org/x/sys/unix"
)

// plainFile are the flags to open a file with that may have become a link or a pipe.
const plainFile = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

// usable reports whether this user may read, write and enter the folder p.
func usable(p string) bool { return unix.Access(p, unix.R_OK|unix.W_OK|unix.X_OK) == nil }

func ownedBy(_ string, info fs.FileInfo, uid uint32) bool {
	return info.Sys().(*syscall.Stat_t).Uid == uid
}

func disk(_ string, info fs.FileInfo) uint64 { return uint64(info.Sys().(*syscall.Stat_t).Dev) }
