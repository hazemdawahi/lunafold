package disk

import (
	"cmp"
	"context"
	"errors"
	"io"
	"iter"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// zeros is the hash of a whole piece of zeros: a file holds it as a hole, and nobody asks for it (data.md §5.3).
var zeros = contract.SHA256Hex(make([]byte, contract.WorkerChunkBytes))

// changed is the answer to a file that is no longer what it was.
func changed() error {
	return contract.NewError(contract.CodeConflict, "the file changed meanwhile")
}

// msOf is a time in whole milliseconds, as a manifest has it.
func msOf(ns int64) int64 {
	ms := ns / 1e6
	if ns < 0 && ns%1e6 != 0 {
		ms--
	}
	return ms
}

// contentOf hashes the file at p, of the data folder.
func (s *Store) contentOf(ctx context.Context, p string) (string, error) {
	st, err := lstat(p)
	if err != nil {
		return "", err
	}
	f := s.ofOwn(p)
	defer f.Close()
	pieces, err := f.hash(ctx, st.size, nil)
	return contract.ContentID(pieces), err
}

// Keep implements contract.DataKeeper. A clone is made first and read then, so no program comes between. A file in a project in
// which a command runs, on a Windows PC, has not settled: a conflict too.
func (s *Store) Keep(ctx context.Context, spaceID, path string) (out contract.DataFile, st contract.DataStat, err error) {
	defer full(&err)
	sp, err := s.lookSpace(spaceID)
	if err != nil {
		return out, st, err
	}
	defer sp.Close()
	defer func() {
		if contract.IsCode(err, contract.CodeLocked) {
			err = changed()
		}
	}()
	src := s.ofSpace(sp, path)
	defer src.Close()
	if st, err = src.look(); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = changed()
		}
		return out, st, err
	}
	if !hasExec {
		rec, _, _ := s.o.Records.Stat(spaceID, path)
		st.Exec = rec.Exec
	}
	affords, err := s.affords(sp.f, st.Size)
	if err != nil {
		return out, st, err
	}
	copies := sp.f.by == byLink && !src.apart && inPlace(src.f, st.Size)
	if copies { // without room for a copy it is a link, as before
		if copies, err = s.hasRoom(sp.f, st.Size); err != nil {
			return out, st, err
		}
	}
	read, second := src, ""
	if st.Size > 0 && affords && !src.apart {
		second = sp.f.temp()
		defer func() { _ = os.Remove(second) }()
		if s.do("keep", path, func() error {
			if copies {
				return copyFile(src.f, second, st)
			}
			if sp.f.by == byLink {
				return sp.dir.LinkOut(path, second)
			}
			return cloneFile(src.f, second)
		}) != nil {
			second = "" // too many links, or a disk of its own inside the space: read, and not kept
		}
	}
	if second != "" {
		read = s.ofOwn(second)
		defer read.Close()
	}
	isClone := second != "" && (sp.f.by == byClone || copies)
	if isClone { // taken while the file was at st
		if err := src.still(st); err != nil {
			return out, st, err
		}
	}
	pieces, err := read.hash(ctx, st.Size, s.o.Read)
	if err == nil && !isClone {
		err = read.still(st)
	}
	if err != nil {
		return out, st, err
	}
	out = contract.DataFile{Size: st.Size, Exec: st.Exec, MtimeMs: msOf(st.MtimeNs), Pieces: pieces}
	if second == "" {
		return out, st, nil
	}
	// A link that is kept already and is whole can be the only one of a version in the trash. This file's would change with it.
	stays := false
	if sp.f.by == byLink {
		if stays, err = s.have(ctx, sp.f, out); err != nil {
			return out, st, err
		}
		if stays && copies { // else that link would change with the database in place
			kept, err := lstat(sp.f.kept(out.ContentID()))
			stays = err == nil && kept.ino != st.Ino
		}
	}
	id := out.ContentID()
	s.ledger.Lock()
	defer s.ledger.Unlock()
	s.mu.Lock()
	s.fresh[mark(id)] = s.now()
	s.mu.Unlock()
	if stays && exists(sp.f.kept(id)) {
		return out, st, nil
	}
	if isClone && !copies && !exists(sp.f.kept(id)) { // a copy has taken its room already
		s.shares(sp.f, st.Size)
	}
	return out, st, s.do("keep", path, func() error { return rename(second, sp.f.shelf(id)) })
}

// inPlace reports whether a program writes into the file f of size bytes in place: a SQLite database. A link to it changes with it, and
// nobody has the version any more that the others know. So on a disk with links a small one is kept as a copy. A big one would
// take too much room for that, and a start does not wait for it (contracts/data-moves.md §8.1).
func inPlace(f *os.File, size int64) bool {
	return size < contract.DataMinBytes && contract.IsDatabase(io.NewSectionReader(f, 0, size))
}

