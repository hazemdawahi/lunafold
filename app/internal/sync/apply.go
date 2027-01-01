package sync

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	gosync "sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ioWriter is io.Writer, for the write callbacks of localFS.writeFile.
type ioWriter = io.Writer

// gitRetry is how often deferred .git changes are tried again (gitLockRetryMs).
const gitRetry = contract.GitLockRetryMs * time.Millisecond

// applyTriesMax is how many times in a row the write of one remote version may fail before the
// version is reported (unsafe_path, rule write_failed) and left to the full rescans (D-320).
const applyTriesMax = 5

// applyItem is one remote change to make local.
type applyItem struct {
	seq    int64
	path   string
	op     contract.CommitOp // put, mkdir or delete
	entry  *contract.Entry
	writer string
	// force: the losing side of a .git conflict, or an accepted review: overwrite without conflict
	// copies or review.
	force bool
	// block: from the feed; while it waits it holds AppliedSeq below its seq.
	block bool
	// refetch: re-materialize even when the record has this version.
	refetch bool
	// initial: from the initial materialization.
	initial bool
	// tries, next and need belong to a version whose write failed and that waits for another try
	// (waits, D-320): the failures so far, the time of the next try, and for a version that found
	// the disk full the free bytes it waits for (0: it waits for next only).
	tries int
	next  time.Time
	need  int64
	// since is when a file first found a folder with big files at its place (bigBelow).
	since time.Time
	// end is the version with which a big file at the path ended, with this change or before it (Entry.WasData). 0: the router says none.
	end int64
	// closed: it waits for the records of the big files to open (stillHeld).
	closed bool
	// stood: something stood at the path when this was first decided, also when it is out of the way by now (D-707).
	stood bool

	signedItem
}

// signedItem is what the door says of a change (useSigned).
type signedItem struct {
	signed *contract.ChangeSigned // of a delete; an entry has its own
	now    bool                   // it is what the hub has there now: from the index
	absent bool                   // the hub has neither an entry nor a signed delete there. It lands nowhere
	// trusted: the person said yes to it (--recover). It has no signature that counts, and K does not move for it.
	trusted bool
	k       known // what this device knows of the path when it is here
	// keep: what is here goes into kept/files first. both: it becomes a conflict copy first, also when it did not change here; was is the
	// version that it is then. know: it is here already, and only the record and K move.
	// ofServer: a server wrote it. hidden: its writer may not have known what is here (step.Hidden).
	keep, both, know, ofServer, hidden bool
	was                                known
	// from is checked.From, for as long as it waits. first is the seq of the first step of that way in the feed: a restart reads it from there.
	from, first int64
	// leaves: an object of git that is not needed stays on this disk all the same.
	leaves bool
	then   []applyItem // later changes of the path that did not see this one: each comes after the one before it
}

func (it applyItem) isDir() bool { return it.entry != nil && it.entry.Kind == contract.EntryDir }

func (e *engine) pullDue() bool {
	if e.signs() && e.s.id.known() { // before the welcome the look at the folder comes first, and says what waits
		e.loadSent() // what was sent last and never answered is looked for in the feed first
	}
	e.mu.Lock()
	lower := e.lower
	e.mu.Unlock()
	return e.pullForced || e.headSeq() > e.feedPos || e.lossDue() || e.meta.Anew || lower || e.meta.Last.Seq > 0 && e.newWelcome()
}

// pull reads the change feed from the last position and applies it page by page; feed_expired
// re-lists the index (state.md §6). A forced pull that fails stays forced for the next round.
func (e *engine) pull(ctx context.Context) (err error) {
	if !e.s.id.known() {
		return errNoWelcome
	}
	if e.pullForced {
		e.pullForced = false
		defer func() {
			if err != nil {
				e.pullForced = true
			}
		}()
	}
	e.mu.Lock()
	behind, lower := e.head > e.known, e.lower
	e.lower = false
	e.mu.Unlock()
	if lower {
		defer func() {
			if err != nil {
				e.pullForced = true
			}
		}()
	}
	if behind {
		e.publish()
	}
	if err := e.listsNow(ctx); err != nil {
		return err
	}
	since := e.feedPos
	if e.meta.Last.Seq > 0 && e.newWelcome() {
		since = min(since, e.meta.Last.Seq-1)
	}
	// Its own last commit comes by here once more. The hub can have gone back since, before the new connection is known.
	check := e.signs() && since < e.meta.Last.Seq
	if e.signs() {
		at := e.s.id.welcomeAt()
		defer func() {
			if err == nil {
				e.checkedAt.Store(at)
			}
		}()
	}
	if e.meta.Anew {
		return e.relist(ctx, false)
	}
	for ; ; since = e.feedPos {
		page, err := e.hubChanges(ctx, since, contract.ChangesOptions{Limit: contract.PageMax, Within: e.within()})
		if contract.IsCode(err, contract.CodeFeedExpired) {
			e.log.Info("change feed expired; listing the index again", "since", since)
			e.compareSoon()
			return e.relist(ctx, false)
		}
		if err != nil {
			return err
		}
		if e.signs() && page.Head < max(e.feedPos, e.meta.LastCommit) {
			return e.relist(ctx, false)
		}
		if check {
			same, reached := e.meta.Last.in(page)
			if reached && !same { // its number is higher again, and what was written in between has numbers that this device has passed
				e.hubWentBack(0)
				return e.relist(ctx, false)
			}
			check = !reached
			page.Changes = slices.DeleteFunc(page.Changes, func(r contract.ChangeRecord) bool { return r.Seq <= e.feedPos })
		}
		e.noteHead(page.Head)
		cut := slices.IndexFunc(page.Changes, e.takesAway)
		if cut >= 0 { // what comes after it is asked for again, with the list as it is then
			page.Changes = page.Changes[:cut+1]
			page.HasMore, page.NextSince = true, page.Changes[cut].Seq
		}
		var items []applyItem
		last := e.feedPos
		for _, rec := range page.Changes {
			if !e.signs() { // the door knows this device's own changes
				e.answered(rec)
				e.deletesAnswered(rec)
			}
			for _, it := range rec.Items {
				end := it.WasData
				if it.Entry != nil {
					end = it.Entry.WasData
				}
				items = append(items, applyItem{seq: rec.Seq, path: it.Path, op: e.saidOp(it), entry: it.Entry, writer: rec.DeviceID, block: true, end: versionOf(end),
					signedItem: signedItem{signed: it.Signed}})
			}
			last = max(last, rec.Seq)
		}
		last = max(last, page.NextSince) // a page can be empty, and more to come: what is not for this server was left out
		if n := len(page.Changes); n > 0 && e.signs() && page.Changes[n-1].Seq >= e.meta.Last.Seq {
			e.meta.Last, e.metaDirty = recordOf(page.Changes[n-1]), true // before it is used: a part of it can be here when this ends in the middle
		}
		if page.HasMore && last <= since {
			return contract.NewError(contract.CodeUnavailable, "sync: the hub says that there is more, and gives nothing")
		}
		if err := e.applyItems(ctx, items); err != nil {
			return err
		}
		e.feedPos = last
		if !page.HasMore && len(page.Changes) == 0 {
			e.feedPos = max(e.feedPos, page.Head)
		}
		e.advanceApplied()
		if !page.HasMore {
			e.keptAfterPull()
		}
		if !page.HasMore || cut >= 0 {
			e.trimUsed(cut >= 0)
		}
		e.persist()
		if e.state() != contract.SyncIdle { // a look at the feed that finds nothing new is no news
			e.publish()
		}
		if !page.HasMore {
			return nil
		}
	}
}

// deletesAnswered takes in a lost commit (unsure) that only deleted, when the feed shows it: answered knows one by what it put.
// What is at those paths by now came later, like a folder that is back from the Trash. The device's own delete, read back from
// the feed, never removes it (state.md §4.1).
func (e *engine) deletesAnswered(rec contract.ChangeRecord) {
	if rec.DeviceID != e.deviceID() || rec.Seq <= e.meta.LastCommit || len(e.unsure.batch) == 0 {
		return
	}
	var gone []string
	for _, c := range e.unsure.batch {
		if c.op != contract.OpDelete {
			return
		}
		gone = append(gone, c.path)
	}
	if slices.ContainsFunc(rec.Items, func(it contract.ChangeItem) bool { return it.Entry != nil || !underAny(it.Path, gone) }) {
		return // another commit
	}
	for _, it := range rec.Items {
		e.delRec(it.Path)
		e.markDirty(it.Path)
	}
	e.meta.LastCommit, e.metaDirty = rec.Seq, true
	e.unsure = sentCommit{}
}

// advanceApplied moves AppliedSeq to the feed position, held below any waiting feed item. What waits and did not come by the feed, such
// as a file of the first copy, is missing in its own project alone (appliedIn).
func (e *engine) advanceApplied() {
	target := e.feedPos
	held := make(map[string]int64, len(e.deferred)+len(e.refetch))
	for p := range e.refetch {
		held[p] = 0 // the index says which version it is
	}
	for p := range e.stand.still {
		held[p] = 0
	}
	for p, it := range e.deferred {
		if held[p] = cmp.Or(it.first, it.seq); it.block {
			target = min(target, held[p]-1)
		} else if r := e.recs[p]; r == nil {
			held[p] = 0
		} else { // the index, or who was asked for it by its name, shows the newest version alone: nobody knows when the one after this came
			held[p] = min(held[p], r.Version+1)
		}
	}
	if len(e.deferred) == 0 {
		clear(e.gitLooks)
	}
	e.mu.Lock()
	e.feedSaid, e.heldAt = e.feedPos, held
	e.shareStill()
	e.mu.Unlock()
	e.setApplied(target)
}

// appliedIn is appliedSeq as if only the files at, below and above folder counted, and the first of them that waits.
func (e *engine) appliedIn(folder string) (seq int64, holds string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	seq = max(e.applied, e.feedSaid)
	for p, at := range e.heldAt {
		if !isUnder(p, folder) && !isUnder(folder, p) {
			continue
		}
		if seq = min(seq, max(0, at-1)); holds == "" || p < holds {
			holds = p
		}
	}
	return seq, holds
}

// materialize is the initial materialization (or the one after the tree identity changed): the
// index is applied without inferring deletes, local files that differ become conflict copies.
func (e *engine) materialize(ctx context.Context) error {
	if !e.s.id.known() {
		return errNoWelcome
	}
	if err := e.standForLost(ctx); err != nil {
		return err
	}
	if e.spaceWaits() {
		// Files of this first copy found the disk full and none is due for a try: the index is not
		// listed again for them (D-320).
		return e.noSpaceError()
	}
	if err := e.relist(ctx, true); err != nil {
		return err
	}
	id, err := e.fs.identity()
	if err != nil {
		return err
	}
	e.meta.Tree, e.meta.Materialized = &id, true
	e.meta.First, e.meta.Fresh = map[string]bool{}, true
	e.metaDirty, e.fullDue = true, true
	e.persist()
	e.compareSoon()
	return nil
}

// relist applies the full index: initially, or after feed_expired (then paths the index no longer
// has are deleted locally the same way the feed would).
//
// With a Book what is missing there is no delete: only a signed one is (state.md §18.6).
func (e *engine) relist(ctx context.Context, initial bool) error {
	if initial {
		if err := e.listsNow(ctx); err != nil {
			return err
		}
	} else {
		e.meta.Anew, e.metaDirty = true, true // until this came to its end: it takes what waits from the feed, and the feed brings that no more
	}
	entries, gone, asOf, err := e.listAll(ctx)
	if err != nil {
		return err
	}
	if e.signs() && asOf < max(e.feedPos, e.meta.LastCommit) {
		e.hubWentBack(asOf)
	}
	asked := e.anews // what asks for a whole look from here on gets another one, such as a new list of machines: this one has read the index already
	at := lastRecord{}
	if e.signs() {
		if at, err = e.recordAt(ctx, asOf); err != nil {
			return err
		}
	}
	if initial && !e.laptop() && e.mine() == nil { // a project was counted before it came (Use)
		if err := e.checkSpace(entries); err != nil {
			return err
		}
	}
	seen := make(map[string]bool, len(entries))
	below := make(map[string]contract.SignedGone, len(gone)) // the delete that an entry stands on: that one may not count
	for _, g := range gone {
		below[g.Path] = g
	}
	var items []applyItem
	for i := range entries {
		en := &entries[i]
		if en.Path == "" {
			continue
		}
		seen[en.Path] = true
		if r := e.recs[en.Path]; !initial && r != nil && r.Version == en.Version && (r.Data || !en.Data || !e.handing) && e.isKnown(en) {
			continue
		}
		op := contract.OpPut
		if en.Kind == contract.EntryDir {
			op = contract.OpMkdir
		}
		if g, is := below[en.Path]; is {
			items = append(items, goneItems([]contract.SignedGone{g}, en.Version)...)
		}
		items = append(items, applyItem{seq: en.Version, path: en.Path, op: op, entry: en, writer: en.DeviceID, initial: initial, end: versionOf(en.WasData),
			signedItem: signedItem{now: true}})
	}
	gone = slices.DeleteFunc(gone, func(g contract.SignedGone) bool { return seen[g.Path] })
	for i := range gone {
		seen[gone[i].Path] = true
	}
	items = append(items, goneItems(gone, asOf)...)
	if e.signs() {
		items = append(items, e.absentItems(seen, asOf)...)
	}
	// In a first copy that was cut too: what it wrote is recorded, what it could not write yet waits, and the hub may have
	// neither any more.
	for p, r := range e.recs {
		if r.remote() && !seen[p] && !e.signs() {
			// The index does not say who deleted it: an unknown device counts as a machine.
			items = append(items, applyItem{seq: asOf, path: p, op: contract.OpDelete, writer: contract.IDPrefixDevice})
		}
	}
	for p, it := range e.deferred {
		if it.op != contract.OpDelete && !seen[p] && !e.signs() {
			delete(e.deferred, p)
			delete(e.noSpace, p)
		}
	}
	e.meta.Twins, e.metaDirty = nil, true // the index tells it anew
	e.noteTwins(items)
	items = slices.DeleteFunc(slices.Clone(items), e.skip)
	if !e.signs() { // else the door looks at each of them first (applyItems)
		items = e.leaveStill(items)
	}
	items = e.takeMarked(items)
	if initial {
		e.setLastError(nil) // the router just answered, so an error from before is over
		e.coming = comingOf(items)
		defer func() { e.coming = nil }()
		if e.laptop() {
			e.countBack()
		}
	}
	if err := e.applyItems(ctx, items); err != nil {
		return err
	}
	again := e.anews != asked
	if !again && !e.standsFor {
		if err := e.lostIsRead(); err != nil {
			return err
		}
	}
	for _, p := range e.meta.Coming {
		e.brought[p] = true
	}
	e.feedPos, e.meta.Anew, e.metaDirty = max(e.feedPos, asOf), again, true
	if e.signs() {
		e.meta.Last, e.metaDirty = at, true
	}
	e.noteHead(asOf)
	e.advanceApplied()
	return nil
}

