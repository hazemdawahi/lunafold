//go:build !windows

package store

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// openPlain opens a plain file. It follows no link, and a named pipe in its place holds up nobody.
func openPlain(path string, flag int) (*os.File, error) {
	f, err := os.OpenFile(path, flag|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, errors.New(path + " is not a plain file")
	}
	return f, nil
}

// empty takes everything out of the file that a job's reader wrote into, when it is still that file, this user's, and has no
// second name.
func empty(c contract.JobCopy) error {
	f, err := openPlain(c.Path, os.O_WRONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	if int64(st.Dev) != c.Dev || int64(st.Ino) != c.Ino || int(st.Uid) != os.Geteuid() || st.Nlink != 1 {
		return errors.New(c.Path + " is another file now")
	}
	return f.Truncate(0)
}
