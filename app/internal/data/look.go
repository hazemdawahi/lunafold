package data

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"hash/maphash"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Look is what a look at a space found out.
type Look struct {
	// Changes are all that the record keeper has not answered yet: the moves, then the rest, each by path.
	Changes []contract.DataChange
	// Needed are the files a session waits for (data.md §2.1, rows 3 and 5).
	Needed []string
	// Waiting counts the files that changed and are not settled. Look again after dataSettleMs when there are any.
	Waiting int
	// Left are the files that no manifest can hold, with the rule their name breaks, and those that cannot be read.
	Left map[string]string
	// Ordinary are the files of data sets here that the rule does not call data any more. The records keep them, so nobody
	// takes them for deleted: the file sync has to have them first, and the answer to a drop then ends the record.
	Ordinary []string
}

// sight is what the last look at a space saw: when, and by a hash of their path the files whose time alone does not say that
// they are settled, and since when each file that is not settled has been waiting.
type sight struct {
	at    time.Time
	waits map[uint64]wait
	late  map[uint64]time.Time
}

// wait is how such a file looked, and since when.
type wait struct {
	stat  uint64
	since time.Time
}

var seed = maphash.MakeSeed()

// view is one look at a space.
type view struct {
	l    *Layer
	id   string
	t    *lfsync.DataTree
	k    contract.DataKeeper
	now  time.Time
	last *sight // nil: the first look of this process
	look Look

	// recs, steps, copies and files are the records as the look began; files are sorted by path.
	recs   map[string]*set
	steps  map[string]contract.DataStep
	copies map[string]contract.ConflictOf
	files  []file
	// fresh: no look saw this tree yet, so what is missing in it was not deleted (state.md §9). other: the records are of
	// another tree, and nothing here comes from the versions they name.
	fresh, other bool

	sets    map[string]*found
	loose   map[string][]lfsync.DataEntry // the small files of a data folder that are in no data set yet, by path
	small   map[string]int                // all small files of a data folder
	unknown []string                      // nobody can say what is at or below these paths
	names   map[string]bool               // the new files, by DataTree.Key; nil: not needed yet
	waits   map[uint64]wait
	late    map[uint64]time.Time

	open  map[string]bool // files open for writing, by DataTree.Key; nil: not asked yet
	blind bool            // nobody could tell
	queue []saving
	read  int64 // bytes read for what is in queue
}

type stat struct {
	path string
	st   contract.DataStat
}

// file is a file as the records have it.
type file struct {
	stat
	set  string
	seen bool // by the walk
}

// found is what a look found of one data set.
type found struct {
	path    string
	kind    contract.DataKind
	rec     *set // nil: a new one
	files   int  // recorded files
	changed []lfsync.DataEntry
	gone    []*file
	left    []*file           // they have a data set of their own from now on
	same    *contract.DataSet // the one changed file has the bytes of this version
	saved   bool              // the records follow what was found
}

// saving is a change of the records of the data sets at paths.
type saving struct {
	paths []string
	fn    func(r *records) error
}

