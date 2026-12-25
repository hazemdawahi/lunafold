// Package datasync is the loop that keeps big files the same on a user's devices (contracts/data-moves.md §9), one for a
// laptop and a machine. It looks what changed and tells the router, does the transfers that the router orders, and puts
// what came into place. It decides nothing about who gets what: the router does (data-moves.md §5).
//
// It knows its neighbours only by the interfaces of this file, so it builds on every system. real.go joins the real ones to
// them where they exist. Not switched on: nothing starts it yet.
package datasync

import (
	"context"
	"iter"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Hub is the router, as a device tells it things (data-moves.md §3.2 to §3.5). An error means that nobody knows whether it
// heard: the loop says the same again after dataRetryMs, or when the connection is back.
type Hub interface {
	// Say returns one answer for each change, in their order. There are at most dataSayMax of them.
	Say(ctx context.Context, changes []contract.DataChange) ([]contract.DataAnswer, error)
	Hold(ctx context.Context, h contract.DataHold) (contract.DataHoldResult, error)
	Report(ctx context.Context, r contract.DataReport) error
	Moved(ctx context.Context, m contract.DataMoved) error
}

// Look is what the loop needs of a look at a space (data.Look).
type Look struct {
	// Changes are all that the router has not answered yet, in the order in which they are said.
	Changes []contract.DataChange
	// Needed are the files that a session waits for. The loop only hands them on (Options of the loop).
	Needed []string
	// Waiting counts the files that changed and are not settled: the loop looks again after dataSettleMs when there are any.
	Waiting int
	// Ordinary are files of data sets that are ordinary files now, for whoever syncs those.
	Ordinary []string
}

// Layer finds the changes of this device and has its records (data.Layer). It is safe for concurrent use.
type Layer interface {
	Look(ctx context.Context, spaceID string) (Look, error)
	// Answer takes the record that the router has after change c, or refused it with (data.Layer.Answer).
	Answer(c contract.DataChange, now contract.DataSet) error
	Here(spaceID, path string) (contract.DataSet, bool)
	// Held are the data sets in place here, of all spaces.
	Held() iter.Seq[contract.DataSet]
}

// Store is this device's disk (data/disk.Store). It is safe for concurrent use.
type Store interface {
	contract.DataStore
	// Place puts whole versions in place, all or none: locked, invalid_state when something of them is missing.
	Place(ctx context.Context, sets ...contract.DataSet) error
	// Move and Drop follow a move and a delete of another device: locked.
	Move(ctx context.Context, set contract.DataSet, from string) error
	Drop(ctx context.Context, set contract.DataSet) error
	// GiveUp forgets what came of a version that nobody brings any more.
	GiveUp(spaceID, path string) error
	Tidy(ctx context.Context) error
	// Restore puts the newest version of set's path with set's manifest back out of the trash: not_found.
	Restore(ctx context.Context, set contract.DataSet) error
	ReadManifest(set contract.DataSet, fn func(contract.DataFile) error) error
	// Disks are the disks with these spaces on them, one entry for each disk. A space whose folder is not there is left out.
	Disks(spaceIDs []string) ([]contract.DataDisk, error)
}

// Pipe is a laptop's line to one machine for one kind of transfer (datapipe.Pipe): Run does one after another. Its Store is
// the loop's, which counts what goes through it.
type Pipe interface {
	// Run returns nil when the version is whole at the receiver. ctx ends it, and what came stays.
	Run(ctx context.Context, t contract.DataTransfer) error
	// Close ends the line. The next Run opens a new one.
	Close() error
}
