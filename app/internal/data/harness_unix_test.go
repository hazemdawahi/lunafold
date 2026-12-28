//go:build !windows

package data

import (
	"io/fs"
	"os"
	"syscall"
)

// numberOf is the number that a disk gives an entry.
func numberOf(_ string, i fs.FileInfo) uint64 { return i.Sys().(*syscall.Stat_t).Ino }

// empty reports a file that takes no room on the disk: all of it is a hole.
func empty(i fs.FileInfo) bool { return i.Sys().(*syscall.Stat_t).Blocks == 0 }

// linkFolder makes link a link to the folder target.
func linkFolder(target, link string) error { return os.Symlink(target, link) }
