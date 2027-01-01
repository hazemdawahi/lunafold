package sync

import (
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A SQLite database and its filled -wal are one thing (state.md §8.3, D-1074): they go up in one commit and land together.
// While a program here has the database open, nothing of it is sent and nothing of it is replaced (D-1075). No database is
// opened, changed or checkpointed by us: its first 16 bytes, SQLite's locks and the names are all that is looked at.

// dbPart is what a file is to its database.
type dbPart int

const (
	dbMain    dbPart = iota // the database itself, or any file that is none of the others
	dbWal                   // x-wal: rows that are not in x yet. It travels with x
	dbShm                   // x-shm: SQLite's notes about the -wal, made anew by the first program. Never travels
	dbJournal               // x-journal: how x was before an unfinished change. Never travels
)

// dbSuffixes are the endings of the parts beside a database, by dbPart.
var dbSuffixes = [...]string{dbWal: "-wal", dbShm: "-shm", dbJournal: "-journal"}

// walOf is the -wal of the database at db.
func walOf(db string) string { return db + dbSuffixes[dbWal] }

const (
	// dbHeader begins every SQLite database, and dbJournalMagic a -journal whose change is not finished: SQLite writes
	// zeros over it, cuts the file or deletes it at the end (https://www.sqlite.org/fileformat2.html).
	dbHeader       = "SQLite format 3\x00"
	dbJournalMagic = "\xd9\xd5\x05\xf9\x20\xa1\x63\xd7"
	// walHeader begins every filled -wal; the byte after it is 0x82 or 0x83.
	walHeader = "\x37\x7f\x06"
	// dbPageMin: every database is a number of pages, and none is smaller.
	dbPageMin = 512
)

// databases is what the engine knows about them.
type databases struct {
	// seen are the databases that a scan met.
	seen map[string]bool
	// waits are those that a program has open while a version of another device waits for them, or a change of this one,
	// by the path of the database (dbWaits, ownWaits, dbFree).
	waits map[string]dbWait
	// tried says how often in a row a program was in the way of another device's version of a database, and when the next try
	// is, whatever version it brings (dbWaits, dbRests).
	tried map[string]heldFile
	// copied is the -wal of the conflict copy that the -wal at this path became last (copySet).
	copied map[string]string
	// servers are the folders of database servers (serverFolder), and asked those that the disk was asked about since the last look at
	// everything (comesToServer).
	servers, asked map[string]bool
	// started: what an earlier run left is seen to (startDBs).
	started bool
	// open is the last look at the processes, at lookedAt (dbHeld).
	open     []contract.DataOpen
	openErr  error
	lookedAt time.Time
}

// dbWait is a database that waits: since when, whether another device's version does, and whether the person was told by this
// run.
type dbWait struct {
	since        time.Time
	theirs, told bool
	// guessed: no version of another device was seen, only a change of this one waited when an earlier run ended. The router is
	// asked at the end of the wait all the same.
	guessed bool
	// half: what the hub has of it does not belong together (halfWaits). Both halves are asked for once more at next, and asked says that
	// they were.
	half, asked bool
	next        time.Time
	tries       int
}

// dbOf is the database that p stands beside by its name, x of x-wal, x-shm and x-journal; or p itself. Only isDB says that
// it is one.
func dbOf(p string) (db string, part dbPart) {
	for part, end := range dbSuffixes[dbWal:] {
		if db, ok := strings.CutSuffix(p, end); ok && db != "" && !strings.HasSuffix(db, "/") {
			return db, dbWal + dbPart(part)
		}
	}
	return p, dbMain
}

// filled reports whether st is a -wal with something in it. An empty one counts as none: Apple's SQLite leaves one behind.
func filled(st localStat) bool { return st.Kind == kindFile && st.Size > 0 }

// dbHead reads the first n bytes of the local file name; nil when it is not there, or shorter.
func (e *engine) dbHead(name string, n int) ([]byte, error) {
	f, _, err := e.fs.openFile(name)
	if isNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, n)
	if _, err := io.ReadFull(f, head); err != nil {
		return nil, nil
	}
	return head, nil
}

