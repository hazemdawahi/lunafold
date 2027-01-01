package sync

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The local file layer (state.md §5.4). This file is every system's part: the walk from the root's
// handle, the checks before a replacement and the folders to flush. The calls on a handle are in
// localfs_unix.go, with localfs_darwin.go and localfs_linux.go, and in localfs_windows.go. They
// report what the engine tells apart as syscall's names for it (ENOENT, EEXIST, ENOTDIR, ELOOP,
// ENOTEMPTY, EACCES, ENOSPC, …), which exist on every system.

// fileKind is what a local path is.
type fileKind uint8

const (
	kindNone fileKind = iota
	kindFile
	kindDir
	kindSymlink
	kindOther // fifo, socket, device: never synced
	// kindReparse stands for files that are elsewhere (Windows: a junction, a mounted volume, a cloud
	// program's placeholder, a symlink to a drive or a server): never entered, read or synced (D-421,
	// D-422).
	kindReparse
)

// syncs reports whether an entry of kind k can be synced.
func (k fileKind) syncs() bool { return k == kindFile || k == kindDir || k == kindSymlink }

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
	// BirthNs is when a repository's folder or its .git was made, on a system that gives the number of a deleted folder to the next
	// one (madeAt). Only a scan asks for it; 0: nobody knows.
	BirthNs int64 `json:",omitempty"`
}

// anotherDir reports whether two looks at one place saw two folders.
func anotherDir(a, b localStat) bool {
	return a.Ino != b.Ino || a.BirthNs != 0 && b.BirthNs != 0 && a.BirthNs != b.BirthNs
}

func (s localStat) exec() bool { return s.Kind == kindFile && s.Mode&0o111 != 0 }

// sameFile reports whether two stats describe the same unchanged file (size, mtime, inode, kind).
func (s localStat) sameFile(o localStat) bool {
	return s.Kind == o.Kind && s.Size == o.Size && s.MtimeNs == o.MtimeNs && s.Ino == o.Ino
}

// unsafePathError: a parent component is a symlink, or the path would leave the space root
// (state.md §5.4); the change is skipped with warning unsafe_path. rule is set for a name that a
// Windows PC refuses (D-423).
type unsafePathError struct{ path, rule string }

func (e *unsafePathError) Error() string { return "unsafe path " + e.path }

// notDirError: an ancestor of the path is a file locally.
type notDirError struct{ path, blocking string }

func (e *notDirError) Error() string { return e.blocking + " is not a directory (for " + e.path + ")" }

// errInUse: another program on a Windows PC holds the entry, so it cannot be read, replaced, moved or
// removed for now (D-424, D-432). Only localfs_windows.go returns it: a busy file on macOS or Linux is
// another matter.
var errInUse = errors.New("another program is using this file")

// localFS is a space root opened as a directory handle. Every operation resolves its path from that
// handle one component at a time without following symlinks (macOS: openat with
// O_NOFOLLOW|O_DIRECTORY per component; Linux: openat2 RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS) and
// changes files only through temp files and renameat/unlinkat on those handles (state.md §5.4).
type localFS struct {
	root string // the resolved root path
	fd   dirHandle
	// configured is the root as configured; strict roots follow trusted symlinks only.
	configured string
	strict     bool
	// private creates files 0600 (0700 with exec) and directories 0700 (ConfinedDir).
	private bool
	// owner, when set, owns every file, symlink and directory this handle creates (a root machine
	// runner gives them to the agent user, machine.md §1.2).
	owner *contract.FileOwner
	// windows: the disk is a Windows PC's. It refuses some names (D-423), says nothing about the
	// executable bit, and a small file may stand for a symlink there (D-425). openRoot sets it, and
	// tests on other systems (Options.windows).
	windows bool
	// runs reports whether a command of the owner's other computers runs in the project of the file rel (contract.SyncDataRuns);
	// nil: nobody asks.
	runs func(rel string) bool
	// still reports whether the entry rel is in a project that stands still for a command (state.md §8.4), or, with moves, a folder above
	// one: then every writer here answers errInUse. nil: nobody asks.
	still func(rel string, moves bool) bool
	// swaps: a new version and the one that it replaces change places in one step, and what came out is looked at again
	// (aside.go). Only the folder of a space, where a scan settles what is left.
	swaps bool
	// dirty are the directories whose entries this handle changed since the last syncDirs, and made
	// the inodes of those it made.
	dmu   gosync.Mutex
	dirty map[string]struct{}
	made  map[uint64]localStat
	// plain are the disks, by their device number, where a new version goes over the old one without a swap (noSwaps), taken what
	// came out of its place and is looked at once more (dropTaken), and left the paths whose folder a scan has to look at again
	// (leftAside). dmu guards them.
	plain map[uint64]bool
	taken []takenOut
	left  map[string]bool
	// whenMade is madeAt. A test says it on a disk that gives no number a second time.
	whenMade func(dir dirHandle, name string) int64
}

