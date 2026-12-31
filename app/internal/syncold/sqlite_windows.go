package sync

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// openElsewhere reports whether a program has the file at the absolute path open: it is opened once without sharing and closed
// at once. SQLite tries again when its own open meets that moment (os_win.c, winRetryIoerr).
func openElsewhere(path string) (bool, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, windows.CloseHandle(h)
}

// dbLocked reports whether a program has the local database name open. Nobody has to be asked beside the file: it cannot be
// opened alone then.
func (e *engine) dbLocked(name string) (bool, error) {
	open, err := openElsewhere(filepath.Join(e.fs.root, filepath.FromSlash(name)))
	if isNotExist(err) {
		return false, nil
	}
	return open, err
}