// isDB reports whether the file at db on this disk is a SQLite database: a regular file that begins with SQLite's 16 bytes, or
// an empty one with a filled -wal beside it, or a -journal that a program just began or did not finish. The size of most files
// says that they are none, and they are not opened.
func (e *engine) isDB(db string) bool {
	name := e.localPath(db)
	st, err := e.fs.lstat(name)
	switch {
	case err != nil || st.Kind != kindFile:
		return false
	case st.Size == 0:
		w, err := e.fs.lstat(walOf(name))
		return err == nil && filled(w) || e.dbBegun(name)
	case st.Size < dbPageMin, st.Size%dbPageMin != 0 && !e.dbs.seen[db]:
		return false
	}
	head, _ := e.dbHead(name, len(dbHeader))
	return string(head) == dbHeader
}

// dbUnfinished reports whether a change of the local database name was begun and not ended. A -journal that cannot be read
// counts as one.
func (e *engine) dbUnfinished(name string) bool {
	head, err := e.dbHead(name+dbSuffixes[dbJournal], len(dbJournalMagic))
	return err != nil || string(head) == dbJournalMagic
}

// dbBegun reports whether a program is about to write the first rows into the empty database name: its -journal is there, empty
// or with zeros where the magic comes, or with the magic.
func (e *engine) dbBegun(name string) bool {
	st, err := e.fs.lstat(name + dbSuffixes[dbJournal])
	if err != nil || st.Kind != kindFile {
		return false
	}
	head, err := e.dbHead(name+dbSuffixes[dbJournal], len(dbJournalMagic))
	return err != nil || st.Size == 0 || string(head) == dbJournalMagic || string(head) == strings.Repeat("\x00", len(dbJournalMagic))
}

// What waits.

// dbWaits has a put or a delete of a database, or of its -wal, wait because a program here has it open, or wrote to it
// meanwhile. The pause before the next try grows from gitLockRetryMs to rootLookIntervalMs, for the database and not for one
// version of it: an app that opens and closes it all day costs one try a minute. After applyTriesMax tries it ends with one
// warning for the database, the applied position moves on, and dbFree brings it back.
func (e *engine) dbWaits(it applyItem) {
	db, _ := dbOf(it.path)
	e.halvesFit(db)
	h, now := e.dbs.tried[db], e.clock().Now()
	if !now.Before(h.next) { // else it is the other half of the same try, or a version that came during the pause
		h.tries++
		h.next = now.Add(min(e.retryWait(h.tries), contract.RootLookIntervalMs*time.Millisecond))
		e.dbs.tried[db] = h
	}
	if it.tries, it.next, it.need = h.tries, h.next, 0; h.tries < applyTriesMax && !e.warned(contract.WarnUnsafePath, db) {
		e.deferItem(it)
		return
	}
	w := e.dbs.waits[db]
	if w.since.IsZero() {
		w.since = e.clock().Now()
	}
	w.theirs, w.guessed = true, false
	e.setWait(db, w)
	e.warnDB(db)
}

// commandSpan is from the first command on a device to databaseOfCommandHours after the last one, in Unix ms by the router's clock.
// Commands further apart than that begin a new one.
type commandSpan struct {
	From  int64 `json:"from"`
	Until int64 `json:"until"`
}

// commandOn notes that this device has a command of the project in folder started on another device now. It is saved, for what that one
// makes of a database can come much later, when a program here has closed its own.
func (e *engine) commandOn(device, folder string) {
	if device == e.deviceID() {
		return
	}
	now := e.s.id.now()
	c := e.meta.Commands[device+" "+folder]
	if c.Until < now.UnixMilli() {
		c.From = now.UnixMilli()
	}
	c.Until = now.Add(contract.DatabaseOfCommandHours * time.Hour).UnixMilli()
	maps.DeleteFunc(e.meta.Commands, func(_ string, c commandSpan) bool {
		return c.Until < now.AddDate(0, 0, -contract.HistoryRetentionDays).UnixMilli()
	})
	if e.meta.Commands == nil {
		e.meta.Commands = map[string]commandSpan{}
	}
	e.meta.Commands[device+" "+folder], e.metaDirty = c, true
}

// ofCommand reports whether the version en of the database at db is what a command of this device made of it: that device wrote it while
// the command could run. Before that, and long after, somebody else worked there.
func (e *engine) ofCommand(db string, en *contract.Entry) bool {
	for at, c := range e.meta.Commands {
		device, folder, _ := strings.Cut(at, " ")
		if device == en.DeviceID && isUnder(db, folder) && c.From <= en.CommittedAt && en.CommittedAt <= c.Until {
			return true
		}
	}
	return false
}

