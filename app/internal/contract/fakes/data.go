package fakes

import (
	"crypto/rand"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// DataHub is the router's part of data.md §4.2 in memory: the record of each data set, and which device has which version
// of it.
type DataHub struct {
	mu    sync.Mutex
	clock contract.Clock
	sets  map[dataKey]*dataRecord
}

type dataKey struct{ spaceID, path string }

type dataRecord struct {
	set  contract.DataSet
	held map[string]int64 // deviceId → the version of its copy
}

// NewDataHub returns a hub without records; c may be nil (contract.SystemClock).
func NewDataHub(c contract.Clock) *DataHub {
	if c == nil {
		c = contract.SystemClock
	}
	return &DataHub{clock: c, sets: map[dataKey]*dataRecord{}}
}

// Say does what the table says about a device's change and returns the record as it is then, also with conflict: the
// device has to take that version first. A delete, a drop or a move of a data set nobody knows is not_found.
func (h *DataHub) Say(deviceID string, kind contract.DeviceKind, c contract.DataChange) (contract.DataSet, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.Op == contract.DataPut {
		return h.put(deviceID, kind, c)
	}
	at := c.Path
	if c.Op == contract.DataMove {
		at = c.From
	}
	rec := h.sets[dataKey{c.SpaceID, at}]
	if rec == nil {
		return contract.DataSet{}, contract.NewError(contract.CodeNotFound, "no such data set")
	}
	current := rec.set.DeletedAt == nil && c.Base == rec.set.Version
	now := h.clock.Now().UnixMilli()
	delete(rec.held, deviceID)
	switch c.Op {
	case contract.DataDelete:
		if rec.set.DeletedAt == nil && (current && kind == contract.DeviceLaptop || len(rec.held) == 0) {
			h.next(rec, deviceID, kind)
			rec.set.DeletedAt = &now
		}
	case contract.DataMove:
		to := h.sets[dataKey{c.SpaceID, c.Path}]
		free := to == nil || to.set.DeletedAt != nil
		if !current || !free || kind != contract.DeviceLaptop && rec.set.Origin != deviceID {
			c.Op, c.Base = contract.DataPut, 0
			return h.put(deviceID, kind, c)
		}
		moved := &dataRecord{set: rec.set, held: rec.held}
		moved.set.Path = c.Path
		if to != nil {
			moved.set.Version = max(moved.set.Version, to.set.Version)
		}
		h.next(moved, deviceID, kind)
		moved.held[deviceID] = moved.set.Version
		h.sets[dataKey{c.SpaceID, c.Path}] = moved
		h.next(rec, deviceID, kind)
		rec.set.DeletedAt, rec.held = &now, map[string]int64{}
		return moved.set, nil
	}
	return rec.set, nil
}

// next counts a version that a device makes of rec.
func (h *DataHub) next(rec *dataRecord, deviceID string, kind contract.DeviceKind) {
	rec.set.Version++
	rec.set.Home, rec.set.ChangedAt = deviceID, h.clock.Now().UnixMilli()
	if kind == contract.DeviceLaptop || rec.set.Origin == deviceID {
		rec.set.GoneIn = rec.set.Version
	}
}

func (h *DataHub) put(deviceID string, kind contract.DeviceKind, c contract.DataChange) (contract.DataSet, error) {
	key := dataKey{c.SpaceID, c.Path}
	rec := h.sets[key]
	if rec == nil {
		rec = &dataRecord{held: map[string]int64{}}
		h.sets[key] = rec
	}
	switch {
	case rec.set.Version == 0 || rec.set.DeletedAt != nil:
		rec.set = contract.DataSet{SpaceID: c.SpaceID, Path: c.Path, Version: rec.set.Version, Origin: deviceID, ConflictOf: c.ConflictOf}
	case rec.set.ManifestID == c.ManifestID:
		rec.held[deviceID] = rec.set.Version
		return rec.set, nil
	case rec.set.Version != c.Base:
		return rec.set, contract.NewError(contract.CodeConflict, "the data set has another version by now")
	}
	rec.set.Kind, rec.set.ManifestID, rec.set.Size, rec.set.Files = c.Kind, c.ManifestID, *c.Size, *c.Files
	h.next(rec, deviceID, kind)
	rec.held[deviceID] = rec.set.Version
	return rec.set, nil
}

// Holds notes that a device placed set, or that it has no copy any more when set is deleted.
func (h *DataHub) Holds(deviceID string, set contract.DataSet) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := dataKey{set.SpaceID, set.Path}
	if h.sets[key] == nil {
		h.sets[key] = &dataRecord{set: set, held: map[string]int64{}}
	}
	if set.DeletedAt != nil {
		delete(h.sets[key].held, deviceID)
		return
	}
	h.sets[key].held[deviceID] = set.Version
}

// Get returns the record of a path; a deleted data set has DeletedAt.
func (h *DataHub) Get(spaceID, path string) (contract.DataSet, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rec := h.sets[dataKey{spaceID, path}]
	if rec == nil {
		return contract.DataSet{}, false
	}
	return rec.set, true
}

// All returns every record of a space by path, the deleted ones too.
func (h *DataHub) All(spaceID string) []contract.DataSet {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []contract.DataSet
	for key, rec := range h.sets {
		if key.spaceID == spaceID {
			out = append(out, rec.set)
		}
	}
	slices.SortFunc(out, func(a, b contract.DataSet) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// Holders are the devices that have a copy of the data set at a path, each with its version.
func (h *DataHub) Holders(spaceID, path string) map[string]int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rec := h.sets[dataKey{spaceID, path}]; rec != nil {
		return maps.Clone(rec.held)
	}
	return nil
}

// Transfer returns a transfer of set with a new id and secret.
func (h *DataHub) Transfer(set contract.DataSet, from, to string) contract.DataTransfer {
	var secret [32]byte
	_, _ = rand.Read(secret[:])
	return contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, h.clock.Now()), Set: set,
		From: from, To: to, Secret: hex.EncodeToString(secret[:])}
}
