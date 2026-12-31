package sync

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Who has a SQLite database open, and what lands of one (state.md §8.3). What a database is, what waits and what goes up are in
// sqlite.go.

// dbBusy reports whether a program here has the database at db open by SQLite's own locks, or left a change of it unfinished:
// then what is on the disk is not whole. It takes no lock. Where a lock cannot be asked, as on some network drives, the system is
// (whoHolds), and when that cannot say either, the database is open.
func (e *engine) dbBusy(db string) bool {
	name := e.localPath(db)
	if e.dbUnfinished(name) {
		return true
	}
	held, err := e.dbLocked(name)
	if err != nil {
		held, err = e.whoHolds(e.runCtx, db, gitRetry)
	}
	return held || err != nil
}

// dbOpen reports whether a program here has db open, right before another device's version takes the place of the one here. The
// system is asked first and the locks last: a look at all processes takes up to a second, and it does not show a program that
// opens the database meanwhile.
func (e *engine) dbOpen(ctx context.Context, db string) bool {
	return e.dbHeld(ctx, db, gitRetry) || e.dbBusy(db)
}

// dbHeld asks the system who has the files of db open: an app without a -wal holds no lock while it is idle. When the look fails,
// it is open; where the system cannot be asked at all, only the locks count.
func (e *engine) dbHeld(ctx context.Context, db string, age time.Duration) bool {
	held, err := e.whoHolds(ctx, db, age)
	return held || err != nil && !contract.IsCode(err, contract.CodeNotSupported)
}

// dbKilled reports whether a change to db is unfinished although no program has it open: the one that began it was killed. Only the next
// one that opens the database puts that right. wal: its filled -wal does not travel, so it stands for such a change too.
func (e *engine) dbKilled(db string, wal bool) bool {
	name := e.localPath(db)
	unfinished := func() bool {
		st, err := e.fs.lstat(walOf(name))
		return wal && err == nil && filled(st) || e.dbUnfinished(name)
	}
	if !unfinished() {
		return false
	}
	locked, err := e.dbLocked(name)
	return !locked && err == nil && !e.dbHeld(e.runCtx, db, gitRetry) && unfinished() // else its program ended both meanwhile
}

// whoHolds is what the system says (SyncDeps.InUse). A look goes over all processes, so one stands for every database until it is
// older than age. On Windows the file itself answers (dbLocked).
func (e *engine) whoHolds(ctx context.Context, db string, age time.Duration) (bool, error) {
	d := &e.dbs
	if e.s.deps.InUse == nil || e.fs.windows {
		return false, contract.NewError(contract.CodeNotSupported, "the system is not asked who has a file open")
	}
	if d.lookedAt.IsZero() || e.clock().Now().Sub(d.lookedAt) >= age {
		d.open, d.openErr = e.s.deps.InUse(ctx, e.fs.root)
		d.lookedAt = e.clock().Now()
	}
	if d.openErr != nil {
		return false, d.openErr
	}
	root, err := filepath.EvalSymlinks(e.fs.root)
	if err != nil {
		return false, err
	}
	name := nfc(filepath.Join(root, filepath.FromSlash(e.localPath(db))))
	return slices.ContainsFunc(d.open, func(o contract.DataOpen) bool {
		end, ok := strings.CutPrefix(nfc(o.Path), name)
		return ok && !o.Folder && (end == "" || slices.Contains(dbSuffixes[dbWal:], end))
	}), nil
}

// What lands.

// dbSet is what arrives of one database in a phase: a version of x, a change of its -wal, or both. landSet works out the rest.
type dbSet struct {
	db     string
	x, wal *applyItem
	w      *applyItem // wal, when it has rows and belongs to x (pair)
	asked  bool       // wal did not come along: pair asked for it
	ready  bool       // it takes its place after the downloads (place)
	plain  bool       // it is no database and only named like one (pairSigned)

	// What stands here (whose): whether it is a database, both files, whether they have the content that comes, and the paths that
	// become a conflict copy first, since no other device has what is in them.
	here        bool
	cur, curW   localStat
	same, sameW bool
	copies      []string
	// stays: the database here changed and keeps its name (state.md §8.3). What comes lies beside it as a conflict copy (placeBeside),
	// and when it is empty, nowhere.
	stays bool

	load, loadW *dlJob // the downloads of x and w, under temporary names beside their places
}

func (s *dbSet) each(fn func(it applyItem)) {
	for _, it := range []*applyItem{s.x, s.wal} {
		if it != nil {
			fn(*it)
		}
	}
}

func (s *dbSet) count() (n int) { s.each(func(applyItem) { n++ }); return n }

func (s *dbSet) loads() []*dlJob {
	return slices.DeleteFunc([]*dlJob{s.load, s.loadW}, func(j *dlJob) bool { return j == nil })
}

// failed are both halves with err, for finishJobs: neither lands without the other.
func (s *dbSet) failed(err error) (jobs []*dlJob) {
	s.each(func(it applyItem) { jobs = append(jobs, &dlJob{it: it, err: err}) })
	return jobs
}

// both: neither writer saw the version of the other, so what is here becomes a conflict copy although it did not change.
func (s *dbSet) both() bool { return s.x != nil && s.x.both || s.wal != nil && s.wal.both }

// was is the version that is here then.
func (s *dbSet) was() known {
	if s.x.was.is() || s.wal == nil {
		return s.x.was
	}
	return s.wal.was
}

