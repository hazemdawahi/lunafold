//go:build darwin || linux

package sync

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// dirHandle is an open directory.
type dirHandle = int

// noDir is the handle that comes with an error.
const noDir dirHandle = -1

func closeDir(d dirHandle) error { return unix.Close(d) }

func dupDir(d dirHandle) (dirHandle, error) { return unix.Dup(d) }

// openDirAt opens the directory name in d; a symlink there is not followed.
func openDirAt(d dirHandle, name string) (dirHandle, error) {
	return unix.Openat(d, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

// openDirPath opens the directory at the path p, through symlinks.
func openDirPath(p string) (dirHandle, error) {
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return noDir, &os.PathError{Op: "open", Path: p, Err: err}
	}
	return fd, nil
}

// openList opens d once more, for its names: a listing never shares (and never consumes) the
// directory offset of d or its dups.
func openList(d dirHandle) (*os.File, error) {
	fd, err := unix.Openat(d, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "dir"), nil
}

// reallyEmpty: a directory that cannot be listed says so.
func reallyEmpty(dirHandle) error { return nil }

func mkdirAt(d dirHandle, name string, perm uint32) error { return unix.Mkdirat(d, name, perm) }

// renameAt renames from to to in d and replaces what is there.
func renameAt(d dirHandle, from, to string) error { return unix.Renameat(d, from, d, to) }

// removeAt removes the file or symlink name in d, or with dir the empty directory.
func removeAt(d dirHandle, name string, dir bool) error {
	flags := 0
	if dir {
		flags = unix.AT_REMOVEDIR
	}
	return unix.Unlinkat(d, name, flags)
}

// flushDir forces the entries of d to disk.
func flushDir(d dirHandle) error { return unix.Fsync(d) }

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
	fd, err := openDirPath(real)
	if err != nil {
		return nil, err
	}
	return &localFS{root: real, fd: fd, configured: root}, nil
}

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

// statHandle stats an open file or directory.
func statHandle(fd dirHandle) (localStat, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return localStat{}, err
	}
	return toLocalStat(&st), nil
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

// mayRead reports whether this user may read the file name in the folder open as dirfd.
func mayRead(dirfd int, name string) bool {
	return !errors.Is(unix.Faccessat(dirfd, name, unix.R_OK, 0), fs.ErrPermission)
}

// statBelow is statAt for an entry any number of folders below d.
func statBelow(d dirHandle, rel string) (localStat, error) { return statAt(d, rel) }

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

// openFilePath opens the regular file at path, which may lie outside of every space.
func openFilePath(path string) (*os.File, localStat, error) {
	return openFileAt(unix.AT_FDCWD, path, path)
}

// openRWAt opens the regular file name in dirfd to read and write it in place; a symlink and a file
// with other hard links are refused.
func openRWAt(dirfd int, name, rel string) (*os.File, error) {
	fd, err := unix.Openat(dirfd, name, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, &unsafePathError{path: rel}
		}
		return nil, &os.PathError{Op: "open", Path: rel, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		unix.Close(fd)
		return nil, &unsafePathError{path: rel}
	}
	return os.NewFile(uintptr(fd), rel), nil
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

// openPart opens the temp file tmp that a cut download left in dirfd (state.md §5.5). nil: there is none that serves.
func openPart(dirfd int, tmp string, exec bool) *os.File {
	f, err := openRWAt(dirfd, tmp, tmp)
	if err == nil {
		if st, serr := f.Stat(); serr == nil && (st.Mode()&0o111 != 0) == exec {
			return f
		}
		f.Close()
	}
	_ = unix.Unlinkat(dirfd, tmp, 0)
	return nil
}

// writeTemp is writeFile with the name of the temp file, tmp. A part (isPart) that is there already is written on. stays says
// after an error whether the temp file is left for the next try.
func (l *localFS) writeTemp(rel, tmp string, exec bool, mtimeMs int64, write func(f *os.File) error, check func(cur localStat) error, stays func(error) bool) (localStat, error) {
	if err := l.valid(rel); err != nil || rel == "" {
		return localStat{}, &unsafePathError{path: rel}
	}
	if err := l.free(rel, false); err != nil {
		return localStat{}, err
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
	var f *os.File
	if isPart(tmp) {
		f = openPart(pfd, tmp, exec)
	}
	if f == nil {
		fd, err := unix.Openat(pfd, tmp, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, l.perm(mode))
		if err != nil {
			return localStat{}, &os.PathError{Op: "create", Path: rel, Err: err}
		}
		f = os.NewFile(uintptr(fd), tmp)
	}
	cleanup := func(err error) {
		if !stays(err) {
			_ = unix.Unlinkat(pfd, tmp, 0)
			return
		}
		_ = unix.UtimesNanoAt(pfd, tmp, nil, unix.AT_SYMLINK_NOFOLLOW) // it can have the file's own time by now: downloadPartKeepS begins here
	}
	if err = l.chownNew(int(f.Fd()), rel); err == nil {
		err = write(f)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		cleanup(err)
		return localStat{}, err
	}
	if mtimeMs > 0 {
		ts := unix.NsecToTimespec(time.UnixMilli(mtimeMs).UnixNano())
		_ = unix.UtimesNanoAt(pfd, tmp, []unix.Timespec{ts, ts}, unix.AT_SYMLINK_NOFOLLOW)
	}
	return l.replace(pfd, tmp, rel, check, func() { cleanup(nil) })
}

// writeSymlink creates or replaces rel with a symlink to target (temp name + rename).
func (l *localFS) writeSymlink(rel, target string, check func(cur localStat) error) (localStat, error) {
	if err := l.valid(rel); err != nil || rel == "" {
		return localStat{}, &unsafePathError{path: rel}
	}
	if err := l.free(rel, false); err != nil {
		return localStat{}, err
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

// changedAt is when the entry name in d itself last changed, also by a move (Unix ns); 0 when it is not there.
func changedAt(d dirHandle, name string) int64 {
	var st unix.Stat_t
	if unix.Fstatat(d, name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
		return 0
	}
	return st.Ctim.Nano()
}

// isGone reports whether nothing stands at path.
func isGone(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}

func dirAt(p string) (dirID, bool) {
	var st unix.Stat_t
	err := unix.Lstat(p, &st)
	return dirID{uint64(st.Dev), st.Ino}, err == nil
}

// makeLock makes the empty file name in d, EEXIST when something is there. unlock removes it.
func makeLock(d dirHandle, name string) (unlock func(), err error) {
	fd, err := unix.Openat(d, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err == nil {
		err = unix.Close(fd)
	}
	return func() { _ = removeAt(d, name, false) }, err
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

// diskOf is the file system id of what the path p is on, "" when it does not say.
func diskOf(p string) string {
	var sfs unix.Statfs_t
	if unix.Statfs(p, &sfs) != nil {
		return ""
	}
	return fsid(&sfs)
}

// totalBytes is the size of the root's filesystem.
func (l *localFS) totalBytes() (int64, error) {
	var sfs unix.Statfs_t
	err := unix.Fstatfs(l.fd, &sfs)
	return int64(sfs.Blocks) * int64(sfs.Bsize), err
}

// freeBytes is the space available to the user on the root's filesystem.
func (l *localFS) freeBytes() (int64, error) {
	var sfs unix.Statfs_t
	if err := unix.Fstatfs(l.fd, &sfs); err != nil {
		return 0, err
	}
	return int64(sfs.Bavail) * int64(sfs.Bsize), nil
}