// Look finds what changed in a space's data since the last look, reads what settled, and returns all that the record keeper
// has to hear. A file whose size, time and inode are the recorded ones is not read.
func (l *Layer) Look(ctx context.Context, spaceID string, t *lfsync.DataTree, k contract.DataKeeper) (Look, error) {
	l.looking.Lock()
	defer l.looking.Unlock()
	v := &view{l: l, id: spaceID, t: t, k: k, now: l.o.Clock.Now(), last: l.seen[spaceID], look: Look{Left: map[string]string{}},
		sets: map[string]*found{}, loose: map[string][]lfsync.DataEntry{}, small: map[string]int{}, waits: map[uint64]wait{},
		late: map[uint64]time.Time{}}
	tree, err := t.Identity()
	if err == nil {
		err = v.load(tree)
	}
	if err == nil {
		err = t.Walk(ctx, func(p string) bool { return v.file(p) != nil }, v.entry)
	}
	if err == nil && t.Empty() && len(v.files) > 0 {
		err = contract.NewError(contract.CodeInvalidState, "the workspace's folder is suddenly empty") // a disk that is not there (state.md §9)
	}
	if err != nil {
		return Look{}, err
	}
	v.missing()
	if err := v.split(); err != nil {
		return Look{}, err
	}
	v.packMoves()
	v.group()
	v.fileMoves()
	// Packs first: a file that grew out of one is a data set of its own only after its line went.
	for _, s := range slices.SortedFunc(maps.Values(v.sets), func(a, b *found) int {
		return cmp.Or(strings.Compare(string(b.kind), string(a.kind)), strings.Compare(a.path, b.path))
	}) {
		if err == nil && !stepAt(v.steps, s.path) {
			err = cmp.Or(v.settle(ctx, s), ctx.Err())
		}
	}
	if err == nil {
		v.save(nil, func(r *records) error { return v.finish(r, tree) })
	}
	if ferr := v.flush(); ferr != nil || err != nil {
		return Look{}, cmp.Or(err, ferr)
	}
	l.seen[spaceID] = &sight{at: v.now, waits: v.waits, late: v.late}

	l.mu.Lock()
	defer l.mu.Unlock()
	if v.other {
		clear(l.steps[spaceID]) // as finish did
	}
	for _, moves := range []bool{true, false} {
		for _, path := range slices.Sorted(maps.Keys(l.sets[spaceID])) {
			c, ok := l.sets[spaceID][path].change(spaceID, path)
			if ok && (c.Op == contract.DataMove) == moves && !stepAt(l.steps[spaceID], path) {
				v.look.Changes = append(v.look.Changes, c)
			}
		}
	}
	return v.look, nil
}

// load reads the records of the space.
func (v *view) load(tree string) error {
	v.l.mu.Lock()
	defer v.l.mu.Unlock()
	v.recs, v.steps, v.copies = maps.Clone(v.l.sets[v.id]), maps.Clone(v.l.steps[v.id]), map[string]contract.ConflictOf{}
	return v.l.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(v.id))
		if b == nil {
			return nil
		}
		was := b.Get(keyTree)
		v.fresh = was == nil || !lfsync.SameTree(string(was), tree, v.l.db.Path())
		if v.other = v.fresh && was != nil; v.other {
			v.steps = nil // they were of the old tree, and none begins in this one before the look is over (InTree)
		}
		if err := b.Bucket([]byte("copies")).ForEach(func(k, c []byte) error {
			var of contract.ConflictOf
			err := json.Unmarshal(c, &of)
			v.copies[string(k)] = of
			return err
		}); err != nil {
			return err
		}
		return b.Bucket([]byte("files")).ForEach(func(k, r []byte) error {
			path := string(k)
			if set, st, ok := unpackFile(path, r); ok && v.recs[set] != nil {
				v.files = append(v.files, file{stat: stat{path, st}, set: set})
			}
			return nil
		})
	})
}

// file is the recorded file at a path, nil for none.
func (v *view) file(path string) *file {
	i, ok := slices.BinarySearchFunc(v.files, path, func(f file, p string) int { return strings.Compare(f.path, p) })
	if !ok {
		return nil
	}
	return &v.files[i]
}

// unchanged reports a file that nothing wrote since (state.md §8.1), and that has the same mode.
func unchanged(a, b contract.DataStat) bool { return a.SameFile(b) && a.Exec == b.Exec }

func isSmall(e lfsync.DataEntry) bool {
	return e.Folder != "" && contract.IsSmallDataFile(e.Path, e.Stat.Size)
}

// have is what this look found of the data set at a path so far. When one of the other kind is recorded there, that one has
// to go first: what is found of the new one counts only after its delete is answered.
func (v *view) have(path string, kind contract.DataKind) *found {
	if s := v.sets[path]; s != nil && s.kind == kind {
		return s
	}
	s := &found{path: path, kind: kind, rec: v.recs[path]}
	if s.rec == nil || s.rec.Kind == kind || s.rec.empty() {
		v.sets[path] = s
	}
	return s
}