// writesInPlace is inPlace for the kept file at p. One that cannot be read now is none.
func writesInPlace(p string, size int64) bool {
	if size >= contract.DataMinBytes {
		return false
	}
	f, err := openFile(p)
	if err != nil {
		return false
	}
	defer f.Close()
	return inPlace(f, size)
}

// copyFile makes to, a new file with the bytes and the time of f, which is at st.
func copyFile(f *os.File, to string, st contract.DataStat) error {
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, io.NewSectionReader(f, 0, st.Size))
	if err = errors.Join(err, dst.Close()); err != nil {
		return err
	}
	at := time.Unix(0, st.MtimeNs)
	return os.Chtimes(to, at, at)
}

// shares notes a clone that shares its bytes with a file in place.
func (s *Store) shares(f *folder, size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.twice[f.path] += size
}

// affords reports whether a file of size bytes that is in place may be kept a second time in f. A link takes no room. A clone
// takes all of it once a program writes over the file in place: it stays only where the disk has that much above its reserve,
// beside what all others of f can take, or the program would meet a full disk for Lunafold's copy (data.md §5.2).
func (s *Store) affords(f *folder, size int64) (bool, error) {
	if f.by != byClone {
		return f.by == byLink, nil
	}
	return s.hasRoom(f, size)
}

// hasRoom reports whether the disk of f has size bytes above its reserve, beside what its clones can take.
func (s *Store) hasRoom(f *folder, size int64) (bool, error) {
	free, total, err := s.disk(f.path)
	s.mu.Lock()
	defer s.mu.Unlock()
	return free-contract.DiskReserve(total)-s.twice[f.path] >= size, err
}

// have reports whether the data folder holds the bytes of file. A clone never changes, but a link does when a program writes
// into the file it is shared with: it goes then.
func (s *Store) have(ctx context.Context, f *folder, file contract.DataFile) (bool, error) {
	id := file.ContentID()
	st, err := lstat(f.kept(id))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if st.size == file.Size && (f.by != byLink || msOf(st.mtimeNs) == file.MtimeMs) {
		return true, nil
	}
	return s.verify(ctx, f, id)
}

// hasOld reports whether this device has the bytes of a file that the version here, set, has too: kept, or in place as that
// version left them. The records alone are no proof of it (data.md §5.3): a program can have written the file since, and a link
// with it, or deleted it. Only while a command runs their word is taken, since nothing there is opened then: placing waits for its
// end, and looks again.
func (s *Store) hasOld(ctx context.Context, sp *space, set, path string, file contract.DataFile) (bool, error) {
	if file.Size == 0 {
		return true, nil
	}
	if ok, err := s.have(ctx, sp.f, file); ok || err != nil {
		return ok, err
	}
	rec, owner, ok := s.o.Records.Stat(sp.id, path)
	if !ok || owner != set {
		return false, nil
	}
	if s.runs(sp.id, path) {
		return true, nil
	}
	cur, err := sp.dir.Stat(path)
	return err == nil && cur.SameFile(rec), nil
}

// verify reads a kept file, and removes it when its bytes are not what its name says.
func (s *Store) verify(ctx context.Context, f *folder, id string) (bool, error) {
	p := f.kept(id)
	st, err := lstat(p)
	if err != nil {
		return false, err
	}
	got, err := s.contentOf(ctx, p)
	if errors.Is(err, os.ErrNotExist) || contract.IsCode(err, contract.CodeConflict) {
		return false, nil // it has got its place meanwhile, or gets it now
	}
	if err != nil || got == id {
		return err == nil, err
	}
	s.ledger.Lock()
	defer s.ledger.Unlock()
	if now, err := lstat(p); err != nil || now.ino != st.ino {
		return false, err // a good one may have come meanwhile
	}
	return false, s.do("remove", p, func() error { return os.Remove(p) })
}

func (s *Store) manifest(id string) string { return filepath.Join(s.manifests, id) }

// SaveManifest implements contract.DataKeeper.
func (s *Store) SaveManifest(files iter.Seq2[contract.DataFile, error]) (m contract.DataManifest, err error) {
	err = s.putManifest(func(w io.Writer) (string, error) {
		m, err = contract.WriteDataManifest(w, files)
		return m.ID, err
	})
	return m, err
}

