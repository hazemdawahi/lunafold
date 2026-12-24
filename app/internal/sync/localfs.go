//go:build darwin || linux

package sync

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// fileKind is what a local path is.
type fileKind uint8

const (
	kindNone fileKind = iota
	kindFile
	kindDir
	kindSymlink
	kindOther // fifo, socket, device: never synced
)

// localStat is the part of a local stat the syncer compares (state.md §8.1: size, mtime, inode).
type localStat struct {
	Kind    fileKind
	Size    int64
	MtimeNs int64
	Ino     uint64
	Dev     uint64
	Mode    uint32
	// CtimeNs is when the disk last changed the entry (engine.older). A record from before D-712 has none.
	CtimeNs int64 `json:",omitempty"`
	// Mounted: it lay on another disk or volume than the root, one that is mounted inside it (engine.away). Only a record says it.
	Mounted bool `json:",omitempty"`
}

func (s localStat) exec() bool { return s.Kind == kindFile && s.Mode&0o111 != 0 }

// sameFile reports whether two stats describe the same unchanged file (size, mtime, inode, kind).
func (s localStat) sameFile(o localStat) bool {
	return s.Kind == o.Kind && s.Size == o.Size && s.MtimeNs == o.MtimeNs && s.Ino == o.Ino
}

// unsafePathError: a parent component is a symlink, or the path would leave the space root
// (state.md §5.4); the change is skipped with warning unsafe_path.
type unsafePathError struct{ path string }

func (e *unsafePathError) Error() string { return "unsafe path " + e.path }

// notDirError: an ancestor of the path is a file locally.
type notDirError struct{ path, blocking string }

func (e *notDirError) Error() string { return e.blocking + " is not a directory (for " + e.path + ")" }

// localFS is a space root opened as a directory handle. Every operation resolves its path from that
// handle one component at a time without following symlinks (macOS: openat with
// O_NOFOLLOW|O_DIRECTORY per component; Linux: openat2 RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS) and
// changes files only through temp files and renameat/unlinkat on those handles (state.md §5.4).
type localFS struct {
	root string // the resolved root path
	fd   int
	// configured is the root as configured; strict roots follow trusted symlinks only.
	configured string
	strict     bool
	// private creates files 0600 (0700 with exec) and directories 0700 (ConfinedDir).
	private bool
	// owner, when set, owns every file, symlink and directory this handle creates (a root machine
	// runner gives them to the agent user, machine.md §1.2).
	owner *contract.FileOwner
	// dirty are the directories whose entries this handle changed since the last syncDirs, and made
	// the inodes of those it made.
	dmu   gosync.Mutex
	dirty map[string]struct{}
	made  map[uint64]struct{}
}

// chownNew gives the entry fd, which this handle just created, its owner.
func (l *localFS) chownNew(fd int, rel string) error {
	if l.owner == nil {
		return nil
	}
	if err := unix.Fchown(fd, l.owner.UID, l.owner.GID); err != nil {
		return &os.PathError{Op: "chown", Path: rel, Err: err}
	}
	return nil
}

// checkNewLink: fd (opened on a name without following it) must still be the lone symlink this
// process just created, not an entry the agent put in its place before the chown.
func checkNewLink(fd int, rel string) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFLNK || st.Nlink != 1 || int(st.Uid) != os.Geteuid() {
		return &unsafePathError{path: rel}
	}
	return nil
}

// perm is mode, limited to the owner for a private root.
func (l *localFS) perm(mode uint32) uint32 {
	if l.private {
		return mode & 0o700
	}
	return mode
}

// openRoot opens the space root. A laptop may reach its root through any symlink: everything there
// runs as the owner. A machine (strict) follows only trusted symlinks (trustedLink): the agent owns
// its tree and the directories above it, and must not point the root runner at another directory
// by putting a symlink in place of the root or of a parent (SEC-9, machine.md §1.2–§1.3).
func openRoot(root string, strict bool) (*localFS, error) {
	if strict {
		fd, real, err := openTrustedDir(root)
		if err != nil {
			return nil, err
		}
		return &localFS{root: real, fd: fd, configured: root, strict: true}, nil
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(real, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: real, Err: err}
	}
	return &localFS{root: real, fd: fd, configured: root}, nil
}

