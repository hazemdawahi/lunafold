package sync

import (
	"cmp"
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What comes from the hub, checked (state.md §18.4 and §18.5). Every way in leads through useSigned: the feed, the index, one entry that
// is asked for, and what waited. The rules decide (signedrules.go), and what they let through lands as ever.

// signedIn is what an engine with a Book has more. Without one nothing here does anything.
type signedIn struct {
	book      contract.ChangeBook
	signed    signedRules
	stamps    *stampBook // nil: there is no Book
	keptFiles *keptFiles
	keeps     signedKeeps
	// onTop has what the hub needs there, of a file that goes up again: the hub shows less than this device knows. And againAt
	// when one went last: once in a full rescan interval. wentBack: when the hub went back in this interval, and that began anew.
	onTop    map[string]shownThere
	againAt  map[string]time.Time
	wentBack []time.Time
	askThen  map[string]bool // the hub is asked for these once what comes is here (recordEntry): it shows less than that, or nothing
	// passed are the changes that checked out in the apply that runs, each with its K: a record of one takes it (setRec).
	passed map[*contract.ChangeSigned]passing
	copyOf known                    // the version that setAside gives another name (copyFor)
	noted  map[string]bool          // the paths with a note; nil: not read yet
	listN  int64                    // the list that the notes were looked at with
	ahead  map[string]passedAhead   // what counts as taken and has not landed (signed_ahead.go); nil: not read yet
	ways   map[string][]passedAhead // those of ahead that know where their way begins, by path; nil: not looked for yet (shownFrom)
	lost   []contract.LostMachine   // the lost machines whose changes count until everything was looked at (signed_lost.go)
	// standsFor: this computer came in with the recovery code and has not signed again yet what they wrote (signLost). lostRest are the paths
	// that it left out then; nil: every change of a lost machine counts.
	standsFor bool
	lostRest  map[string]bool
	lower     bool // the hub named a lower number than this device had applied; the next pull asks (guarded by mu)
}

// shownThere is what the hub shows at a path where this device knows more.
type shownThere struct {
	base *contract.Base
	kind contract.EntryKind
}

// passing is a change that checked out: what this device knows of its path once it is here, and whether a server wrote it.
type passing struct {
	k        known
	ofServer bool
}

func newSignedIn(s *Syncer, ns string, private func(p string) bool) signedIn {
	if s.deps.Book == nil {
		return signedIn{}
	}
	in := signedIn{book: s.deps.Book, signed: signedRules{ns: ns, book: syncBook{s.deps.Book}, why: signedWhy, stays: private, server: s.deps.Role != contract.DeviceLaptop},
		stamps: newStamps(s.store, ns), keptFiles: newKeptFiles(s.deps.StateDir, s.deps.Role != contract.DeviceLaptop, s.deps.Clock),
		onTop: map[string]shownThere{}, againAt: map[string]time.Time{}, askThen: map[string]bool{}, passed: map[*contract.ChangeSigned]passing{}}
	in.stamps.counts = func(k known) bool { // a machine that left could else leave a number that nobody gets above (state.md §18.3)
		if k.Gone && s.deps.Role != contract.DeviceLaptop && serverThatLeft(s.deps.Book, k.By) {
			return false // a computer looks at the hub first and forgets it then (signAgain, forgetLeft)
		}
		return k.Stamp <= contract.StampClockMaxMs || slices.ContainsFunc(s.deps.Book.List().Machines, func(m contract.Machine) bool { return m.ID == k.By })
	}
	return in
}

func (s *signedIn) signs() bool { return s.stamps != nil }

// freshList asks the hub for newer lists and follows them. A hub that does not give them stops nothing: a change that names a higher one
// waits.
func (e *engine) freshList(ctx context.Context) error {
	if !e.signs() {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	err := e.book.Fresh(cctx)
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		e.log.Warn("asking for the list of machines", "err", err)
	}
	return e.followed()
}

// listsNow has the lists that this machine has followed before anything is read. It asks the hub at the start alone: after that a new one
// comes by itself, or a change names it (state.md §18.4, 3).
func (e *engine) listsNow(ctx context.Context) error {
	if e.listN == 0 {
		return e.freshList(ctx)
	}
	return e.followed()
}

// followed takes over what a newer list of this machine means here. A machine without a list takes nothing.
func (e *engine) followed() error {
	if !e.signs() {
		return nil
	}
	if e.book.Me() == "" {
		return contract.NewError(contract.CodeUnavailable, "sync: this machine is on no list of machines, so it takes and sends nothing")
	}
	if me := e.book.Me(); e.signed.server && !slices.ContainsFunc(e.book.List().Machines, func(m contract.Machine) bool { return m.ID == me && m.Files == contract.FilesAll }) {
		return contract.NewError(contract.CodeUnavailable, "sync: the list of machines gives this server no files, so it takes and sends nothing") // whatever the hub's welcome says
	}
	if e.listN != 0 && e.book.List().N != e.listN {
		if err := e.countWaiting(); err != nil {
			return err
		}
	}
	dropped, err := e.followLists()
	if err != nil {
		return err
	}
	if dropped { // what is here meets the hub as if for the first time (state.md §18.10)
		e.lookAnew()
		e.ahead, e.ways = nil, nil
		e.compareSoon()
	}
	if n := e.book.List().N; n != e.listN || dropped { // another list can have the same number
		if err := e.recoverIfAsked(); err != nil {
			return err
		}
		if err := e.lookForLost(); err != nil {
			return err
		}
		e.listN = n
		return e.lookAtNotes()
	}
	return nil
}

// unknownList reports whether one of items names a machine or a list that this machine does not know.
func (e *engine) unknownList(items []applyItem) bool {
	n, chain := e.listN, contract.ListChain(e.keeps.tip.Hash)
	for _, it := range items {
		if s := it.signedOf(); s != nil && !it.trusted {
			_, known := e.onList(s.By)
			_, lost := e.lostOne(s.By)
			if !known && !lost || s.List > n || s.List == n && s.Chain != chain {
				return true
			}
		}
	}
	return false
}

// lookAtNotes asks for the paths again where a change was not used: after a new list, a start and with each full rescan.
func (e *engine) lookAtNotes() error {
	if !e.signs() {
		return nil
	}
	if err := e.loadNoted(); err != nil {
		return err
	}
	for p := range e.noted {
		e.askFor(p)
	}
	more, err := e.stamps.moreNotes()
	if err != nil || len(more) == 0 {
		return err
	}
	e.lookAnew() // over the limit they are only counted, so nobody knows their paths
	return e.stamps.lookAgain()
}

func (e *engine) askFor(p string) {
	if _, queued := e.refetch[p]; !queued {
		e.refetch[p] = false
	}
}

// askBelow asks for all that this device knows to be in the folders of items that the hub lost: it is gone there with them.
func (e *engine) askBelow(items []applyItem) {
	lost, asked := map[string]bool{}, map[string]bool{}
	for _, it := range items {
		asked[it.path] = true
		if r := e.recs[it.path]; it.absent && r.remote() && r.Kind == contract.EntryDir {
			lost[it.path] = true
		}
	}
	if len(lost) == 0 {
		return
	}
	for q, r := range e.recs {
		if asked[q] || !r.remote() {
			continue
		}
		for d := parentOf(q); d != ""; d = parentOf(d) {
			if lost[d] {
				e.askFor(q)
				break
			}
		}
	}
}

func (e *engine) loadNoted() error {
	if e.noted != nil {
		return nil
	}
	notes, err := e.stamps.allNotes()
	if err != nil {
		return err
	}
	e.noted = map[string]bool{}
	for p := range notes {
		e.noted[p] = true
	}
	return nil
}

// signedOf is the signature that came with it.
func (it applyItem) signedOf() *contract.ChangeSigned {
	if it.entry != nil {
		return it.entry.Signed
	}
	return it.signed
}

func (it applyItem) incoming() incoming {
	return incoming{Path: it.path, Entry: it.entry, Signed: it.signedOf()}
}

// goneItems are the signed deletes that the index has.
func goneItems(gone []contract.SignedGone, seq int64) (items []applyItem) {
	for i := range gone {
		items = append(items, applyItem{seq: seq, path: gone[i].Path, op: contract.OpDelete, signed: &gone[i].Signed, now: true})
	}
	return items
}

// useSigned is the door. It gives back at most one change for each path, the one that lands now; what lands after it is in its then.
// An error: nothing of items may be used.
func (e *engine) useSigned(ctx context.Context, items []applyItem) ([]applyItem, error) {
	if !e.signs() || len(items) == 0 {
		return items, nil
	}
	if e.unknownList(items) {
		if err := e.freshList(ctx); err != nil {
			return nil, err
		}
	}
	if err := e.loadNoted(); err != nil {
		return nil, err
	}
	clear(e.passed)
	var use []applyItem
	var order []string
	at := map[string][]applyItem{}
	add := func(it applyItem) {
		then := it.then
		it.then = nil
		at[it.path] = append(append(at[it.path], it), then...)
	}
	for _, it := range items {
		if it.trusted {
			use = append(use, it)
			continue
		}
		if _, seen := at[it.path]; !seen {
			order = append(order, it.path)
			if old, waits := e.deferred[it.path]; waits && !old.trusted {
				add(old) // else it would be a step that nobody showed
			}
		}
		add(it)
	}
	for _, p := range order {
		it, lands, err := e.usePath(p, at[p])
		if err != nil {
			return nil, err
		}
		if lands {
			use = append(use, it)
		} else {
			delete(e.deferred, p)
		}
	}
	return use, nil
}

// usePath decides about one path by all its changes of this pull, the ones that waited first.
func (e *engine) usePath(p string, list []applyItem) (it applyItem, lands bool, err error) {
	k, err := e.stamps.at(p)
	if err != nil {
		return it, false, err
	}
	last := list[len(list)-1]
	if last.absent && isObject(p) && !e.recs[p].observed() {
		e.delRec(p) // neither side has it
		e.clearWarn(contract.WarnUnsafePath, p)
		return last, false, nil
	}
	if last.op == contract.OpDelete && isObject(p) && e.recs[p].remote() {
		var by checked
		if !last.absent {
			by = e.signed.check(last.incoming())
		}
		if last.absent || by.Why == "" && by.By.Kind == contract.KindServer { // nobody keeps the delete of an object: §12.2 looks first
			last.writer, last.leaves = by.By.ID, last.absent || e.laptop()
			return last, true, nil
		}
	}
	list = slices.DeleteFunc(list, func(it applyItem) bool { return it.absent })
	checks := make([]checked, len(list))
	old := map[*contract.ChangeSigned]bool{}
	for i, it := range list {
		if checks[i] = e.checkIn(it.incoming()); e.oldHalf(checks[i]) {
			checks[i].Why, old[checks[i].Signed] = reasonOlder, true
		}
	}
	sums := make([]string, len(checks))
	for i, c := range checks {
		if c.Signed != nil {
			sums[i] = sumOf(e.ns, c.entry(), *c.Signed)
			checks[i].From = e.shownFrom(list[i], c, sums[i], k)
		}
	}
	h, _ := e.hereAt(p, k, sums...) // what cannot be looked at now waits: what applies the change says why
	if r := e.recs[p]; last.op != contract.OpDelete && isObject(p) && h.Is == standsNone && !h.Lost && r.Version >= last.seq {
		return last, false, nil // deleted here since this device sent it, or took it: the next scan says so
	}
	if r := e.recs[p]; last.op != contract.OpDelete && h.Is == standsNone && k.is() && sums[len(sums)-1] == k.Sum && r.remote() && r.observed() && e.away(p, r.Local) {
		return last, false, nil // it is on a drive that is away: nothing takes its place
	}
	plan := e.signed.plan(h, checks, last.now)
	if n := len(checks); n > 0 {
		c, sum := checks[n-1], sums[n-1]
		r := e.recs[p]
		stood := r.remote() && r.observed() && !e.away(p, r.Local) // it was on this disk, at this place
		switch {
		case sum == "" || sum != k.Sum:
		case c.Why != "": // what this device took, of a machine that left the list since: a computer signs it again (state.md §18.8)
			plan.Send = plan.Send && h.Is != standsTaken
			plan.Not = slices.DeleteFunc(plan.Not, func(o checked) bool { return o.Signed == c.Signed })
		case len(plan.Steps) > 0 || c.Entry == nil:
		case h.Is == standsOwn && inGit(p) && last.force && !h.same(c.Entry): // lost against the git authority: it is put aside (gitLoser)
			plan.Steps = []step{{Do: deedLand, In: c}}
		case h.Is == standsOwn && !stood && !h.same(c.Entry): // in .git `behind` looks, and else both commits stay
			// That version was taken and is not on this disk: another folder than before, a rule kept it out, a program was quicker, a drive
			// came back. Nobody knows that what is here comes after it.
			plan.Steps = []step{{Do: deedBoth, In: c}}
		case h.Is == standsOwn && !stood && h.same(c.Entry), h.Is == standsTaken && r.Version != c.Entry.Version:
			plan.Steps = []step{{Do: deedKnow, In: c}}
		}
		if !last.now && (c.Why != "" && sum != k.Sum || c.Why == "" && c.K.Stamp < k.Stamp) {
			e.askFor(p) // what is there now?
		}
	}
	if n := len(plan.Steps); n > 0 && plan.Steps[n-1].Hidden && last.now && last.refetch && !last.force && e.stand.unread[p] {
		e.askFor(p) // the steps that are missing can still come with the pull of this round
		return last, false, nil
	}
	plan.Not = slices.DeleteFunc(plan.Not, func(c checked) bool { // its database says it, or the folder says whose it is
		return old[c.Signed] || c.Why == reasonNotAllowed && c.By.Kind == contract.KindComputer
	})
	n := len(checks)
	again := n > 0 && checks[n-1].Why == "" && checks[n-1].K.Stamp >= k.Stamp
	plan.Not = slices.DeleteFunc(plan.Not, func(c checked) bool { // somebody of the list stands for it by now, or went on from it
		return again && c.Why == reasonUnknownWriter && c.Signed.Stamp < checks[n-1].K.Stamp
	})
	e.noteNot(p, plan.Not, last.now || again)
	if plan.Send && h.Is == standsTaken && !e.private(p) && !e.isResult(p) && !e.fromWhoLeft(k, checks) {
		e.sendAgain(p, checks, plan.Base)
	}
	if plan.Send && !e.fromWhoLeft(k, checks) { // else a computer keeps that text first, and this device sends nothing over it
		e.lostResult(p, h, last.absent)
	}
	if plan.Send && h.Is == standsNone && k.Gone && len(plan.Steps) == 0 && last.entry != nil && !e.private(p) {
		e.deleteAgain(p, k, last.entry)
	}
	if last.absent && !plan.Send && h.Is == standsNone && !e.recs[p].observed() {
		e.delRec(p) // neither side has it
		e.clearWarn(contract.WarnUnsafePath, p)
	}
	var steps []applyItem
	next := 0 // the first change of list that belongs to no step so far
	for _, s := range plan.Steps {
		if r, en := e.recs[p], s.In.Entry; s.Do == deedKnow && h.Is == standsNone && en != nil && en.Kind == contract.EntryDir && r.remote() &&
			r.Version != en.Version && s.In.K.Sum != h.Sent {
			s.Do = deedLand // made anew by another machine: not the folder that was deleted here
		}
		if s.In.K.Sum != "" && s.In.K.Sum == h.Sent && e.sentCame(p, s.In.K, versionIn(list, s.In.Signed)) {
			continue
		}
		// A server deleted a protected file that it had seen, and what is here was changed since: the person is asked (state.md §10.4).
		asks := h.Is == standsOwn && h.seenBy(s.In) && e.recs[p].observed() && e.reviewable(e.runCtx, p, s.In.By.ID, s.In.Entry)
		if s.Do == deedStays && !asks {
			if _, err := e.stamps.take(p, s.In.K); err != nil {
				return it, false, err
			}
			e.dropStale(applyItem{path: p, seq: versionIn(list, s.In.Signed), writer: s.In.By.ID})
			e.staysHere2(p)
			continue
		}
		i := len(list) - 1 // the last one of the same: that of the feed holds the position, one that waited may not
		for list[i].signedOf() != s.In.Signed {
			i--
		}
		it := list[i]
		for ; next <= i; next++ {
			if step := list[next]; step.block && it.block {
				it.first = min(cmp.Or(it.first, it.seq), cmp.Or(step.first, step.seq))
			}
		}
		it.k, it.writer, it.ofServer = s.In.K, s.In.By.ID, s.OfServer
		it.keep, it.know, it.both, it.was = s.Keep || s.Do == deedLand && e.keepRules(p, s.In.By), s.Do == deedKnow, s.Do == deedBoth, s.Was
		it.force = it.force && !(it.now && e.reviewable(e.runCtx, p, it.writer, s.In.Entry)) // by the signature: fetchPaths has the hub's word for the writer
		it.hidden, it.from, it.now, it.end = s.Hidden, s.In.From, false, 0
		if s.In.K.Stamp < k.Stamp || last.absent {
			e.askThen[p] = true // it is sent on top of the delete that did not see it, or to the hub that lost it
		}
		it.keep = it.keep || it.both && it.was.is() && inGit(p) // git's files get no copy beside them: it lands (state.md §12.3)
		if it.entry != nil {
			it.entry = e.signerOn(it.entry, s.In.By)
			it.writer = it.entry.DeviceID
			it.entry.Data, it.entry.WasData = false, nil // the hub's word
		}
		e.passed[it.signedOf()] = passing{it.k, it.ofServer}
		steps = append(steps, it)
	}
	if len(steps) == 0 {
		return it, false, nil
	}
	it = steps[0]
	it.then = steps[1:]
	return it, true, nil
}

// lostResult notes that the hub does not have the result p any more that is here, or shows an older one; or, when it is gone there, the folder
// around results. No scan sends them: the next SendResults does, and until then nobody counts them as there.
func (e *engine) lostResult(p string, h here, gone bool) {
	r := e.recs[p]
	around := gone && r.remote() && !r.observed() && r.Kind == contract.EntryDir && h.Content.Kind == contract.EntryDir && e.upRules.decide(p, true).excluded
	if result := r.remote() && h.Is == standsTaken && e.isResult(p) && r.had(); !result && !around {
		return
	}
	n := *r
	if n.Version = 0; n.Got != nil {
		n.Got = &gotResult{St: n.Got.St}
	}
	e.setRec(p, &n)
}

// fromWhoLeft reports whether the last of checks is of a machine that left the list and whose files are not all signed again yet. Its text
// may be nowhere else: signAgain keeps it, and then this device's own goes over it (state.md §18.8). That is over when k, which stands for the
// path here, was made by one who had seen it. A server never signs again, and its own text can be the older one: it sends nothing over such
// an entry, a computer does (§18.5).
func (e *engine) fromWhoLeft(k known, checks []checked) bool {
	n := len(checks)
	if n == 0 || checks[n-1].Why != reasonUnknownWriter {
		return false
	}
	if !e.laptop() {
		return checks[n-1].Entry != nil
	}
	if k.wentOn(checks[n-1].Signed) {
		return false
	}
	left, _ := e.leftBy(checks[n-1].incoming) // with an error it says yes
	return left
}

// leftBy is stamps.leftBy. When nothing was to be signed again, and now something is, keepSigned looks at once, and not in an hour.
func (e *engine) leftBy(it incoming) (bool, error) {
	due, _ := e.stamps.againDue(e.nowMs())
	left, err := e.stamps.leftBy(it)
	if left && due == 0 {
		e.keeps.at = time.Time{}
	}
	return left, err
}

// versionIn is the version of the change of list with this signature.
func versionIn(list []applyItem, s *contract.ChangeSigned) int64 {
	for _, it := range list {
		if it.signedOf() == s {
			return it.seq
		}
	}
	return 0
}

// noteNot writes down what was not used, for `lunafold status` and for lookAtNotes. all: what is there now was looked at, so an old note
// is over.
func (e *engine) noteNot(p string, not []checked, all bool) {
	if n := len(not); n > 0 {
		c := not[n-1]
		note := notUsed{Reason: c.Why, Gone: c.Why == reasonOlder && e.recs[p] == nil, Delete: c.Entry == nil, Named: e.everSigned(c)}
		if c.Signed != nil {
			note.Stamp, note.By = c.Signed.Stamp, c.Signed.By
		}
		e.stamps.note(p, note)
		if len(e.noted) < contract.ChangeNotesMax {
			e.noted[p] = true
		}
	} else if all && e.noted[p] {
		e.stamps.unnote(p)
		delete(e.noted, p)
	}
}

// sendAgain has a file that did not change here go up again, on top of what the hub shows: it shows less than this device knows. The next
// scan does it. An ordinary file that the hub shows with another text gets a record of where that one stands: when somebody deletes the file
// before that scan, the delete goes up, and the old text does not stay at the hub.
func (e *engine) sendAgain(p string, shown []checked, base *contract.Base) {
	if e.reviewHeld(p) || !e.mayGoAgain(p) { // nothing goes up from there before the owner's answer, and takeBack reads the record
		return
	}
	var en *contract.Entry
	if n := len(shown); n > 0 {
		en = shown[n-1].Entry
	}
	if delete(e.onTop, p); base != nil {
		there := shownThere{base: base}
		if en != nil {
			there.kind = en.Kind
		}
		e.onTop[p] = there
	}
	db, _ := dbOf(p)
	if r := e.recs[p]; en != nil && en.Kind == contract.EntryFile && r != nil && r.Kind == en.Kind && !inGit(p) && !e.isDB(db) {
		// Only where that one stands. Its text was never here: once it counts after all, what is here is no edit of it (hereAt).
		st := noDisk(en.Kind)
		st.CtimeNs = r.Local.CtimeNs // a drive that goes before the next scan deletes nothing (away, lost)
		e.recordEntry(p, &contract.Entry{Path: p, Kind: en.Kind, Version: en.Version, DeviceID: r.Writer, BytesFrom: r.BytesFrom, NeverSyncOverride: r.NSO},
			st, e.localPath(p))
	} else {
		e.delRec(p)
	}
	if inGit(p) {
		e.refGoesAgain(p)
	}
	e.markDirty(p)
}

// mayGoAgain reports whether p goes up again now: once in a full rescan interval, whatever the hub shows.
func (e *engine) mayGoAgain(p string) bool {
	now := e.clock().Now()
	if at, was := e.againAt[p]; was && now.Before(at.Add(e.s.opts.FullRescanInterval)) {
		return false
	}
	e.againAt[p] = now
	return true
}

// deleteAgain has the delete k go up again on top of en, which the hub shows since it went back: a machine that was off has that text still.
// The record gets what no disk has, so the next scan finds the file missing. Only a computer does it for another computer: in its name the
// delete of a server would take a text away that nobody keeps first. In .git an old value stays (state.md §18.5).
func (e *engine) deleteAgain(p string, k known, en *contract.Entry) {
	db, part := dbOf(p)
	if k.By != e.book.Me() && !(e.laptop() && e.ofComputer(k.By)) || inGit(p) || en.Result || part != dbMain && e.isHere(db) || !e.mayGoAgain(p) {
		return
	}
	// Without its text, which counts no more: a new file with the same one is a change like any other (sendAgain).
	e.recordEntry(p, &contract.Entry{Path: p, Kind: en.Kind, Version: en.Version}, noDisk(en.Kind), e.localPath(p))
	e.markDirty(p)
}

// noDisk is what no disk has at a path of this kind, for the record of something that is to be sent again or deleted.
func noDisk(kind contract.EntryKind) localStat {
	switch kind {
	case contract.EntryDir:
		return localStat{Kind: kindDir}
	case contract.EntrySymlink:
		return localStat{Kind: kindSymlink}
	}
	return localStat{Kind: kindFile}
}

// inPlaceOf is the delete that goes before c, a change on top of what the hub shows: a folder takes the place of a file, or a file that of
// a folder, only through a delete, in a commit before that of c. Without it the hub would refuse c, and all that goes with it, each time.
func (e *engine) inPlaceOf(c change) []change {
	there, again := e.onTop[c.path]
	if !again || there.kind == "" || (there.kind == contract.EntryDir) == (c.kind == contract.EntryDir) {
		return nil
	}
	del := deleteChange(c.path, &record{Kind: there.kind}, phasePre)
	del.base, del.counted = there.base, 0
	return []change{del}
}

// staysHere2 has what is at p stay after a delete that does not count here: the next scan sends it as new, on top of that delete.
func (e *engine) staysHere2(p string) {
	e.delRec(p)
	e.markDirty(p)
	if db, part := dbOf(p); part <= dbWal {
		e.markDirty(db, walOf(db))
	}
}

// ofOther reports whether cur, which the disk opens at p, is known here under another name ("docs/a.md" for "Docs/a.md", on a disk that
// folds names). Taken for p's own it would go with the delete of that name, and the next scan would send that as a delete of p. gone: the name p
// was deleted, so what lies there under another one got that from somebody here, whether the hub knows it or not. Taken for p's own, a p that
// another device made meanwhile would never come here and never go at the hub, where nothing can take its place (state.md §5.3). No branch is
// renamed: inside of a .git it stays what it is.
func (e *engine) ofOther(p string, cur localStat, gone bool) (bool, error) {
	if e.diskFold() == contract.FoldNone || !e.foldWide && !cur.Mounted && cur.Kind == kindFile && e.fs.spelledSo(e.localPath(p)) {
		return false, nil
	}
	held, _, kind, _, err := e.diskName(p)
	if err != nil || kind == kindNone || held == p {
		return false, err
	}
	g, _, git := gitDirOf(p)
	return e.recs[held] != nil || gone && !(git && isUnder(held, g)), nil
}

// hereAt is what this device has at p, and knows of it. sums are those of the changes that come. With an error nothing can land there now
// either.
func (e *engine) hereAt(p string, k known, sums ...string) (h here, err error) {
	r := e.recs[p]
	h = here{Is: standsTaken, K: k, NoExec: e.fs.windows, Sent: e.sentSum(p, sums...)}
	if m, lost := e.lostOne(k.By); lost {
		h.Until = m.Until
	}
	if r != nil {
		h.Content, h.OfServer = r.content(), r.OfServer
	}
	cur, err := e.lstatPath(p)
	if err == nil && cur.Kind != kindNone && (!r.observed() || k.Gone && r.Local.Ino == 0) { // or the record is that of deleteAgain, which no file here has
		var other bool
		if other, err = e.ofOther(p, cur, k.Gone); other {
			cur = localStat{}
		}
	}
	switch {
	case err != nil:
		h.Lost = r == nil // what this device knows and never had here is tried, and that says why it cannot land
		return h, err
	case cur.Kind == kindNone:
		if id, packed := e.packedHere(p); packed && inGit(p) {
			h.Lost = r.remote() && !r.observed() // as below: the packed one is older (olderPacked)
			if r == nil || id != r.ContentID {
				h.Is, h.Content = standsOwn, whatItIs{Kind: contract.EntryFile, ID: id}
			}
			return h, nil
		}
		h.Is, h.Lost = standsNone, !r.observed() || e.away(p, r.Local) || e.lossAt(p)
		return h, nil
	case r.remote() && !r.Behind && e.asSynced(p, cur, r), e.isResult(p) && r.Got.is(cur):
		return h, nil
	}
	own := whatItIs{Kind: entryKindOf(cur.Kind)}
	switch cur.Kind {
	case kindFile:
		if cur.Size == 0 && (isObject(p) || inGit(p) && r.remote() && e.wantsText(p)) {
			h.Lost = true // a power cut took its text (state.md §12.3)
			return h, nil
		}
		if d, _, err := e.hashFile(e.localPath(p)); err == nil {
			own.ID, own.Exec = d.ContentID, cur.exec()
		}
	case kindSymlink:
		if t, err := e.fs.readlink(e.localPath(p)); err == nil {
			own.ID = contract.SymlinkContentID(t)
		}
	case kindDir:
	default:
		own = whatItIs{}
	}
	a, b := own, h.Content
	if h.NoExec {
		a.Exec, b.Exec = false, false
	}
	if !r.remote() || r.Behind || !r.observed() || a != b || own.ID == "" && own.Kind != contract.EntryDir {
		if r.remote() {
			h.Base = h.Content
			h.Lost = !r.observed() || r.Behind && unchanged(cur, r.Local) && a == b // fetchAgain, dropChanges: what the hub has takes this place again
		}
		h.Is, h.Content = standsOwn, own
	}
	return h, nil
}

// recordKnown takes a change whose result is here already. What is here was deleted or written again since this device sent it, when it
// is another one: the record gets what no disk has, so the next scan sends what is here on top.
func (e *engine) recordKnown(ctx context.Context, it applyItem, cur localStat, name string) {
	p, en, r := it.path, it.entry, e.recs[it.path]
	same := cur.Kind != kindNone && r != nil && r.ContentID == en.ContentID && r.Kind == en.Kind && (e.fs.windows || r.Exec == en.Exec) && e.asSynced(p, cur, r)
	if !same {
		same, _ = e.localMatches(name, cur, en)
	}
	if same || isObject(p) && cur.Kind == kindFile {
		e.recordEntry(p, en, cur, name)
		e.afterApply(ctx, it)
		return
	}
	was := noDisk(en.Kind)
	if cur.Kind == kindNone && r.observed() {
		was = r.Local
	}
	e.recordEntry(p, en, was, name)
	e.markDirty(p)
}

// isKnown reports whether en is the very change that this device took last there.
func (e *engine) isKnown(en *contract.Entry) bool {
	if !e.signs() {
		return true
	}
	k, err := e.stamps.at(en.Path)
	return err == nil && en.Signed != nil && (k.Sum == sumOf(e.ns, *en, *en.Signed) || isObject(en.Path))
}

// took moves K of a path up to it. A record of an entry does so by itself (takePassed).
func (e *engine) took(it applyItem) {
	if !e.signs() || it.trusted {
		return
	}
	if _, err := e.stamps.take(it.path, it.k); err != nil {
		e.log.Error("reading the sync database", "path", it.path, "err", err)
	}
}

// takePassed is took for the entry that a record of p was made from (setRemote). One that did not come through the door is this
// device's own, or says nothing of who wrote it.
func (e *engine) takePassed(p string, r *record) {
	if r.signed == nil || !e.signs() {
		r.signed = nil
		return
	}
	delete(e.onTop, p) // this entry counts: what was to go on top of the one shown before comes after nothing that is here now
	old := e.recs[p]
	r.Other = r.comes() && (r.signed.By != e.book.Me() || old != nil && old.Other && old.ContentID == r.ContentID)
	if c, ok := e.passed[r.signed]; ok {
		r.OfServer = c.ofServer
		e.took(applyItem{path: p, signedItem: signedItem{k: c.k}})
	} else {
		r.OfServer = r.signed.By == e.book.Me() && !e.laptop()
	}
	r.signed = nil
}

// hasIt reports whether what it brings was taken: by its record, or with a Book by K.
func (e *engine) hasIt(it applyItem) bool {
	if e.signs() && !it.trusted {
		k, err := e.stamps.at(it.path)
		return err == nil && it.k.is() && k.Sum == it.k.Sum && e.recs[it.path].remote()
	}
	r := e.recs[it.path]
	return r != nil && r.Version >= it.seq
}

// keepFirst puts what is at the names into kept/files before a change lands there that its writer did not make from it.
func (e *engine) keepFirst(names ...string) error {
	place, err := e.keptFiles.put(e.fs, names...)
	if err == nil && place != "" {
		e.noteReplaced(names...)
	}
	return err
}

// keepGone is keepFirst before the delete it. That of a machine that the person lost gets a line of its own, which names it.
func (e *engine) keepGone(it applyItem, names ...string) error {
	by := e.loadAhead()[it.k.Sum]
	if m, lost := e.lostOne(it.writer); lost {
		by = passedAhead{Name: m.Name, Until: m.Until}
	}
	if by.Until == 0 {
		return e.keepFirst(names...)
	}
	if _, err := e.keptFiles.put(e.fs, names...); err != nil {
		return err
	}
	now := e.clock().Now()
	seen, _, err := e.linesSeen(now)
	return errors.Join(err, e.stamps.emptied(now.UnixMilli(), seen, by.Name, it.path))
}

// copyFor makes the conflict copy of what is at the path of it. With it.was it is a version that other machines have too: it gets the
// name that they give it, and when the copy is there already nothing is written and what is here is replaced (stays).
func (e *engine) copyFor(it applyItem, cur localStat) (stays bool, err error) {
	if !it.was.is() || !e.asSynced(it.path, cur, e.recs[it.path]) {
		_, err = e.conflictCopyLocal(it.path)
		return false, err
	}
	e.copyOf = it.was
	defer func() { e.copyOf = known{} }()
	_, err = e.conflictCopyLocal(it.path)
	if err != nil {
		return false, err
	}
	st, err := e.lstatPath(it.path)
	return err == nil && st.Kind != kindNone, err
}

// signedCopy is the name for a conflict copy of the version k at p, and the name of its machine. here: the copy is there already.
func (e *engine) signedCopy(p string, k known) (cp, device string, here bool) {
	cur, err := e.lstatPath(p)
	cp, here = copyName(p, k, e.book.List(), func(q string) (is, same bool) {
		st, _ := e.lstatPath(q)
		if st.Kind == kindNone {
			return e.recs[q] != nil, false
		}
		return true, err == nil && e.sameText(e.localPath(p), e.localPath(q), cur.Kind) && st.Kind == cur.Kind && st.exec() == cur.exec()
	})
	return cp, e.listName(k.By), here
}

// onList is a machine of the list: whether it is a computer, and whether it is there at all.
func (e *engine) onList(id string) (computer, known bool) {
	for _, m := range e.book.List().Machines {
		if m.ID == id {
			return m.Kind == contract.KindComputer, true
		}
	}
	return false, false
}

// lookAnew has the whole index listed again, until that came to its end, also after a restart (relist).
func (e *engine) lookAnew() { e.meta.Anew, e.metaDirty, e.anews = true, true, e.anews+1 }

// hubWentBack takes the hub's lower number: its storage is an older one, or it lies. This device lists the index again and forgets
// nothing that it knows of a path (state.md §18.3).
func (e *engine) hubWentBack(seq int64) {
	e.log.Warn("the hub shows an older state than before; the index is listed again", "seq", seq, "was", e.feedPos)
	e.feedPos = seq
	e.mu.Lock()
	e.applied, e.known, e.head, e.feedSaid = min(e.applied, seq), min(e.known, seq), seq, seq
	e.mu.Unlock()
	e.meta.LastCommit, e.meta.Stays, e.meta.Last = min(e.meta.LastCommit, seq), nil, lastRecord{}
	e.lookAnew()
	for p, it := range e.deferred {
		it.block, it.refetch = false, true // the feed brings it no more
		e.deferred[p] = it
	}
	clear(e.gitNewer)
	clear(e.there) // that hub can lack the pieces that the one before had
	now := e.clock().Now()
	e.wentBack = slices.DeleteFunc(e.wentBack, func(at time.Time) bool { return !now.Before(at.Add(e.s.opts.FullRescanInterval)) })
	if len(e.wentBack) < contract.HubBackAgainMax { // else the hub lies, and this device would send one file without an end
		e.wentBack = append(e.wentBack, now)
		clear(e.againAt) // what went up again since is not there any more
	}
	e.compareSoon()
}

// indexNow is what the hub says of p now: its entry, or the signed delete of it. Nothing of it is checked.
func (e *engine) indexNow(ctx context.Context, p string) (*contract.Entry, *contract.SignedGone, error) {
	within := e.within()
	if e.notHere(p, true) {
		within = []string{p} // the .git file of a project that is to come (projectsOf)
	}
	page, err := e.hubIndex(ctx, contract.IndexOptions{Prefix: p, Limit: 1, Within: within})
	if err != nil {
		return nil, nil, err
	}
	if len(page.Entries) > 0 && page.Entries[0].Path == p {
		return &page.Entries[0], nil, nil
	}
	for i := range page.Gone {
		if page.Gone[i].Path == p {
			return nil, &page.Gone[i], nil
		}
	}
	return nil, nil, nil
}

// thenItems are the changes that come right after those of items that landed (signedItem.then). One that waits keeps its own; after one
// that was given up the hub is asked what it has now.
func (e *engine) thenItems(items []applyItem) (then []applyItem) {
	for _, it := range items {
		if _, waits := e.deferred[it.path]; waits || len(it.then) == 0 {
			continue
		}
		if !e.hasIt(it) {
			e.askFor(it.path)
			continue
		}
		next := it.then[0]
		next.then = it.then[1:]
		then = append(then, next)
	}
	return then
}

// oldHalf reports whether c is a -wal of an older pair than the database that is known here, whose writer had seen as much. Both halves go up
// together, so what the database says counts for it too, also when nothing is known of the -wal itself. Who deleted the database and made a
// new one here sends that over the pair, seen or not (unseen): its -wal alone would never fit.
func (e *engine) oldHalf(c checked) bool {
	db, part := dbOf(c.Path)
	if part != dbWal || c.Why != "" || c.Entry == nil || inGit(c.Path) {
		return false
	}
	k, err := e.stamps.at(db)
	return err == nil && c.K.Stamp < k.Stamp && (c.K.Stamp <= k.Saw || k.Gone && e.isHere(db))
}

// askHalf asks the hub for one half of a database, a file or its signed delete, and checks it. nil: nothing there counts. not: it shows an
// entry that does not count, or one that is older than what this device knows. db is K of the database that comes, which speaks for its -wal too:
// of the two halves here one can have a newer K than the other, when only the delete of the -wal found its hub empty (signedConflict).
func (e *engine) askHalf(ctx context.Context, p string, db known) (half *applyItem, not bool, err error) {
	en, gone, err := e.indexNow(ctx, p)
	if err != nil || en == nil && gone == nil {
		return nil, false, err
	}
	it := applyItem{path: p, op: contract.OpDelete, refetch: true}
	if en != nil {
		it.op, it.seq, it.entry = contract.OpPut, en.Version, en
	} else {
		it.signed = &gone.Signed
	}
	k, err := e.stamps.at(p)
	if err != nil {
		return nil, false, err
	}
	c := e.checkIn(it.incoming())
	beside := k.unseen(c) // neither saw the other: K stays
	if c.Why != "" || c.K.Stamp < k.Stamp && !beside && !belongs(db, c.K) || en != nil && en.Kind != contract.EntryFile || e.oldHalf(c) {
		return nil, en != nil && en.Kind == contract.EntryFile, nil
	}
	r := e.recs[p]
	same := en != nil && r.remote() && !r.OfServer && r.ContentID == en.ContentID // a server that signs a computer's text did not write it
	it.ofServer = c.By.Kind == contract.KindServer && !same
	sum := sumOf(e.ns, c.entry(), *c.Signed)
	c.From = e.shownFrom(it, c, sum, k)
	it.hidden, it.from = k.is() && here{K: k}.hidden(c), c.From
	it.k, it.writer, it.keep = c.K, c.By.ID, it.hidden || k.is() && it.ofServer && (r == nil || !r.OfServer)
	h, _ := e.hereAt(p, k, sum)
	if _, part := dbOf(p); beside && !k.Gone || part == dbWal && judge(h, c) == deedBoth { // rows that the writer of c never saw stay too, as in usePath
		if it.both = true; h.Is == standsTaken {
			it.was = k
		}
	}
	if it.keep || it.both {
		it.from = 0 // as in plan
	}
	if en != nil {
		it.entry = e.signerOn(en, c.By)
	}
	e.passed[it.signedOf()] = passing{it.k, it.ofServer}
	return &it, false, nil
}

// pairSigned is pair with a Book: a -wal belongs to a database when one machine wrote both with one stamp (state.md §18.11). false: there
// is nothing to write, or both wait because the hub does not have both halves of one version (pairOf). With a delete alone in s it is asked
// whether the -wal may go, and s.x is the database that stays, nil when there is none.
func (e *engine) pairSigned(ctx context.Context, s *dbSet) (whole bool, err error) {
	wal := walOf(s.db)
	kd, err := e.stamps.at(s.db)
	if err != nil {
		return false, err
	}
	kw, err := e.stamps.at(wal)
	if err != nil {
		return false, err
	}
	if rw := e.recs[wal]; rw != nil && rw.Kind != contract.EntryFile {
		kw = known{} // a folder with this name
	}
	var there walSeen
	if s.x == nil {
		lone := s.wal.op != contract.OpDelete && !e.isDB(s.db)
		if lone {
			if is, err := e.begins(ctx, s.wal.entry, walHeader); err != nil || !is {
				s.plain = err == nil // it is only named like one
				return false, err
			}
		}
		x, not, err := e.askHalf(ctx, s.db, known{})
		switch {
		case err != nil:
			return false, err
		case not || lone && x == nil || x == nil && kd.is() && !kd.Gone || x != nil && x.op == contract.OpDelete && x.k.Stamp < s.wal.k.Stamp:
			e.halfWaits(s.db, "your hub does not show the database that its -wal belongs to")
			return false, nil
		case x == nil || x.op == contract.OpDelete: // it stands alone there
			if s.wal.op == contract.OpDelete {
				return true, nil
			}
			e.leaveWal(s)
			return false, nil
		case !x.both && (x.k != kd || !e.recs[s.db].observed()): // it did not come through the door yet
			e.askBoth(s)
			return false, nil
		}
		s.x = x
	} else if s.wal == nil && (s.x.refetch || s.x.entry != nil && s.x.entry.Wal || e.comesLater(wal) || e.noted[wal] || kw.is() && !kw.Gone) {
		if s.wal, there.not, err = e.askHalf(ctx, wal, s.x.k); err != nil {
			return false, err
		}
		if s.asked = true; s.wal != nil {
			s.wal.force = s.x.force
		}
	}
	if s.wal != nil {
		there.k = s.wal.k
	}
	if s.wal != nil && s.wal.op != contract.OpDelete {
		again := *s.wal
		again.refetch = true // the database here goes, so its -wal is written also when it was before
		if e.precheck(ctx, again) {
			if s.wal = nil; e.deferred[wal].path != "" {
				e.deferItem(*s.x)
				return false, nil
			}
			return true, nil
		}
	}
	why, old := pairOf(s.x.k, kw, there), false
	switch x := s.x.entry; {
	case x == nil:
	case x.Wal && (s.wal == nil || s.wal.op == contract.OpDelete): // its writer says that it has one
		why = halfMissing
	case !x.Wal && (there.k.Gone || there.k.Stamp < s.x.k.Stamp): // it is whole alone, whatever lies beside it at the hub
		why, old = "", true
	}
	mine := s.x.k == kd // the hub has the version that is here: this device's next one ends the wait
	if s.wal == nil && e.downRules.decide(wal, false).excluded {
		why = "" // it has no place on this device
	}
	if why != "" {
		if s.plain = e.noDB(ctx, s); !s.plain {
			e.halfWaits(s.db, why)
			if w := e.dbs.waits[s.db]; mine {
				w.theirs = false
				e.setWait(s.db, w)
			}
		}
		return false, nil
	}
	e.halvesFit(s.db)
	if s.wal != nil && s.wal.op != contract.OpDelete && s.wal.entry.Size > 0 && !old {
		s.w = s.wal
	}
	return true, nil
}

// ruleHalf is the unsafe_path rule of a database of which the hub does not have both halves of one version.
const ruleHalf = "half"

// halfWaits has the database at db stay as it is here, with its -wal, and names it. What came is not kept: both halves are asked for again
// (askHalves), after a pause that grows up to the full rescan interval, and at once with a full rescan.
func (e *engine) halfWaits(db, why string) {
	now := e.clock().Now()
	w := e.dbs.waits[db]
	if !w.half {
		w = dbWait{since: now, theirs: true, half: true}
	}
	if w.asked = false; !now.Before(w.next) {
		w.tries++
		w.next = now.Add(e.retryWait(w.tries))
	}
	e.setWait(db, w)
	e.warn(contract.WarnUnsafePath, db, "this database waits, and nothing of it is changed here: "+why+". It goes on by itself when your hub has both files "+
		"of one version. If it does not, change something in it on the computer that used it last", map[string]any{"path": db, "rule": ruleHalf, "database": true})
}

// askHalves asks for both halves of the waiting database db when its pause is over. When they came and it does not wait again, it is over.
func (e *engine) askHalves(db string, now time.Time) {
	switch w := e.dbs.waits[db]; {
	case w.asked && !e.comesLater(db) && !e.comesLater(walOf(db)):
		e.halvesFit(db)
		e.markDirty(db, walOf(db)) // a change of this device waited too
	case !w.asked && (e.fullDue || !now.Before(w.next)):
		w.asked = true
		e.setWait(db, w)
		e.askBoth(&dbSet{db: db})
	}
}

// halvesFit ends the wait of halfWaits.
func (e *engine) halvesFit(db string) {
	if e.dbs.waits[db].half {
		e.dbWent(db)
	}
}

// noDB reports whether what comes in s is a file like any other that only has a neighbour named like a -wal.
func (e *engine) noDB(ctx context.Context, s *dbSet) bool {
	en := s.x.entry
	if en == nil || e.isDB(s.db) || en.Size == 0 || len(en.Chunks) == 0 {
		return false
	}
	if en.Size%dbPageMin != 0 {
		return true
	}
	is, err := e.begins(ctx, en, dbHeader)
	return err == nil && !is
}

// begins reports whether the file of en begins with head. Its first piece is read whole: nobody can check a part of one.
func (e *engine) begins(ctx context.Context, en *contract.Entry, head string) (bool, error) {
	if len(en.Chunks) == 0 {
		return false, nil
	}
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	rc, err := e.s.deps.Storage.GetBlob(cctx, en.Chunks[0].SHA256, nil)
	if err != nil {
		return false, err
	}
	defer rc.Close()
	piece, err := io.ReadAll(rc)
	return strings.HasPrefix(string(piece), head), err
}

// syncedSet reports whether the database at db and its -wal are here as they were synced.
func (e *engine) syncedSet(db string) bool {
	cur, err := e.lstatPath(db)
	w, errW := e.fs.lstat(walOf(e.localPath(db)))
	return err == nil && errW == nil && e.asSynced(db, cur, e.recs[db]) && e.asSynced(walOf(db), w, e.recs[walOf(db)])
}

// walThere reports whether the hub has a -wal of db as far as this device knows.
func (e *engine) walThere(db string) bool {
	rw := e.recs[walOf(db)]
	return rw.remote() && rw.Kind == contract.EntryFile
}

// leftWal is the -wal that the hub shows beside db although this device, which sends db without one, has no record of it: an old one, or one
// that does not count. It is deleted with this version, else nobody could use that. wait: not yet, since its rows may be nowhere else.
func (e *engine) leftWal(db string) (left *record, wait bool) {
	wal := walOf(db)
	en, _, err := e.indexNow(e.runCtx, wal)
	if err != nil {
		e.retryLater(db)
		return nil, true
	}
	if en == nil || en.Kind != contract.EntryFile {
		return nil, false
	}
	k, err := e.stamps.at(wal)
	kd, errD := e.stamps.at(db)
	c := e.checkIn(incoming{Path: wal, Entry: en, Signed: en.Signed})
	switch {
	case errD == nil && err == nil && c.Why == "" && c.K.Stamp < kd.Stamp: // of a version before the one here: whoever has its rows keeps both
	case err != nil || c.Why == reasonFormat || c.Why == reasonList:
		return nil, true // the next full scan sends it
	case c.Why == "" && c.K.Stamp > k.Stamp: // somebody wrote it since
		e.askBoth(&dbSet{db: db})
		return nil, true
	case !e.stamps.free[wal] && e.fromWhoLeft(k, []checked{c}):
		return nil, true // signAgain keeps it first, and has db go up then
	}
	return &record{Kind: en.Kind, Version: en.Version, Size: en.Size}, false
}

// absentItems are the paths of the records, and of the files that wait here to land, that the hub has neither as an entry nor as a signed delete.
func (e *engine) absentItems(seen map[string]bool, seq int64) (items []applyItem) {
	paths := map[string]bool{}
	for p, r := range e.recs {
		paths[p] = r.remote()
	}
	for p, it := range e.deferred {
		paths[p] = paths[p] || !it.trusted && it.op != contract.OpDelete
	}
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		if paths[p] && !seen[p] {
			items = append(items, applyItem{seq: seq, path: p, op: contract.OpDelete, absent: true, now: true})
		}
	}
	return items
}
