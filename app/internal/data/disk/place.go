package disk

import (
	"cmp"
	"context"
	"errors"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Place puts versions of one space in place, all of them or none: each is whole here, or deleted everywhere. locked while a
// program uses a copy that is here, or while something in the way takes no change; forbidden for a path that this device's own
// rules keep to itself; invalid_state when bytes are missing, and a new Sink finds out which (data.md §5.4).
func (s *Store) Place(ctx context.Context, sets ...contract.DataSet) error {
	steps := make([]contract.DataStep, len(sets))
	for i, set := range sets {
		steps[i] = contract.DataStep{Op: contract.DataStepPlace, Set: set}
		if set.DeletedAt != nil {
			steps[i].Op = contract.DataStepTrash
		}
	}
	// A file that leaves a pack for a data set of its own goes before it comes.
	slices.SortStableFunc(steps, func(a, b contract.DataStep) int { return strings.Compare(string(b.Set.Kind), string(a.Set.Kind)) })
	return s.take(ctx, steps...)
}

// Move renames the copy at from: set is the version at its new path. Once that one is here, nothing is left to follow.
func (s *Store) Move(ctx context.Context, set contract.DataSet, from string) error {
	return s.take(ctx, contract.DataStep{Op: contract.DataStepMove, Set: set, From: from})
}

// Drop removes this device's copy to free its room. Nothing of it waits in the trash.
func (s *Store) Drop(ctx context.Context, set contract.DataSet) error {
	if err := s.take(ctx, contract.DataStep{Op: contract.DataStepDrop, Set: set}); err != nil {
		return err
	}
	if err := s.named(&set); err != nil {
		return err
	}
	s.ledger.Lock()
	defer s.ledger.Unlock()
	return s.clean(ctx, nil)
}

// take carries out new steps of one space.
func (s *Store) take(ctx context.Context, steps ...contract.DataStep) (err error) {
	for _, st := range steps {
		if err := st.Set.Check(); err != nil {
			return err
		}
		if st.Set.SpaceID != steps[0].Set.SpaceID {
			return contract.NewError(contract.CodeInvalidRequest, "the versions are of more than one workspace")
		}
	}
	if len(steps) == 0 {
		return nil
	}
	s.placing.Lock()
	defer s.placing.Unlock()
	defer full(&err)
	s.resume(ctx)
	var first []contract.DataStep
	for _, st := range steps {
		if h := s.here(st.Set.SpaceID, st.Set.Path); st.Op == contract.DataStepMove && h != nil && h.Version == st.Set.Version {
			return nil // it was followed before, and what is at the old path came there later (D-988)
		}
		if s.overtaken(st) || !s.sourceHere(st) {
			return contract.NewError(contract.CodeConflict, "this device has another version")
		}
		// A pack that is one file by now, or the other way round: one has the name of the other's folder, so the old one goes first.
		if h := s.here(st.Set.SpaceID, st.Set.Path); st.Op == contract.DataStepPlace && h != nil && h.Kind != st.Set.Kind {
			w, ok, err := load[coming](s, onItsWay, wayKey(st.Set.SpaceID, st.Set.Path))
			if err != nil {
				return err
			}
			if !ok || !w.Whole || w.Set.ManifestID != st.Set.ManifestID {
				return notWhole()
			}
			if st.Set.GoneIn <= h.Version {
				return leavesOut()
			}
			first = append(first, contract.DataStep{Op: contract.DataStepTrash, Set: *h})
		}
	}
	if len(first) > 0 {
		if err := s.carryOut(ctx, first, false); err != nil {
			return err
		}
	}
	return s.carryOut(ctx, steps, false)
}

func errLocked() error { return contract.NewError(contract.CodeLocked, "a program uses the files") }

// notYet is the answer to a version of such a device that is without a file which is still in its data set here. That device gives it to
// nobody any more: the file sync has it there, or a rule leaves it out. Once that is so here too, the version comes in.
func notYet(p string) error {
	return contract.NewError(contract.CodeInvalidState, "the version is without a file that is still in it here").WithDetails(map[string]any{"path": p})
}

func notWhole() error {
	return contract.NewError(contract.CodeInvalidState, "the version is not whole here")
}

// leavesOut is the answer to a version that lacks files of the one here, although no laptop and not the origin made any since
// (data.md §4.3).
func leavesOut() error {
	return contract.NewError(contract.CodeInvalidRequest, "the version takes files away that its maker cannot take away")
}

// overtaken reports a step that changes nothing any more: this device has a newer version, or no longer the one that goes.
func (s *Store) overtaken(st contract.DataStep) bool {
	h := s.here(st.Set.SpaceID, st.Set.Path)
	if st.Op == contract.DataStepDrop {
		return h == nil || h.ManifestID != st.Set.ManifestID
	}
	return h != nil && h.Version > st.Set.Version
}

// sourceHere reports whether what a move renames is at its old path. A newer version there has the same bytes and is no part of it.
func (s *Store) sourceHere(st contract.DataStep) bool {
	h := s.here(st.Set.SpaceID, st.From)
	return st.Op != contract.DataStepMove || h != nil && h.ManifestID == st.Set.ManifestID && h.Version < st.Set.Version
}

// resume ends the steps that a crash left open, and clears what it left half made. A step that cannot end now stays open, also
// while a program uses the copy: days can have passed since the crash.
func (s *Store) resume(ctx context.Context) {
	folders, ferr := s.knownFolders()
	for _, f := range folders {
		left, _ := filepath.Glob(f.staging("*"))
		for _, p := range left {
			ferr = errors.Join(ferr, s.unstage(f, strings.TrimPrefix(p, f.staging(""))))
		}
	}
	steps, err := s.o.Records.Steps()
	if err = errors.Join(ferr, err); err != nil {
		s.warn("what a crash left of big files cannot be read", err)
		return
	}
	spaces := map[string][]contract.DataStep{}
	for _, st := range steps {
		switch {
		case s.overtaken(st):
			h := s.here(st.Set.SpaceID, st.Set.Path)
			_ = s.do("end", st.Set.Path, func() error { return s.o.Records.End(st, h, noFiles, nil) })
		case s.sourceHere(st):
			spaces[st.Set.SpaceID] = append(spaces[st.Set.SpaceID], st)
		default: // what it was to move is another version by now
			st.From = ""
			_ = s.do("end", st.Set.Path, func() error { return s.o.Records.End(st, s.here(st.Set.SpaceID, st.Set.Path), noFiles, nil) })
		}
	}
	for _, open := range spaces {
		err := s.carryOut(ctx, open, true)
		if err != nil && len(open) > 1 { // one that cannot end does not hold up the others
			for _, st := range open {
				err = s.carryOut(ctx, []contract.DataStep{st}, true)
			}
		}
		if err != nil {
			s.warn("a step of big files stays open", err)
		}
	}
}

func noFiles(func(string, contract.DataStat) bool) {}

// carryOut does steps of one space from their start. Everything is prepared before the records hold the steps and the space
// changes, so a version that cannot be placed leaves no step. again: the records hold them already, and the space may show a
// part of them.
func (s *Store) carryOut(ctx context.Context, steps []contract.DataStep, again bool) error {
	sp, err := s.space(steps[0].Set.SpaceID)
	if err != nil {
		return err
	}
	defer sp.Close()
	r := s.newRun(sp, steps)
	defer r.close()
	if err := s.unstage(sp.f, sp.id); err != nil {
		return err
	}
	for i := range steps {
		if err := r.read(ctx, i); err != nil {
			return err
		}
	}
	// The bytes of a copy that moves come from its old path where they are not kept: a disk without clones and links, or one that
	// had no room for a second copy.
	late := (sp.f.by == byMove || len(r.lacks) > 0) && slices.ContainsFunc(steps, func(st contract.DataStep) bool { return st.Op == contract.DataStepMove })
	if err := r.check(late); err != nil {
		return err
	}
	inUse := func() bool {
		if r.databases(ctx) {
			return true
		}
		if s.o.Runs != nil {
			return r.held(ctx)
		}
		return slices.ContainsFunc(steps, func(st contract.DataStep) bool { return s.busy(ctx, sp, st) }) || r.moves(ctx)
	}
	locked := errLocked()
	if inUse() { // asked before the work and after it, which can take minutes
		return locked
	}
	if !late {
		if err := r.stage(ctx); err != nil {
			return errors.Join(err, s.unstage(sp.f, sp.id))
		}
	}
	if inUse() {
		return errors.Join(locked, s.unstage(sp.f, sp.id))
	}
	if !again {
		if err := s.do("begin", steps[0].Set.Path, func() error { return s.o.Records.Begin(steps...) }); err != nil {
			return errors.Join(err, s.unstage(sp.f, sp.id))
		}
	}
	ctx = context.WithoutCancel(ctx) // from here on it is shorter to go on than to go back
	if err := r.takeOut(); err != nil {
		return err
	}
	if late {
		if err := r.stage(ctx); err != nil {
			return err
		}
	}
	if err := r.putIn(); err != nil {
		return err
	}
	if err := r.settle(); err != nil {
		return err
	}
	return r.end(ctx)
}

// run is one pass over steps in one space.
type run struct {
	s     *Store
	sp    *space
	steps []contract.DataStep
	jobs  []job
	// alias has, on a disk that folds names, the paths that come where the disk has a file under another spelling: that one.
	alias map[string]string
	// lacks are the bytes that come and are not kept here; dir is the folder that was looked at last.
	lacks map[string]struct{}
	dir   string
	// files are the data sets of one file in this pass: a folder that comes together can have such a file in its pack as well.
	files map[string]struct{}
	// goes has the inodes of the files that go. pack reads the last pack that another file here belonged to.
	goes map[uint64]struct{}
	pack *packReader
	// made are the folders in the staging tree, came those that went into the space as a whole, empty those that files left.
	made, came, empty map[string]struct{}
	dirs              map[string]struct{} // of the data folder, with new entries
	// moved is where bytes are now that could not be kept (byMove), by content id.
	moved map[string]string
	// parts are the files of databases that go before the step touches the database beside them (data-moves.md §11).
	parts []part
}

// part is a file that is a part of a database, as it was seen. orphan: its database is not there, so it gets another name.
type part struct {
	path   string
	st     contract.DataStat
	orphan bool
}

func (s *Store) newRun(sp *space, steps []contract.DataStep) *run {
	set := func() map[string]struct{} { return map[string]struct{}{} }
	r := &run{s: s, sp: sp, steps: steps, alias: map[string]string{}, lacks: set(), files: set(), goes: map[uint64]struct{}{}, made: set(),
		came: set(), empty: set(), dirs: set(), moved: map[string]string{}}
	for _, st := range steps {
		if st.Set.Kind == contract.DataFileSet {
			r.files[st.Set.Path] = struct{}{}
		}
	}
	return r
}

func (r *run) close() {
	if r.pack != nil {
		r.pack.stop()
	}
}

// job is one file of a step. There can be a million of them.
type job struct {
	step int
	path string
	// id is the content id of what comes, with its size, time and mode; "": the file goes.
	id            string
	size, mtimeMs int64
	exec          bool
	// left is the file that is there when the version here left it so: it may be replaced or go. old is its content id.
	left contract.DataStat
	old  string
	// ready: the file there has the bytes that come. over: another file is there. stays: it changed at the last moment.
	ready, over, stays bool
	st                 contract.DataStat // what is there in the end
}

var none contract.DataStat

func dirOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// read finds out what step i has to do, by the table of data.md §5.4.
func (r *run) read(ctx context.Context, i int) error {
	st := r.steps[i]
	here := r.s.here(r.sp.id, st.Set.Path)
	if (here != nil || st.Op == contract.DataStepMove) && r.s.runs(r.sp.id, cmp.Or(st.From, st.Set.Path)) {
		return errLocked() // all of the project is in use, and nothing in it is opened
	}
	var to *contract.DataSet
	if st.Op == contract.DataStepPlace || st.Op == contract.DataStepMove {
		to = &st.Set
	}
	if here == nil && to != nil { // each file is a job then, and a list that grows takes twice its room
		if text, err := lstat(r.s.manifest(to.ManifestID)); err == nil {
			r.jobs = slices.Grow(r.jobs, int(min(to.Files, text.size/int64(len("file 0 - 0 a\n")))))
		}
	}
	// A file that is gone counts as deleted on a laptop and where the data set is from (data.md §4.3).
	server, self := r.s.o.Role == contract.DeviceMachine, r.s.o.Self()
	putBack := server && st.Set.Origin != self
	// Only a computer's file that took this name over has another origin (data-moves.md §4.4): what was made here gets another name.
	met := server && to != nil && here != nil && here.Home == self && here.Origin != to.Origin
	for c, err := range r.s.changes(here, to) {
		if err == nil {
			err = ctx.Err()
		}
		switch {
		case err != nil:
		case c.new != nil:
			err = r.arrive(ctx, i, c, putBack, met)
		default:
			err = r.leave(ctx, i, st.Set.Path, c.path, *c.old, to == nil || to.GoneIn > here.Version)
		}
		if err != nil {
			return err
		}
	}
	if st.Op != contract.DataStepMove {
		return nil
	}
	from := r.s.here(r.sp.id, st.From)
	for f, err := range r.s.files(from) {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return err
		}
		if err := r.leave(ctx, i, st.From, from.FilePath(f.Path), f, true); err != nil {
			return err
		}
	}
	return nil
}