// entry takes a data file from the walk to its data set (data.md §2.3).
func (v *view) entry(e lfsync.DataEntry) error {
	switch {
	case e.Unknown:
		v.unknown = append(v.unknown, e.Path)
		return nil
	case e.Rule != "":
		v.look.Left[e.Path] = e.Rule
		return nil
	case stepAt(v.steps, e.Path):
		return nil
	}
	if e.Class == contract.DataNeeded {
		v.look.Needed = append(v.look.Needed, e.Path)
	}
	small := isSmall(e)
	if small {
		v.small[e.Folder]++
	}
	r := v.file(e.Path)
	if r == nil {
		r = v.file(e.Own)
	}
	if _, copied := v.copies[e.Own]; r == nil && small && !copied {
		v.loose[e.Folder] = append(v.loose[e.Folder], e)
		return nil
	}
	if r != nil {
		r.seen = true
		s := v.have(r.set, v.recs[r.set].Kind)
		switch {
		case s.kind == contract.DataPack && !small:
			s.left = append(s.left, r) // it grew
			v.own(e)
		case !unchanged(e.Stat, r.st):
			s.changed = append(s.changed, e)
		}
		return nil
	}
	v.own(e)
	return nil
}

// own makes a file a data set of its own.
func (v *view) own(e lfsync.DataEntry) {
	if e.Own == "" {
		v.look.Left[e.Path] = "nfc"
		return
	}
	s := v.have(e.Own, contract.DataFileSet)
	s.changed = append(s.changed, e)
}

// missing looks for the recorded files that the walk did not find.
func (v *view) missing() {
	for path, rec := range v.recs {
		if !rec.empty() {
			v.have(path, rec.Kind)
		}
	}
	for i := range v.files {
		f := &v.files[i]
		s := v.sets[f.set]
		if s.files++; f.seen || stepAt(v.steps, f.path) {
			continue
		}
		gone, err := v.t.Gone(f.path, f.st)
		unknown := err != nil || slices.ContainsFunc(v.unknown, func(dir string) bool { return isUnder(f.path, dir) })
		switch {
		case unknown && !v.other: // nobody can say, so it stays as it is
		case unknown || gone || v.respelled(f.path):
			s.gone = append(s.gone, f)
		default:
			v.look.Ordinary = append(v.look.Ordinary, f.path)
		}
	}
}

// respelled reports whether a file that is there is one of the new ones: on a disk that folds names data/a.txt opens what is
// called Data/A.txt now.
func (v *view) respelled(path string) bool {
	if v.t.Key("A") == "A" {
		return false
	}
	if v.names == nil {
		v.names = map[string]bool{}
		for _, files := range v.loose {
			for _, e := range files {
				v.names[v.t.Key(e.Path)] = true
			}
		}
		for _, s := range v.sets {
			for _, e := range s.changed {
				if v.file(s.file(e)) == nil {
					v.names[v.t.Key(e.Path)] = true
				}
			}
		}
	}
	return v.names[v.t.Key(path)]
}

// allGone reports a recorded data set of which nothing is left at its path.
func (s *found) allGone() bool {
	return s.rec != nil && len(s.changed) == 0 && len(s.gone)+len(s.left) == s.files
}

// split takes back the moves that nobody answered and that something came between: the data set moved on or went, or another
// one is at the old path. The record keeper hears of two things then that hold whether it knows the move or not: what is
// here is a data set of its own, and at the old path it is gone.
func (v *view) split() error {
	var touched []string
	for path, s := range v.sets {
		if s.rec == nil || s.rec.Op != contract.DataMove || stepAt(v.steps, path) {
			continue
		}
		from, here := s.rec.From, s.rec.Here
		if !s.allGone() && !v.comes(from) {
			continue
		}
		n := *s.rec
		n.anew(path, v.l.o.Self())
		n.Said = []string{here.ManifestID}
		v.save([]string{path, from}, func(r *records) error {
			return errors.Join(r.settled(path), r.save(path, &n),
				r.save(from, &set{Kind: s.kind, Here: here, Op: contract.DataDelete, Old: here.ManifestID}))
		})
		touched = append(touched, path, from)
	}
	if err := v.flush(); err != nil {
		return err
	}
	v.l.mu.Lock()
	defer v.l.mu.Unlock()
	for _, path := range touched {
		rec := v.l.sets[v.id][path]
		if rec == nil {
			delete(v.recs, path)
			continue
		}
		v.recs[path] = rec
		v.have(path, rec.Kind).rec = rec
	}
	return nil
}

