package fakes

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"maps"
	"math"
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
	index map[dataKey]dataEntry
	// forgot is the highest version that a forgotten record of a space had: a path without a record begins above it.
	forgot map[string]int64
	// fetched says whether a device that has or wants big files could fetch one from this one; nil: always.
	fetched func(deviceID string) bool
}

// SetWays gives the hub the ways between the devices: fetched says whether another one could fetch a big file from a device.
func (h *DataHub) SetWays(fetched func(deviceID string) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fetched = fetched
}

// NoPath reports the answer `waits: "no_path"` of Say: nothing was done, and the file stays where it is.
func NoPath(err error) bool {
	var e *contract.Error
	return errors.As(err, &e) && e.Details["waits"] == string(contract.DataWhyNoPath)
}

// unreachable reports a new version of a device from which nobody could fetch it, while another one has the current one.
func (h *DataHub) unreachable(rec *dataRecord, deviceID string) bool {
	for d, v := range rec.held {
		if d != deviceID && v == rec.set.Version {
			return h.fetched != nil && !h.fetched(deviceID)
		}
	}
	return false
}

type dataKey struct{ spaceID, path string }

// dataEntry is the index entry at a path: its version, 0 for none, and whether it is a file's. Only that one can say data.
type dataEntry struct {
	version int64
	file    bool
}

type dataRecord struct {
	// from is the index entry that the first version here came from, that version, and whether its file still had the bytes of the
	// entry (data-moves.md §4.5); alone: it is deleted only since no other device was known to have a copy.
	from struct {
		entry, version int64
		same           bool
	}
	alone bool
	set   contract.DataSet
	held  map[string]int64 // deviceId → the version of its copy
}

// NewDataHub returns a hub without records; c may be nil (contract.SystemClock).
func NewDataHub(c contract.Clock) *DataHub {
	if c == nil {
		c = contract.SystemClock
	}
	return &DataHub{clock: c, sets: map[dataKey]*dataRecord{}, index: map[dataKey]dataEntry{}, forgot: map[string]int64{}}
}

// Say does what the table says about a device's change and returns the record as it is then, also with conflict: the
// device has to take that version first. A delete, a drop or a move of a data set nobody knows is not_found.
func (h *DataHub) Say(deviceID string, kind contract.DeviceKind, c contract.DataChange) (contract.DataSet, error) {
	return h.say(deviceID, kind, c, false)
}