// leave notes a file that set has no more. It goes only when it is the very file that the version here left: one that the file
// sync or a program wrote since stays, also with the same bytes. may: whoever made the version can take a file away here (data.md §4.3).
func (r *run) leave(ctx context.Context, i int, set, p string, old contract.DataFile, may bool) error {
	rec, owner, ok := r.s.o.Records.Stat(r.sp.id, p)
	if ok && owner != set {
		return nil // another data set has it by now
	}
	cur, err := r.sp.dir.Stat(p)
	if contract.IsCode(err, contract.CodeConflict) || contract.IsCode(err, contract.CodeParentNotDir) {
		cur, err = none, nil // something else has its name: the file is gone
	}
	if err != nil {
		return err
	}
	if cur != none && !ok || cur.Size > 0 && !cur.SameFile(rec) || set != p && r.isOrdinary(p, cur) {
		return nil
	}
	j := job{step: i, path: p}
	if cur != none {
		if err := r.folder(p); err != nil {
			return err
		}
		id, err := r.content(ctx, p, cur, &old, -1)
		if err != nil {
			return err
		}
		if id != old.ContentID() {
			return nil
		}
		if name, err := r.spelling(p); err != nil {
			return err
		} else if name == p {
			switch {
			case !may:
				return notYet(p)
			case cur.Locked:
				return cannotChange(p)
			}
			j.left, j.old = cur, id
			r.goes[cur.Ino] = struct{}{}
		}
	}
	r.jobs = append(r.jobs, j)
	return nil
}

