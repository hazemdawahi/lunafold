package disk

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The Windows half. A PC keeps one copy of a file (byMove): no clone, no hard link and no hole (data.md §5.2, D-1144).

const (
	hasExec  = false // D-425
	hasHoles = false
	// longest is the length that a path in a call may have, 32,767 letters with what Windows puts in front of it
	// (https://learn.microsoft.com/windows/win32/fileio/maximum-file-path-limitation).
	longest = 32000
)

// lstat takes every folder that is no link for ours: the access list says who may open it, and it is set where the folder is
// made (makePrivate).
func lstat(p string) (facts, error) {
	e, err := lfsync.OwnEntryAt(p)
	return facts{dev: e.Dev, ino: e.Ino, size: e.Size, mtimeNs: e.MtimeNs, took: e.Took, links: 1, mine: true, ours: e.Dir}, err
}

func (s *Store) places(root string, _ uint64) []string {
	return []string{filepath.Join(root, ".lunafold-tmp-data")}
}

func makePrivate(p string) error { return lfsync.MakePrivateDir(p) }

func rename(from, to string) error { return lfsync.MoveOwn(from, to) }

func isFull(err error) bool {
	for _, code := range []error{windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL, windows.ERROR_DISK_QUOTA_EXCEEDED, syscall.ENOSPC, syscall.EDQUOT} {
		if errors.Is(err, code) {
			return true
		}
	}
	return false
}

var getDiskFreeSpace = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetDiskFreeSpaceW")

func roomOf(dir string) (free, total, block int64, err error) {
	name, err := windows.UTF16PtrFromString(dir + `\`)
	if err != nil {
		return 0, 0, 0, err
	}
	var mine, all uint64
	if err := windows.GetDiskFreeSpaceEx(name, &mine, &all, nil); err != nil {
		return 0, 0, 0, &os.PathError{Op: "statfs", Path: dir, Err: err}
	}
	var sectors, bytes, unused uint32
	if ok, _, _ := getDiskFreeSpace.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&sectors)), uintptr(unsafe.Pointer(&bytes)),
		uintptr(unsafe.Pointer(&unused)), uintptr(unsafe.Pointer(&unused))); ok == 0 {
		sectors, bytes = 8, 512 // what NTFS takes by itself
	}
	return int64(mine), int64(all), int64(sectors) * int64(bytes), nil
}

// inodes: no disk of a PC has a fixed number of files.
func inodes(string) (free, total int64, err error) { return 0, 0, nil }

func tries(*os.File, string, string) keeping { return byMove }

func cloneFile(_ *os.File, to string) error {
	return &os.PathError{Op: "clone", Path: to, Err: errors.ErrUnsupported}
}

func hole(*os.File, int64, int64) bool { return false }

func flushFile(f *os.File) error { return f.Sync() }
func flushDir(p string) error    { return lfsync.FlushOwn(p) }

// flushDisk forces changed, files and folders below dir, to disk. Windows flushes the drive with each of them.
func flushDisk(dir string, changed []string) error {
	for _, p := range append(changed, dir) {
		if err := lfsync.FlushOwn(p); err != nil {
			return err
		}
	}
	return nil
}

func leaveOutOfBackups(string) error { return nil }

func openFile(p string) (*os.File, error) { return lfsync.OpenOwn(p) }
