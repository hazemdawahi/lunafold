package sync

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	gosync "sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The hand-over between the file sync and the data layer (data-moves.md §4.5): every file is with exactly one of the two. The
// rest of the package only asks here. Without a data layer, and where the router keeps no big files, nothing here does anything.
//
// The file sync keeps the record of an entry whose file is a big one by now: the version that this device had of it, and how
// the file looks. It sends nothing for it, deletes nothing for it, and never touches the file. A file comes back in one commit
// (fromData), and only when the data layer asks for it (TakeBack).

// dataHand is the engine's part of the hand-over. The engine goroutine owns it, but for what mu guards.
type dataHand struct {
	// handing: big files are the data layer's in this round. They are too while nobody knows yet, and wait. dataRules answer what
	// is data, for one scan, with the git indexes that were read last. lfs has the folders in which .gitattributes may give files
	// to Git LFS.
	handing   bool
	dataRules *OwnRules
	indexes   map[string]readIndex
	lfs       map[string]bool
	inPacks   map[string]bool // what inPack found
	// noFolders are the folders that are not made while changes are applied (onlyBig).
	noFolders map[string]bool
	// asked are the files that the data layer gives back; backs those of them whose entry was read, with its version (0: none).
	asked map[string]bool
	backs map[string]int64
	// news are the big files of which the router said that they ended (Told): the index says what is there now.
	news map[string]contract.DataSet
	// frees are the files that the file sync has by now, and that the data layer has still to let go: with the version up to which it
	// does (SyncData.Release).
	frees map[string]int64
	// refusedBig are files that the router takes for big ones although this device does not have that version, as they were then.
	refusedBig map[string]localStat
	// wasOn and wasKnown are what On said at the last round. closedAt is since when something waits for the records of the big files
	// (awaitRecords).
	wasOn, wasKnown bool
	// ordinary: no record of this device is one of a big file any more (allOrdinary).
	ordinary bool
	closedAt time.Time

	// recMu guards the map recs, for those who ask from another goroutine: only setRec and delRec, init and resetTree write it.
	recMu gosync.RWMutex
	// bigs are the paths without a record of which the router said that they are big files. recMu guards it.
	bigs map[string]bool
	// own are the rule files whose text here counts, not the one on the disk (OwnRule), by folded path, as the last round left them,
	// and ready whether a look at the space tells anything yet. recMu guards both.
	own     map[string]ownRule
	ownFold contract.RuleFold
	ready   bool

	dataRoom
}

// ruleBigFilesClosed is the unsafe_path rule of a change that waits since the records of the big files do not open here.
const ruleBigFilesClosed = "big_files_closed"

func newDataHand() dataHand {
	return dataHand{lfs: map[string]bool{}, inPacks: map[string]bool{}, asked: map[string]bool{}, backs: map[string]int64{}, frees: map[string]int64{}, news: map[string]contract.DataSet{},
		refusedBig: map[string]localStat{}, bigs: map[string]bool{}, dataRoom: newDataRoom()}
}

// Marks of a record.

// big reports a record of an entry whose file is the data layer's.
func (r *record) big() bool { return r != nil && r.Data }

// unseen reports whether a file that this device has no record of can be the data layer's: it is a big one whatever else is so.
func (r *record) unseen(p string, st localStat) bool {
	return !r.observed() && st.Kind == kindFile && (st.Size >= contract.DataMinBytes || contract.IsWeightsFile(p, st.Size))
}

// hasBig reports whether the router has answered for the file at p as a data set of its own.
func (e *engine) hasBig(p string) (contract.DataSet, bool) {
	if e.s.deps.Data == nil {
		return contract.DataSet{}, false
	}
	set, ok := e.s.deps.Data.Has(e.ns, p)
	return set, ok && set.Kind == contract.DataFileSet
}

// isLine reports whether the file at p is one of a pack that is here. The router marks no entry for those: one that it has at p is from
// before a rule left the file out, and only the record marks it, while the pack has the file (record.Line).
func (e *engine) isLine(p string) bool {
	if e.s.deps.Data == nil {
		return false
	}
	set, ok := e.s.deps.Data.Has(e.ns, p)
	return ok && set.Kind == contract.DataPack
}

// belongsToData reports whether the file at p is the data layer's, whatever its size is.
func (e *engine) belongsToData(p string) bool {
	if e.recs[p].big() || e.bigs[p] {
		return true
	}
	set, ok := e.hasBig(p)
	return ok && set.Version > e.frees[p]
}

// sameData reports whether a file is as the data layer names it.
func (s localStat) sameData(d contract.DataStat) bool {
	return s.Kind == kindFile && s.Size == d.Size && s.MtimeNs == d.MtimeNs && s.Ino == d.Ino
}

// The round.

// askData asks once a round who has the big files. A change of the answer makes a full scan due.
func (e *engine) askData() {
	if d := e.s.deps.Data; d != nil {
		on, known := d.On()
		if e.handing = on || !known; on != e.wasOn || known != e.wasKnown {
			if e.wasOn, e.wasKnown, e.fullDue = on, known, true; known {
				e.recordsOpen()
			}
		}
		if !e.handing {
			for p := range e.words {
				e.setWord(p, nil)
			}
			clear(e.couldGo)
		}
	}
}

// awaitRecords notes that something waits for the records of the big files. Nobody tells when they open, so the loop asks (nextWake).
func (e *engine) awaitRecords() {
	if e.closedAt.IsZero() {
		e.closedAt = e.clock().Now()
	}
}