// cannotChange is the answer to a folder or a file that takes no change, such as one that is locked in Finder. It is asked before
// anything is done: a step that stops halfway leaves a folder between two versions.
func cannotChange(p string) error {
	return contract.NewError(contract.CodeLocked, "a file or a folder in the way takes no change").WithDetails(map[string]any{"path": p})
}

// arrive notes a file of the new version. met: it does not replace the file here, also when that is as the version here left it.
func (r *run) arrive(ctx context.Context, i int, c change, putBack, met bool) error {
	p, id := c.path, c.new.ContentID()
	if r.steps[i].Set.Kind == contract.DataPack {
		_, comes := r.files[p]
		if _, owner, ok := r.s.o.Records.Stat(r.sp.id, p); comes || ok && owner == p {
			return nil // it is a data set of its own here, which no pack can know better (data.md §2.3)
		}
	}
	unchanged := c.kept() && c.old.Exec == c.new.Exec
	cur, err := r.sp.dir.Stat(p)
	if unchanged && (err != nil || cur != none || !putBack) {
		return nil // a change that a program made here stays, and counts in the next version
	}
	if err != nil {
		return err
	}
	if cur != none && r.s.runs(r.sp.id, p) {
		return errLocked()
	}
	if err := r.s.takes(ctx, r.sp, p, c.new.Size); err != nil {
		return err
	}
	here, err := r.s.have(ctx, r.sp.f, *c.new)
	if err != nil {
		return err
	}
	here = here || c.new.Size == 0
	j := job{step: i, path: p, id: id, size: c.new.Size, mtimeMs: c.new.MtimeMs, exec: c.new.Exec}
	if err := r.folder(p); err != nil {
		return err
	}
	if cur != none {
		old := c.old
		if old == nil {
			var of *contract.DataSet
			if old, of, err = r.recorded(p); err != nil {
				return err
			}
			// Whoever made a data set of this one file may never have seen the pack's: the device that made that one keeps it beside.
			met = met || of != nil && of.Kind == contract.DataPack && r.steps[i].Set.Kind == contract.DataFileSet && r.s.o.Records.Made(r.sp.id, p)
		}
		there := id
		if same, _ := r.s.saw(wayKey(r.sp.id, r.steps[i].Set.Path), p, cur, id); !same {
			if there, err = r.content(ctx, p, cur, old, c.new.Size); err != nil {
				return err
			}
		}
		name, err := r.spelling(p)
		switch {
		case err != nil:
			return err
		case name != p:
			r.alias[p] = name
		case there == id && cur.Locked && cur.Exec != c.new.Exec:
			return cannotChange(p)
		case there == id:
			j.ready, j.st = true, cur
		case contract.IsDataObject(p):
			// A name of git's stands for the content: another file never takes it, and the one that is there keeps it.
			return contract.NewError(contract.CodeConflict, "git has another file under this name").WithDetails(map[string]any{"path": p})
		case cur.Locked:
			return cannotChange(p)
		case old != nil && there == old.ContentID() && !met:
			j.left, j.old = cur, there
		case old == nil && r.ofEntry(p, cur):
			if there == "" {
				if there, err = r.content(ctx, p, cur, nil, cur.Size); err != nil {
					return err
				}
			}
			j.left, j.old = cur, there
		default: // it gets another name, which must not take it out of a rule that keeps it here
			if err := r.s.takes(ctx, r.sp, p, cur.Size); err != nil {
				return err
			}
		}
	}
	j.over = cur != none && !j.ready
	if !here && !j.ready {
		r.lacks[id] = struct{}{}
	}
	r.jobs = append(r.jobs, j)
	return nil
}