// empty reports whether a database without any row comes: SQLite leaves such a file when a program only looks for one.
func (s *dbSet) empty() bool { return s.x.entry.Size == 0 && s.w == nil }

// ordinary are the files that came, when they are no database. What only pair asked for stays as it is here.
func (s *dbSet) ordinary() (files []applyItem) {
	if s.asked {
		s.wal = nil
	}
	s.each(func(it applyItem) { files = append(files, it) })
	return files
}

// takeSets takes the databases out of a phase's changes: they land by themselves (landSets). Neither half lands while the other
// one waits, and the delete of a -wal goes with the version of its database: else x would stand here without its last rows.
func (e *engine) takeSets(deletes, files []applyItem) (_, _ []applyItem, sets []*dbSet) {
	e.startDBs()
	e.dbs.lookedAt = time.Time{} // what the system said of an earlier phase is old
	wals := map[string]bool{}
	for _, it := range slices.Concat(deletes, files) {
		if db, part := dbOf(it.path); part == dbWal {
			wals[db] = true
		}
	}
	at := map[string]*dbSet{}
	set := func(db string) *dbSet {
		if at[db] == nil {
			at[db] = &dbSet{db: db}
			sets = append(sets, at[db])
		}
		return at[db]
	}
	take := func(list []applyItem, take func(it applyItem) bool) (rest []applyItem) {
		for _, it := range list {
			if !take(it) {
				rest = append(rest, it)
			}
		}
		return rest
	}
	files = take(files, func(it applyItem) bool {
		if it.entry == nil || it.entry.Kind != contract.EntryFile {
			return false
		}
		if _, part := dbOf(it.path); part != dbMain || !wals[it.path] && !e.isDB(it.path) && !e.mayHaveWal(it) {
			return false
		}
		set(it.path).x = &it
		return true
	})
	files = take(files, func(it applyItem) bool {
		db, part := dbOf(it.path)
		if part != dbWal || it.entry == nil || it.entry.Kind != contract.EntryFile ||
			at[db] == nil && !e.comesLater(db) && !e.isDB(db) && !(e.signs() && !it.trusted && it.entry.Size > 0 && !inGit(db)) { // else it would lie here alone
			return false
		}
		set(db).wal = &it
		return true
	})
	deletes = take(deletes, func(it applyItem) bool {
		db, part := dbOf(it.path)
		if part != dbWal || at[db] == nil && !e.comesLater(db) && !(e.signs() && e.isDB(db)) {
			return false
		}
		set(db).wal = &it
		return true
	})
	return deletes, files, sets
}

// mayHaveWal reports whether a -wal belongs to the file of it, where no database is yet: one that the router has as far as this
// device knows, that waits, or that stands here. What is fetched again comes without a word of it, so the router is asked (pair).
func (e *engine) mayHaveWal(it applyItem) bool {
	wal := walOf(it.path)
	if rw := e.recs[wal]; rw.remote() && rw.Kind == contract.EntryFile || e.comesLater(wal) {
		return true
	}
	if it.entry.Size%dbPageMin != 0 {
		return false
	}
	if it.entry.Wal {
		return true
	}
	w, err := e.fs.lstat(walOf(e.localPath(it.path)))
	return it.refetch || err != nil || filled(w) || e.noted[wal] // one that was not used
}

// comesLater reports whether a version of p waits here, or is asked for in the next round.
func (e *engine) comesLater(p string) bool {
	_, deferred := e.deferred[p]
	_, queued := e.refetch[p]
	return deferred || queued
}

// landSets writes the databases of a phase and returns the files that are none of a database after all. First it is decided what
// each one needs, and all of that is downloaded side by side. Then one look at the system serves all of them (dbHeld), and one after
// the other takes its place.
func (e *engine) landSets(ctx context.Context, sets []*dbSet) (files []applyItem, err error) {
	var jobs, loads []*dlJob
	var rest []applyItem
	take := func(done []*dlJob, ordinary []applyItem) {
		for _, j := range done {
			e.isBack(j.it.path, j.err == nil)
		}
		jobs, rest = append(jobs, done...), append(rest, ordinary...)
	}
	for _, s := range sets {
		if err != nil {
			s.each(e.deferItem) // the router or the caller is away
			continue
		}
		n := s.count()
		done, ordinary := e.landSet(ctx, s)
		for _, j := range done {
			if ctx.Err() != nil || endsRound(j.err) {
				err = cmp.Or(j.err, ctx.Err())
			}
		}
		take(done, ordinary)
		e.arrived(n - len(ordinary) - len(s.loads()))
		loads = append(loads, s.loads()...)
	}
	e.runJobs(ctx, loads)
	e.dbs.lookedAt = time.Time{}
	for _, s := range sets {
		if s.ready {
			take(e.place(ctx, s))
		}
	}
	for _, it := range rest {
		if it.op != contract.OpDelete {
			files = append(files, it)
		} else if derr := e.applyDelete(ctx, it, false); derr != nil {
			err = cmp.Or(err, derr)
		}
	}
	return files, cmp.Or(e.finishJobs(ctx, jobs), err)
}