// comes reports whether something new is at a path: a file, or the small files of a data folder.
func (v *view) comes(path string) bool {
	if s := v.sets[path]; s != nil && len(s.changed) > 0 {
		return true
	}
	for folder, files := range v.loose {
		if _, ok := slices.BinarySearchFunc(files, path, byPath); ok || folder == path {
			return true
		}
	}
	return false
}

func byPath(e lfsync.DataEntry, path string) int { return strings.Compare(e.Path, path) }

// packMoves finds the packs whose folder has another path now: a new data folder has one of their files at the same place
// (data.md §4.3). What else changed in it is for the next look.
func (v *view) packMoves() {
	for path, s := range v.sets {
		if len(v.loose) == 0 {
			return
		}
		if s.kind != contract.DataPack || !s.allGone() || s.rec.Part || stepAt(v.steps, path) {
			continue
		}
		for _, f := range s.gone {
			if to := v.folderWith(f.path[len(path):], f.st); to != "" {
				delete(v.loose, to)
				delete(v.sets, path)
				v.move(s, to)
				break
			}
		}
	}
}

// folderWith is the data folder without a pack that has this very file at rel, "" for none.
func (v *view) folderWith(rel string, st contract.DataStat) string {
	for folder, files := range v.loose {
		i, ok := slices.BinarySearchFunc(files, folder+rel, byPath)
		if rec := v.recs[folder]; ok && (rec == nil || rec.empty() || rec.Kind == contract.DataPack && rec.gone()) && unchanged(files[i].Stat, st) {
			return folder
		}
	}
	return ""
}

// group gives the small files that are in no data set one: the pack of their folder when it has one or enough of them, else
// each its own.
func (v *view) group() {
	for folder, files := range v.loose {
		if rec := v.recs[folder]; v.small[folder] > v.l.packMin || rec != nil && rec.Kind == contract.DataPack && !rec.gone() {
			s := v.have(folder, contract.DataPack)
			s.changed = append(s.changed, files...)
			slices.SortFunc(s.changed, func(a, b lfsync.DataEntry) int { return strings.Compare(a.Path, b.Path) })
			continue
		}
		for _, e := range files {
			v.own(e)
		}
	}
}

// fileMoves finds, by the file itself, the data sets of one file that have another path now, and the new files whose bytes this
// device has read under another name: neither a rename nor a second name reads anything.
func (v *view) fileMoves() {
	of := func(st contract.DataStat) contract.DataStat {
		st.Exec, st.Locked = false, false
		return st
	}
	byID := map[contract.DataStat]*file{}
	for i := range v.files {
		if f := &v.files[i]; f.set == f.path {
			byID[of(f.st)] = f
		}
	}
	for path, s := range v.sets {
		if s.kind != contract.DataFileSet || len(s.changed) != 1 {
			continue
		}
		f := byID[of(s.changed[0].Stat)]
		if f == nil || f.path == path || !unchanged(s.changed[0].Stat, f.st) || stepAt(v.steps, f.path) {
			continue
		}
		from := v.sets[f.path]
		if _, copied := v.copies[path]; s.rec == nil && !copied && from != nil && from.allGone() {
			delete(v.sets, f.path)
			delete(v.sets, path)
			v.move(from, path)
			continue
		}
		s.same = v.recs[f.path].last()
	}
}