// perm is mode, limited to the owner for a private root.
func (l *localFS) perm(mode uint32) uint32 {
	if l.private {
		return mode & 0o700
	}
	return mode
}

func (l *localFS) Close() error { return closeDir(l.fd) }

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

// refuses is windowsName for a Windows PC's disk; every other disk refuses nothing ahead of a call.
func (l *localFS) refuses(rel string) (at, rule string) {
	if !l.windows {
		return "", ""
	}
	return windowsName(rel)
}

// valid is validRel and no name the disk refuses: a call with "a:b" would reach a stream of the file
// a on Windows (D-423).
func (l *localFS) valid(rel string) error {
	if err := validRel(rel); err != nil {
		return err
	}
	if _, rule := l.refuses(rel); rule != "" {
		return &unsafePathError{path: rel, rule: rule}
	}
	return nil
}

// openDir opens directory rel ("" = root) and returns its handle; create makes missing directories.
func (l *localFS) openDir(rel string, create bool) (dirHandle, error) {
	if err := l.valid(rel); err != nil {
		return noDir, err
	}
	l.trace(rel)
	if !create {
		if fd, err, ok := openBeneath(l.fd, rel); ok {
			if err == nil {
				return fd, nil
			}
			if !errors.Is(err, syscall.ELOOP) && !errors.Is(err, syscall.EXDEV) && !errors.Is(err, syscall.ENOTDIR) {
				return noDir, &os.PathError{Op: "open", Path: rel, Err: err}
			}
			// Fall through to the per-component walk for a precise error.
		}
	}
	fd, err := dupDir(l.fd)
	if err != nil {
		return noDir, err
	}
	done := ""
	for _, seg := range splitRel(rel) {
		next := joinPath(done, seg)
		nfd, err := openDirAt(fd, seg)
		created := false
		if errors.Is(err, syscall.ENOENT) && create {
			merr := mkdirAt(fd, seg, l.perm(0o777))
			if merr != nil && !errors.Is(merr, syscall.EEXIST) {
				closeDir(fd)
				return noDir, &os.PathError{Op: "mkdir", Path: next, Err: merr}
			}
			created = merr == nil
			if created {
				l.changed("mkdir", next)
			}
			nfd, err = openDirAt(fd, seg)
		}
		if err == nil && created {
			if cerr := l.chownNew(nfd, next); cerr != nil {
				closeDir(nfd)
				closeDir(fd)
				return noDir, cerr
			}
			l.noteMade(nfd)
		}
		if err != nil {
			st, serr := statAt(fd, seg)
			closeDir(fd)
			if serr == nil {
				switch st.Kind {
				case kindSymlink, kindReparse:
					return noDir, &unsafePathError{path: rel}
				case kindDir, kindNone:
				default:
					return noDir, &notDirError{path: rel, blocking: next}
				}
			}
			return noDir, &os.PathError{Op: "open", Path: next, Err: err}
		}
		closeDir(fd)
		fd, done = nfd, next
	}
	return fd, nil
}

// statEntry is statAt for the scan, lstat and diskName (a variable so tests can change what it says).
var statEntry = statAt

