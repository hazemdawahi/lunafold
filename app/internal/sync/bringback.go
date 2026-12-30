package sync

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Past brings older versions of files back into the folder of a space (files-api.md §8.11). It writes as an editor would, beside
// the sync of this computer, which then finds a change like any other. Its errors are contract errors: conflict (a folder has
// the name, or somebody writes there right now), parent_not_dir, invalid_path (this disk refuses the name), locked,
// insufficient_storage, and not_found, blob_missing or digest_mismatch for content that is gone.
type Past struct {
	Storage    contract.Storage
	NS         string
	Root       string
	DeviceName string
	Now        func() time.Time
}

func (p Past) open() (*localFS, error) {
	l, err := openRoot(p.Root, false)
	if err != nil {
		return nil, err
	}
	l.swaps = !l.windows
	return l, nil
}

// Held is rel as this disk spells it: one that folds names opens README.md as readme.md too.
func (p Past) Held(rel string) (string, error) {
	l, err := p.open()
	if err != nil {
		return "", err
	}
	defer l.Close()
	d := &SpaceDir{l: l}
	var held func(rel string) string
	held = func(rel string) string {
		if rel == "" {
			return ""
		}
		if st, err := l.lstat(rel); err == nil && st.Kind != kindNone {
			if s, err := d.Spelling(rel); err == nil {
				return nfc(s)
			}
		}
		return joinPath(held(parentOf(rel)), baseOf(rel))
	}
	return held(rel), nil
}

// pastError gives what a disk says its code.
func pastError(err error, rel string) error {
	var ce *contract.Error
	switch {
	case err == nil || errors.As(err, &ce):
		return err
	case errors.Is(err, errLocalChanged):
		return contract.NewError(contract.CodeConflict, rel+" changed right now")
	case noSpace(err):
		return contract.NewError(contract.CodeInsufficientStorage, "no space left on the disk")
	}
	return spaceDirError(err, rel)
}

// refused is the error for a name that this disk can never have; nil: it can.
func (l *localFS) refused(rel string) error {
	if _, rule := l.refuses(rel); rule != "" {
		return contract.NewError(contract.CodeInvalidPath, "this disk refuses the name").WithDetails(map[string]any{"rule": rule})
	}
	return nil
}

// version is the entry that stood at was.Path right after seq, with chunks that make up the content of was.
func (p Past) version(ctx context.Context, was contract.Entry, seq int64) (contract.Entry, error) {
	en, err := p.Storage.EntryAt(ctx, p.NS, was.Path, seq)
	if err != nil {
		return en, err
	}
	var size int64
	for _, c := range en.Chunks {
		size += c.Size
	}
	good := en.Kind == was.Kind && en.ContentID == was.ContentID
	switch en.Kind {
	case contract.EntryFile:
		good = good && size == en.Size && contract.ContentID(en.Chunks) == en.ContentID
	case contract.EntrySymlink:
		good = good && contract.SymlinkContentID(en.Target) == en.ContentID
	}
	if !good {
		return en, contract.NewError(contract.CodeDigestMismatch, "the version is not what its content id says")
	}
	return en, nil
}

// put writes the version en at rel.
func (p Past) put(ctx context.Context, l *localFS, rel string, en contract.Entry, mtimeMs int64, check func(localStat) error) error {
	if en.Kind == contract.EntrySymlink {
		_, err := makeLink(l, rel, en.Target, check)
		return err
	}
	_, err := l.writeFile(rel, en.Exec, mtimeMs, func(w io.Writer) error {
		return copyChunks(ctx, p.Storage, w, en.Chunks, func(int64) {})
	}, check)
	return err
}

// holds reports whether the local entry rel, which is st, has the content of en.
func (l *localFS) holds(rel string, st localStat, en *contract.Entry) bool {
	switch {
	case en == nil:
	case st.Kind == kindSymlink && en.Kind == contract.EntrySymlink:
		target, err := l.readlink(rel)
		return err == nil && target == en.Target
	case st.Kind == kindFile && en.Kind == contract.EntryFile && st.Size == en.Size:
		f, _, err := l.openFile(rel)
		if err != nil {
			return false
		}
		defer f.Close()
		d, err := digestReader(f, en.Size)
		return err == nil && d.ContentID == en.ContentID
	}
	return false
}

