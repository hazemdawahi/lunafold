//go:build darwin || linux

package sync

import (
	"cmp"
	"errors"
	"os"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// SetExec makes the file at rel executable or not, and returns what it is then.
func (d *SpaceDir) SetExec(rel string, exec bool) (contract.DataStat, error) {
	f, st, err := d.l.openFile(rel)
	if err != nil {
		return contract.DataStat{}, spaceDirError(err, rel)
	}
	defer f.Close()
	if st.exec() != exec {
		mode := st.Mode &^ 0o111
		if exec {
			mode |= mode & 0o444 >> 2
		}
		if err := unix.Fchmod(int(f.Fd()), mode); err != nil {
			return contract.DataStat{}, &os.PathError{Op: "chmod", Path: rel, Err: err}
		}
	}
	return d.Stat(rel)
}

// mayChange reports whether this user may add and remove entries of the folder fd.
func mayChange(fd int) bool { return unix.Faccessat(fd, ".", unix.W_OK|unix.X_OK, 0) == nil }

// whileHeld runs fn once: an open file is in nobody's way here.
func whileHeld(fn func() error) error { return fn() }

// moveIn renames from to name in d. fresh: nothing is there, and nothing that came since is replaced.
func moveIn(from string, d int, name string, fresh bool) error {
	if fresh {
		return renameFresh(unix.AT_FDCWD, from, d, name)
	}
	return unix.Renameat(unix.AT_FDCWD, from, d, name)
}

func moveOut(d int, name, to string) error { return unix.Renameat(d, name, unix.AT_FDCWD, to) }

func linkOut(d int, name, to string) error { return unix.Linkat(d, name, unix.AT_FDCWD, to, 0) }

// renameFresh is renameNoReplace, also on a disk that has no such rename (exFAT, some network volumes): a look comes first
// there.
func renameFresh(fromfd int, from string, tofd int, to string) error {
	err := renameNoReplace(fromfd, from, tofd, to)
	if !errors.Is(err, unix.ENOTSUP) && !errors.Is(err, unix.EINVAL) {
		return err
	}
	if st, serr := statAt(tofd, to); serr != nil || st.Kind != kindNone {
		return cmp.Or(serr, error(unix.EEXIST))
	}
	return unix.Renameat(fromfd, from, tofd, to)
}