// landSet decides what of a set is written, and names what has to be downloaded for it (state.md §8.3). It returns what needs no
// write, or failed, for finishJobs, and what is an ordinary file. Everything else waits, or needs nothing.
func (e *engine) landSet(ctx context.Context, s *dbSet) (jobs []*dlJob, files []applyItem) {
	db, wal := s.db, walOf(s.db)
	if s.x != nil && e.precheck(ctx, *s.x) {
		s.x = nil
	}
	_, walWaits := e.deferred[wal]
	switch it := s.wal; {
	case s.x != nil:
		if it == nil && walWaits {
			e.deferItem(*s.x)
			return nil, nil
		}
	case it == nil:
		return nil, nil
	case e.comesLater(db):
		e.deferItem(*it)
		return nil, nil
	case it.op == contract.OpDelete:
		if w, err := e.fs.lstat(walOf(e.localPath(db))); e.signs() && e.isDB(db) && (err != nil || filled(w)) {
			if whole, err := e.pair(ctx, s); err != nil {
				return s.failed(err), nil
			} else if !whole {
				return nil, nil
			}
			if s.x != nil && e.syncedSet(db) {
				break // the database stays, and its -wal is kept before it goes (place)
			}
		}
		if err := e.applyDelete(ctx, *it, false); err != nil {
			return s.failed(err), nil
		}
		return nil, nil
	case !e.isDB(db) && !(e.signs() && !it.trusted):
		return nil, []applyItem{*it}
	case e.precheck(ctx, *it):
		return nil, nil
	}

	tried := false
	s.each(func(it applyItem) { tried = tried || it.tries > 0 })
	open := e.isDB(db) && (e.dbRests(db) || e.dbBusy(db) || tried && e.dbHeld(ctx, db, gitRetry))
	if open && (s.x == nil || s.x.entry.Size > 0) { // else it may be one that gives way, and that waits for nobody
		s.each(e.dbWaits) // before the download: the program can stay open all day
		return nil, nil
	}
	if whole, err := e.pair(ctx, s); err != nil {
		return s.failed(err), nil
	} else if s.plain {
		return nil, s.ordinary()
	} else if !whole {
		return nil, nil
	}
	if files, s.ready = e.whose(s); !s.ready {
		return nil, files
	}
	if s.ready = !open && !(s.stays && s.empty()); !s.ready {
		if s.stays && s.empty() {
			e.ownStays(s)
		} else {
			s.each(e.dbWaits)
		}
		return nil, nil
	}
	if s.same && len(s.copies) == 0 && (s.sameW || s.w == nil && !filled(s.curW)) {
		s.ready = false
		return e.inPlace(s, e.localPath(db)), nil // all of it is here
	}
	beside := func(it applyItem) *dlJob {
		from := e.localPath(it.path)
		it.path = joinPath(parentOf(from), tempName())
		return &dlJob{it: it, name: it.path, from: from}
	}
	if !s.same {
		s.load = beside(*s.x)
	}
	if s.w != nil && !s.sameW {
		s.loadW = beside(*s.w)
	}
	return nil, nil
}

// pair asks the router for the half that did not come along, and tells whether the -wal belongs to x (walFits). false: both are
// asked for again, or wait.
func (e *engine) pair(ctx context.Context, s *dbSet) (whole bool, err error) {
	if e.signs() && !(s.x != nil && s.x.trusted || s.wal != nil && s.wal.trusted) { // what the person took over goes by its versions
		return e.pairSigned(ctx, s)
	}
	db, wal := s.db, walOf(s.db)
	r, rw := e.recs[db], e.recs[wal]
	ask := func(p string) (*applyItem, error) {
		en, err := e.indexEntry(ctx, p)
		if err != nil || en == nil || en.Kind != contract.EntryFile || en.Data {
			return nil, err
		}
		return &applyItem{seq: en.Version, path: p, op: contract.OpPut, entry: en, writer: en.DeviceID, refetch: true}, nil
	}
	if s.x == nil {
		if s.x, err = ask(db); err != nil {
			return false, err
		}
		if s.x == nil {
			e.leaveWal(s) // it stands alone there
			return false, nil
		}
		if !r.observed() || r.Version != s.x.entry.Version {
			e.askBoth(s)
			return false, nil
		}
	} else if s.wal == nil && (s.x.refetch || e.comesLater(wal) || rw.remote() && rw.Kind == contract.EntryFile) {
		if s.wal, err = ask(wal); err != nil {
			return false, err
		}
		if s.asked = true; s.wal != nil {
			s.wal.force = s.x.force
		} else if rw.remote() {
			s.wal = &applyItem{seq: rw.Version, path: wal, op: contract.OpDelete}
		}
	}
	if s.wal == nil || s.wal.op == contract.OpDelete {
		return true, nil
	}
	again := *s.wal
	again.refetch = true // the database here goes, so its -wal is written also when it was before
	if e.precheck(ctx, again) {
		if s.wal = nil; e.deferred[wal].path != "" {
			e.deferItem(*s.x)
			return false, nil
		}
		return true, nil
	}
	if s.wal.entry.Size == 0 {
		return true, nil
	}
	fits, newer, err := e.walFits(ctx, db, s.x.entry.Version, s.x.entry.ContentID, s.wal.entry.Version)
	if err != nil {
		return false, err
	}
	if newer {
		e.askBoth(s)
		return false, nil
	}
	if fits {
		s.w = s.wal
	}
	return true, nil
}