// ofEntry reports whether the file cur at p, which no version has, is the one of its index entry: an ordinary file until now.
func (r *run) ofEntry(p string, cur contract.DataStat) bool {
	if r.s.o.Entry == nil {
		return false
	}
	en := r.s.o.Entry(r.sp.id, p, cur)
	return en != nil && en.Same
}

// isOrdinary reports whether the file sync has the file cur at p, a line of a pack, as an ordinary one by now. It takes the file first and
// tells the data layer after that (data-moves.md §4.5), so the records can still have the line. Taken away, the file would count as
// deleted by somebody here, and so go from every device.
func (r *run) isOrdinary(p string, cur contract.DataStat) bool {
	return cur != none && r.ofEntry(p, cur) && (r.s.o.Known == nil || !r.s.o.Known(r.sp.id, p))
}

// packReader reads the files of a pack once, for paths that come in their order.
type packReader struct {
	set  contract.DataSet
	next func() (contract.DataFile, error, bool)
	stop func()
	cur  contract.DataFile // the first file at or behind last, the path that was asked for
	last string
}

// recorded is the entry of the file at p in the version whose file it is, by the records, and that version. A version can name each
// file of a pack that is here, so that pack is read once: its files come one after another.
func (r *run) recorded(p string) (*contract.DataFile, *contract.DataSet, error) {
	_, owner, ok := r.s.o.Records.Stat(r.sp.id, p)
	set := r.s.here(r.sp.id, owner)
	if !ok || set == nil {
		return nil, nil, nil
	}
	if set.Kind == contract.DataFileSet {
		for f, err := range r.s.files(set) {
			return &f, set, err
		}
		return nil, nil, nil
	}
	if k := r.pack; k == nil || k.set.Path != set.Path || p < k.last {
		r.close()
		r.pack = &packReader{set: *set}
		r.pack.next, r.pack.stop = iter.Pull2(r.s.files(set))
	}
	k := r.pack
	for k.last = p; k.cur.Path == "" || k.set.FilePath(k.cur.Path) < p; {
		f, err, ok := k.next()
		if err != nil || !ok {
			return nil, nil, err
		}
		k.cur = f
	}
	if f := k.cur; k.set.FilePath(f.Path) == p {
		return &f, set, nil
	}
	return nil, nil, nil
}

// content is the content id of the file cur at p. It is not read when the records have it as old left it, nor when it can be
// neither old nor a file of size bytes (""). A Windows PC reads it all the same: there a write through a memory mapping moves no
// time (data.md §5.2). While a program has it nothing is read, or a file in use would be read again at each try.
func (r *run) content(ctx context.Context, p string, cur contract.DataStat, old *contract.DataFile, size int64) (string, error) {
	switch {
	case old != nil && cur.Size == old.Size:
		if rec, _, ok := r.s.o.Records.Stat(r.sp.id, p); ok && cur.SameFile(rec) && msOf(cur.MtimeNs) == old.MtimeMs {
			if r.s.o.Runs == nil {
				return old.ContentID(), nil
			}
			if r.s.opened(ctx, r.sp, p) {
				return "", errLocked()
			}
		}
	case cur.Size != size:
		return "", nil
	}
	f := r.s.ofSpace(r.sp, p)
	defer f.Close()
	f.want = &cur
	pieces, err := f.hash(ctx, cur.Size, nil)
	if err == nil {
		err = f.still(cur)
	}
	if contract.IsCode(err, contract.CodeConflict) {
		return "", nil // a program writes it now
	}
	return contract.ContentID(pieces), err
}

// spelling is p as the disk spells it, where the disk folds names.
func (r *run) spelling(p string) (string, error) {
	if !r.sp.f.folds {
		return p, nil
	}
	return r.sp.dir.Spelling(p)
}

func caseConflict(p string) error {
	return contract.NewError(contract.CodeCaseConflict, "this disk cannot tell two names of the version apart").
		WithDetails(map[string]any{"path": p})
}

