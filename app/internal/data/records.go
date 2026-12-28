package data

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"iter"
	"maps"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// set is what this device knows of the data set at one path. It is never changed, only replaced: a look sees by the
// pointer that something else touched it meanwhile.
type set struct {
	Kind contract.DataKind `json:"kind"`
	// Here is the version of this copy as the record keeper knows it, nil for none.
	Here *contract.DataSet `json:"here,omitempty"`
	// Next settled here after that and is not answered yet. Its Version is 0.
	Next *contract.DataSet `json:"next,omitempty"`
	// Part: Next lacks files that could not be read yet, so nobody hears of it.
	Part bool `json:"part,omitempty"`
	// Behind: the record keeper has a version that nothing here comes from. It has to be placed before Next is said. A program that
	// starts again says Next once more: that version can be gone, and an answer is all that tells.
	Behind bool `json:"-"`
	// Op is said before Next: a delete, a drop, or a move from From.
	Op   contract.DataOp `json:"op,omitempty"`
	From string          `json:"from,omitempty"`
	// Was is the version that a program deleted here while others keep it. What comes to the path next is a change of that one
	// (data.md §4.3). While nothing came, the record has nothing else.
	Was *contract.DataSet `json:"was,omitempty"`
	// Said are the manifest ids of versions that were here since Here and are not answered: the record keeper can have one of
	// them, when only its answer was lost.
	Said []string `json:"said,omitempty"`
	// Again: with a drop, a part of the pack is still here. The record keeps it until the router sent the version again, and
	// nobody takes that part for a data set of its own meanwhile.
	Again bool `json:"again,omitempty"`
	// Old is the manifest id of the version that went to the trash last, so that none goes twice.
	Old string `json:"old,omitempty"`
	// Bare: each file of this pack is a data set of its own here, so none is recorded for the pack. It stays as it is.
	Bare bool `json:"bare,omitempty"`
	// Out are files that this device made for the pack and that are data sets of their own now: its next version is without them.
	Out []string `json:"out,omitempty"`
	// Of is the text that this file had when it grew out of its pack here, by its content id: a line that still has it is no file of
	// somebody else.
	Of string `json:"of,omitempty"`
}

// empty reports a record of a data set that is not here: only Was is known.
func (s *set) empty() bool { return s.Here == nil && s.Next == nil && s.Op == "" }

// last is the version whose files the records describe, nil for none.
func (s *set) last() *contract.DataSet {
	if s == nil || s.Next == nil && s.gone() {
		return nil
	}
	if s.Next != nil {
		return s.Next
	}
	return s.Here
}

// from is the version that the next one goes on from, nil for none.
func (s *set) from() *contract.DataSet {
	if s == nil {
		return nil
	}
	return cmp.Or(s.last(), s.Was)
}

// whole is the last version here that had all of its files, nil for none.
func (s *set) whole() *contract.DataSet {
	switch {
	case s == nil:
		return nil
	case s.Next != nil && !s.Part:
		return s.Next
	}
	return s.Here
}

func (s *set) gone() bool { return s.Op == contract.DataDelete || s.Op == contract.DataDrop }

// counts reports whether a file that goes from the pack s here goes for everyone (data.md §4.3).
func (l *Layer) counts(s *set) bool {
	last := s.from()
	return l.o.Role == contract.DeviceLaptop || last != nil && last.Origin == l.o.Self()
}

// isPack reports a pack that is here, or was when a program deleted it and the others kept it.
func (s *set) isPack() bool { return s != nil && s.Kind == contract.DataPack && s.from() != nil }

// past is the record at a path whose data set went: none, but an empty one for a file in the folder of a pack. That one can have a line
// of somebody else's file there, which nobody here saw, so what is written there next is a data set of its own again (data.md §2.3).
// l.mu is held.
func (l *Layer) past(spaceID, path string, kind contract.DataKind) *set {
	for dir := path; kind == contract.DataFileSet && dir != ""; {
		if dir = dir[:max(0, strings.LastIndexByte(dir, '/'))]; l.sets[spaceID][dir].isPack() {
			return &set{Kind: kind}
		}
	}
	return nil
}