// walFits tells whether the -wal of version wal at the router belongs to the database at db, which this device has, or is about to
// write, in this version with this content (D-1074): both have one version; or the database never had the version of the -wal, since
// a person restored, moved or uploaded the two one by one; or it had the same content then. Any other -wal is an old one. newer:
// the router has another version of the database by now.
func (e *engine) walFits(ctx context.Context, db string, version int64, contentID string, wal int64) (fits, newer bool, err error) {
	if version == wal {
		return true, false, nil
	}
	if now, err := e.indexEntry(ctx, db); err != nil || now == nil || now.Version != version {
		return false, true, err
	}
	if wal > version {
		return true, false, nil
	}
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	was, err := e.s.deps.Storage.EntryAt(cctx, e.ns, db, wal)
	if contract.IsCode(err, contract.CodeNotFound) {
		return true, false, nil
	}
	return err == nil && (was.Version != wal || was.ContentID == contentID), false, err
}

// askBoth has the next round ask for both halves. What came with the feed holds the applied position until then.
func (e *engine) askBoth(s *dbSet) {
	for _, p := range []string{s.db, walOf(s.db)} {
		if _, queued := e.refetch[p]; !queued {
			e.refetch[p] = false
		}
	}
	s.each(func(it applyItem) {
		if it.block {
			e.deferItem(it)
		}
	})
}

// copyLater has the database that p belongs to stay as it is although another version of it is at the router: both files are asked
// for, and their landing makes the conflict copy right before they take the place (place). So a program finds a database there all the
// time. false: p is an ordinary file.
func (e *engine) copyLater(p string) bool {
	db, part := dbOf(p)
	if part > dbWal || inGit(p) || !e.isDB(db) {
		return false
	}
	e.askBoth(&dbSet{db: db})
	return true
}

// leaveWal notes a -wal of the router that is not written here: one that was deleted there, or an old one, which the next scan
// deletes there (oldWals).
func (e *engine) leaveWal(s *dbSet) {
	wal := walOf(s.db)
	if s.wal.op == contract.OpDelete {
		e.delRec(wal)
		e.took(*s.wal)
		return
	}
	n := &record{}
	n.setRemote(s.wal.entry)
	e.setRec(wal, n)
	e.markDirty(s.db, wal)
}

// whose looks at what stands here and decides what is written: what is not here yet, and after a conflict copy of what no other
// device has. ready: something is to be written, or is here already. files: no database stands here and none comes.
func (e *engine) whose(s *dbSet) (files []applyItem, ready bool) {
	db, x := s.db, *s.x
	wal, name := walOf(db), e.localPath(db)
	r, rw := e.recs[db], e.recs[wal]
	cur, err := e.lstatPath(db)
	curW, errW := e.fs.lstat(walOf(name))
	if err = errors.Join(err, errW); err != nil {
		if !e.unsafePath(db, err) {
			s.each(e.deferItem)
		}
		return nil, false
	}
	if cur.Kind != kindNone && cur.Kind != kindFile {
		return s.ordinary(), false
	}
	if e.heldByAnother(x, cur) {
		return nil, false
	}
	s.here, s.cur, s.curW, s.copies, s.stays = e.isDB(db), cur, curW, nil, false
	if !s.here && s.wal == nil && curW.Kind == kindNone {
		return s.ordinary(), false // one file
	}
	if x.refetch && r.observed() && r.Version == x.entry.Version && !s.both() && (!e.signs() || r.ContentID == x.entry.ContentID) && cur.Kind == kindFile && (s.w == nil && !rw.observed() ||
		s.w != nil && rw.observed() && rw.Version == s.w.entry.Version && (!e.signs() || rw.ContentID == s.w.entry.ContentID) && (filled(curW) || !e.asSynced(db, cur, r))) {
		if s.wal != nil && s.w == nil {
			e.leaveWal(s)
		}
		if e.took(x); s.w != nil { // the same version can be signed again
			e.took(*s.w)
		}
		e.dbWent(db) // nothing new: what is here is this version, or a change of it that goes up
		return nil, false
	}

	clean, cleanW := cur.Kind == kindNone || e.asSynced(db, cur, r), true
	s.same = clean && cur.Kind == kindFile && r.Kind == contract.EntryFile && r.ContentID == x.entry.ContentID && r.Exec == x.entry.Exec
	if !clean {
		id := ""
		s.same, id = e.localMatches(name, cur, x.entry)
		clean = s.same || r.observed() && r.Kind == contract.EntryFile && id != "" && id == r.ContentID ||
			x.initial && cur.Size == 0 && !filled(curW)
	}
	if s.both() && cur.Kind != kindNone && !s.same {
		clean = false
	}
	if s.same && !s.here {
		return s.ordinary(), false
	}
	s.sameW = false
	if filled(curW) {
		id := ""
		if e.asSynced(wal, curW, rw) {
			id = rw.ContentID
		} else if d, _, err := e.hashFile(walOf(name)); err == nil {
			id = d.ContentID
		}
		s.sameW = s.w != nil && id == s.w.entry.ContentID
		cleanW = s.sameW || rw.observed() && id == rw.ContentID
		if s.both() && s.here && !s.sameW {
			clean = false // the rows of its -wal are a version of their own too
		}
	}
	if inGit(db) {
		return nil, x.force || clean && cleanW
	}
	if s.here && x.know && s.same && s.wal == nil && !cleanW {
		e.ownStays(s) // the same database, and rows of this device that the router does not have: they go up again
		return nil, false
	}
	if s.here && (!clean || !cleanW) && e.keepsName(s) {
		s.stays, s.same, s.sameW = true, false, false
		return nil, true
	}
	if !clean || !cleanW && s.here {
		s.copies = append(s.copies, db) // and its -wal goes along (copySet)
		s.same, s.sameW = false, s.sameW && !s.here
	}
	if !cleanW && !s.here || s.w != nil && curW.Kind != kindNone && curW.Kind != kindFile {
		s.copies = append(s.copies, wal)
	}
	return nil, true
}