// dbRests reports whether the pause after the last try at the database at db is not over. A look that somebody asks for, as with
// Flush, does not wait for its end.
func (e *engine) dbRests(db string) bool {
	return !e.fullDue && e.clock().Now().Before(e.dbs.tried[db].next)
}

// theirsWaits reports whether a version of another device waits here for the database at db, or is asked for. The router would
// refuse a change of this one now: it waits, too, and is kept as a copy when that version lands (place). What was not used last time and is
// asked for again (lookAtNotes) is no such version: it goes when this one goes up.
func (e *engine) theirsWaits(db string) bool {
	comes := func(p string) bool {
		_, deferred := e.deferred[p]
		return deferred || e.comesLater(p) && !(e.signs() && e.noted[p])
	}
	return e.dbs.waits[db].theirs || comes(db) || comes(walOf(db))
}

// ownWaits has this device's own change of the database at db wait, like any file that a program holds.
func (e *engine) ownWaits(db string) {
	e.noteHeld(db)
	if _, waits := e.dbs.waits[db]; !waits {
		e.setWait(db, dbWait{since: e.clock().Now()})
	}
}

func (e *engine) setWait(db string, w dbWait) {
	if e.dbs.waits == nil {
		e.dbs.waits = map[string]dbWait{}
	}
	e.dbs.waits[db] = w
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.theirDBs == nil {
		e.theirDBs = map[string]bool{}
	}
	if delete(e.theirDBs, db); w.theirs && !w.guessed {
		e.theirDBs[db] = true
	}
}

func (e *engine) dropWait(db string) {
	delete(e.dbs.waits, db)
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.theirDBs, db)
}

// warnDB names a database that waits, once.
func (e *engine) warnDB(db string) {
	if w := e.dbs.waits[db]; !w.told {
		w.told = true
		e.setWait(db, w)
		e.warn(contract.WarnUnsafePath, db, "a program has this database open; it syncs when the program closes it",
			map[string]any{"path": db, "rule": "in_use", "database": true})
	}
}

// dbWent ends the wait of a database, and its warning.
func (e *engine) dbWent(db string) {
	e.dropWait(db)
	delete(e.dbs.tried, db)
	if rule := e.unsafeRule(db); rule == "in_use" || rule == ruleHalf {
		e.clearWarn(contract.WarnUnsafePath, db)
	}
	if _, held := e.inUse[db]; held {
		e.markDirty(db) // its own change waited for that (dbFile)
	}
}

// ownWent ends the wait of a database whose own change was held until this scan. A version of another device waits on.
func (e *engine) ownWent(db string) {
	if e.dbs.seen[db] && !e.theirsWaits(db) {
		e.dbWent(db)
	}
}

// dbFree looks at the databases that wait, with every wake: when one is free, what is here is scanned and what the router has
// is fetched, once the pause after the last try is over. An app that is seen by the system alone (dbHeld) is looked for once a
// minute, not with every wake.
func (e *engine) dbFree() {
	e.startDBs()
	now := e.clock().Now()
	for _, db := range slices.Sorted(maps.Keys(e.dbs.waits)) {
		w := e.dbs.waits[db]
		if e.dbLeftOut(db) {
			e.dbWent(db) // the person did not want to wait
			continue
		}
		if w.half {
			e.askHalves(db, now)
			continue
		}
		if w.theirs && e.dbRests(db) {
			continue
		}
		if e.isDB(db) && (e.dbBusy(db) || w.theirs && e.dbHeld(e.runCtx, db, contract.RootLookIntervalMs*time.Millisecond)) {
			if w.theirs || now.Sub(w.since) >= contract.GitLockMaxWaitMs*time.Millisecond {
				e.warnDB(db)
			}
			continue
		}
		if e.dropWait(db); w.theirs {
			e.askBoth(&dbSet{db: db})
		}
		e.markDirty(db, walOf(db))
	}
}

// loadDBs puts the databases that waited before the restart back on the list, by their warnings.
func (e *engine) loadDBs() {
	e.dbs.seen, e.dbs.copied, e.dbs.tried = map[string]bool{}, map[string]string{}, map[string]heldFile{}
	e.dbs.servers, e.dbs.asked = map[string]bool{}, map[string]bool{}
	for _, p := range e.warnedKeys(contract.WarnUnsafePath) {
		if e.unsafeRule(p) == "in_use" {
			e.setWait(p, dbWait{since: e.clock().Now(), theirs: true, guessed: e.meta.Skipped[p].Own})
		} else if e.unsafeRule(p) == ruleHalf {
			e.setWait(p, dbWait{since: e.clock().Now(), theirs: true, half: true})
		}
	}
}

