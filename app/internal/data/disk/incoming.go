package disk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash/maphash"
	"io"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// coming is a version on its way (data.md §5.3). While its row is there the version keeps what came of it, and its room for a
// day after it brought something.
type coming struct {
	Set    contract.DataSet `json:"set"`
	Folder string           `json:"folder"` // the data folder it comes to
	// Base is the manifest of the version that was here when it started: what is the same there is not fetched.
	Base string `json:"base,omitempty"`
	// Pieces are counted from the first on: each is here, checked and on disk.
	Pieces int64 `json:"pieces"`
	// Left is the room promised to what is still to come, and At when something came last.
	Left  int64 `json:"left"`
	At    int64 `json:"at"`
	Whole bool  `json:"whole,omitempty"`
}

// sink takes a version (contract.DataSink). It walks the manifest once: Next goes ahead of Take, and all before the oldest
// piece that is still asked for is here.
type sink struct {
	s   *Store
	key string
	set contract.DataSet
	sp  *space
	ran bool // a command ran when its room was counted: what lies in the places of its files counts as missing

	mu     sync.Mutex // Sink takes a version away from an older sink of it
	closed bool
	row    coming
	next   func() (change, error, bool)
	stop   func()
	at     int64 // the number of the next piece of the walk
	end    bool  // the walk is through
	file   *arrival
	pieces []contract.Chunk    // of file
	n      int64               // the next piece of file
	files  map[string]*arrival // being written, by content id
	asked  []ask
	out    int64 // the room that the pieces asked for take
	bytes  int64 // taken and not yet counted, in count pieces
	count  int64
	grown  int64               // the room that the disk gave since the last count
	wrote  map[string]struct{} // to flush before they count
	buf    []byte
}

// arrival is a file on its way.
type arrival struct {
	id    string
	size  int64
	mtime time.Time
	f     *os.File // from its first piece to its last: thousands of small files can be on their way
	found bool     // an earlier try left it: more of it may be here than was counted
	sure  bool     // what was counted of it needs no second look (folder.sure)
	end   int64    // how far the file goes: to its end at once, but piece by piece where the disk has no holes
	asked int      // pieces asked for and not here yet
	all   bool     // no more of its pieces will be asked for
}

type ask struct {
	n     int64
	piece contract.Chunk
	off   int64
	to    *arrival
}

// Sink implements contract.DataStore. A sink of the same version that is still open, such as one whose connection is lost and
// does not know it yet, ends: the new one goes on where it was.
func (s *Store) Sink(ctx context.Context, t contract.DataTransfer) (_ contract.DataSink, err error) {
	defer full(&err)
	if err := t.Set.Check(); err != nil {
		return nil, err
	}
	if t.Set.DeletedAt != nil {
		return nil, contract.NewError(contract.CodeInvalidRequest, "a deleted version has no bytes")
	}
	if h := s.here(t.Set.SpaceID, t.Set.Path); h != nil && h.Version > t.Set.Version {
		return nil, contract.NewError(contract.CodeConflict, "this device has a newer version")
	}
	sp, err := s.space(t.Set.SpaceID)
	if err != nil {
		return nil, err
	}
	if err := s.canHold(sp.f, t.Set); err != nil {
		sp.Close()
		return nil, err
	}
	k := &sink{s: s, key: wayKey(t.Set.SpaceID, t.Set.Path), set: t.Set, sp: sp}
	s.mu.Lock()
	older := s.sinks[k.key]
	s.sinks[k.key] = k
	s.mu.Unlock()
	if older != nil {
		_ = older.Close()
	}
	if exists(s.manifest(t.Set.ManifestID)) {
		k.mu.Lock()
		if err = takenOver(); !k.closed { // else a newer one works on the same row and files by now
			err = k.start(ctx)
		}
		k.mu.Unlock()
	}
	if err != nil {
		_ = k.Close()
		return nil, err
	}
	return k, nil
}

func (k *sink) NeedsManifest() bool { return k.next == nil }

// TakeManifest reads the text without the lock: a sender can take its time, and whoever gives the version up or brings a newer
// one does not wait for it.
func (k *sink) TakeManifest(ctx context.Context, r io.Reader) (err error) {
	defer full(&err)
	if err := k.s.putManifest(func(w io.Writer) (string, error) {
		m, err := contract.ReadDataManifest(io.TeeReader(whileOpen{k, r}, w), k.set, func(contract.DataFile) error { return ctx.Err() })
		return m.ID, err
	}); err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return takenOver()
	}
	return k.start(ctx)
}