func (l *localFS) Close() error { return unix.Close(l.fd) }

// stale reports whether the root path now names another directory than the open handle (the
// folder was replaced or removed, or on a machine a parent became an untrusted symlink).
func (l *localFS) stale() bool {
	var a, b unix.Stat_t
	if unix.Fstat(l.fd, &a) != nil {
		return true
	}
	if l.strict {
		fd, _, err := openTrustedDir(l.configured)
		if err != nil {
			return true
		}
		defer unix.Close(fd)
		if unix.Fstat(fd, &b) != nil {
			return true
		}
	} else if unix.Stat(l.root, &b) != nil {
		return true
	}
	return a.Ino != b.Ino || uint64(a.Dev) != uint64(b.Dev)
}

// maxSymlinkHops bounds the trusted symlinks followed while opening a strict root (like ELOOP).
const maxSymlinkHops = 40

// openTrustedDir opens the absolute directory p one component at a time with O_NOFOLLOW, following
// only trusted symlinks; it returns the fd and the resolved path.
func openTrustedDir(p string) (int, string, error) {
	if !filepath.IsAbs(p) {
		return -1, "", &unsafePathError{path: p}
	}
	for hops := 0; hops <= maxSymlinkHops; hops++ {
		fd, real, next, err := walkTrusted(p)
		if err != nil || next == "" {
			return fd, real, err
		}
		p = next
	}
	return -1, "", &os.PathError{Op: "open", Path: p, Err: unix.ELOOP}
}

// walkTrusted opens p from "/"; at a trusted symlink it stops and returns the path to walk next.
func walkTrusted(p string) (fd int, real, next string, err error) {
	fd, err = unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, "", "", &os.PathError{Op: "open", Path: "/", Err: err}
	}
	done := "/"
	segs := strings.Split(strings.TrimPrefix(filepath.Clean(p), "/"), "/")
	for i, seg := range segs {
		if seg == "" {
			continue
		}
		nfd, oerr := unix.Openat(fd, seg, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if oerr == nil {
			unix.Close(fd)
			fd, done = nfd, filepath.Join(done, seg)
			continue
		}
		target, isLink, terr := trustedLink(fd, seg, filepath.Join(done, seg))
		unix.Close(fd)
		switch {
		case terr != nil:
			return -1, "", "", terr
		case !isLink:
			return -1, "", "", &os.PathError{Op: "open", Path: filepath.Join(done, seg), Err: oerr}
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(done, target)
		}
		return -1, "", filepath.Join(append([]string{target}, segs[i+1:]...)...), nil
	}
	return fd, done, "", nil
}

// trustedLink reads the symlink name in dirfd when only root can have put it there: it belongs to
// root, and so does its directory, which no group or other user may write. Any other symlink is an
// unsafePathError; isLink is false when name is not a symlink at all.
func trustedLink(dirfd int, name, full string) (target string, isLink bool, err error) {
	var st, dir unix.Stat_t
	if unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil || st.Mode&unix.S_IFMT != unix.S_IFLNK {
		return "", false, nil
	}
	if err := unix.Fstat(dirfd, &dir); err != nil {
		return "", true, err
	}
	if st.Uid != 0 || dir.Uid != 0 || dir.Mode&0o022 != 0 {
		return "", true, &unsafePathError{path: full}
	}
	target, err = readlinkAt(dirfd, name)
	return target, true, err
}

func splitRel(rel string) []string {
	if rel == "" {
		return nil
	}
	return strings.Split(rel, "/")
}

// validRel rejects relative paths that could leave the root whatever the filesystem holds:
// absolute paths and empty, "." or ".." components.
func validRel(rel string) error {
	if strings.HasPrefix(rel, "/") || strings.ContainsRune(rel, 0) {
		return &unsafePathError{path: rel}
	}
	for _, seg := range splitRel(rel) {
		if seg == "" || seg == "." || seg == ".." {
			return &unsafePathError{path: rel}
		}
	}
	return nil
}