// startDBs sees once to what an earlier run left: a conflict copy that it was stopped in the middle of (copySet, placeBeside), and
// the folders of database servers whose files the router has.
func (e *engine) startDBs() {
	if e.dbs.started {
		return
	}
	e.dbs.started = true
	there := func(p string) bool { st, err := e.lstatPath(p); return err != nil || st.Kind != kindNone }
	for cp, of := range e.meta.ConflictOf {
		copied, part := dbOf(cp)
		if db, _ := dbOf(of.Path); part != dbWal && part != dbJournal || db == of.Path {
			continue
		} else if there(copied) && !there(cp) && !there(db) && there(of.Path) {
			if err := e.fs.rename(e.localPath(of.Path), e.localPath(cp)); err != nil {
				e.log.Warn("the rest of a database's conflict copy", "path", cp, "err", err)
				continue
			}
		}
		delete(e.meta.ConflictOf, cp)
		e.metaDirty = true
	}
	for _, cp := range e.meta.BesideDBs {
		if !there(cp) && there(walOf(cp)) { // the version comes again, as a whole
			if err := e.fs.remove(e.localPath(walOf(cp)), false); err != nil {
				e.log.Warn("half of a database's conflict copy", "path", cp, "err", err)
			}
		}
	}
	maps.DeleteFunc(e.meta.HalfDBs, func(db string, _ bool) bool { return e.recs[db] == nil && !there(db) })
	for db := range e.meta.HalfDBs { // stopped in the middle of a landing: what is missing was deleted by nobody, and comes again
		if !e.signs() {
			break
		}
		for _, p := range []string{db, walOf(db)} {
			if e.recs[p].observed() && !there(p) {
				e.fetchAgain(p)
			}
		}
		e.askBoth(&dbSet{db: db})
	}
	isMark := func(p string) bool {
		return baseOf(parentOf(p)) == redisLog || slices.ContainsFunc(serverMarks, func(m [2]string) bool { return m[0] == baseOf(p) })
	}
	for p := range e.recs {
		if dir := parentOf(p); dir != "" && !e.dbs.servers[dir] && isMark(p) {
			e.askServer(dir)
		}
	}
}

// What goes up.

// inData reports whether the data layer has the file at p (isBig).
func (e *engine) inData(p, name string, st localStat) bool {
	big, _ := e.isBig(p, name, st)
	return big
}

// partsFollow gives what lies beside a database the capitals that the database has by now, and returns the names that are in the folder then.
// Who gives Data.db the name data.db does not think of its -wal, and on a disk that knows no capitals a program finds that all the same: the
// two are one database there, so they go up as one (state.md §8.3).
func (e *engine) partsFollow(dir, dirName string, names []string) []string {
	if e.diskFold() == contract.FoldNone || inGit(joinPath(dir, "x")) {
		return names
	}
	key := func(n string) string { return ignoreKey(nfc(n), e.diskFold()) }
	for i, n := range names {
		of, part := dbOf(n)
		if part == dbMain || slices.Contains(names, of) {
			continue
		}
		at := slices.IndexFunc(names, func(m string) bool { return key(m) == key(of) })
		if at < 0 || !e.isDB(joinPath(dir, nfc(names[at]))) {
			continue
		}
		now := names[at] + dbSuffixes[part]
		if err := e.fs.rename(joinPath(dirName, n), joinPath(dirName, now)); err != nil {
			e.log.Debug("the other half of a database keeps its old capitals", "err", err)
			continue
		}
		names[i] = now
	}
	return names
}