// whileOpen is a reader that ends with its sink.
type whileOpen struct {
	k *sink
	r io.Reader
}

func (o whileOpen) Read(p []byte) (int, error) {
	o.k.mu.Lock()
	closed := o.k.closed
	o.k.mu.Unlock()
	if closed {
		return 0, takenOver()
	}
	return o.r.Read(p)
}

func (k *sink) partial(contentID string) string {
	return filepath.Join(k.sp.f.coming(k.key), contentID)
}

func takenOver() error {
	return contract.NewError(contract.CodeInvalidState, "another transfer took this version over")
}

// start holds the version against this device's rules, looks at what is here already, takes the room for the rest, and begins the
// walk. k.mu is held.
func (k *sink) start(ctx context.Context) (err error) {
	s, f := k.s, k.sp.f
	here := s.here(k.set.SpaceID, k.set.Path)
	base := ""
	if here != nil {
		base = here.ManifestID
	}
	last := ""
	for c, err := range s.changes(here, &k.set) {
		if err == nil && c.new != nil && !c.kept() {
			if dir := dirOf(c.path); dir != last { // all that is in a folder comes one after another
				last, err = dir, k.sp.linked(c.path)
			}
			if err == nil {
				err = s.takes(ctx, k.sp, c.path, c.new.Size)
			}
		}
		if err != nil {
			return err
		}
	}
	if err := k.apart(ctx, here); err != nil {
		return err
	}
	// The row comes first: from then on the trash gives nothing away that this version counts on.
	row, had, err := k.begin(base)
	if err != nil {
		return err
	}
	k.ran = s.runs(k.sp.id, k.set.Path)
	left, files, err := k.missing(ctx, here, row.Pieces)
	s.ledger.Lock()
	defer s.ledger.Unlock()
	if err == nil {
		var there bool
		if _, there, err = load[coming](s, onItsWay, k.key); err == nil && !there {
			err = takenOver() // somebody gave it up meanwhile, and what it counts is gone
		}
	}
	if err == nil {
		err = s.promise(ctx, f, k.key, left)
	}
	if err == nil && files > 0 {
		if f.by == byClone {
			files *= 2 // the one that is kept, and the one in place
		}
		var names int64
		if names, err = s.names(f.path); err == nil && names < files {
			err = noRoom()
		}
	}
	if err != nil {
		if !had {
			err = errors.Join(err, s.forget(k.key))
		}
		return err
	}
	row.Left, row.At = left, s.now()
	if err := s.save(onItsWay, map[string]any{k.key: row}); err != nil {
		return err
	}
	if err := os.MkdirAll(k.partial(""), 0o700); err != nil {
		return err
	}
	k.row = row
	k.files, k.wrote = map[string]*arrival{}, map[string]struct{}{}
	k.next, k.stop = iter.Pull2(s.changes(here, &k.set))
	return nil
}

// begin saves the row of the version: the one it had, or a new one in place of an older version's, whose bytes and room are free
// for this one then. had: there was one.
func (k *sink) begin(base string) (row coming, had bool, err error) {
	s, f := k.s, k.sp.f
	s.ledger.Lock()
	defer s.ledger.Unlock()
	if row, had, err = load[coming](s, onItsWay, k.key); err != nil {
		return row, had, err
	}
	if had && row.Set.Version > k.set.Version {
		return row, had, contract.NewError(contract.CodeConflict, "a newer version is on its way")
	}
	if !had || row.Set.ManifestID != k.set.ManifestID || row.Folder != f.path || row.Base != base {
		row = coming{Folder: f.path, Base: base, At: s.now()}
	}
	row.Set, row.Whole = k.set, false
	return row, had, s.save(onItsWay, map[string]any{k.key: row})
}