// heard is Said, and Next when that can have been said too.
func (s *set) heard() []string {
	if s.Next == nil || s.Part {
		return s.Said
	}
	return append(slices.Clip(s.Said), s.Next.ManifestID)
}

// cameFrom reports whether what is here comes from a version of the record keeper: it has the bytes of Here, or of a version
// that was here since.
func (s *set) cameFrom(now contract.DataSet) bool {
	return now.DeletedAt == nil && (s.Here != nil && s.Here.ManifestID == now.ManifestID || slices.Contains(s.heard(), now.ManifestID))
}

// anew makes what is here a data set of its own at path, which the record keeper does not know there. self is this device. It is as
// new as the move that it takes the place of.
func (s *set) anew(path, self string, now time.Time) {
	v := *s.last()
	v.Path, v.Version, v.Origin, v.Home, v.ChangedAt = path, 0, self, self, now.UnixMilli()
	s.Next, s.Here, s.Was, s.Op, s.From, s.Behind, s.Said = &v, nil, nil, "", "", false, nil
}

// change is what the record keeper has not answered yet; ok is false when there is nothing to say.
func (s *set) change(spaceID, path string, now time.Time) (c contract.DataChange, ok bool) {
	c = contract.DataChange{SpaceID: spaceID, Path: path, Kind: s.Kind, Op: s.Op}
	if from := cmp.Or(s.Here, s.Was); from != nil {
		c.Base = from.Version
	}
	v := s.Next
	switch {
	case s.gone():
		return c, true
	case s.Op == contract.DataMove:
		c.From, v = s.From, s.Here
	case v == nil || s.Part || s.Behind:
		return c, false
	default:
		c.Op, c.ConflictOf, c.AgeMs = contract.DataPut, v.ConflictOf, new(v.AgeMs(now))
	}
	c.ManifestID, c.Size, c.Files, c.ChangedAt = v.ManifestID, &v.Size, &v.Files, &v.ChangedAt
	return c, true
}

// records are the records of one space in a transaction.
type records struct {
	space *bolt.Bucket
	// files has how each file was when its version settled or was placed, by its space path. before has how the version Here of
	// the same data set left those that changed since. told has "/" and the folder of a project, with the end of the last command there
	// after which a look has said what was gone (Job.Ended).
	sets, files, before, copies, steps, let, told *bolt.Bucket
	changed                                       map[string]*set
	letGoes                                       map[string]*letGo
}

// keyTree has the identity of the space's folder, keyDevice the id that this device had there: with another one, it was removed
// and added again, and the record keeper knows nothing of its copies (data.md §4.3).
var keyTree, keyDevice = []byte("tree"), []byte("device")

// sameTree reports whether the records in b are about the folder with this identity, and are this device's.
func (l *Layer) sameTree(b *bolt.Bucket, identity string) bool {
	device, self := b.Get(keyDevice), l.o.Self()
	return lfsync.SameTree(string(b.Get(keyTree)), identity, l.db.Path()) && (device == nil || self == "" || string(device) == self)
}

func (l *Layer) keepTree(r *records, identity string) error {
	if self := l.o.Self(); self != "" {
		if err := r.space.Put(keyDevice, []byte(self)); err != nil {
			return err
		}
	}
	return r.space.Put(keyTree, []byte(identity))
}

// change runs fn in one transaction on the records of a space; the data sets in memory follow. l.mu is held.
func (l *Layer) change(spaceID string, fn func(r *records) error) error {
	r := &records{changed: map[string]*set{}, letGoes: map[string]*letGo{}}
	err := l.db.Update(func(tx *bolt.Tx) (err error) {
		if r.space, err = tx.CreateBucketIfNotExists([]byte(spaceID)); err != nil {
			return err
		}
		for name, b := range map[string]**bolt.Bucket{"sets": &r.sets, "files": &r.files, "before": &r.before, "copies": &r.copies, "steps": &r.steps,
			"let": &r.let, "told": &r.told} {
			if *b, err = r.space.CreateBucketIfNotExists([]byte(name)); err != nil {
				return err
			}
		}
		return fn(r)
	})
	if err != nil {
		return err
	}
	if l.sets[spaceID] == nil {
		l.sets[spaceID], l.let[spaceID] = map[string]*set{}, map[string]letGo{}
	}
	for path, s := range r.changed {
		if l.sets[spaceID][path] = s; s == nil {
			delete(l.sets[spaceID], path)
		}
	}
	for path, let := range r.letGoes {
		if let == nil {
			delete(l.let[spaceID], path)
		} else {
			l.let[spaceID][path] = *let
		}
	}
	return nil
}