// dbFile settles in a scan what the file it is to a database. true: it is not listed. A database that changed and that is not
// whole now is held, with its -wal, as a file that nobody can read (D-424).
func (e *engine) dbFile(it *localItem, fr *frame, present map[string]bool, out *scanOut) bool {
	db, part := dbOf(it.path)
	name, beside := strings.CutSuffix(it.name, dbSuffixes[part])
	hold := func() { it.unstable, it.unknown, it.held = true, true, true }
	r, rw := e.recs[db], e.recs[walOf(db)]
	if part == dbMain {
		base := baseOf(name)
		alone := !present[walOf(base)] && !present[base+dbSuffixes[dbShm]] && !present[base+dbSuffixes[dbJournal]]
		same := r.observed() && unchanged(it.st, r.Local)
		if alone && (it.st.Size%dbPageMin != 0 || same && !rw.observed()) {
			if !same && e.dbs.seen[db] && !e.isDB(db) {
				delete(e.dbs.seen, db) // another file has the name of the former database now, and is one like any other
			}
			return false // most files end here
		}
		known := same && it.st.Size > 0 && e.dbs.seen[db] // an earlier scan read its first bytes
		if e.dbs.seen[db] = true; !known && !e.isDB(db) { // it looks into this one, whatever its size is
			delete(e.dbs.seen, db)
			return false
		}
		if e.inData(db, it.name, it.st) {
			return false
		}
		w, _ := e.fs.lstat(walOf(name))
		if same && (filled(w) == rw.observed() && (!filled(w) || unchanged(w, rw.Local)) || filled(w) && e.walKept(db, fr)) {
			return false // nothing of it goes up
		}
		wal := filled(w) && (e.walKept(db, fr) || e.inData(walOf(db), walOf(name), w))
		if wal || e.dbBusy(db) || e.theirsWaits(db) {
			hold()
			it.killed = e.dbKilled(db, wal)
		}
		return false
	}
	stays := out.excluded[db]
	if !beside || !present[baseOf(name)] || (stays || !e.dbs.seen[db]) && !e.isDB(db) {
		return false
	}
	if e.dbs.seen[db] = !stays; stays || part != dbWal { // it may have become one since the scan met it
		out.excluded[it.path] = true
		return true
	}
	x := out.items[db]
	held := x != nil && x.held
	if !filled(it.st) && !(held && rw.observed()) {
		return true // what the router has of it goes (diff)
	}
	if big := out.big[db] != nil; held || big && !e.inData(it.path, it.name, it.st) {
		hold()
		it.killed = held && x.killed
		return false
	}
	older := rw.remote() && r.remote() && rw.Version < r.Version
	if e.signs() && rw.remote() { // a hub that went back counts its versions anew
		fits, newer, err := e.walBelongs(db)
		older = err == nil && !fits && !newer
	}
	if rw.remote() && !rw.observed() && (r == nil || r.observed() && older) && !e.dbComes(db) {
		// The router's belongs to an older version of the database, or to none. The new one takes its place, and is no conflict.
		n := *rw
		n.Local = localStat{Kind: kindFile}
		e.setRec(it.path, &n)
	}
	return false
}

// holdHalf holds the other half of a database when the file at p became the data layer's after the scan met both (giveRoom): two ways
// lead to another device then, and nothing holds the halves together on them.
func (e *engine) holdHalf(p string, out *scanOut) {
	other := walOf(p)
	if !e.dbs.seen[p] {
		db, part := dbOf(p)
		if other = db; part != dbWal || !e.dbs.seen[db] {
			return
		}
	}
	if it := out.items[other]; it != nil {
		it.unstable, it.unknown, it.held = true, true, true
	}
}

// walKept reports whether a rule keeps the filled -wal of the database at db on this device. It cannot travel then, like one that is a
// big file beside a database that is none, and a database that changed waits until it is empty.
func (e *engine) walKept(db string, fr *frame) bool {
	d, rw := e.upRules.decideIn(fr, walOf(db), false), e.recs[walOf(db)]
	return d.excluded && !(rw != nil && e.rules.overrideEntry(d, rw.NSO))
}

// ofDB reports whether p is a database that a scan met, or its -wal.
func (e *engine) ofDB(p string) bool {
	db, part := dbOf(p)
	return e.dbs.seen[p] || part == dbWal && e.dbs.seen[db]
}

// dbFor is the database that a scan met whose -wal p is, else p.
func (e *engine) dbFor(p string) string {
	if e.ofDB(p) && !e.dbs.seen[p] {
		p, _ = dbOf(p)
	}
	return p
}

// dbThere is which version of a database the router has, of which nothing goes up now. p can be its -wal.
func (e *engine) dbThere(p string) contract.DatabaseVersion {
	switch db := e.dbFor(p); {
	case !e.ofDB(p):
	case e.theirsWaits(db) && !e.dbs.waits[db].guessed:
		return contract.DatabaseOther
	case e.recs[db].remote():
		return contract.DatabaseOlder
	}
	return ""
}