// recordsOpen has another go at what waited for the records of the big files. The files that isBig let wait are looked at by the full
// scan that is due.
func (e *engine) recordsOpen() {
	e.closedAt = time.Time{}
	for p, it := range e.deferred {
		if it.closed {
			it.tries, it.next, it.closed = 0, time.Time{}, false
			e.deferred[p] = it
			e.deferAt = e.clock().Now()
		}
	}
	for _, p := range e.warnedKeys(contract.WarnUnsafePath) {
		if e.unsafeRule(p) == ruleBigFilesClosed {
			e.clearWarn(contract.WarnUnsafePath, p)
		}
	}
}

// dataRound is the part of a round before its scan: it takes the files that the data layer gives back, and lets go of those that
// were sent.
func (e *engine) dataRound(ctx context.Context) error {
	if e.s.deps.Data == nil {
		return nil
	}
	e.letGo(ctx)
	if !e.handing {
		return nil
	}
	if e.wasOn && !e.meta.Marks {
		// These records are from a program that knew no big files, and could change one as the ordinary file that it was.
		all, _, err := e.listIndex(ctx)
		if err != nil {
			return err
		}
		for i := range all {
			if all[i].Data {
				e.noteMarked(&all[i])
			}
		}
		e.meta.Marks, e.metaDirty = true, true
	}
	e.bringHome(ctx)
	if len(e.asked)+len(e.news) == 0 {
		return nil
	}
	paths := slices.Sorted(maps.Keys(e.asked))
	for p := range e.news {
		if !e.asked[p] {
			paths = append(paths, p)
		}
	}
	entries, err := e.entriesOf(ctx, paths)
	if err != nil {
		return err
	}
	gone := map[string]bool{}
	var deletes []applyItem
	for p, set := range e.news {
		delete(e.news, p)
		if gone[p] = e.hear(p, set, entries[p]); gone[p] {
			deletes = append(deletes, applyItem{path: p, op: contract.OpDelete, refetch: true, end: set.Version})
		}
	}
	for _, p := range paths {
		if !e.asked[p] {
			continue
		}
		delete(e.asked, p)
		en, r := entries[p], e.recs[p]
		_, waits := e.deferred[p]
		_, has := e.s.deps.Data.Has(e.ns, p)
		switch {
		case gone[p] || waits: // another device was first, and what it did comes
		case en == nil && !has && !r.big() && r.observed(): // asked by a look from before the file sync had it, and it was deleted elsewhere since
		case e.upRules.decide(p, false).excluded: // it would go nowhere, so it stays where it is known
		case en != nil && !en.Data && r != nil && !r.Data && r.Version == en.Version && r.observed():
			set, _ := e.hasBig(p)
			e.frees[p] = cmp.Or(versionOf(en.WasData), set.Version) // it was sent before, and only the word that it was is lost
		case en != nil && !en.Data && (r == nil || r.Version != en.Version || r.Never):
			e.refetch[p] = false // another device made it an ordinary file, and this one never had that version
		default:
			e.backs[p] = 0
			if en != nil {
				e.backs[p] = en.Version
			}
			delete(e.refusedBig, p)
			e.markDirty(p)
		}
		if _, back := e.backs[p]; !back {
			delete(e.homes, p)
		}
	}
	e.letGo(ctx)
	if err := e.applyItems(ctx, deletes); err != nil {
		e.keepWaiting(deletes)
		return err
	}
	if len(e.refetch) > 0 {
		return e.fetchPaths(ctx)
	}
	return nil
}

// hear takes the router's word that the big file at p ended as set; en is the entry by now. gone: the ordinary file that it became is
// deleted, and the data layer still has a version of before.
func (e *engine) hear(p string, set contract.DataSet, en *contract.Entry) (gone bool) {
	r := e.recs[p]
	here, has := e.hasBig(p)
	has = has && here.Version <= set.Version
	switch {
	case en != nil && en.Data:
		e.noteMarked(en)
	case en != nil && (r == nil || r.Data || r.Version != en.Version || r.Never || has && !r.observed()):
		e.refetch[p] = false
	case en != nil && has:
		e.frees[p] = set.Version // a transfer of the big file ended after that
	}
	return en == nil && set.Entry != nil && has
}

// letGo has the data layer let go of the files that the file sync has by now. One that a step or a transfer holds is tried again, and
// one that is a big file once more stays.
func (e *engine) letGo(ctx context.Context) {
	if len(e.frees) == 0 {
		return
	}
	if !e.wasKnown {
		e.awaitRecords()
		return
	}
	e.persist() // a program that is stopped right behind a release knows by then what the file sync has in its place
	for p, ended := range e.frees {
		was, err := e.s.deps.Data.Release(ctx, e.ns, p, ended)
		if err != nil && !contract.IsCode(err, contract.CodeConflict) {
			if !contract.IsCode(err, contract.CodeLocked) {
				e.log.Warn("the data layer does not let go of a file", "path", p, "err", err)
			}
			e.retryLater(p)
			continue
		}
		delete(e.frees, p)
		if e.recs[p] != nil {
			continue
		}
		if cur, err := e.lstatPath(p); err == nil && cur.sameData(was) {
			// The program was stopped in the middle of stillHeld: the index says what takes the place of the file.
			e.setRec(p, &record{Kind: contract.EntryFile, Local: cur, Exec: cur.exec()})
			e.refetch[p] = false
		}
	}
}

// The scan.