// keepsName reports whether the database here, which changed, stays where it is: what comes is what a command of this device made of it
// elsewhere (ofCommand), the rows of a test, say, or it is empty. Every other version takes the name (D-1076), also one of a person on the
// web page or with a WebDAV client: they want to work with that one. So it is as well with one of which a part lies here already: what a
// program made of that part is no database that somebody worked with. And when a rule would keep the copy on this device, the other one's
// rows would be nowhere on its own disk.
func (e *engine) keepsName(s *dbSet) bool {
	by := s.x.entry // its -wal went up with it (D-1074)
	if !strings.HasPrefix(by.DeviceID, contract.IDPrefixDevice) {
		return false
	}
	if s.empty() {
		return s.cur.Size > 0 || filled(s.curW)
	}
	if e.meta.HalfDBs[s.db] || !e.ofCommand(s.db, by) {
		return false
	}
	cp := e.copyName(s.db, by.DeviceName)
	kept := func(p string) bool {
		return e.upRules.decide(p, false).excluded || e.downRules.decide(p, false).excluded
	}
	return !kept(cp) && !(s.w != nil && kept(walOf(cp)))
}

// stands reports whether what whose saw is still here, and no program has it open by SQLite's locks.
func (e *engine) stands(s *dbSet) bool {
	cur, err := e.lstatPath(s.db)
	curW, errW := e.fs.lstat(walOf(e.localPath(s.db)))
	return err == nil && errW == nil && unchanged(cur, s.cur) && unchanged(curW, s.curW) && e.isDB(s.db) == s.here && !(s.here && e.dbBusy(s.db))
}

// place puts what was downloaded in its place: after a last look, the conflict copy when there is one, then the -wal here goes, x is
// replaced, and its -wal gets its name. So SQLite never finds a new x beside an old -wal, and a program finds a database there all
// the time but for a moment. When a program was quicker, that is a failed try (dbWaits).
func (e *engine) place(ctx context.Context, s *dbSet) (jobs []*dlJob, files []applyItem) {
	db, wal := s.db, walOf(s.db)
	name := e.localPath(db)
	defer func() {
		for _, j := range s.loads() {
			_ = e.fs.remove(j.name, false) // when it was not used
		}
	}()
	for _, j := range s.loads() {
		if j.err != nil {
			return s.failed(j.err), nil
		}
	}
	if s.stays {
		return e.placeBeside(s), nil // also under a program that opened the one here again
	}
	plain := false // what comes is no database
	if s.load != nil && !(s.x.entry.Size == 0 && s.w != nil) {
		head, _ := e.dbHead(s.load.name, len(dbHeader))
		plain = string(head) != dbHeader
	}
	if plain && !s.here {
		return nil, s.ordinary()
	} else if plain {
		s.w = nil
	}

	// The last look. What changed here during the download is decided again, and what came still serves.
	waits := s.here && e.dbHeld(ctx, db, gitRetry)
	if !waits && !e.stands(s) {
		was, ready := s.here, false
		if files, ready = e.whose(s); !ready {
			return nil, files
		}
		if s.stays && s.empty() {
			e.ownStays(s)
			return nil, nil
		}
		waits = s.here && !was || !s.same && s.load == nil || s.w != nil && !s.sameW && s.loadW == nil || !e.stands(s)
	}
	if waits {
		s.each(e.dbWaits)
		return nil, nil
	}
	if s.stays {
		return e.placeBeside(s), nil
	}
	gone, goes := s.cur, s.curW.Kind == kindFile && !s.sameW
	comes, half := s.w != nil && !s.sameW, e.meta.HalfDBs[db]
	if !half && (len(s.copies) > 0 || !s.same && (goes || comes) || goes && comes) {
		e.halfDB(db) // it takes more than one step, and a program can come after the first
		e.persist()
	}
	failed := func(err error) ([]*dlJob, []applyItem) {
		if !half {
			delete(e.meta.HalfDBs, db) // what was here is whole
			e.metaDirty = true
		}
		return e.notPlaced(s, err), nil
	}
	leaves := e.signs() && s.same && s.w == nil && filled(s.curW) // the database stays, and what is in the -wal can be nowhere else
	if len(s.copies) == 0 && (s.x.keep || s.wal != nil && s.wal.keep || leaves) {
		if err := e.keepFirst(name, walOf(name)); err != nil {
			return failed(err)
		}
	}
	if r, rw := e.recs[db], e.recs[wal]; s.both() && e.asSynced(db, s.cur, r) && (!filled(s.curW) || e.asSynced(wal, s.curW, rw)) {
		e.copyOf = s.was()
		defer func() { e.copyOf = known{} }()
	}
	for _, p := range s.copies {
		if _, err := e.conflictCopyLocal(p); err != nil {
			return failed(err)
		}
		half = true
		if p == db {
			gone = localStat{}
		}
		if p == wal || s.here {
			s.curW = localStat{}
		}
	}
	if s.curW.Kind == kindFile && !s.sameW {
		if err := e.fs.removeSame(walOf(name), s.curW); err != nil {
			return failed(err)
		}
		half, s.curW = true, localStat{}
		if rw := e.recs[wal]; rw.observed() {
			n := *rw
			n.Local, n.LocalName = localStat{}, ""
			e.setRec(wal, &n)
		}
	}
	if !s.same {
		if err := e.dbReplace(s, name, gone); err != nil {
			return failed(err)
		}
		s.cur = e.placedAt(name, s.load.st)
	}
	var late *applyItem
	if s.w != nil && !s.sameW {
		now, err := e.lstatPath(db)
		if err == nil && now.sameFile(s.cur) && !e.dbBusy(db) {
			err = e.fs.rename(s.loadW.name, walOf(name)) // never over another one
		} else {
			err = errLocalChanged
		}
		if s.curW = e.placedAt(walOf(name), s.loadW.st); err != nil {
			late = s.w
		}
	}
	if plain && s.wal != nil && s.wal.op != contract.OpDelete {
		files, s.wal = append(files, *s.wal), nil
	}
	if late != nil {
		// A program opened x in this moment, and has it without these rows: what it writes is a change on half of this version (wholeSet).
		delete(e.passed, late.entry.Signed) // the rows are to come: with K of them here they would not land any more
		e.leaveWal(s)
		s.w, s.wal = nil, nil
	}
	jobs = e.inPlace(s, name)
	if late != nil {
		e.halfDB(db)
		late.refetch = true
		e.dbWaits(*late)
	}
	return jobs, files
}

