package sync

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	gosync "sync"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What this device knows of each path for good (state.md §18.3): K, the stamp of the newest change there that it took or made.
// It has a bucket of its own in the bucket of the space, beside the records, and is saved in the same transaction as they are.
// The records of a folder go with the folder; K stays, also for a path that was deleted.

// known is K of one path. The zero value: nothing is known there.
type known struct {
	Stamp int64
	By    string // who made the change
	Gone  bool   // it was a delete
	// Saw is the stamp of what its writer knew there: of a text above it the writer knew nothing. 0, of a delete: not known.
	Saw int64
	// Sum is a short hash of all that was signed (sumOf): a change with the same one is this very change.
	Sum string
}

// is reports whether anything is known.
func (k known) is() bool { return k.Stamp > 0 }

// wentOn reports whether k came after the change with the signature s, by one who had seen it.
func (k known) wentOn(s *contract.ChangeSigned) bool {
	return s != nil && k.Stamp > s.Stamp && k.Saw >= s.Stamp
}

// sumLen is how many bytes of the hash are kept: enough that nobody makes a second change with the same ones.
const sumLen = 16

// sumOf is the sum of the change that made e, or that deleted it when e.Kind is gone.
func sumOf(ns string, e contract.Entry, s contract.ChangeSigned) string {
	c := contract.SignedChange{Namespace: ns, Path: e.Path, Kind: contract.SignedChangeKind(e.Kind), Before: s.Before, Stamp: s.Stamp}
	if c.Kind != contract.ChangeGone {
		c.Content, c.Exec, c.MtimeMs, c.BytesFrom, c.Override, c.Result, c.Cut, c.Wal = e.ContentID, e.Exec, e.MtimeMs, e.BytesFrom, e.NeverSyncOverride, e.Result, e.Cut, e.Wal
	}
	b, err := c.Bytes("", contract.SignedHead{Format: contract.SignedFormat, By: s.By})
	if err != nil {
		return "" // it is equal to no change
	}
	h := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(h[:sumLen])
}

// knownOf is K after e with this signature was taken: one that checked out, or one of this device that the hub stored.
func knownOf(ns string, e contract.Entry, s contract.ChangeSigned) known {
	return known{Stamp: s.Stamp, By: s.By, Gone: contract.SignedChangeKind(e.Kind) == contract.ChangeGone, Saw: s.Before, Sum: sumOf(ns, e, s)}
}

// line is k as it is stored: "e1798600000000 dev_… <sum>", with g for a delete and Saw at its end.
func (k known) line() []byte {
	kind := "e"
	if k.Gone {
		kind = "g"
	}
	return []byte(kind + strconv.FormatInt(k.Stamp, 10) + " " + k.By + " " + k.Sum + " " + strconv.FormatInt(k.Saw, 10))
}

// parseKnown reads such a line. One that is not there or that nobody can read is nothing known: then no delete counts here and two
// different texts both stay (state.md §18.5), so nothing is lost by it.
func parseKnown(b []byte) known {
	parts := strings.Split(string(b), " ")
	saw := int64(0)
	if len(parts) == 4 {
		var err error
		if saw, err = strconv.ParseInt(parts[3], 10, 64); err != nil {
			return known{}
		}
		parts = parts[:3]
	}
	if len(parts) != 3 || len(parts[0]) < 2 || parts[0][0] != 'e' && parts[0][0] != 'g' {
		return known{}
	}
	stamp, err := strconv.ParseInt(parts[0][1:], 10, 64)
	if err != nil || stamp <= 0 {
		return known{}
	}
	return known{Stamp: stamp, By: parts[1], Gone: parts[0][0] == 'g', Saw: max(saw, 0), Sum: parts[2]}
}

// notUsed is a change that was not used (state.md §18.4), noted beside K. It is looked at again when something changed.
type notUsed struct {
	Stamp  int64  `json:"s,omitempty"`
	By     string `json:"b,omitempty"`
	Reason reason `json:"r"`
	Gone   bool   `json:"g,omitempty"` // the path was deleted here
	// Delete: the change is one. Named: a machine that a list ever had signed it, so nobody made its path up (state.md §18.13).
	Delete bool `json:"d,omitempty"`
	Named  bool `json:"w,omitempty"`
}

