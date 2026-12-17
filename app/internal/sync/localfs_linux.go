//go:build linux

package sync

import (
	"errors"
	"os"
	"sync/atomic"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func mtimeNs(st *unix.Stat_t) int64 { return st.Mtim.Nano() }

// birthNs is the root's birth time from statx (0 when the filesystem does not record it).
func birthNs(fd int, _ *unix.Stat_t) int64 {
	var stx unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_BTIME, &stx); err != nil || stx.Mask&unix.STATX_BTIME == 0 {
		return 0
	}
	return stx.Btime.Sec*1e9 + int64(stx.Btime.Nsec)
}

func renameNoReplace(fromfd int, from string, tofd int, to string) error {
	return unix.Renameat2(fromfd, from, tofd, to, unix.RENAME_NOREPLACE)
}

// chownNewSymlink gives the symlink name, just created in dirfd, owner o: it opens the link itself
// (O_PATH|O_NOFOLLOW), checks it is still that link, and changes the owner of that descriptor.
func chownNewSymlink(dirfd int, name, rel string, o *contract.FileOwner) error {
	fd, err := unix.Openat(dirfd, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "chown", Path: rel, Err: err}
	}
	defer unix.Close(fd)
	if err := checkNewLink(fd, rel); err != nil {
		return err
	}
	if err := unix.Fchownat(fd, "", o.UID, o.GID, unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return &os.PathError{Op: "chown", Path: rel, Err: err}
	}
	return nil
}

// noOpenat2 is set once the kernel or a seccomp filter refuses openat2.
var noOpenat2 atomic.Bool

// openBeneath opens directory rel below dirfd with openat2 RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS
// (state.md §5.4). ok is false when openat2 is unavailable; the caller walks per component.
func openBeneath(dirfd int, rel string) (int, error, bool) {
	if noOpenat2.Load() {
		return -1, nil, false
	}
	if rel == "" {
		rel = "."
	}
	fd, err := unix.Openat2(dirfd, rel, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS,
	})
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) {
		noOpenat2.Store(true)
		return -1, nil, false
	}
	return fd, err, true
}