func (e *engine) halfDB(db string) {
	if e.meta.HalfDBs == nil {
		e.meta.HalfDBs = map[string]bool{}
	}
	e.meta.HalfDBs[db], e.metaDirty = true, true
}

// placeBeside gives the version that came a conflict copy's name, after the device that wrote it: the database here keeps the name
// (keepsName). No file of the one here is touched. The -wal gets its name first, so the copy is never there without its last rows. What is
// about to happen is saved before that, and a device that was stopped in between does the rest at its next start, under the same name.
func (e *engine) placeBeside(s *dbSet) []*dlJob {
	db := s.db
	is := func(p string, en *contract.Entry) bool {
		st, err := e.lstatPath(p)
		if err != nil || en == nil {
			return err == nil && st.Kind == kindNone
		}
		same, _ := e.localMatches(e.localPath(p), st, en)
		return same
	}
	var w *contract.Entry
	if s.w != nil {
		w = s.w.entry
	}
	cp := e.meta.BesideDBs[db]
	there := cp != "" && is(cp, s.x.entry) && is(walOf(cp), w)
	if !there {
		cp = e.copyName(db, s.x.entry.DeviceName)
	}
	e.noteCopyFrom(cp, db, s.x.entry.DeviceName)
	if e.meta.BesideDBs == nil {
		e.meta.BesideDBs = map[string]string{}
	}
	e.meta.BesideDBs[db] = cp
	e.askBoth(&dbSet{db: db})
	defer func() {
		delete(e.refetch, db)
		delete(e.refetch, walOf(db))
	}()
	if e.persist(); e.metaDirty { // a full disk
		s.each(e.deferItem)
		return nil
	}
	if !there {
		var err error
		if s.w != nil {
			err = e.fs.rename(s.loadW.name, e.localPath(walOf(cp))) // never over another one
		}
		if err == nil {
			if err = e.fs.rename(s.load.name, e.localPath(cp)); err != nil && s.w != nil {
				err = errors.Join(err, e.fs.remove(e.localPath(walOf(cp)), false))
			}
		}
		if err != nil {
			delete(e.meta.ConflictOf, cp)
			delete(e.meta.BesideDBs, db)
			e.metaDirty = true
			return e.notPlaced(s, err)
		}
	}
	e.dbs.seen[cp] = true
	if s.w != nil {
		e.markDirty(walOf(cp))
		e.owe(walOf(cp))
	}
	e.noteAside(db, cp, true)
	e.ownStays(s)
	return nil
}

// ownStays notes that the router has the version of s, and that what stands here is a change of it: the next scan sends it on top.
func (e *engine) ownStays(s *dbSet) {
	wal, name, changed := walOf(s.db), e.localPath(s.db), localStat{Kind: kindFile}
	e.recordEntry(s.db, s.x.entry, changed, name)
	if s.w != nil {
		e.recordEntry(wal, s.w.entry, changed, walOf(name))
	} else if s.wal != nil {
		e.leaveWal(s)
	}
	if delete(e.refetch, s.db); s.wal != nil {
		delete(e.refetch, wal)
	}
	e.dbs.seen[s.db] = true
	e.dbWent(s.db)
	e.markDirty(s.db, wal)
	s.each(func(it applyItem) { e.isBack(it.path, true) })
}

// placedAt is the stat of a downloaded file, st, once it has its name: the rename moved the time of its last change (D-712). It is
// not a look at what stands there now: what a program writes from here on is a change.
func (e *engine) placedAt(name string, st localStat) localStat {
	if now, err := e.fs.lstat(name); err == nil && now.sameFile(st) {
		st.CtimeNs = now.CtimeNs
	}
	return st
}

// notPlaced has a set wait after err. A program that was quicker, or that holds one of the files, counts as a failed try (dbWaits).
func (e *engine) notPlaced(s *dbSet, err error) []*dlJob {
	switch {
	case kept(err): // what is here stays, and a warning says so
		return nil
	case errors.Is(err, errInUse) || errors.Is(err, errLocalChanged):
		s.each(e.dbWaits)
		return nil
	}
	return s.failed(err)
}

