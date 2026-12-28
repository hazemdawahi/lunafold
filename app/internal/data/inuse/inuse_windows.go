package inuse

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// realPath: a space's folder is opened by its real path already, and nothing below it is followed.
func realPath(root string) (string, error) { return root, nil }

// look asks for one file whether a program holds it: it opens the file for deleting and shares everything. A sharing violation
// says that somebody has it open and does not share deletes, as C, Python and Go open files (data.md §5.7). For the moment of the
// question a program that opens the file that way is refused, so nobody asks for a look, only right before a version takes the
// place of the file.
func look(_ context.Context, _, _ int, path string) ([]contract.DataOpen, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return []contract.DataOpen{{Path: path}}, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return nil, contract.NewError(contract.CodeNotSupported, "Windows does not say which files of a folder are in use")
	}
	return nil, nil
}