// putManifest saves the text that write gives under the id that it returns.
func (s *Store) putManifest(write func(w io.Writer) (string, error)) (err error) {
	defer full(&err)
	f, err := os.CreateTemp(s.manifests, "new-*")
	if err != nil {
		return err
	}
	defer func() {
		f.Close()
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	id, err := write(&guarded{w: f, s: s, left: mib})
	if err != nil {
		return err
	}
	// The database that names it is on the same disk and flushes the drive: fsync is enough here.
	if err := errors.Join(flushFile(f), f.Close()); err != nil {
		return err
	}
	s.ledger.Lock() // a clean-up removes what nothing names
	defer s.ledger.Unlock()
	s.mu.Lock()
	s.texts[id] = s.now()
	s.mu.Unlock()
	return s.do("manifest", id, func() error {
		if err := rename(f.Name(), s.manifest(id)); err != nil {
			return err
		}
		return flushDir(s.manifests)
	})
}

const mib = 1 << 20

// guarded writes a manifest, which can be of a hundred megabytes, only while its disk is above the reserve. A small one always
// fits.
type guarded struct {
	w    io.Writer
	s    *Store
	left int64 // bytes until the next look at the disk
}

func (g *guarded) Write(p []byte) (int, error) {
	if g.left -= int64(len(p)); g.left < 0 {
		free, total, err := g.s.disk(g.s.manifests)
		if err == nil && free < contract.DiskReserve(total) {
			err = noRoom()
		}
		if err != nil {
			return 0, err
		}
		g.left = mib
	}
	return g.w.Write(p)
}

// ReadManifest implements contract.DataKeeper.
func (s *Store) ReadManifest(set contract.DataSet, fn func(contract.DataFile) error) error {
	f, err := openFile(s.manifest(set.ManifestID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return contract.NewError(contract.CodeNotFound, "this device does not have the manifest")
		}
		return err
	}
	defer f.Close()
	_, err = contract.RereadDataManifest(f, set, fn)
	return err
}

// files yields the files of a version in the order of their paths; none for nil and for one that is deleted.
func (s *Store) files(set *contract.DataSet) iter.Seq2[contract.DataFile, error] {
	return func(yield func(contract.DataFile, error) bool) {
		if set == nil || set.DeletedAt != nil {
			return
		}
		enough := errors.New("enough")
		err := s.ReadManifest(*set, func(f contract.DataFile) error {
			if !yield(f, nil) {
				return enough
			}
			return nil
		})
		if err != nil && !errors.Is(err, enough) {
			yield(contract.DataFile{}, err)
		}
	}
}

// change is a path of the version here or of the new one, and what each has there.
type change struct {
	path     string // space path
	old, new *contract.DataFile
}

// kept reports a file that both versions have, with the same content.
func (c change) kept() bool {
	return c.old != nil && c.new != nil && c.old.Size == c.new.Size && c.old.ContentID() == c.new.ContentID()
}

// changes puts two versions of a data set side by side, in the order of their paths.
func (s *Store) changes(old, new *contract.DataSet) iter.Seq2[change, error] {
	return func(yield func(change, error) bool) {
		next, stop := iter.Pull2(s.files(old))
		defer stop()
		was, err, ok := next()
		// before yields what only the old version has, up to path; "" is the end.
		before := func(path string) bool {
			for ; ok && err == nil && (path == "" || old.FilePath(was.Path) < path); was, err, ok = next() {
				f := was
				if !yield(change{path: old.FilePath(f.Path), old: &f}, nil) {
					return false
				}
			}
			if err != nil {
				yield(change{}, err)
			}
			return err == nil
		}
		for f, ferr := range s.files(new) {
			if ferr != nil {
				yield(change{}, ferr)
				return
			}
			c := change{path: new.FilePath(f.Path), new: &f}
			if !before(c.path) {
				return
			}
			if ok && old.FilePath(was.Path) == c.path {
				o := was
				c.old = &o
				was, err, ok = next()
			}
			if !yield(c, nil) {
				return
			}
		}
		before("")
	}
}

// source is one version for whoever sends it (contract.DataSource): the kept bytes, else the files in place, hashed again.
type source struct {
	s    *Store
	sp   *space
	set  contract.DataSet
	next func() (contract.DataFile, error, bool)
	stop func()
	at   int64 // the number of cur's first piece
	cur  contract.DataFile
	from *reading // cur's bytes, once a piece of it was asked for
	kept bool     // from is the kept file, not the one in place
	buf  []byte
}

// Source implements contract.DataStore. The rules may have changed since the version was found: what the owner leaves out by now
// is given to nobody.
func (s *Store) Source(ctx context.Context, t contract.DataTransfer) (contract.DataSource, error) {
	if err := t.Set.Check(); err != nil {
		return nil, err
	}
	if !s.holds(t.Set) {
		return nil, contract.NewError(contract.CodeNotFound, "this device does not hold the version")
	}
	sp, err := s.space(t.Set.SpaceID)
	if err != nil {
		return nil, err
	}
	for f, err := range s.files(&t.Set) {
		if err == nil {
			err = s.takes(ctx, sp, t.Set.FilePath(f.Path), f.Size)
		}
		if err != nil {
			sp.Close()
			return nil, err
		}
	}
	src := &source{s: s, sp: sp, set: t.Set}
	src.rewind()
	return src, nil
}

// holds reports whether this device has a version: in place, whole on its way, or in the trash.
func (s *Store) holds(set contract.DataSet) bool {
	if !exists(s.manifest(set.ManifestID)) {
		return false
	}
	if h := s.here(set.SpaceID, set.Path); h != nil && h.ManifestID == set.ManifestID {
		return true
	}
	if w, ok, err := load[coming](s, onItsWay, wayKey(set.SpaceID, set.Path)); err == nil && ok && w.Whole && w.Set.ManifestID == set.ManifestID {
		return true
	}
	trash, _ := loadAll[Trashed](s, inTrash)
	for _, t := range trash {
		if t.Set.SpaceID == set.SpaceID && t.Set.ManifestID == set.ManifestID {
			return true
		}
	}
	return false
}

func (r *source) rewind() {
	r.done()
	if r.stop != nil {
		r.stop()
	}
	r.next, r.stop = iter.Pull2(r.s.files(&r.set))
	r.at, r.cur = 0, contract.DataFile{}
}

func (r *source) done() {
	if r.from != nil {
		r.from.Close()
		r.from = nil
	}
}

func (r *source) Close() error {
	r.done()
	r.stop()
	r.sp.Close()
	return nil
}

func (r *source) Manifest(w io.Writer) error {
	f, err := openFile(r.s.manifest(r.set.ManifestID))
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

func (r *source) Pieces(ctx context.Context, from, count int64, fn func(piece []byte) error) error {
	if from < 0 || count < 0 {
		return contract.NewError(contract.CodeInvalidRequest, "no such piece")
	}
	if from < r.at {
		r.rewind()
	}
	for n := from; n < from+count; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		for n >= r.at+int64(len(r.cur.Pieces)) {
			r.done()
			r.at += int64(len(r.cur.Pieces))
			f, err, ok := r.next()
			if err != nil {
				return err
			}
			if !ok {
				return contract.NewError(contract.CodeInvalidRequest, "no such piece")
			}
			r.cur = f
		}
		piece, err := r.piece(ctx, n-r.at)
		if err != nil {
			return err
		}
		if err := fn(piece); err != nil {
			return err
		}
	}
	return nil
}

// piece reads piece n of the current file.
func (r *source) piece(ctx context.Context, n int64) ([]byte, error) {
	if r.s.runs(r.sp.id, r.set.Path) {
		return nil, errLocked() // the device that takes it goes on when nothing runs there (data.md §5.2)
	}
	if r.from == nil {
		r.from = r.s.ofOwn(r.sp.f.kept(r.cur.ContentID()))
		if r.kept = r.from.with(func(*os.File) error { return nil }) == nil; !r.kept {
			r.from = r.s.ofSpace(r.sp, r.set.FilePath(r.cur.Path))
			if _, err := r.from.look(); contract.IsCode(err, contract.CodeLocked) {
				r.done()
				return nil, err
			} else if err != nil {
				r.done()
				return nil, changed()
			}
		}
	}
	if r.buf == nil {
		r.buf = make([]byte, contract.WorkerChunkBytes)
	}
	want := r.cur.Pieces[n]
	buf := r.buf[:want.Size]
	hash, isHole, err := r.from.piece(n*contract.DataPieceSize(r.cur.Size, 0), buf)
	if (err != nil || hash != want.SHA256) && r.kept {
		// The kept file is damaged, or was a link to one that a program wrote since. The one in place can still be whole, or the
		// kept one has got that place by now.
		r.done()
		if ok, verr := r.s.verify(ctx, r.sp.f, r.cur.ContentID()); !ok && (verr == nil || errors.Is(verr, os.ErrNotExist)) {
			return r.piece(ctx, n)
		}
		return nil, cmp.Or(err, changed())
	}
	if errors.Is(err, os.ErrNotExist) {
		err = changed()
	}
	if err != nil {
		return nil, err
	}
	if hash != want.SHA256 {
		return nil, changed()
	}
	if isHole {
		clear(buf)
	}
	return buf, nil
}

// mark shortens a content id, 64 letters, for the lists of what names bytes. Two that share a mark are both kept.
func mark(contentID string) uint64 {
	m, _ := strconv.ParseUint(contentID[:16], 16, 64)
	return m
}