// folder looks at the folder of a file that comes or goes. It is refused on another disk than the space, where no rename
// reaches, under another spelling than the disk's, and when this user may not change it.
func (r *run) folder(p string) error {
	dir := dirOf(p)
	if dir == r.dir {
		return nil
	}
	top, err := r.sp.dir.Missing(p)
	if err != nil {
		return err
	}
	have := dir
	if top != "" {
		have = dirOf(top)
	}
	if have != "" {
		if name, err := r.spelling(have); err != nil || name != have {
			return errors.Join(err, caseConflict(p))
		}
	}
	if ok, err := r.sp.dir.Writable(have); err != nil {
		return err
	} else if !ok {
		return cannotChange(have)
	}
	r.dir = dir
	return nil
}

// check refuses what cannot be placed whole. late: the files that go are kept before the others are made.
func (r *run) check(late bool) error {
	goes := map[string]bool{}
	for _, j := range r.jobs {
		if j.id == "" && j.left != none {
			goes[j.path] = true
			if late {
				delete(r.lacks, j.old)
			}
		}
	}
	for p, name := range r.alias {
		if !goes[name] {
			return caseConflict(p)
		}
	}
	if len(r.lacks) == 0 {
		return nil
	}
	// What was counted is not all here: the next Sink looks again.
	for _, st := range r.steps {
		key := wayKey(st.Set.SpaceID, st.Set.Path)
		row, ok, err := load[coming](r.s, onItsWay, key)
		if err != nil {
			return err
		}
		if ok {
			row.Pieces, row.Whole = 0, false
			if err := r.s.save(onItsWay, map[string]any{key: row}); err != nil {
				return err
			}
		}
	}
	return notWhole()
}

// staging is the tree in which what comes to a space is made, under its path in the space.
func (f *folder) staging(spaceID string) string {
	return filepath.Join(f.path, "partial", "place-"+spaceID)
}

func (r *run) work(p string) string { return filepath.Join(r.sp.f.staging(r.sp.id), p) }

// unstage removes a staging tree. Where nothing can be kept twice, bytes in it may be the only ones: they go back.
func (s *Store) unstage(f *folder, spaceID string) error {
	top := f.staging(spaceID)
	if !exists(top) {
		return nil
	}
	if f.by == byMove {
		if err := filepath.WalkDir(top, func(p string, e os.DirEntry, err error) error {
			if err != nil || !e.Type().IsRegular() {
				return err
			}
			id, err := s.contentOf(context.Background(), p)
			if err != nil {
				return err
			}
			return s.do("unstage", p, func() error { return rename(p, f.shelf(id)) })
		}); err != nil {
			return err
		}
	}
	return s.do("unstage", top, func() error { return os.RemoveAll(top) })
}

// stage makes every file that comes in the staging tree, as it will be in the space, and forces them to disk. Two names that
// the disk cannot tell apart meet here.
func (r *run) stage(ctx context.Context) error {
	if err := os.MkdirAll(r.work(""), 0o700); err != nil {
		return err
	}
	r.made[""] = struct{}{}
	names, err := r.s.names(r.sp.f.path)
	if err != nil {
		return err
	}
	var changed []string
	for i := range r.jobs {
		j := &r.jobs[i]
		if j.id == "" || j.ready {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if names--; names < 0 && r.sp.f.by != byLink {
			return noRoom()
		}
		if err := r.mkdir(dirOf(j.path)); err != nil {
			return err
		}
		to, going := r.work(j.path), false
		if err := r.s.do("stage", j.path, func() (err error) { going, err = r.fill(ctx, j, to); return err }); err != nil {
			if errors.Is(err, os.ErrExist) {
				err = caseConflict(j.path)
			}
			return err
		}
		if !going {
			mode := r.sp.f.mode
			if !j.exec {
				mode &^= 0o111
			}
			mtime := time.UnixMilli(j.mtimeMs)
			if err := errors.Join(r.own(to), os.Chmod(to, mode), os.Chtimes(to, mtime, mtime)); err != nil {
				return err
			}
		}
		if j.st, err = lfsync.DataStatAt(to); err != nil {
			return err
		}
		if !hasExec {
			j.st.Exec = j.exec
		}
		changed = append(changed, to)
	}
	if len(changed) == 0 {
		return nil
	}
	for d := range r.made {
		changed = append(changed, r.work(d))
	}
	return r.s.do("flush", "staged", func() error { return flush(r.sp.f.path, changed) })
}

// own gives what was made at p the owner of files in spaces.
func (r *run) own(p string) error {
	if o := r.s.o.Owner; o != nil {
		return os.Lchown(p, o.UID, o.GID)
	}
	return nil
}

func (r *run) mkdir(dir string) error {
	if _, ok := r.made[dir]; ok {
		return nil
	}
	if err := r.mkdir(dirOf(dir)); err != nil {
		return err
	}
	if err := os.Mkdir(r.work(dir), 0o777); err != nil {
		if errors.Is(err, os.ErrExist) {
			err = caseConflict(dir)
		}
		return err
	}
	r.made[dir] = struct{}{}
	return r.own(r.work(dir))
}

// fill makes to, a new file, with the bytes of j. A kept link that a file of a space has already is copied: two files of a
// space never change together. going: that file goes in this very run, so to is one more name for it, with its own mode and time:
// a rename moves no byte, and takes no room for a second copy.
func (r *run) fill(ctx context.Context, j *job, to string) (going bool, err error) {
	if j.size == 0 {
		f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return false, err
		}
		return false, f.Close()
	}
	f, from := r.sp.f, r.sp.f.kept(j.id)
	switch f.by {
	case byClone:
		src, err := openFile(from)
		if err != nil {
			return false, err
		}
		err = cloneFile(src, to)
		src.Close()
		if err == nil {
			r.s.shares(f, j.size)
		}
		if err == nil || errors.Is(err, os.ErrExist) {
			return false, err
		}
	case byLink:
		r.s.ledger.Lock() // Keep can put a file of the space in its place
		st, err := lstat(from)
		if _, goes := r.goes[st.ino]; err == nil && goes && st.links == 2 {
			going = msOf(st.mtimeNs) == j.mtimeMs && st.exec == j.exec
		}
		link := err == nil && (st.links == 1 || going)
		if link && writesInPlace(from, j.size) { // else the next change in the space would be in the kept one too
			link, going = false, false
		}
		if link {
			err = os.Link(from, to)
		}
		r.s.ledger.Unlock()
		if err != nil || link {
			return going, err
		}
	case byMove:
		if exists(to) {
			return false, os.ErrExist
		}
		if exists(from) {
			r.moved[j.id] = to
			return false, rename(from, to)
		}
		from = r.moved[j.id]
	}
	return false, r.copy(ctx, from, to, j.id)
}