// isBig reports whether the file at p is the data layer's, or will be: then the scan lists it among the big ones, and nothing
// is sent for it. asks: that is so only when the router has no room for it, and giveRoom finds that out.
func (e *engine) isBig(p, name string, st localStat) (big, asks bool) {
	delete(e.couldGo, p)
	if !e.handing {
		return false, false
	}
	_, back := e.backs[p]
	_, freed := e.frees[p]
	r := e.recs[p]
	known := r.big() || e.bigs[p]
	if !known && (!r.observed() || !freed && e.inPack(parentOf(p))) {
		_, known = e.s.deps.Data.Has(e.ns, p) // a line of a pack, or one whose record is lost
	}
	if name != p && !known && !e.opens(p) {
		_, line := e.s.deps.Data.Has(e.ns, name) // a pack names its files as the disk does
		return line, false                       // no data set of its own can have the name, so the file goes up as any other
	}
	if _, waits := e.deferred[p]; waits && freed && r == nil {
		return true, false // the data layer let go of it, and what came in its place is not applied yet (stillHeld): sent now, it would undo that
	}
	if !back && !known && st.Size < contract.DataMinBytes && !contract.IsWeightsFile(p, st.Size) && !e.lfs[parentOf(p)] &&
		!strings.Contains(p, "/lfs/objects/") {
		return false, false // no row of the rule makes it data: most files end here
	}
	if known || r.unseen(p, st) {
		if _, open := e.s.deps.Data.On(); !open || !e.wasKnown {
			e.awaitRecords()
			return true, false // the data layer can have it, and its records are not open: sent now, it could undo a delete of another device
		}
	}
	home := back && e.homes[p]
	f, ok, err := e.dataFacts(p, st.Size, (back || known) && !home)
	if err != nil {
		e.log.Warn("nobody can say whether a file is a big one, so it waits", "path", p, "err", err)
		return true, false
	}
	if ok && isData(f) {
		if f.Git == contract.DataGitLFS && e.dataRules.w.isPointer(name, st.Size) {
			return known, false // the content is elsewhere
		}
		without := f
		without.NoRoom, without.Known = false, false
		switch only := !isData(without); {
		case !only:
			e.noBack(p)
			return true, false
		case home:
			return false, false
		case back || known:
			e.noBack(p)
			e.couldGo[p] = st.Size
			return true, false
		case r.observed() && !r.Data && r.Kind == contract.EntryFile && unchanged(st, r.Local):
			return false, false // the router has it as it is
		}
		big, asked := e.roomFor(p, st)
		return big, !asked
	}
	switch {
	case back:
		return false, false
	case known && f.Git == contract.DataGitUnsure:
		return true, false
	case known:
		if at, no := e.refusedBig[p]; !no || at != st {
			if _, has := e.s.deps.Data.Has(e.ns, p); !has {
				e.asked[p] = true // no data layer has it here, so none gives it back
				e.signal()
			}
		}
		return true, false
	}
	return false, false
}

// inPack reports whether folder d is one that a pack has here, or lies in one. It is asked once a scan.
func (e *engine) inPack(d string) bool {
	in, ok := e.inPacks[d]
	if !ok && d != "" {
		in = e.isLine(d) || e.inPack(parentOf(d))
		e.inPacks[d] = in
	}
	return in
}

// opens reports whether the disk has a file by the name p itself, and not only by another spelling of it.
func (e *engine) opens(p string) bool {
	st, err := e.fs.lstat(p)
	return err != nil || st.Kind != kindNone
}

// noBack ends the way back of the file at p.
func (e *engine) noBack(p string) {
	delete(e.backs, p)
	delete(e.homes, p)
}

// dataFacts are what the rule asks about a file (OwnRules.facts).
func (e *engine) dataFacts(p string, size int64, known bool) (contract.DataFacts, bool, error) {
	if e.dataRules == nil {
		r, err := OpenOwnRules(context.Background(), e.dataTreeOptions())
		if err != nil {
			return contract.DataFacts{}, false, err
		}
		if e.indexes != nil {
			r.w.t.indexes = e.indexes
		}
		e.dataRules = r
	}
	return e.dataRules.facts(p, size, known)
}

func (e *engine) dataTreeOptions() DataTreeOptions {
	o := DataTreeOptions{Root: e.fs.root, Strict: !e.laptop(), CaseInsensitive: e.s.id.caseInsensitive(e.ns),
		Kept: e.space.Look, Leaves: func(string, int64) bool { return true }} // isBig asks what follows from it
	switch {
	case e.laptop():
		o.OwnRule = func(p string) ([]byte, bool) {
			r, ok := e.ownRule(p)
			return r.bytes(), ok
		}
	case e.mine() != nil:
		o.OwnRule = e.leftRule
	}
	return o
}

// leftRule is the text of a rule file that went from a server with its folder, while no file is in its place (spaceMeta.LeftRules).
func (e *engine) leftRule(p string) ([]byte, bool) {
	text, left := e.meta.LeftRules[p]
	if left {
		st, err := e.lstatPath(p)
		left = err == nil && st.Kind == kindNone
	}
	return []byte(text), left
}

func (r ownRule) bytes() []byte {
	if r.Absent {
		return nil
	}
	return []byte(r.Data)
}

// beginBig begins the questions of a scan, endBig ends them.
func (e *engine) beginBig(full bool) {
	clear(e.inPacks)
	if full {
		clear(e.lfs)
		clear(e.refusedBig)
	}
}

func (e *engine) endBig() {
	if e.dataRules != nil {
		e.indexes = e.dataRules.w.indexes
		_ = e.dataRules.Close()
		e.dataRules = nil
	}
}