// openDir opens directory rel ("" = root) and returns its fd; create makes missing directories.
func (l *localFS) openDir(rel string, create bool) (int, error) {
	if err := validRel(rel); err != nil {
		return -1, err
	}
	if !create {
		if fd, err, ok := openBeneath(l.fd, rel); ok {
			if err == nil {
				return fd, nil
			}
			if !errors.Is(err, unix.ELOOP) && !errors.Is(err, unix.EXDEV) && !errors.Is(err, unix.ENOTDIR) {
				return -1, &os.PathError{Op: "open", Path: rel, Err: err}
			}
			// Fall through to the per-component walk for a precise error.
		}
	}
	fd, err := unix.Dup(l.fd)
	if err != nil {
		return -1, err
	}
	done := ""
	for _, seg := range splitRel(rel) {
		next := joinPath(done, seg)
		nfd, err := unix.Openat(fd, seg, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		created := false
		if errors.Is(err, unix.ENOENT) && create {
			merr := unix.Mkdirat(fd, seg, l.perm(0o777))
			if merr != nil && !errors.Is(merr, unix.EEXIST) {
				unix.Close(fd)
				return -1, &os.PathError{Op: "mkdir", Path: next, Err: merr}
			}
			created = merr == nil
			if created {
				l.changed("mkdir", next)
			}
			nfd, err = unix.Openat(fd, seg, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		}
		if err == nil && created {
			if cerr := l.chownNew(nfd, next); cerr != nil {
				unix.Close(nfd)
				unix.Close(fd)
				return -1, cerr
			}
			l.noteMade(nfd)
		}
		if err != nil {
			var st unix.Stat_t
			serr := unix.Fstatat(fd, seg, &st, unix.AT_SYMLINK_NOFOLLOW)
			unix.Close(fd)
			if serr == nil {
				switch st.Mode & unix.S_IFMT {
				case unix.S_IFLNK:
					return -1, &unsafePathError{path: rel}
				case unix.S_IFDIR:
				default:
					return -1, &notDirError{path: rel, blocking: next}
				}
			}
			return -1, &os.PathError{Op: "open", Path: next, Err: err}
		}
		unix.Close(fd)
		fd, done = nfd, next
	}
	return fd, nil
}

// lstat stats rel without following a final symlink; a missing path is Kind kindNone.
func (l *localFS) lstat(rel string) (localStat, error) {
	if rel == "" {
		var st unix.Stat_t
		if err := unix.Fstat(l.fd, &st); err != nil {
			return localStat{}, err
		}
		return toLocalStat(&st), nil
	}
	if err := validRel(rel); err != nil {
		return localStat{}, err
	}
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		if isNotExist(err) {
			return localStat{}, nil
		}
		return localStat{}, err
	}
	defer unix.Close(pfd)
	return statAt(pfd, baseOf(rel))
}

// changeTime is when the entry rel itself last changed, also by a move (Unix ns); 0 when it is not there.
func (l *localFS) changeTime(rel string) int64 {
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		return 0
	}
	defer unix.Close(pfd)
	var st unix.Stat_t
	if unix.Fstatat(pfd, baseOf(rel), &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
		return 0
	}
	return st.Ctim.Nano()
}

func statAt(dirfd int, name string) (localStat, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return localStat{}, nil
		}
		return localStat{}, err
	}
	return toLocalStat(&st), nil
}

func toLocalStat(st *unix.Stat_t) localStat {
	s := localStat{Size: st.Size, Ino: st.Ino, Dev: uint64(st.Dev), Mode: uint32(st.Mode) & 0o7777, MtimeNs: mtimeNs(st),
		CtimeNs: st.Ctim.Nano()}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		s.Kind = kindFile
	case unix.S_IFDIR:
		s.Kind, s.Size = kindDir, 0
	case unix.S_IFLNK:
		s.Kind = kindSymlink
	default:
		s.Kind = kindOther
	}
	return s
}

func isNotExist(err error) bool {
	return errors.Is(err, unix.ENOENT) || errors.Is(err, os.ErrNotExist)
}

// openFile opens a regular file for reading without following symlinks.
func (l *localFS) openFile(rel string) (*os.File, localStat, error) {
	if err := validRel(rel); err != nil || rel == "" {
		return nil, localStat{}, &unsafePathError{path: rel}
	}
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		return nil, localStat{}, err
	}
	defer unix.Close(pfd)
	return openFileAt(pfd, baseOf(rel), rel)
}