// move gives a data set its new path. While something about it is not answered, the record keeper hears of a new one there, and
// that the old one is gone.
func (v *view) move(s *found, to string) {
	n, was := *s.rec, v.recs[to]
	var old *set
	if n.Here != nil && len(n.heard()) == 0 && was == nil {
		n.Op, n.From = contract.DataMove, s.path
	} else {
		old = &set{Kind: s.kind, Here: n.Here, Op: contract.DataDelete, Said: n.heard(), Old: n.whole().ManifestID}
		if n.anew(to, v.l.o.Self()); was != nil {
			n.Here, n.Was, n.Said = was.Here, was.Was, was.heard()
		}
	}
	v.save([]string{s.path, to}, func(r *records) error {
		err := errors.Join(r.move(s.path, to), r.save(s.path, old), r.save(to, &n))
		if old != nil {
			err = errors.Join(err, r.settled(to))
		}
		return err
	})
}

// settle decides what a look says about one data set (data.md §2.4, §4.3).
func (v *view) settle(ctx context.Context, s *found) error {
	// The next version takes what is settled. A file that is not keeps its line, and a new one is left out: one log that a
	// training writes to for a week holds back no other result. Nobody wants half of a dataset, so an input folder waits for
	// all of its files, a day at most for one that never rests.
	waiting, hold := 0, false
	unsettled := func(path string, settled bool) bool {
		if !settled {
			waiting++
			hold = hold || s.kind == contract.DataFileSet || contract.IsInputFolder(s.path) && !v.restless(path)
		}
		return !settled
	}
	all := s.allGone()
	if !all && !v.goneCounts(s) {
		s.gone = nil // their lines stay
	}
	gone := slices.DeleteFunc(slices.Clone(s.gone), func(f *file) bool {
		return unsettled(f.path, v.fresh || v.settled(f.path, nil, false))
	})
	if all {
		if v.look.Waiting += waiting; waiting == 0 && !s.rec.gone() {
			v.vanish(ctx, s)
		}
		return nil
	}
	if was := v.file(s.path); was != nil && was.set != s.path {
		if pack := v.sets[was.set]; pack == nil || !pack.saved {
			v.look.Waiting++ // its line in the pack has to go first
			return nil
		}
	}
	s.gone = gone
	s.changed = slices.DeleteFunc(s.changed, func(e lfsync.DataEntry) bool {
		return unsettled(e.Path, v.settled(e.Path, &e.Stat, !isSmall(e) || v.file(e.Path) != nil) && !v.written(ctx, e))
	})
	if v.look.Waiting += waiting; hold {
		s.changed, s.gone = nil, nil // but a file that left the pack leaves it now: no file is in two data sets
	}
	if len(s.changed)+len(s.gone)+len(s.left) == 0 {
		return nil
	}
	return v.version(ctx, s)
}

// restless reports whether a file that is not settled has not been for dataShortLivedMs, as far as this process knows.
func (v *view) restless(path string) bool {
	key, since := maphash.String(seed, path), v.now
	if v.last != nil {
		if t, ok := v.last.late[key]; ok {
			since = t
		}
	}
	v.late[key] = since
	return v.now.Sub(since) >= contract.DataShortLivedMs*time.Millisecond
}

// goneCounts reports whether a file that is gone from a pack here goes from its next version (data.md §4.3). In another tree
// it does: that version comes from none, so nobody takes it for a delete.
func (v *view) goneCounts(s *found) bool {
	last := s.rec.from()
	return v.other || !v.fresh && (v.l.o.Role == contract.DeviceLaptop || last != nil && last.Origin == v.l.o.Self())
}

// settled reports whether a file has looked as it does, or has been missing (st nil), for dataSettleMs. dated: its time alone can
// say so. For a small file that is new, it can only when the file was written since the last look: one that comes with an
// older time can be the first of an archive that is being unpacked.
func (v *view) settled(path string, st *contract.DataStat, dated bool) bool {
	quiet := func(at time.Time) bool { return v.now.Sub(at) >= contract.DataSettleMs*time.Millisecond }
	w := wait{since: v.now}
	if st != nil {
		w.stat = maphash.Comparable(seed, *st)
		if written := time.Unix(0, st.MtimeNs); quiet(written) && dated {
			return true
		} else if quiet(written) && v.last != nil && !written.Before(v.last.at) {
			w.since = written
		}
	}
	key := maphash.String(seed, path)
	if v.last != nil {
		if old, ok := v.last.waits[key]; ok && old.stat == w.stat {
			w = old
		}
	}
	v.waits[key] = w // also of one that settled: the others of its pack may not have
	return quiet(w.since)
}

