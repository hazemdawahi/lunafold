//go:build darwin || linux

package sync

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ConfinedDir gives another component (agent state) the engine's safe local writes below one
// directory (state.md §5.4, SEC-9): every component is opened without following symlinks, files
// and symlinks are replaced through a temp entry and a rename, and what it creates is private
// (files 0600, 0700 with exec; directories 0700). A symlinked component or a path that would leave
// the directory is an error IsUnsafePath reports.
type ConfinedDir struct{ l *localFS }

// OpenConfinedDir opens dir, creating it when missing. strict (the machine runner) reaches dir
// only through trusted symlinks, as for space roots. owner (nil: the process's) owns every file,
// symlink and directory created there, dir and its missing parents included.
func OpenConfinedDir(dir string, strict bool, owner *contract.FileOwner) (*ConfinedDir, error) {
	l, err := openRoot(dir, strict)
	if err != nil && isNotExist(err) {
		if merr := makeConfinedDir(dir, strict, owner); merr != nil {
			return nil, merr
		}
		l, err = openRoot(dir, strict)
	}
	if err != nil {
		return nil, err
	}
	l.private, l.owner = true, owner
	return &ConfinedDir{l: l}, nil
}

// makeConfinedDir creates dir and its missing parents (0700). With an owner the directories above
// dir may be the agent's, so they are created below the nearest existing ancestor through its
// handle, one component at a time, never by path.
func makeConfinedDir(dir string, strict bool, owner *contract.FileOwner) error {
	if owner == nil {
		return os.MkdirAll(dir, 0o700)
	}
	var missing []string
	for p := filepath.Clean(dir); ; {
		up := filepath.Dir(p)
		if up == p {
			return &os.PathError{Op: "mkdir", Path: dir, Err: unix.ENOENT}
		}
		missing = append([]string{filepath.Base(p)}, missing...)
		a, err := openRoot(up, strict)
		if err != nil {
			if !isNotExist(err) {
				return err
			}
			p = up
			continue
		}
		a.private, a.owner = true, owner
		fd, err := a.openDir(strings.Join(missing, "/"), true)
		if err == nil {
			unix.Close(fd)
		}
		a.Close()
		return err
	}
}

// IsUnsafePath reports whether err is a symlinked component or a path leaving the directory.
func IsUnsafePath(err error) bool {
	var u *unsafePathError
	return errors.As(err, &u)
}

// Close releases the directory handle.
func (d *ConfinedDir) Close() error { return d.l.Close() }

// Identity names the directory itself: another one in its place, or one made again, has another identity (state.md §9).
func (d *ConfinedDir) Identity() (string, error) {
	id, err := d.l.identity()
	return fmt.Sprintf("%s:%d:%d", id.Fsid, id.Ino, id.Birth), err
}

// Changed returns, once, the directories whose entries were changed through this handle (a file or
// symlink written, an entry removed, a directory made), relative to its directory ("" is the
// directory itself). Their entries are not on disk until SyncDir flushed them: a caller that keeps
// a record of what it wrote flushes them before it saves that record (state.md §5.4, D-323).
func (d *ConfinedDir) Changed() []string {
	d.l.dmu.Lock()
	defer d.l.dmu.Unlock()
	dirs := slices.Sorted(maps.Keys(d.l.dirty))
	d.l.dirty = nil
	return dirs
}

// SyncDir flushes the entries of directory rel to disk; no component is followed.
func (d *ConfinedDir) SyncDir(rel string) error { return d.l.syncDir(rel) }

// RemoveTemps removes the temp files that a cut write left in directory rel (state.md §5.4), where no scan does it.
func (d *ConfinedDir) RemoveTemps(rel string) error {
	fd, err := d.l.openDir(rel, false)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), rel)
	defer f.Close()
	names, err := f.Readdirnames(-1)
	for _, n := range names {
		if p := joinPath(rel, n); strings.HasPrefix(n, tmpPrefix) {
			if st, e := d.Lstat(p); e != nil || st.IsDir() { // our temps are files and links
				continue
			}
			err = errors.Join(err, d.Remove(p))
		}
	}
	return err
}

// WriteFile creates or replaces rel with data; missing parents are created.
func (d *ConfinedDir) WriteFile(rel string, data []byte, exec bool) error {
	_, err := d.l.writeFile(rel, exec, 0, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	}, nil)
	return err
}

// WriteSymlink creates or replaces rel with a symlink to target, which is never followed.
func (d *ConfinedDir) WriteSymlink(rel, target string) error {
	_, err := d.l.writeSymlink(rel, target, nil)
	return err
}

// Open opens the regular file rel for reading; a symlink is refused.
func (d *ConfinedDir) Open(rel string) (*os.File, error) {
	f, _, err := d.l.openFile(rel)
	return f, err
}

// OpenRW opens the regular file rel to read and write it in place (agent-state transcript appends,
// state.md §15.4): no component is followed and a file with other hard links is refused.
func (d *ConfinedDir) OpenRW(rel string) (*os.File, error) {
	if err := validRel(rel); err != nil || rel == "" {
		return nil, &unsafePathError{path: rel}
	}
	pfd, err := d.l.openDir(parentOf(rel), false)
	if err != nil {
		return nil, err
	}
	defer unix.Close(pfd)
	fd, err := unix.Openat(pfd, baseOf(rel), unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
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

// Readlink returns the target of the symlink rel.
func (d *ConfinedDir) Readlink(rel string) (string, error) { return d.l.readlink(rel) }

// Lstat describes rel without following it; a missing rel is fs.ErrNotExist.
func (d *ConfinedDir) Lstat(rel string) (fs.FileInfo, error) {
	st, err := d.l.lstat(rel)
	if err != nil {
		return nil, err
	}
	if st.Kind == kindNone {
		return nil, &fs.PathError{Op: "lstat", Path: rel, Err: fs.ErrNotExist}
	}
	return confinedInfo{name: baseOf(rel), st: st}, nil
}

// Remove deletes the file or symlink rel; a missing rel is no error.
func (d *ConfinedDir) Remove(rel string) error { return d.l.remove(rel, false) }

// RenameOut moves rel to the absolute path to, in a directory of the caller's own; an existing
// to is not replaced.
func (d *ConfinedDir) RenameOut(rel, to string) error {
	if err := validRel(rel); err != nil || rel == "" {
		return &unsafePathError{path: rel}
	}
	pfd, err := d.l.openDir(parentOf(rel), false)
	if err != nil {
		return err
	}
	defer unix.Close(pfd)
	tfd, err := unix.Open(filepath.Dir(to), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: filepath.Dir(to), Err: err}
	}
	defer unix.Close(tfd)
	if err := renameNoReplace(pfd, baseOf(rel), tfd, filepath.Base(to)); err != nil {
		return &os.PathError{Op: "rename", Path: rel, Err: err}
	}
	d.l.changed("remove", rel)
	return nil
}

type confinedInfo struct {
	name string
	st   localStat
}

func (i confinedInfo) Name() string       { return i.name }
func (i confinedInfo) Size() int64        { return i.st.Size }
func (i confinedInfo) ModTime() time.Time { return time.Unix(0, i.st.MtimeNs) }
func (i confinedInfo) IsDir() bool        { return i.st.Kind == kindDir }
func (i confinedInfo) Sys() any           { return nil }

func (i confinedInfo) Mode() fs.FileMode {
	m := fs.FileMode(i.st.Mode & 0o777)
	switch i.st.Kind {
	case kindDir:
		m |= fs.ModeDir
	case kindSymlink:
		m |= fs.ModeSymlink
	case kindOther:
		m |= fs.ModeIrregular
	}
	return m
}
