//go:build darwin || linux

package cowcopy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sys/unix"
)

// workers clone side by side. More of them wait for each other in the file system.
const workers = 4

// give holds the lock of the copy, which is one on its folder and ends with the process.
func (j *job) give(ctx context.Context, places []string) (all []Result, err error) {
	root, err := openDir(unix.AT_FDCWD, j.to)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: j.to, Err: err}
	}
	defer unix.Close(root)
	switch err := again(func() error { return unix.Flock(root, unix.LOCK_EX|unix.LOCK_NB) }); {
	case errors.Is(err, unix.EWOULDBLOCK):
		return skipAll(places, Busy), nil
	case errors.Is(err, unix.EBADF), errors.Is(err, unix.ENOLCK), errors.Is(err, unix.ENOTSUP): // a network disk
		return skipAll(places, CannotShare), nil
	case err != nil:
		return nil, &os.PathError{Op: "flock", Path: j.to, Err: err}
	}
	defer unix.Flock(root, unix.LOCK_UN) // a program that starts now can hold the folder open for a moment longer
	if err := sweep(filepath.Join(j.to, workName)); err != nil || len(places) == 0 {
		return nil, err
	}
	defer func() {
		if ctx.Err() == nil {
			err = errors.Join(err, sweep(filepath.Join(j.to, workName)))
		}
	}()
	for _, p := range places {
		r, err := j.folder(ctx, root, p)
		if err != nil {
			return all, err
		}
		all = append(all, r)
	}
	return all, nil
}

// folder clones one package folder, or says why not.
func (j *job) folder(caller context.Context, root int, place string) (Result, error) {
	ctx, cancel := context.WithTimeout(caller, j.o.Max)
	defer cancel()
	r := Result{Path: place}
	why, err := j.clone(ctx, root, &r)
	if why == "" && err == nil {
		return r, nil
	}
	if caller.Err() != nil {
		return r, context.Cause(caller)
	}
	if ctx.Err() != nil {
		why, err = TooSlow, nil
	} else if err != nil {
		if why = reason(err); why != "" {
			err = nil
		}
	}
	// The next folder needs the name, and the room.
	if err = errors.Join(err, sweep(filepath.Join(j.to, workName, half))); err != nil {
		err = fmt.Errorf("the packages in %s: %w", place, err)
	}
	return Result{Path: place, Skipped: why}, err
}

// half is the name of a package folder that is not whole yet.
const half = "half"