// listIndex reads every index page; asOf is the first page's (later pages are at least as new,
// and the feed replay from asOf skips what is already applied).
func (e *engine) listIndex(ctx context.Context) ([]contract.Entry, int64, error) {
	out, _, asOf, err := e.listAll(ctx)
	return out, asOf, err
}

// listAll is listIndex with the signed deletes of the paths that have no entry.
func (e *engine) listAll(ctx context.Context) (out []contract.Entry, gone []contract.SignedGone, _ int64, _ error) {
	asOf := int64(-1)
	cursor := ""
	for {
		page, err := e.hubIndex(ctx, contract.IndexOptions{Cursor: cursor, Limit: contract.PageMax, Within: e.within()})
		if err != nil {
			return nil, nil, 0, err
		}
		if asOf < 0 {
			asOf = page.AsOfSeq
		}
		out = append(out, page.Entries...)
		gone = append(gone, page.Gone...)
		if cursor, err = nextPage(cursor, page.NextCursor); err != nil {
			return nil, nil, 0, err
		} else if cursor == "" {
			return out, gone, max(asOf, 0), nil
		}
	}
}

// nextPage is the cursor after the page at cursor, "" when that was the last one. Each is the last path of its page, in the order of the
// bytes (files-api.md §7.1). A hub that names the same page again, or one before it, has not shown everything, so what was read counts for nothing.
func nextPage(cursor string, next *string) (string, error) {
	if next == nil || *next == "" {
		return "", nil
	} else if *next <= cursor {
		return "", contract.NewError(contract.CodeUnavailable, "sync: the hub says that there is more, and gives a page again")
	}
	return *next, nil
}

// indexEntry reads one path's current entry (nil when absent). With a Book nothing of it is checked: see hubNow.
func (e *engine) indexEntry(ctx context.Context, p string) (*contract.Entry, error) {
	en, _, err := e.indexNow(ctx, p)
	return en, err
}

// diskFree reads the free space of a root's filesystem (a variable so tests can shrink the disk).
var diskFree = (*localFS).freeBytes

// checkSpace keeps a machine from materializing a space of which more is missing here than machineSpaceMaxPercent of the
// free space (machine.md §1.3, CR-15): the space is paused with space_too_large, until there is room (lookForRoom).
func (e *engine) checkSpace(entries []contract.Entry) error {
	total := e.lacking(entries) // what came of a first copy that was cut has its room already
	free, room := e.wholeFits(total)
	if room {
		return nil
	}
	e.noRoomFor, e.noRoomAt = total, e.clock().Now()
	e.setPaused(string(contract.PausedSpaceTooLarge), time.Time{})
	return contract.NewError(contract.CodeInsufficientStorage, "sync: the space is too large for this machine").
		WithDetails(map[string]any{"namespace": e.ns, "pausedReason": string(contract.PausedSpaceTooLarge),
			"spaceBytes": total, "freeBytes": free, "limitName": "machineSpaceMaxPercent", "spaceId": e.ns})
}

// wholeFits reports whether a folder of total bytes may come onto this machine, with what is free on its disk.
func (e *engine) wholeFits(total int64) (free int64, room bool) {
	free, err := diskFree(e.fs)
	return free, err != nil || total == 0 || total*100 <= free*contract.MachineSpaceMaxPercent
}

// lookForRoom ends the pause of checkSpace once the disk has room. The hub is not asked before that, but once in a while: the folder can have
// become smaller.
func (e *engine) lookForRoom() {
	e.mu.Lock()
	waits := e.paused == string(contract.PausedSpaceTooLarge)
	e.mu.Unlock()
	if !waits || e.fs == nil {
		return
	}
	if _, room := e.wholeFits(e.noRoomFor); room || e.clock().Now().Sub(e.noRoomAt) >= e.s.opts.FullRescanInterval {
		e.setPaused("", time.Time{})
	}
}

// entriesOf asks the index for the entries of paths: nil for a path without one.
func (e *engine) entriesOf(ctx context.Context, paths []string) (map[string]*contract.Entry, error) {
	entries, _, err := e.namesOf(ctx, paths)
	return entries, err
}

// namesOf is entriesOf with the signed deletes of the paths.
func (e *engine) namesOf(ctx context.Context, paths []string) (map[string]*contract.Entry, map[string]*contract.SignedGone, error) {
	entries, gone := map[string]*contract.Entry{}, map[string]*contract.SignedGone{}
	if len(paths) > 32 {
		all, deleted, _, err := e.listAll(ctx)
		if err != nil {
			return nil, nil, err
		}
		for i := range all {
			entries[all[i].Path] = &all[i]
		}
		for i := range deleted {
			gone[deleted[i].Path] = &deleted[i]
		}
		return entries, gone, nil
	}
	for _, p := range paths {
		en, g, err := e.indexNow(ctx, p)
		if err != nil {
			return nil, nil, err
		}
		entries[p], gone[p] = en, g
	}
	return entries, gone, nil
}

// fetchPaths materializes the current remote version of paths queued in refetch (conflict copies
// made, deletes the router did not take, rejected guards, lease-lost edits).
func (e *engine) fetchPaths(ctx context.Context) error {
	maps.DeleteFunc(e.refetch, func(p string, _ bool) bool { return e.private(p) })
	for p, force := range e.refetch {
		if e.isStill(p) { // the router is asked once the command ended
			e.waitStill(p, stillName{force: force})
		}
	}
	if err := e.listsNow(ctx); err != nil {
		return err
	}
	paths := slices.Sorted(maps.Keys(e.refetch))
	entries, gone, err := e.namesOf(ctx, paths)
	if err != nil {
		return err
	}
	var items []applyItem
	for _, p := range paths {
		en, writer := entries[p], e.stand.wrote[p]
		delete(e.stand.wrote, p)
		if en == nil && e.signs() {
			if neverHere(e.unsafeRule(p)) {
				e.clearWarn(contract.WarnUnsafePath, p)
			}
			it := applyItem{path: p, op: contract.OpDelete, refetch: true, force: e.refetch[p], signedItem: signedItem{now: true, absent: gone[p] == nil}}
			if gone[p] != nil {
				it.signed = &gone[p].Signed
			}
			items = append(items, it)
			continue
		}
		if en == nil {
			r := e.recs[p]
			if end, owed := e.frees[p]; owed && r == nil { // the records of the big files were closed
				items = append(items, applyItem{path: p, op: contract.OpDelete, refetch: true, end: end})
				continue
			}
			if r.observed() { // git's lock was in the way of the delete
				items = append(items, applyItem{seq: r.Version, path: p, op: contract.OpDelete, writer: writer, refetch: true, end: e.frees[p]})
				continue
			}
			if r != nil {
				e.delRec(p)
			}
			e.clearWarn(contract.WarnUnsafePath, p)
			continue
		}
		op := contract.OpPut
		if en.Kind == contract.EntryDir {
			op = contract.OpMkdir
		}
		force := e.refetch[p]
		if force && e.reviewable(ctx, p, en.DeviceID, en) {
			// Lost to the git authority, but a machine's protected .git file (config, info/**)
			// still waits for review; the git-authority rule covers only the others (§10.4).
			force = false
		}
		items = append(items, applyItem{seq: en.Version, path: p, op: op, entry: en, writer: en.DeviceID, force: force, refetch: true, end: versionOf(en.WasData),
			signedItem: signedItem{now: true}})
	}
	e.persist() // the list first: while changes are being applied it stays as it was saved (D-702)
	clear(e.refetch)
	e.askBelow(items)
	err = e.applyItems(ctx, items)
	if err != nil {
		e.keepWaiting(items)
	}
	e.advanceApplied()
	return err
}

// reviewable reports whether a change by writer to p waits for review here: a laptop holds a
// machine's change to a protected path (state.md §10.4), and the change of a web session, an app
// password or the router to a path that is protected only under this disk's fold: the router
// compares fold(path), so it asked them for no step-up there (D-114). en is what comes, nil for a
// delete. A symlink inside a .git is always protected: git would write through it, into a file
// anywhere on this computer.
func (e *engine) reviewable(ctx context.Context, p, writer string, en *contract.Entry) bool {
	link := en != nil && en.Kind == contract.EntrySymlink && (inGit(p) || inGit(contract.DiskKey(p, e.ruleFold())))
	if !e.laptop() || !link && !e.protects(p, en == nil) {
		return false
	}
	if e.signs() {
		return !e.ofComputer(writer)
	}
	if e.s.devices.machine(ctx, writer, e.deviceID()) {
		return true
	}
	return !strings.HasPrefix(writer, contract.IDPrefixDevice) && !contract.IsProtectedIn(p, e.s.id.caseInsensitive(e.ns))
}

// retryDeferred tries waiting items again every gitLockRetryMs. A version whose write failed is
// tried when its own wait is over (waits); until then it stays as it is and nothing is asked of
// the router for it.
func (e *engine) retryDeferred(ctx context.Context) error {
	now := e.clock().Now()
	if e.deferAt.IsZero() || now.Before(e.deferAt) {
		return nil
	}
	e.deferAt = time.Time{}
	for p := range e.urgentLater {
		e.urgent[p] = true
	}
	clear(e.urgentLater)
	if len(e.deferred) == 0 {
		return nil
	}
	items := make([]applyItem, 0, len(e.deferred))
	for p, it := range e.deferred {
		if e.waits(it) {
			continue
		}
		items = append(items, it)
		delete(e.deferred, p)
	}
	if len(e.deferred) > 0 {
		e.deferAt = now.Add(gitRetry) // the ones that wait are looked at again then
	}
	sort.Slice(items, func(i, j int) bool { return items[i].seq < items[j].seq })
	err := e.applyItems(ctx, items)
	if err != nil {
		err = e.waitForRoom(items, err)
		e.keepWaiting(items)
	}
	e.advanceApplied()
	return err
}

func (e *engine) deferItem(it applyItem) {
	e.deferred[it.path] = it
	if e.deferAt.IsZero() {
		e.deferAt = e.clock().Now().Add(gitRetry)
	}
}

// keepWaiting puts back the items an apply took from the waiting ones and did not get to because it
// ended early (the router away, the caller gone, an earlier .git phase failed). Without it they
// would be forgotten and the applied position would pass changes that were never written. An item
// that was applied is put back too when its record does not show it; its next try finds nothing to do.
// Of one that is here the later change of its path waits that did not come yet (signedItem.then).
func (e *engine) keepWaiting(items []applyItem) {
	for _, it := range items {
		if _, waiting := e.deferred[it.path]; waiting || it.path == "" {
			continue
		}
		if _, still := e.stand.still[it.path]; still {
			continue
		}
		here := it.op != contract.OpDelete && e.hasIt(it) && (!it.refetch || e.got[it.path])
		switch {
		case here && len(it.then) > 0: // K is still that of it, so what comes after it did not land, also when got names the path
			then := it.then[1:]
			it = it.then[0]
			it.then = then
		case here, e.got[it.path], it.absent:
			continue
		}
		e.deferItem(it)
	}
}

// waits reports whether a remote version whose write failed is not due for another try yet
// (D-320). One that found the disk full, with less room than it needs, waits until the disk has
// that room: the free space is read, the router is not asked. Every such version is tried at its
// next time whatever the free space says: one full rescan interval after a full disk the free
// space explains, else after a wait that doubles from gitLockRetryMs.
func (e *engine) waits(it applyItem) bool {
	if it.tries == 0 {
		return false
	}
	if it.need > 0 {
		if free, err := diskFree(e.fs); err == nil && free >= it.need {
			return false
		}
	}
	return e.clock().Now().Before(it.next)
}

// tryLater is it after one more failed write, waiting gitLockRetryMs doubled with every failure,
// at most the full rescan interval.
func (e *engine) tryLater(it applyItem) applyItem {
	it.tries++
	it.next, it.need = e.clock().Now().Add(e.retryWait(it.tries)), 0
	return it
}

// retryWait is the wait after the given number of failed tries: gitLockRetryMs doubled with every one
// after the first, at most the full rescan interval.
func (e *engine) retryWait(tries int) time.Duration {
	wait := e.s.opts.FullRescanInterval
	if shift := tries - 1; shift < 16 {
		wait = min(wait, gitRetry<<shift)
	}
	return wait
}

// spaceHold is it after a write that found the disk full. When the disk has less room than the
// file needs it waits for that room, and is tried regardless one full rescan interval later (the
// free space may not tell the whole truth). A full disk the free space does not show, such as a
// user quota, waits like any failed write (tryLater).
func (e *engine) spaceHold(it applyItem) applyItem {
	if free, err := diskFree(e.fs); err == nil && it.entry != nil && free < it.entry.Size {
		it.tries++
		it.next, it.need = e.clock().Now().Add(e.s.opts.FullRescanInterval), it.entry.Size
		return it
	}
	return e.tryLater(it)
}

// spaceWaits reports whether versions wait for room on the disk and none of them is due for a try.
func (e *engine) spaceWaits() bool {
	waiting := false
	for p := range e.noSpace {
		it, ok := e.deferred[p]
		if !ok {
			continue
		}
		if !e.waits(it) {
			return false
		}
		waiting = true
	}
	return waiting
}

// tryWaitingNow makes every version that waits after a failed write due, and the next retry with
// it: the owner asked for a rescan.
func (e *engine) tryWaitingNow() {
	e.s.hold.Clear() // the first copies too
	for p, it := range e.deferred {
		if it.tries > 0 {
			it.next, it.need = time.Time{}, 0
			e.deferred[p] = it
			e.deferAt = e.clock().Now()
		}
	}
}

// comes reports whether it brings something that this device does not have yet.
func (e *engine) comes(it applyItem) bool {
	r := e.recs[it.path]
	if it.op == contract.OpDelete {
		return r != nil
	}
	return it.entry == nil || !r.observed() || !r.remote() || r.Version != it.entry.Version
}