// copy copies the bytes id, holes as holes, and checks them on the way.
func (r *run) copy(ctx context.Context, from, to, id string) error {
	src := r.s.ofOwn(from)
	defer src.Close()
	st, err := lstat(from)
	if err != nil {
		return err
	}
	r.s.ledger.Lock()
	err = r.s.promise(ctx, r.sp.f, "", r.sp.f.room(min(st.took, st.size)))
	r.s.ledger.Unlock()
	if err != nil {
		return err
	}
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer dst.Close()
	if err := dst.Truncate(st.size); err != nil {
		return err
	}
	buf := make([]byte, contract.DataPieceSize(st.size, 0))
	var pieces []contract.Chunk
	for n, off := int64(0), int64(0); off < st.size; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		k := contract.DataPieceSize(st.size, n)
		hash, isHole, err := src.piece(off, buf[:k])
		if err == nil && !isHole {
			_, err = dst.WriteAt(buf[:k], off)
		}
		if err != nil {
			return err
		}
		pieces = append(pieces, contract.Chunk{SHA256: hash, Size: k})
		off += k
	}
	if contract.ContentID(pieces) != id {
		return changed()
	}
	return nil
}

// databases looks for the files that are a part of a database which the steps bring, replace or take: one would be read together
// with a database that it does not belong to. It reports whether such a database is in use: a program has it open, or changes of
// it are still in the file beside it.
func (r *run) databases(ctx context.Context) (inUse bool) {
	r.parts = nil
	dir, beside := "\x00", map[string]bool{} // the parts in the folder that was looked at last
	for _, j := range r.jobs {
		if j.ready || j.id == "" && j.left == none {
			continue
		}
		if d := dirOf(j.path); d != dir {
			dir, beside = d, map[string]bool{}
			names, _ := os.ReadDir(filepath.Join(r.sp.dir.Root(), d))
			for _, e := range names {
				if _, ok := contract.DatabasePart(e.Name()); ok {
					beside[e.Name()] = true
				}
			}
		}
		if len(beside) == 0 {
			continue
		}
		changes, rest := contract.DatabaseParts(j.path)
		cur, err := r.sp.dir.Stat(j.path)
		there, any := err != nil || cur != none, false
		for i, p := range append(changes, rest) {
			if !beside[filepath.Base(p)] {
				continue
			}
			st, err := r.sp.dir.Stat(p)
			if err != nil || st == none {
				continue // a folder or a link is none
			}
			full := i < len(changes) && st.Size > 0
			if any = true; full && there {
				return true
			}
			r.parts = append(r.parts, part{path: p, st: st, orphan: full})
		}
		if any && there && r.s.opened(ctx, r.sp, j.path) {
			return true
		}
	}
	return false
}

// moves reports whether this run would move a database aside that a program has open: one that is no part of the version here, so
// busy does not know it. In its default mode SQLite leaves nothing beside a database while nobody writes, so its first bytes tell.
func (r *run) moves(ctx context.Context) bool {
	return slices.ContainsFunc(r.jobs, func(j job) bool {
		if !j.over {
			return false
		}
		file, _, err := r.sp.dir.Open(j.path)
		if err != nil {
			return false
		}
		is := contract.IsDatabase(file)
		file.Close()
		return is && r.s.opened(ctx, r.sp, j.path)
	})
}

// opened reports whether a program has the file at p open, or nobody knows. A Windows PC answers for one file at a time.
func (s *Store) opened(ctx context.Context, sp *space, p string) bool {
	at := filepath.Join(sp.dir.Root(), p)
	root := filepath.Dir(at)
	if s.o.Runs != nil {
		root = at
	}
	open, err := s.o.Use(ctx, root)
	if err != nil {
		return true
	}
	at = contract.WideKey(at)
	return slices.ContainsFunc(open, func(o contract.DataOpen) bool { return !o.Folder && contract.WideKey(o.Path) == at })
}

// OpenDatabase reports whether the file at p is a SQLite database, and whether a program here has it open or changes of it are in the
// file beside it: a newer version waits for that, and no command does (contracts/jobs.md §13.4). Without a program that has it open,
// one was killed in the middle of those changes. Nothing is opened where a command runs on a PC.
func (s *Store) OpenDatabase(ctx context.Context, spaceID, p string) (f contract.UnsentFile, waits bool) {
	f.Path = p
	sp, err := s.space(spaceID)
	if err != nil {
		return f, false
	}
	defer sp.Close()
	if s.runs(spaceID, p) {
		return f, false
	}
	file, _, err := sp.dir.Open(p)
	if err != nil {
		return f, false
	}
	f.Database = contract.IsDatabase(file)
	if file.Close(); !f.Database {
		return f, false
	}
	open := s.opened(ctx, sp, p)
	changes, _ := contract.DatabaseParts(p)
	f.Unfinished = !open && slices.ContainsFunc(changes, func(c string) bool {
		st, err := sp.dir.Stat(c)
		return err == nil && st.Size > 0
	})
	return f, open || f.Unfinished
}