var (
	bucketKnown   = []byte("known")
	bucketNotUsed = []byte("notUsed")
	bucketDeletes = []byte("deletes") // the held deletes (signed_deletes.go)
	bucketSigned  = []byte("signed")  // one JSON text for each key
	keyList       = "list"
)

// stampBook has the K of one space, the notes of what was not used, and the deletes that wait. What is new is in memory until the next
// save of the records; K itself is read from the database and is never all in memory. Only the engine's goroutine changes
// them, any one may ask.
type stampBook struct {
	db    *store
	space string
	// counts says whether a K counts, nil: each one does (newSignedIn).
	counts func(k known) bool

	mu    gosync.Mutex
	fresh map[string]known
	notes map[string]*notUsed // nil: the note went
	held  map[string]*heldDelete
	// loaded: held is as the database has it.
	loaded bool
	dirty  map[string]bool // paths of held that changed
	noted  map[string]bool // the paths that have a note; nil: not read yet
	// work are the texts of bucketSigned that changed: what goes on after a restart (signed_again.go, signed_compare.go).
	work map[string]*json.RawMessage
	// free are the paths that signAgain and takeOver have seen (setFree). Only the engine's goroutine has it.
	free   map[string]bool
	saving savedStamps
}

// savedStamps is what the transaction that runs has written.
type savedStamps struct {
	fresh map[string]known
	notes map[string]*notUsed
	dirty map[string]bool
	work  map[string]*json.RawMessage
}

func newStamps(db *store, space string) *stampBook {
	return &stampBook{db: db, space: space, fresh: map[string]known{}, notes: map[string]*notUsed{}, dirty: map[string]bool{},
		work: map[string]*json.RawMessage{}}
}

// keyed reports whether the database can have p as a key. One path of a hub that it cannot must not stop every save.
func keyed(p string) bool { return p != "" && len(p) <= bolt.MaxKeySize }

// view reads in one bucket of the space. fn is not called when it is not there yet: a device from before K has none.
func (s *stampBook) view(bucket []byte, fn func(b *bolt.Bucket) error) error {
	return s.db.db.View(func(tx *bolt.Tx) error {
		if sb := tx.Bucket([]byte(s.space)); sb != nil {
			if b := sb.Bucket(bucket); b != nil {
				return fn(b)
			}
		}
		return nil
	})
}

// at is K of p. After an error nothing may be decided about p: it says that the database cannot be read, not that K is 0.
func (s *stampBook) at(p string) (known, error) {
	s.mu.Lock()
	k, ok := s.fresh[p]
	s.mu.Unlock()
	if !ok {
		if err := s.view(bucketKnown, func(b *bolt.Bucket) error {
			k = parseKnown(b.Get([]byte(p)))
			return nil
		}); err != nil {
			return k, err
		}
	}
	if s.counts != nil && !s.counts(k) {
		k = known{}
	}
	return k, nil
}

// take moves K of p up to k and reports whether it moved: K never goes down. Of two changes with one stamp it is the one that was
// taken last: both texts stayed then, and this one is at the path (D-1441). Git's objects have none, their name says what is
// in them. A delete that waits for p is over with a delete there. With another version it waits on, for a yes to that one, until the
// file is here again (deletedYet). The next save writes it, with the record of the file.
func (s *stampBook) take(p string, k known) (bool, error) {
	if k.Stamp <= 0 || !keyed(p) {
		return false, nil
	}
	if _, object := objectFile(p); object != "" {
		return false, nil
	}
	was, err := s.at(p)
	if was.Gone && k.Gone && k.Saw == was.Stamp { // the same delete, signed again: nobody saw more
		k.Saw = was.Saw
	}
	if err != nil || k.Stamp < was.Stamp || k == was {
		return false, err
	}
	s.mu.Lock()
	s.fresh[p] = k
	s.mu.Unlock()
	if !k.Gone {
		return true, s.waitsOn(p, k.Stamp)
	}
	return true, s.letGo(p)
}

// forget makes K of p 0, the one way down: for the delete of a server that left (state.md §18.8). The caller saves before anything
// else is taken there.
func (s *stampBook) forget(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fresh[p] = known{}
}

// note writes down that a change of p was not used, unnote that nothing of the kind is left there. A hub can invent paths without
// end: beyond changeNotesMax of them they are only counted (moreNotes).
func (s *stampBook) note(p string, n notUsed) {
	if !s.setNote(p, &n) {
		s.countMore(n)
	}
}