// noteLFS notes whether .gitattributes may give files of folder dir, which has the names present, to Git LFS.
func (e *engine) noteLFS(dir, dirName string, present map[string]bool) {
	if !e.handing {
		return
	}
	says := func(name string) bool {
		b, err := e.fs.readFile(joinPath(dirName, name), maxRuleBytes)
		return err == nil && bytes.Contains(b, []byte("lfs"))
	}
	e.lfs[dir] = dir != "" && e.lfs[parentOf(dir)] || present[gitattributesName] && says(gitattributesName) ||
		present[".git"] && says(".git/info/attributes")
}

// leftToData reports whether nothing goes up for the path of a local name since that is a big file, or was one.
func (e *engine) leftToData(p, name string, st localStat) bool {
	if st.Kind != kindFile {
		return e.handing && st.Kind == kindNone && e.belongsToData(p)
	}
	big, _ := e.isBig(p, name, st)
	return big
}

// seeBig brings the records up to the big files that a scan found. The version of the entry stays, and with it what an older
// program needs: one that is started again finds nothing changed. What another kind of entry stood for goes: it is returned.
func (e *engine) seeBig(out *scanOut) (swapped []string) {
	for p, it := range out.big {
		r := e.recs[p]
		if r == nil {
			continue // the router has no entry, or never told of one
		}
		if r.observed() && r.Kind != contract.EntryFile {
			swapped = append(swapped, p)
			continue
		}
		line := e.isLine(p)
		if _, has := e.hasBig(p); !has && !line && !r.Data {
			continue // nobody has heard of it as a big one: the record says what the router has
		}
		n := *r
		n.Data, n.Line = true, line && (r.Line || !r.Data)
		n.Edited = r.Edited || !e.stillEntry(r, it.st)
		if n.Local, n.LocalName, n.Was = it.st, localNameFor(it), nil; n.Data != r.Data || n.Edited != r.Edited || !unchanged(r.Local, it.st) {
			e.setRec(p, &n)
		}
	}
	for p := range e.couldGo {
		if out.covers(p) && out.big[p] == nil {
			delete(e.couldGo, p)
		}
	}
	for p := range e.backs {
		if out.covers(p) && out.items[p] == nil {
			e.noBack(p) // it is gone, or data again
		}
	}
	return swapped
}

// stillEntry reports whether a file with this stat is the one that this device wrote or sent as the entry in r.
func (e *engine) stillEntry(r *record, st localStat) bool {
	return !r.Edited && !r.Never && (r.observed() && unchanged(st, r.Local) || r.Was != nil && unchanged(st, *r.Was))
}

// goneBig handles a big file that is missing: the data layer knows whether a program deleted it. true: it was one.
func (e *engine) goneBig(p string, r *record) bool {
	if !e.handing || r.Kind != contract.EntryFile || !e.belongsToData(p) || r.Line && e.isLine(p) {
		return false // or a program deleted a line of a pack: the entry that it has from before goes too
	}
	n := *r
	if r.Line { // the pack has no such line any more: the entry is an ordinary one again
		n.Data, n.Line, n.Local, n.LocalName = false, false, localStat{}, ""
		e.setRec(p, &n)
		return true
	}
	n.Data, n.Local, n.LocalName, n.Was = true, localStat{}, "", nil
	e.setRec(p, &n)
	if _, has := e.hasBig(p); !has { // Lunafold took it away
		e.emptyFolders(parentOf(p))
	}
	return true
}

// emptyFolders removes a folder that had nothing but big files and has none now, from this disk alone, and those above it.
func (e *engine) emptyFolders(d string) {
	for ; d != "" && e.recs[d].observed() && e.recs[d].Kind == contract.EntryDir; d = parentOf(d) {
		for q, r := range e.recs {
			if q != d && isUnder(q, d) && r.observed() {
				return
			}
		}
		if e.removeDir(e.localPath(d)) != nil {
			return
		}
		e.unobserve(d)
	}
}

func (e *engine) unobserve(p string) {
	n := *e.recs[p]
	n.Local, n.LocalName = localStat{}, ""
	e.setRec(p, &n)
}

// keepBigFolders leaves out the deletes of folders that hold a big file's entry (data-moves.md §4.5). Where something else has the
// place of the folder (swapped), the entries go with it.
func (e *engine) keepBigFolders(deletes []change, swapped []string) []change {
	above := e.aboveBig()
	if len(above) > 0 && len(swapped) > 0 {
		goes := make(map[string]bool, len(deletes))
		for _, c := range deletes {
			goes[c.path] = true
		}
		for p, r := range e.recs {
			if r.big() && r.remote() && !goes[p] && underAny(p, swapped) {
				c := deleteChange(p, r, phasePre)
				c.counted = 0 // the data layer's delete counts
				deletes = append(deletes, c)
			}
		}
	}
	return slices.DeleteFunc(deletes, func(c change) bool {
		if c.kind != contract.EntryDir || !above[c.path] || underAny(c.path, swapped) {
			return false
		}
		e.unobserve(c.path)
		return true
	})
}

// bigBelow reports whether a file that the data layer has lies in folder d of this disk.
func (e *engine) bigBelow(d string) bool {
	return e.handing && slices.ContainsFunc(e.dirNames(d), func(name string) bool {
		p := joinPath(d, nfc(name))
		if st, err := e.lstatPath(p); err != nil || st.Kind == kindDir {
			return err == nil && e.bigBelow(p)
		}
		_, has := e.s.deps.Data.Has(e.ns, p)
		return has
	})
}