// written reports whether a program has a file open for writing. When nobody can say, one has.
func (v *view) written(ctx context.Context, e lfsync.DataEntry) bool {
	if v.open == nil {
		v.open = map[string]bool{}
		held, err := v.l.o.Use(ctx, v.t.Root())
		if v.blind = err != nil; v.blind {
			v.l.o.Logger.Warn("nobody can say who writes to the big files, so they wait", "err", err)
		}
		for _, o := range held {
			if o.Writing {
				v.open[v.t.Key(o.Path)] = true
			}
		}
	}
	return v.blind || len(v.open) > 0 && v.open[v.t.Key(v.t.Root()+"/"+e.Path)]
}

// vanish notes that a data set is gone from its path. It is a delete when a program removed its files, or other data sets here
// have them now. In another tree, or when no record says where they went, this device only has no copy: a drop. What was kept
// of it waits in the trash all the same.
func (v *view) vanish(ctx context.Context, s *found) {
	n := &set{Kind: s.kind, Here: s.rec.Here, Op: contract.DataDrop, Said: s.rec.heard()}
	if removed := len(s.gone) > 0; removed && !v.fresh || !removed && (len(s.left) > 0 || v.file(s.path) != nil) {
		n.Op = contract.DataDelete
	}
	if old := s.rec.whole(); old != nil {
		if n.Old = old.ManifestID; !v.past(ctx, s, old, true) {
			return
		}
	}
	if n.Here == nil && len(n.Said) == 0 {
		n = nil // nobody can have heard of it
	}
	s.saved = true
	v.save([]string{s.path}, func(r *records) error { return errors.Join(r.forget(s.path), r.save(s.path, n)) })
}

// past puts a version that was here into the trash, once. When that fails the records stay as they are, and the next look tries
// again.
func (v *view) past(ctx context.Context, s *found, old *contract.DataSet, deleted bool) bool {
	if old.ManifestID == s.rec.Old {
		return true
	}
	at := *old
	at.Path = s.path
	err := v.k.Past(ctx, at, deleted)
	if err != nil {
		v.l.o.Logger.Warn("a version of a big file did not get into the trash", "err", err)
	}
	return err == nil || contract.IsCode(err, contract.CodeNotFound) // without its manifest it never will
}