// File puts the version was, which stood at its path right after seq, where it stood. now is the router's current entry there,
// nil when it has none: only what has its content is replaced without a copy beside it. kept is that copy. same: the version is
// what lies there, and nothing was written.
func (p Past) File(ctx context.Context, was contract.Entry, seq int64, now *contract.Entry) (kept string, same bool, err error) {
	rel := was.Path
	l, err := p.open()
	if err != nil {
		return "", false, err
	}
	defer l.Close()
	if err := l.refused(rel); err != nil {
		return "", false, err
	}
	en, err := p.version(ctx, was, seq)
	if err != nil {
		return "", false, err
	}
	stood, err := l.lstat(rel)
	if err != nil && !isNotExist(err) {
		return "", false, pastError(err, rel)
	}
	if l.holds(rel, stood, &en) && (en.Kind == contract.EntrySymlink || l.windows || stood.exec() == en.Exec) {
		return "", true, nil
	}
	// A database and its -wal are one version (state.md §8.3): both come, and only where neither has a part here.
	wal, err := p.Storage.EntryAt(ctx, p.NS, walOf(rel), seq)
	if err != nil && !contract.IsCode(err, contract.CodeNotFound) {
		return "", false, err
	}
	two := err == nil && wal.Kind == contract.EntryFile && wal.Size > 0
	switch {
	case l.dbParts(rel) || two && stood.Kind != kindNone:
		return "", false, contract.NewError(contract.CodeLocked, "a database with rows beside it").WithDetails(map[string]any{"database": true})
	case two:
		left, err := p.Folder(ctx, []PastItem{{was, seq}, {wal, seq}})
		if err == nil && len(left) > 0 {
			if err = left[0].Err; err == nil {
				err = errLocalChanged
			}
		}
		return "", false, pastError(err, rel)
	}
	mtime := en.MtimeMs
	if stood.Kind != kindNone {
		mtime = 0 // a build tool or an editor does not see an older file in the place of the one it knows (D-707)
	}
	err = p.put(ctx, l, rel, en, mtime, func(cur localStat) error {
		switch cur.Kind {
		case kindNone:
			return nil
		case kindFile, kindSymlink:
		default:
			return contract.NewError(contract.CodeConflict, "something that is not a file has the name").WithDetails(map[string]any{"folder": cur.Kind == kindDir})
		}
		if l.holds(rel, cur, now) {
			return nil
		}
		cp, err := p.beside(l, rel, cur)
		if err != nil {
			return err
		}
		kept = cp
		if again, err := l.lstat(rel); err != nil || !unchanged(again, cur) {
			return errLocalChanged
		}
		return nil
	})
	l.dropTaken(true)
	if err == nil {
		err = l.syncDirs()
	}
	return kept, false, pastError(err, rel)
}

// dbParts reports whether a -wal or a -journal of the database rel is here: with another version of rel it would be a broken one.
func (l *localFS) dbParts(rel string) bool {
	for _, part := range []dbPart{dbWal, dbJournal} {
		if st, err := l.lstat(rel + dbSuffixes[part]); err == nil && st.Kind != kindNone {
			return true
		}
	}
	return false
}