func (s *stampBook) unnote(p string) { s.setNote(p, nil) }

// setNote reports whether there was room for it.
func (s *stampBook) setNote(p string, n *notUsed) bool {
	if !keyed(p) {
		return n == nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.noted == nil {
		all := map[string]bool{}
		if err := s.view(bucketNotUsed, func(b *bolt.Bucket) error {
			return b.ForEach(func(p, _ []byte) error {
				all[string(p)] = true
				return nil
			})
		}); err == nil { // else it is read the next time
			s.noted = all
		}
	}
	if n == nil {
		delete(s.noted, p)
	} else if !s.noted[p] && len(s.noted) >= contract.ChangeNotesMax {
		return false
	} else if s.noted != nil {
		s.noted[p] = true
	}
	s.notes[p] = n
	return true
}

const keyMoreNotes = "moreNotes"

// notUsedMore counts changes that were not used and have no note of their own.
type notUsedMore struct {
	notUsed
	Count int64 `json:"n"`
}

func (s *stampBook) countMore(n notUsed) {
	n.Stamp, n.Named = 0, false
	if n.Reason != reasonNotAllowed { // the only line that names the machine; any other name can be invented
		n.By = ""
	}
	more, err := s.moreNotes()
	if err != nil {
		return // the change was not used, only its number is lost
	}
	i := slices.IndexFunc(more, func(m notUsedMore) bool { return m.notUsed == n })
	if i < 0 {
		i, more = len(more), append(more, notUsedMore{notUsed: n})
	}
	more[i].Count++
	_ = s.setWork(keyMoreNotes, more)
}

// moreNotes are those that are only counted. When there are any, whoever looks at the notes again lists the whole index, and calls
// lookAgain before.
func (s *stampBook) moreNotes() (more []notUsedMore, err error) {
	_, err = s.getWork(keyMoreNotes, &more)
	return more, err
}

// lookAgain forgets that number: the listing that comes now counts anew.
func (s *stampBook) lookAgain() error { return s.setWork(keyMoreNotes, nil) }

// allNotes are the notes of all paths.
func (s *stampBook) allNotes() (map[string]notUsed, error) {
	out := map[string]notUsed{}
	err := s.view(bucketNotUsed, func(b *bolt.Bucket) error {
		return b.ForEach(func(p, v []byte) error {
			var n notUsed
			if json.Unmarshal(v, &n) == nil {
				out[string(p)] = n
			}
			return nil
		})
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	for p, n := range s.notes {
		if delete(out, p); n != nil {
			out[p] = *n
		}
	}
	return out, err
}

// unsaved reports whether the next save has something to write here.
func (s *stampBook) unsaved() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.fresh)+len(s.notes)+len(s.dirty)+len(s.work) > 0
}

// saveTo writes what is new into the bucket of the space, in the transaction of the records (store.save). It looks at what is
// stored once more, so K does not go down whatever order things come in. saved is called when the transaction is on the disk;
// without it all of this is written again with the next save.
func (s *stampBook) saveTo(sb *bolt.Bucket) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kb, err := sb.CreateBucketIfNotExists(bucketKnown)
	if err != nil {
		return err
	}
	for _, p := range slices.Sorted(maps.Keys(s.fresh)) { // in order: bolt takes a new space's 200,000 many times faster
		k := s.fresh[p]
		if !k.is() {
			if err := kb.Delete([]byte(p)); err != nil {
				return fmt.Errorf("the stamp of %q: %w", p, err)
			}
			continue
		}
		if old := parseKnown(kb.Get([]byte(p))); old.Stamp > k.Stamp && (s.counts == nil || s.counts(old)) {
			continue
		}
		if err := kb.Put([]byte(p), k.line()); err != nil {
			return fmt.Errorf("the stamp of %q: %w", p, err)
		}
	}
	if err := putTexts(sb, bucketNotUsed, s.notes); err != nil {
		return err
	}
	held := map[string]*heldDelete{}
	for p := range s.dirty {
		held[p] = s.held[p]
	}
	if err := putTexts(sb, bucketDeletes, held); err != nil {
		return err
	}
	if err := putTexts(sb, bucketSigned, s.work); err != nil {
		return err
	}
	s.saving = savedStamps{maps.Clone(s.fresh), maps.Clone(s.notes), maps.Clone(s.dirty), maps.Clone(s.work)}
	return nil
}