// letGo notes a file that was let go; nil: a data set has its path again.
func (r *records) letGo(path string, let *letGo) error {
	r.letGoes[path] = let
	if let == nil {
		return r.let.Delete([]byte(path))
	}
	return putJSON(r.let, path, let)
}

// save replaces the data set at a path; nil: there is none.
func (r *records) save(path string, s *set) error {
	r.changed[path] = s
	if s == nil {
		return r.sets.Delete([]byte(path))
	}
	return putJSON(r.sets, path, s)
}

func putJSON(b *bolt.Bucket, key string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.Put([]byte(key), data)
}

// packFile is the record of a file: how long the path of its data set is, which is the front of its own, and its stat. nil
// for the stat: the version Here has no such file.
func packFile(set string, st *contract.DataStat, ctime int64) []byte {
	b := binary.BigEndian.AppendUint16(make([]byte, 0, fileRecordBytes), uint16(len(set)))
	if st == nil {
		return b
	}
	for _, n := range [...]uint64{uint64(st.Size), uint64(st.MtimeNs), st.Ino, uint64(st.BirthNs), uint64(ctime)} {
		b = binary.BigEndian.AppendUint64(b, n)
	}
	flags := byte(0)
	if st.Exec {
		flags |= isExec
	}
	if st.Mounted {
		flags |= isMounted
	}
	return append(b, flags)
}

const (
	isExec    = 1
	isMounted = 2
	isMade    = 4 // it settled here, and did not come with a version (Made)

	fileRecordBytes = 2 + 5*8 + 1
)

// unpackFile reads the record of the file at path; ok is false when it has no stat.
func unpackFile(path string, b []byte) (set string, st contract.DataStat, ctime int64, ok bool) {
	if len(b) < 2 || int(binary.BigEndian.Uint16(b)) > len(path) {
		return "", st, 0, false
	}
	set = path[:binary.BigEndian.Uint16(b)]
	if len(b) != fileRecordBytes {
		return set, st, 0, false
	}
	flags := b[fileRecordBytes-1]
	n := func(i int) uint64 { return binary.BigEndian.Uint64(b[2+8*i:]) }
	return set, contract.DataStat{Size: int64(n(0)), MtimeNs: int64(n(1)), Ino: n(2), BirthNs: int64(n(3)), Exec: flags&isExec != 0,
		Mounted: flags&isMounted != 0}, int64(n(4)), true
}

type fileRecord struct {
	path  string
	value []byte
}

// of returns the records in b of the files of the data set at a path.
func (r *records) of(b *bolt.Bucket, set string) []fileRecord {
	var out []fileRecord
	add := func(k, v []byte) {
		if path := string(k); isOf(set, path, v) {
			out = append(out, fileRecord{path, bytes.Clone(v)})
		}
	}
	add([]byte(set), b.Get([]byte(set)))
	prefix := []byte(set + "/")
	c := b.Cursor()
	for k, v := c.Seek(prefix); bytes.HasPrefix(k, prefix); k, v = c.Next() {
		add(k, v)
	}
	return out
}

// any reports whether a file is recorded for the pack set.
func (r *records) any(set string) bool {
	prefix := []byte(set + "/")
	c := r.files.Cursor()
	for k, v := c.Seek(prefix); bytes.HasPrefix(k, prefix); k, v = c.Next() {
		if isOf(set, string(k), v) {
			return true
		}
	}
	return false
}

// isOf reports whether v, the record of the file at path, is one of a data set.
func isOf(set, path string, v []byte) bool {
	at, _, _, _ := unpackFile(path, v)
	return v != nil && at == set
}

// settle is put for a file that a program of this device wrote.
func (r *records) settle(set, path string, st *contract.DataStat, ctime int64, here bool) error {
	if err := r.put(set, path, st, ctime, here); err != nil {
		return err
	}
	v := packFile(set, st, ctime)
	v[fileRecordBytes-1] |= isMade
	return r.files.Put([]byte(path), v)
}