// databaseParts keeps here what belongs to the state of a big database at this moment (its -wal, -shm and -journal): the database
// travels by itself, once nothing is in them. One that the router has from before, when the database was an ordinary file, goes
// up when it is empty, and its delete does: it lies beside the database on other devices, which take no new one until then.
func (e *engine) databaseParts(out *scanOut) {
	for p, it := range out.items {
		switch db, part := contract.DatabasePart(p); {
		case !part || out.big[db] == nil || it.st.Kind != kindFile:
		case !e.recs[p].remote():
			delete(out.items, p)
			out.excluded[p] = true
		case it.st.Size > 0:
			it.unstable = true
		}
	}
}

// partOfBig reports whether p is a part of a database that the data layer has.
func (e *engine) partOfBig(p string) bool {
	db, part := contract.DatabasePart(p)
	return part && e.handing && e.belongsToData(db)
}

// foldersOverBig has a folder at the path of a big file say so (fromData): in one commit the folder is there and the big file ends.
// What goes into it follows once the router has the folder, and nothing else waits for that.
func (e *engine) foldersOverBig(changes []change) []change {
	big := map[string]*int64{}
	at := func(d string) *int64 {
		v, known := big[d]
		if !known {
			if set, has := e.hasBig(d); has {
				v = &set.Version
			}
			big[d] = v
		}
		return v
	}
	for i, c := range changes {
		if c.op == contract.OpMkdir && at(c.path) != nil {
			changes[i].fromData = at(c.path)
			if _, back := e.backs[c.path]; !back {
				e.backs[c.path] = 0 // so sentBack has the data layer let go
			}
		}
	}
	return slices.DeleteFunc(changes, func(c change) bool {
		for d := parentOf(c.path); d != "" && c.op != contract.OpDelete; d = parentOf(d) {
			if at(d) != nil {
				e.retryLater(d)
				return true
			}
		}
		return false
	})
}

// aboveBig are the folders with a big file's entry somewhere in them.
func (e *engine) aboveBig() map[string]bool {
	above := map[string]bool{}
	for p, r := range e.recs {
		for d := parentOf(p); r.big() && !r.Line && d != "" && !above[d]; d = parentOf(d) {
			above[d] = true
		}
	}
	return above
}

// learnBig asks the router about the big files that a scan misses and that were ordinary ones as far as this device knows: an
// entry can have become a big file's since, and nothing in the feed says so. Its delete would be nobody's.
func (e *engine) learnBig(ctx context.Context, out *scanOut) error {
	if !e.handing {
		return nil
	}
	for p, r := range e.recs {
		if r.Data || r.Kind != contract.EntryFile || !r.observed() || r.Size < contract.DataMinBytes && !contract.IsWeightsFile(p, r.Size) ||
			out.items[p] != nil || out.big[p] != nil || !out.covers(p) || out.excludedAt(p) || e.away(p, r.Local) {
			continue
		}
		en, err := e.indexEntry(ctx, p)
		if err != nil {
			return err
		}
		if en != nil && en.Data {
			e.noteMarked(en)
		}
	}
	return nil
}

// giveBack is the change that makes the big file at p an ordinary one again, on top of the entry base. ok is false when the
// router has the file as it is.
func (e *engine) giveBack(p string, it *localItem, r *record, base int64) (c change, ok bool) {
	set, has := e.hasBig(p)
	if !has && r.observed() && !r.big() && r.Version == base && sameContent(it, r) {
		e.adopt(p, it)
		e.noBack(p)
		e.frees[p] = 0
		return c, false
	}
	at := contract.BaseAbsent()
	if base > 0 {
		at = contract.BaseVersion(base)
	}
	if c, ok = e.createChange(it, at); ok && has {
		c.fromData = &set.Version
	}
	return c, ok
}

// sentBack notes that the router has the file of c as an ordinary one now.
func (e *engine) sentBack(c change) {
	p := c.path
	if _, back := e.backs[p]; back {
		if e.homes[p] {
			e.homeAt = time.Time{} // the next one can go at once
		}
		e.noBack(p)
		e.frees[p] = versionOf(c.fromData)
	}
	delete(e.couldGo, p)
	e.setWord(p, nil)
	e.setBig(p, false)
}

func (e *engine) setBig(p string, big bool) {
	if e.bigs[p] == big {
		return
	}
	e.recMu.Lock()
	defer e.recMu.Unlock()
	if e.bigs[p] = big; !big {
		delete(e.bigs, p)
	}
}

// linkOverBig is the change that puts a link at the path of a big file: in one commit the link is there and the big file ends, as when
// it becomes an ordinary one. ok is false while the router has a version of it that is not here: the data layer brings that first.
func (e *engine) linkOverBig(p string, it *localItem, r *record) (c change, ok bool) {
	if at, no := e.refusedBig[p]; no && at == it.st {
		return c, false
	}
	if _, back := e.backs[p]; !back {
		if e.backs[p] = 0; r.remote() {
			e.backs[p] = r.Version
		}
	}
	return e.giveBack(p, it, r, e.backs[p])
}