// seenOf is dbOf for the change c of a database that a scan met, or of its -wal.
func (e *engine) seenOf(c change) (db string, part dbPart, ok bool) {
	if db, part = dbOf(c.path); e.dbs.seen[c.path] {
		db, part = c.path, dbMain // also one whose own name ends like a part of another
	}
	return db, part, part <= dbWal && c.kind == contract.EntryFile && e.dbs.seen[db]
}

// dbChange is what the changes of a commit say of one database.
type dbChange struct{ x, wal *change }

func (e *engine) dbChanges(changes []change) map[string]*dbChange {
	sets := map[string]*dbChange{}
	for i := range changes {
		db, part, ok := e.seenOf(changes[i])
		if !ok {
			continue
		}
		if sets[db] == nil {
			sets[db] = &dbChange{}
		}
		if part == dbWal {
			sets[db].wal = &changes[i]
		} else {
			sets[db].x = &changes[i]
		}
	}
	return sets
}

func isPut(c *change) bool { return c != nil && c.op == contract.OpPut }

// wholeSets completes the changes of each database: x and its filled -wal go up together, also when only one of them changed.
// One that a program has open by now waits.
func (e *engine) wholeSets(changes []change) []change {
	sets := e.dbChanges(changes)
	if len(sets) == 0 {
		return changes
	}
	var out []change
	for _, c := range changes {
		if _, _, ok := e.seenOf(c); !ok {
			out = append(out, c)
		}
	}
	for _, db := range slices.Sorted(maps.Keys(sets)) {
		s := sets[db]
		whole := e.wholeSet(db, s)
		for _, c := range []*change{s.x, s.wal} {
			if whole == nil && isPut(c) {
				e.movedOn(*c)
			}
		}
		out = append(out, whole...)
	}
	return out
}

func (e *engine) wholeSet(db string, s *dbChange) (out []change) {
	add := func() []change {
		for _, c := range []*change{s.x, s.wal} {
			if c != nil {
				out = append(out, *c)
			}
		}
		return out
	}
	if !e.isDB(db) {
		return add() // deleted here, with its -wal or without it
	}
	if e.dbBusy(db) {
		e.ownWaits(db)
		return nil
	}
	if e.theirsWaits(db) {
		return nil // the scan looks at it again (dbFile)
	}
	if renamed, err := e.renamedHere(db, s); err != nil {
		e.retryLater(db)
		return nil
	} else if renamed {
		return add()
	}
	wal, name := walOf(db), e.localPath(db)
	r, rw := e.recs[db], e.recs[wal]
	w, err := e.fs.lstat(walOf(name))
	if err != nil {
		e.retryLater(db)
		return nil
	}
	if rw.remote() && rw.Size > 0 && !rw.observed() && r.observed() && !inGit(db) && !e.upRules.decide(wal, false).excluded {
		fits, newer, err := false, false, error(nil)
		if e.signs() {
			fits, newer, err = e.walBelongs(db)
		} else {
			fits, newer, err = e.walFits(e.runCtx, db, r.Version, r.ContentID, rw.Version)
		}
		if err != nil {
			e.retryLater(db)
			return nil
		}
		if fits || newer { // a program opened this version before its -wal was here: what it wrote is on half of it (place)
			e.askBoth(&dbSet{db: db})
			return nil
		}
	}
	if e.signs() && s.wal == nil && s.x != nil && !filled(w) && !rw.remote() {
		left, wait := e.leftWal(db)
		if wait {
			return nil
		}
		rw = left
	}
	switch {
	case filled(w):
		if !isPut(s.wal) {
			s.wal = e.putOf(wal, walOf(name))
		}
		if !isPut(s.x) {
			s.x = e.putOf(db, name)
		}
		if s.x == nil || s.wal == nil {
			e.retryLater(db)
			return nil
		}
		s.wal.phase = s.x.phase
	case isPut(s.wal): // emptied since the scan
		e.retryLater(db)
		return nil
	case s.wal == nil && s.x != nil && rw.remote():
		c := deleteChange(wal, rw, s.x.phase)
		s.wal = &c
		fallthrough
	case s.wal != nil:
		if s.wal.counted = 0; s.x != nil { // its rows are in the database, so nobody lost a file (state.md §9)
			s.wal.phase = s.x.phase
		}
	}
	if e.signs() && s.wal != nil && s.x == nil { // one stamp says that they belong together, so neither goes without the other
		if s.x = e.putOf(db, name); s.x == nil {
			e.retryLater(db)
			return nil
		}
		s.wal.phase = s.x.phase
	}
	return add()
}