// putTexts writes values as JSON, nil: the key goes.
func putTexts[T any](sb *bolt.Bucket, bucket []byte, texts map[string]*T) error {
	b, err := sb.CreateBucketIfNotExists(bucket)
	if err != nil {
		return err
	}
	for _, p := range slices.Sorted(maps.Keys(texts)) {
		v := texts[p]
		if v == nil {
			if err := b.Delete([]byte(p)); err != nil {
				return err
			}
			continue
		}
		text, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if err := b.Put([]byte(p), text); err != nil {
			return err
		}
	}
	return nil
}

// saved says that what saveTo wrote is on the disk.
func (s *stampBook) saved() {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.fresh, func(p string, k known) bool { was, ok := s.saving.fresh[p]; return ok && was == k })
	maps.DeleteFunc(s.notes, func(p string, n *notUsed) bool { was, ok := s.saving.notes[p]; return ok && was == n })
	maps.DeleteFunc(s.dirty, func(p string, _ bool) bool { return s.saving.dirty[p] })
	maps.DeleteFunc(s.work, func(k string, v *json.RawMessage) bool { was, ok := s.saving.work[k]; return ok && was == v })
	s.saving = savedStamps{}
}

// setWork writes v down under key with the next save; nil: it goes.
func (s *stampBook) setWork(key string, v any) error {
	var text *json.RawMessage
	if v != nil {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		text = (*json.RawMessage)(&b)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.work[key] = text
	return nil
}

// getWork reads what is under key into v; false: nothing is.
func (s *stampBook) getWork(key string, v any) (bool, error) {
	s.mu.Lock()
	text, ok := s.work[key]
	s.mu.Unlock()
	if ok {
		if text == nil {
			return false, nil
		}
		return true, json.Unmarshal(*text, v)
	}
	err := s.view(bucketSigned, func(b *bolt.Bucket) error {
		if text := b.Get([]byte(key)); text != nil {
			ok = true
			return json.Unmarshal(text, v)
		}
		return nil
	})
	return ok, err
}

// listTip is the newest list that this device followed while it learned its stamps: its number and its hash (trust.md §3.1).
type listTip struct {
	N    int64  `json:"n"`
	Hash string `json:"hash"`
}

// follow has to be called before the first change is looked at, and after each new list. K holds within one chain of lists.
// after says whether the list now comes after the one from before, or is it. When it does not, or nobody can prove it, every
// K, note and waiting delete goes, in one transaction, and dropped is true: then the engine meets its folder as if for the first
// time (state.md §18.10), where nothing is deleted and two texts both stay.
func (s *stampBook) follow(now listTip, after func(before listTip) bool) (dropped bool, err error) {
	var before listTip
	any := false
	if err := s.view(bucketSigned, func(b *bolt.Bucket) error {
		if json.Unmarshal(b.Get([]byte(keyList)), &before) != nil {
			before = listTip{} // nobody can say which list it was
		}
		return nil
	}); err != nil {
		return false, err
	}
	if err := s.view(bucketKnown, func(b *bolt.Bucket) error {
		k, _ := b.Cursor().First()
		any = k != nil
		return nil
	}); err != nil {
		return false, err
	}
	if before == now {
		return false, nil
	}
	s.mu.Lock()
	any = any || len(s.fresh) > 0
	s.mu.Unlock()
	dropped = any && (before.Hash == "" || !after(before))
	err = s.db.db.Update(func(tx *bolt.Tx) error {
		sb, err := tx.CreateBucketIfNotExists([]byte(s.space))
		if err != nil {
			return err
		}
		if dropped {
			for _, b := range [][]byte{bucketKnown, bucketNotUsed, bucketDeletes, bucketSigned} {
				if sb.Bucket(b) == nil {
					continue
				}
				if err := sb.DeleteBucket(b); err != nil {
					return err
				}
			}
		}
		return putTexts(sb, bucketSigned, map[string]*listTip{keyList: &now})
	})
	if err != nil || !dropped {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.fresh)
	clear(s.notes)
	clear(s.dirty)
	clear(s.work)
	s.held, s.loaded, s.noted = nil, false, nil
	return true, nil
}
