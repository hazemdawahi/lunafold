//go:build darwin || linux

package disk

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	// hasExec: the disk keeps the executable bit of a file.
	hasExec = true
	// hasHoles: a part of a file that nobody wrote can take no room.
	hasHoles = true
	// longest is the length that a path in a call may have.
	longest = unix.PathMax - 1
)

func lstat(p string) (facts, error) {
	var st unix.Stat_t
	if err := unix.Lstat(p, &st); err != nil {
		return facts{}, &os.PathError{Op: "lstat", Path: p, Err: err}
	}
	mine := int(st.Uid) == os.Geteuid()
	return facts{dev: uint64(st.Dev), ino: st.Ino, size: st.Size, mtimeNs: st.Mtim.Nano(), took: st.Blocks * 512, links: uint64(st.Nlink), exec: st.Mode&0o111 != 0,
		mine: mine, ours: mine && st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Mode&0o077 == 0}, nil
}

// onlyOurs reports a folder that nobody but root and this process's user can change, or put another one in its place.
func onlyOurs(p string) bool {
	for ; ; p = filepath.Dir(p) {
		var st unix.Stat_t
		if err := unix.Lstat(p, &st); err != nil || st.Uid != 0 && int(st.Uid) != os.Geteuid() || st.Mode&0o022 != 0 && st.Mode&unix.S_ISVTX == 0 {
			return false
		}
		if p == "/" {
			return true
		}
	}
}

// places are where the data folder for the space at root can be, on the file system dev, beside Options.Folder (data.md §5.1).
func (s *Store) places(root string, dev uint64) (try []string) {
	// The folders above the space on its disk, the nearest first.
	for p := filepath.Dir(root); p != "/"; p = filepath.Dir(p) {
		if up, err := lstat(p); err != nil || up.dev != dev {
			break
		}
		try = append(try, filepath.Join(p, ".lunafold-data"))
	}
	if s.o.Role == contract.DeviceMachine {
		// The runner is root here, so nobody else may change a folder on the way.
		return slices.DeleteFunc(try, func(p string) bool { return !onlyOurs(filepath.Dir(p)) })
	}
	slices.Reverse(try)
	return append(try, filepath.Join(root, ".lunafold-tmp-data"))
}

func makePrivate(p string) error { return os.Mkdir(p, 0o700) }

func rename(from, to string) error { return os.Rename(from, to) }

// isFull reports a write that met a full disk.
func isFull(err error) bool { return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) }

// roomOf is the free and the whole space of the disk that dir is on, and the size of its blocks.
func roomOf(dir string) (free, total, block int64, err error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		return 0, 0, 0, &os.PathError{Op: "statfs", Path: dir, Err: err}
	}
	block = int64(fs.Bsize)
	return int64(fs.Bavail) * block, int64(fs.Blocks) * block, block, nil
}

// tries finds out how the disk of the file name, probe, can keep a file a second time: second is a name for that.
func tries(probe *os.File, name, second string) keeping {
	if cloneFile(probe, second) == nil {
		return byClone
	}
	if os.Link(name, second) == nil {
		return byLink
	}
	return byMove
}

// syncPath opens a file or a folder of the data folder for sync.
func syncPath(p string, sync func(fd int) error) error {
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: p, Err: err}
	}
	defer unix.Close(fd)
	if err := sync(fd); err != nil {
		return &os.PathError{Op: "sync", Path: p, Err: err}
	}
	return nil
}

// flushFile and flushDir hand a file and the entries of a folder to the drive. They do not flush the drive.
func flushFile(f *os.File) error { return unix.Fsync(int(f.Fd())) }
func flushDir(p string) error    { return syncPath(p, unix.Fsync) }

// openFile opens a file of the data folder. A name that was linked from a space can be anything: it is not followed, waited for
// or read unless it is a file.
func openFile(p string) (*os.File, error) {
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: p, Err: err}
	}
	f := os.NewFile(uintptr(fd), p)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		f.Close()
		return nil, errors.Join(err, changed())
	}
	return f, nil
}

// hole reports whether the k bytes of f from off on are a hole. A compressed file of macOS has no data and no holes as far
// as the disk says, so both answers have to fit.
func hole(f *os.File, off, k int64) bool {
	fd := int(f.Fd())
	if at, err := unix.Seek(fd, off, unix.SEEK_HOLE); err != nil || at != off {
		return false
	}
	data, err := unix.Seek(fd, off, unix.SEEK_DATA)
	return errors.Is(err, unix.ENXIO) || err == nil && data >= off+k
}