// applyItems applies remote changes: the last change per path, in .git phase order.
func (e *engine) applyItems(ctx context.Context, items []applyItem) (err error) {
	e.got = map[string]bool{}
	e.noteTwins(items) // before the door, which uses nothing of a folder that stays here
	for _, it := range items {
		if it.op == contract.OpDelete {
			e.freePlace(it.path) // also when nothing of it is here: a disk that folds names has the other one at its place
		}
	}
	items, err = e.useSigned(ctx, items)
	if err != nil {
		return err
	}
	items, later := e.comeAfter(items)
	if len(later) > 0 {
		defer func() {
			if err != nil {
				e.keepWaiting(later)
			} else {
				err = e.applyItems(ctx, later)
			}
		}()
	}
	all := items
	defer e.nameAllNewer(items)
	defer e.lookAtStashes(items)
	items = slices.DeleteFunc(slices.Clone(items), e.skip)
	came := items
	items = e.leaveStill(items)
	if err := e.countStill(slices.DeleteFunc(slices.Clone(came), func(it applyItem) bool { _, waits := e.stand.still[it.path]; return !waits })); err != nil {
		return err
	}
	items, err = e.dropStopping(ctx, e.takeMarked(items))
	if err != nil || len(items) == 0 {
		return err
	}
	if e.mine() != nil && e.suddenlyEmpty(nil) { // with one file in it again, the others would look deleted
		if err := e.fillAgain(); err != nil {
			return err
		}
	}
	e.leaveRules(items)
	e.comesBack(items)
	e.inHand = items
	defer func() { e.inHand = nil }()
	e.noFolders = e.onlyBig(items)
	last := map[string]int{}
	for i, it := range items {
		last[it.path] = i
	}
	// full: a change that is not from the feed (the first copy, a version fetched again) still waits
	// for room on the disk, so this apply fails like the one whose write found the disk full. A
	// change from the feed holds the applied position while it waits and needs no failure.
	full := false
	// again: what was to be fetched again when it came. Its record can have this version, and no file, so it waits on when this ends early
	// (D-1368). Else what waited until the next one came (D-1751).
	var again []applyItem
	defer func() {
		if err != nil {
			e.keepWaiting(again)
		}
	}()
	phases := make([][]applyItem, applyPhases)
	e.gitGoes, e.gitUnseen, e.gitKept = map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, it := range items {
		if last[it.path] != i || it.path == "" {
			e.landed(it)
			continue
		}
		if rule := pathRule(it.path); rule != "" {
			if it.op == contract.OpDelete {
				e.clearWarn(contract.WarnUnsafePath, it.path)
			} else {
				e.warn(contract.WarnUnsafePath, it.path, "the remote path is not a valid namespace path; it was not materialized",
					map[string]any{"path": it.path, "rule": rule})
			}
			continue
		}
		if at, rule := e.fs.refuses(it.path); rule != "" {
			e.refuseName(it, at, rule)
			continue
		}
		if it.op == contract.OpDelete {
			_ = e.fs.remove(e.partOf(e.localPath(it.path)), false) // what a cut download of it left serves nobody (state.md §5.5)
		}
		if goes, err := e.deletedHere(ctx, it); err != nil {
			return err
		} else if goes {
			continue
		}
		if old, ok := e.deferred[it.path]; ok {
			if old.seq > it.seq && !e.signs() {
				continue
			}
			if old.seq == it.seq && e.waits(old) {
				// The same version, read again from the feed or the index before its wait is over:
				// it is not fetched again (D-320). Read from the feed, the waiting copy holds the
				// applied position from now on, and the pull is done: failing it would read the same
				// page again after every backoff while the copy waits.
				if it.block && !old.block || len(it.then) > 0 {
					old.block = old.block || it.block
					old.then = it.then // what came after it meanwhile, such as its delete
					e.deferred[it.path] = old
				}
				full = full || (e.noSpace[it.path] && !old.block)
				continue
			}
			delete(e.deferred, it.path)
			it.since, it.stood = old.since, old.stood
			it.refetch = it.refetch || old.refetch
			if old.seq == it.seq {
				it.tries, it.next, it.need = old.tries, old.next, old.need
				it.block = it.block || old.block // the feed's copy of this version still holds the position
			}
			// A newer remote version still replaces the losing .git file (gitLoser), unless it is a
			// change that waits for review itself.
			it.force = it.force || (old.force && inGit(it.path) && !e.reviewable(ctx, it.path, it.writer, it.entry))
			if old.refetch {
				again = append(again, it)
			} else { // the feed brings it once more, and old no more: where the way to it began would be forgotten (shownFrom)
				again = append(again, old)
			}
		}
		delete(e.meta.Passed, it.path)
		ph := gitApplyPhase(it)
		phases[ph] = append(phases[ph], it)
		if _, inner, _ := gitDirOf(it.path); (namesCommit(inner) || isIndex(inner) || e.isShallow(it.path)) && e.comes(it) {
			e.gitNews[e.repoIn(it.path)]++
			if delete(e.gitNewer, it.path); it.op != contract.OpDelete {
				seq := it.seq
				if it.entry != nil {
					seq = it.entry.Version // what is only signed again keeps it, under a later number (state.md §18.8)
				}
				e.gitNewer[it.path] = newerGit{seq, e.clock().Now()}
			}
		}
		if r := e.recs[it.path]; it.op == contract.OpDelete && it.writer != e.deviceID() && inGit(it.path) && r != nil && (r.Version < it.seq || it.refetch || e.signs()) {
			e.gitGoes[it.path] = true
			if it.keep {
				e.gitUnseen[it.path] = it.hidden
			}
		}
	}
	come := make([]int, applyPhases) // how many of each phase are new here: this device's own commits are not
	left := 0
	for ph, list := range phases {
		for _, it := range list {
			if e.comes(it) {
				come[ph]++
			}
		}
		left += come[ph]
	}
	if left > 0 {
		e.showApply(left) // before the first byte comes
		defer e.showApply(0)
	}
	if err := e.rulesFirst(ctx, phases); err != nil {
		return err
	}
	for ph, list := range phases {
		if err := e.applyPhase(ctx, ph, list); err != nil {
			return err
		}
		if left -= come[ph]; come[ph] > 0 {
			e.showApply(left)
		}
	}
	for _, it := range items {
		if baseOf(it.path) == "HEAD" {
			e.askNoMore(ctx, parentOf(it.path))
		}
	}
	e.giveMoved()
	e.giveLinks()
	e.endWarnings()
	if full {
		return e.noSpaceError()
	}
	if then := e.thenItems(all); len(then) > 0 {
		return e.applyItems(ctx, then)
	}
	return nil
}

// comeAfter takes those out of items whose place on this disk another one has under another name until its last step is through: "F.txt" after
// "f.txt", which another device wrote and then renamed, while the file here was changed as well. What had the place goes before what gets it, as in
// a commit (state.md §5.3). The other way round the delete of the old name would take the file of the new one with it, and the next scan would
// send that as a delete by somebody here.
func (e *engine) comeAfter(items []applyItem) (now, later []applyItem) {
	f := e.diskFold()
	if f == contract.FoldNone {
		return items, nil
	}
	place := func(p string) string { p, _ = dbOf(p); return ignoreKey(p, f) } // a database and its -wal come together
	first := map[string]applyItem{}
	begins := func(it applyItem) int64 { return cmp.Or(it.first, it.seq) }
	for _, it := range items {
		if one, ok := first[place(it.path)]; len(it.then) > 0 && (!ok || begins(it) < begins(one)) {
			first[place(it.path)] = it
		}
	}
	if len(first) == 0 {
		return items, nil
	}
	for _, it := range items {
		waits := false
		for p := it.path; p != "" && !waits && it.op != contract.OpDelete; p = parentOf(p) {
			one, ok := first[place(p)]
			was, _ := dbOf(one.path)
			is, _ := dbOf(p)
			waits = ok && was != is
		}
		if waits {
			later = append(later, it)
		} else {
			now = append(now, it)
		}
	}
	return now, later
}

// landed takes a version of this device that another one has built on since, both read in one page.
// When the answer to that commit was lost (the lid closed), the file here still counts as changed,
// and the newer version would meet it as a conflict.
func (e *engine) landed(it applyItem) {
	if r := e.recs[it.path]; it.writer != e.deviceID() || it.entry == nil || it.isDir() || r != nil && r.Version >= it.seq {
		return
	}
	name := e.localPath(it.path)
	cur, err := e.lstatPath(it.path)
	if err != nil {
		return
	}
	if other, err := e.otherName(it.path); err != nil || other != "" {
		return // it got another name here since (takenHere)
	}
	if same, _ := e.localMatches(name, cur, it.entry); same {
		e.recordEntry(it.path, it.entry, cur, name)
	}
}

// applyPhase applies one phase: deletes deepest first, directories shallow first, then files and
// symlinks downloaded uploadConcurrency at a time; .git object deletes last. A .git with an
// index.lock waits (state.md §12.2).
func (e *engine) applyPhase(ctx context.Context, phase int, list []applyItem) error {
	e.applying = true
	defer func() { e.applying, e.listed, e.becomes = false, nil, nil }()
	locked := map[string]bool{}
	e.gitStays, e.gitLed = map[string]bool{}, map[string]ledTo{}
	e.listed, e.becomes = map[string]folderNames{}, map[string]applyItem{}
	var deletes, gitDeletes, dirs, files []applyItem
	for _, it := range list {
		if e.lossAt(it.path) {
			e.deferItem(it) // until the loss is handled (loss)
			continue
		}
		it, wait := e.firstOwn(ctx, it)
		if wait {
			e.deferItem(it)
			continue
		}
		if inGit(it.path) {
			g := e.lockedRepo(it.path)
			l, seen := locked[g]
			if !seen {
				l = e.indexLocked(g)
				locked[g] = l
				if l {
					e.noteGitWait(g)
				} else {
					e.gitUnlocked(g)
				}
			}
			if l {
				e.deferItem(it)
				continue
			}
		}
		switch {
		case it.op == contract.OpDelete && inGit(it.path):
			gitDeletes = append(gitDeletes, it)
		case it.op == contract.OpDelete:
			deletes = append(deletes, it)
		case it.isDir():
			dirs = append(dirs, it)
		default:
			files = append(files, it)
		}
	}
	depth := func(p string) int { return strings.Count(p, "/") }
	deepFirst := func(l []applyItem) {
		sort.Slice(l, func(i, j int) bool {
			if depth(l[i].path) != depth(l[j].path) {
				return depth(l[i].path) > depth(l[j].path)
			}
			return l[i].path < l[j].path
		})
	}
	deepFirst(deletes)
	deepFirst(gitDeletes)
	sort.SliceStable(gitDeletes, func(i, j int) bool { return isGitHead(gitDeletes[i].path) && !isGitHead(gitDeletes[j].path) })
	if f := e.diskFold(); f != contract.FoldNone && len(gitDeletes) > 0 {
		// "fix" and "Fix" are one place on this disk: what had it goes before what gets it, as in a commit (state.md §5.3, D-1565).
		gets := map[string]bool{}
		for _, it := range slices.Concat(dirs, files) {
			gets[ignoreKey(it.path, f)] = true
		}
		for _, it := range files {
			e.becomes[ignoreKey(it.path, f)] = it
		}
		var rest []applyItem
		for _, it := range gitDeletes {
			if gets[ignoreKey(it.path, f)] {
				deletes = append(deletes, it)
			} else {
				rest = append(rest, it)
			}
		}
		gitDeletes = rest
	}
	sort.Slice(dirs, func(i, j int) bool {
		if depth(dirs[i].path) != depth(dirs[j].path) {
			return depth(dirs[i].path) < depth(dirs[j].path)
		}
		return dirs[i].path < dirs[j].path
	})
	deletes, files, sets := e.takeSets(deletes, files)
	if err := e.applyDeletes(ctx, deletes); err != nil {
		return err
	}
	for i, it := range dirs {
		if i%landPage == 0 {
			e.noteLanding(dirs[i:min(i+landPage, len(dirs))])
		}
		if err := e.applyDir(ctx, it); err != nil {
			return err
		}
		e.arrived(1)
	}
	ordinary, err := e.landSets(ctx, sets)
	if err != nil {
		return err
	}
	var jobs []*dlJob
	for _, it := range append(files, ordinary...) {
		j, err := e.prepare(ctx, it)
		if err != nil {
			return err
		}
		if j != nil {
			jobs = append(jobs, j)
		} else {
			e.arrived(1)
			e.isBack(it.path, e.recs[it.path].observed() || e.reviewHeld(it.path))
		}
	}
	jobs, unread, err := e.preload(ctx, phase, jobs)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(jobs, func(j *dlJob) bool { return e.ruleWaits(ctx, j.it) }) {
		e.persist() // the own copies first: a crash must not make another principal's rules the laptop's own
		jobs = slices.DeleteFunc(jobs, func(j *dlJob) bool {
			waits := e.metaDirty && e.ruleWaits(ctx, j.it) // the save failed: a full disk
			if waits {
				e.deferItem(j.it)
			}
			return waits
		})
	}
	jobs, twins := e.twinsLast(jobs)
	if err := e.landPages(ctx, jobs, append(unread, twins...)); err != nil {
		return err
	}
	for repo, had := range e.gitEnds {
		if delete(e.gitEnds, repo); e.recs[joinPath(repo, "shallow")].observed() {
			if err := e.mendShallow(ctx, repo, had); ctx.Err() != nil {
				return ctx.Err()
			} else if err != nil {
				e.log.Warn("whether all of the history is here cannot be read, so it ends where another device says", "path", repo, "err", err)
			}
		}
	}
	e.listed = map[string]folderNames{} // there is more in them by now
	for _, it := range gitDeletes {
		if err := e.applyDelete(ctx, it, false); err != nil {
			return err
		}
		e.arrived(1)
	}
	if phase == applyGone {
		e.goWhole()
	}
	return nil
}

// twinsLast takes those out of jobs whose place on this disk, or that of a folder above, another one before them has under another name ("lib/a.md" after
// "Lib/a.md"). Both found it empty. Written at once, the one would lie in the folder of the other and count as this path's. So the second is decided again
// once the first is here (finishJobs, heldByAnother).
func (e *engine) twinsLast(jobs []*dlJob) (first, twins []*dlJob) {
	f := e.diskFold()
	if f == contract.FoldNone {
		return jobs, nil
	}
	names, known := map[string]bool{}, map[string]bool{} // the paths and their folders by the disk's key, and as they are
	for _, j := range jobs {
		twin := false
		for p := j.it.path; p != "" && !known[p] && !twin; p = parentOf(p) {
			twin = names[ignoreKey(p, f)]
		}
		if twin {
			j.err = errLocalChanged
			twins = append(twins, j)
			continue
		}
		for p := j.it.path; p != "" && !known[p]; p = parentOf(p) {
			names[ignoreKey(p, f)], known[p] = true, true
		}
		first = append(first, j)
	}
	return first, twins
}

