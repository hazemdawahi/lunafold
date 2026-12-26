//go:build darwin || linux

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

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// zeros is the hash of a whole piece of zeros: a file holds it as a hole, and nobody asks for it (data.md §5.3).
var zeros = contract.SHA256Hex(make([]byte, contract.WorkerChunkBytes))

// changed is the answer to a file that is no longer what it was.
func changed() error {
	return contract.NewError(contract.CodeConflict, "the file changed meanwhile")
}

// syncPath opens a file or a folder of the data folder for sync.
func syncPath(p string, sync func(fd int) error) error {
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: p, Err: err}
	}
	defer unix.Close(fd)
	if err := sync(fd); err != nil {
		return &os.PathError{Op: "sync", Path: p, Err: err}
	}
	return nil
}

// openFile opens a file of the data folder. A name that was linked from a space can be anything: it is not followed, waited for
// or read unless it is a file.
func openFile(p string) (*os.File, error) {
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: p, Err: err}
	}
	f := os.NewFile(uintptr(fd), p)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		f.Close()
		return nil, errors.Join(err, changed())
	}
	return f, nil
}

// msOf is a time in whole milliseconds, as a manifest has it.
func msOf(ns int64) int64 {
	ms := ns / 1e6
	if ns < 0 && ns%1e6 != 0 {
		ms--
	}
	return ms
}

// hole reports whether the k bytes of f from off on are a hole. A compressed file of macOS has no data and no holes as far
// as the disk says, so both answers have to fit.
func hole(f *os.File, off, k int64) bool {
	fd := int(f.Fd())
	if at, err := unix.Seek(fd, off, unix.SEEK_HOLE); err != nil || at != off {
		return false
	}
	data, err := unix.Seek(fd, off, unix.SEEK_DATA)
	return errors.Is(err, unix.ENXIO) || err == nil && data >= off+k
}

// readPiece reads the piece of f at off into buf and returns its hash. A hole is not read, and buf is not filled then.
func readPiece(f *os.File, off int64, buf []byte) (hash string, isHole bool, err error) {
	if len(buf) == contract.WorkerChunkBytes && hole(f, off, int64(len(buf))) {
		return zeros, true, nil
	}
	if _, err := f.ReadAt(buf, off); err != nil {
		if errors.Is(err, io.EOF) {
			err = changed()
		}
		return "", false, err
	}
	return contract.SHA256Hex(buf), false, nil
}

// hashFile reads a file of size bytes in the pieces of data.md §3. said hears of each; nil: nobody.
func hashFile(ctx context.Context, f *os.File, size int64, said func(bytes int64)) ([]contract.Chunk, error) {
	buf := make([]byte, contract.DataPieceSize(size, 0))
	var out []contract.Chunk
	for n, off := int64(0), int64(0); off < size; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		k := contract.DataPieceSize(size, n)
		hash, _, err := readPiece(f, off, buf[:k])
		if err != nil {
			return nil, err
		}
		out = append(out, contract.Chunk{SHA256: hash, Size: k})
		if off += k; said != nil {
			said(k)
		}
	}
	return out, nil
}

