//go:build darwin

package sync

import (
	"os"
	"strings"
	gosync "sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func mtimeNs(st *unix.Stat_t) int64 { return st.Mtim.Nano() }

func birthNs(_ int, st *unix.Stat_t) int64 { return st.Btim.Nano() }

// madeAt: nobody has to ask, since macOS gives no number a second time.
func madeAt(int, string) int64 { return 0 }

// swapAt has the entries a and b of d change their names in one step. A disk that cannot (exFAT, some network volumes) says
// ENOTSUP.
func swapAt(d int, a, b string) error { return unix.RenameatxNp(d, a, d, b, unix.RENAME_SWAP) }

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

// mountFolds keeps each mounted volume's answer (mount point and fsid → *mountProbe): getfsstat
// does not wait on a network volume's server, its pathconf may, so it is asked once per mount, off
// the engine goroutine.
var mountFolds gosync.Map

type mountKey struct {
	on   string
	fsid unix.Fsid
}

// mountProbe is one mount's answer: fold is set when done is closed.
type mountProbe struct {
	done chan struct{}
	fold bool
}

// mountWait is how long the round that finds a mount waits for its answer; askMount asks it.
var (
	mountWait = 50 * time.Millisecond
	askMount  = volumeFolds
)

// mountFold reports whether the mount at key folds names. A mount that does not say, or has not
// answered yet (a network volume whose server is gone), counts as folding; no round waits on it
// past the first mountWait.
func mountFold(key mountKey) bool {
	v, loaded := mountFolds.LoadOrStore(key, &mountProbe{done: make(chan struct{})})
	p := v.(*mountProbe)
	if !loaded {
		go func() {
			f, ok := askMount(key.on)
			p.fold = f || !ok
			close(p.done)
		}()
		t := time.NewTimer(mountWait)
		defer t.Stop()
		select {
		case <-p.done:
		case <-t.C:
		}
	}
	select {
	case <-p.done:
		return p.fold
	default:
		return true
	}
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
		out = append(out, volume{dir: rel, kind: unix.ByteSliceToString(buf[i].Fstypename[:]),
			probe: func() bool { return mountFold(key) }})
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