// precheck handles what needs no local write: already applied, excluded by the local rules
// (recorded, not materialized), or held for `lunafold review` (protected paths a machine changed
// on a laptop, state.md §10.4).
func (e *engine) precheck(ctx context.Context, it applyItem) bool {
	defer e.dropStale(it)
	r := e.recs[it.path]
	if r != nil && r.Version >= it.seq && !it.refetch && !e.signs() {
		return true
	}
	if en := it.entry; en != nil {
		if d := e.downRules.decide(it.path, en.Kind == contract.EntryDir); d.excluded && !e.rules.overrideEntry(d, en.NeverSyncOverride) {
			set, has := e.hasBig(it.path)
			if (has && isVersion(set, en) || !e.wasKnown && it.end > 0) && e.stillHeld(ctx, it) {
				return true // the big file that is here changes hands, whatever the rules say of a new one, or its records are not open
			}
			nr := &record{}
			if e.handing && en.Kind == contract.EntryFile && r.remote() && r.Kind == contract.EntryFile && (r.observed() || r.Was != nil) {
				*nr = *r // else the file here would count as a change of the version that it never was
				nr.Behind = true
				e.setRec(it.path, nr)
				return true
			}
			if r.big() && has {
				*nr = *r // the data layer has the file
			}
			nr.setRemote(en)
			nr.Never = nr.Never || e.belongsToData(it.path) || e.isLine(it.path)
			if en.NeverSyncOverride && !e.laptop() && d.reason == "never_synced" && !d.earlier {
				e.warnName(it.path, ruleComputersOnly) // the owner let it sync, so he takes it to be here too
			}
			if !e.keepsResult(it, r, nr) {
				return true
			}
			e.setRec(it.path, nr)
			return true
		}
		if away, err := e.leadsAway(ctx, it.path, en); err != nil {
			e.deferItem(it)
			return true
		} else if away || e.neverLands(it.path) {
			nr := &record{}
			nr.setRemote(en)
			e.setRec(it.path, nr)
			return true
		}
	}
	if it.entry != nil && it.entry.Size > 0 && e.partOfBig(it.path) { // it would be another state than the database beside it has
		nr := &record{}
		if r != nil {
			*nr = *r
		}
		nr.setRemote(it.entry)
		e.setRec(it.path, nr)
		return true
	}
	if it.entry != nil && !it.know && e.needsReview(ctx, it, it.entry.Kind) && !(it.initial && e.onDisk(it)) {
		e.addReview(it, reviewProtected)
		return true
	}
	if e.placeWaits(it) {
		e.deferItem(it)
		return true
	}
	if e.stillHeld(ctx, it) {
		return true
	}
	if e.aliasParent(it.path) {
		e.notUnderThisName(it)
		return true
	}
	if isRuleFile(it.path) && e.shutNow(it.path) {
		return true // before an own copy is made of what nobody can read
	}
	if _, kept := e.meta.OwnRules[it.path]; e.ruleWriterUnknown(ctx, it) || e.ruleWaits(ctx, it) && (kept || !e.firstRule(it)) && !e.keepOwnRule(it) {
		e.deferItem(it)
		return true
	}
	return false
}

// onDisk reports whether this disk has the version of it already: filling the folder changes nothing there, so there is nothing
// to ask the owner, who may have accepted it before.
func (e *engine) onDisk(it applyItem) bool {
	st, err := e.lstatPath(it.path)
	if err != nil {
		return false
	}
	same, _ := e.localMatches(e.localPath(it.path), st, it.entry)
	return same
}

// ruleWaits reports a change to a rule file that governs the uploads of a laptop only after the review (state.md §10.1): one
// that none of the owner's laptops wrote (D-708). So does whatever takes the place of a version that is kept as an own copy: also an
// older one of this laptop's (a lock kept the newer one back), and one of another laptop to which the owner's unsent version here gave
// way (D-1174).
func (e *engine) ruleWaits(ctx context.Context, it applyItem) bool {
	own, kept := e.meta.OwnRules[it.path]
	switch {
	case !e.laptop() || !isRuleFile(it.path):
		return false
	case it.writer != e.deviceID() && e.byLaptop(ctx, it.writer):
		return kept && own.Lost
	}
	return kept || !it.force && it.writer != e.deviceID()
}

// byLaptop reports whether writer is one of the owner's laptops, this one or another.
func (e *engine) byLaptop(ctx context.Context, writer string) bool {
	if e.signs() {
		return e.ofComputer(writer)
	}
	yes, _ := e.s.devices.computer(ctx, writer, e.deviceID())
	return yes
}

// ruleWriterUnknown reports a change to a rule file on a laptop while the router has not said yet what kind of device wrote it.
// The change waits for that word: a review that nobody announces would keep the rules of another laptop out for good.
func (e *engine) ruleWriterUnknown(ctx context.Context, it applyItem) bool {
	if !e.laptop() || it.force || !isRuleFile(it.path) || e.s.devices.lister == nil || e.signs() {
		return false
	}
	_, known := e.s.devices.computer(ctx, it.writer, e.deviceID())
	return !known
}

// aliasParent refuses a remote file or folder under a folder the disk holds under a name the space
// keeps apart ("ioſ/.gitignore" or, in a case-sensitive space, "IOS/.gitignore" where the disk has
// "ios" on APFS): written there it would be an entry of that other folder, a rule file its scans read
// as their own (D-125). Like a name collision at the path itself (D-113) it warns unsafe_path {path,
// rule: name_collision}; the change is not materialized and full rescans retry it.
func (e *engine) aliasParent(p string) bool {
	dir := parentOf(p)
	if dir == "" || e.diskFold() == contract.FoldNone {
		return false
	}
	if held, _, kind, collision, err := e.diskName(dir); err != nil || !collision && (kind == kindNone || !e.takenHere(p, joinPath(held, baseOf(p)))) {
		return false
	}
	e.warn(contract.WarnUnsafePath, p, keepMessages["name_collision"], map[string]any{"path": p, "rule": "name_collision"})
	return true
}

// placeWaits reports whether this disk still gives the place of the change it, or of a folder above it, to
// another spelling whose delete waits, or a step after which it comes ("src/button.tsx" for the "src/Button.tsx" that a Mac made of it):
// what is there goes with that delete, so the change comes after it.
func (e *engine) placeWaits(it applyItem) bool {
	f := e.diskFold()
	if f == contract.FoldNone {
		return false
	}
	for q, w := range e.deferred {
		if (w.op == contract.OpDelete || len(w.then) > 0) && !isUnder(it.path, q) && isUnder(ignoreKey(it.path, f), ignoreKey(q, f)) {
			return true
		}
	}
	return false
}

// heldByAnother refuses the change it when the disk holds the entry it opens at that path, cur, under
// a name the space keeps apart ("ios" for "ioſ", "README.md" for "readme.md"): the entry is another path's (D-113). A file
// with the same content would count as this path's too, and with the next scan its missing name as a delete (D-423, D-704).
func (e *engine) heldByAnother(it applyItem, cur localStat) bool {
	if cur.Kind == kindNone || e.diskFold() == contract.FoldNone {
		return false
	}
	if !e.foldWide && !cur.Mounted && cur.Kind == kindFile && e.fs.spelledSo(e.localPath(it.path)) {
		return false
	}
	held, local, _, collision, err := e.diskName(it.path)
	collision = collision || err == nil && e.takenHere(it.path, held)
	_, lands := e.meta.Landing[held]
	comes := collision || err == nil && held != it.path && !e.recs[it.path].observed() && it.writer != e.deviceID() // else a person gave it other capitals since
	if comes && !lands && e.recs[held] == nil && !it.isDir() && !inGit(held) && parentOf(held) == parentOf(it.path) {
		// Nobody but this disk knows that name, and the text is the same: the file takes the name that the space has for it.
		if same, _ := e.localMatches(local, cur, it.entry); same {
			if err := e.fs.rename(local, e.localPath(it.path)); err != nil { // a program holds it: under the old name it would be missing at the new one
				e.notMoved(it, err)
				return true
			}
			return false
		}
	}
	if err != nil {
		e.deferItem(it)
	} else if collision {
		e.notUnderThisName(it)
		e.warn(contract.WarnUnsafePath, it.path, keepMessages["name_collision"], map[string]any{"path": it.path, "rule": "name_collision"})
	}
	return err != nil || collision
}

// takenHere reports whether this device recorded what the disk has in the place of p, or of a folder above it, under another name of a space that
// takes the two for one; held is what the disk calls p. That other one is about to go: a list was read while somebody gave it the new name, or the hub hides
// its delete. Recorded for both, the one file would be missing at one of them, and the next scan would send that as a delete by somebody here (D-1766). So p
// waits, and the hub is asked for both, once in a full rescan interval. What git names by its content has one name, and so has a folder inside of a .git.
func (e *engine) takenHere(p, held string) bool {
	taken := false
	for h, q := held, p; h != q; h, q = parentOf(h), parentOf(q) {
		r := e.recs[h]
		taken = taken || r.remote() && r.observed() && (!inGit(h) || h == held && !isObject(h))
	}
	if taken && e.mayGoAgain("\x00"+p) {
		for h, q := held, p; h != q; h, q = parentOf(h), parentOf(q) {
			if e.askFor(q); e.recs[h] != nil {
				e.askFor(h)
			}
		}
	}
	return taken
}

// notUnderThisName records that this disk has the place of the change it under another name. What was here is gone, and the version of now
// was never here: that it is missing is no delete of it, neither now nor when the hub gets the old text once more (state.md §5.3).
func (e *engine) notUnderThisName(it applyItem) {
	if r := e.recs[it.path]; r.observed() && it.entry != nil {
		n := &record{}
		n.setRemote(it.entry)
		e.setRec(it.path, n)
	}
}

// firstRule: at the initial materialization a laptop takes a rule file it does not have locally as
// its own, like a clone; later changes by others wait for review before they govern uploads.
func (e *engine) firstRule(it applyItem) bool {
	if !it.initial {
		return false
	}
	st, err := e.lstatPath(it.path)
	return err == nil && st.Kind == kindNone
}

// needsReview: on a laptop, a machine's change to a protected file or symlink waits for `lunafold
// review` (state.md §10.4). Directories carry no content and apply directly, unless one would
// replace a file or symlink the laptop has there (or at a name its disk folds the path onto), or goes
// with a repository that waits as a whole: git opens none without its folder refs.
func (e *engine) needsReview(ctx context.Context, it applyItem, kind contract.EntryKind) bool {
	en := it.entry
	if it.op == contract.OpDelete {
		en = nil
	}
	switch {
	case it.force || it.absent || !e.reviewable(ctx, it.path, it.writer, en): // absent: an object that the hub lacks. Nobody changed anything
		return false
	case kind != contract.EntryDir:
		return true
	case it.op == contract.OpDelete:
		return e.goesWhole(it.path) != ""
	}
	st, err := e.lstatPath(it.path)
	return err == nil && st.Kind != kindNone && st.Kind != kindDir
}

// recordEntry stores a remote entry together with the local stat that now matches it.
func (e *engine) recordEntry(p string, en *contract.Entry, st localStat, name string) {
	r := &record{Local: st}
	r.Local.Mounted = underAny(p, e.mounts)
	r.setRemote(en)
	if name != p {
		r.LocalName = name
	}
	e.setRec(p, r)
	// It is here now: no list asks for it any more. What the person does with it from now on counts.
	if e.meta.Shut[p] {
		delete(e.meta.Shut, p)
		e.metaDirty = true
	}
	if force, queued := e.refetch[p]; queued && !force {
		delete(e.refetch, p)
	}
	if e.askThen[p] {
		delete(e.askThen, p)
		e.askFor(p)
	}
	if _, saved := e.meta.Refetch[p]; saved {
		delete(e.meta.Refetch, p)
		e.metaDirty = true
	}
	if e.got != nil {
		e.got[p] = true
	}
}

// afterApply runs after a remote change reached the disk. A held change older than the version
// applied (an edit by the owner's web session) is stale: its review is dropped.
func (e *engine) afterApply(ctx context.Context, it applyItem) {
	e.dropStale(it)
	if isRuleFile(it.path) {
		e.rulesChanged()
		own, kept := e.meta.OwnRules[it.path]
		here := it.writer == e.deviceID()
		laptops := here || e.byLaptop(ctx, it.writer)
		switch {
		case laptops && !here && !(kept && own.Lost):
			if kept {
				e.dropOwnRule(it.path) // what is on the disk is this laptop's own now (D-708)
			}
			e.ruleLanded(it)
		case kept && e.ruleWaits(ctx, it):
			data, err := e.fs.readFile(e.localPath(it.path), maxRuleBytes)
			if err == nil && !own.Absent && own.Data == string(data) {
				e.dropOwnRule(it.path)
			} else {
				own.Here = "" // the version before this one is no longer on the disk: from now on its text is the owner's when he writes it
				if laptops {  // the owner wrote this one too: what it excludes stays as well
					own.More = string(data)
				}
				e.setOwnRule(it.path, own)
				e.addReview(it, reviewRules)
			}
		}
	}
	e.clearWarn(contract.WarnUnsafePath, it.path)
}

// dropStale drops a held change older than the remote put or delete being applied or skipped:
// accept would write the stale version, reject fails on its base. A newer change held for review
// took its place already; this laptop's own commits (a reject's delete) do not make it stale.
func (e *engine) dropStale(it applyItem) {
	if r, ok := e.meta.Reviews[it.path]; ok && r.Kind == reviewProtected && r.Seq < it.seq && it.writer != e.deviceID() {
		e.dropReview(it.path)
	}
}

// retryUnsafe queues the remote versions skipped as unsafe for another try (full scans): the local
// tree may have been fixed since; a path that is still unsafe is warned about again.
func (e *engine) retryUnsafe() { e.retryUnsafeIn(nil) }

// retryUnsafeIn is retryUnsafe for the paths of a list, nil for all.
func (e *engine) retryUnsafeIn(in *useSet) {
	for _, p := range e.warnedKeys(contract.WarnUnsafePath) {
		if _, queued := e.refetch[p]; queued || pathRule(p) != "" || in != nil && !in.has(p, true) || e.isStill(p) {
			continue
		}
		if _, waits := e.dbs.waits[p]; waits {
			continue // a database here is open, and the one here may have a change of its own (dbFree)
		}
		if e.unsafeRule(p) == ruleNotSyncable {
			e.retryNotSyncable(p)
			continue
		}
		if e.unsafeRule(p) == "symlink_unsupported" && e.recs[p].observed() {
			continue // git's small file stands for it here
		}
		if rule := e.unsafeRule(p); rule == ruleBigFilesClosed || rule == ruleOnlyGit {
			continue // it waits by itself (stillHeld), or the router has no such file (endOnlyGit)
		}
		if e.unsafeRule(p) == "name_collision" && e.recs[p].observed() {
			if _, _, kind, collision, err := e.diskName(p); err == nil && kind != kindNone && !collision {
				e.clearWarn(contract.WarnUnsafePath, p) // somebody here gave the file this name
				continue
			}
		}
		if _, rule := e.fs.refuses(p); rule != "" {
			// Only a newer version could change it (D-423). One the space does not have was a local
			// entry's: the scan warns again if it is still there.
			if !e.has(p) {
				e.clearWarn(contract.WarnUnsafePath, p)
			}
			continue
		}
		e.refetch[p] = false
	}
}