// version makes the next version of a data set and saves it.
func (v *view) version(ctx context.Context, s *found) error {
	m, read, part, err := v.manifest(ctx, s)
	if part {
		v.look.Waiting++
	}
	if err != nil || m.Files == 0 || part && s.kind == contract.DataFileSet {
		return err
	}
	n := &set{Kind: s.kind}
	back := false // its files were gone
	if s.rec != nil {
		if *n = *s.rec; n.gone() {
			n.Op, back = "", true
		}
	}
	n.Kind = s.kind
	here := n.Here
	old := s.rec.whole()
	if v.other {
		n.Was = nil
	}
	switch {
	case old == nil || old.ManifestID == m.ID:
	case v.other:
		// Nothing in another tree comes from the version that was here (state.md §9). The current one is placed first, and what
		// differs is kept beside it.
		if !v.past(ctx, s, old, false) {
			return nil
		}
		n.Old = old.ManifestID
		n.Here, n.Next, n.Said, here = nil, nil, nil, nil
	case !part || old != here:
		// The version before goes to the trash. Here stays kept as long as the record keeper has not answered, so it can wait
		// until the new version is whole.
		if !v.past(ctx, s, old, false) {
			return nil
		}
		if n.Old = old.ManifestID; old != here {
			n.Said = s.rec.heard()
		}
	}
	if n.Old == m.ID {
		n.Old = "" // it is back
	}
	switch {
	case here != nil && here.ManifestID == m.ID && !back && len(n.Said) == 0:
		n.Next, n.Part = nil, false // only times changed
	case n.Next != nil && !n.Part && n.Next.ManifestID == m.ID:
	default:
		next := contract.DataSet{SpaceID: v.id, Path: s.path, Kind: s.kind, ManifestID: m.ID, Size: m.Size, Files: m.Files,
			Origin: v.l.o.Self(), Home: v.l.o.Self(), ChangedAt: v.now.UnixMilli()}
		if last := cmp.Or(n.Next, here, n.Was); last != nil {
			next.Origin, next.ConflictOf = last.Origin, last.ConflictOf
		} else if of, ok := v.copies[s.path]; ok {
			next.ConflictOf = &of
		}
		n.Next, n.Part = &next, part
	}
	s.saved = true
	v.save([]string{s.path}, func(r *records) error {
		for _, f := range read {
			set, _, ok := unpackFile(f.path, r.files.Get([]byte(f.path)))
			if had := v.file(f.path); ok && set != s.path && (had == nil || had.set != set) {
				return nil // a step put it into another data set since
			}
		}
		differs := here != nil && n.Next != nil
		for _, f := range read {
			if err := r.put(s.path, f.path, &f.st, differs); err != nil {
				return err
			}
		}
		for _, f := range slices.Concat(s.gone, s.left) {
			if err := r.put(s.path, f.path, nil, differs); err != nil {
				return err
			}
		}
		if n.Next == nil {
			if err := r.settled(s.path); err != nil {
				return err
			}
		}
		return errors.Join(r.copies.Delete([]byte(s.path)), r.save(s.path, n))
	})
	if v.read >= contract.DataBatchBytes || len(read) >= contract.DataBatchPieces {
		return v.flush()
	}
	return nil
}

// manifest saves the text of the next version: the lines of the last one for the files that did not change, and new ones for
// those that did, which are read. A file that has to wait keeps the line it had, if any, and then part is true: nobody hears
// of that version, and the next look goes on from it. Files is 0 when there is nothing to save.
func (v *view) manifest(ctx context.Context, s *found) (m contract.DataManifest, read []stat, part bool, err error) {
	if s.same != nil {
		return contract.DataManifest{ID: s.same.ManifestID, Size: s.same.Size, Files: s.same.Files},
			[]stat{{s.path, s.changed[0].Stat}}, false, nil
	}
	// line is the new line of a changed file, old the one it had; nil: none.
	line := func(e lfsync.DataEntry, old *contract.DataFile) *contract.DataFile {
		at := s.file(e)
		f, st, err := contract.DataFile{}, e.Stat, ctx.Err()
		if had := v.file(at); err == nil && old != nil && st.SameFile(had.st) {
			f, f.Exec = *old, st.Exec
		} else if err == nil {
			f, st, err = v.k.Keep(ctx, v.id, at)
			v.read += st.Size
		}
		switch {
		case err == nil && unchanged(st, e.Stat):
			read = append(read, stat{at, st})
			f.Path = s.rel(at)
			return &f
		case errors.Is(err, fs.ErrPermission), errors.Is(err, unix.EIO):
			v.look.Left[at] = "unreadable"
		case s.kind == contract.DataPack && !contract.IsInputFolder(s.path) && ctx.Err() == nil && (err == nil || contract.IsCode(err, contract.CodeConflict)):
			v.look.Waiting++ // it changed as it was read: one more that is not settled
		default:
			part = true
			if err != nil && ctx.Err() == nil && !contract.IsCode(err, contract.CodeConflict) {
				v.l.o.Logger.Warn("a big file could not be read; the next look tries again", "err", err)
			}
		}
		return old
	}
	goes := map[string]bool{}
	for _, f := range slices.Concat(s.gone, s.left) {
		goes[f.path] = true
	}
	// The last manifest is read for the lines that stay.
	stay := s.files - len(goes)
	for _, e := range s.changed {
		if had := v.file(s.file(e)); had != nil && had.set == s.path && !had.st.SameFile(e.Stat) {
			stay--
		}
	}
	last := s.rec.from()
	if last != nil && (last.Kind != s.kind || stay == 0 && v.goneCounts(s)) {
		last = nil
	}
	var lost error
	ended := errors.New("SaveManifest takes no more")
	full := false
	m, err = v.k.SaveManifest(func(yield func(contract.DataFile, error) bool) {
		add := func(f *contract.DataFile) {
			if f != nil && !full {
				full = !yield(*f, nil)
			}
		}
		i := 0
		if last != nil {
			lost = v.k.ReadManifest(*last, func(f contract.DataFile) error {
				for ; i < len(s.changed) && s.rel(s.file(s.changed[i])) < f.Path; i++ {
					add(line(s.changed[i], nil))
				}
				path := s.full(f.Path)
				had := v.file(path)
				switch {
				case i < len(s.changed) && s.rel(s.file(s.changed[i])) == f.Path:
					if had == nil || had.set != s.path {
						add(line(s.changed[i], nil))
					} else {
						add(line(s.changed[i], &f))
					}
					i++
				case !goes[path] && (had == nil || had.set == s.path): // else it is gone, or in another data set by now
					add(&f)
				}
				if full {
					return ended
				}
				return nil
			})
			if lost != nil && !full {
				yield(contract.DataFile{}, lost)
				return
			}
		}
		for ; i < len(s.changed) && !full; i++ {
			add(line(s.changed[i], nil))
		}
	})
	if lost == nil || full {
		if part && len(read) == 0 {
			m.Files = 0
		}
		return m, read, part, err
	}
	v.l.o.Logger.Warn("the manifest of a data set cannot be read; its files are read again", "err", lost)
	v.save([]string{s.path}, func(r *records) error {
		if s.rec.empty() {
			return r.save(s.path, nil) // what is here is new then, and waits for the version that the others have
		}
		for _, f := range r.of(r.files, s.path) {
			_, st, _ := unpackFile(f.path, f.value)
			st.MtimeNs = -1 // no file looks like that
			if err := r.files.Put([]byte(f.path), packFile(s.path, &st)); err != nil {
				return err
			}
		}
		return nil
	})
	return contract.DataManifest{}, nil, true, nil
}