// missing is the room that what is not here will take, and in how many files. counted is the number of pieces that an earlier try
// counted: they are here only as long as their file is.
func (k *sink) missing(ctx context.Context, here *contract.DataSet, counted int64) (left, files int64, err error) {
	at := int64(0)
	for c, err := range k.s.changes(here, &k.set) {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return 0, 0, err
		}
		if c.new == nil {
			continue
		}
		id := c.new.ContentID()
		ok := c.new.Size == 0 || exists(k.sp.f.kept(id))
		if c.kept() { // a kept file is not enough: where the disk has links a program can have written into it
			if ok, err = k.s.hasOld(ctx, k.sp, k.set.Path, c.path, *c.new); err != nil {
				return 0, 0, err
			}
		}
		if !ok {
			cur, _ := k.likely(c, id)
			ok = cur != none // when it turns out to be another one, inPlace adds its room
		}
		if !ok {
			files++
			left += k.need(*c.new, id, at, counted)
		}
		at += int64(len(c.new.Pieces))
	}
	return left, files, nil
}

// need is the room that a file will take, less what an earlier try left of it. at is the number of its first piece.
func (k *sink) need(file contract.DataFile, id string, at, counted int64) int64 {
	f, half := k.sp.f, int64(0)
	if at < counted || !f.holes {
		if st, err := lstat(k.partial(id)); err == nil && st.size <= file.Size {
			half = st.size
		}
	}
	need := file.Size - half
	if f.holes {
		need = 0
		for n, p := range file.Pieces {
			if p.SHA256 != zeros && (at+int64(n) >= counted || half != file.Size) {
				need += p.Size
			}
		}
	}
	return f.room(need)
}

func (k *sink) Next(ctx context.Context) (from int64, pieces []contract.Chunk, err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	defer full(&err)
	if k.closed || k.next == nil {
		return 0, nil, takenOver()
	}
	size := int64(0)
	for !k.end && int64(len(pieces)) < k.s.batchPieces {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		if k.file == nil {
			skipped, err := k.nextFile(ctx)
			if err != nil {
				return 0, nil, err
			}
			if skipped && len(pieces) > 0 {
				break // a batch is one run of numbers
			}
			continue
		}
		p, off := k.pieces[k.n], k.n*contract.WorkerChunkBytes
		if len(pieces) > 0 && size+p.Size > k.s.batchBytes {
			break
		}
		here, err := k.pieceHere(ctx, p, off)
		if err != nil {
			return 0, nil, err
		}
		if !here {
			if len(pieces) == 0 {
				from = k.at
			}
			pieces, size = append(pieces, p), size+p.Size
			k.asked = append(k.asked, ask{n: k.at, piece: p, off: off, to: k.file})
			k.file.asked++
			k.out += k.sp.f.room(p.Size)
		}
		k.at++
		if k.n++; k.n == int64(len(k.pieces)) {
			a := k.file
			a.all, k.file = true, nil
			if err := k.land(a); err != nil {
				return 0, nil, err
			}
		}
		if here && len(pieces) > 0 {
			break
		}
	}
	if len(pieces) == 0 {
		return 0, nil, nil
	}
	// Other programs share the disk, and more can be missing than was counted when the room was promised.
	return from, pieces, k.s.stillFits(ctx, k.sp.f, max(k.row.Left-k.grown, k.out)-k.ahead())
}

// ahead is the room that the open files on their way have beyond their size. Windows gives a file that grows more than it asks for,
// many megabytes of it, and takes the rest back when the file is closed: what still comes needs no other room for these bytes.
func (k *sink) ahead() (bytes int64) {
	if k.sp.f.holes {
		return 0 // a file has its whole size from its first piece on
	}
	for id, a := range k.files {
		if a.f == nil {
			continue
		}
		if st, err := lstat(k.partial(id)); err == nil {
			bytes += max(st.took-k.sp.f.room(st.size), 0)
		}
	}
	return bytes
}