// has reports whether the space has an entry at p or below it, as far as this device knows.
func (e *engine) has(p string) bool {
	for q := range e.recs {
		if isUnder(q, p) {
			return true
		}
	}
	return false
}

// retryNotSyncable looks again at a local entry that could not be synced (D-422). While it stands
// the router has nothing to give and is not asked. Once it is gone, or a file, folder or symlink
// again, what the space has at p and below is fetched, unless the scan finds it on the disk.
func (e *engine) retryNotSyncable(p string) {
	if st, err := e.lstatPath(p); err != nil || st.Kind != kindNone && !st.Kind.syncs() {
		return
	}
	e.clearWarn(contract.WarnUnsafePath, p)
	for q, r := range e.recs {
		if _, queued := e.refetch[q]; !queued && isUnder(q, p) && r.remote() && !r.observed() {
			e.refetch[q] = false
		}
	}
}

func (e *engine) unsafePath(p string, err error) bool {
	var up *unsafePathError
	if !errors.As(err, &up) {
		return false
	}
	if up.rule != "" {
		e.warnName(p, up.rule)
		return true
	}
	e.warn(contract.WarnUnsafePath, p, "a parent of this path is a symlink locally; the change was skipped", map[string]any{"path": p})
	return true
}

// applyDeletes takes away what other devices deleted. What somebody saved in the moment in which it went is looked for once, for all of
// them together (takeOut): the next scan puts it back, and it goes up as a new file.
func (e *engine) applyDeletes(ctx context.Context, deletes []applyItem) error {
	names := make(map[string]string, len(deletes)) // on this disk, which their records say
	defer func() {
		for p, name := range names {
			if e.fs.leftAside(name) {
				e.markDirty(p)
			}
		}
	}()
	for _, it := range deletes {
		names[it.path] = e.localPath(it.path)
		if err := e.applyDelete(ctx, it, true); err != nil {
			return err
		}
		e.arrived(1)
	}
	return nil
}

// applyDelete removes a path the remote deleted, unless it changed locally: then it is kept and
// committed again with base absent (state.md §8.1).
func (e *engine) applyDelete(ctx context.Context, it applyItem, many bool) error {
	defer e.dropStale(it)
	defer func() {
		if _, waits := e.deferred[it.path]; !waits && !e.recs[it.path].remote() && !e.reviewHeld(it.path) {
			// It is gone from the records, whether the file went or stays as a new one. No machine has it any more, so nothing is missing
			// here either. The one warning that stays is about what stands here (retryNotSyncable).
			e.took(it)
			if e.unsafeRule(it.path) != ruleNotSyncable {
				e.clearWarn(contract.WarnUnsafePath, it.path)
			}
		}
	}()
	if e.stillHeld(ctx, it) {
		return nil
	}
	r := e.recs[it.path]
	if r == nil || (r.Version >= it.seq && !it.refetch && !e.signs()) {
		return nil
	}
	if !r.observed() || e.rules.keptHome(it.path, r.NSO) || e.lineKeeps(it.path, r.Kind == contract.EntryDir) || r.Kind == contract.EntryFile && r.Local.Size == 0 && e.partOfBig(it.path) ||
		e.comesToServer(it.path) {
		// Not on this disk, or this device's own file. The delete may come before the first scan with a
		// longer list or a new line, so the record cannot tell yet. An empty part of a big database stays too: a program
		// here can have it open.
		e.delRec(it.path)
		return nil
	}
	other, err := e.otherName(it.path)
	if err != nil { // whose place this is cannot be known now
		if !e.unsafePath(it.path, err) && !e.waitsShut(it.path, err) {
			e.deferItem(it)
		}
		return nil
	}
	if other != "" {
		// Another path has this place on the disk by now: what was deleted is not here any more (D-1565).
		if e.delRec(it.path); !e.recs[other].observed() {
			e.markDirty(other)
		}
		e.paid(it.path)
		return nil
	}
	led, err := e.objectsLedTo(ctx, it)
	if err != nil {
		return err
	}
	stays := e.staysWhole(it, r)
	if !stays && !it.know && e.needsReview(ctx, it, r.Kind) { // the objects of a repository that waits as a whole wait with it
		e.addReview(it, reviewProtected)
		return nil
	}
	if stays || led.stays(it.path) {
		e.delRec(it.path)
		e.markDirty(it.path)
		return nil
	}
	if _, f := objectFile(it.path); led.waits && led.goes[f] {
		e.deferItem(it)
		return nil
	}
	cur, err := e.lstatPath(it.path)
	if err != nil {
		if e.unsafePath(it.path, err) || e.waitsShut(it.path, err) {
			return nil
		}
		e.deferItem(it)
		return nil
	}
	if cur.Kind == kindNone {
		e.delRec(it.path)
		e.paid(it.path) // deleted here as well
		return nil
	}
	if it.writer == e.deviceID() {
		// This device's own delete, read once more. What is here came after it, and is a new file (state.md §4.1).
		e.delRec(it.path)
		e.markDirty(it.path)
		return nil
	}
	if e.deleteOfSet(ctx, it) {
		return nil
	}
	// Another folder is here by now: it is not the one that was deleted.
	another := r.Kind == contract.EntryDir && !inGit(it.path) && cur.Ino != r.Local.Ino
	if !e.asSynced(it.path, cur, r) && !e.writtenAnew(it.path, cur, r) || another {
		if gitMeta(it.path) && !it.force && !e.otherRepository(it.path) {
			return nil
		}
		e.delRec(it.path)
		e.markDirty(it.path)
		return nil
	}
	if e.ruleWriterUnknown(ctx, it) {
		e.deferItem(it)
		return nil
	}
	if e.ruleWaits(ctx, it) {
		kept := e.keepOwnRule(it)
		if e.persist(); !kept || e.metaDirty { // as before runJobs
			e.deferItem(it)
			return nil
		}
	}
	if opened := e.openedHere(it); opened || e.rebasing(it.path) { // as in preload
		if it = e.tryLater(it); !opened && it.tries < applyTriesMax {
			e.deferItem(it)
		} else {
			e.delRec(it.path)
			e.markDirty(it.path)
		}
		return nil
	}
	if isPackedRefs(it.path) {
		err = e.packedGoes(ctx, parentOf(it.path), map[string]string{}, it)
	} else {
		err = e.letBranchGo(ctx, it.path, "", it.writer)
	}
	if err != nil {
		e.notRemoved(it, err)
		return nil
	}
	name := e.localPath(it.path)
	if r.Kind == contract.EntryDir {
		if err := e.removeDir(name); err != nil {
			if e.fs.windows && (!holdsMore(err) || e.deleteWaitsBelow(it.path)) && !e.sendsBelow(it.path) {
				// A program stands in the folder, or keeps a file in it (D-424): the delete waits as a file's
				// does. Forgotten, the folder would be a new one here and come back on every device.
				e.deferItem(it)
				return nil
			}
			// Something is in it: a part of a .git that goes in a later phase, a file that changed here, or what
			// never syncs. The folder stays on this disk only, until one of them syncs again (diff) or is gone too.
			e.setRec(it.path, &record{Kind: r.Kind, Local: cur, LocalName: r.LocalName})
			if e.markDirty(it.path); baseOf(it.path) == ".git" {
				e.gitLeft(it.path)
			}
			return nil
		}
	} else {
		names := []string{name}
		w, left := e.walStays(it)
		if left {
			names = append(names, walOf(name))
		}
		if it.keep || left {
			err := e.keepGone(it, names...)
			if err == nil && inGit(it.path) && !(it.force && e.goesWhole(it.path) != "") { // after the owner's yes all of it goes: a ref made in there now would hold it
				err = e.keepShown(ctx, it, nil)
			}
			if err != nil {
				e.log.Warn("what is here could not be kept, so it is not deleted yet", "path", it.path, "err", err)
				e.deferItem(e.tryLater(it))
				return nil
			}
		}
		if repo, _ := objectFile(it.path); it.leaves && e.isRepo(repo) {
			alone := *r
			alone.Alone = true
			e.setRec(it.path, &alone)
			return nil // nothing needs it, and git on this computer clears it away in its own time (state.md §18.11)
		} else if it.leaves {
			if err := e.keepObjects(repo); err != nil { // the whole repository goes
				e.log.Warn("the commits here could not be kept, so they are not deleted yet", "path", it.path, "err", err)
				e.deferItem(e.tryLater(it))
				return nil
			}
		}
		if inGit(it.path) {
			e.objectGoes(it.path)
		}
		if left {
			e.markDirty(walOf(it.path)) // the next scan says that it is gone, or what a program wrote in this moment
			if err := e.fs.removeSame(walOf(name), w); err != nil {
				e.notRemoved(it, err)
				return nil
			}
		}
		if to, ok := e.becomes[ignoreKey(it.path, e.diskFold())]; ok && inGit(it.path) {
			return e.becomesOther(it, to, r, cur)
		}
		if err := e.fs.removeOld(name, cur, many); err != nil {
			e.notRemoved(it, err)
			return nil
		}
	}
	e.delRec(it.path)
	e.paid(it.path)
	e.afterApply(ctx, it)
	for d := parentOf(it.path); e.recs[d].left() && e.removeDir(e.localPath(d)) == nil; d = parentOf(d) {
		e.delRec(d)
	}
	return nil
}

// becomesOther gives the file of a .git that the delete it takes away the name of the one that gets its place on this disk. So a branch whose
// capitals changed is here at each moment, also when the hub goes away before its new file is here (state.md §5.3).
func (e *engine) becomesOther(it, to applyItem, r *record, cur localStat) error {
	name := e.localPath(to.path)
	st, err := e.fs.renameOld(e.localPath(it.path), name, cur)
	if err != nil {
		e.notRemoved(it, err)
		return nil
	}
	delete(e.listed, parentOf(it.path))
	e.delRec(it.path)
	e.paid(it.path)
	if same, _ := e.localMatches(name, st, to.entry); same {
		e.recordEntry(to.path, to.entry, st, name)
		return nil
	}
	n := *r
	n.Local, n.LocalName = st, ""
	e.setRec(to.path, &n)
	return nil
}

// writtenAnew reports whether git wrote the file at p with the bytes that this device synced last, as git gc does with a log. That
// is no change: a delete of it that did not count would never come again, and the file would be on this device alone.
func (e *engine) writtenAnew(p string, cur localStat, r *record) bool {
	if !gitMeta(p) || cur.Kind != kindFile || r.Kind != contract.EntryFile || r.ContentID == "" || cur.Size != r.Local.Size {
		return false
	}
	d, _, err := e.hashFile(e.localPath(p))
	return err == nil && d.ContentID == r.ContentID && cur.exec() == r.Exec
}

// otherRepository reports whether the .git that p is in is another one by now than this device knew there: its files
// are not the ones that the router speaks of, though they can hold the same bytes.
func (e *engine) otherRepository(p string) bool {
	g, _, _ := gitDirOf(p)
	r := cmp.Or(e.recs[g], e.former[g].record)
	st, err := e.lstatPath(g)
	return r.observed() && err == nil && st.Kind == kindDir && st.Ino != r.Local.Ino
}

// notRemoved has it wait after removeSame failed at its path. git's lock there counts as a failed
// try: a git that was killed leaves it behind for good.
func (e *engine) notRemoved(it applyItem, err error) {
	if e.fs.leftAside(e.localPath(it.path)) {
		e.markDirty(it.path)
	}
	if lockHeld(err) == "" {
		e.notMoved(it, err)
		return
	}
	e.tryAgain(it, err)
}

// notMoved has it wait after the local entry in its way could not be taken out of it. For a version to
// write, a program that holds that entry counts as a failed try (D-424); a delete waits for it.
func (e *engine) notMoved(it applyItem, err error) {
	if it.op != contract.OpDelete && errors.Is(err, errInUse) {
		e.tryAgain(it, err)
		return
	}
	e.deferItem(it)
}

// holdsMore reports whether err, from removeDir, says that something is in the directory that stays.
func holdsMore(err error) bool {
	return errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EISDIR)
}

// deleteWaitsBelow reports whether the remote delete of an entry below directory p waits.
func (e *engine) deleteWaitsBelow(p string) bool {
	for q, it := range e.deferred {
		if it.op == contract.OpDelete && q != p && isUnder(q, p) {
			return true
		}
	}
	return false
}

// sendsBelow reports whether something new waits below directory p to go up. The hub takes it only with its folder, which is not there any
// more: a delete of p that waited on for a file in it would hold it back for as long, and in a .git the two would wait for each other, for
// what git packed away elsewhere goes only once the branch here is up (unsettled) (D-1733).
func (e *engine) sendsBelow(p string) bool {
	for q := range e.unsent {
		if q != p && isUnder(q, p) && !e.recs[q].remote() {
			return true
		}
	}
	return false
}

// objectGoes runs right before the file at p in a .git goes because another device deleted it. For a pack, git's own list of its packs
// goes first: with a pack in it that is gone, git does not find objects that are in the other packs. git makes a new list.
func (e *engine) objectGoes(p string) {
	g, _, _ := gitDirOf(p)
	if c := e.trees.came[g]; c != nil && gitObject(p) {
		c.check = true // with the last one it is known whether the commit of a worktree is still there
		e.markDirty(g)
	}
	if dir := parentOf(p); strings.HasSuffix(dir, "/objects/pack") {
		list := joinPath(dir, "multi-pack-index")
		for _, n := range e.dirNames(list + ".d") {
			if err := e.fs.remove(e.localPath(joinPath(list+".d", n)), false); err != nil {
				e.log.Warn("removing git's list of its packs", "path", list, "err", err)
			}
		}
		if err := errors.Join(e.fs.remove(e.localPath(list), false), e.fs.remove(e.localPath(list+".d"), true)); err != nil {
			e.log.Warn("removing git's list of its packs", "path", list, "err", err)
		}
	}
}

// disposable names are system junk a remote directory delete may remove with the directory.
func disposable(name string) bool {
	if isAside(name) {
		return false // it may hold what a person wrote
	}
	return name == ".DS_Store" || name == "Thumbs.db" || name == "desktop.ini" || strings.HasPrefix(name, "._") ||
		strings.HasPrefix(name, tmpPrefix)
}