// openEntry is openFileAt for openFile, removeEntry is removeAt for remove, replaceEntry is renameAt for
// replace, and moveEntry is renameFresh for replace and rename: variables so tests can have them
// fail, as they do on a Windows PC while another program keeps an entry to itself (D-424).
var openEntry, removeEntry, replaceEntry, moveEntry = openFileAt, removeAt, renameAt, renameFresh

// swapEntry has two entries of a directory change their names in one step (a variable like those above).
var swapEntry = swapAt

// lstat stats rel without following a final symlink; a missing path is Kind kindNone.
func (l *localFS) lstat(rel string) (localStat, error) {
	if rel == "" {
		return statHandle(l.fd)
	}
	if err := l.valid(rel); err != nil {
		return localStat{}, err
	}
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		if isNotExist(err) {
			return localStat{}, nil
		}
		return localStat{}, err
	}
	defer closeDir(pfd)
	return l.statIn(pfd, rel)
}

// statIn is statEntry for the entry rel, whose folder is open as pfd.
func (l *localFS) statIn(pfd dirHandle, rel string) (localStat, error) {
	l.trace(rel)
	return statEntry(pfd, baseOf(rel))
}

// madeAt is when the entry rel was made; 0: nobody knows, or nobody has to ask.
func (l *localFS) madeAt(rel string) int64 {
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		return 0
	}
	defer closeDir(pfd)
	if l.whenMade != nil {
		return l.whenMade(pfd, baseOf(rel))
	}
	return madeAt(pfd, baseOf(rel))
}

// openTrace, when set, sees the path below the root of each entry that is about to be opened, or asked what it is: on Windows that
// can open it too (statByName).
var openTrace atomic.Pointer[func(root, rel string)]

// TraceOpens has fn see them; only tests do that. nil: nobody does.
func TraceOpens(fn func(root, rel string)) {
	if fn == nil {
		openTrace.Store(nil)
		return
	}
	openTrace.Store(&fn)
}

func (l *localFS) trace(rel string) {
	if fn := openTrace.Load(); fn != nil {
		(*fn)(l.root, rel)
	}
}

// changeTime is when the entry rel itself last changed, also by a move (Unix ns); 0 when it is not there.
func (l *localFS) changeTime(rel string) int64 {
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		return 0
	}
	defer closeDir(pfd)
	return changedAt(pfd, baseOf(rel))
}

func isNotExist(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, os.ErrNotExist)
}

// openFile opens a regular file for reading without following symlinks. While a command of the owner's other computers runs in
// its project on a Windows PC, one over singleChunkMaxBytes counts as held by a program: the command could not save over it
// (data.md §5.2). Never one of git's.
func (l *localFS) openFile(rel string) (*os.File, localStat, error) {
	if err := l.valid(rel); err != nil || rel == "" {
		return nil, localStat{}, &unsafePathError{path: rel}
	}
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		return nil, localStat{}, err
	}
	defer closeDir(pfd)
	if l.runs != nil && !inGit(rel) {
		if st, err := l.statIn(pfd, rel); err == nil && st.Size > contract.SingleChunkMaxBytes && l.runs(rel) {
			return nil, localStat{}, &os.PathError{Op: "open", Path: rel, Err: errInUse}
		}
	}
	l.trace(rel)
	return openEntry(pfd, baseOf(rel), rel)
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

// unread reports whether err, from a read, says that the file is there and could not be read: on a Windows
// PC another program may keep it, or a part of it, to itself for a while (D-424). What it holds is then not
// known, which is something else than nothing.
func (l *localFS) unread(err error) bool {
	var refused *os.PathError
	return l.windows && errors.As(err, &refused) && !isNotExist(err) && !errors.Is(err, syscall.EISDIR) && !IsUnsafePath(err)
}

// errLocalTarget: a symlink on Windows names a place by drive or server (`C:\x`, `\\srv\x`), which
// means nothing on another system (D-425).
var errLocalTarget = errors.New("the symlink's target works on this computer only")

