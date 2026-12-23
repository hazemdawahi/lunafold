//go:build darwin || linux

package sync

import (
	"cmp"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// SpaceDir gives the data layer (data.md §5) the engine's safe changes of a space's folder, beside ConfinedDir: no
// component is followed when it is a symlink (state.md §5.4), and no file is written in place. A file or a folder comes in
// and goes out by one rename, so the caller's end is on the file system of the space. One goroutine uses it.
type SpaceDir struct {
	l   *localFS
	dev uint64 // of the root
	// there is the folder that Missing found last. lists are the folders that Spelling listed on the way to its last path:
	// paths come in their order, so each folder is listed once.
	there *string
	lists []dirList
}

// dirList is a folder with its names, and once somebody asks for another spelling, the names by their widest key.
type dirList struct {
	dir   string
	names map[string]struct{}
	keys  map[string][]string
}

// OpenSpaceDir opens the space folder root, which must be there. strict and owner are as for OpenConfinedDir.
func OpenSpaceDir(root string, strict bool, owner *contract.FileOwner) (*SpaceDir, error) {
	l, err := openRoot(root, strict)
	if err != nil {
		return nil, err
	}
	st, err := l.lstat("")
	if err != nil {
		l.Close()
		return nil, err
	}
	l.owner = owner
	return &SpaceDir{l: l, dev: st.Dev}, nil
}

func (d *SpaceDir) Close() error { return d.l.Close() }

// Root is the folder's path with its symlinks resolved.
func (d *SpaceDir) Root() string { return d.l.root }

// Identity names the folder's tree, as DataTree.Identity does.
func (d *SpaceDir) Identity() (string, error) { return d.l.dataTree() }

// Empty reports a folder that holds nothing, such as the place of a disk that is not mounted.
func (d *SpaceDir) Empty() bool {
	fd, err := unix.Openat(d.l.fd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	f := os.NewFile(uintptr(fd), "dir")
	defer f.Close()
	_, err = f.Readdirnames(1)
	return errors.Is(err, io.EOF)
}

// spaceFile is what the data layer compares of the entry at rel. A folder, a symlink or a device is no file: conflict.
func spaceFile(d dataFile, rel string) (contract.DataStat, error) {
	switch d.kind {
	case kindNone:
		return contract.DataStat{}, nil
	case kindFile:
		return d.stat, nil
	}
	return contract.DataStat{}, contract.NewError(contract.CodeConflict, "something that is not a file is in the way").
		WithDetails(map[string]any{"path": rel})
}

// spaceDirError gives a parent that is a symlink or a file its code.
func spaceDirError(err error, rel string) error {
	var notDir *notDirError
	if IsUnsafePath(err) || errors.As(err, &notDir) || errors.Is(err, unix.ENOTDIR) {
		return contract.NewError(contract.CodeParentNotDir, "a folder on the way is a file or a symlink").
			WithDetails(map[string]any{"path": rel})
	}
	return err
}

// Stat describes the file at rel; the zero value: nothing is there. conflict when it is not a file.
func (d *SpaceDir) Stat(rel string) (contract.DataStat, error) {
	pfd, _, st, err := d.look(rel, false, nil)
	if err == nil {
		unix.Close(pfd)
	} else if isNotExist(err) {
		return contract.DataStat{}, nil // nor is its folder there
	}
	return st, err
}

// Exists reports whether anything is at rel.
func (d *SpaceDir) Exists(rel string) bool {
	st, err := d.l.lstat(rel)
	return err != nil || st.Kind != kindNone
}

// Open opens the file at rel for reading.
func (d *SpaceDir) Open(rel string) (*os.File, contract.DataStat, error) {
	f, _, err := d.l.openFile(rel)
	if err != nil {
		return nil, contract.DataStat{}, spaceDirError(err, rel)
	}
	at, err := dataFileAt(int(f.Fd()), "", d.dev)
	if err != nil {
		f.Close()
		return nil, contract.DataStat{}, err
	}
	return f, at.stat, nil
}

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

// Writable reports whether this user may add, replace and remove entries of the folder dir, or of the first one above it that
// is there.
func (d *SpaceDir) Writable(dir string) (bool, error) {
	fd, err := d.l.openDir(dir, false)
	for ; isNotExist(err) && dir != ""; fd, err = d.l.openDir(dir, false) {
		dir = parentOf(dir)
	}
	if err != nil {
		return false, spaceDirError(err, dir)
	}
	defer unix.Close(fd)
	at, err := dataFileAt(fd, "", d.dev)
	return err == nil && !at.stat.Locked && unix.Faccessat(fd, ".", unix.W_OK|unix.X_OK, 0) == nil, err
}

// Missing is the highest folder on the way to rel that is not there, "" when rel's folder is. not_supported when one is on
// another disk than the space.
func (d *SpaceDir) Missing(rel string) (string, error) {
	parent := parentOf(rel)
	if d.there != nil && parent == *d.there {
		return "", nil
	}
	for i := 0; i <= len(parent) && parent != ""; i++ {
		if i < len(parent) && parent[i] != '/' {
			continue
		}
		st, err := d.l.lstat(parent[:i])
		if err != nil {
			return "", spaceDirError(err, rel)
		}
		switch st.Kind {
		case kindNone:
			return parent[:i], nil
		case kindDir:
			if st.Dev != d.dev {
				return "", contract.NewError(contract.CodeNotSupported, "a folder of the workspace is on another disk").
					WithDetails(map[string]any{"path": parent[:i]})
			}
		default:
			return "", spaceDirError(&notDirError{path: rel, blocking: parent[:i]}, rel)
		}
	}
	d.there = &parent
	return "", nil
}

// Spelling is rel in the disk's own spelling. It is another string when a disk that folds names holds one of its parts under
// another spelling (state.md §5.3); the NFC and NFD forms of a name count as one.
func (d *SpaceDir) Spelling(rel string) (string, error) {
	done := ""
	for i, seg := range splitRel(rel) {
		if i >= len(d.lists) || d.lists[i].dir != done {
			names, err := d.list(done)
			if err != nil {
				return "", spaceDirError(err, rel)
			}
			d.lists = append(d.lists[:i], dirList{dir: done, names: names})
		}
		done = joinPath(done, d.lists[i].spelling(seg))
	}
	return done, nil
}

// spelling is the name that the disk opens for seg, seg itself when there is none.
func (l *dirList) spelling(seg string) string {
	if _, ok := l.names[seg]; ok {
		return seg
	}
	if l.keys == nil {
		l.keys = make(map[string][]string, len(l.names))
		for n := range l.names {
			key := contract.WideKey(nfc(n))
			l.keys[key] = append(l.keys[key], n)
		}
	}
	held := seg
	for _, n := range l.keys[contract.WideKey(nfc(seg))] {
		if nfc(n) == nfc(seg) {
			return seg
		}
		held = n
	}
	return held
}

func (d *SpaceDir) list(dir string) (map[string]struct{}, error) {
	fd, err := d.l.openDir(dir, false)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	names, err := readDirNames(fd)
	out := make(map[string]struct{}, len(names))
	for _, n := range names {
		out[n] = struct{}{}
	}
	return out, err
}

// MoveIn renames from, a file or a folder of the caller's own, to rel; folders on the way that are missing are made. check
// sees the file at rel right before (the zero value: none), and an error from it leaves all as it was. A file that came
// there since is not replaced: os.ErrExist. A folder replaces nothing.
func (d *SpaceDir) MoveIn(from, rel string, check func(cur contract.DataStat) error) error {
	pfd, name, cur, err := d.look(rel, true, check)
	if err != nil {
		return err
	}
	defer unix.Close(pfd)
	if cur == (contract.DataStat{}) {
		err = renameFresh(unix.AT_FDCWD, from, pfd, name)
	} else {
		err = unix.Renameat(unix.AT_FDCWD, from, pfd, name)
	}
	if err != nil {
		return &os.PathError{Op: "rename", Path: rel, Err: err}
	}
	d.l.changed("rename", rel)
	return nil
}

// MoveOut renames the file at rel to to, a path of the caller's own, over what is there. check is as for MoveIn.
func (d *SpaceDir) MoveOut(rel, to string, check func(cur contract.DataStat) error) error {
	pfd, name, _, err := d.look(rel, false, check)
	if err != nil {
		return err
	}
	defer unix.Close(pfd)
	if err := unix.Renameat(pfd, name, unix.AT_FDCWD, to); err != nil {
		return &os.PathError{Op: "rename", Path: rel, Err: err}
	}
	d.l.changed("remove", rel)
	return nil
}

// Remove removes the file at rel. check is as for MoveIn.
func (d *SpaceDir) Remove(rel string, check func(cur contract.DataStat) error) error {
	pfd, name, _, err := d.look(rel, false, check)
	if err != nil {
		return err
	}
	defer unix.Close(pfd)
	if err := unix.Unlinkat(pfd, name, 0); err != nil {
		return &os.PathError{Op: "remove", Path: rel, Err: err}
	}
	d.l.changed("remove", rel)
	return nil
}

// look opens rel's folder and shows check the file there.
func (d *SpaceDir) look(rel string, create bool, check func(contract.DataStat) error) (pfd int, name string, cur contract.DataStat, err error) {
	if err := validRel(rel); err != nil || rel == "" {
		return -1, "", cur, &unsafePathError{path: rel}
	}
	if pfd, err = d.l.openDir(parentOf(rel), create); err != nil {
		return -1, "", cur, spaceDirError(err, rel)
	}
	name = baseOf(rel)
	at, err := dataFileAt(pfd, name, d.dev)
	if err == nil {
		cur, err = spaceFile(at, rel)
	}
	if err == nil && check != nil {
		err = check(cur)
	}
	if err != nil {
		unix.Close(pfd)
	}
	return pfd, name, cur, err
}

// LinkOut gives the file at rel a second name to, a path of the caller's own where nothing is.
func (d *SpaceDir) LinkOut(rel, to string) error {
	pfd, name, _, err := d.look(rel, false, nil)
	if err != nil {
		return err
	}
	defer unix.Close(pfd)
	if err := unix.Linkat(pfd, name, unix.AT_FDCWD, to, 0); err != nil {
		return &os.PathError{Op: "link", Path: rel, Err: err}
	}
	return nil
}

// Rename moves what is at rel to to in the same folder, where nothing may be.
func (d *SpaceDir) Rename(rel, to string) error {
	pfd, name, _, err := d.look(rel, false, nil)
	if err != nil {
		return err
	}
	defer unix.Close(pfd)
	if err := renameFresh(pfd, name, pfd, baseOf(to)); err != nil {
		return &os.PathError{Op: "rename", Path: rel, Err: err}
	}
	d.l.changed("rename", to)
	return nil
}

// RemoveDir removes the folder rel when it is empty, and reports whether it did.
func (d *SpaceDir) RemoveDir(rel string) bool {
	if d.l.remove(rel, true) != nil {
		return false
	}
	d.there, d.lists = nil, nil
	return true
}

// SyncDirs flushes the entries of every folder this handle changed since the last call (state.md §5.4, D-323).
func (d *SpaceDir) SyncDirs() error { return d.l.syncDirs() }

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

// ConflictPath names the conflict copy of p in its folder (state.md §8).
func ConflictPath(p, device string, at time.Time, taken func(string) bool) string {
	return conflictPath(p, device, at, taken)
}

// IsConflictPath reports whether p has a name that ConflictPath gives a copy of orig, whose name it can have cut short.
func IsConflictPath(p, orig string) bool {
	stem, _ := splitExt(baseOf(orig))
	front, _, ok := strings.Cut(baseOf(p), " (conflict from ")
	return ok && parentOf(p) == parentOf(orig) && strings.HasPrefix(stem, front)
}