// dbReplace gives the downloaded x its name, when what stands there is as it was, its -wal too, and nobody has it open.
func (e *engine) dbReplace(s *dbSet, name string, was localStat) error {
	pfd, err := e.fs.openDir(parentOf(name), false)
	if err != nil {
		return err
	}
	defer closeDir(pfd)
	_, err = e.fs.replace(pfd, baseOf(s.load.name), name, func(cur localStat) error {
		if w, err := e.fs.lstat(walOf(name)); err != nil || !unchanged(w, s.curW) || !cur.sameFile(was) || e.dbBusy(s.db) {
			return errLocalChanged
		}
		return nil
	}, func() {})
	return err
}

// inPlace notes what is in place now, for finishJobs, and what becomes of a -wal of the router that is not (leaveWal).
func (e *engine) inPlace(s *dbSet, name string) []*dlJob {
	wal := walOf(s.db)
	jobs := []*dlJob{{it: *s.x, name: name, st: s.cur}}
	if s.w != nil {
		jobs = append(jobs, &dlJob{it: *s.w, name: walOf(name), st: s.curW})
	} else if s.wal != nil {
		e.leaveWal(s)
	}
	if s.w == nil {
		e.paid(wal)
	}
	if delete(e.refetch, s.db); s.wal != nil {
		delete(e.refetch, wal)
	}
	e.dbs.seen[s.db] = true
	e.dbWent(s.db)
	delete(e.meta.HalfDBs, s.db)
	delete(e.meta.BesideDBs, s.db)
	e.metaDirty = true
	return jobs
}

// deleteOfSet answers the delete of a database, or of its -wal, that another device made. true: the delete waits, or what is here
// stays, as a whole: one of the two files has rows that no other device has.
func (e *engine) deleteOfSet(ctx context.Context, it applyItem) bool {
	db, part := dbOf(it.path)
	if part > dbWal || !e.isDB(db) {
		return false
	}
	if part == dbWal && e.dbLeftOut(db) {
		e.delRec(it.path) // no newer version of the database came with it, so its last rows stay with it
		return true
	}
	if e.dbOpen(ctx, db) {
		e.dbWaits(it)
		return true
	}
	wal, name := walOf(db), e.localPath(db)
	cur, err := e.lstatPath(db)
	curW, errW := e.fs.lstat(walOf(name))
	if err != nil || errW != nil {
		e.deferItem(it)
		return true
	}
	if e.dbWent(db); inGit(db) {
		return false
	}
	if !e.asSynced(db, cur, e.recs[db]) || filled(curW) && !e.asSynced(wal, curW, e.recs[wal]) {
		e.delRec(it.path)
		e.markDirty(db, wal)
		return true
	}
	if part == dbMain {
		e.dropNotes(name, curW)
	}
	return false
}

// walStays reports whether the delete it is one of a database whose -wal would stay here alone: the hub says nothing of it, or shows it as it
// was. Its rows are of use only beside their database, so both go into kept/files together (state.md §18.6). w is that -wal.
func (e *engine) walStays(it applyItem) (w localStat, stays bool) {
	if db, part := dbOf(it.path); !e.signs() || it.trusted || part != dbMain || inGit(db) || !e.isDB(db) ||
		slices.ContainsFunc(e.inHand, func(o applyItem) bool { return o.path == walOf(db) && o.op == contract.OpDelete }) {
		return w, false
	}
	w, err := e.fs.lstat(walOf(e.localPath(it.path)))
	return w, err == nil && filled(w)
}

// dropNotes removes what never travels from beside the local database name, whose -wal is w: the database goes away, nobody has
// it open, and without it these would count as ordinary files. SQLite makes them anew.
func (e *engine) dropNotes(name string, w localStat) {
	for _, end := range []string{dbSuffixes[dbJournal], dbSuffixes[dbShm]} { // the journal first: a program that comes now begins one
		_ = e.fs.remove(name+end, false)
	}
	if w.Kind == kindFile && !filled(w) {
		_ = e.fs.removeSame(walOf(name), w)
	}
}

// neverLands reports whether p has no place on this disk: a -shm or a -journal of a database here, the -wal of one that a rule
// leaves out, or a file in the folder of a database server. It is recorded and not written.
func (e *engine) neverLands(p string) bool {
	db, part := dbOf(p)
	return part > dbWal && e.isDB(db) || part == dbWal && e.dbLeftOut(db) || e.comesToServer(p)
}

// dbLeftOut reports whether a rule leaves out the database at db, one that is here or that the router has: many .gitignore files name
// only the database, and its -wal is a part of it (D-1074).
func (e *engine) dbLeftOut(db string) bool {
	r, d := e.recs[db], e.downRules.decide(db, false)
	return d.excluded && !(r != nil && e.rules.overrideEntry(d, r.NSO)) &&
		(e.isDB(db) || r.remote() && r.Kind == contract.EntryFile && r.Size%dbPageMin == 0)
}

