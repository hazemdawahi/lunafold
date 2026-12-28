package disk

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// reading is a file that is read piece by piece. On a Windows PC (Options.Runs) nobody can put another file in the place of one
// that is open here, and many trainings save in just that way. So there it is open for one piece at a time, and before and
// after each piece it has to be the same file (data.md §5.2).
type reading struct {
	open  func() (*os.File, contract.DataStat, error)
	stat  func() (contract.DataStat, error) // of the file by its path
	apart bool
	may   func() error       // asked before each piece where apart is set; nil: nothing speaks against it
	f     *os.File           // open for all of the pieces, without apart
	want  *contract.DataStat // with apart, what the first piece has to come from; nil: from any file
	seen  *lfsync.Seen       // with apart, the file as the first piece had it
}

// ofSpace reads the file at a path of a space. While a command runs in its project nothing is read: locked.
func (s *Store) ofSpace(sp *space, p string) *reading {
	return &reading{apart: s.o.Runs != nil,
		open: func() (*os.File, contract.DataStat, error) { return sp.dir.Open(p) },
		stat: func() (contract.DataStat, error) { return sp.dir.Stat(p) },
		may: func() error {
			if s.runs(sp.id, p) {
				return errLocked()
			}
			return nil
		}}
}

// ofOwn reads a file of the data folder. It can get a place in a space while it is read.
func (s *Store) ofOwn(p string) *reading {
	return &reading{apart: s.o.Runs != nil, open: func() (*os.File, contract.DataStat, error) {
		f, err := openFile(p)
		return f, none, err
	}}
}

// runs reports whether a command runs in the project of the file at a path (Options.Runs).
func (s *Store) runs(spaceID, p string) bool { return s.o.Runs != nil && s.o.Runs(spaceID, p) }

func (r *reading) Close() {
	if r.f != nil {
		r.f.Close()
		r.f = nil
	}
}

// with calls fn with the open file.
func (r *reading) with(fn func(f *os.File) error) (err error) {
	if !r.apart {
		if r.f == nil {
			if r.f, _, err = r.open(); err != nil {
				r.f = nil
				return err
			}
		}
		return fn(r.f)
	}
	if r.may != nil {
		if err := r.may(); err != nil {
			return err
		}
	}
	f, _, err := r.open()
	if err != nil {
		return err
	}
	defer f.Close()
	if err := r.same(f); err != nil {
		return err
	}
	if err := fn(f); err != nil {
		return err
	}
	return r.same(f)
}

// same is a conflict when f is not the file that the first piece was read from, or not the one at want.
func (r *reading) same(f *os.File) error {
	now, err := lfsync.SeenOf(f)
	if err != nil {
		return err
	}
	if r.seen == nil {
		if r.want != nil {
			if st, err := lfsync.DataStatOf(f); err != nil || !st.SameFile(*r.want) {
				return errors.Join(err, changed())
			}
		}
		r.seen = &now
	}
	if now != *r.seen {
		return changed()
	}
	return nil
}

// look describes the file, and the pieces come from this very one. A file that is not there is os.ErrNotExist.
func (r *reading) look() (st contract.DataStat, err error) {
	if !r.apart {
		if r.f, st, err = r.open(); err != nil {
			r.f = nil
		}
		return st, err
	}
	if err := r.may(); err != nil {
		return st, err
	}
	if st, err = r.stat(); err == nil && st == none {
		err = os.ErrNotExist
	}
	r.want = &st
	return st, err
}

// still is a conflict when the file that was read is no longer as at st. With apart each piece was looked at already.
func (r *reading) still(st contract.DataStat) error {
	if r.apart {
		return nil
	}
	return r.with(func(f *os.File) error {
		if now, err := lfsync.DataStatOf(f); err != nil || !now.SameFile(st) {
			return errors.Join(err, changed())
		}
		return nil
	})
}

// piece reads the piece at off into buf and returns its hash. A hole is not read, and buf is not filled then.
func (r *reading) piece(off int64, buf []byte) (hash string, isHole bool, err error) {
	err = r.with(func(f *os.File) error {
		hash, isHole, err = readPiece(f, off, buf)
		return err
	})
	return hash, isHole, err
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

// hash reads all of a file of size bytes in the pieces of data.md §3. said hears of each; nil: nobody.
func (r *reading) hash(ctx context.Context, size int64, said func(bytes int64)) ([]contract.Chunk, error) {
	buf := make([]byte, contract.DataPieceSize(size, 0))
	var out []contract.Chunk
	for n, off := int64(0), int64(0); off < size; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		k := contract.DataPieceSize(size, n)
		hash, _, err := r.piece(off, buf[:k])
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