// removeDir removes an empty directory; one holding only system junk (.DS_Store, …) is emptied
// first. Anything else keeps it. The files that just went from it are looked at once more before (takeOut).
func (e *engine) removeDir(name string) error {
	err := e.fs.remove(name, true)
	if err == nil || !errors.Is(err, syscall.ENOTEMPTY) && !errors.Is(err, syscall.EEXIST) {
		return err
	}
	in := func() ([]string, error) {
		fd, err := e.fs.openDir(name, false)
		if err != nil {
			return nil, err
		}
		defer closeDir(fd)
		return readDirNames(fd)
	}
	stays := func(n string) bool { return !disposable(n) }
	names, rerr := in()
	if slices.ContainsFunc(names, isAside) && !slices.ContainsFunc(names, func(n string) bool { return stays(n) && !isAside(n) }) {
		e.fs.dropTaken(true)
		names, rerr = in()
	}
	if rerr != nil || slices.ContainsFunc(names, stays) {
		return err
	}
	for _, n := range names {
		if rerr := e.fs.remove(joinPath(name, n), false); rerr != nil {
			if e.fs.windows {
				return rerr // a program may keep it for a while (holdsMore)
			}
			return err
		}
	}
	return e.fs.remove(name, true)
}

// applyDir creates a directory the remote has.
func (e *engine) applyDir(ctx context.Context, it applyItem) error {
	if e.precheck(ctx, it) {
		return nil
	}
	r := e.recs[it.path]
	name := e.localPath(it.path)
	cur, err := e.lstatPath(it.path)
	if err != nil {
		if e.unsafePath(it.path, err) || e.waitsShut(it.path, err) {
			return nil
		}
		e.deferItem(it)
		return nil
	}
	if cur.Kind == kindDir && e.diskFold() != contract.FoldNone {
		// Another device changed the case of its name alone, and what never syncs keeps the folder here: with the old
		// name on this disk the next scan would undo that change on every device. So it would with a name that only this disk
		// knows: of a folder that got other capitals here as well, or that was made here before this one came (state.md §5.3). But a folder of refs
		// keeps its name, since no branch is renamed.
		old, local, kind, _, err := e.diskName(it.path)
		beside := kind == kindDir && e.recs[old] == nil && (e.mine() != nil || !inGit(it.path))
		if err != nil || old != it.path && (beside || e.recs[old].left()) {
			if err == nil {
				follow := e.rulesFollow(old, it.path)
				err = e.fs.rename(local, name)
				follow(err == nil)
			}
			if err != nil {
				e.deferItem(it)
				return nil
			}
			e.listed = map[string]folderNames{}
			for q, r := range e.recs {
				if q == old || isUnder(q, old) && r.left() { // it was left there for what is in it, which has the new name now
					e.delRec(q)
				}
			}
		}
	}
	if e.heldByAnother(it, cur) { // before what is here counts as this path's
		return nil
	}
	if it.know && cur.Kind != kindDir {
		e.recordKnown(ctx, it, cur, name)
		return nil
	}
	if cur.Kind == kindNone && e.noFolders[it.path] {
		n := &record{}
		n.setRemote(it.entry)
		e.setRec(it.path, n)
		return nil
	}
	// The folder that was here went from this disk, and another device wrote its entry since: another one is there now.
	another := cur.Kind != kindDir && r.observed() && r.Kind == contract.EntryDir && it.writer != e.deviceID()
	if cur.Kind != kindDir {
		if cur.Kind != kindNone {
			switch {
			case e.asSynced(it.path, cur, r) && (!it.both || inGit(it.path)):
				err := error(nil)
				if it.keep {
					err = e.keepFirst(name)
				}
				if err == nil {
					err = e.fs.removeSame(name, cur)
				}
				if err != nil {
					e.notRemoved(it, err)
					return nil
				}
			case inGit(it.path) && !it.force:
				return nil
			case inGit(it.path):
				// No conflict copies inside .git (state.md §12.3): a branch where the other side has a
				// folder of branches is kept beside it.
				err := e.keepOwn(it.path)
				if err == nil {
					err = e.fs.removeSame(name, cur)
				}
				if err != nil {
					e.notRemoved(it, err)
					return nil
				}
			default:
				stays, err := e.copyFor(it, cur)
				if err == nil && stays { // the copy is there already
					err = e.fs.removeSame(name, cur)
				}
				if err != nil {
					if !kept(err) {
						e.notMoved(it, err)
					}
					return nil
				}
			}
		}
		st, err := e.fs.mkdir(name)
		if err != nil {
			if !e.unsafePath(it.path, err) && !e.diskRefused(it.path, err) {
				e.deferItem(it)
			}
			return nil
		}
		cur = st
	}
	e.recordEntry(it.path, it.entry, cur, name)
	if baseOf(it.path) == ".git" {
		e.gitCame(it.path, r, it.entry)
	}
	if another {
		e.restoreTree(it.path, nil) // what it has in common with the first one comes too, and is not deleted there
	}
	e.afterApply(ctx, it)
	return nil
}

// dlJob is one file or symlink to write.
type dlJob struct {
	it     applyItem
	name   string
	expect localStat  // the local stat to find right before the rename; kindNone = absent
	packed *localStat // of a ref: the packed-refs that beforeGit read for it (packedStill)
	from   string     // the file whose pieces serve again, when it is not name (state.md §5.5)
	data   []byte     // content read ahead (.git refs and index, .git files)
	rules  *ownRules  // what this machine puts back into a rules file (putBack)
	st     localStat
	small  bool // git's small file stands for the symlink (D-425)
	kept   bool // what was here is in kept/files
	config *storedConfig
	// late reports, right before the rename, that a command or a program uses the place now (landResult).
	late  func() bool
	mtime int64 // the time that a file which takes the place of another one gets (inOrder); 0: the present
	err   error
}

// prepare decides how a remote file or symlink reaches the disk (state.md §8.1): replace an
// unchanged local path, adopt an equal one, else make the local version a conflict copy first.
func (e *engine) prepare(ctx context.Context, it applyItem) (*dlJob, error) {
	en := it.entry
	if en == nil || e.precheck(ctx, it) {
		return nil, nil
	}
	p := it.path
	r := e.recs[p]
	name := e.localPath(p)
	cur, err := e.lstatPath(p)
	if err != nil {
		if !e.unsafePath(p, err) && !e.waitsShut(p, err) {
			e.deferItem(it)
		}
		return nil, nil
	}
	it.stood = it.stood || cur.Kind != kindNone
	if it.know && !e.ownGitConfig(p) {
		if !e.heldByAnother(it, cur) { // else that one's file would count as this path's, and be missed here later
			e.recordKnown(ctx, it, cur, name)
		}
		return nil, nil
	}
	job := &dlJob{it: it, name: name, expect: cur}
	if job.rules = e.ownRulesFor(ctx, it, name, cur); job.rules != nil {
		return job, nil // no conflict copy: what is this machine's own comes back into the new version
	}
	if cur.Kind == kindDir && en.Kind == contract.EntryFile && e.bigBelow(p) {
		now := e.clock().Now()
		if it.since.IsZero() {
			it.since = now
		}
		if now.Before(it.since.Add(e.s.opts.BigFolderWait)) { // the data layer hears of their delete by itself; then the folder is empty
			e.deferItem(it)
			return nil, nil
		}
	}
	if e.ownGitConfig(p) && en.Kind == contract.EntryFile && en.Size <= maxGitConfigBytes {
		if job.config, err = e.storedConfig(ctx, en); err != nil {
			if ctx.Err() != nil || endsRound(err) {
				return nil, err
			}
			e.tryAgain(it, err)
			return nil, nil
		}
		job.data = job.config.write
	}
	if cur.Kind != kindNone && e.heldByAnother(it, cur) { // before what is here counts as this path's
		return nil, nil
	}
	if e.asSynced(p, cur, r) && (!it.both || inGit(p)) {
		if it.refetch && r.Version == en.Version && r.ContentID == en.ContentID {
			return nil, nil
		}
		if cur.Kind == kindDir {
			if err := e.removeDir(name); err != nil {
				if e.deleteWaitsBelow(p) { // what is left in it goes first, as in applyDelete
					e.deferItem(it)
					return nil, nil
				}
				if _, err := e.conflictCopyLocal(p); err != nil {
					if !kept(err) {
						e.notMoved(it, err)
					}
					return nil, nil
				}
			}
			job.expect = localStat{}
		}
		return job, nil
	}
	if cur.Kind == kindNone {
		job.expect = localStat{}
		return job, nil
	}
	if holds, ready := e.holdsConfig(name, en, job.config); ready {
		e.recordConfig(p, en, job.config, cur, name)
		e.afterApply(ctx, it)
		return nil, nil
	} else if holds {
		return job, nil // its own keys aside it is the stored one
	}
	same, localID := e.localMatches(name, cur, en)
	if same {
		e.recordEntry(p, en, cur, name)
		e.afterApply(ctx, it)
		return nil, nil
	}
	if !it.both && r != nil && (r.observed() || r.Behind) && r.Kind == contract.EntryFile && localID != "" && localID == r.ContentID && cur.Kind == kindFile {
		return job, nil // only touched locally
	}
	if it.initial && inGit(p) && cur.Kind == kindFile && en.Kind == contract.EntryFile {
		if behind, err := e.behind(ctx, p, cur, en); err != nil {
			return nil, err
		} else if behind {
			return job, nil
		}
	}
	if gitObject(p) && cur.Kind == kindFile && en.Kind == contract.EntryFile {
		e.recordEntry(p, en, cur, name) // the same object in other bytes (state.md §12.3)
		e.afterApply(ctx, it)
		return nil, nil
	}
	if inGit(p) {
		if err := e.keepTwin(ctx, it); endsRound(err) {
			return nil, err
		} else if err != nil {
			e.tryAgain(it, err)
			return nil, nil
		}
		again, err := e.movedSince(ctx, it)
		if err != nil {
			e.deferItem(it)
			return nil, nil
		}
		if again {
			e.markDirty(p)
		}
		if !it.force || again {
			if e.meta.Passed == nil {
				e.meta.Passed = map[string]int64{}
			}
			e.meta.Passed[p], e.metaDirty = it.seq, true
			return nil, nil
		}
		return job, nil
	}
	if it.initial && cur.Kind == kindFile && cur.Size == 0 && en.Kind == contract.EntryFile {
		return job, nil // nothing in it to keep: a power cut leaves such a file where the text had not reached the disk
	}
	stays, err := e.copyFor(it, cur)
	if err != nil {
		if !kept(err) {
			e.log.Warn("conflict copy before applying", "path", p, "err", err)
			e.notMoved(it, err)
		}
		return nil, nil
	}
	if !stays {
		job.expect = localStat{}
	}
	return job, nil
}

// asSynced reports whether cur, what the disk has at p, is what this device last synced there: nothing is lost when
// another version takes its place. On Windows a write through a memory mapping moves no time (D-421), so a file is read
// once more there, and elsewhere when its change time moved: a program can set the other one back (D-705). One that cannot
// be read counts as synced: on Windows it cannot be replaced or deleted either (D-424).
func (e *engine) asSynced(p string, cur localStat, r *record) bool {
	if !r.observed() || !unchanged(cur, r.Local) {
		return false
	}
	if cur.Kind != kindFile || r.Kind != contract.EntryFile || inGit(p) || r.ContentID == "" || // "": the data layer let go of it, and only the disk says what it was (stillHeld)
		!e.fs.windows && (r.Local.CtimeNs == 0 || cur.CtimeNs == r.Local.CtimeNs) {
		return true
	}
	d, _, err := e.hashFile(e.localPath(p))
	return err != nil && e.fs.windows || err == nil && d.ContentID == r.ContentID
}

// localMatches reports whether the local path already holds en's content; localID is the local
// file's content id when it was hashed.
func (e *engine) localMatches(name string, cur localStat, en *contract.Entry) (bool, string) {
	switch {
	case cur.Kind == kindSymlink && en.Kind == contract.EntrySymlink:
		t, err := e.fs.readlink(name)
		return err == nil && t == en.Target, ""
	case cur.Kind == kindFile && en.Kind == contract.EntryFile:
		d, _, err := e.hashFile(name)
		if err != nil {
			return false, ""
		}
		// A Windows PC's disk has no executable bit: it cannot differ (D-425).
		return d.ContentID == en.ContentID && (e.fs.windows || cur.exec() == en.Exec), d.ContentID
	case cur.Kind == kindFile && en.Kind == contract.EntrySymlink && e.fs.windows:
		b, err := e.fs.readFile(name, contract.PathMaxBytes) // git's small file for the link (windowsFile)
		return err == nil && string(b) == en.Target, ""
	case cur.Kind == kindDir && en.Kind == contract.EntryDir:
		return true, ""
	}
	return false, ""
}

// preload reads ahead the content of .git refs, packed-refs and index (deferred until the objects
// they name exist locally, state.md §12.2) and of .git files (materialized only when their gitdir
// is inside a synced space, §12.1), and keeps what the jobs would replace inside .git (beforeGit).
// A job for which one of them failed comes back in unread with its error, for finishJobs to sort
// like a failed download (D-320).
func (e *engine) preload(ctx context.Context, phase int, jobs []*dlJob) (out, unread []*dlJob, err error) {
	incomplete := e.incomplete(jobs)
	out = jobs[:0]
	for _, j := range jobs {
		g, inner := e.repoPath(j.it.path)
		inside := inGit(j.it.path)
		gitFile := baseOf(j.it.path) == ".git" && j.it.entry.Kind == contract.EntryFile
		lacks := inside && incomplete[g]
		needObjects := inside && (phase == applyRefs || phase == applyIndex || gitLocked(j.it.path) || lacks && namesCommit(inner)) &&
			j.it.entry.Kind == contract.EntryFile
		if !gitFile && !needObjects {
			out = append(out, j)
			continue
		}
		var buf bytes.Buffer
		if err := e.writeChunks(ctx, &buf, j.it.entry.Chunks); err != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			j.err = err
			unread = append(unread, j)
			continue
		}
		j.data = buf.Bytes()
		if gitFile && !e.gitdirInside(j.it.path, j.data) {
			e.warn(contract.WarnGitdirOutsideSpace, j.it.path, "the .git file points outside the synced spaces; it was skipped",
				map[string]any{"path": j.it.path})
			nr := &record{}
			nr.setRemote(j.it.entry)
			e.setRec(j.it.path, nr)
			continue
		}
		if needObjects {
			ids := namedObjects(inner, j.data)
			if inner == "packed-refs" {
				ids = e.packedNames(g, j.data)
			}
			waits := !e.gitHasObjects(g, ids)
			if !waits && lacks {
				var werr error
				waits, werr = lookTwice(func() (bool, error) { return e.awaited(ctx, j.it.path, j.data) })
				if ctx.Err() != nil {
					return nil, nil, ctx.Err()
				} else if werr != nil { // nobody knows what is behind an object that cannot be read
					e.log.Warn("what a file of git leads to cannot be read, so it waits", "path", j.it.path, "err", werr)
					waits = true
				}
			}
			if waits {
				since, ok := e.gitWait["objects\x00"+j.it.path]
				if !ok {
					e.gitWait["objects\x00"+j.it.path] = e.clock().Now()
				}
				if !ok || e.clock().Now().Sub(since) < contract.GitLockMaxWaitMs*time.Millisecond {
					e.deferItem(j.it)
					continue
				}
			}
			delete(e.gitWait, "objects\x00"+j.it.path)
		}
		out = append(out, j)
	}
	jobs, out = out, nil
	for _, j := range jobs {
		if opened := e.openedHere(j.it); opened || e.rebasing(j.it.path) {
			// A rebase that ended on another device ends here with that device's next commit.
			if it := e.tryLater(j.it); !opened && it.tries < applyTriesMax {
				e.deferItem(it)
			} else if j.err = e.standFast(j); j.err != nil {
				unread = append(unread, j)
			}
			continue
		}
		if j.err = e.beforeGit(ctx, j); j.err != nil {
			unread = append(unread, j)
			continue
		}
		out = append(out, j)
	}
	return out, unread, nil
}

