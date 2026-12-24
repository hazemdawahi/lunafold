package cowcopy

import (
	"io/fs"

	"golang.org/x/sys/unix"
)

// cloneFile makes a file that shares its blocks with another one: content, mode, times and attributes are the same.
func cloneFile(src int, from string, dst int, to string) (file, error) {
	if err := again(func() error { return unix.Clonefileat(src, from, dst, to, unix.CLONE_NOFOLLOW) }); err != nil {
		return file{}, err
	}
	st, err := lstat(dst, to)
	return file{from, st.Size, st.Mtim}, err
}

func cloneLink(src int, p string, dst int) error {
	_, err := cloneFile(src, p, dst, p)
	return err
}

// unlock takes the mark off that a clone has when its file is locked in the Finder.
func unlock(p string, d fs.DirEntry) {
	if d.Type().IsRegular() {
		_ = unix.Chflags(p, 0)
	}
}

// renameNew never replaces what is there.
func renameNew(fromDir int, from string, toDir int, to string) error {
	return unix.RenameatxNp(fromDir, from, toDir, to, unix.RENAME_EXCL)
}