// readlink returns a symlink's raw target.
func (l *localFS) readlink(rel string) (string, error) {
	if err := l.valid(rel); err != nil || rel == "" {
		return "", &unsafePathError{path: rel}
	}
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		return "", err
	}
	defer closeDir(pfd)
	return readlinkAt(pfd, baseOf(rel))
}

// errLocalChanged: the target changed between the check and the replacement (state.md §8.1).
var errLocalChanged = errors.New("local path changed during the apply")

// free is errInUse for an entry that nobody may write now (still). Whoever asks for such a write should have known: this is only the net.
func (l *localFS) free(rel string, moves bool) error {
	if l.still != nil && l.still(rel, moves) {
		return &os.PathError{Op: "write", Path: rel, Err: errInUse}
	}
	return nil
}

// replace renames tmp, a new entry of rel's directory pfd, over rel once check has seen what stands
// there; when it cannot, cleanup removes tmp.
func (l *localFS) replace(pfd dirHandle, tmp, rel string, check func(localStat) error, cleanup func()) (localStat, error) {
	name := baseOf(rel)
	if err := l.free(rel, false); err != nil {
		cleanup()
		return localStat{}, err
	}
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
	if check != nil && l.swapsAt(rel, cur.Dev) {
		return l.swapIn(pfd, tmp, rel, cur)
	}
	if l.windows && check != nil && cur.Kind == kindNone {
		// Nothing stood there, and what came since is left alone: of two names that the disk folds into
		// one, written at the same time, the second must not take the first one's place (D-423).
		if err = moveEntry(pfd, tmp, pfd, name); errors.Is(err, syscall.EEXIST) {
			err = errLocalChanged
		}
	} else {
		err = replaceEntry(pfd, tmp, name)
	}
	if err != nil {
		cleanup()
		return localStat{}, &os.PathError{Op: "rename", Path: rel, Err: err}
	}
	l.changed("rename", rel)
	st, err := statAt(pfd, name)
	if err == nil && st.Kind == kindNone {
		// Its folder went to the trash or away with it: nothing is in place, and the caller tries again.
		err = &os.PathError{Op: "stat", Path: rel, Err: syscall.ENOENT}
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
func (l *localFS) noteMade(fd dirHandle) {
	st, err := statHandle(fd)
	if err != nil {
		return
	}
	l.dmu.Lock()
	defer l.dmu.Unlock()
	if l.made == nil {
		l.made = map[uint64]localStat{}
	}
	st.BirthNs = madeAt(fd, "")
	l.made[st.Ino] = st
}

// madeDir reports whether this handle made the directory st.
func (l *localFS) madeDir(st localStat) bool {
	l.dmu.Lock()
	defer l.dmu.Unlock()
	was, ok := l.made[st.Ino]
	return ok && !anotherDir(was, st)
}

// mkdir creates directory rel and its missing parents.
func (l *localFS) mkdir(rel string) (localStat, error) {
	if err := l.free(rel, false); err != nil {
		return localStat{}, err
	}
	fd, err := l.openDir(rel, true)
	if err != nil {
		return localStat{}, err
	}
	defer closeDir(fd)
	return statHandle(fd)
}

// remove deletes a file, symlink or empty directory; a missing path is not an error.
func (l *localFS) remove(rel string, dir bool) error {
	if err := l.valid(rel); err != nil || rel == "" {
		return &unsafePathError{path: rel}
	}
	if err := l.free(rel, true); err != nil {
		return err
	}
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		if isNotExist(err) {
			return nil
		}
		return err
	}
	defer closeDir(pfd)
	if err := removeEntry(pfd, baseOf(rel), dir); err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return nil
		}
		return &os.PathError{Op: "remove", Path: rel, Err: err}
	}
	l.changed("remove", rel)
	return nil
}

// gitLock takes git's own lock on rel, a file in pfd, when that is a file git changes only under
// <file>.lock (gitLocked): no commit of git's then lands between a check here and the write after it.
func gitLock(pfd dirHandle, rel string) (unlock func(), err error) {
	if !gitLocked(rel) {
		return func() {}, nil
	}
	if unlock, err = takeGitLock(pfd, baseOf(rel)+".lock"); err != nil {
		return nil, &os.PathError{Op: "lock", Path: rel, Err: err}
	}
	return unlock, nil
}

