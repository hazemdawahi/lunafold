package sync

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The Windows half of SpaceDir, over the calls of localfs_windows.go, and what the data layer needs of them for its own folder.

// SetExec returns the file at rel with the bit that its version gives it: the disk has none (D-425).
func (d *SpaceDir) SetExec(rel string, exec bool) (contract.DataStat, error) {
	st, err := d.Stat(rel)
	if err == nil && st == (contract.DataStat{}) {
		err = &os.PathError{Op: "stat", Path: rel, Err: syscall.ENOENT}
	}
	if err == nil {
		st.Exec = exec
	}
	return st, err
}

// mayChange reports whether this user may add entries to the folder d.
func mayChange(d dirHandle) bool {
	h, err := ntOpen(d, "", windows.FILE_WRITE_DATA|windows.FILE_APPEND_DATA, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE, nil)
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return true
}

// whileHeld runs fn again for windowsReplaceWaitMs while a program is in its way (D-433): a virus scanner or the search index
// lets go of a file after moments.
func whileHeld(fn func() error) error {
	wait, end := contract.WindowsReplaceRetryMs*time.Millisecond, time.Now().Add(contract.WindowsReplaceWaitMs*time.Millisecond)
	for {
		err := fn()
		if !errors.Is(err, errInUse) || time.Now().Add(wait).After(end) {
			return err
		}
		time.Sleep(wait)
		wait *= 2
	}
}

// moveIn renames from to name in d, and gives it the access list that d hands down: a rename leaves a file the one of the
// folder it was made in, and that one is private. fresh: nothing is there, and nothing that came since is replaced.
func moveIn(from string, d dirHandle, name string, fresh bool) error {
	fd, err := openDirPath(filepath.Dir(from))
	if err != nil {
		return err
	}
	defer closeDir(fd)
	if fresh {
		err = renameNoReplace(fd, filepath.Base(from), d, name)
	} else {
		err = renameOver(fd, filepath.Base(from), d, name)
	}
	if err == nil {
		_ = inheritAccess(d, name) // the owner of the space can use the file all the same
	}
	return err
}

func moveOut(d dirHandle, name, to string) error {
	td, err := openDirPath(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer closeDir(td)
	return renameOver(d, name, td, filepath.Base(to))
}

// linkOut: a PC has one copy of a file, and no second name for it (D-1144).
func linkOut(dirHandle, string, string) error { return syscall.ENOTSUP }

// renameOver is renameAt from one folder to another, for a file.
func renameOver(fd dirHandle, from string, td dirHandle, to string) error {
	h, err := ntOpen(fd, from, windows.DELETE, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
	if err != nil {
		return ntError(err)
	}
	defer windows.CloseHandle(h)
	err, ok := rename(h, td, to, fileRenameInformationEx,
		windows.FILE_RENAME_REPLACE_IF_EXISTS|windows.FILE_RENAME_POSIX_SEMANTICS|windows.FILE_RENAME_IGNORE_READONLY_ATTRIBUTE)
	if !ok {
		if err = clearReadOnly(td, to); err == nil {
			err, _ = rename(h, td, to, windows.FileRenameInformation, windows.FILE_RENAME_REPLACE_IF_EXISTS)
		}
	}
	return deniedOrHeld(ntError(err), td, to, windows.DELETE)
}

// inheritAccess takes the access list off name in d, and off all below it, so that they have what d hands down.
func inheritAccess(d dirHandle, name string) error {
	dir, err := finalPath(d)
	if err != nil {
		return err
	}
	empty, err := windows.SecurityDescriptorFromString("D:")
	if err != nil {
		return err
	}
	list, _, err := empty.DACL()
	if err != nil {
		return err
	}
	if list == nil { // no list at all would let everybody in
		return errors.ErrUnsupported
	}
	return windows.SetNamedSecurityInfo(filepath.Join(dir, name), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, list, nil)
}

// What package disk does in its own folder. Nothing there is another program's, but a scanner can have a file open.

// OwnEntry is an entry by its path. Took is the room that it takes on the disk.
type OwnEntry struct {
	Dev, Ino            uint64
	Size, MtimeNs, Took int64
	Dir                 bool
}

// OwnEntryAt describes what is at p, and follows no link.
func OwnEntryAt(p string) (e OwnEntry, err error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return e, err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, shareAll, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return e, &os.PathError{Op: "stat", Path: p, Err: err}
	}
	defer windows.CloseHandle(h)
	st, err := statHandle(h)
	if err != nil {
		return e, &os.PathError{Op: "stat", Path: p, Err: err}
	}
	var room struct { // FILE_STANDARD_INFO
		allocated, end int64
		links          uint32
		gone, dir      byte
	}
	if err := windows.GetFileInformationByHandleEx(h, windows.FileStandardInfo, (*byte)(unsafe.Pointer(&room)), uint32(unsafe.Sizeof(room))); err != nil {
		return e, &os.PathError{Op: "stat", Path: p, Err: err}
	}
	return OwnEntry{Dev: st.Dev, Ino: st.Ino, Size: st.Size, MtimeNs: st.MtimeNs, Took: room.allocated, Dir: st.Kind == kindDir}, nil
}

// OpenOwn opens a file to read it. It keeps nobody from replacing or removing the file, and follows no link.
func OpenOwn(p string) (*os.File, error) {
	f, _, err := openFilePath(p)
	return f, err
}

// MoveOwn renames the file from to to, over what is there.
func MoveOwn(from, to string) error {
	err := whileHeld(func() error {
		fd, err := openDirPath(filepath.Dir(from))
		if err != nil {
			return err
		}
		defer closeDir(fd)
		return moveOut(fd, filepath.Base(from), to)
	})
	if err != nil {
		return &os.PathError{Op: "rename", Path: to, Err: err}
	}
	return nil
}

// MakePrivateDir makes a folder that only this user and the system may open, with all that will be in it (config.md §1).
func MakePrivateDir(p string) error {
	d, err := openDirPath(filepath.Dir(p))
	if err != nil {
		return err
	}
	defer closeDir(d)
	if err := mkdirAt(d, filepath.Base(p), 0o700); err != nil {
		return &os.PathError{Op: "mkdir", Path: p, Err: err}
	}
	return nil
}

// FlushOwn forces a file, or the entries of a folder, to disk. A read-only file was not written here.
func FlushOwn(p string) error {
	e, err := OwnEntryAt(p)
	if err != nil {
		return err
	}
	if e.Dir {
		d, err := openDirPath(p)
		if err != nil {
			return err
		}
		defer closeDir(d)
		return flushDir(d)
	}
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil
	}
	if err == nil {
		err = windows.FlushFileBuffers(h)
		windows.CloseHandle(h)
	}
	if err != nil {
		return &os.PathError{Op: "flush", Path: p, Err: err}
	}
	return nil
}