// bigConflict handles a put that met a big file, or the end of one. handled is false for a conflict of ordinary files; again: the
// change goes out once more.
func (e *engine) bigConflict(c change, ci conflictItem) (next change, again, handled bool) {
	if e.handing && c.op == contract.OpMkdir && ci.Data {
		e.retryLater(c.path) // a version of the big file that this device does not know yet
		return c, false, true
	}
	if !e.handing || c.op != contract.OpPut {
		return c, false, false
	}
	base := int64(0)
	if ci.Current != nil {
		base = ci.Current.Version
	}
	_, back := e.backs[c.path]
	set, has := e.hasBig(c.path)
	switch {
	case !ci.Data && !back && !has:
		return c, false, false
	case !ci.Data && (ci.Current == nil || ci.Current.ContentID == c.contentID()):
		return c, false, false // as any other conflict: sent on no base, or there already
	case !ci.Data:
		e.noBack(c.path)
		e.refetch[c.path] = false // another device was first; its version meets the file here (stillHeld)
		return c, false, true
	}
	if back && has && (c.fromData == nil || *c.fromData != set.Version || c.since() != base) {
		c.fromData, c.base = &set.Version, contract.BaseAbsent()
		if e.backs[c.path] = base; base > 0 {
			c.base = contract.BaseVersion(base)
		}
		return c, true, true
	}
	// The big file has a version that this device does not have. The data layer brings it, and keeps what is here beside it.
	e.noBack(c.path)
	e.refusedBig[c.path] = c.st
	if ci.Current != nil {
		e.noteMarked(ci.Current)
	}
	if r := e.recs[c.path]; r != nil {
		n := *r
		n.Data, n.Edited, n.Local, n.Was = true, true, c.st, nil
		if c.kind != contract.EntryFile {
			n.Local = localStat{}
		}
		e.setRec(c.path, &n)
	} else {
		e.setBig(c.path, true)
	}
	return c, false, true
}

// What comes from the router.

// noteMarked notes an entry that says data. This device keeps the version that it had. A folder or a link is no big file, whatever is
// said of its path: taken for one, it would be deleted for everyone as soon as a scan finds the file here (seeBig).
func (e *engine) noteMarked(en *contract.Entry) {
	if en.Kind != contract.EntryFile {
		return
	}
	delete(e.deferred, en.Path)
	delete(e.refetch, en.Path)
	delete(e.noSpace, en.Path)
	e.clearWarn(contract.WarnUnsafePath, en.Path)
	n := &record{Never: true}
	if r := e.recs[en.Path]; r != nil {
		if r.Data && !r.Line {
			return
		}
		*n = *r
	} else {
		n.setRemote(en)
	}
	n.Data, n.Line = true, false
	e.setRec(en.Path, n)
}

// takeMarked takes the changes of big files out of items: they are applied to no disk.
func (e *engine) takeMarked(items []applyItem) []applyItem {
	if !e.handing {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(it applyItem) bool {
		if it.entry != nil {
			if it.entry.Data && it.entry.Kind == contract.EntryFile {
				e.noteMarked(it.entry)
				return true
			}
			return false
		}
		r := e.recs[it.path]
		if r != nil && (r.Kind != contract.EntryFile || r.Version >= it.seq && !it.refetch) || !e.belongsToData(it.path) {
			return false
		}
		here, has := e.hasBig(it.path)
		if it.end > 0 && here.Version <= it.end {
			return false // the delete of what the big file became
		}
		if !has && r.observed() && !r.Edited && !r.Never && !e.isLine(it.path) {
			// The file here is the ordinary one that is deleted. The mark speaks of the big file that came there after that, and the data
			// layer has not taken it yet.
			n := *r
			n.Data = false
			e.setRec(it.path, &n)
			return false
		}
		delete(e.deferred, it.path)
		delete(e.refetch, it.path)
		if r != nil {
			e.delRec(it.path)
			e.setBig(it.path, !r.Line)
		}
		return true
	})
}

// onlyBig are the folders among items that have big files in them and nothing else: no device makes them for that.
func (e *engine) onlyBig(items []applyItem) map[string]bool {
	if !e.handing {
		return nil
	}
	above := e.aboveBig()
	if len(above) == 0 {
		return nil
	}
	keep := func(p string) {
		for d := parentOf(p); d != "" && above[d]; d = parentOf(d) {
			delete(above, d)
		}
	}
	holds := map[string]bool{}
	for p, r := range e.recs {
		if holds[parentOf(p)] = true; r.Kind != contract.EntryDir && !r.Data {
			keep(p)
		}
	}
	for _, it := range items {
		if holds[parentOf(it.path)] = true; it.entry != nil && !it.isDir() {
			keep(it.path)
		}
	}
	for _, it := range items {
		if it.isDir() && !holds[it.path] {
			keep(it.path) // an empty folder is something too
		}
	}
	return above
}

