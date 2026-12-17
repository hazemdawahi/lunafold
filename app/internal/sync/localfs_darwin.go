//go:build darwin

package sync

import (
	"os"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func mtimeNs(st *unix.Stat_t) int64 { return st.Mtim.Nano() }

func birthNs(_ int, st *unix.Stat_t) int64 { return st.Btim.Nano() }

func renameNoReplace(fromfd int, from string, tofd int, to string) error {
	return unix.RenameatxNp(fromfd, from, tofd, to, unix.RENAME_EXCL)
}

// openBeneath: macOS has no openat2; openDir walks per component with O_NOFOLLOW (state.md §5.4).
func openBeneath(_ int, _ string) (fd int, err error, ok bool) { return -1, nil, false }

// chownNewSymlink gives the symlink name, just created in dirfd, owner o: it opens the link itself
// (O_SYMLINK), checks it is still that link, and changes the owner of that descriptor.
func chownNewSymlink(dirfd int, name, rel string, o *contract.FileOwner) error {
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_SYMLINK|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return &os.PathError{Op: "chown", Path: rel, Err: err}
	}
	defer unix.Close(fd)
	if err := checkNewLink(fd, rel); err != nil {
		return err
	}
	if err := unix.Fchown(fd, o.UID, o.GID); err != nil {
		return &os.PathError{Op: "chown", Path: rel, Err: err}
	}
	return nil
}