// file is the record path of a file of the data set.
func (s *found) file(e lfsync.DataEntry) string {
	if s.kind == contract.DataFileSet {
		return s.path
	}
	return e.Path
}

// rel is a file's name in the manifest, full the way back.
func (s *found) rel(path string) string {
	if s.kind == contract.DataFileSet {
		return "."
	}
	return path[len(s.path)+1:]
}

func (s *found) full(rel string) string {
	return contract.DataSet{Path: s.path, Kind: s.kind}.FilePath(rel)
}

// finish saves that the records are about this tree now. What Lunafold was about to do in another one is over then, and what a
// program deleted there says nothing of what comes here.
func (v *view) finish(r *records, tree string) error {
	if v.other {
		for path := range v.l.steps[v.id] {
			if err := r.steps.Delete([]byte(path)); err != nil {
				return err
			}
		}
		for path, s := range v.recs {
			if _, new := r.changed[path]; s.empty() && !new && v.l.sets[v.id][path] == s {
				if err := r.save(path, nil); err != nil {
					return err
				}
			}
		}
	}
	return r.space.Put(keyTree, []byte(tree))
}

// save queues a change of the records of the data sets at paths. It is left out when a step or an answer touched one of them
// since the look began: the next look sees what is there then.
func (v *view) save(paths []string, fn func(r *records) error) {
	v.queue = append(v.queue, saving{paths, fn})
}

// flush saves what is queued, in one transaction.
func (v *view) flush() error {
	l := v.l
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(v.queue) == 0 {
		return nil
	}
	err := l.change(v.id, func(r *records) error {
		for _, q := range v.queue {
			if slices.ContainsFunc(q.paths, func(p string) bool {
				return l.sets[v.id][p] != v.recs[p] || !v.other && stepAt(l.steps[v.id], p)
			}) {
				continue
			}
			if err := q.fn(r); err != nil {
				return err
			}
		}
		return nil
	})
	v.queue, v.read = nil, 0
	return err
}
