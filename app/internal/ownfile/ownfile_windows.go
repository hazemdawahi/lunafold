// Package ownfile reads and replaces files by their path that other programs use too: Lunafold's own under ~/.lunafold and
// the settings of an agent. On Windows an open file can keep every other program from replacing it.
package ownfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Open opens a file to read it. The programs that write such a file save by putting a new one in its place. While somebody
// has the old one open without sharing deletes, as Go opens files, nothing can take its place; so, it can, but only with
// a rename like that of Replace and git (D-424). flag is for other systems.
func Open(path string, _ int) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// Read is os.ReadFile through Open. It waits for a program that has the file for itself as Replace does.
func Read(path string) (b []byte, err error) {
	err = patiently(func() error {
		f, err := Open(path, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		b, err = io.ReadAll(f)
		return err
	})
	return b, err
}

// Replace puts the file from in the place of to, which is in the same folder. The rename has POSIX semantics: os.Rename
// has not, and Windows denies that one over a file that anybody reads, Lunafold too. While another program holds to, it
// waits.
func Replace(from, to string) error {
	dir, err := os.OpenRoot(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer dir.Close()
	return patiently(func() error { return dir.Rename(filepath.Base(from), filepath.Base(to)) })
}

// patiently does something with a file. While another program holds that, it tries again for windowsReplaceWaitMs (D-433): a
// virus scanner or the search index lets go of a file after moments. The caller waits that long.
func patiently(do func() error) error {
	wait, end := contract.WindowsReplaceRetryMs*time.Millisecond, time.Now().Add(contract.WindowsReplaceWaitMs*time.Millisecond)
	for {
		err := do()
		if err == nil || !held(err) || time.Now().Add(wait).After(end) {
			return err
		}
		time.Sleep(wait)
		wait *= 2
	}
}

// held reports whether err can come from another program that has the file open. "Access denied" is what a rename over such
// a file gives; one that a missing right gives is tried again for nothing.
func held(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_USER_MAPPED_FILE)
}