// gitdir is the folder that .git file p names in its line `gitdir: <path>`.
func (e *engine) gitdir(p string, data []byte) (string, bool) {
	line, _, _ := strings.Cut(string(data), "\n")
	dir, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
	if dir = strings.TrimSpace(dir); !filepath.IsAbs(dir) && !strings.HasPrefix(dir, "/") { // "/Users/sam" is absolute on a PC too
		dir = filepath.Join(e.fs.root, filepath.FromSlash(e.localPath(parentOf(p))), dir)
	}
	return filepath.Clean(dir), ok
}

// leadsIn is the space path of the folder that the file .git at link names, when that lies in this space. "": there is no such file here.
func (e *engine) leadsIn(link string) string {
	data, err := e.fs.readFile(e.localPath(link), maxRuleBytes)
	if err != nil {
		return ""
	}
	dir, ok := e.gitdir(link, data)
	for _, root := range []string{e.fs.root, e.fs.configured} {
		if p, inside := below(root, dir, e.diskFold() != contract.FoldNone); ok && inside {
			return p
		}
	}
	return ""
}

// gitdirInside reports whether a .git file's `gitdir:` resolves inside a synced space here.
func (e *engine) gitdirInside(p string, data []byte) bool {
	dir, ok := e.gitdir(p, data)
	return ok && e.inSpaces(dir)
}

// inSpaces reports whether folder dir of this disk is in a synced space.
func (e *engine) inSpaces(dir string) bool {
	roots := []string{e.fs.root, e.fs.configured} // a text of another device has the path as it was typed
	if e.s.deps.Spaces != nil {
		for _, sp := range e.s.deps.Spaces() {
			if real, err := filepath.EvalSymlinks(sp.Path); err == nil {
				roots = append(roots, real, sp.Path)
			}
		}
	}
	for _, r := range e.s.otherRoots() {
		roots = append(roots, r)
	}
	for _, r := range roots {
		if dir == r || strings.HasPrefix(dir, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// runJobs writes files, uploadConcurrency units at a time. A unit is one group of small files
// fetched with a single batch-get when the storage offers it (files-api.md §5, D-137), or one file
// fetched chunk by chunk.
func (e *engine) runJobs(ctx context.Context, jobs []*dlJob) {
	sem := make(chan struct{}, e.s.opts.UploadConcurrency)
	var wg gosync.WaitGroup
	run := func(jobs []*dlJob, unit func()) {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			unit()
			e.arrived(len(jobs))
			for _, j := range jobs {
				e.isBack(j.it.path, j.err == nil)
			}
		}()
	}
	groups, single := e.batchJobs(jobs)
	alone := func(j *dlJob) { run([]*dlJob{j}, func() { j.st, j.err = e.download(ctx, j) }) }
	n := 0 // of them were cut in the middle, and go first: on a line that is cut again and again only they get further
	for i, j := range single {
		if e.hasBegun(j) {
			single[i], single[n] = single[n], j
			n++
		}
	}
	for _, j := range single[:n] {
		alone(j)
	}
	for _, g := range groups {
		run(g, func() { e.downloadGroup(ctx, g) })
	}
	for _, j := range single[n:] {
		alone(j)
	}
	wg.Wait()
}

// batchJobs splits jobs into the groups of small files that one batch-get answers and the jobs
// fetched by themselves: bigger files, symlinks, files with content read ahead, one in whose middle a
// group was cut, and every job when the storage has no batch read.
func (e *engine) batchJobs(jobs []*dlJob) (groups [][]*dlJob, single []*dlJob) {
	if _, ok := e.s.deps.Storage.(BlobBatchGetter); !ok {
		return nil, jobs
	}
	var small []*dlJob
	var chunks []contract.Chunk
	for _, j := range jobs {
		if j.data == nil && SmallFile(j.it.entry) && !e.hasBegun(j) {
			small = append(small, j)
			chunks = append(chunks, j.it.entry.Chunks[0])
		} else {
			single = append(single, j)
		}
	}
	for _, idx := range PlanBlobGroups(chunks) {
		g := make([]*dlJob, len(idx))
		for k, i := range idx {
			g[k] = small[i]
		}
		groups = append(groups, g)
	}
	return groups, single
}

// downloadGroup fetches the blobs of a group of small files in one batch-get and writes the files.
// A request that was cut fails the files that had not come whole, and an absent blob its files; they
// wait for the next retry like any failed download. The one that was cut in its middle comes by itself then.
func (e *engine) downloadGroup(ctx context.Context, group []*dlJob) {
	chunks := make([]contract.Chunk, len(group))
	all := make([]int, len(group))
	for i, j := range group {
		chunks[i], all[i] = j.it.entry.Chunks[0], i
	}
	blobs := map[string][]byte{}
	cctx, cancel := forContents(ctx)
	_, err := e.s.deps.Storage.(BlobBatchGetter).BatchGet(cctx, GroupHashes(chunks, all), func(sha string, data []byte) error {
		blobs[sha] = data
		e.downloaded.Add(int64(len(data)))
		return nil
	})
	cancel()
	for i, j := range group {
		data, ok := blobs[chunks[i].SHA256]
		switch {
		case !ok && err != nil:
			if j.err = err; detailString(errDetails(err), "sha256") == chunks[i].SHA256 {
				e.begun.Store(e.partOf(j.name), begunPiece{sha: chunks[i].SHA256})
			}
		case !ok:
			j.err = contract.NewError(contract.CodeNotFound, "blob "+chunks[i].SHA256+" is missing").
				WithDetails(map[string]any{"sha256": chunks[i].SHA256})
		case int64(len(data)) != chunks[i].Size:
			j.err = contract.NewError(contract.CodeDigestMismatch, "blob "+chunks[i].SHA256+" has the wrong size").
				WithDetails(map[string]any{"sha256": chunks[i].SHA256})
		default:
			j.data = data
			j.st, j.err = e.download(ctx, j)
			if !errors.Is(j.err, errLocalChanged) {
				j.data = nil // kept only for finishJobs to write a path that changed meanwhile
			}
		}
	}
}

// downloadWriter wraps the temp file a download writes into (a variable so tests can fill the disk).
var downloadWriter = func(w io.Writer) io.Writer { return w }

// makeLink makes a symlink in the space (a variable so tests can be a user who may not).
var makeLink = (*localFS).writeSymlink

// download writes a remote file through a temp file and a rename after re-checking the local
// path (state.md §5.4, §8.1).
func (e *engine) download(ctx context.Context, j *dlJob) (localStat, error) {
	if e.stopping() {
		return localStat{}, context.Canceled // one answer of the router brings up to blobBatchMaxCount files (D-1176)
	}
	en := j.it.entry
	if en.Size >= aloneBytes {
		e.mu.Lock()
		e.largeIn[j.it.path] = en.Size
		e.mu.Unlock()
		defer func() {
			e.mu.Lock()
			delete(e.largeIn, j.it.path)
			e.mu.Unlock()
		}()
	}
	mtime := en.MtimeMs
	if j.it.stood && !inGit(j.it.path) {
		mtime = j.mtime // a build tool or an editor does not see an older file that took the place of the one it knows (D-707)
	} else if gitObject(j.it.path) {
		mtime = 0 // the present time: git deletes an old object that no branch here names yet (pruned)
	}
	asExpected := func(cur localStat) error {
		if j.late != nil && j.late() {
			return errLocalChanged
		}
		if j.expect.Kind == kindNone {
			if cur.Kind != kindNone || !e.packedStill(j.it.path, j.packed) {
				return errLocalChanged
			}
			return nil
		}
		if !unchanged(cur, j.expect) || !e.fs.windows && cur.Kind == kindFile && cur.CtimeNs != j.expect.CtimeNs {
			return errLocalChanged
		}
		return nil
	}
	check := func(cur localStat) error {
		err := asExpected(cur)
		if err != nil || !j.it.keep || cur.Kind == kindNone {
			return err
		}
		if _, err := e.keptFiles.put(e.fs, j.name); err != nil { // the new version is whole by now, and what is here goes next
			return err
		}
		j.kept = true
		if cur, err = e.fs.lstat(j.name); err != nil {
			return err
		}
		return asExpected(cur)
	}
	if en.Kind == contract.EntrySymlink {
		st, err := makeLink(e.fs, j.name, en.Target, check)
		if !e.fs.windows || !errors.Is(err, syscall.EPERM) {
			return st, err
		}
		// Windows lets this user make no links: as git does there, a small file holds the target (D-425).
		j.small = true
		return e.fs.writeFile(j.name, false, mtime, func(w io.Writer) error {
			_, err := io.WriteString(w, en.Target)
			return err
		}, check)
	}
	if j.config != nil {
		unlock, err := e.lockGitConfig(j.name)
		if err != nil {
			return localStat{}, err
		}
		defer unlock()
	}
	if j.data == nil && (len(en.Chunks) > 1 || e.hasBegun(j)) {
		return e.downloadParts(ctx, j, mtime, check)
	}
	return e.fs.writeFile(j.name, en.Exec, mtime, func(w io.Writer) error {
		w = downloadWriter(w)
		if j.data != nil {
			_, err := w.Write(j.data)
			return err
		}
		return e.writeChunks(ctx, w, en.Chunks)
	}, check)
}

// writeChunks streams a file's chunks; GetBlob verifies each whole-blob read.
func (e *engine) writeChunks(ctx context.Context, w io.Writer, chunks []contract.Chunk) error {
	return copyChunks(ctx, e.s.deps.Storage, w, chunks, func(n int64) { e.downloaded.Add(n) })
}

func copyChunks(ctx context.Context, st contract.Storage, w io.Writer, chunks []contract.Chunk, got func(int64)) error {
	for _, c := range chunks {
		n, err := restOfPiece(ctx, st, w, c, nil)
		got(n)
		if err != nil {
			return err
		}
	}
	return nil
}

// ruleComputersOnly is a private name that the owner let sync (allow-secret, state.md §10.3), on a server.
const ruleComputersOnly = "computers_only"

// skipMessages are the unsafe_path messages of the rules under which a remote change is not
// written here beyond keepMessages (state.md §8.1).
var skipMessages = map[string]string{
	"disk_refused":          "the local disk refuses this name; the remote change was not materialized",
	"no_permission":         "this device may not write here (no permission, or a read-only disk); the remote change was not materialized",
	"blob_missing":          "a piece of this file is missing on the router; the file was not materialized",
	"write_failed":          "writing the remote change failed again and again; it was not materialized",
	contract.ResultLinkHere: "a link stands in the way of this name, and nothing is written through it. Rename the link to have the file here",
	contract.ResultFileHere: "a file has the name of a folder on the way to this one. Rename that file to have this one here",
	"in_use":                "another program is using this file, so the remote change was not written; it is tried again with every full rescan. Close that program to have it now",
	"disk_full":             "the disk is full; remote changes wait until there is room",
	"git_locked":            "git has a lock on this file, so the remote change waits. When no git command runs here, one that was killed left the lock behind: delete ",

	ruleBigFilesClosed: "big files do not work on this device now, and it can have this one; the remote change waits until they do",

	"symlink_unsupported": "this symlink cannot be made on Windows; it stays a symlink on your other devices",

	ruleOnlyGit: "git tracks this file, and Lunafold leaves it to git; `git restore` brings it",

	ruleComputersOnly: "the name says that this file can hold a key or a password, so it goes to your computers and to no server",

	"windows_char":       "Windows allows none of < > : \" | ? * in a name; this entry stays on your other devices",
	"windows_reserved":   "Windows keeps this name for a device, such as CON, AUX or COM1; this entry stays on your other devices",
	"windows_trailing":   "a name may not end in a dot or a space on Windows; this entry stays on your other devices",
	"windows_short_name": "Windows opens another entry of this folder by this name, its short name; this entry stays on your other devices",
}

// warnName warns that a Windows PC does not sync the entry at p for its name (D-423), or for a link that
// it cannot make (D-425).
func (e *engine) warnName(p, rule string) {
	e.warn(contract.WarnUnsafePath, p, skipMessages[rule], map[string]any{"path": p, "rule": rule})
}

// refuseName takes a remote change to a path that this Windows PC cannot hold, without a call on the
// disk and without its content (D-423): the record keeps the remote version with nothing local, so
// the missing file is never taken for a delete. at is the part of the path up to the name to blame:
// a folder is named once, not with every file in it.
func (e *engine) refuseName(it applyItem, at, rule string) {
	if r := e.recs[it.path]; r != nil && r.Version >= it.seq && !it.refetch && !e.signs() {
		return
	}
	if it.entry == nil {
		e.delRec(it.path)
		e.took(it)
		if at == it.path {
			e.clearWarn(contract.WarnUnsafePath, at)
		}
		return
	}
	r := &record{}
	r.setRemote(it.entry)
	e.setRec(it.path, r)
	if d := e.downRules.decide(it.path, it.isDir()); !d.excluded || e.rules.overrideEntry(d, it.entry.NeverSyncOverride) {
		e.warnName(at, rule)
	}
}

// diskRefused reports a write the local disk refuses: for good (EILSEQ: APFS does not assign a code
// point of the name; ENAMETOOLONG; rule disk_refused. A symlink's target that means another place on
// Windows, D-425; rule symlink_unsupported), or until the owner changes something
// (EACCES, EPERM, EROFS: a folder this user may not write, a read-only volume; rule no_permission,
// D-320). What another program holds is neither (errInUse, tryAgain). The remote change is not
// materialized, with warning unsafe_path {path, rule}, and full rescans retry it.
func (e *engine) diskRefused(p string, err error) bool {
	rule := ""
	switch {
	case errors.Is(err, syscall.EILSEQ), errors.Is(err, syscall.ENAMETOOLONG):
		rule = "disk_refused"
	case errors.Is(err, errLocalTarget):
		rule = "symlink_unsupported"
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EROFS):
		rule = "no_permission"
	default:
		return false
	}
	e.warn(contract.WarnUnsafePath, p, skipMessages[rule], map[string]any{"path": p, "rule": rule})
	return true
}

// endsRound reports whether a failed download speaks for the router or the link as a whole: the
// router is away, asks for time or has no budget left today (platform_quota_exceeded), or the
// request ran out of time. The round then ends, and its backoff or the router's retryAfterMs sets
// the time of the next one (D-320).
func endsRound(err error) bool {
	return contract.IsCode(err, contract.CodeUnavailable) || contract.IsCode(err, contract.CodeRateLimited) ||
		contract.IsCode(err, contract.CodePlatformQuotaExceeded) || errors.Is(err, context.DeadlineExceeded)
}

// noSpace reports a local write that failed because the disk (or the user's quota) is full.
func noSpace(err error) bool { return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) }