// held is busy on a Windows PC, which cannot list what programs have open. Each file that this run replaces, removes or gives
// another name is asked for, and no other one. While a command runs in the project, all of it is in use.
func (r *run) held(ctx context.Context) bool {
	return slices.ContainsFunc(r.jobs, func(j job) bool {
		return (j.over || j.left != none) && (r.s.runs(r.sp.id, j.path) || r.s.opened(ctx, r.sp, j.path))
	})
}

// takeOut moves the files that go to the kept ones.
func (r *run) takeOut() error {
	for _, p := range r.parts {
		if p.orphan {
			if err := r.aside(p.path); err != nil {
				return err
			}
			continue
		}
		if err := r.s.do("out", p.path, func() error {
			return r.sp.dir.Remove(p.path, func(cur contract.DataStat) error {
				if !cur.SameFile(p.st) {
					return errLocked() // a program began to use the database a moment ago
				}
				return nil
			})
		}); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for i := range r.jobs {
		j := &r.jobs[i]
		if j.id != "" {
			continue
		}
		r.empty[dirOf(j.path)] = struct{}{}
		if j.left == none {
			continue
		}
		if r.steps[j.step].Set.Kind == contract.DataPack && r.isOrdinary(j.path, j.left) {
			j.stays = true // since a moment ago
			continue
		}
		gone, err := r.out(j.path, j.left, j.old)
		if err != nil {
			return err
		}
		j.stays = !gone
	}
	return nil
}

// out moves the file left at p to the kept ones, unless a program changed it a moment ago. One that is kept already is only
// removed: a program that still has it open writes into nothing then, and not into the trash.
func (r *run) out(p string, left contract.DataStat, id string) (gone bool, err error) {
	kept, by := r.sp.f.shelf(id), r.sp.f.by
	check := func(cur contract.DataStat) error {
		if !cur.SameFile(left) {
			return changed()
		}
		return nil
	}
	st, err := lstat(kept)
	have := err == nil && st.size == left.Size && (by == byClone || by == byLink && (st.ino == left.Ino || msOf(st.mtimeNs) == msOf(left.MtimeNs)))
	err = r.s.do("out", p, func() error {
		if left.Size == 0 || have {
			return r.sp.dir.Remove(p, check)
		}
		return r.sp.dir.MoveOut(p, kept, check)
	})
	if contract.IsCode(err, contract.CodeConflict) {
		return false, nil
	}
	r.dirs[filepath.Dir(kept)], r.dirs[filepath.Join(r.sp.f.path, "keep")] = struct{}{}, struct{}{}
	return err == nil, err
}

// putIn moves the staged files into the space.
func (r *run) putIn() error {
	for i := range r.jobs {
		j := &r.jobs[i]
		switch {
		case j.id == "":
		case !j.ready:
			if err := r.put(j); err != nil {
				return err
			}
		case j.st.Exec != j.exec:
			if err := r.s.do("mode", j.path, func() (err error) {
				j.st, err = r.sp.dir.SetExec(j.path, j.exec)
				return err
			}); err != nil {
				return err
			}
		}
	}
	// Folders of a data folder that the files which went leave empty go too.
	for _, d := range slices.Backward(slices.Sorted(maps.Keys(r.empty))) {
		for ; slices.ContainsFunc(strings.Split(d, "/"), contract.IsDataFolder); d = dirOf(d) {
			removed := false
			if err := r.s.do("rmdir", d, func() error { removed = r.sp.dir.RemoveDir(d); return nil }); err != nil {
				return err
			}
			if !removed {
				break
			}
		}
	}
	return nil
}

// isKept reports whether the file that j replaces is also among the kept ones: as a clone, or by a second name.
func (r *run) isKept(j *job) bool {
	st, err := lstat(r.sp.f.kept(j.old))
	return err == nil && (r.sp.f.by != byLink || st.ino == j.left.Ino)
}

// put moves one staged file into the space, or the highest folder with it that the space does not have. Whatever is there and
// is not what the version here left becomes a conflict copy.
func (r *run) put(j *job) error {
	for d := dirOf(j.path); d != ""; d = dirOf(d) {
		if _, ok := r.came[d]; ok {
			return nil
		}
	}
	for range 10 {
		top, err := r.sp.dir.Missing(j.path)
		if err != nil {
			return err
		}
		if top != "" {
			err = r.s.do("rename", top, func() error { return r.sp.dir.MoveIn(r.work(top), top, nil) })
			if err == nil {
				r.came[top] = struct{}{}
				return nil
			}
			if errors.Is(err, os.ErrExist) || contract.IsCode(err, contract.CodeConflict) {
				continue // a program made it a moment ago
			}
			return err
		}
		if j.left != none && !r.isKept(j) {
			if _, err := r.out(j.path, j.left, j.old); err != nil {
				return err
			}
			j.left = none
		}
		err = r.s.do("rename", j.path, func() error {
			return r.sp.dir.MoveIn(r.work(j.path), j.path, func(cur contract.DataStat) error {
				if cur == none || j.left != none && cur.SameFile(j.left) {
					return nil
				}
				return os.ErrExist
			})
		})
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := r.aside(j.path); err != nil {
			return err
		}
	}
	return contract.NewError(contract.CodeLocked, "a program keeps writing where a file has to go")
}

// aside makes the file at p a conflict copy. Its name is saved first: a run after a crash tells the records of it too.
func (r *run) aside(p string) error {
	name := r.s.asideName(r.sp, p)
	of := contract.ConflictOf{Path: p, DeviceName: r.s.o.DeviceName(), At: r.s.now()}
	if err := r.s.save(asides, map[string]any{wayKey(r.sp.id, name): of}); err != nil {
		return err
	}
	err := r.s.do("aside", p, func() error { return r.sp.dir.Rename(p, name) })
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Store) asideName(sp *space, p string) string {
	return lfsync.ConflictPath(p, s.o.DeviceName(), s.o.Clock.Now(), sp.dir.Exists)
}

// settle forces the changed folders to disk (state.md §5.4, D-323).
func (r *run) settle() error {
	return r.s.do("flush", "folders", func() error {
		if err := r.sp.dir.SyncDirs(); err != nil {
			r.s.log.Debug("a changed folder cannot be flushed", "error", err) // it does not stop the records
		}
		return flush(r.sp.f.path, slices.Collect(maps.Keys(r.dirs)))
	})
}

// end puts what was replaced into the trash and closes the steps.
func (r *run) end(ctx context.Context) error {
	s, id := r.s, r.sp.id
	all, err := loadAll[contract.ConflictOf](s, asides)
	if err != nil {
		return err
	}
	copies, done := map[string]contract.ConflictOf{}, map[string]any{}
	for key, of := range all {
		if name, ok := strings.CutPrefix(key, wayKey(id, "")); ok {
			done[key] = nil
			if r.sp.dir.Exists(name) {
				copies[name] = of
			}
		}
	}
	for i, st := range r.steps {
		here, now := s.here(id, st.Set.Path), &st.Set
		if st.Op == contract.DataStepTrash || st.Op == contract.DataStepDrop {
			now = nil
		}
		if here != nil && st.Op != contract.DataStepDrop && (now == nil || now.ManifestID != here.ManifestID) {
			if err := s.toTrash(ctx, r.sp.f, *here, now == nil, s.o.Kind(st.Set.Home) == contract.DeviceMachine); err != nil {
				return err
			}
		}
		files := func(yield func(string, contract.DataStat) bool) {
			for _, j := range r.jobs {
				if j.step == i && !j.stays && !yield(j.path, j.st) {
					return
				}
			}
		}
		if err := s.do("end", st.Set.Path, func() error { return s.o.Records.End(st, now, files, copies) }); err != nil {
			return err
		}
		copies = nil
		key := wayKey(id, st.Set.Path)
		if row, ok, err := load[coming](s, onItsWay, key); err != nil {
			return err
		} else if ok && row.Set.Version <= st.Set.Version {
			if err := s.forget(key); err != nil {
				return err
			}
		}
	}
	if err := s.save(asides, done); err != nil {
		return err
	}
	return s.unstage(r.sp.f, id)
}

// busy reports whether a program uses the copy that a step changes (data.md §5.7). When nobody knows, one does.
func (s *Store) busy(ctx context.Context, sp *space, st contract.DataStep) bool {
	at := st.Set.Path
	if st.Op == contract.DataStepMove {
		at = st.From
	}
	set := s.here(sp.id, at)
	if set == nil {
		return false // the first copy waits for nobody
	}
	machine := s.o.Role == contract.DeviceMachine
	folder := set.Path
	if machine {
		folder = project(sp, *set)
	} else if set.Kind == contract.DataFileSet {
		folder = dirOf(set.Path)
	}
	if folder != "" && !sp.dir.Exists(folder) {
		return false
	}
	root := filepath.Join(sp.dir.Root(), folder)
	open, err := s.o.Use(ctx, root)
	if err != nil {
		s.log.Debug("nobody knows which files are in use", "error", err)
		return true
	}
	for _, o := range open {
		if machine {
			return true
		}
		if o.Folder {
			continue
		}
		rel, ok := strings.CutPrefix(o.Path, root+string(filepath.Separator))
		if !ok {
			return true // the kernel spells it in another way
		}
		if s.isOf(sp.id, *set, strings.TrimPrefix(folder+"/"+filepath.ToSlash(rel), "/")) {
			return true
		}
	}
	return false
}

// isOf reports whether the file that the kernel calls p, below the space's folder, is one of a data set that is here. The kernel
// has the disk's spelling, which can be another one than the space path of the data set: a program of a Mac writes an accent in
// its own form. Below its folder a pack has the disk's names.
func (s *Store) isOf(spaceID string, set contract.DataSet, p string) bool {
	segs, n := strings.Split(p, "/"), strings.Count(set.Path, "/")+1
	if len(segs) < n || contract.WideKey(strings.Join(segs[:n], "/")) != contract.WideKey(set.Path) {
		return false
	}
	if set.Kind == contract.DataFileSet {
		return len(segs) == n
	}
	_, owner, ok := s.o.Records.Stat(spaceID, strings.Join(append([]string{set.Path}, segs[n:]...), "/"))
	return ok && owner == set.Path
}

// project is the folder in which programs use a data set on a machine: the nearest one above it that has .git, else the one
// that holds its data folder, else its own.
func project(sp *space, set contract.DataSet) string {
	for d := dirOf(set.Path); ; d = dirOf(d) {
		if sp.dir.Exists(strings.TrimPrefix(d+"/.git", "/")) {
			return d
		}
		if d == "" {
			break
		}
	}
	folders := set.Path
	if set.Kind == contract.DataFileSet {
		folders = dirOf(set.Path)
	}
	segs := strings.Split(folders, "/")
	if i := slices.IndexFunc(segs, contract.IsDataFolder); i >= 0 {
		return strings.Join(segs[:i], "/")
	}
	return folders
}