func (j *job) clone(ctx context.Context, root int, r *Result) (why string, err error) {
	above, err := openBelow(root, path.Dir(r.Path))
	if err != nil {
		if missing(err) {
			return NoPlace, nil
		}
		return "", err
	}
	defer unix.Close(above)
	name := path.Base(r.Path)
	var st unix.Stat_t
	if err := unix.Fstatat(above, name, &st, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		return IsThere, nil
	} else if !errors.Is(err, unix.ENOENT) {
		return "", err
	}
	if ignored, err := j.ignoredThere(ctx, r.Path); err != nil {
		return "", err
	} else if !ignored {
		return NoPlace, nil
	}
	ends, why, err := j.sameLock(r.Path)
	if why != "" || err != nil {
		return why, err
	}
	var disk unix.Statfs_t
	if err := again(func() error { return unix.Fstatfs(root, &disk) }); err != nil {
		return "", err
	}
	if int64(disk.Bavail)*int64(disk.Bsize) < j.o.Reserve { //nolint:unconvert // the types differ by system
		return NoRoom, nil
	}

	src, err := openDir(unix.AT_FDCWD, filepath.Join(j.from, filepath.FromSlash(r.Path)))
	if err != nil {
		return "", err
	}
	defer unix.Close(src)
	work, err := j.workFolder()
	if err != nil {
		return "", err
	}
	defer unix.Close(work)
	if err := j.ask(ctx, src, work, r.Path); err != nil {
		return "", err
	}
	tree, why, err := j.look(ctx, src, r.Path)
	if why != "" || err != nil {
		return why, err
	}
	if !tree.ended(filepath.FromSlash(r.Path), ends) {
		return ChangedMeanwhile, nil
	}
	if err := unix.Mkdirat(work, half, 0o700); err != nil {
		return "", err
	}
	dst, err := openDir(work, half)
	if err != nil {
		return "", err
	}
	defer unix.Close(dst)
	if err := tree.cloneTo(ctx, src, dst); err != nil {
		return "", err
	}
	if j.o.cloned != nil {
		j.o.cloned(r.Path)
	}
	if err := tree.still(ctx, src); err != nil {
		return "", err
	}
	if _, why, err := j.sameLock(r.Path); why != "" || err != nil {
		return why, err
	}
	r.Files = int64(len(tree.files))
	for _, f := range tree.files {
		r.Bytes += f.size
	}
	// The modes and times of the folders come last: a folder can be one that nobody may write in, and each new file changes the
	// time. To move a folder, its owner must be allowed to write in it.
	top := tree.dirs[0].is
	for i := len(tree.dirs) - 1; i >= 0; i-- {
		d := tree.dirs[i]
		mode := d.is.mode
		if i == 0 {
			mode |= 0o200
		}
		if err := errors.Join(unix.Fchmodat(dst, d.path, mode, 0), setTimes(dst, d.path, d.is.atime, d.is.mtime)); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch err := renameNew(work, half, above, name); {
	case errors.Is(err, unix.EEXIST):
		return IsThere, nil
	case errors.Is(err, unix.ENOENT):
		return NoPlace, nil
	case err != nil:
		return "", err
	}
	if top.mode&0o200 == 0 {
		return "", unix.Fchmod(dst, top.mode)
	}
	return "", nil
}

// sameLock compares the lock files of a package folder, those beside it and those above it up to the project's own folder: in
// a monorepo one lock file says what belongs into every package folder. ends are the files of which the managers of the
// nearest ones write one, nil when a manager is among them that writes none.
func (j *job) sameLock(place string) (ends []string, why string, err error) {
	base, at := path.Base(place), ""
	var near []lockFile
	for dir := path.Dir(place); ; dir = path.Dir(dir) {
		var here []lockFile
		for _, l := range lockFiles[base] {
			rel := filepath.FromSlash(path.Join(dir, l.name))
			mine, err := content(filepath.Join(j.from, rel))
			if err != nil {
				return nil, "", err
			}
			theirs, err := content(filepath.Join(j.to, rel))
			if err != nil {
				return nil, "", err
			}
			if (mine == nil) != (theirs == nil) || !bytes.Equal(mine, theirs) {
				return nil, OtherLockfile, nil
			}
			if namesFolder(mine, j.from) || namesFolder(mine, j.given) {
				return nil, LinkIntoProject, nil
			}
			if mine != nil {
				here = append(here, l)
			}
		}
		if near == nil {
			near, at = here, dir
		}
		if dir == "." {
			break
		}
	}
	if near == nil {
		return nil, OtherLockfile, nil
	}
	for _, l := range near {
		if l.ends == nil {
			return nil, "", nil
		}
		for _, end := range l.ends {
			ends = append(ends, filepath.Join(j.from, filepath.FromSlash(path.Join(at, base, end))))
		}
	}
	return ends, "", nil
}

// content is nil for a file that is not there.
func content(p string) ([]byte, error) {
	st, err := os.Stat(p)
	if missing(err) || err == nil && !st.Mode().IsRegular() {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if data == nil && err == nil {
		data = []byte{}
	}
	return data, err
}

// namesFolder says whether a text holds the full path of dir, and not only that of a neighbour whose name begins the same.
func namesFolder(text []byte, dir string) bool {
	for {
		_, after, found := bytes.Cut(text, []byte(dir))
		if !found {
			return false
		}
		if len(after) == 0 || !strings.ContainsRune("-_.0123456789", rune(after[0])) && !isLetter(after[0]) {
			return true
		}
		text = after
	}
}

func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' || c >= 0x80 }

// workFolder opens the folder to work in. Its .gitignore is there before anything else.
func (j *job) workFolder() (int, error) {
	dir := filepath.Join(j.to, workName)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return -1, err
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*\n"), 0o600); err != nil {
		return -1, err
	}
	return openDir(unix.AT_FDCWD, dir)
}

// ask clones one file of the folder, the first one that comes, to know whether this disk can do it.
func (j *job) ask(ctx context.Context, src, work int, place string) error {
	first := ""
	top := filepath.Join(j.from, filepath.FromSlash(place))
	err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err == nil && d.Type().IsRegular() {
			first, err = filepath.Rel(top, p)
			if err == nil {
				err = fs.SkipAll
			}
		}
		return err
	})
	if err != nil || first == "" {
		return err
	}
	_, err = cloneFile(src, first, work, "asked")
	if gone := sweep(filepath.Join(j.to, workName, "asked")); err == nil { // a disk that cannot do it can leave an empty file
		err = gone
	}
	return err
}

// tree is what a package folder holds, relative to it.
type tree struct {
	dirs  []seen // each before what is in it
	files []file
	links []string
}

type seen struct {
	path string
	is   state
}

// file has the size and the time that its clone has.
type file struct {
	path  string
	size  int64
	mtime unix.Timespec
}

// state is what shows that somebody changed a folder: its time of change cannot be set back.
type state struct {
	inode               uint64
	mode                uint32
	atime, mtime, ctime unix.Timespec
}

func stateOf(dir int, p string) (state, error) {
	st, err := lstat(dir, p)
	return state{st.Ino, uint32(st.Mode) & 0o777, st.Atim, st.Mtim, st.Ctim}, err //nolint:unconvert // the types differ by system
}

func lstat(dir int, p string) (st unix.Stat_t, err error) {
	err = again(func() error { return unix.Fstatat(dir, p, &st, unix.AT_SYMLINK_NOFOLLOW) })
	return st, err
}