// noSpaceError is insufficient_storage for this space; on a machine it names machineSpaceMaxPercent,
// so the runner pauses the session with space_too_large (B1-21) instead of waiting for the stall timer.
func (e *engine) noSpaceError() error {
	details := map[string]any{"spaceId": e.ns}
	if !e.laptop() {
		details["limitName"] = "machineSpaceMaxPercent"
	}
	return contract.NewError(contract.CodeInsufficientStorage, "sync: no space left on the disk for "+e.ns).WithDetails(details)
}

// waitingForSpace is insufficient_storage while a remote version waits for room on the disk, nil
// otherwise. It is asked behind a round, when nothing is in hand: what waited can be deleted elsewhere by now, or be here already, and
// no file that comes after it has to be written for that (finishJobs).
func (e *engine) waitingForSpace() error {
	if e.pruneNoSpace(); len(e.noSpace) == 0 {
		return nil
	}
	return e.noSpaceError()
}

// pruneNoSpace forgets full-disk failures of paths that no longer wait to be written.
func (e *engine) pruneNoSpace() {
	for p := range e.noSpace {
		if _, waiting := e.deferred[p]; !waiting {
			delete(e.noSpace, p)
		}
	}
}

// finishJobs records written files. A path that changed during the download is decided again
// once (conflict copy, then write). What failed is sorted by what can end the failure (D-320):
//   - the router or the link (endsRound), or the caller gone: the file waits and the apply fails
//     with that error once every job is recorded, so nothing it took is forgotten;
//   - a full disk: the file waits for room (spaceHold). An apply that is not the feed's (the first
//     copy, a version fetched again) fails with insufficient_storage; a change from the feed holds
//     the applied position instead and its page is done;
//   - a name the disk refuses, a folder this device may not write: reported at once (unsafe_path)
//     and left to the full rescans, the applied position moves on;
//   - anything else (a chunk the router does not have, a read error of the disk): tried again
//     after a wait that doubles (tryLater), reported like the above after applyTriesMax failures.
//     A path already reported gets one try per rescan.
func (e *engine) finishJobs(ctx context.Context, jobs []*dlJob) error {
	var ended error
	full := false
	defer e.pruneNoSpace()
	again := func(j *dlJob) int {
		if errors.Is(j.err, errLocalChanged) {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(jobs, func(a, b *dlJob) int { return again(a) - again(b) }) // recorded first: a packed-refs that just came is not this device's own
	for _, j := range jobs {
		if ended == nil && again(j) == 1 {
			j2, err := e.prepare(ctx, j.it)
			if err != nil {
				return err
			}
			if j2 == nil {
				continue
			}
			j2.data, j2.mtime = j.data, j.mtime
			if j2.err = e.beforeGit(ctx, j2); j2.err == nil {
				j2.st, j2.err = e.download(ctx, j2)
			}
			j = j2
		}
		if j.err == nil || !noSpace(j.err) {
			delete(e.noSpace, j.it.path)
		}
		p := j.it.path
		if e.fs.leftAside(j.name) {
			e.markDirty(p)
		}
		if j.kept {
			e.noteReplaced(p)
		}
		switch {
		case j.err == nil:
			if j.config != nil {
				e.recordConfig(p, j.it.entry, j.config, j.st, j.name)
			} else {
				e.recordEntry(p, j.it.entry, j.st, j.name)
			}
			e.afterApply(ctx, j.it)
			if j.small {
				e.warnName(p, "symlink_unsupported")
			}
			if j.rules != nil {
				e.putRulesBack(j)
			}
		case e.unsafePath(p, j.err), errors.Is(j.err, fs.ErrPermission) && e.shutNow(p), e.diskRefused(p, j.err):
		case ctx.Err() != nil || e.stopping():
			e.deferItem(j.it)
			if ended == nil {
				ended = cmp.Or(ctx.Err(), context.Canceled)
			}
		case endsRound(j.err):
			e.deferItem(j.it)
			if ended == nil {
				ended = j.err
			}
		case errors.Is(j.err, errLocalChanged):
			e.deferItem(j.it) // the round ended before it was decided again: no failed try
		case noSpace(j.err):
			e.log.Warn("the disk is full", "path", p, "err", j.err)
			e.noSpace[p] = true
			e.deferItem(e.spaceHold(j.it))
			full = full || !j.it.block
		default:
			e.tryAgain(j.it, j.err)
		}
	}
	switch {
	case ended != nil:
		return ended
	case full:
		return e.noSpaceError()
	}
	return nil
}

// fetchMissing fetches the files that this device recorded as written while nothing was at their place: a build before
// D-608 did when their folder went away in the middle. A record without a local file is right only for what does not
// belong on this disk, and git says itself which of its refs is a file (packedAway). So whatever the router has is here, or waits by its
// name, a folder and a file of a .git too (wantingToo, D-1368). It also fetches what a rule kept out until now (record.Behind), and on a
// server with a list what came while a drive was away.
func (e *engine) fetchMissing(out *scanOut) {
	came := e.cameMeanwhile()
	var missing []string
	for p, r := range e.recs {
		if out.big[p] != nil || !out.covers(p) || !r.Behind && out.items[p] != nil || !e.wanting(p, r) && !e.wantingToo(out, p, r) && !came(p) {
			continue
		}
		// A laptop's own copy of a rule file holds for what it sends. What the new rules let in comes at once (state.md §10.1), also
		// when it came together with them.
		// And git's notes of a worktree count as left out while their file gitdir is not here (staysHere).
		if out.excludedAt(p) && !r.Behind {
			if len(e.meta.OwnRules) == 0 && p != joinPath(treeEntry(p), "gitdir") || r.Was != nil {
				continue
			}
			if st, err := e.lstatPath(p); err != nil || st.Kind != kindNone {
				continue // what is here is this computer's
			}
		}
		missing = append(missing, p)
	}
	for _, p := range missing {
		switch _, queued := e.refetch[p]; {
		case queued:
		case e.recs[p].Behind:
			e.refetch[p] = false // an older version of it lies here, and is known
		default:
			e.fetchAgain(p)
		}
	}
}

// wanting reports that file p, which this disk does not have, or has in an older version (record.Behind), belongs there and does not
// wait: nobody saw it here.
func (e *engine) wanting(p string, r *record) bool {
	return r.Kind != contract.EntryDir && !gitMeta(p) && baseOf(p) != ".git" && e.missingHere(p, r)
}

// missingHere is wanting for any path, but for what git says of its own.
func (e *engine) missingHere(p string, r *record) bool {
	if r.observed() && !r.Behind || !r.remote() || r.Data && e.handing || e.reviewHeld(p) || e.warned(contract.WarnUnsafePath, p) {
		return false
	}
	if _, waits := e.deferred[p]; waits {
		return false
	}
	if _, waits := e.stand.still[p]; waits {
		return false
	}
	if d := e.downRules.decide(p, r.Kind == contract.EntryDir); d.excluded && !e.rules.overrideEntry(d, r.NSO) {
		return false
	}
	_, rule := e.fs.refuses(p)
	return rule == "" // a Windows PC never writes that name, and warned of the folder perhaps (refuseName)
}

// wantingToo is wanting for a folder and for what git keeps in a .git beside its objects. It can be missing for a reason: the folder
// around it was deleted here, and that goes up first; git has the ref in its packed-refs; or a worktree is on another device only.
func (e *engine) wantingToo(out *scanOut, p string, r *record) bool {
	isDir := r.Kind == contract.EntryDir
	if !isDir && !gitMeta(p) && baseOf(p) != ".git" || isDir && e.handing || e.meta.Shut[p] || !e.missingHere(p, r) || e.neverLands(p) {
		return false
	}
	for a := parentOf(p); a != ""; a = parentOf(a) {
		if e.recs[a].observed() && out.items[a] == nil {
			if st, err := e.lstatPath(a); err != nil || st.Kind == kindNone {
				return false
			}
		}
	}
	if !gitMeta(p) {
		_, inner, in := gitDirOf(p)
		return !(in && inner != "") && !e.warned(contract.WarnGitdirOutsideSpace, p) // git makes the folders of its objects itself
	}
	if entry := treeEntry(p); entry != "" && !e.reftable(parentOf(parentOf(entry))) {
		where := joinPath(entry, "gitdir")
		if p != where {
			return e.recs[where].observed() // else it comes with that file (leadsAway)
		}
		t := e.trees.texts[entry]
		return t.data == nil || digestBytes(t.data).ContentID != r.ContentID || e.syncs(entry, t.data, false, e.downRules)
	}
	parts := e.gitParts(p)
	part := parts[len(parts)-1]
	if len(parts) == 1 {
		return !e.packedAway(p)
	}
	f, err := e.packedRefs(part) // of a submodule
	return err == nil && !slices.ContainsFunc(slices.Collect(maps.Keys(f.refs)), func(ref string) bool { return isUnder(joinPath(part, ref), p) })
}

// tryAgain has a change whose write failed with err wait for its next try, or after applyTriesMax of
// them reports it and leaves it to the full rescans.
func (e *engine) tryAgain(it applyItem, err error) {
	p := it.path
	e.log.Warn("applying a remote change", "path", p, "err", err)
	it = e.tryLater(it)
	if it.tries < applyTriesMax && !e.warned(contract.WarnUnsafePath, p) {
		e.deferItem(it)
		return
	}
	rule, lock := "write_failed", lockHeld(err)
	switch {
	case contract.IsCode(err, contract.CodeNotFound):
		rule = "blob_missing" // the router has no such chunk (404), also in a batch read
	case lock != "":
		rule = "git_locked"
	case errors.Is(err, errInUse):
		rule = "in_use"
	}
	e.warn(contract.WarnUnsafePath, p, skipMessages[rule]+lock, map[string]any{"path": p, "rule": rule})
	delete(e.gitNewer, p) // the deletes of git's objects do not wait for it any more (unsettled)
}

// keepOwnRule notes a laptop's own copy of a rule file before another principal's version it
// replaces it; uploads keep using it until `lunafold review` accepts the change (state.md §10.1).
// The caller saves it before that version is written. It is false when that file cannot be read now
// (localFS.unread): the other version waits, since a copy that says "no rules" would govern uploads
// until the review.
func (e *engine) keepOwnRule(it applyItem) bool {
	own, data, ok := e.ownNow(it.path)
	if !ok {
		return false
	}
	if len(data) > 0 && digestBytes(data).ContentID == own.Next {
		own.Here = own.Next
	}
	own.Next = ""
	if it.entry != nil {
		own.Next = it.entry.ContentID
	}
	e.setOwnRule(it.path, own)
	return true
}

// ownRuleLeaves notes a laptop's own copy of rule file p before the file becomes the conflict copy cp, and saves it: from then
// on nothing else says what the owner wrote, and this program may be killed before another version is there.
func (e *engine) ownRuleLeaves(p, cp string) error {
	st, err := e.lstatPath(p)
	if err != nil {
		return err
	}
	own, data, ok := e.ownNow(p)
	if !ok {
		return errInUse
	}
	if len(data) == 0 || !e.othersRule(p, own, data) {
		own.Lost = true
		if cp != "" {
			own.Copy, own.Ino, own.At = cp, st.Ino, e.clock().Now().UnixMilli()
		}
	}
	for _, it := range e.inHand { // precheck did not name another laptop's version (ruleWaits)
		if it.path == p && it.entry != nil && it.entry.ContentID != own.Next {
			own.Here, own.Next = own.Next, it.entry.ContentID
		}
	}
	e.setOwnRule(p, own)
	if e.persist(); e.metaDirty { // a full disk
		return errors.New("sync: the own copy of " + p + " could not be saved")
	}
	return nil
}

// ownNow is the laptop's own copy of rule file p, the one that is kept or a new one, and data what the file says. ok is false
// when that cannot be read now (localFS.unread).
func (e *engine) ownNow(p string) (own ownRule, data []byte, ok bool) {
	data, st, err := e.readRule(p)
	if e.fs.unread(err) {
		return own, nil, false
	}
	if own, ok = e.ownCopy(p); ok {
		return own, data, true
	}
	text := data
	if l, seen := e.ruleLooks[p]; len(text) == 0 { // a program is saving it
		if text = l.now; len(text) == 0 && e.recs[p] != nil {
			text = l.was
		}
		if err != nil && !seen {
			text = []byte(unknownRules) // as in steady
		}
	}
	return ownRule{Absent: st.Kind != kindFile && len(text) == 0, Data: string(text)}, data, true
}

func (e *engine) setOwnRule(p string, own ownRule) {
	if e.meta.OwnRules == nil {
		e.meta.OwnRules = map[string]ownRule{}
	}
	e.meta.OwnRules[p], e.metaDirty = own, true
}

// ruleLanded has the change it of a rule file, or its delete, count alone at once: it is whole, unlike what a program saves (steady).
// On a server with a list of projects a deleted one goes as slowly as before: its folder may go in the next commit, and then its text
// goes on counting for what git ignored there (leaveRulesOf).
func (e *engine) ruleLanded(it applyItem) {
	if it.entry == nil && e.mine() != nil {
		return
	}
	data, st, err := e.readRule(it.path)
	if err == nil && (it.entry == nil && st.Kind == kindNone || it.entry != nil && digestBytes(data).ContentID == it.entry.ContentID) {
		e.ruleLooks[it.path] = ruleLook{was: data, now: data, synced: data, st: st}
	}
}

// dropOwnRule ends the review of rule file p: what the disk holds is the laptop's own now.
func (e *engine) dropOwnRule(p string) {
	if own := e.meta.OwnRules[p]; own.More != "" { // it counts until the disk's stands still, like any version before
		l := e.ruleLooks[p]
		l.was = []byte(own.More)
		e.ruleLooks[p] = l
	}
	delete(e.meta.OwnRules, p)
	e.metaDirty = true
	e.dropReview(p)
}
