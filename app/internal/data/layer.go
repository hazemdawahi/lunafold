// Package data finds the big files of a space (contracts/data.md) and keeps what this device knows of its copies: which
// version each one is, what changed since, and what the record keeper has not heard yet. Package disk has their bytes.
package data

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Options are what a Layer needs.
type Options struct {
	// StateDir holds the records, in data.db.
	StateDir string
	// Self is this device's id, "" until it is known. Another id than the records have means another tree (data.md §4.3).
	Self func() string
	// Known reports a path whose index entry says data (contract.SyncerData): once data, always data. nil: none.
	Known func(spaceID, path string) bool
	Role  contract.DeviceKind
	Use   contract.DataUse
	// Settle takes the place of dataSettleMs in an end to end test. 0: that counts.
	Settle time.Duration
	// Clock is the real one when nil.
	Clock  contract.Clock
	Logger *slog.Logger
}

// Layer finds the changes of this device's data sets and holds its records of them. It is safe for concurrent use.
type Layer struct {
	o  Options
	db *bolt.DB
	// packMin is dataPackMinFiles; tests take less.
	packMin int

	// looking is held by a look: one at a time, so one file is read after another. seen has what the last look at a space
	// saw of the files that were not settled.
	looking sync.Mutex
	seen    map[string]*sight

	// sets, steps and let are what the database has, by space and path.
	mu    sync.Mutex
	sets  map[string]map[string]*set
	steps map[string]map[string]contract.DataStep
	let   map[string]map[string]letGo
	// touched are the paths, by space, whose records something else than a look changed: the next look goes there, wherever else.
	touched map[string][]string
}

// touch notes such paths. l.mu is held.
func (l *Layer) touch(spaceID string, paths ...string) {
	for _, p := range paths {
		if p != "" {
			l.touched[spaceID] = append(l.touched[spaceID], p)
		}
	}
}

// Open opens the records, which one process at a time may have. A file that is broken is put aside, and new ones begin: the next look
// finds what is here again.
func Open(o Options) (*Layer, error) {
	if o.Settle == 0 {
		o.Settle = contract.DataSettleMs * time.Millisecond
	}
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if err := os.MkdirAll(o.StateDir, 0o700); err != nil {
		return nil, err
	}
	file := filepath.Join(o.StateDir, "data.db")
	l, err := open(o, file)
	if !errors.Is(err, errBroken) {
		return l, err
	}
	if err := os.Rename(file, file+".broken"); err != nil {
		return nil, err
	}
	o.Logger.Warn("the records of the big files were broken: new ones begin, and the old file is data.db.broken", "err", err)
	return open(o, file)
}

// errBroken: the database cannot read its own file. A full disk, a missing right or another process that has the file is not that.
var errBroken = errors.New("the records of the big files are broken")

func open(o Options, file string) (l *Layer, err error) {
	var f *os.File
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true)) // a file that was cut off is mapped beyond its end
	defer func() {
		if p := recover(); p != nil {
			l, err = nil, fmt.Errorf("%w: %v", errBroken, p)
		}
		if err != nil && f != nil {
			f.Close() // after a panic nobody else does, and a PC renames no open file
		}
	}()
	db, err := bolt.Open(file, 0o600, &bolt.Options{Timeout: time.Second, OpenFile: func(name string, flag int, perm os.FileMode) (_ *os.File, err error) {
		f, err = os.OpenFile(name, flag, perm)
		return f, err
	}})
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, contract.NewError(contract.CodeInvalidState, "the database of the big files is in use by another process")
	}
	if err != nil {
		st, _ := os.Stat(file)
		if errors.Is(err, bolt.ErrInvalid) || errors.Is(err, bolt.ErrVersionMismatch) || errors.Is(err, bolt.ErrChecksum) ||
			st != nil && st.Size() > 0 && st.Size() < 2*int64(os.Getpagesize()) { // its first two pages say what it is
			err = fmt.Errorf("%w: %w", errBroken, err)
		}
		return nil, err
	}
	l = &Layer{o: o, db: db, packMin: contract.DataPackMinFiles, seen: map[string]*sight{}, sets: map[string]map[string]*set{},
		steps: map[string]map[string]contract.DataStep{}, let: map[string]map[string]letGo{}, touched: map[string][]string{}}
	if err := l.load(); err != nil {
		db.Close()
		return nil, fmt.Errorf("%w: %w", errBroken, err)
	}
	return l, nil
}

// Close closes the records.
func (l *Layer) Close() error { return l.db.Close() }

// Now is the time that the versions here have (DataSet.ChangedAt).
func (l *Layer) Now() time.Time { return l.o.Clock.Now() }