// copySet is conflictCopyLocal for a database: x and a filled -wal both get the name that the copy of the database has, so SQLite
// finds the one with the other. done is false for every other file. What it is about to do is saved first: a device that was
// stopped between the two renames ends it at its next start (startDBs).
func (e *engine) copySet(p string) (cp string, done bool, err error) {
	db, part := dbOf(p)
	if last := e.dbs.copied[p]; part == dbWal && last != "" {
		if st, err := e.lstatPath(p); err == nil && st.Kind == kindNone {
			return last, true, nil // it went with its database
		}
	}
	if part > dbWal || inGit(p) || !e.isDB(db) {
		return "", false, nil
	}
	name, wal := e.localPath(db), walOf(db)
	if e.dbOpen(e.runCtx, db) {
		return "", true, &os.PathError{Op: "rename", Path: db, Err: errInUse}
	}
	w, err := e.fs.lstat(walOf(name))
	if err != nil {
		return "", true, err
	}
	if part == dbWal && w.Kind != kindNone && w.Kind != kindFile {
		return "", false, nil // a folder with the name of a -wal
	}
	if e.dropNotes(name, w); w.Kind == kindFile && !filled(w) {
		w = localStat{}
	}
	rule, err := e.keepRule(db)
	if err != nil {
		return "", true, err
	}
	if rule != "" {
		e.warn(contract.WarnUnsafePath, db, keepMessages[rule], map[string]any{"path": db, "rule": rule})
		return "", true, &keepLocalError{path: db, rule: rule}
	}
	cp = e.copyName(db, e.deviceName())
	if e.noteConflictCopy(cp, db); filled(w) {
		e.noteConflictCopy(walOf(cp), wal)
		e.persist()
	}
	// A program may have come since the look above, and the -wal that goes along is the one that was seen: never one of a new database.
	same := func() bool { now, err := e.fs.lstat(walOf(name)); return err == nil && unchanged(now, w) }
	if err = errInUse; same() && !e.dbBusy(db) {
		err = e.fs.rename(name, e.localPath(cp))
	}
	if err == nil && filled(w) {
		if err = errInUse; same() {
			err = e.fs.rename(walOf(name), e.localPath(walOf(cp)))
		}
		if err != nil {
			err = errors.Join(err, e.fs.rename(e.localPath(cp), name))
		}
	}
	if delete(e.meta.ConflictOf, walOf(cp)); err != nil { // the copy is one thing for a person
		delete(e.meta.ConflictOf, cp)
		return "", true, err
	}
	e.dbs.seen[cp] = true
	for _, p := range []string{db, wal} {
		e.paid(p)
		if r := e.recs[p]; r.observed() {
			c := *r
			c.Local, c.LocalName = localStat{}, ""
			e.setRec(p, &c)
		}
	}
	if filled(w) {
		e.dbs.copied[wal] = walOf(cp)
	}
	if e.noteAside(db, cp, false); part == dbMain {
		return cp, true, nil
	}
	if e.recs[db].remote() {
		e.refetch[db] = false
	}
	return walOf(cp), true, nil
}

// copyName is the name for a conflict copy of the database at db, of which device wrote the version.
func (e *engine) copyName(db, device string) string {
	taken := func(q string) bool {
		return slices.ContainsFunc([]string{q, walOf(q)}, func(q string) bool {
			st, _ := e.lstatPath(q)
			return e.recs[q] != nil || st.Kind != kindNone
		})
	}
	at := e.s.id.now()
	if e.copyOf.is() { // a version that other machines have too: they give it the same name
		device, at = e.listName(e.copyOf.By), time.UnixMilli(e.copyOf.Stamp)
	}
	cp := conflictPath(db, device, at, taken)
	if len(baseOf(cp))+len(dbSuffixes[dbJournal]) > contract.SegmentMaxBytes { // room for SQLite's endings
		stem, ext := splitExt(baseOf(db))
		cp = conflictPath(joinPath(parentOf(db), truncateUTF8(stem, contract.SegmentMaxBytes/3)+ext), device, at, taken)
	}
	return cp
}

// oldWals are the deletes of each -wal that the router has beside another version of its database, and that nobody wrote for it
// (D-1074). One that belongs to it lands with it.
func (e *engine) oldWals(out *scanOut) (deletes []change) {
	if out.peek {
		return nil
	}
	for p, rw := range e.recs {
		db, part := dbOf(p)
		if part != dbWal || !rw.remote() || rw.observed() || rw.Kind != contract.EntryFile || rw.Data {
			continue
		}
		r, x := e.recs[db], out.items[db]
		if !r.observed() || !r.remote() || !e.signs() && r.Version == rw.Version || x == nil || x.unstable || !unchanged(x.st, r.Local) ||
			out.items[p] != nil || out.big[p] != nil || out.excludedAt(p) || !out.covers(p) || !e.isDB(db) || e.dbComes(db) {
			continue
		}
		if w, err := e.fs.lstat(walOf(e.localPath(db))); err != nil || filled(w) || e.upRules.decide(p, false).excluded || e.downRules.decide(p, false).excluded {
			continue
		}
		if rw.Size > 0 {
			fits, newer, err := false, false, error(nil)
			if e.signs() {
				fits, newer, err = e.walBelongs(db)
			} else {
				fits, newer, err = e.walFits(e.runCtx, db, r.Version, r.ContentID, rw.Version)
			}
			if err != nil {
				e.retryLater(p)
			} else if fits || newer {
				e.askBoth(&dbSet{db: db})
			}
			if err != nil || fits || newer {
				continue
			}
		}
		if e.signs() {
			continue // its writer deletes it with the next version of the database, and nobody else says that it is an old one (state.md §18.11)
		}
		c := deleteChange(p, rw, gitUploadPhase(p))
		c.counted = 0 // nobody lost it
		deletes = append(deletes, c)
	}
	return deletes
}

// dbComes reports whether a change of the database at db, or of its -wal, waits here.
func (e *engine) dbComes(db string) bool {
	_, waits := e.dbs.waits[db]
	return waits || e.theirsWaits(db)
}