func openFileAt(dirfd int, name, rel string) (*os.File, localStat, error) {
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, localStat{}, &unsafePathError{path: rel}
		}
		return nil, localStat{}, &os.PathError{Op: "open", Path: rel, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, localStat{}, err
	}
	ls := toLocalStat(&st)
	if ls.Kind != kindFile {
		unix.Close(fd)
		return nil, ls, fmt.Errorf("%s is not a regular file", rel)
	}
	return os.NewFile(uintptr(fd), filepath.Join("space", rel)), ls, nil
}

// readFile reads a small file (rule files, settings) without following symlinks.
func (l *localFS) readFile(rel string, maxBytes int64) ([]byte, error) {
	f, st, err := l.openFile(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st.Size > maxBytes {
		return nil, fmt.Errorf("%s: %d bytes is too large to read", rel, st.Size)
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

// readlink returns a symlink's raw target.
func (l *localFS) readlink(rel string) (string, error) {
	if err := validRel(rel); err != nil || rel == "" {
		return "", &unsafePathError{path: rel}
	}
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		return "", err
	}
	defer unix.Close(pfd)
	return readlinkAt(pfd, baseOf(rel))
}

func readlinkAt(dirfd int, name string) (string, error) {
	for size := 256; ; size *= 2 {
		buf := make([]byte, size)
		n, err := unix.Readlinkat(dirfd, name, buf)
		if err != nil {
			return "", err
		}
		if n < size {
			return string(buf[:n]), nil
		}
	}
}

// errLocalChanged: the target changed between the check and the replacement (state.md §8.1).
var errLocalChanged = errors.New("local path changed during the apply")

// writeFile creates or replaces rel by writing a temp file in the same directory and renaming it
// over the target (state.md §5.4). check sees the target's stat right before the rename; an error
// from it aborts. mtimeMs (if > 0) becomes the file's modification time.
func (l *localFS) writeFile(rel string, exec bool, mtimeMs int64, write func(w io.Writer) error, check func(cur localStat) error) (localStat, error) {
	if err := validRel(rel); err != nil || rel == "" {
		return localStat{}, &unsafePathError{path: rel}
	}
	pfd, err := l.openDir(parentOf(rel), true)
	if err != nil {
		return localStat{}, err
	}
	defer unix.Close(pfd)
	mode := uint32(0o666)
	if exec {
		mode = 0o777
	}
	tmp := tempName()
	fd, err := unix.Openat(pfd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, l.perm(mode))
	if err != nil {
		return localStat{}, &os.PathError{Op: "create", Path: rel, Err: err}
	}
	f := os.NewFile(uintptr(fd), tmp)
	cleanup := func() { _ = unix.Unlinkat(pfd, tmp, 0) }
	if err := l.chownNew(fd, rel); err != nil {
		f.Close()
		cleanup()
		return localStat{}, err
	}
	if err := write(f); err != nil {
		f.Close()
		cleanup()
		return localStat{}, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		cleanup()
		return localStat{}, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return localStat{}, err
	}
	if mtimeMs > 0 {
		ts := unix.NsecToTimespec(time.UnixMilli(mtimeMs).UnixNano())
		_ = unix.UtimesNanoAt(pfd, tmp, []unix.Timespec{ts, ts}, unix.AT_SYMLINK_NOFOLLOW)
	}
	return l.replace(pfd, tmp, rel, check, cleanup)
}

// writeSymlink creates or replaces rel with a symlink to target (temp name + rename).
func (l *localFS) writeSymlink(rel, target string, check func(cur localStat) error) (localStat, error) {
	if err := validRel(rel); err != nil || rel == "" {
		return localStat{}, &unsafePathError{path: rel}
	}
	pfd, err := l.openDir(parentOf(rel), true)
	if err != nil {
		return localStat{}, err
	}
	defer unix.Close(pfd)
	tmp := tempName()
	if err := unix.Symlinkat(target, pfd, tmp); err != nil {
		return localStat{}, &os.PathError{Op: "symlink", Path: rel, Err: err}
	}
	cleanup := func() { _ = unix.Unlinkat(pfd, tmp, 0) }
	if l.owner != nil {
		if err := chownNewSymlink(pfd, tmp, rel, l.owner); err != nil {
			cleanup()
			return localStat{}, err
		}
	}
	return l.replace(pfd, tmp, rel, check, cleanup)
}

func (l *localFS) replace(pfd int, tmp, rel string, check func(localStat) error, cleanup func()) (localStat, error) {
	name := baseOf(rel)
	if check != nil {
		unlock, err := gitLock(pfd, rel)
		if err != nil {
			cleanup()
			return localStat{}, err
		}
		defer unlock()
	}
	cur, err := statAt(pfd, name)
	if err == nil && check != nil {
		err = check(cur)
	}
	if err == nil && cur.Kind == kindDir {
		err = fmt.Errorf("%s is a directory locally", rel)
	}
	if err != nil {
		cleanup()
		return localStat{}, err
	}
	if err := unix.Renameat(pfd, tmp, pfd, name); err != nil {
		cleanup()
		return localStat{}, &os.PathError{Op: "rename", Path: rel, Err: err}
	}
	l.changed("rename", rel)
	st, err := statAt(pfd, name)
	if err == nil && st.Kind == kindNone {
		// Its folder went to the trash or away with it: nothing is in place, and the caller tries again.
		err = &os.PathError{Op: "stat", Path: rel, Err: unix.ENOENT}
	}
	return st, err
}

// fsTrace, when set, sees in order what this package puts on the disk: "rename", "remove" and
// "mkdir" with the local path they made or removed, "syncdir" with a directory whose entries were
// flushed, and "save" with each record path of a database save. Tests set it once, before any
// engine runs.
var fsTrace func(op, path string)

// changed notes that op made or removed the entry rel: the entries of its directory are not on disk
// until that directory is flushed (syncDirs).
func (l *localFS) changed(op, rel string) {
	if fsTrace != nil {
		fsTrace(op, rel)
	}
	l.dmu.Lock()
	if l.dirty == nil {
		l.dirty = map[string]struct{}{}
	}
	l.dirty[parentOf(rel)] = struct{}{}
	l.dmu.Unlock()
}

// noteMade notes that this handle made the directory fd.
func (l *localFS) noteMade(fd int) {
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil {
		return
	}
	l.dmu.Lock()
	defer l.dmu.Unlock()
	if l.made == nil {
		l.made = map[uint64]struct{}{}
	}
	l.made[st.Ino] = struct{}{}
}

// madeDir reports whether this handle made the directory with this inode.
func (l *localFS) madeDir(ino uint64) bool {
	l.dmu.Lock()
	defer l.dmu.Unlock()
	_, ok := l.made[ino]
	return ok
}

// mkdir creates directory rel and its missing parents.
func (l *localFS) mkdir(rel string) (localStat, error) {
	fd, err := l.openDir(rel, true)
	if err != nil {
		return localStat{}, err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return localStat{}, err
	}
	return toLocalStat(&st), nil
}

// remove deletes a file, symlink or empty directory; a missing path is not an error.
func (l *localFS) remove(rel string, dir bool) error {
	if err := validRel(rel); err != nil || rel == "" {
		return &unsafePathError{path: rel}
	}
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		if isNotExist(err) {
			return nil
		}
		return err
	}
	defer unix.Close(pfd)
	flags := 0
	if dir {
		flags = unix.AT_REMOVEDIR
	}
	if err := unix.Unlinkat(pfd, baseOf(rel), flags); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return &os.PathError{Op: "remove", Path: rel, Err: err}
	}
	l.changed("remove", rel)
	return nil
}