// stillHeld has the data layer let go of the file at the path of it, an ordinary version that is newer than what this device
// has, or the delete of one. The record says afterwards what the file here is: one that is as the data layer left it gives way, and one that was
// changed since becomes a conflict copy, as any other. true: the change waits, or there is none.
func (e *engine) stillHeld(ctx context.Context, it applyItem) bool {
	p, r := it.path, e.recs[it.path]
	if !e.handing || r != nil && r.Version >= it.seq && !it.refetch {
		return false
	}
	if it.entry != nil && it.entry.DeviceID == e.deviceID() && e.words[p].big && (r == nil || !r.observed() && !r.Never) {
		// This device sent that version and was stopped before the answer: the file here is a change of it, and has no room.
		n := &record{}
		n.setRemote(it.entry)
		e.setRec(p, n)
		e.markDirty(p)
		return true
	}
	closed := !e.wasKnown && it.end > 0
	if !e.wasKnown && it.entry != nil && !closed { // the router does not say it, or has forgotten the big file
		cur, err := e.lstatPath(p)
		closed = err == nil && r.unseen(p, cur)
	}
	if closed {
		// The data layer can have the file, and its records are not open: what they know is not guessed. After as many tries as for a file in
		// use the change no longer holds back what came after it.
		if it = e.tryLater(it); it.tries >= applyTriesMax {
			it.block = false
			e.warnName(p, ruleBigFilesClosed)
		}
		if it.closed = true; it.entry == nil {
			e.frees[p] = max(e.frees[p], it.end) // after a restart the index says nothing of it (fetchPaths)
		}
		e.deferItem(it)
		return true
	}
	owed, owes := e.frees[p]
	if _, has := e.s.deps.Data.Has(e.ns, p); !has && !r.big() && !e.bigs[p] && (r != nil || !owes) {
		// A program that was stopped behind the release (below) looks at this version once more. The record has it, and what is at p is the
		// version or a change of it.
		return owes && it.entry != nil && r.observed() && r.Version == it.entry.Version
	}
	if it.entry == nil && (!r.observed() || r.Data) && e.isLine(p) {
		e.delRec(p) // the old entry under a line of a pack: the file here is the line, which is newer
		return true
	}
	if it.entry != nil && it.end == 0 && r.big() && r.Version >= it.entry.Version && !r.Never {
		return true // the router's storage went back to an older state, or it is the entry that the big file came from
	}
	set, had := e.hasBig(p)
	if had && it.end == 0 && it.entry != nil {
		// The router does not say it: an older one, or it has forgotten the big file. The index knows whether there is one now.
		en, err := e.indexEntry(ctx, p)
		switch {
		case err != nil:
			e.deferItem(it)
			return true
		case en != nil && en.Data:
			e.noteMarked(en)
			return true
		case en == nil || en.Version != it.entry.Version:
			return true // what came after it follows in the feed
		}
		it.end = cmp.Or(versionOf(en.WasData), set.Version)
	}
	ended := max(it.end, owed)
	if had && set.Version > ended {
		// A program wrote the file here after that end, and the router took it: a big file again. Where the news is a folder or a link, the
		// feed has its delete next.
		if it.entry != nil {
			e.noteMarked(it.entry)
		} else {
			e.delRec(p)
			e.setBig(p, true)
		}
		return true
	}
	n := &record{Kind: contract.EntryFile}
	if r != nil {
		*n = *r
	}
	n.Data, n.Line, n.Edited, n.Never, n.Was = false, false, false, false, nil
	same := had && it.entry != nil && isVersion(set, it.entry)
	if same {
		first := *n // what is at p after a stop is this version, or a change of it
		first.setRemote(it.entry)
		first.Local = localStat{Kind: kindFile, Size: it.entry.Size, MtimeNs: it.entry.MtimeMs * 1e6}
		e.setRec(p, &first)
	}
	if had {
		e.frees[p] = ended // saved first, for a program that is stopped before the round is through: it asks the data layer again
		e.persist()
	}
	was, err := e.s.deps.Data.Release(ctx, e.ns, p, ended)
	if err != nil {
		if !contract.IsCode(err, contract.CodeLocked) && !contract.IsCode(err, contract.CodeConflict) { // a newer one came in this moment
			e.log.Warn("the data layer does not let go of a file", "path", p, "err", err)
		}
		if had {
			if e.frees[p] = owed; !owes {
				delete(e.frees, p)
			}
			if r != nil {
				e.setRec(p, r)
			} else {
				e.delRec(p)
			}
			e.persist()
		}
		e.deferItem(it)
		return true
	}
	delete(e.frees, p)
	e.noBack(p)
	e.setBig(p, false)
	e.setWord(p, nil) // the router had no room for it once, but has it now
	cur, err := e.lstatPath(p)
	if err != nil {
		return false // the change meets the same error
	}
	if was.Ino != 0 && same {
		// Only its side changed. What a program did to the file here since is a change of this very version.
		n.setRemote(it.entry)
		if n.Local = cur; !cur.sameData(was) {
			n.Local = localStat{Kind: kindFile, Size: was.Size, MtimeNs: was.MtimeNs, Ino: was.Ino}
			e.markDirty(p)
		}
		e.setRec(p, n)
		return true
	}
	switch {
	case cur.sameData(was): // a scan before the change is through takes it for no new file
		n.Kind, n.Local, n.ContentID, n.Exec = contract.EntryFile, cur, "", cur.exec()
	case r == nil:
		return false
	case !e.stillEntry(r, cur):
		n.Local, n.LocalName = localStat{}, ""
		e.markDirty(p)
	default:
		n.Local = cur
	}
	e.setRec(p, n)
	return false
}

// versionOf is the version that a wasData or a fromData names, 0 for none.
func versionOf(named *int64) int64 {
	if named == nil {
		return 0
	}
	return *named
}

// isVersion reports whether the entry of a file is the version of a big file.
func isVersion(set contract.DataSet, en *contract.Entry) bool {
	if en.Kind != contract.EntryFile || en.Size != set.Size {
		return false
	}
	m, err := contract.WriteDataManifest(io.Discard, func(yield func(contract.DataFile, error) bool) {
		yield(contract.DataFile{Path: ".", Size: en.Size, Exec: en.Exec, MtimeMs: en.MtimeMs, Pieces: en.Chunks}, nil)
	})
	return err == nil && m.ID == set.ManifestID
}

// What the data layer asks, from any goroutine.