// nextFile goes to the next file of the walk. One that is here whole is stepped over.
func (k *sink) nextFile(ctx context.Context) (skipped bool, err error) {
	c, err, ok := k.next()
	if err != nil {
		return false, err
	}
	if !ok {
		k.end = true
		return false, nil
	}
	if c.new == nil {
		return false, nil
	}
	id, count := c.new.ContentID(), int64(len(c.new.Pieces))
	here := c.new.Size == 0 || k.files[id] != nil
	if !here && c.kept() {
		here, err = k.s.hasOld(ctx, k.sp, k.set.Path, c.path, *c.new)
	}
	if !here && err == nil {
		here, err = k.keptHere(ctx, *c.new, id, k.at+count <= k.row.Pieces)
	}
	if !here && err == nil {
		here, err = k.inPlace(ctx, c, id)
	}
	if err != nil {
		return false, err
	}
	if here {
		k.at += count
		return count > 0, nil
	}
	p := k.partial(id)
	st, err := lstat(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	a := &arrival{id: id, size: c.new.Size, mtime: time.UnixMilli(c.new.MtimeMs)}
	if a.found = err == nil && (st.size == a.size || !k.sp.f.holes && st.size < a.size); a.found {
		a.end = st.size
		k.s.mu.Lock()
		a.sure = k.sp.f.sure[p]
		k.s.mu.Unlock()
	}
	if !a.found || k.at+count <= k.row.Pieces {
		k.row.Pieces = min(k.row.Pieces, k.at) // what was counted of it is not here
	}
	k.files[id], k.file, k.pieces, k.n = a, a, c.new.Pieces, 0
	return false, nil
}

// open opens a file on its way. It has its whole size from the first piece on, and holes for what is missing; where the disk has
// none it grows with its pieces, or the first one would take the room of all.
func (k *sink) open(a *arrival) error {
	if a.f != nil {
		return nil
	}
	p := k.partial(a.id)
	k.wrote[p] = struct{}{}
	return k.s.do("open", p, func() (err error) {
		if a.found {
			a.f, err = os.OpenFile(p, os.O_RDWR, 0)
			return err
		}
		// One that is left with another size starts anew. A file with no room for a hole gets its size with its one piece.
		k.s.mu.Lock()
		delete(k.sp.f.sure, p)
		k.s.mu.Unlock()
		a.f, err = os.OpenFile(p, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
		if err == nil && a.size >= contract.WorkerChunkBytes && k.sp.f.holes {
			if err = a.f.Truncate(a.size); err == nil {
				a.end = a.size
			}
		}
		return err
	})
}

// keptHere looks for a file's bytes among the kept ones. What was not counted before is read again: a crash may have come
// before it was on disk, and a program may have written into a link.
func (k *sink) keptHere(ctx context.Context, file contract.DataFile, id string, counted bool) (bool, error) {
	p := k.sp.f.kept(id)
	if !exists(p) {
		return false, nil
	}
	if counted {
		return true, nil
	}
	good, err := k.s.verify(ctx, k.sp.f, id)
	if good {
		k.wrote[p] = struct{}{}
	} else {
		k.row.Left += k.sp.f.room(file.Size)
	}
	return good, err
}

// likely is the file in the place of c where it can have the bytes that come. It is asked where a disk keeps no second copy, and
// none: nothing of that size is there, or it is known to have other bytes. sure: it was read already and has them. While a command
// runs nothing is opened to find out, and the file comes: a second start waits for no more than the first command.
func (k *sink) likely(c change, id string) (cur contract.DataStat, sure bool) {
	if k.sp.f.by != byMove || k.s.runs(k.sp.id, c.path) {
		return none, false
	}
	cur, err := k.sp.dir.Stat(c.path)
	if err != nil || cur.Size != c.new.Size {
		return none, false
	}
	if k.sp.f.folds { // one with another spelling makes way for the new name
		if name, err := k.sp.dir.Spelling(c.path); err != nil || name != c.path {
			return none, false
		}
	}
	same, read := k.s.saw(k.key, c.path, cur, id)
	if !read && c.old != nil && !c.kept() { // as the version here left it, it has that one's bytes
		rec, owner, ok := k.s.o.Records.Stat(k.sp.id, c.path)
		read = ok && owner == k.set.Path && cur.SameFile(rec)
	}
	if read && !same {
		return none, false
	}
	return cur, read
}

// inPlace reports whether the file in the place of c has the bytes that come. It is read up to the first piece that is another
// one. What cannot be read now comes.
func (k *sink) inPlace(ctx context.Context, c change, id string) (bool, error) {
	cur, sure := k.likely(c, id)
	if cur == none || sure {
		return sure, nil
	}
	f := k.s.ofSpace(k.sp, c.path)
	defer f.Close()
	f.want = &cur
	if k.buf == nil {
		k.buf = make([]byte, contract.WorkerChunkBytes)
	}
	same := true
	var err error
	for n := 0; same && err == nil && n < len(c.new.Pieces); n++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		p, hash := c.new.Pieces[n], ""
		if hash, _, err = f.piece(int64(n)*contract.WorkerChunkBytes, k.buf[:p.Size]); err == nil && k.s.o.Read != nil {
			k.s.o.Read(p.Size)
		}
		same = hash == p.SHA256
	}
	if err == nil {
		err = f.still(cur)
	}
	if err == nil {
		k.s.sees(k.key, c.path, cur, id, same)
	}
	if same = same && err == nil; !same && !k.ran {
		k.row.Left += k.need(*c.new, id, k.at, k.row.Pieces)
	}
	return same, nil
}

// seenFile is a file of a space that was read: where, as it was then, and the content that it was held against.
type seenFile struct {
	path string
	st   contract.DataStat
	id   string
}

var seenSeed = maphash.MakeSeed()

// sees notes that the file cur at p was read for the version on its way at key, and whether it has the content id.
func (s *Store) sees(key, p string, cur contract.DataStat, id string, same bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen[key] == nil {
		s.seen[key] = map[uint64]bool{}
	}
	s.seen[key][maphash.Comparable(seenSeed, seenFile{p, cur, id})] = same
}

// saw is what sees noted.
func (s *Store) saw(key, p string, cur contract.DataStat, id string) (same, read bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	same, read = s.seen[key][maphash.Comparable(seenSeed, seenFile{p, cur, id})]
	return same, read
}

// pieceHere reports a piece that need not come: zeros, one that is counted, and one that a crash left uncounted. A counted one is
// read once more when an earlier process wrote it, or the drive was away: many drives say too early that a piece is on disk.
func (k *sink) pieceHere(ctx context.Context, p contract.Chunk, off int64) (bool, error) {
	a, counted := k.file, k.at < k.row.Pieces
	switch {
	case p.SHA256 == zeros:
		return true, k.grow(ctx, a, off+p.Size)
	case !a.found || off+p.Size > a.end:
	case counted && a.sure:
		return true, nil
	default:
		if err := k.open(a); err != nil {
			return false, err
		}
		if hole(a.f, off, p.Size) {
			if counted {
				k.row.Left += p.Size
			}
			break
		}
		if k.buf == nil {
			k.buf = make([]byte, contract.WorkerChunkBytes)
		}
		if hash, _, err := readPiece(a.f, off, k.buf[:p.Size]); err != nil || hash == p.SHA256 {
			return err == nil, err
		}
	}
	k.row.Pieces = min(k.row.Pieces, k.at)
	return false, nil
}

// grow writes the zeros of a file up to end where the disk has no holes: there they take room like other bytes.
func (k *sink) grow(ctx context.Context, a *arrival, end int64) error {
	more := end - a.end
	if k.sp.f.holes || more <= 0 {
		return nil
	}
	if err := k.s.stillFits(ctx, k.sp.f, k.out+more-k.ahead()); err != nil {
		return err
	}
	if err := k.open(a); err != nil {
		return err
	}
	k.wrote[k.partial(a.id)] = struct{}{}
	a.end, k.grown = end, k.grown+more
	return k.s.do("write", a.id, func() error { return a.f.Truncate(end) })
}

func (k *sink) Take(ctx context.Context, piece []byte) (err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	defer full(&err)
	if k.closed {
		return takenOver()
	}
	if len(k.asked) == 0 {
		return contract.NewError(contract.CodeInvalidRequest, "nobody asked for this piece")
	}
	a := k.asked[0]
	if sum := sha256.Sum256(piece); int64(len(piece)) != a.piece.Size || hex.EncodeToString(sum[:]) != a.piece.SHA256 {
		return contract.NewError(contract.CodeDigestMismatch, "the piece is not the one that was asked for")
	}
	if err := k.open(a.to); err != nil {
		return err
	}
	if err := k.s.do("write", a.to.id, func() error {
		_, err := a.to.f.WriteAt(piece, a.off)
		return err
	}); err != nil {
		return err
	}
	k.wrote[k.partial(a.to.id)] = struct{}{}
	k.asked = k.asked[1:]
	k.out -= k.sp.f.room(a.piece.Size)
	k.bytes += a.piece.Size
	k.count++
	if k.sp.f.holes {
		k.grown += a.piece.Size
	} else if more := a.off + a.piece.Size - a.to.end; more > 0 {
		a.to.end, k.grown = a.to.end+more, k.grown+more
	}
	a.to.asked--
	if err := k.land(a.to); err != nil {
		return err
	}
	if k.bytes >= k.s.batchBytes || k.count >= k.s.batchPieces {
		return k.settle()
	}
	return nil
}

// land moves a file whose pieces are all here to the kept ones.
func (k *sink) land(a *arrival) error {
	if !a.all || a.asked > 0 {
		return nil
	}
	if err := k.open(a); err != nil { // nothing but holes
		return err
	}
	if st, err := a.f.Stat(); err != nil || st.Size() != a.size {
		return errors.Join(err, contract.NewError(contract.CodeDigestMismatch, "a file on its way has another size"))
	}
	from, to := k.partial(a.id), k.sp.f.shelf(a.id)
	a.f.Close()
	// Another version can have the same bytes and be placed now: Linux finds no file to link while its name goes to a new one.
	k.s.ledger.Lock()
	defer k.s.ledger.Unlock()
	if err := k.s.do("land", to, func() error {
		// By its time a link is known to be as it was (Store.have).
		if k.sp.f.by == byLink {
			if err := os.Chtimes(from, a.mtime, a.mtime); err != nil {
				return err
			}
		}
		return rename(from, to)
	}); err != nil {
		return err
	}
	delete(k.files, a.id)
	delete(k.wrote, from)
	k.wrote[to], k.wrote[filepath.Dir(to)] = struct{}{}, struct{}{}
	return nil
}

// settle forces what came to disk, and counts it after that.
func (k *sink) settle() error {
	pieces := k.at
	if len(k.asked) > 0 {
		pieces = k.asked[0].n
	}
	whole := k.end && len(k.asked) == 0 && k.file == nil
	if pieces <= k.row.Pieces && k.bytes == 0 && k.grown == 0 && whole == k.row.Whole {
		return nil
	}
	for _, dir := range []string{"", "partial", "keep"} {
		k.wrote[filepath.Join(k.sp.f.path, dir)] = struct{}{}
	}
	k.wrote[k.partial("")] = struct{}{}
	if err := k.s.do("flush", "pieces", func() error { return flush(k.sp.f.path, slices.Collect(maps.Keys(k.wrote))) }); err != nil {
		return err
	}
	row := k.row
	row.Pieces, row.Left, row.Whole = max(pieces, row.Pieces), max(row.Left-k.grown, 0), whole
	if whole {
		row.Left = 0
	}
	if k.bytes > 0 {
		row.At = k.s.now()
	}
	if err := k.s.save(onItsWay, map[string]any{k.key: row}); err != nil {
		return err
	}
	if pieces >= k.row.Pieces { // this sink wrote or read all that is counted
		k.s.mu.Lock()
		for id := range k.files {
			k.sp.f.sure[k.partial(id)] = true
		}
		k.s.mu.Unlock()
	}
	k.row, k.bytes, k.count, k.grown = row, 0, 0, 0
	clear(k.wrote)
	if whole {
		_ = os.Remove(k.partial("")) // it is empty, unless an older version left something: Tidy sees to that
	}
	return nil
}

func (k *sink) Finish(context.Context) (err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	defer full(&err)
	if k.closed {
		return takenOver()
	}
	if !k.end || len(k.asked) > 0 {
		return contract.NewError(contract.CodeInvalidState, "pieces are missing")
	}
	return k.settle()
}

func (k *sink) Close() (err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	defer full(&err)
	if k.closed {
		return nil
	}
	k.closed = true
	if k.next != nil {
		err = k.settle()
		k.stop()
	}
	for _, a := range k.files {
		if a.f != nil {
			a.f.Close()
		}
	}
	k.sp.Close()
	k.s.mu.Lock()
	if k.s.sinks[k.key] == k {
		delete(k.s.sinks, k.key)
	}
	k.s.mu.Unlock()
	return err
}

// GiveUp forgets a version on its way that nobody wants any more, and frees its room.
func (s *Store) GiveUp(spaceID, path string) error {
	key := wayKey(spaceID, path)
	s.mu.Lock()
	k := s.sinks[key]
	s.mu.Unlock()
	if k != nil {
		_ = k.Close()
	}
	s.ledger.Lock()
	defer s.ledger.Unlock()
	if err := s.forget(key); err != nil {
		return err
	}
	return s.clean(context.Background(), nil)
}

// forget removes the rows of versions on their way.
func (s *Store) forget(keys ...string) error {
	rows := map[string]any{}
	s.mu.Lock()
	for _, key := range keys {
		rows[key] = nil
		delete(s.seen, key)
	}
	s.mu.Unlock()
	return s.save(onItsWay, rows)
}