// renamedHere reports whether the database that s deletes at db got other capitals here. A disk that knows no capitals opens it at its old name
// too, and there it would go up once more, beside its new name (state.md §5.3). err: the disk does not say it now.
func (e *engine) renamedHere(db string, s *dbChange) (bool, error) {
	if isPut(s.x) || isPut(s.wal) {
		return false, nil // the scan found it by this name
	}
	other, err := e.otherName(db)
	return other != "", err
}

// putOf is the change that sends the file at p as it is on the disk, local name name; nil when it does not stand still.
func (e *engine) putOf(p, name string) *change {
	d, st, err := e.hashFile(name)
	if err != nil {
		return nil
	}
	r, base := e.recs[p], contract.BaseAbsent()
	it := &localItem{path: p, name: name, st: st, digest: &d, override: r != nil && r.NSO}
	if e.fs.windows { // its disk has no executable bit (windowsFile)
		if it.st.Mode = 0o644; r != nil && r.Exec {
			it.st.Mode = 0o755
		}
	}
	if r.remote() {
		base = contract.BaseVersion(r.Version)
	}
	c, _ := e.createChange(it, base)
	return &c
}

// unparted has what is ready wait when the other half of its database does.
func (e *engine) unparted(ready, waiting []change) (_, _ []change) {
	has := map[string]bool{}
	for db, s := range e.dbChanges(waiting) {
		has[db] = s.x != nil || s.wal != nil
	}
	if len(has) == 0 {
		return ready, waiting
	}
	ready = slices.DeleteFunc(ready, func(c change) bool {
		db, _, ok := e.seenOf(c)
		if ok = ok && has[db]; ok {
			waiting = append(waiting, c)
		}
		return ok
	})
	return ready, waiting
}

// wholeStill drops from a batch each database that is not whole any more: a program has it open by now, one of its files moved
// since it was read, only one half is left, or the router has another version of it (resolveConflict). Two files that stood
// still, both after both were read, are of one moment.
func (e *engine) wholeStill(batch []change) []change {
	sets := e.dbChanges(batch)
	if len(sets) == 0 {
		return batch
	}
	moved := func(c *change) bool {
		st, err := e.fs.lstat(c.name)
		return err != nil || !st.sameFile(c.st)
	}
	broken := map[string]bool{}
	for db, s := range sets {
		if !e.isDB(db) { // it was deleted here, or is another file by now
			if broken[db] = isPut(s.x) && moved(s.x); broken[db] {
				e.retryLater(db)
			}
			continue
		}
		w, err := e.fs.lstat(walOf(e.localPath(db)))
		busy := e.dbBusy(db)
		if err == nil && !busy && !e.theirsWaits(db) {
			renamed := false
			if renamed, err = e.renamedHere(db, s); renamed {
				continue // what stands here is another path's
			}
		}
		if busy || e.theirsWaits(db) || err != nil || isPut(s.x) && moved(s.x) || isPut(s.wal) && moved(s.wal) ||
			filled(w) && (!isPut(s.x) || !isPut(s.wal)) || !filled(w) && isPut(s.wal) || e.signs() && (s.x == nil || s.wal == nil && e.walThere(db)) {
			if broken[db] = true; busy {
				e.ownWaits(db)
			} else {
				e.retryLater(db)
			}
		}
	}
	return together(slices.DeleteFunc(batch, func(c change) bool {
		db, _, ok := e.seenOf(c)
		if ok = ok && broken[db]; ok && c.op == contract.OpPut {
			e.movedOn(c)
		}
		return ok
	}))
}

// together puts each -wal right behind its database in an ordered list, so that no cut parts them (pairAt).
func together(list []change) []change {
	wals := map[string]int{}
	for i, c := range list {
		if db, part := dbOf(c.path); part == dbWal {
			wals[db] = i
		}
	}
	if len(wals) == 0 {
		return list
	}
	xs := map[string]bool{}
	for _, c := range list {
		if _, ok := wals[c.path]; ok {
			xs[c.path] = true
		}
	}
	out := make([]change, 0, len(list))
	for _, c := range list {
		if db, part := dbOf(c.path); part == dbWal && xs[db] {
			continue
		}
		if out = append(out, c); xs[c.path] {
			out = append(out, list[wals[c.path]])
		}
	}
	return out
}

