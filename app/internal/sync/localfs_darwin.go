//go:build darwin

package sync

import (
	"os"
	"strings"
	gosync "sync"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func mtimeNs(st *unix.Stat_t) int64 { return st.Mtim.Nano() }

func birthNs(_ int, st *unix.Stat_t) int64 { return st.Btim.Nano() }

func renameNoReplace(fromfd int, from string, tofd int, to string) error {
	return unix.RenameatxNp(fromfd, from, tofd, to, unix.RENAME_EXCL)
}

// pcCaseSensitive is _PC_CASE_SENSITIVE of the SDK's sys/unistd.h.
const pcCaseSensitive = 11

// volumeFolds asks the volume of path whether it compares names case-insensitively; ok is false
// when the volume does not say.
func volumeFolds(path string) (fold, ok bool) {
	v, err := unix.Pathconf(path, pcCaseSensitive)
	if err != nil {
		return false, false
	}
	return v == 0, true
}

// mountFolds keeps each mounted volume's answer (mount point and fsid → folds): getfsstat does not
// wait on a network volume's server, its pathconf may, so it is asked once per mount.
var mountFolds gosync.Map

type mountKey struct {
	on   string
	fsid unix.Fsid
}

// mountsBelow lists the volumes mounted below dir, a real path (getfsstat).
func mountsBelow(dir string) []volume {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil || n == 0 {
		return nil
	}
	buf := make([]unix.Statfs_t, n+8)
	if n, err = unix.Getfsstat(buf, unix.MNT_NOWAIT); err != nil {
		return nil
	}
	var out []volume
	for i := range buf[:n] {
		on := unix.ByteSliceToString(buf[i].Mntonname[:])
		rel, ok := strings.CutPrefix(on, dir+"/")
		if !ok || rel == "" {
			continue
		}
		key := mountKey{on, buf[i].Fsid}
		fold, known := mountFolds.Load(key)
		if !known {
			f, ok := volumeFolds(on)
			fold = f || !ok
			mountFolds.Store(key, fold)
		}
		out = append(out, volume{dir: rel, fold: fold.(bool), kind: unix.ByteSliceToString(buf[i].Fstypename[:])})
	}
	return out
}

// volumeType names the filesystem of the volume of path ("apfs", "hfs", "exfat", "msdos", "smbfs",
// …; "" when statfs fails).
func volumeType(path string) string {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return ""
	}
	return unix.ByteSliceToString(st.Fstypename[:])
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
