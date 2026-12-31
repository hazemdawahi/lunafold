package sync

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// Past brings older versions of files back into the folder of a space (files-api.md §8.11). It writes as an editor would, beside
// the sync of this computer, which then finds a change like any other. Its errors are contract errors: conflict (a folder has
// the name, or somebody writes there right now), parent_not_dir, invalid_path (this disk refuses the name), locked,
// insufficient_storage, forbidden for what is not the file that was asked for or never syncs, not_found, blob_missing or
// digest_mismatch for content that is gone, and ErrNotSigned (state.md §18.9).
type Past struct {
	// Book is this computer's list, and StateDir the folder beside which kept/files/ is; nil: a workspace without a list, which only
	// the parts have that this version does not start (launch.md).
	Book       contract.ChangeBook
	StateDir   string
	Storage    contract.Storage
	NS         string
	Root       string
	DeviceName string
	Now        func() time.Time
	// InUse says which programs have a file open; nil: nobody is asked.
	InUse contract.DataUse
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

// version is the entry that stood at was.Path right after seq, with chunks that make up the content of was. The router is not asked
// again for one that came with them.
func (p Past) version(ctx context.Context, was contract.Entry, seq int64) (contract.Entry, error) {
	en := was
	if en.Kind == contract.EntryFile && en.Size > 0 && len(en.Chunks) == 0 {
		var err error
		if en, err = p.Storage.EntryAt(ctx, p.NS, was.Path, seq); err != nil {
			return en, err
		}
	}
	var size int64
	for _, c := range en.Chunks {
		size += c.Size
	}
	good := en.Path == was.Path && en.Kind == was.Kind && en.ContentID == was.ContentID
	switch en.Kind {
	case contract.EntryFile:
		good = good && size == en.Size && contract.ContentID(en.Chunks) == en.ContentID
	case contract.EntrySymlink:
		good = good && contract.SymlinkContentID(en.Target) == en.ContentID
	}
	if !good {
		return en, contract.NewError(contract.CodeDigestMismatch, "the version is not what its content id says")
	}
	return en, p.signed(&en)
}

// pair reports whether a -wal belongs to the version db: both were signed at once. The numbers of the hub say it only without a list.
func (p Past) pair(db, wal contract.Entry) bool {
	if p.Book == nil {
		return db.Version == wal.Version
	}
	return db.Signed != nil && wal.Signed != nil && db.Signed.By == wal.Signed.By && db.Signed.Stamp == wal.Signed.Stamp
}

// errNoRows: the writer of a database says that it has a -wal, and the hub does not give that one.
func errNoRows() error {
	return contract.NewError(contract.CodeBlobMissing, "the hub does not give the newest rows of this database (its -wal)")
}

// ErrNotSigned: no machine of the list signed the version, so it does not go into the folder.
var ErrNotSigned = contract.NewError(contract.CodeForbidden, "no machine of the list signed this version")

// signed is ErrNotSigned unless a machine of the list signed the version en. Nothing of the hub's goes into the folder without it.
func (p Past) signed(en *contract.Entry) error {
	if p.Book == nil {
		return nil
	}
	if _, _, err := SignedVersion(p.Book, p.NS, en.Path, en, nil); err != nil {
		return ErrNotSigned
	}
	return nil
}

// aside puts the version en, which no machine of the list signed, where the person can look at it, and never runs it.
func (p Past) aside(ctx context.Context, en contract.Entry) (string, error) {
	at, err := KeepVersion(p.StateDir, contract.SystemClock, en.Path+notSigned, false, en.MtimeMs, func(w io.Writer) error {
		if en.Kind == contract.EntrySymlink {
			_, err := io.WriteString(w, en.Target)
			return err
		}
		return copyChunks(ctx, p.Storage, w, en.Chunks, func(int64) {})
	})
	return at, pastError(err, en.Path)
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

// File puts the version was, which stood right after seq at rel or at another spelling of it, at rel. now is the router's current
// entry there, nil when it has none: only what has its content is replaced without a copy beside it. kept is that copy, or the
// absolute path in kept/files/ of what lay there. same: the version is what lies there, and nothing was written. With ErrNotSigned,
// kept is where the version itself is now: it never goes into the folder.
func (p Past) File(ctx context.Context, rel string, was contract.Entry, seq int64, now *contract.Entry) (kept string, same bool, err error) {
	l, err := p.open()
	if err != nil {
		return "", false, err
	}
	defer l.Close()
	if err := l.refused(rel); err != nil {
		return "", false, err
	}
	if fold(was.Path) != fold(rel) || contract.IsNeverSyncedHere(rel) {
		return "", false, contract.NewError(contract.CodeForbidden, "another file than the one asked for, or one that never syncs")
	}
	database := func(d map[string]any) error {
		return contract.NewError(contract.CodeLocked, "a database with rows beside it").WithDetails(d)
	}
	if l.walHere(rel) {
		db, _ := dbOf(rel)
		return "", false, database(map[string]any{"rowsOf": db})
	}
	en, err := p.version(ctx, was, seq)
	if errors.Is(err, ErrNotSigned) {
		at, no := p.aside(ctx, en)
		if no != nil {
			return "", false, no
		}
		return at, false, err
	}
	if err != nil {
		return "", false, err
	}
	stood, err := l.lstat(rel)
	if err != nil && !isNotExist(err) {
		return "", false, pastError(err, rel)
	}
	// A database and its -wal are one version (state.md §8.3): both come, and only where neither has a part here.
	wal, err := p.Storage.EntryAt(ctx, p.NS, walOf(was.Path), seq)
	if err != nil && !contract.IsCode(err, contract.CodeNotFound) {
		return "", false, err
	}
	two := err == nil && wal.Path == walOf(was.Path) && wal.Kind == contract.EntryFile && p.pair(en, wal)
	if en.Wal && !two {
		return "", false, errNoRows()
	}
	two = two && wal.Size > 0
	switch {
	case l.dbParts(rel) || two && stood.Kind != kindNone:
		return "", false, database(map[string]any{"database": true})
	case two:
		left, err := p.Folder(ctx, []PastItem{{was, seq}, {wal, seq}})
		if err == nil && len(left) > 0 {
			if err = left[0].Err; err == nil {
				err = errLocalChanged
			}
		}
		return "", false, pastError(err, rel)
	}
	if l.holds(rel, stood, &en) && (en.Kind == contract.EntrySymlink || l.windows || stood.exec() == en.Exec) {
		return "", true, nil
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
		if cur.Kind == kindFile && p.writes(ctx, l, rel) {
			return errInUse
		}
		var cp string
		var err error
		switch {
		case !l.holds(rel, cur, now): // nobody else has it, so it stays for good
			cp, err = p.beside(l, rel, cur)
		case p.Book != nil: // the hub has it, by its own word alone
			if cp, err = newKeptFiles(p.StateDir, false, contract.SystemClock).put(l, rel); err == nil {
				cp = filepath.Join(cp, filepath.FromSlash(rel))
			}
		default:
			return nil
		}
		if err != nil {
			return err
		}
		kept = cp
		// To read it took its time, and not every disk swaps: what was saved meanwhile stays.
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

// writes reports whether a program has the file rel open to write: its next text would go into a file without a name. When nobody can
// say, it has; a system that cannot be asked at all is not.
func (p Past) writes(ctx context.Context, l *localFS, rel string) bool {
	if p.InUse == nil {
		return false
	}
	open, err := p.InUse(ctx, filepath.Join(l.root, filepath.FromSlash(rel)))
	if err != nil {
		return !contract.IsCode(err, contract.CodeNotSupported)
	}
	return slices.ContainsFunc(open, func(o contract.DataOpen) bool { return o.Writing || l.windows })
}

// RowsHere reports whether rel is the -wal of a database that is here. SQLite deletes it once its rows are in the database, and an
// old one beside that would take the place of newer rows.
func (p Past) RowsHere(rel string) bool {
	if _, part := dbOf(rel); part != dbWal {
		return false
	}
	l, err := p.open()
	if err != nil {
		return false
	}
	defer l.Close()
	return l.walHere(rel)
}

func (l *localFS) walHere(rel string) bool {
	db, part := dbOf(rel)
	if part != dbWal {
		return false
	}
	st, err := l.lstat(db)
	if err != nil || st.Kind != kindFile {
		return err != nil && !isNotExist(err)
	}
	f, _, err := l.openFile(db)
	if err != nil {
		return true
	}
	defer f.Close()
	head := make([]byte, len(dbHeader))
	n, _ := io.ReadFull(f, head)
	return n == 0 || string(head[:n]) == dbHeader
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

// free lets nothing be written where something is.
func free(cur localStat) error {
	if cur.Kind != kindNone {
		return errLocalChanged
	}
	return nil
}

// PastItem is an entry of a folder that comes back: Entry, as it stood right after Seq.
type PastItem struct {
	Entry contract.Entry
	Seq   int64
}

// PastLeft is one that did not, and why. There: something is at its place, and stays. As: this disk takes its name for that of a newer
// item, so its text came under this one. A Path can be a folder's.
type PastLeft struct {
	Path  string
	There bool
	As    string
	Err   error
}

// Folder brings items back, the newest first, and nothing takes the place of what is there. Everything is fetched into a folder of its
// own first, so an error before the last step leaves the space as it was.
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
		if contract.IsNeverSyncedHere(at) {
			left = append(left, PastLeft{Path: at, Err: contract.NewError(contract.CodeForbidden, "it never syncs")})
			return true
		}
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
	stage := stagePrefix + strconv.Itoa(os.Getpid()) + "-" + strings.TrimPrefix(tempName(), tmpPrefix)
	defer os.RemoveAll(filepath.Join(l.root, stage)) // copies of what the router has, and nothing else
	if _, err := l.mkdir(stage); err != nil {
		return left, pastError(err, stage)
	}
	var mu gosync.Mutex
	var taken []PastItem                // the name of a newer item is in the way
	came := map[string]contract.Entry{} // as they were signed
	bring := func(ctx context.Context, it PastItem, to string) error {
		en, err := p.stage(ctx, l, joinPath(stage, to), it)
		perr := pastError(err, it.Entry.Path)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case err == nil:
			came[to] = en
		case errors.Is(err, errLocalChanged):
			taken = append(taken, it)
		case contract.IsCode(perr, contract.CodeParentNotDir):
			left = append(left, PastLeft{Path: it.Entry.Path, There: true})
		case contract.IsCode(err, contract.CodeNotFound) || contract.IsCode(err, contract.CodeBlobMissing) || contract.IsCode(err, contract.CodeDigestMismatch) || errors.Is(err, ErrNotSigned) || NoLink(err):
			left = append(left, PastLeft{Path: it.Entry.Path, Err: err})
		default:
			return perr
		}
		return nil
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(contract.UploadConcurrency)
	names := map[string]bool{}
	var second []PastItem // a newer one has this name but for its case
	for _, it := range items {
		if at := fold(it.Entry.Path); it.Entry.Kind != contract.EntryDir {
			if names[at] {
				second = append(second, it)
				continue
			}
			names[at] = true
		}
		g.Go(func() error { return bring(gctx, it, it.Entry.Path) })
	}
	if err := g.Wait(); err != nil {
		return left, err
	}
	for _, it := range second {
		if err := bring(ctx, it, it.Entry.Path); err != nil { // both, on a disk that keeps the two apart
			return left, err
		}
	}
	for _, it := range slices.Clone(taken) {
		if inGit(it.Entry.Path) { // git reads each name there
			left = append(left, PastLeft{Path: it.Entry.Path, There: true})
			continue
		}
		to := conflictPath(it.Entry.Path, p.DeviceName, p.Now(), func(q string) bool {
			st, err := l.lstat(joinPath(stage, q))
			return err != nil || st.Kind != kindNone
		})
		if err := bring(ctx, it, to); err != nil {
			return left, err
		}
		left = append(left, PastLeft{Path: it.Entry.Path, As: to})
	}
	// A database and its -wal are one version (state.md §8.3). An older -wal is from before a program closed the database.
	for at, en := range came {
		if wal, two := came[walOf(at)]; !en.Wal || two && p.pair(en, wal) {
			continue
		}
		for _, half := range []string{at, walOf(at)} {
			if _, there := came[half]; !there {
				continue
			}
			if err := l.remove(joinPath(stage, half), false); err != nil && !isNotExist(err) {
				return left, pastError(err, half)
			}
			delete(came, half)
			left = append(left, PastLeft{Path: half, Err: errNoRows()})
		}
	}
	for _, it := range items {
		at := it.Entry.Path
		if db, _ := dbOf(at); p.pair(came[db], came[at]) || !l.walHere(joinPath(stage, at)) {
			continue
		}
		if err := l.remove(joinPath(stage, at), false); err != nil && !isNotExist(err) {
			return left, pastError(err, at)
		}
		left = append(left, PastLeft{Path: at, Err: contract.NewError(contract.CodeLocked, "rows of an older version of the database")})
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

// stagePrefix begins the name of the folder that Folder fetches into; the process follows, so a scan can tell when it is dead.
const stagePrefix = tmpPrefix + "back-"

// deadStage reports whether name is such a folder of a restore that was killed. All in it is a copy of what the router has.
func deadStage(name string) bool {
	pid, _, ok := strings.Cut(strings.TrimPrefix(name, stagePrefix), "-")
	n, err := strconv.Atoi(pid)
	return strings.HasPrefix(name, stagePrefix) && ok && err == nil && !proc.Alive(n)
}

// stage writes one item to the place at, where nothing may be.
func (p Past) stage(ctx context.Context, l *localFS, at string, it PastItem) (en contract.Entry, err error) {
	if it.Entry.Kind == contract.EntryDir {
		if p.signed(&it.Entry) != nil {
			return it.Entry, nil // it comes with a file in it that checks out, and an empty one holds nothing of a person
		}
		_, err := l.mkdir(at)
		return it.Entry, err
	}
	if en, err = p.version(ctx, it.Entry, it.Seq); err != nil {
		return en, err
	}
	if inGit(it.Entry.Path) { // git deletes an old object that nothing names yet, so it is new
		if st, err := l.lstat(at); err != nil || st.Kind != kindNone {
			return en, cmp.Or(err, errLocalChanged)
		}
		return en, p.put(ctx, l, at, en, 0, nil)
	}
	return en, p.put(ctx, l, at, en, en.MtimeMs, free)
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
