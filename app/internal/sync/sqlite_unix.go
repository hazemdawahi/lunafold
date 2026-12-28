//go:build !windows

package sync

import (
	"io"
	"os"
	"syscall"
)

// lockHeldOn reports whether another process holds a lock on the n bytes of f from start: whether a write lock could not be
// taken there now. It only asks (F_GETLK). To take one and give it back could make a program's own try fail, and a process
// loses all its locks on a file when it closes the file once.
func lockHeldOn(f *os.File, start, n int64) (bool, error) {
	l := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: io.SeekStart, Start: start, Len: n}
	for {
		err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &l)
		if err == syscall.EINTR {
			continue
		}
		return err == nil && l.Type != syscall.F_UNLCK, err
	}
}

// dbLocked reports whether a program holds one of SQLite's locks on the local database name: the byte of its -shm that every
// program in WAL mode holds for as long as it has the database open (os_unix.c, UNIX_SHM_DMS), or one of the 512 bytes from
// SQLite's PENDING_BYTE of the database itself (os.h), held while a program reads or writes it.
func (e *engine) dbLocked(name string) (bool, error) {
	for _, at := range []struct {
		name     string
		start, n int64
	}{{name + dbSuffixes[dbShm], 128, 1}, {name, 0x40000000, 512}} {
		f, _, err := e.fs.openFile(at.name)
		if isNotExist(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		held, err := lockHeldOn(f, at.start, at.n)
		f.Close()
		if held || err != nil {
			return held, err
		}
	}
	return false, nil
}