var (
	_ contract.SyncerData      = (*Syncer)(nil)
	_ contract.SyncerIn        = (*Syncer)(nil)
	_ contract.SyncerRefused   = (*Syncer)(nil)
	_ contract.SyncerConflicts = (*Syncer)(nil)
	_ contract.SyncerNew       = (*Syncer)(nil)
)

// recordOf is a copy of the record of p.
func (s *Syncer) recordOf(ns, p string) (r record, big, ok bool) {
	e := s.engine(ns)
	if e == nil {
		return r, false, false
	}
	e.recMu.RLock()
	defer e.recMu.RUnlock()
	if at := e.recs[p]; at != nil {
		// Only what no round changes in place (older, findMoved).
		r = record{Kind: at.Kind, Version: at.Version, Data: at.Data, Edited: at.Edited, Never: at.Never, Was: at.Was,
			Local: localStat{Kind: at.Local.Kind, Size: at.Local.Size, MtimeNs: at.Local.MtimeNs, Ino: at.Local.Ino}}
		ok = true
	}
	return r, r.Data || e.bigs[p], ok
}

// Entry is contract.SyncerData.
func (s *Syncer) Entry(ns, p string, now contract.DataStat) *contract.DataEntryRef {
	r, _, ok := s.recordOf(ns, p)
	if !ok || !r.remote() || r.Never || r.Kind != contract.EntryFile && r.observed() {
		return nil
	}
	return &contract.DataEntryRef{Version: r.Version, Same: !r.Edited && (r.Local.sameData(now) || r.Was != nil && r.Was.sameData(now))}
}

// Known is contract.SyncerData.
func (s *Syncer) Known(ns, p string) bool {
	_, big, _ := s.recordOf(ns, p)
	return big
}

// New is contract.SyncerNew.
func (s *Syncer) New(ns, p string) bool {
	_, _, ok := s.recordOf(ns, p)
	return !ok
}

// TakeBack is contract.SyncerData.
func (s *Syncer) TakeBack(ns string, paths []string) {
	e := s.engine(ns)
	if e == nil || len(paths) == 0 {
		return
	}
	e.post(func(context.Context) {
		for _, p := range paths {
			_, back := e.backs[p]
			if _, freed := e.frees[p]; !back && !freed {
				e.asked[p] = true
			}
		}
	})
}

// Told takes the records of files that the router named in a conflict or in data.changed and that are the file sync's business:
// one with an entry is an ordinary file again, and a deleted one can have an entry here that no big file of this device tells of.
// Never blocks.
func (s *Syncer) Told(ns string, sets []contract.DataSet) {
	e := s.engine(ns)
	if e == nil || len(sets) == 0 {
		return
	}
	e.post(func(context.Context) {
		for _, set := range sets {
			if set.Kind == contract.DataFileSet && set.DeletedAt != nil && set.Version >= e.news[set.Path].Version {
				e.news[set.Path] = set
			}
		}
	})
}

// DataReady reports whether a look at the big files of a space tells anything: not before its first copy is here and a scan went
// through it. Until then the git index of a project can be missing, and what it tracks would count as data.
func (s *Syncer) DataReady(ns string) bool {
	e := s.engine(ns)
	if e == nil {
		return false
	}
	e.recMu.RLock()
	defer e.recMu.RUnlock()
	return e.ready
}

// OwnRule is the text that counts in place of the rule file on the disk (DataTreeOptions.OwnRule), as the last round left it: on a
// laptop its own copy, with the lines that count beside it (ownRule.More), and on a server that of a file that went with its folder. ok
// is false when there is none, and while the space does not run.
func (s *Syncer) OwnRule(ns, p string) (data []byte, ok bool) {
	e := s.engine(ns)
	if e == nil {
		return nil, false
	}
	e.recMu.RLock()
	defer e.recMu.RUnlock()
	if e.ownFold != contract.FoldNone {
		p = ignoreKey(p, e.ownFold)
	}
	r, ok := e.own[p]
	return r.bytes(), ok
}

// shareOwnRules has OwnRule answer with the rules as they are now. It runs before what another writer made reaches the disk.
func (e *engine) shareOwnRules() {
	if e.s.deps.Data == nil || len(e.meta.OwnRules)+len(e.meta.LeftRules)+len(e.own) == 0 {
		return
	}
	fold, own := e.diskFold(), map[string]ownRule{}
	for q := range e.meta.OwnRules {
		r, _ := e.ownCopy(q)
		if r.More != "" {
			// The file sync leaves out what these lines exclude (ruleData), so it is data here too, or nobody would take it. The own
			// lines stand last: a line with ! of the others takes nothing out of them.
			r = ownRule{Data: r.More + "\n" + strings.TrimPrefix(string(r.bytes()), "\ufeff")}
		}
		if fold != contract.FoldNone {
			q = ignoreKey(q, fold)
		}
		own[q] = r
	}
	for q := range e.meta.LeftRules {
		text, left := e.leftRule(q)
		if fold != contract.FoldNone {
			q = ignoreKey(q, fold)
		}
		if left {
			own[q] = ownRule{Data: string(text)}
		}
	}
	e.recMu.Lock()
	defer e.recMu.Unlock()
	e.own, e.ownFold = own, fold
}

// scanned tells the data layer that a scan went through all of the space.
func (e *engine) scanned() {
	if e.s.deps.Data == nil {
		return
	}
	e.shareOwnRules()
	e.recMu.Lock()
	e.ready = true
	e.recMu.Unlock()
	e.s.deps.Data.Scanned(e.ns)
}
