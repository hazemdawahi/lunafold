package data

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"iter"
	"slices"
	"strings"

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
	// Behind: the record keeper has a version that nothing here comes from. It has to be placed before Next is said.
	Behind bool `json:"behind,omitempty"`
	// Op is said before Next: a delete, a drop, or a move from From.
	Op   contract.DataOp `json:"op,omitempty"`
	From string          `json:"from,omitempty"`
	// Was is the version that a program deleted here while others keep it. What comes to the path next is a change of that one
	// (data.md §4.3). While nothing came, the record has nothing else.
	Was *contract.DataSet `json:"was,omitempty"`
	// Said are the manifest ids of versions that were here since Here and are not answered: the record keeper can have one of
	// them, when only its answer was lost.
	Said []string `json:"said,omitempty"`
	// Old is the manifest id of the version that went to the trash last, so that none goes twice.
	Old string `json:"old,omitempty"`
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

// anew makes what is here a data set of its own at path, which the record keeper does not know there. self is this device.
func (s *set) anew(path, self string) {
	v := *s.last()
	v.Path, v.Version, v.Origin, v.Home = path, 0, self, self
	s.Next, s.Here, s.Was, s.Op, s.From, s.Behind, s.Said = &v, nil, nil, "", "", false, nil
}

// change is what the record keeper has not answered yet; ok is false when there is nothing to say.
func (s *set) change(spaceID, path string) (c contract.DataChange, ok bool) {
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
		c.Op, c.ConflictOf = contract.DataPut, v.ConflictOf
	}
	c.ManifestID, c.Size, c.Files = v.ManifestID, &v.Size, &v.Files
	return c, true
}

// records are the records of one space in a transaction.
type records struct {
	space *bolt.Bucket
	// files has how each file was when its version settled or was placed, by its space path. before has how the version Here of
	// the same data set left those that changed since.
	sets, files, before, copies, steps *bolt.Bucket
	changed                            map[string]*set
}

var keyTree = []byte("tree")

// change runs fn in one transaction on the records of a space; the data sets in memory follow. l.mu is held.
func (l *Layer) change(spaceID string, fn func(r *records) error) error {
	r := &records{changed: map[string]*set{}}
	err := l.db.Update(func(tx *bolt.Tx) (err error) {
		if r.space, err = tx.CreateBucketIfNotExists([]byte(spaceID)); err != nil {
			return err
		}
		for name, b := range map[string]**bolt.Bucket{"sets": &r.sets, "files": &r.files, "before": &r.before, "copies": &r.copies, "steps": &r.steps} {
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
		l.sets[spaceID] = map[string]*set{}
	}
	for path, s := range r.changed {
		if l.sets[spaceID][path] = s; s == nil {
			delete(l.sets[spaceID], path)
		}
	}
	return nil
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
func packFile(set string, st *contract.DataStat) []byte {
	b := binary.BigEndian.AppendUint16(make([]byte, 0, 35), uint16(len(set)))
	if st == nil {
		return b
	}
	for _, n := range [...]uint64{uint64(st.Size), uint64(st.MtimeNs), st.Ino, uint64(st.BirthNs)} {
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
)

// unpackFile reads the record of the file at path; ok is false when it has no stat.
func unpackFile(path string, b []byte) (set string, st contract.DataStat, ok bool) {
	if len(b) < 2 || int(binary.BigEndian.Uint16(b)) > len(path) {
		return "", st, false
	}
	set = path[:binary.BigEndian.Uint16(b)]
	if len(b) != 35 {
		return set, st, false
	}
	n := func(i int) uint64 { return binary.BigEndian.Uint64(b[2+8*i:]) }
	return set, contract.DataStat{Size: int64(n(0)), MtimeNs: int64(n(1)), Ino: n(2), BirthNs: int64(n(3)), Exec: b[34]&isExec != 0,
		Mounted: b[34]&isMounted != 0}, true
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

// isOf reports whether v, the record of the file at path, is one of a data set.
func isOf(set, path string, v []byte) bool {
	at, _, _ := unpackFile(path, v)
	return v != nil && at == set
}

// put notes how a file of a data set is now, nil when it is gone. The first time after the version Here, that one's stat goes to
// before.
func (r *records) put(set, path string, st *contract.DataStat, here bool) error {
	key := []byte(path)
	if here && !isOf(set, path, r.before.Get(key)) {
		old := bytes.Clone(r.files.Get(key))
		if !isOf(set, path, old) {
			old = packFile(set, nil)
		}
		if err := r.before.Put(key, old); err != nil {
			return err
		}
	}
	if st == nil {
		return r.files.Delete(key)
	}
	return r.files.Put(key, packFile(set, st))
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
	var was []byte
	_ = l.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte(spaceID)); b != nil {
			was = bytes.Clone(b.Get(keyTree))
		}
		return nil
	})
	switch {
	case lfsync.SameTree(string(was), identity, l.db.Path()):
		return true, nil
	case was != nil && len(l.sets[spaceID]) > 0:
		return false, nil
	}
	return true, l.change(spaceID, func(r *records) error { return r.space.Put(keyTree, []byte(identity)) })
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
			if s.Was != nil && s.Was.Kind == contract.DataPack {
				was := *s.Was
				was.DeletedAt = &was.ChangedAt
				all = append(all, was)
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
		b := tx.Bucket([]byte(spaceID))
		if b == nil {
			return nil
		}
		v := b.Bucket([]byte("files")).Get([]byte(file))
		set, st, ok = unpackFile(file, v)
		if was := b.Bucket([]byte("before")).Get([]byte(file)); v == nil && was != nil || isOf(set, file, was) {
			set, st, ok = unpackFile(file, was)
		}
		return nil
	})
	if s := l.sets[spaceID][set]; !ok || s == nil || s.Here == nil || s.Op != "" {
		return contract.DataStat{}, "", false
	}
	return st, set, true
}

// Begin saves steps of one space before the disk changes, all in one transaction.
func (l *Layer) Begin(steps ...contract.DataStep) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(steps) == 0 {
		return nil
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
	err := l.change(s.Set.SpaceID, func(r *records) error {
		if s.From != "" {
			if err := r.move(s.From, at); err != nil {
				return err
			}
			if err := r.save(s.From, nil); err != nil {
				return err
			}
		}
		if err := r.back(at); err != nil {
			return err
		}
		if files != nil {
			for path, st := range files {
				if err := r.before.Delete([]byte(path)); err != nil {
					return err
				}
				var now *contract.DataStat
				if st != (contract.DataStat{}) {
					now = &st
				}
				if err := r.put(at, path, now, false); err != nil {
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
			return r.save(at, nil)
		}
		now := *here
		return r.save(at, &set{Kind: now.Kind, Here: &now})
	})
	if err == nil {
		l.step(s, false)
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
			sets := map[string]*set{}
			l.sets[string(name)] = sets
			if err := b.Bucket([]byte("sets")).ForEach(func(k, v []byte) error {
				s := &set{}
				sets[string(k)] = s
				return json.Unmarshal(v, s)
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