// lockHeld names the lock file when err says that git had it (gitLock), else "".
func lockHeld(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) && pe.Op == "lock" && errors.Is(pe.Err, syscall.EEXIST) {
		return pe.Path + ".lock"
	}
	return ""
}

// removeSame removes the file or symlink rel unless it changed since it was old (errLocalChanged).
func (l *localFS) removeSame(rel string, old localStat) error { return l.removeOld(rel, old, false) }

// removeOld is removeSame. many: it goes with others, and whoever asks leftAside for each of them afterwards hears what was saved in
// that moment.
func (l *localFS) removeOld(rel string, old localStat, many bool) error {
	if err := l.free(rel, true); err != nil {
		return err
	}
	pfd, err := l.openDir(parentOf(rel), false)
	if err != nil {
		return err
	}
	defer closeDir(pfd)
	unlock, err := gitLock(pfd, rel)
	if err != nil {
		return err
	}
	defer unlock()
	cur, err := statAt(pfd, baseOf(rel))
	if err != nil || !unchanged(cur, old) {
		return errLocalChanged
	}
	if l.swapsAt(rel, cur.Dev) {
		return l.takeOut(pfd, rel, cur, many)
	}
	return l.remove(rel, false)
}

// renameOld is rename for a file that is as it was (old), else errLocalChanged, under git's lock for it. It gives what is at to then.
func (l *localFS) renameOld(from, to string, old localStat) (localStat, error) {
	pfd, err := l.openDir(parentOf(from), false)
	if err != nil {
		return localStat{}, err
	}
	defer closeDir(pfd)
	unlock, err := gitLock(pfd, from)
	if err != nil {
		return localStat{}, err
	}
	defer unlock()
	if cur, err := statAt(pfd, baseOf(from)); err != nil || !unchanged(cur, old) {
		return localStat{}, errLocalChanged
	}
	if err := l.rename(from, to); err != nil {
		return localStat{}, err
	}
	return l.lstat(to)
}

// rename moves from to to without replacing an existing target.
func (l *localFS) rename(from, to string) error {
	for _, rel := range []string{from, to} {
		if err := l.valid(rel); err != nil || rel == "" {
			return &unsafePathError{path: rel}
		}
		if err := l.free(rel, rel == from); err != nil {
			return err
		}
	}
	ffd, err := l.openDir(parentOf(from), false)
	if err != nil {
		return err
	}
	defer closeDir(ffd)
	tfd, err := l.openDir(parentOf(to), true)
	if err != nil {
		return err
	}
	defer closeDir(tfd)
	if err := moveEntry(ffd, baseOf(from), tfd, baseOf(to)); err != nil {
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
	defer closeDir(fd)
	if err := flushDir(fd); err != nil {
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

// readDirNames lists the entry names of a directory (openList).
func readDirNames(d dirHandle) ([]string, error) {
	f, err := openList(d)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err == nil && len(names) == 0 {
		err = reallyEmpty(d)
	}
	return names, err
}

// list is readDirNames for a scan. On a Windows PC it also says what each plain file and folder is, by the list alone: to ask
// each entry itself takes far longer. What is not plain (a link, a place for files elsewhere) has to be asked.
func (l *localFS) list(d dirHandle) (names []string, kinds map[string]fileKind, err error) {
	if !l.windows {
		names, err = readDirNames(d)
		return names, nil, err
	}
	f, err := openList(d)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err == nil && len(entries) == 0 {
		err = reallyEmpty(d)
	}
	kinds = make(map[string]fileKind, len(entries))
	for _, en := range entries {
		names = append(names, en.Name())
		switch en.Type() {
		case 0:
			kinds[en.Name()] = kindFile
		case os.ModeDir:
			kinds[en.Name()] = kindDir
		}
	}
	return names, kinds, err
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