// put notes how a file of a data set is now, nil when it is gone. The first time after the version Here, that one's stat goes to
// before.
func (r *records) put(set, path string, st *contract.DataStat, ctime int64, here bool) error {
	key := []byte(path)
	if here && !isOf(set, path, r.before.Get(key)) {
		old := bytes.Clone(r.files.Get(key))
		if !isOf(set, path, old) {
			old = packFile(set, nil, 0)
		}
		if err := r.before.Put(key, old); err != nil {
			return err
		}
	}
	if st == nil {
		return r.files.Delete(key)
	}
	return r.files.Put(key, packFile(set, st, ctime))
}

// settled drops what a data set was before: the files are as its version Here has them.
func (r *records) settled(set string) error {
	for _, f := range r.of(r.before, set) {
		if err := r.before.Delete([]byte(f.path)); err != nil {
			return err
		}
	}
	return nil
}

// back takes the records of a data set's files back to how its version Here left them. A file that is in another data set by now
// stays there.
func (r *records) back(set string) error {
	for _, f := range r.of(r.before, set) {
		key := []byte(f.path)
		if now := r.files.Get(key); now != nil && !isOf(set, f.path, now) {
			continue
		}
		err := r.files.Delete(key)
		if err == nil && len(f.value) > 2 {
			err = r.files.Put(key, f.value)
		}
		if err != nil {
			return err
		}
	}
	return r.settled(set)
}

// went notes that all files of a data set were deleted here. before keeps how its version Here left them: when something new comes to
// the folder, and a newer version of another device after that, the next look finds the deletes again.
func (r *records) went(set string) error {
	for _, f := range r.of(r.files, set) {
		if err := r.put(set, f.path, nil, 0, true); err != nil {
			return err
		}
	}
	return nil
}

// forget drops the records of a data set's files.
func (r *records) forget(set string) error {
	for _, f := range r.of(r.files, set) {
		if err := r.files.Delete([]byte(f.path)); err != nil {
			return err
		}
	}
	return r.settled(set)
}

// move gives the records of a data set's files their paths at to.
func (r *records) move(from, to string) error {
	for _, b := range []*bolt.Bucket{r.files, r.before} {
		for _, f := range r.of(b, from) {
			if err := b.Delete([]byte(f.path)); err != nil {
				return err
			}
			binary.BigEndian.PutUint16(f.value, uint16(len(to)))
			if err := b.Put([]byte(to+f.path[len(from):]), f.value); err != nil {
				return err
			}
		}
	}
	return nil
}

var _ contract.DataRecords = (*Layer)(nil)

// InTree reports whether the records of a space are about the folder with this identity. A folder that no look has seen is
// another one while they have versions: they were not put there. The next look takes the folder as it is.
func (l *Layer) InTree(spaceID, identity string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	same, seen := false, false
	_ = l.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte(spaceID)); b != nil {
			same, seen = l.sameTree(b, identity), b.Get(keyTree) != nil
		}
		return nil
	})
	switch {
	case same:
		return true, nil
	case seen && len(l.sets[spaceID]) > 0:
		return false, nil
	}
	return true, l.change(spaceID, func(r *records) error { return l.keepTree(r, identity) })
}