// gitLock takes git's own lock on rel, a file in pfd, when that is a file git changes only under
// <file>.lock (gitLocked): no commit of git's then lands between a check here and the write after it.
func gitLock(pfd int, rel string) (unlock func(), err error) {
	if !gitLocked(rel) {
		return func() {}, nil
	}
	lock := baseOf(rel) + ".lock"
	fd, err := unix.Openat(pfd, lock, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, &os.PathError{Op: "lock", Path: rel, Err: err}
	}
	unix.Close(fd)
	return func() { _ = unix.Unlinkat(pfd, lock, 0) }, nil
}

// lockHeld names the lock file when err says that git had it (gitLock), else "".
func lockHeld(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) && pe.Op == "lock" && errors.Is(pe.Err, unix.EEXIST) {
		return pe.Path + ".lock"
	}
	return ""
}

// removeSame removes the file or symlink rel unless it changed since it was old (errLocalChanged).
func (l *localFS) removeSame(rel string, old localStat) error {
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		return err
	}
	defer unix.Close(pfd)
	unlock, err := gitLock(pfd, rel)
	if err != nil {
		return err
	}
	defer unlock()
	if cur, err := statAt(pfd, baseOf(rel)); err != nil || !unchanged(cur, old) {
		return errLocalChanged
	}
	return l.remove(rel, false)
}