// beside copies the entry rel, which is cur, to a name of its own beside it.
func (p Past) beside(l *localFS, rel string, cur localStat) (string, error) {
	cp := conflictPath(rel, p.DeviceName, p.Now(), func(q string) bool {
		st, err := l.lstat(q)
		return err != nil || st.Kind != kindNone
	})
	free := func(cur localStat) error {
		if cur.Kind != kindNone {
			return errLocalChanged
		}
		return nil
	}
	if cur.Kind == kindSymlink {
		target, err := l.readlink(rel)
		if err == nil {
			_, err = makeLink(l, cp, target, free)
		}
		return cp, err
	}
	f, st, err := l.openFile(rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, err = l.writeFile(cp, st.exec(), cur.MtimeNs/int64(time.Millisecond), func(w io.Writer) error {
		_, err := io.Copy(w, f)
		return err
	}, free)
	return cp, err
}

// PastItem is an entry of a folder that comes back: Entry, as it stood right after Seq.
type PastItem struct {
	Entry contract.Entry
	Seq   int64
}

// PastLeft is one that did not, and why. There: something is at its place, and stays. A Path can be a folder's.
type PastLeft struct {
	Path  string
	There bool
	Err   error
}

// Folder brings items back, and nothing takes the place of what is there. Everything is fetched into a folder of its own first,
// so an error before the last step leaves the space as it was.
func (p Past) Folder(ctx context.Context, items []PastItem) (left []PastLeft, err error) {
	l, err := p.open()
	if err != nil {
		return nil, err
	}
	defer l.Close()
	var size int64
	gits := map[string]bool{} // by .git: whether there is a repository here
	items = slices.DeleteFunc(slices.Clone(items), func(it PastItem) bool {
		at := it.Entry.Path
		if g, _, in := gitDirOf(at); in {
			here, asked := gits[g]
			if !asked {
				if here = l.repository(g); here {
					left = append(left, PastLeft{Path: g, There: true})
				}
			}
			if gits[g] = here; here {
				return true
			}
		}
		if err := l.refused(at); err != nil {
			left = append(left, PastLeft{Path: at, Err: err})
			return true
		}
		size += it.Entry.Size
		return false
	})
	if free, err := l.freeBytes(); err == nil && free < size {
		return left, contract.NewError(contract.CodeInsufficientStorage, "no space left on the disk")
	}
	stage := tmpPrefix + "back-" + strings.TrimPrefix(tempName(), tmpPrefix)
	defer os.RemoveAll(filepath.Join(l.root, stage)) // copies of what the router has, and nothing else
	if _, err := l.mkdir(stage); err != nil {
		return left, pastError(err, stage)
	}
	gone := make([]error, len(items))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(contract.UploadConcurrency)
	for i, it := range items {
		g.Go(func() error {
			err := p.stage(gctx, l, stage, it)
			if contract.IsCode(err, contract.CodeNotFound) || contract.IsCode(err, contract.CodeBlobMissing) || contract.IsCode(err, contract.CodeDigestMismatch) || NoLink(err) {
				gone[i], err = err, nil
			}
			return pastError(err, it.Entry.Path)
		})
	}
	if err := g.Wait(); err != nil {
		return left, err
	}
	for i, err := range gone {
		if err != nil {
			left = append(left, PastLeft{Path: items[i].Entry.Path, Err: err})
		}
	}
	there, err := l.land(stage, "")
	return append(left, there...), errors.Join(err, l.syncDirs())
}

// repository reports whether the .git at rel is one: a folder without HEAD has only what stayed here when the repository was
// deleted elsewhere, such as its hooks.
func (l *localFS) repository(rel string) bool {
	st, err := l.lstat(rel)
	if err == nil && st.Kind == kindDir {
		st, err = l.lstat(joinPath(rel, "HEAD"))
	}
	return err == nil && st.Kind != kindNone
}

// stage writes one item into the folder stage.
func (p Past) stage(ctx context.Context, l *localFS, stage string, it PastItem) error {
	at := joinPath(stage, it.Entry.Path)
	if it.Entry.Kind == contract.EntryDir {
		_, err := l.mkdir(at)
		return err
	}
	en, err := p.version(ctx, it.Entry, it.Seq)
	if err != nil {
		return err
	}
	mtime := en.MtimeMs
	if inGit(it.Entry.Path) {
		mtime = 0 // git deletes an old object that nothing names yet
	}
	return p.put(ctx, l, at, en, mtime, nil)
}

// land moves what stage has in dir to its place in dir.
func (l *localFS) land(stage, dir string) (there []PastLeft, err error) {
	fd, err := l.openDir(strings.TrimSuffix(joinPath(stage, dir), "/"), false)
	if err != nil {
		return nil, err
	}
	names, err := readDirNames(fd)
	closeDir(fd)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(names, func(a, b string) int { // a database before its -wal, and the HEAD that makes a .git a repository last
		if baseOf(dir) == ".git" && (a == "HEAD") != (b == "HEAD") {
			if a == "HEAD" {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	})
	landed := map[string]bool{}
	for _, n := range names {
		rel := joinPath(dir, n)
		from := joinPath(stage, rel)
		if db, part := dbOf(n); part == dbMain && l.dbParts(rel) || part == dbWal && !landed[db] {
			if st, err := l.lstat(joinPath(dir, db)); part == dbMain || err == nil && st.Kind != kindNone {
				there = append(there, PastLeft{Path: rel, There: true})
				continue
			}
		}
		st, err := l.lstat(rel)
		if err == nil && st.Kind == kindNone {
			if err = l.rename(from, rel); err == nil {
				landed[n] = true
				continue
			}
			if errors.Is(err, syscall.EEXIST) || errors.Is(err, syscall.ENOTEMPTY) {
				st, err = l.lstat(rel)
			}
		}
		if err != nil {
			return there, pastError(err, rel)
		}
		mine, err := l.lstat(from)
		if err != nil {
			return there, pastError(err, rel)
		}
		if st.Kind != kindDir || mine.Kind != kindDir || n == ".git" && l.repository(rel) {
			there = append(there, PastLeft{Path: rel, There: true})
			continue
		}
		below, err := l.land(stage, rel)
		there = append(there, below...)
		if err != nil {
			return there, err
		}
	}
	return there, nil
}