// pairAt reports whether the change at i belongs to the one before it (together).
func pairAt(list []change, i int) bool {
	return i > 0 && i < len(list) && list[i].path == walOf(list[i-1].path)
}

// halfOf is where a commit that is too large is cut; 0: it cannot be.
func halfOf(batch []change) int {
	half := firstTurns(batch)
	if half == 0 {
		half = len(batch) / 2
	}
	if pairAt(batch, half) {
		half++
	}
	return half % len(batch)
}

// The folder of a database server.

// serverMarks are the files by which it is told, each with one that has to be there too: PostgreSQL's PG_VERSION stands in the folder
// of every one of its databases, and people name files after the storage of MongoDB. MySQL and MariaDB have one of their own. Redis
// writes its log to a folder with this name, with a list of the parts (serverMark).
var serverMarks = [][2]string{{"PG_VERSION", "global/pg_control"}, {"ibdata1", "ibdata1"}, {"WiredTiger", "WiredTiger.wt"}}

const redisLog, redisList = "appendonlydir", ".manifest"

// serverMark is the path of the file by which folder dir, which has the names present, is told; "": it is none.
func serverMark(lstat func(string) (localStat, error), dir string, present map[string]bool) string {
	files := func(names ...string) bool { // also those that nobody can look at
		return !slices.ContainsFunc(names, func(n string) bool {
			st, err := lstat(joinPath(dir, n))
			return err == nil && st.Kind != kindFile
		})
	}
	for _, m := range serverMarks {
		if present[m[0]] && files(m[0], m[1]) {
			return joinPath(dir, m[0])
		}
	}
	for n := range present {
		if baseOf(dir) != redisLog {
			break
		} else if strings.HasSuffix(n, redisList) && files(n) {
			return joinPath(dir, n)
		}
	}
	return ""
}

// serverFolder reports whether folder dir, which has the names present, is the data of a PostgreSQL, MySQL, MongoDB or Redis
// server: it stays on this device (D-1077). Never the linked folder or one with a .git, not one that is the data layer's, and not
// one that git tracks, since a repository can hold such a folder as test data. When nobody can say what git tracks, it stays.
func (e *engine) serverFolder(dir string, present map[string]bool) bool {
	mark := ""
	if dir != "" && !present[".git"] {
		mark = serverMark(e.lstatPath, dir, present)
	}
	is := mark != ""
	if is {
		f, _, err := e.dataFacts(mark, 0, true)
		is = err != nil || f.Git != contract.DataGitTracked && f.Git != contract.DataGitLFS
	}
	if is && e.handing {
		_, theirs := e.s.deps.Data.Has(e.ns, dir)
		is = !theirs
	}
	if delete(e.dbs.servers, dir); is {
		e.dbs.servers[dir] = true
	}
	return is
}

// askServer is serverFolder for the folder dir as it is on the disk now.
func (e *engine) askServer(dir string) {
	fd, err := e.fs.openDir(e.localPath(dir), false)
	if err != nil {
		return
	}
	names, _ := readDirNames(fd)
	closeDir(fd)
	present := map[string]bool{}
	for _, n := range names {
		present[n] = true
	}
	if e.dataRules == nil {
		defer e.endBig() // of the question about git
	}
	e.serverFolder(dir, present)
}

// comesToServer is inServer for what another device sends or deletes. That can come before this device looked at everything, after a start
// or in a flush, and a server may have begun in a folder since the look before. So until then the disk is asked about each folder above p,
// once: what a server has there is its own (D-1183).
func (e *engine) comesToServer(p string) bool {
	for dir := parentOf(p); dir != "" && !e.looked && !e.dbs.asked[dir]; dir = parentOf(dir) {
		e.dbs.asked[dir] = true
		e.askServer(dir)
	}
	return e.inServer(p)
}

// inServer reports whether p is the folder of a database server, or in one.
func (e *engine) inServer(p string) bool {
	for q := p; q != "" && len(e.dbs.servers) > 0; q = parentOf(q) {
		if e.dbs.servers[q] {
			return true
		}
	}
	return false
}
