// Package data finds the big files of a space (contracts/data.md) and keeps what this device knows of its copies: which
// version each one is, what changed since, and what the record keeper has not heard yet. Package disk has their bytes.
// Not switched on: only tests call it.
package data

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Options are what a Layer needs.
type Options struct {
	// StateDir holds the records, in data.db.
	StateDir string
	// Self is this device's id.
	Self func() string
	Role contract.DeviceKind
	Use  contract.DataUse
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

	// sets and steps are what the database has, by space and path.
	mu    sync.Mutex
	sets  map[string]map[string]*set
	steps map[string]map[string]contract.DataStep
}

// Open opens the records, which one process at a time may have.
func Open(o Options) (*Layer, error) {
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if err := os.MkdirAll(o.StateDir, 0o700); err != nil {
		return nil, err
	}
	db, err := bolt.Open(filepath.Join(o.StateDir, "data.db"), 0o600, &bolt.Options{Timeout: time.Second})
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, contract.NewError(contract.CodeInvalidState, "the database of the big files is in use by another process")
	}
	if err != nil {
		return nil, err
	}
	l := &Layer{o: o, db: db, packMin: contract.DataPackMinFiles, seen: map[string]*sight{}, sets: map[string]map[string]*set{},
		steps: map[string]map[string]contract.DataStep{}}
	if err := l.load(); err != nil {
		db.Close()
		return nil, err
	}
	return l, nil
}

// Close closes the records.
func (l *Layer) Close() error { return l.db.Close() }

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
			// Another data set is at the new path. What is here is new there, and waits until that one is placed.
			n.anew(c.Path, l.o.Self())
			n.Behind = true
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
			return r.save(c.Path, nil)
		}
		return r.save(c.Path, &n)
	})
}
