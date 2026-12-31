package sync

import (
	"cmp"
	"errors"
	"io"
	"os"
	"syscall"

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
	f, err := openList(d.l.fd)
	if err != nil {
		return false
	}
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

// spaceDirError gives a parent that is a symlink or a file its code, and an entry that a program holds on a Windows PC.
func spaceDirError(err error, rel string) error {
	var notDir *notDirError
	if IsUnsafePath(err) || errors.As(err, &notDir) || errors.Is(err, syscall.ENOTDIR) {
		return contract.NewError(contract.CodeParentNotDir, "a folder on the way is a file or a symlink").
			WithDetails(map[string]any{"path": rel})
	}
	if errors.Is(err, errInUse) {
		return contract.NewError(contract.CodeLocked, "a program uses the file").WithDetails(map[string]any{"path": rel})
	}
	return err
}

// Refuses reports a path at which this disk can never have a file: a name that Windows does not take (D-423).
func (d *SpaceDir) Refuses(rel string) bool {
	_, rule := d.l.refuses(rel)
	return rule != ""
}

// Stat describes the file at rel; the zero value: nothing is there. conflict when it is not a file.
func (d *SpaceDir) Stat(rel string) (contract.DataStat, error) {
	pfd, _, st, err := d.look(rel, false, nil)
	if err == nil {
		closeDir(pfd)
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
	at, err := dataFileAt(dirHandle(f.Fd()), "", d.dev)
	if err != nil {
		f.Close()
		return nil, contract.DataStat{}, err
	}
	return f, at.stat, nil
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
	defer closeDir(fd)
	at, err := dataFileAt(fd, "", d.dev)
	return err == nil && !at.stat.Locked && mayChange(fd), err
}

// Missing is the highest folder on the way to rel that is not there, "" when rel's folder is. not_supported when one is on
// another disk than the space, parent_not_dir when a file or a link has its name: details.blockingPath is the link.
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
		case kindSymlink, kindReparse:
			return "", contract.NewError(contract.CodeParentNotDir, "a folder on the way is a link").
				WithDetails(map[string]any{"path": rel, "blockingPath": parent[:i]})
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
	defer closeDir(fd)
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
	return d.change("rename", rel, "rename", rel, true, check, func(pfd dirHandle, name string, cur contract.DataStat) error {
		return moveIn(from, pfd, name, cur == contract.DataStat{})
	})
}

// MoveOut renames the file at rel to to, a path of the caller's own, over what is there. check is as for MoveIn.
func (d *SpaceDir) MoveOut(rel, to string, check func(cur contract.DataStat) error) error {
	return d.change("rename", rel, "remove", rel, false, check, func(pfd dirHandle, name string, _ contract.DataStat) error {
		return moveOut(pfd, name, to)
	})
}

// Remove removes the file at rel. check is as for MoveIn.
func (d *SpaceDir) Remove(rel string, check func(cur contract.DataStat) error) error {
	return d.change("remove", rel, "remove", rel, false, check, func(pfd dirHandle, name string, _ contract.DataStat) error {
		return removeAt(pfd, name, false)
	})
}

// LinkOut gives the file at rel a second name to, a path of the caller's own where nothing is.
func (d *SpaceDir) LinkOut(rel, to string) error {
	return d.change("link", rel, "", "", false, nil, func(pfd dirHandle, name string, _ contract.DataStat) error {
		return linkOut(pfd, name, to)
	})
}

// Rename moves what is at rel to to in the same folder, where nothing may be.
func (d *SpaceDir) Rename(rel, to string) error {
	return d.change("rename", rel, "rename", to, false, nil, func(pfd dirHandle, name string, _ contract.DataStat) error {
		return renameFresh(pfd, name, pfd, baseOf(to))
	})
}

// change shows check the file at rel, and lets do change its folder right after. Then changed is noted with what was done; "":
// nothing in the space is another. On a Windows PC all of it is done again for a moment while a program holds the file
// (whileHeld).
func (d *SpaceDir) change(op, rel, done, changed string, create bool, check func(contract.DataStat) error,
	do func(pfd dirHandle, name string, cur contract.DataStat) error) error {
	err := whileHeld(func() error {
		pfd, name, cur, err := d.look(rel, create, check)
		if err != nil {
			return err
		}
		defer closeDir(pfd)
		if err := do(pfd, name, cur); err != nil {
			return &os.PathError{Op: op, Path: rel, Err: err}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errInUse) {
			err = spaceDirError(err, rel)
		}
		return err
	}
	if done != "" {
		d.l.changed(done, changed)
	}
	return nil
}

// look opens rel's folder and shows check the file there.
func (d *SpaceDir) look(rel string, create bool, check func(contract.DataStat) error) (pfd dirHandle, name string, cur contract.DataStat, err error) {
	if err := d.l.valid(rel); err != nil || rel == "" {
		return noDir, "", cur, &unsafePathError{path: rel}
	}
	if pfd, err = d.l.openDir(parentOf(rel), create); err != nil {
		if err = spaceDirError(err, rel); contract.IsCode(err, contract.CodeParentNotDir) {
			_, exact := d.Missing(rel) // it names a link
			err = cmp.Or(exact, err)
		}
		return noDir, "", cur, err
	}
	name = baseOf(rel)
	d.l.trace(rel)
	at, err := dataFileAt(pfd, name, d.dev)
	if err == nil {
		cur, err = spaceFile(at, rel)
	}
	if err == nil && check != nil {
		err = check(cur)
	}
	if err != nil {
		closeDir(pfd)
	}
	return pfd, name, cur, err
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