// Forget drops all records of a space that was unlinked (data.md §4.3): its files stay where they are, and what was kept of
// them goes with the next clean-up. It waits for a look that runs.
func (l *Layer) Forget(spaceID string) error {
	l.looking.Lock()
	defer l.looking.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.db.Update(func(tx *bolt.Tx) error {
		if err := tx.DeleteBucket([]byte(spaceID)); err != nil && !errors.Is(err, bolt.ErrBucketNotFound) {
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	delete(l.sets, spaceID)
	delete(l.steps, spaceID)
	delete(l.let, spaceID)
	delete(l.seen, spaceID)
	return nil
}

// Here returns the version this device holds at a path, as the record keeper knows it.
func (l *Layer) Here(spaceID, path string) (contract.DataSet, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := l.sets[spaceID][path]; s != nil && s.Here != nil && s.Op == "" {
		return *s.Here, true
	}
	return contract.DataSet{}, false
}

// Held yields every version whose bytes this device needs, those it has not said yet too. Of a pack that a program deleted here
// only the manifest is needed: the next version goes on from its lines.
func (l *Layer) Held() iter.Seq[contract.DataSet] {
	l.mu.Lock()
	defer l.mu.Unlock()
	var all []contract.DataSet
	for _, sets := range l.sets {
		for path, s := range sets {
			if s.Here != nil && !s.gone() {
				here := *s.Here
				here.Path = path
				all = append(all, here)
			}
			if s.Next != nil {
				all = append(all, *s.Next)
			}
			went := s.Was
			if s.gone() {
				went = s.Here
			}
			if went != nil && went.Kind == contract.DataPack {
				was := *went
				was.Path, was.DeletedAt = path, &was.ChangedAt
				all = append(all, was)
			}
		}
	}
	for _, files := range l.let {
		for _, let := range files {
			if let.Set != nil {
				all = append(all, *let.Set)
			}
		}
	}
	return slices.Values(all)
}

// Stat is the file at a space path as the version Here left it. A change that settled since and is not answered does not
// show: what is on the disk is another file then, and nothing may replace it unseen.
func (l *Layer) Stat(spaceID, file string) (st contract.DataStat, set string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.db.View(func(tx *bolt.Tx) error {
		set, st, _, ok = unpackFile(file, leftBy(tx, spaceID, file))
		return nil
	})
	if s := l.sets[spaceID][set]; !ok || s == nil || s.Here == nil || s.Op != "" {
		return contract.DataStat{}, "", false
	}
	return st, set, true
}

// leftBy is the record of a file as the version Here left it.
func leftBy(tx *bolt.Tx, spaceID, file string) []byte {
	b := tx.Bucket([]byte(spaceID))
	if b == nil {
		return nil
	}
	v := b.Bucket([]byte("files")).Get([]byte(file))
	set, _, _, _ := unpackFile(file, v)
	if was := b.Bucket([]byte("before")).Get([]byte(file)); v == nil && was != nil || isOf(set, file, was) {
		return was
	}
	return v
}

// Made reports whether that file settled here, and did not come with a version of another device.
func (l *Layer) Made(spaceID, file string) (made bool) {
	_ = l.db.View(func(tx *bolt.Tx) error {
		v := leftBy(tx, spaceID, file)
		made = len(v) == fileRecordBytes && v[fileRecordBytes-1]&isMade != 0
		return nil
	})
	return made
}

// Begin saves steps of one space before the disk changes, all in one transaction. conflict for a version that is deleted here
// while the router has not heard of it: a program that starts again gets it ordered once more, and the delete would be undone.
func (l *Layer) Begin(steps ...contract.DataStep) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(steps) == 0 {
		return nil
	}
	for _, s := range steps {
		if n := l.sets[s.Set.SpaceID][s.Set.Path]; s.Op == contract.DataStepPlace && n != nil && n.gone() && n.Here != nil && n.Here.Version >= s.Set.Version {
			return contract.NewError(contract.CodeConflict, "this version is deleted here, and that is still to be said")
		}
	}
	if err := l.change(steps[0].Set.SpaceID, func(r *records) error {
		for _, s := range steps {
			if err := putJSON(r.steps, s.Set.Path, s); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, s := range steps {
		l.step(s, true)
	}
	return nil
}

// step keeps the open steps in memory. l.mu is held.
func (l *Layer) step(s contract.DataStep, open bool) {
	if l.steps[s.Set.SpaceID] == nil {
		l.steps[s.Set.SpaceID] = map[string]contract.DataStep{}
	}
	if l.steps[s.Set.SpaceID][s.Set.Path] = s; !open {
		delete(l.steps[s.Set.SpaceID], s.Set.Path)
	}
}

// End saves what the disk shows after a step and closes it. What changed here and was not said is found again by the next
// look, as a change of the version that is here now.
func (l *Layer) End(s contract.DataStep, here *contract.DataSet, files iter.Seq2[string, contract.DataStat], copies map[string]contract.ConflictOf) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	at := s.Set.Path
	was := l.sets[s.Set.SpaceID][at]
	err := l.change(s.Set.SpaceID, func(r *records) error {
		if was != nil && (was.Here == nil || was.gone()) { // what is here comes from no version: the next look finds it as new
			if err := r.forget(at); err != nil {
				return err
			}
		}
		packs := map[string][]string{} // those whose files these were, with the ones that were made here
		takes := func(path string) {
			was := r.files.Get([]byte(path))
			if set, _, _, ok := unpackFile(path, was); ok && set != at && set != path {
				made := packs[set]
				if was[fileRecordBytes-1]&isMade != 0 {
					made = append(made, path)
				}
				packs[set] = made
			}
		}
		if s.From != "" {
			takes(at)
			if err := r.move(s.From, at); err != nil {
				return err
			}
			if err := r.save(s.From, l.past(s.Set.SpaceID, s.From, s.Set.Kind)); err != nil {
				return err
			}
		}
		if err := r.back(at); err != nil {
			return err
		}
		if files != nil {
			for path, st := range files {
				takes(path)
				if err := r.before.Delete([]byte(path)); err != nil {
					return err
				}
				var now *contract.DataStat
				if st != (contract.DataStat{}) {
					now = &st
				}
				if err := r.put(at, path, now, 0, false); err != nil {
					return err
				}
			}
		}
		for path, c := range copies {
			if err := putJSON(r.copies, path, c); err != nil {
				return err
			}
		}
		if err := r.steps.Delete([]byte(at)); err != nil {
			return err
		}
		if here == nil {
			if err := r.forget(at); err != nil {
				return err
			}
			return r.save(at, l.past(s.Set.SpaceID, at, s.Set.Kind))
		}
		now := *here
		n := &set{Kind: now.Kind, Here: &now}
		n.Bare = n.Kind == contract.DataPack && !r.any(at)
		for path, made := range packs {
			if s := l.sets[s.Set.SpaceID][path]; s != nil && !s.gone() {
				n := *s
				if n.Bare = !r.any(path); l.counts(s) {
					n.Out = slices.Concat(s.Out, made)
				}
				if err := r.save(path, &n); err != nil {
					return err
				}
			}
		}
		return r.save(at, n)
	})
	if err == nil {
		l.step(s, false)
		l.touch(s.Set.SpaceID, at, s.From)
		l.touch(s.Set.SpaceID, slices.Collect(maps.Keys(copies))...)
	}
	return err
}

// Steps are the steps a crash left open.
func (l *Layer) Steps() ([]contract.DataStep, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []contract.DataStep
	for _, steps := range l.steps {
		for _, s := range steps {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b contract.DataStep) int {
		return strings.Compare(a.Set.SpaceID+"/"+a.Set.Path, b.Set.SpaceID+"/"+b.Set.Path)
	})
	return out, nil
}

// stepAt reports whether one of the steps changes what is at a path: a data set there or around it, or a conflict copy that it
// makes beside a file. What else is in the folder of a file is no part of its step.
func stepAt(steps map[string]contract.DataStep, path string) bool {
	for _, s := range steps {
		if isUnder(path, s.Set.Path) || s.From != "" && isUnder(path, s.From) ||
			s.Set.Kind == contract.DataFileSet && lfsync.IsConflictPath(path, s.Set.Path) {
			return true
		}
	}
	return false
}

func isUnder(p, dir string) bool { return dir == "" || p == dir || strings.HasPrefix(p, dir+"/") }

// load reads the data sets and the open steps of every space into memory.
func (l *Layer) load() error {
	return l.db.View(func(tx *bolt.Tx) error {
		return tx.ForEach(func(name []byte, b *bolt.Bucket) error {
			sets, let := map[string]*set{}, map[string]letGo{}
			l.sets[string(name)], l.let[string(name)] = sets, let
			if err := b.Bucket([]byte("sets")).ForEach(func(k, v []byte) error {
				s := &set{}
				sets[string(k)] = s
				return json.Unmarshal(v, s)
			}); err != nil {
				return err
			}
			if err := b.Bucket([]byte("let")).ForEach(func(k, v []byte) error {
				var g letGo
				err := json.Unmarshal(v, &g)
				let[string(k)] = g
				return err
			}); err != nil {
				return err
			}
			return b.Bucket([]byte("steps")).ForEach(func(_, v []byte) error {
				var s contract.DataStep
				err := json.Unmarshal(v, &s)
				if err == nil {
					l.step(s, true)
				}
				return err
			})
		})
	})
}
