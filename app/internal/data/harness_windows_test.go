package data

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// numberOf is the number that a disk gives an entry, 0 for one that nobody may ask.
func numberOf(p string, _ fs.FileInfo) uint64 {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return 0
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var i windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &i); err != nil {
		return 0
	}
	return uint64(i.FileIndexHigh)<<32 | uint64(i.FileIndexLow)
}

// empty: a file that nobody wrote has no holes here.
func empty(fs.FileInfo) bool { return false }

// linkFolder makes link a link to the folder target. A user who may make no symlink gets a junction, which needs no right.
func linkFolder(target, link string) error {
	err := os.Symlink(target, link)
	if !errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
		return err
	}
	out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, filepath.Join(filepath.Dir(link), target)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("mklink: %w: %s", err, out)
	}
	return nil
}