// Answer closes a change of a Look. now is the record as its keeper has it after c, also when c met a conflict, and the zero
// value when there is none. An answer can be late or lost: a change is said until one comes, and an answer that something
// here overtook changes nothing.
func (l *Layer) Answer(c contract.DataChange, now contract.DataSet) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.sets[c.SpaceID][c.Path]
	if s == nil || c.Op == contract.DataMove && (s.Op != contract.DataMove || s.From != c.From) || c.Op == contract.DataDelete && !s.gone() {
		return nil
	}
	n := *s
	took := now.ManifestID == c.ManifestID && now.DeletedAt == nil
	if !took {
		l.touch(c.SpaceID, c.Path, c.From)
	}
	return l.change(c.SpaceID, func(r *records) error {
		switch {
		case c.Op == contract.DataPut && !took && !n.cameFrom(now):
			n.Behind = true
		case c.Op == contract.DataPut:
			// It has this version, or one that was here and whose answer was lost. What is newer is said on top of it.
			whole := n.Next != nil && !n.Part && n.Next.ManifestID == now.ManifestID
			n.Here, n.Was, n.Said, n.Behind = &now, nil, nil, false
			if whole {
				n.Next = nil
				if err := r.settled(c.Path); err != nil {
					return err
				}
			}
		case c.Op == contract.DataMove && took:
			n.Here, n.Op, n.From = &now, "", ""
		case c.Op == contract.DataMove:
			// What is here is new at the new path. It waits until the data set there is placed, and for none when that is an
			// ordinary file (data-moves.md §4.5).
			n.anew(c.Path, l.o.Self(), l.o.Clock.Now())
			n.Behind = now.Version > 0 && now.Entry == nil
			if err := r.settled(c.Path); err != nil {
				return err
			}
		case c.Op == contract.DataDelete && now.Version != c.Base && n.cameFrom(now):
			n.Here, n.Said = &now, nil // it was said of an older version: once more
		case c.Op == contract.DataDelete && n.Here != nil && n.Next == nil && now.Version > 0 && now.DeletedAt == nil:
			// The others keep theirs. A training that clears its results and runs again goes on from them.
			n = set{Kind: n.Kind, Was: n.Here}
			if err := r.forget(c.Path); err != nil {
				return err
			}
		default:
			if err := r.forget(c.Path); err != nil {
				return err
			}
			if n.Again {
				return r.save(c.Path, &set{Kind: n.Kind, Again: true})
			}
			return r.save(c.Path, l.past(c.SpaceID, c.Path, c.Kind))
		}
		return r.save(c.Path, &n)
	})
}

// Older closes a put that the record keeper answered with "older" (contracts/data-moves.md §3.2): the file here is an older one of
// the same file. It counts as the version here from now on, without a number, so what comes takes its place without a conflict copy.
func (l *Layer) Older(c contract.DataChange, now contract.DataSet) error {
	l.mu.Lock()
	s := l.sets[c.SpaceID][c.Path]
	if s == nil || s.Here != nil || s.Next == nil || s.Part || s.Next.ManifestID != c.ManifestID {
		l.mu.Unlock()
		return l.Answer(c, now) // it is another one by now
	}
	defer l.mu.Unlock()
	l.touch(c.SpaceID, c.Path)
	return l.change(c.SpaceID, func(r *records) error {
		return errors.Join(r.settled(c.Path), r.save(c.Path, &set{Kind: s.Kind, Here: s.Next}))
	})
}

// letGo is a file that the file sync took back, until another data set is at its path.
type letGo struct {
	// Stat is the file as the version here left it, the zero value when none was here.
	Stat contract.DataStat `json:"stat"`
	// Set is the version that was here, until the next look put it into the trash.
	Set *contract.DataSet `json:"set,omitempty"`
	// Pack is the pack in which the file was, or the one of its folder, until a version of that one is without it.
	Pack string `json:"pack,omitempty"`
}

// Release ends what the records have of the file at a space path, which the file sync has from now on (data-moves.md §4.5). was is
// the file as the version here left it, the zero value when there was none. It can be asked again, also after a crash. The line
// of a file in a pack goes with the pack's next version, where a file that is gone counts. locked while a step has the path, and
// conflict when the version here is newer than ended.
func (l *Layer) Release(_ context.Context, spaceID, path string, ended int64) (was contract.DataStat, err error) {
	st, at, ok := l.Stat(spaceID, path)
	l.mu.Lock()
	defer l.mu.Unlock()
	if stepAt(l.steps[spaceID], path) {
		return was, contract.NewError(contract.CodeLocked, "the file is being placed")
	}
	s := l.sets[spaceID][path]
	if s != nil && (s.Kind != contract.DataFileSet || s.empty() && s.Was == nil) {
		s = nil // a pack, or what past left
	}
	if s != nil && s.Here != nil && s.Here.DeletedAt == nil && s.Here.Version > ended {
		return was, contract.NewError(contract.CodeConflict, "there is a newer version of the big file here")
	}
	if s == nil && l.packOf(spaceID, path) == "" {
		return l.let[spaceID][path].Stat, nil
	}
	let := letGo{Pack: l.packOf(spaceID, path)}
	if ok && (at == path || at == let.Pack) {
		let.Stat = st
	}
	for dir := path; let.Pack == "" && dir != ""; { // the pack of its folder can have a line of it as well
		if dir = dir[:max(0, strings.LastIndexByte(dir, '/'))]; l.sets[spaceID][dir].isPack() {
			let.Pack = dir
		}
	}
	if s != nil && s.Here != nil && !s.gone() {
		here := *s.Here
		here.Path, let.Set = path, &here
	}
	l.touch(spaceID, path, let.Pack)
	return let.Stat, l.change(spaceID, func(r *records) error {
		if s != nil {
			if err := errors.Join(r.forget(path), r.save(path, nil)); err != nil {
				return err
			}
		}
		return errors.Join(r.files.Delete([]byte(path)), r.before.Delete([]byte(path)), r.letGo(path, &let))
	})
}

// packOf is the pack that the records have the file at a path in, "" for none. l.mu is held.
func (l *Layer) packOf(spaceID, path string) (pack string) {
	_ = l.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte(spaceID)); b != nil {
			if set, _, _, ok := unpackFile(path, b.Bucket([]byte("files")).Get([]byte(path))); ok && set != path {
				pack = set
			}
		}
		return nil
	})
	return pack
}
