package cowcopy

import (
	"errors"
	"io/fs"

	"golang.org/x/sys/unix"
)

// cloneFile makes a file that shares its blocks with another one, with the same mode and times.
func cloneFile(src int, from string, dst int, to string) (f file, err error) {
	in, err := open(src, from, unix.O_RDONLY|unix.O_NONBLOCK, 0) // never waits, should it be a pipe by now
	if err != nil {
		return f, err
	}
	defer unix.Close(in)
	var st unix.Stat_t
	if err := again(func() error { return unix.Fstat(in, &st) }); err != nil {
		return f, err
	}
	out, err := open(dst, to, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return f, err
	}
	defer func() { err = errors.Join(err, unix.Close(out)) }()
	if err := again(func() error { return unix.IoctlFileClone(out, in) }); err != nil {
		return f, err
	}
	return file{from, st.Size, st.Mtim}, errors.Join(unix.Fchmod(out, st.Mode&0o777), setTimes(dst, to, st.Atim, st.Mtim))
}

func open(dir int, p string, flags int, mode uint32) (fd int, err error) {
	err = again(func() error {
		fd, err = unix.Openat(dir, p, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
		return err
	})
	return fd, err
}

func cloneLink(src int, p string, dst int) error {
	var st unix.Stat_t
	if err := unix.Fstatat(src, p, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	target := make([]byte, unix.PathMax)
	n, err := unix.Readlinkat(src, p, target)
	if err != nil {
		return err
	}
	return errors.Join(unix.Symlinkat(string(target[:n]), dst, p), setTimes(dst, p, st.Atim, st.Mtim))
}

func unlock(string, fs.DirEntry) {}

// renameNew never replaces what is there.
func renameNew(fromDir int, from string, toDir int, to string) error {
	return unix.Renameat2(fromDir, from, toDir, to, unix.RENAME_NOREPLACE)
}