// say is Say. again: the device says a version that the router did not know when it heard of it (data-moves.md §3.3).
func (h *DataHub) say(deviceID string, kind contract.DeviceKind, c contract.DataChange, again bool) (contract.DataSet, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.Op == contract.DataPut {
		return h.put(deviceID, kind, c, again)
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
		if all := current && kind == contract.DeviceLaptop; rec.set.DeletedAt == nil && (all || len(rec.held) == 0) {
			rec.alone = !all
			h.next(rec, deviceID, kind)
			rec.set.DeletedAt = &now
		}
	case contract.DataMove:
		to := dataKey{c.SpaceID, c.Path}
		free := (h.sets[to] == nil || h.sets[to].set.DeletedAt != nil) && h.ordinary(to) == 0
		if !current || !free || kind != contract.DeviceLaptop && rec.set.Origin != deviceID {
			c.Op, c.Base = contract.DataPut, 0
			return h.put(deviceID, kind, c, false)
		}
		moved := &dataRecord{set: rec.set, held: rec.held}
		moved.set.Path, moved.set.Version = c.Path, max(moved.set.Version, h.last(to))
		if there := h.sets[to]; there != nil {
			moved.from = there.from
		}
		h.next(moved, deviceID, kind)
		moved.held[deviceID] = moved.set.Version
		h.sets[to] = moved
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

func (h *DataHub) put(deviceID string, kind contract.DeviceKind, c contract.DataChange, again bool) (contract.DataSet, error) {
	key := dataKey{c.SpaceID, c.Path}
	rec, last, entry, known := h.sets[key], h.last(key), int64(0), contract.DataEntryRef{}
	if c.Kind == contract.DataFileSet {
		entry = h.index[key].version
	}
	if c.Entry != nil {
		known = *c.Entry
	}
	live := rec != nil && rec.set.DeletedAt == nil
	ended := rec != nil && rec.set.Entry != nil
	// The router gave that number, and its storage went back since: what the device has is newer (data-moves.md §4.4).
	back := c.Base > last
	switch { // a version that came after the end came after its entry too
	case back && ended:
		known.Version = max(known.Version, *rec.set.Entry)
	case back:
		known.Version = math.MaxInt64
	}
	older := rec != nil && c.Base == 0 && known.Same && known.Version <= rec.from.entry && !rec.alone
	newer := !live && entry > 0 && known.Version < h.ordinary(key)
	switch { // what the index has of this path (§4.5)
	case live && rec.set.ManifestID == c.ManifestID:
	case older:
		return rec.set, contract.NewError(contract.CodeConflict, "this is an older version").WithDetails(map[string]any{"older": true})
	case live && c.Base == 0 && rec.from.entry > 0 && rec.from.version == rec.set.Version &&
		(known.Version > rec.from.entry || known.Version == rec.from.entry && rec.from.same):
		c.Base = rec.set.Version // it was made on this version's own file, or by an older program after it
	case ended && (known.Version < *rec.set.Entry && (newer || known.Same) || newer && c.Base > 0):
		rec.set.Version = max(last, c.Base) // no version of the big file is newer than its end
		return rec.set, contract.NewError(contract.CodeConflict, "it is an ordinary file by now")
	case newer:
		return contract.DataSet{}, contract.NewError(contract.CodeInvalidState, "the index has a newer version of this file: take that first")
	}
	switch {
	case !live:
		if rec == nil {
			rec = &dataRecord{held: map[string]int64{}}
			h.sets[key] = rec
		}
		rec.alone, rec.from.entry, rec.from.version, rec.from.same = false, entry, last+1, known.Same
		rec.set = contract.DataSet{SpaceID: c.SpaceID, Path: c.Path, Origin: deviceID, ConflictOf: c.ConflictOf}
	case back:
	case rec.set.ManifestID == c.ManifestID:
		rec.held[deviceID] = rec.set.Version
		return rec.set, nil
	case rec.set.Version != c.Base:
		return rec.set, contract.NewError(contract.CodeConflict, "the data set has another version by now")
	case h.unreachable(rec, deviceID):
		return rec.set, contract.NewError(contract.CodeUnavailable, "nobody could fetch it").WithDetails(map[string]any{"waits": string(contract.DataWhyNoPath)})
	}
	if rec.set.Version = max(last, c.Base); back && again {
		rec.set.Version-- // so its copy keeps the number
	}
	rec.set.Kind, rec.set.ManifestID, rec.set.Size, rec.set.Files = c.Kind, c.ManifestID, *c.Size, *c.Files
	was, at := rec.set.ChangedAt, h.clock.Now().UnixMilli()
	if c.AgeMs != nil {
		at -= *c.AgeMs
	}
	h.next(rec, deviceID, kind)
	rec.set.ChangedAt = max(was, at)
	rec.held[deviceID] = rec.set.Version
	return rec.set, nil
}

// last is the last version that the path had, as far as the router knows: a path without a record begins above all that it forgot.
func (h *DataHub) last(k dataKey) int64 {
	if rec := h.sets[k]; rec != nil {
		return rec.set.Version
	}
	return h.forgot[k.spaceID]
}

// ordinary is the version of the index entry at a path, a file, a folder or a link; 0: none, or a marked one, which nobody applies.
func (h *DataHub) ordinary(k dataKey) int64 {
	if e := h.index[k]; !e.file || !h.marked(k) {
		return e.version
	}
	return 0
}

// Index is a commit of a file to the index that makes version entry of it, by a device that does not know big files; 0: the
// file was deleted there.
func (h *DataHub) Index(spaceID, path string, entry int64) {
	h.commit("", "", spaceID, path, dataEntry{entry, true})
}

// Back is a commit of a device that knows big files: with fromData, or of a new file where a big one was deleted. The file is
// an ordinary one from then on.
func (h *DataHub) Back(deviceID string, kind contract.DeviceKind, spaceID, path string, entry int64) contract.DataSet {
	return h.commit(deviceID, kind, spaceID, path, dataEntry{entry, true})
}

// commit is a commit that makes now of the index entry at a path. deviceID is "" for a device that does not know big files.
func (h *DataHub) commit(deviceID string, kind contract.DeviceKind, spaceID, path string, now dataEntry) contract.DataSet {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := dataKey{spaceID, path}
	rec, was := h.sets[key], h.index[key]
	if h.index[key] = now; now.version == 0 {
		delete(h.index, key)
	}
	switch {
	case rec == nil:
		return contract.DataSet{}
	case now.version == 0 || !h.marked(key): // it is deleted, or an ordinary file already
		return rec.set
	case deviceID == "" && (rec.set.DeletedAt == nil || was.file): // on top of the entry that it has: that stays marked
		return rec.set
	case deviceID == "":
		rec.set.Version, rec.set.ChangedAt = rec.set.Version+1, h.clock.Now().UnixMilli()
	default:
		h.next(rec, deviceID, kind)
	}
	at := rec.set.ChangedAt
	rec.set.DeletedAt, rec.set.Entry = &at, &now.version
	*rec = dataRecord{set: rec.set, held: map[string]int64{}}
	return rec.set
}

// Marked reports whether an index entry at a path says data: it stays as it was, and a device that knows big files leaves it alone.
func (h *DataHub) Marked(spaceID, path string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.marked(dataKey{spaceID, path})
}

// Ended is the version with which the big file at a path ended, and the first ordinary entry after it; zeros for none.
func (h *DataHub) Ended(spaceID, path string) (version, entry int64) {
	set, ok := h.Get(spaceID, path)
	if !ok || set.Kind != contract.DataFileSet || set.DeletedAt == nil || set.Entry == nil {
		return 0, 0
	}
	return set.Version, *set.Entry
}

// Forget drops the record of a data set that is deleted, as the router does with one that no device has any more (data-moves.md §4.1).
func (h *DataHub) Forget(spaceID, path string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rec := h.sets[dataKey{spaceID, path}]; rec != nil && rec.set.DeletedAt != nil {
		h.forgot[spaceID] = max(h.forgot[spaceID], rec.set.Version)
		delete(h.sets, dataKey{spaceID, path})
	}
}

// deletedAlone reports a data set that is deleted only since no other device was known to have a copy.
func (h *DataHub) deletedAlone(k dataKey) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	rec := h.sets[k]
	return rec != nil && rec.alone && rec.set.DeletedAt != nil
}

func (h *DataHub) live(spaceID, path string) bool {
	set, ok := h.Get(spaceID, path)
	return ok && set.DeletedAt == nil && set.Kind == contract.DataFileSet
}

func (h *DataHub) marked(key dataKey) bool {
	rec := h.sets[key]
	return rec != nil && rec.set.Kind == contract.DataFileSet && rec.set.Entry == nil // also the entry of an older line of the feed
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