// contentOf hashes the file at p, of the data folder.
func contentOf(ctx context.Context, p string) (string, error) {
	f, err := openFile(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := lfsync.DataStatOf(f)
	if err != nil {
		return "", err
	}
	pieces, err := hashFile(ctx, f, st.Size, nil)
	return contract.ContentID(pieces), err
}

// Keep implements contract.DataKeeper. A clone is made first and read then, so no program comes between.
func (s *Store) Keep(ctx context.Context, spaceID, path string) (out contract.DataFile, st contract.DataStat, err error) {
	defer full(&err)
	sp, err := s.lookSpace(spaceID)
	if err != nil {
		return out, st, err
	}
	defer sp.Close()
	src, st, err := sp.dir.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = changed()
		}
		return out, st, err
	}
	defer src.Close()
	affords, err := s.affords(sp.f, st.Size)
	if err != nil {
		return out, st, err
	}
	read, second := src, ""
	if st.Size > 0 && affords {
		second = sp.f.temp()
		defer func() { _ = os.Remove(second) }()
		if s.do("keep", path, func() error {
			if sp.f.by == byLink {
				return sp.dir.LinkOut(path, second)
			}
			return cloneFile(src, second)
		}) != nil {
			second = "" // too many links, or a disk of its own inside the space: read, and not kept
		}
	}
	if second != "" {
		if read, err = openFile(second); err != nil {
			return out, st, err
		}
		defer read.Close()
	}
	isClone := second != "" && sp.f.by == byClone
	unchanged := func(f *os.File) error {
		if now, err := lfsync.DataStatOf(f); err != nil || !now.SameFile(st) {
			return errors.Join(err, changed())
		}
		return nil
	}
	if isClone { // taken while the file was at st
		if err := unchanged(src); err != nil {
			return out, st, err
		}
	}
	pieces, err := hashFile(ctx, read, st.Size, s.o.Read)
	if err == nil && !isClone {
		err = unchanged(read)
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
	if isClone && !exists(sp.f.kept(id)) {
		s.shares(sp.f, st.Size)
	}
	return out, st, s.do("keep", path, func() error { return os.Rename(second, sp.f.shelf(id)) })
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
	if st.Size == file.Size && (f.by != byLink || msOf(st.Mtim.Nano()) == file.MtimeMs) {
		return true, nil
	}
	return s.verify(ctx, f, id)
}

// hasOld reports whether this device has the bytes of a file that the version here, set, has too: kept, or in place as that
// version left them. The records alone are no proof of it (data.md §5.3): a program can have written the file since, and a link
// with it, or deleted it.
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
	got, err := contentOf(ctx, p)
	if err != nil || got == id {
		return err == nil, err
	}
	s.ledger.Lock()
	defer s.ledger.Unlock()
	if now, err := lstat(p); err != nil || now.Ino != st.Ino {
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
	if err := unix.Fsync(int(f.Fd())); err != nil {
		return err
	}
	s.ledger.Lock() // a clean-up removes what nothing names
	defer s.ledger.Unlock()
	s.mu.Lock()
	s.texts[id] = s.now()
	s.mu.Unlock()
	return s.do("manifest", id, func() error {
		if err := os.Rename(f.Name(), s.manifest(id)); err != nil {
			return err
		}
		return syncPath(s.manifests, unix.Fsync)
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
	f, err := os.Open(s.manifest(set.ManifestID))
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
	f    *os.File // cur's bytes, once a piece of it was asked for
	kept bool     // f is the kept file, not the one in place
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
	if r.f != nil {
		r.f.Close()
		r.f = nil
	}
}

func (r *source) Close() error {
	r.done()
	r.stop()
	r.sp.Close()
	return nil
}

func (r *source) Manifest(w io.Writer) error {
	f, err := os.Open(r.s.manifest(r.set.ManifestID))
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
	if r.f == nil {
		f, err := openFile(r.sp.f.kept(r.cur.ContentID()))
		if r.kept = err == nil; !r.kept {
			f, _, err = r.sp.dir.Open(r.set.FilePath(r.cur.Path))
		}
		if err != nil {
			return nil, changed()
		}
		r.f = f
	}
	if r.buf == nil {
		r.buf = make([]byte, contract.WorkerChunkBytes)
	}
	want := r.cur.Pieces[n]
	buf := r.buf[:want.Size]
	hash, isHole, err := readPiece(r.f, n*contract.DataPieceSize(r.cur.Size, 0), buf)
	if (err != nil || hash != want.SHA256) && r.kept {
		// The kept file is damaged, or was a link to one that a program wrote since. The one in place can still be whole.
		r.done()
		if ok, verr := r.s.verify(ctx, r.sp.f, r.cur.ContentID()); !ok && verr == nil {
			return r.piece(ctx, n)
		}
		return nil, cmp.Or(err, changed())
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
