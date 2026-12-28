//go:build linux

package sync

import (
	"errors"
	"os"
	"slices"
	"strings"
	"sync/atomic"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func mtimeNs(st *unix.Stat_t) int64 { return st.Mtim.Nano() }

// birthNs is the root's birth time.
func birthNs(fd int, _ *unix.Stat_t) int64 { return madeAt(fd, "") }

// madeAt is when the entry name of the folder dirfd was made, or dirfd itself for "", from statx (0 when the filesystem does not
// record it). ext4 gives the inode number of a deleted folder to the next one, often at once.
func madeAt(dirfd int, name string) int64 {
	var stx unix.Statx_t
	err := unix.Statx(dirfd, name, unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BTIME, &stx)
	if err != nil || stx.Mask&unix.STATX_BTIME == 0 {
		return 0
	}
	return stx.Btime.Sec*1e9 + int64(stx.Btime.Nsec)
}

// swapAt has the entries a and b of d change their names in one step. A file system that cannot says EINVAL.
func swapAt(d int, a, b string) error { return unix.Renameat2(d, a, d, b, unix.RENAME_EXCHANGE) }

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

// volumeFolds: Linux has no such query (ext4 folds per directory); detectFold uses the root's name.
func volumeFolds(string) (fold, ok bool) { return false, false }

// volumeType: not asked on Linux; a disk that folds names there gets the wide key (D-114).
func volumeType(string) string { return "" }

// foldingTypes are the Linux filesystems that fold names on every mount (ext4 and f2fs casefold
// per folder: probeFold sees that for the root only).
var foldingTypes = []string{"vfat", "msdos", "exfat", "hfsplus", "cifs", "smb3"}

// mountUnescape undoes /proc/self/mountinfo's octal escapes.
var mountUnescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// mountsBelow lists the volumes mounted below dir, a real path (/proc/self/mountinfo); Linux has
// no query for a volume's fold, so it goes by the filesystem type.
func mountsBelow(dir string) []volume {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	var out []volume
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		i := slices.Index(f, "-")
		if len(f) < 5 || i < 0 || i+1 >= len(f) {
			continue
		}
		rel, ok := strings.CutPrefix(mountUnescape.Replace(f[4]), dir+"/")
		if !ok || rel == "" || f[i+1] == "autofs" { // that one is there also while the disk it stands for is not
			continue
		}
		out = append(out, volume{dir: rel, fold: slices.Contains(foldingTypes, f[i+1])})
	}
	return out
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