// rename moves from to to without replacing an existing target.
func (l *localFS) rename(from, to string) error {
	for _, rel := range []string{from, to} {
		if err := validRel(rel); err != nil || rel == "" {
			return &unsafePathError{path: rel}
		}
	}
	ffd, err := l.openDir(parentOf(from), false)
	if err != nil {
		return err
	}
	defer unix.Close(ffd)
	tfd, err := l.openDir(parentOf(to), true)
	if err != nil {
		return err
	}
	defer unix.Close(tfd)
	if err := renameFresh(ffd, baseOf(from), tfd, baseOf(to)); err != nil {
		return &os.PathError{Op: "rename", Path: from, Err: err}
	}
	l.changed("remove", from)
	l.changed("rename", to)
	return nil
}

// syncDir flushes a directory's entries (after renames, before the records are saved).
func (l *localFS) syncDir(rel string) error {
	fd, err := l.openDir(rel, false)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Fsync(fd); err != nil {
		return &os.PathError{Op: "fsync", Path: rel, Err: err}
	}
	if fsTrace != nil {
		fsTrace("syncdir", rel)
	}
	return nil
}

// syncDirs flushes the entries of every directory this handle changed since the last call
// (state.md §5.4, D-323). A file is forced to disk before its rename, but the rename itself, a
// removal and a new directory are on disk only once their directory is: a record saved before that
// can survive a power cut that the rename does not, and the next scan then takes the old file for
// a local change, or the missing one for a local delete. It returns the first failure; a directory
// that is gone needs none (its own removal marked its parent).
func (l *localFS) syncDirs() error {
	l.dmu.Lock()
	dirs := l.dirty
	l.dirty = nil
	l.dmu.Unlock()
	var first error
	for _, rel := range slices.Sorted(maps.Keys(dirs)) {
		if err := l.syncDir(rel); err != nil && !isNotExist(err) && first == nil {
			first = err
		}
	}
	return first
}

// readDirNames lists a directory fd's entry names. It reads through a new open of "." so the
// listing never shares (and never consumes) the directory offset of dirfd or its dups.
func readDirNames(dirfd int) ([]string, error) {
	fd, err := unix.Openat(dirfd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "dir")
	defer f.Close()
	return f.Readdirnames(-1)
}

// treeID identifies a space root's tree (state.md §9, CR-1): filesystem id, root inode, root
// birth time and the volume's own id. Two of them are compared with treeID.same.
type treeID struct {
	Fsid  string `json:"fsid"`
	Ino   uint64 `json:"ino"`
	Birth int64  `json:"birth"`
	// Volume is "" when the volume tells none, and in a record from before D-710.
	Volume string `json:"volume,omitempty"`
}

func (l *localFS) identity() (treeID, error) {
	volume := volumeID(l.fd) // before the calls that fail once a drive is pulled: "" means that it has none
	var sfs unix.Statfs_t
	if err := unix.Fstatfs(l.fd, &sfs); err != nil {
		return treeID{}, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(l.fd, &st); err != nil {
		return treeID{}, err
	}
	return treeID{Fsid: fsid(&sfs), Ino: st.Ino, Birth: birthNs(l.fd, &st), Volume: volume}, nil
}

func fsid(sfs *unix.Statfs_t) string {
	return fmt.Sprintf("%x:%x", uint32(sfs.Fsid.Val[0]), uint32(sfs.Fsid.Val[1]))
}

// freeBytes is the space available to the user on the root's filesystem.
func (l *localFS) freeBytes() (int64, error) {
	var sfs unix.Statfs_t
	if err := unix.Fstatfs(l.fd, &sfs); err != nil {
		return 0, err
	}
	return int64(sfs.Bavail) * int64(sfs.Bsize), nil
}