// look lists the folder. Sockets, pipes and devices are not in the list.
func (j *job) look(ctx context.Context, src int, place string) (t tree, why string, err error) {
	top := filepath.Join(j.from, filepath.FromSlash(place))
	err = filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(top, p)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			is, err := stateOf(src, rel)
			if err != nil {
				return err
			}
			t.dirs = append(t.dirs, seen{rel, is})
		case d.Type().IsRegular():
			t.files = append(t.files, file{path: rel})
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if j.leadsAway(filepath.Join(filepath.FromSlash(place), filepath.Dir(rel)), target) {
				why = LinkIntoProject
				return fs.SkipAll
			}
			t.links = append(t.links, rel)
		}
		return nil
	})
	if err == nil && len(t.dirs) == 0 { // no folder any more
		err = errChanged
	}
	return t, why, err
}

// ended says whether the last install came to its end: what its manager writes last is there, and no package is younger, which
// is npm's own rule too. A package's own script can fetch a program for minutes, and nothing changes meanwhile.
func (t *tree) ended(place string, ends []string) bool {
	if ends == nil {
		return true
	}
	var last int64
	for _, p := range ends {
		if st, err := lstat(unix.AT_FDCWD, p); err == nil {
			last = max(last, st.Mtim.Nano())
		}
	}
	for _, d := range t.dirs[1:] {
		above, name := filepath.Split(filepath.Join(place, d.path))
		in := filepath.Base(above)
		if (in == "node_modules" || in == ".pnpm" || in[0] == '@') && name[0] != '.' && d.is.mtime.Nano() > last {
			return false
		}
	}
	return last > 0
}

var errChanged = errors.New("somebody changed it")

// still is an error when the folder is not as look saw it, or a file is not as it was cloned: it could be half written.
func (t *tree) still(ctx context.Context, src int) error {
	return each(ctx, len(t.dirs)+len(t.files), func(i int) error {
		if i < len(t.dirs) {
			is, err := stateOf(src, t.dirs[i].path)
			is.atime = t.dirs[i].is.atime // reading a folder changes it
			if err == nil && is != t.dirs[i].is {
				err = errChanged
			}
			return err
		}
		f := t.files[i-len(t.dirs)]
		is, err := lstat(src, f.path)
		if err == nil && (is.Size != f.size || is.Mtim != f.mtime) {
			err = errChanged
		}
		return err
	})
}

func (t *tree) cloneTo(ctx context.Context, src, dst int) error {
	for _, d := range t.dirs[1:] {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := unix.Mkdirat(dst, d.path, 0o700); err != nil {
			return err
		}
	}
	return each(ctx, len(t.files)+len(t.links), func(i int) (err error) {
		if i >= len(t.files) {
			return cloneLink(src, t.links[i-len(t.files)], dst)
		}
		t.files[i], err = cloneFile(src, t.files[i].path, dst, t.files[i].path)
		return err
	})
}

// each does something for every number below n, some of them side by side.
func each(ctx context.Context, n int, do func(i int) error) error {
	var next atomic.Int64
	g, ctx := errgroup.WithContext(ctx)
	for range workers {
		g.Go(func() error {
			for {
				i := int(next.Add(1) - 1)
				if err := ctx.Err(); err != nil || i >= n {
					return err
				}
				if err := do(i); err != nil {
					return err
				}
			}
		})
	}
	return g.Wait()
}

// reason is the word for an error that says something about the folder or the disk, "" for any other one.
func reason(err error) string {
	is := func(all ...error) bool {
		for _, e := range all {
			if errors.Is(err, e) {
				return true
			}
		}
		return false
	}
	switch {
	case is(unix.ENOSPC, unix.EDQUOT):
		return NoRoom
	case missing(err), errors.Is(err, errChanged):
		return ChangedMeanwhile
	case is(unix.ENOTSUP, unix.EOPNOTSUPP, unix.ENOTTY, unix.ENOSYS, unix.EXDEV, unix.EINVAL, unix.EACCES, unix.EPERM, unix.ENAMETOOLONG):
		return CannotShare
	}
	return ""
}

// missing: nothing is there, or something of another kind.
func missing(err error) bool {
	return errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP)
}

func again(call func() error) error {
	for {
		if err := call(); !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// openDir opens a folder and never what a link leads to.
func openDir(at int, p string) (fd int, err error) {
	err = again(func() error {
		fd, err = unix.Openat(at, p, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		return err
	})
	return fd, err
}

// openBelow opens a folder below root without a link on the way.
func openBelow(root int, rel string) (int, error) {
	at, err := openDir(root, ".")
	for part := range strings.SplitSeq(rel, "/") {
		if err != nil || part == "." {
			break
		}
		above := at
		at, err = openDir(above, part)
		unix.Close(above)
	}
	return at, err
}

func setTimes(dir int, p string, atime, mtime unix.Timespec) error {
	return unix.UtimesNanoAt(dir, p, []unix.Timespec{atime, mtime}, unix.AT_SYMLINK_NOFOLLOW)
}

// sweep deletes a folder, also one with folders in it that nobody may write in, or files that a Mac keeps from being deleted.
func sweep(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil {
			unlock(p, d)
			if d.IsDir() {
				err = os.Chmod(p, 0o700)
			}
		}
		return err
	})
	return os.RemoveAll(dir)
}
