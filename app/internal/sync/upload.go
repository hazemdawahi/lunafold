package sync

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// maxCommitRounds bounds how often one batch is re-sent after its errors were handled.
const maxCommitRounds = 8

// busyFileSync is busyFileSyncMs (a variable so tests can shorten it).
var busyFileSync = contract.BusyFileSyncMs * time.Millisecond

// errNoWelcome: commits wait for the router's welcome (device name, clock, space flags).
var errNoWelcome = contract.NewError(contract.CodeUnavailable, "sync: waiting for the router connection")

// scanAndUpload scans (everything, or the directories of the dirty paths) and commits what changed.
func (e *engine) scanAndUpload(ctx context.Context, full bool, dirty []string, kind stepKind) error {
	if full {
		e.scans++
	}
	out, err := e.scan(ctx, full, dirty)
	if err != nil {
		return err
	}
	if e.shifted() {
		e.fullDue = true
		return errRootMissing
	}
	switch empty := e.suddenlyEmpty(out); {
	case empty && e.mine() != nil:
		return e.fillAgain()
	case empty && out.full:
		e.rootIssue = "empty"
		return errRootMissing
	}
	if again, err := e.beside(ctx, out); err != nil {
		return err
	} else if again {
		return e.scanAndUpload(ctx, true, nil, kind)
	}
	e.settleLeft(out)
	unsaid := e.giveRoom(ctx, out)
	e.holdBack(out)
	e.noteTooLarge(out)
	e.noteWaiting(out, dirty)
	if full {
		if !e.quiet { // the big files have a look of each hour (data-moves.md §9)
			e.scanned()
		}
		e.fetchMissing(out)
	}
	if err := e.learnBig(ctx, out); err != nil {
		return err
	}
	e.databaseParts(out)
	e.readNotes(ctx, out)
	changes := e.diff(out)
	if !out.full {
		for _, c := range changes {
			if isRuleFile(c.path) {
				e.rulesChanged()
				return e.scanAndUpload(ctx, true, nil, kind)
			}
		}
	}
	e.goesAgain(changes)
	changes, cameBack, err := e.stillGone(ctx, out, changes)
	if err != nil {
		return err
	}
	e.noteUnsent(out, changes)
	e.noteOwed(out, changes)
	e.cameBack(cameBack, kind)
	e.syncOwnerLocks(ctx, out)
	back := e.takeBack(ctx, out)
	if err = e.upload(ctx, e.takeFirst(out, changes), kind); errors.Is(err, errNameTaken) {
		return e.scanAndUpload(ctx, true, nil, kind)
	} else if err == nil {
		e.adoptLate(out)
		err = cmp.Or(back, unsaid)
	}
	for dir := range e.unreadRules {
		if st, err := e.lstatPath(dir); err == nil && st.Kind != kindDir {
			delete(e.unreadRules, dir) // gone, and its files are deletes
		}
	}
	e.endWarnings()
	if full {
		if err == nil {
			e.dropFormer()
		}
		had := false
		for _, r := range e.recs {
			if r.observed() && r.Kind != contract.EntryDir {
				had = true
				break
			}
		}
		if had != e.meta.HadFiles {
			e.meta.HadFiles, e.metaDirty = had, true
		}
	}
	if err == nil {
		e.trimUsed(false)
	}
	return err
}

// noteWaiting starts what waits (pending, left, busy) anew where out looked: with the files that changed while it read
// them. What it did not look at waits on, and so does what the watcher named (dirty) in a folder that out leaves alone.
func (e *engine) noteWaiting(out *scanOut, dirty []string) {
	e.pending = slices.DeleteFunc(e.pending, func(c change) bool { return out.covers(c.path) })
	e.behindNew = true
	for _, waits := range []map[string]bool{e.left, e.busy} {
		maps.DeleteFunc(waits, func(p string, _ bool) bool { return out.covers(p) })
	}
	for _, name := range dirty {
		if p := nfc(name); underAny(p, out.alone) {
			e.left[p] = true
		}
	}
	for p, it := range out.items {
		if it.unstable && !it.held && !it.denied() { // a held one waits on its own (holdBack)
			e.left[p] = true
		}
	}
}

func (c change) contentID() string {
	if c.kind == contract.EntrySymlink {
		return contract.SymlinkContentID(c.target)
	}
	return c.digest.ContentID
}

// contract converts a change to its wire form.
func (c change) contract() contract.Change {
	mtime := c.st.MtimeNs / 1e6
	switch c.op {
	case contract.OpPut:
		var ch contract.Change
		if c.kind == contract.EntrySymlink {
			ch = contract.PutSymlink(c.path, c.base, c.target, mtime)
		} else {
			ch = contract.PutFile(c.path, c.base, c.digest.Chunks, c.digest.CRC32, mtime, c.st.exec())
		}
		ch.ConflictOf, ch.NeverSyncOverride, ch.FromData, ch.BytesFrom, ch.Result, ch.Cut = c.conflictOf, c.override, c.fromData, c.bytesFrom, c.result, c.cut
		return ch
	case contract.OpMkdir:
		ch := contract.Mkdir(c.path, c.base, mtime)
		ch.FromData = c.fromData
		if c.movedFrom.path != "" {
			ch.MovedFrom, ch.MovedFromVersion, ch.SeenSeq = c.movedFrom.path, &c.movedFrom.version, c.seen
		}
		return ch
	}
	if c.recursive && c.seen != nil {
		return contract.DeleteSeen(c.path, c.base, *c.seen)
	}
	return contract.Delete(c.path, c.base, c.recursive)
}

// upload commits changes, and then the first copies.
func (e *engine) upload(ctx context.Context, changes []change, kind stepKind) error {
	if err := e.uploadNow(ctx, changes, kind); err != nil {
		return err
	}
	return e.sendFirst(ctx, kind)
}

// uploadNow commits changes that do not wait: filters what must wait, applies the client-side guard, then commits
// phase by phase in batches of at most commitMaxChanges and commitBodyMaxBytes.
func (e *engine) uploadNow(ctx context.Context, changes []change, kind stepKind) error {
	if len(e.wentUp) > contract.CommitMaxChanges { // else they stay: a release looks at each of them again (wrote)
		maps.DeleteFunc(e.wentUp, func(_ string, at time.Time) bool { return e.clock().Now().Sub(at) >= busyFileSync })
	}
	ready, waiting := e.filter(changes, kind)
	e.putBack(waiting...)
	ready, guard, err := e.guardedChanges(ready)
	if err != nil {
		e.putBack(ready...)
		return err
	}
	if len(ready) == 0 {
		return nil
	}
	if !e.welcomed() {
		e.putBack(ready...)
		e.welcomeScan = true
		return errNoWelcome
	}
	e.forceGuard = false
	e.movePuts = e.movedTo(ready)
	defer func() { e.movePuts = nil }()
	groups := e.plan(ready, guard)
	if e.metaDirty && namesMove(ready) {
		e.persist() // a new project whose bare folder goes up now is still one after a kill (noteInside)
	}
	e.saySigned()
	e.publish() // before the first byte moves
	looked := map[string]int{}
	for i := range groups {
		err := e.lastLook(ctx, groups[i:], looked)
		if err != nil {
			e.putBack(groups[i].changes...)
		} else {
			err = e.commitBatch(ctx, groups[i].changes, groups[i].guard, kind)
		}
		if err != nil {
			for _, rest := range groups[i+1:] {
				e.putBack(rest.changes...)
			}
			return err
		}
	}
	if len(e.frees) > 0 {
		e.letGo(ctx)
	}
	return nil
}

// refusal is a local version the router refused (never_synced_path, invalid_path, protected_path):
// it is not sent again until it changes, and stays reported as invalid_name. by is the entry whose name differs from this one in
// capitals alone (case_conflict), inside a .git or of what keeps its name here (ruleTwin): as long as it is there, no change of this
// one goes, nor of what is below it.
type refusal struct {
	st   localStat
	rule string
	by   string
}

// refusedAt is the refusal of p, which is st on this disk.
func (e *engine) refusedAt(p string, st localStat) (refusal, bool) {
	if len(e.refused) == 0 {
		return refusal{}, false
	}
	if rf, ok := e.refused[p]; ok && (rf.st == st || e.recs[rf.by] != nil) {
		return rf, true
	}
	for dir := parentOf(p); dir != ""; dir = parentOf(dir) {
		if rf := e.refused[dir]; rf.by != "" && (rf.rule != ruleTwin || e.recs[rf.by] != nil) {
			return rf, true
		}
	}
	return refusal{}, false
}

// freePlace ends the refusals for the entry p, which is gone at the router.
func (e *engine) freePlace(p string) {
	for q, rf := range e.refused {
		if rf.by == p {
			delete(e.refused, q)
			e.markDirty(q)
			if rf.rule == ruleTwin {
				e.shut[q] = true // nobody took what changed in it
			}
		}
	}
}

// refuseIt has the change c wait for the end of rf. Of refs whose names differ in capitals alone the person hears the branch, once: a folder of
// refs, or the log of one, says nothing beside it.
func (e *engine) refuseIt(c change, rf refusal) {
	e.hold(c.path)
	e.paid(c.path)
	if rf.rule == ruleTwin { // the folder is named, and not each file in it
		p := c.path
		for p != "" && e.refused[p] != rf {
			p = parentOf(p)
		}
		e.warnTwin(e.localPath(p), e.localPath(rf.by), "the router has an entry with the same name, and what is new in this one does not sync")
		e.oneName[e.localPath(p)] = true
		return
	}
	if rf.by != "" && c.op == contract.OpPut {
		if err := e.keepRefused(c.path); err != nil {
			e.log.Warn("naming the commit of a ref whose name another one has", "path", c.path, "err", err)
			e.retryLater(c.path)
		}
	}
	p, details := c.path, map[string]any{"rule": rf.rule}
	if rf.by != "" {
		if _, inner := e.repoPath(strings.Replace(rf.by, "/logs/refs/", "/refs/", 1)); strings.HasPrefix(inner, "refs/") {
			if c.op == contract.OpMkdir {
				return
			}
			p, rf.by = strings.Replace(p, "/logs/refs/", "/refs/", 1), strings.Replace(rf.by, "/logs/refs/", "/refs/", 1)
		}
		details["existing"] = rf.by
	}
	details["path"] = p
	e.warn(contract.WarnInvalidName, p, "the router refused this path", details)
}

// staysTwin leaves p here under its name, which is that of existing on the other devices. It cannot get another one, since something in it
// has to stay on this device (keptLocal). So no change of batch below it goes, nor a later one, until existing is gone (state.md §5.3).
func (e *engine) staysTwin(p, existing string, batch []change) {
	st, _ := e.lstatPath(p)
	e.refused[p], e.pullForced = refusal{st: st, rule: ruleTwin, by: existing}, true
	e.dropWarn(contract.WarnUnsafePath, p) // setAside says that a change waits to come here, and none does
	for _, c := range batch {
		if isUnder(c.path, p) {
			e.refuseIt(c, e.refused[p])
		}
	}
}

// filter splits changes into those to commit now and those that wait: held by a guard, blocked
// by a lock, or in a .git whose index.lock exists. A flush turns a lock-blocked put into a conflict
// copy (CR-16). A settings file that secretsOK keeps here is in neither: it may stay for good.
func (e *engine) filter(changes []change, kind stepKind) (ready, waiting []change) {
	gitLocked := map[string]bool{}
	unread, err := e.unreadable()
	if err != nil {
		e.log.Error("reading what waits for an update", "err", err)
		return nil, changes
	}
	for _, c := range e.wholeSets(changes) {
		if e.waitsStill(c) {
			waiting = append(waiting, c)
			continue
		}
		if len(unread) > 0 && overUnread(unread, c) {
			e.hold(c.path)
			waiting = append(waiting, c)
			continue
		}
		if len(e.tooLarge) > 0 && e.tooLargeAt(c.path) {
			e.hold(c.path)
			e.paid(c.path) // the warning of the file names it, and it may stay for good
			continue
		}
		// A directory delete waits for the held deletes below it (dir_not_empty would restore them).
		if e.heldByGuard(c.path) || (c.op == contract.OpDelete && e.guardHeldBelow(c.path)) {
			e.hold(c.path)
			waiting = append(waiting, c)
			continue
		}
		if rf, ok := e.refusedAt(c.path, c.st); ok && rf.rule != ruleNoCommit && rf.rule != ruleLeftOut { // these are asked again (afterItsCommit)
			e.refuseIt(c, rf)
			continue
		}
		if kind == stepBackground && e.tooBusy(c) {
			e.busy[c.path] = true
			e.busyAt = e.clock().Now().Add(e.s.opts.FileSyncDebounce)
			continue
		}
		if e.blockedBy(c.path, c.recursive) != nil {
			// .git files wait instead: no conflict copies inside .git (state.md §12.3).
			if kind == stepFlush && c.op == contract.OpPut && !inGit(c.path) && !e.isStill(c.path) {
				e.flushConflictCopy(c)
				continue
			}
			waiting = append(waiting, c)
			continue
		}
		if gitMeta(c.path) {
			g := e.lockedRepo(c.path)
			locked, ok := gitLocked[g]
			if !ok {
				locked = e.indexLocked(g)
				gitLocked[g] = locked
				if locked {
					e.noteGitWait(g)
				}
			}
			if locked {
				waiting = append(waiting, c)
				e.retryLater(c.path)
				continue
			}
			if e.emptied(c) {
				e.sent(c.path) // without text there is nothing to lose
				e.paid(c.path)
				continue
			}
		}
		if c.op == contract.OpPut && c.kind == contract.EntryFile && !e.secretsOK(c) {
			if !e.left[c.path] { // else it only changed since the scan
				e.hold(c.path)
				e.paid(c.path) // a warning names it, and it may stay for good
			}
			continue
		}
		ready = append(ready, c)
	}
	for g, locked := range gitLocked {
		if !locked {
			e.gitUnlocked(g)
		}
	}
	return e.unparted(ready, waiting)
}

// tooBusy reports a file that is still being written and went up less than busyFileSyncMs ago: it waits for a later
// round (state.md §4.1). Never one of git's, nor one that says what may go up or what an agent may do.
func (e *engine) tooBusy(c change) bool {
	if c.op != contract.OpPut || c.kind != contract.EntryFile || c.since() == 0 || inGit(c.path) || isRuleFile(c.path) || e.rulesFile(c.path) {
		return false
	}
	now := e.clock().Now()
	up, ok := e.wentUp[c.path]
	return ok && now.Sub(up) < busyFileSync && now.Sub(time.Unix(0, c.st.MtimeNs)) < e.s.opts.FileSyncDebounce
}

// secretsOK looks at a file that may hold a secret before it goes up (mayLeave). Other bytes than the ones
// that were looked at do not leave: reread looks at those that changed since. A file that a Windows PC cannot
// read for this waits: what it holds is not known (D-424).
func (e *engine) secretsOK(c change) bool {
	settings := e.agentSettings(c.path)
	if !settings && e.keyScanner(c.path) == nil {
		return true
	}
	data, err := e.fs.readFile(c.name, 4*maxRuleBytes)
	if e.fs.unread(err) {
		e.left[c.path] = true
		e.movedOn(c)
		e.retryLater(c.path) // nobody tells when it is free
		return false
	}
	if !e.mayLeave(c, data) {
		return false
	}
	if settings && digestBytes(data).ContentID != c.digest.ContentID {
		e.leave(c) // saved since the scan hashed it: looked at again
		return false
	}
	return true
}

// mayLeave applies state.md §10.3 to the bytes data of c: Claude settings files that hold a secret are not
// uploaded (settings_contains_secret), nor those that do not parse; hits in .mcp.json, the settings of the other agents and
// git configuration are reported and synced.
func (e *engine) mayLeave(c change, data []byte) bool {
	if e.agentSettings(c.path) {
		keys, whole := settingsSecretKeys(data)
		e.clearPathWarns(contract.WarnSettingsContainsSecret, c.path)
		for _, k := range keys {
			e.warn(contract.WarnSettingsContainsSecret, c.path+"\x00"+k,
				c.path+" holds a secret-looking value and is not synced", map[string]any{"path": c.path, "keyPath": k})
		}
		if !whole && e.clock().Now().Sub(time.Unix(0, c.st.MtimeNs)) >= e.s.opts.FileSyncDebounce { // nobody is saving it
			e.warn(contract.WarnInvalidName, c.path, c.path+" is not valid JSON and is not synced",
				map[string]any{"path": c.path, "rule": "invalid_json"})
		}
		if len(keys) > 0 {
			e.holdSecret(c.path)
		}
		if !whole || len(keys) > 0 {
			return false
		}
	}
	if scan := e.keyScanner(c.path); scan != nil {
		e.nameKeys(c.path, scan(data))
	}
	return true
}

// keyScanner is projectSecretScanner for each spelling of p; nil: no file that is looked through.
func (e *engine) keyScanner(p string) func([]byte) []string {
	for _, n := range e.fileNames(p) {
		if scan := projectSecretScanner(n); scan != nil {
			return scan
		}
	}
	return nil
}

// nameKeys says which keys are in the file p, which goes along with them.
func (e *engine) nameKeys(p string, keys []string) {
	e.clearPathWarns(contract.WarnProjectFileSecret, p)
	for _, k := range keys {
		e.warn(contract.WarnProjectFileSecret, p+"\x00"+k, "a project file contains a secret-looking value", map[string]any{"path": p, "keyPath": k})
	}
}

// sayKeys keeps what nameKeys said right: nothing about a file that is gone, that is ignored by now, or that another device wrote since.
// The warnings end with this program, so its first look at everything names the keys again in what this device sent before.
func (e *engine) sayKeys(out *scanOut) {
	me := e.deviceID()
	if out.peek || me == "" {
		return
	}
	mine := func(p string) bool {
		it, r := out.items[p], e.recs[p]
		return it != nil && !(r.remote() && r.Writer != me && r.has(it))
	}
	for _, k := range e.warnedKeys(contract.WarnProjectFileSecret) {
		if p, _, _ := strings.Cut(k, "\x00"); out.covers(p) && !mine(p) {
			e.clearPathWarns(contract.WarnProjectFileSecret, p)
		}
	}
	if !out.full || e.saidKeys {
		return
	}
	e.saidKeys = true
	for p, it := range out.items {
		if r := e.recs[p]; r.remote() && r.Kind == contract.EntryFile && mine(p) && r.has(it) {
			if scan := e.keyScanner(p); scan != nil {
				if data, err := e.fs.readFile(e.localPath(p), 4*maxRuleBytes); err == nil {
					e.nameKeys(p, scan(data))
				}
			}
		}
	}
}

// settings are the current deployment settings with the defaults filled in.
func (e *engine) settings() contract.Settings {
	var s contract.Settings
	if e.s.deps.Settings != nil {
		s = e.s.deps.Settings()
	} else if w, ok := e.s.id.welcomeSettings(); ok {
		s = w
	}
	if s.MassDeleteMinFiles <= 0 {
		s.MassDeleteMinFiles = contract.MassDeleteMinFiles
	}
	if s.MassDeletePercent <= 0 {
		s.MassDeletePercent = contract.MassDeletePercent
	}
	return s
}

// needGuard applies the client-side threshold (state.md §9, D-85): the file and symlink deletes of
// this batch outside .git (a delete paired with a put of the same content is a move, CR-35) plus
// this device's deletes within massDeleteWindowMs, against max(massDeleteMinFiles,
// massDeletePercent of the files outside .git).
func (e *engine) needGuard(changes []change) bool {
	n := e.guardDeletes(changes, putIDs(changes))
	if n == 0 {
		return false
	}
	if e.forceGuard {
		return true
	}
	now := e.s.id.now().UnixMilli()
	var sum int64
	kept := e.meta.DeleteMarks[:0]
	for _, m := range e.meta.DeleteMarks {
		if m.At > now-contract.MassDeleteWindowMs {
			kept = append(kept, m)
			sum += m.Count
		}
	}
	e.meta.DeleteMarks = kept
	tracked := e.tracked()
	if e.mine() != nil { // a server with a list has only some of them; the router's number has those in a .git too
		tracked = max(tracked, e.s.id.trackedFiles(e.ns))
	}
	s := e.settings()
	threshold := max(s.MassDeleteMinFiles, (s.MassDeletePercent*tracked+99)/100)
	return n+sum > threshold
}

// putIDs are the content ids the puts among changes upload.
func putIDs(changes []change) map[string]bool {
	puts := map[string]bool{}
	for _, c := range changes {
		if c.op == contract.OpPut {
			puts[c.contentID()] = true
		}
	}
	return puts
}

// guardDeletes counts the file and symlink deletes among changes outside .git that count toward
// the guard (state.md §9): a delete of content that puts uploads is a move (CR-35), and the files
// below a recursive delete count one by one. The records must still hold the deleted paths.
func (e *engine) guardDeletes(changes []change, puts map[string]bool) int64 {
	var n int64
	for _, c := range changes {
		if c.op != contract.OpDelete || c.counted == 0 || e.keeps.said[c.path] {
			continue
		}
		if !c.recursive {
			if r := e.recs[c.path]; r != nil && puts[r.ContentID] {
				continue
			}
			n += c.counted
			continue
		}
		for q, r := range e.recs {
			if isUnder(q, c.path) && r.Kind != contract.EntryDir && !inGit(q) && !puts[r.ContentID] {
				n++
			}
		}
	}
	return n
}

type commitGroup struct {
	changes []change
	guard   bool
}

// plan orders changes into commits: during a Flush with first paths, their changes before the
// rest (CR-7), and the folders that moved before both; each part phases in order; within a commit
// deletes deepest first, then directories shallow first, then puts (sortChanges). Guarded deletes
// go in commits of their own so the rest of the batch is not held.
func (e *engine) plan(ready []change, guard bool) []commitGroup {
	var guarded []string
	for _, c := range ready {
		if guard && c.op == contract.OpDelete && c.counted > 0 {
			guarded = append(guarded, c.path)
		}
	}
	var first, rest []change
	for _, c := range ready {
		switch {
		case c.op != contract.OpDelete && underAny(c.path, guarded),
			c.op == contract.OpDelete && c.counted == 0 && aboveAny(c.path, guarded):
			// Puts under a guarded delete, and directory deletes above one, wait for the decision.
			e.hold(c.path)
			e.putBack(c)
		case e.flushFirst(c.path), len(e.first) > 0 && c.turn < 0:
			first = append(first, c)
		default:
			rest = append(rest, c)
		}
	}
	return append(phaseGroups(first, guard), phaseGroups(rest, guard)...)
}

// cleanFirstPaths turns Flush's first paths into namespace paths; "" (the whole space) and
// paths outside the space are dropped.
func cleanFirstPaths(first []string) []string {
	var out []string
	for _, p := range first {
		p = path.Clean(p)
		if p == "." || p == ".." || strings.HasPrefix(p, "../") || validRel(p) != nil {
			continue
		}
		out = append(out, nfc(p))
	}
	return out
}

// flushFirst reports whether a change at p goes in the first commits of a Flush: at or under a
// first path, or an ancestor of one (its mkdir or kind change must not wait). A first path inside
// a .git directory takes the whole .git directory along, so objects still precede refs (§12.3), and
// one of a database takes both files along.
func (e *engine) flushFirst(p string) bool {
	if len(e.first) == 0 {
		return false
	}
	ci := e.s.id.caseInsensitive(e.ns)
	if p = e.dbFor(p); ci {
		p = fold(p)
	}
	gp, _, inGitDir := gitDirOf(p)
	for _, f := range e.first {
		if f = e.dbFor(f); ci {
			f = fold(f)
		}
		if isUnder(p, f) || isUnder(f, p) {
			return true
		}
		if g, _, ok := gitDirOf(f); ok && inGitDir && g == gp {
			return true
		}
	}
	return false
}

// phaseGroups cuts one ordered part of a plan into commits, phase by phase.
func phaseGroups(list []change, guard bool) []commitGroup {
	byPhase := make([][]change, phaseCount)
	for _, c := range list {
		byPhase[c.phase] = append(byPhase[c.phase], c)
	}
	var groups []commitGroup
	for _, list := range byPhase {
		if len(list) == 0 {
			continue
		}
		var held, free []change
		for _, c := range list {
			if guard && c.op == contract.OpDelete && c.counted > 0 {
				held = append(held, c)
			} else {
				free = append(free, c)
			}
		}
		for _, part := range []struct {
			list  []change
			guard bool
		}{{held, true}, {free, false}} {
			sortChanges(part.list)
			for _, b := range splitBatches(part.list) {
				groups = append(groups, commitGroup{changes: b, guard: part.guard})
			}
		}
	}
	return groups
}

func underAny(p string, roots []string) bool {
	for _, r := range roots {
		if isUnder(p, r) {
			return true
		}
	}
	return false
}

// aboveAny reports whether one of paths is strictly below p.
func aboveAny(p string, paths []string) bool {
	for _, q := range paths {
		if q != p && isUnder(q, p) {
			return true
		}
	}
	return false
}

// sortChanges sorts the changes of a phase: by their turn (nameMoved), then deletes, directories, puts. A deleted repository
// loses its HEAD and its config after all that lies beside them: a branch that is there without them is work that this device
// had not seen (repoStays on the others), and one commit may not hold them all. A folder loses its rule files after the other files in it:
// else another device could not tell, while the rest is on its way, whether somebody deleted only them, and would send what they leave out
// there (leaveRules).
func sortChanges(list []change) {
	rank := func(c change) int {
		switch c.op {
		case contract.OpDelete:
			return 0
		case contract.OpMkdir:
			return 1
		}
		return 2
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.turn != b.turn {
			return a.turn < b.turn
		}
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		da, db := strings.Count(a.path, "/"), strings.Count(b.path, "/")
		late := func(p string) bool { return gitCore(p) || isRuleFile(p) && !inGit(p) }
		switch ca, cb := late(a.path), late(b.path); {
		case a.op == contract.OpDelete && da != db:
			return da > db
		case a.op == contract.OpDelete && ca != cb:
			return cb
		case a.op == contract.OpMkdir && da != db:
			return da < db
		}
		return a.path < b.path
	})
}

// commitOverheadBytes covers the request fields besides the changes.
const commitOverheadBytes = 4096

// splitBatches cuts the ordered changes into commits. When one does not hold them all, the folders
// that moved go in one of their own: the router may hold a commit with deletes for the owner
// (state.md §9), and what names a move must not wait with it.
func splitBatches(list []change) [][]change {
	out := cutBatches(list)
	if n := firstTurns(list); len(out) > 1 && n > 0 {
		out = append(cutBatches(list[:n]), cutBatches(list[n:])...)
	}
	return out
}

// firstTurns counts the changes ahead of the others in an ordered list; 0 when there are no others.
func firstTurns(list []change) int {
	return max(slices.IndexFunc(list, func(c change) bool { return c.turn >= 0 }), 0)
}

// cutBatches cuts the ordered changes into commits under commitMaxChanges, commitBodyMaxBytes and
// commitMaxAffectedEntries, and at commitContentMaxBytes of file content (a larger file goes alone).
// Nothing of a commit is stored before all of it is uploaded, and the router keeps a chunk that no
// commit named for gcGraceDays only (state.md §2.2): an upload of weeks goes in commits of hours.
func cutBatches(list []change) [][]change {
	var out [][]change
	var cur []change
	size, affected, content := commitOverheadBytes, 0, int64(0)
	weigh := func(c change) (n, a int, bytes int64) {
		b, _ := contract.Marshal(c.contract())
		return len(b) + 1, c.affectedEntries(), c.digest.Size
	}
	list = together(list)
	for i, c := range list {
		n, a, bytes := weigh(c)
		all, allA, allBytes, count := n, a, bytes, 1
		if pairAt(list, i+1) { // the -wal of a database goes with it (state.md §8.3)
			n, a, bytes := weigh(list[i+1])
			all, allA, allBytes, count = all+n, allA+a, allBytes+bytes, 2
		}
		if len(cur) > 0 && !pairAt(list, i) && (len(cur)+count > contract.CommitMaxChanges || size+all > contract.CommitBodyMaxBytes ||
			affected+allA > contract.CommitMaxAffectedEntries || content+allBytes > contract.CommitContentMaxBytes) {
			out = append(out, cur)
			cur, size, affected, content = nil, commitOverheadBytes, 0, 0
		}
		cur = append(cur, c)
		size += n
		affected += a
		content += bytes
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// commitBatch uploads the missing blobs and commits one batch, handling the errors that name a
// path and re-sending the rest under a new idempotency key (CR-39).
func (e *engine) commitBatch(ctx context.Context, batch []change, guard bool, kind stepKind) error {
	batch = e.stillIncluded(batch)
	var last error
	least := math.MaxInt // changes that were left after a change was taken out: fewer each time, so this ends whatever comes back into batch
	for round := 0; len(batch) > 0; round++ {
		if round == maxCommitRounds {
			rest := e.withoutStuck(batch, last)
			if len(rest) < min(len(batch), least) {
				batch, round, least = rest, -1, len(rest)
				continue
			}
			e.log.Warn("a commit kept failing", "err", last, "first", batch[0].path, "changes", len(batch))
			e.putBack(rest...)
			err := contract.NewError(contract.CodeInternal, "sync: a commit kept failing after its errors were handled")
			err.Retryable = false // no resend after the backoff: the next local change or rescan tries again
			e.refuse(err, batch)
			return err
		}
		var err error
		if batch, err = e.sendBlobs(ctx, batch); err != nil {
			if rest := e.withoutBig(batch, err); len(rest) < len(batch) {
				batch = rest
				continue
			}
			e.putBack(batch...)
			e.refuse(err, batch)
			return err
		}
		if batch = e.withItsRefs(e.notOpened(ctx, e.withItsBranch(ctx, e.afterItsCommit(e.stillIncluded(batch))))); len(batch) == 0 {
			return nil
		}
		if e.leaseLostPending(batch) {
			e.putBack(batch...)
			return errLeaseLostPending
		}
		batch = e.eachPath(batch)
		res, err := e.commit(ctx, batch, guard)
		if err == nil {
			e.committed(batch, res)
			if namesMove(batch) {
				e.persist() // the round can go on for minutes: killed in it, this device still knows where they are now
			}
			e.publish()
			return nil
		}
		if half := halfOf(batch); contract.IsCode(err, contract.CodeTooLarge) && half > 0 {
			if err := e.commitBatch(ctx, batch[:half], guard, kind); err != nil {
				e.putBack(batch[half:]...)
				return err
			}
			batch = batch[half:]
			continue
		}
		last = err
		n, still := len(e.pending), e.stillCount()
		next, ferr := e.commitFailed(ctx, batch, err, kind)
		if e.stillCount() > still || contract.IsCode(err, contract.CodeDirNotEmpty) && len(next) < len(batch) {
			round-- // a name that waits for a command from now on is no failed try of the others, nor is a folder that is not empty: the hub names one of them
		}
		e.settled(batch, slices.Concat(e.pending[n:], next))
		if ferr != nil {
			e.putBack(next...)
			e.refuse(ferr, next)
			return ferr
		}
		batch = next
	}
	return nil
}

// withoutStuck takes the changes out of batch whose refusal (err) came again and again: only they wait for the next scan, with what
// is below them, which would bring a folder back into the commit (onePathEach). One that is no conflict is named in the status (hubRefused).
// Of two names in other capitals on a disk that folds them all waits (refusedByWord).
func (e *engine) withoutStuck(batch []change, err error) []change {
	stuck, conflict := map[string]bool{}, contract.IsCode(err, contract.CodeConflict)
	if conflict {
		for _, ci := range conflictItems(err) {
			stuck[ci.Path] = true
		}
	} else if !contract.IsCode(err, contract.CodeCaseConflict) || e.diskFold() == contract.FoldNone {
		stuck[detailString(errDetails(err), "path")] = true
	}
	return slices.DeleteFunc(slices.Clone(batch), func(c change) bool {
		waits := false
		for p := c.path; p != "" && !waits; p = parentOf(p) {
			waits = stuck[p]
		}
		if waits {
			e.log.Warn("the hub refuses a change again and again, so it waits", "path", c.path, "op", c.op, "err", err)
			if conflict || !e.signs() {
				e.putBack(c)
			} else {
				e.hubRefused(err, c)
			}
		}
		return waits
	})
}

// stillIncluded drops the puts that the rules keep here by now: a round may hash and upload for hours, and
// the owner may have saved a rule file since its scan, or its scan may not have seen that one changed
// (state.md §10.1). What waits for a file that another program holds is left out too, on a Windows PC: while
// an object of a repository cannot go up, only its other objects do, as a branch must not name what the other
// devices lack, and git may have packed into it what it deleted (D-424). The delete of a file that is back by now is left out as well.
func (e *engine) stillIncluded(batch []change) []change {
	e.upRules.reset()
	e.listed = map[string]folderNames{}
	defer func() { e.listed = nil }()
	batch = e.withoutLeft(e.withoutAlone(e.leaveKept(e.withoutStill(batch))))
	waits := map[string]bool{}
	for p := range e.inUse {
		if g, inner, _ := gitDirOf(p); strings.Contains("/"+inner, "/objects/") { // a submodule has its own
			waits[g] = true
		}
	}
	return e.wholeStill(slices.DeleteFunc(slices.Clone(batch), func(c change) bool {
		if g, _, _ := gitDirOf(c.path); waits[g] && (c.op == contract.OpDelete || gitMeta(c.path)) {
			if e.heldUp[c.path] = c.op != contract.OpDelete; !e.heldUp[c.path] {
				e.paid(c.path) // it goes with the file that is held, which counts
			}
			return true
		}
		if e.backAgain(c) {
			e.movedOn(c)
			e.markDirty(c.path)
			e.putBackHere[c.path] = true
			return true
		}
		if c.op == contract.OpDelete && !e.fs.windows {
			return false
		}
		if c.op == contract.OpDelete {
			d := e.upRules.decide(c.path, c.kind == contract.EntryDir)
			return d.excluded && e.rulesUnread(parentOf(c.path)) // whether the owner keeps it here is not known now
		}
		stays := e.staysNow(c)
		if stays {
			e.paid(c.path)
		}
		return stays
	}))
}

// staysNow reports whether the rules, as upRules read them last, keep the put c on this device.
func (e *engine) staysNow(c change) bool {
	if c.result {
		e.resultRules.reset()
		return e.resultRule(c.path, false) != ""
	}
	d, r := e.upRules.decide(c.path, c.kind == contract.EntryDir), e.recs[c.path]
	return d.excluded && !(r != nil && e.rules.overrideEntry(d, r.NSO))
}

func (e *engine) commit(ctx context.Context, batch []change, guard bool) (contract.CommitResult, error) {
	e.nameWriters(batch)
	done, err := e.mayName(ctx, batch)
	if err != nil {
		return contract.CommitResult{}, err
	}
	defer done()
	changes := make([]contract.Change, len(batch))
	for i, c := range batch {
		changes[i] = c.contract()
	}
	auto := !e.signs() // a folder that the router makes has no signature
	opts := &contract.CommitOptions{AutoParents: &auto}
	if guard {
		opts.ClientGuard = contract.Some(contract.ClientGuard{Reason: "batch_threshold"})
	}
	req := contract.CommitRequest{Changes: changes, Options: opts}
	if m := batch[0].message; m != "" {
		req.Message = &m
	}
	// The same changes sent again before the pull read anything newer are the same logical commit:
	// they keep the key (state.md §4.1), so a router that applied the lost attempt answers with its
	// stored result. Once the pull moved on (it may have brought that commit, and a later one over
	// the same paths), its stored result can be stale: the same changes are a new commit.
	b, _ := contract.Marshal(req)
	var before []int64
	if e.signs() {
		if err := tooLargeSigned(len(batch), len(b)); err != nil {
			return contract.CommitResult{}, err
		}
		if before, err = e.stampsOf(batch); err != nil {
			return contract.CommitResult{}, err
		}
		b = fmt.Append(b, before)
	}
	body := contract.SHA256Hex(b)
	req.IdempotencyKey = contract.NewULID(e.s.id.now())
	again := e.unsure.body == body && e.unsure.feedPos == e.feedPos
	if again {
		req.IdempotencyKey = e.unsure.key
	}
	if e.signs() {
		if again { // the same bytes, with the signatures that they had
			req.Changes = e.unsure.changes
			for i, c := range e.unsure.batch {
				batch[i].k = c.k
			}
		} else if err := e.signBatch(batch, &req, before); err != nil {
			return contract.CommitResult{}, err
		}
		e.noteSending(batch)
	}
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	was := e.lastNumber()
	if again {
		was = 0 // the hub may answer with the number that it gave the first time
	}
	res, err := e.s.deps.Storage.Commit(cctx, e.ns, req)
	switch {
	case e.retryable(err):
		e.unsure = sentCommit{key: req.IdempotencyKey, body: body, feedPos: e.feedPos, batch: slices.Clone(batch), changes: req.Changes}
		e.pullForced = true // the feed knows what became of it, and is read before the next commit (D-703)
		return res, err
	case e.unsure.body == body:
		e.unsure = sentCommit{}
	}
	if err != nil && e.signs() {
		e.notStored(batch)
	} else if e.signs() {
		e.noteOwnRecord(req.Changes, res, was)
	}
	return res, err
}

// sentCommit is a commit request: its idempotency key, the hash of the rest of its body, the feed
// position it was sent at, and its changes, also as they were sent.
type sentCommit struct {
	key, body string
	feedPos   int64
	batch     []change
	changes   []contract.Change
}

func namesMove(batch []change) bool {
	return slices.ContainsFunc(batch, func(c change) bool { return c.movedFrom.path != "" })
}

// answered takes in the commit whose answer was lost (unsure) when the feed shows it. A device that
// does not know its own commit would bring back what moved on here since it was sent: a folder that
// has yet another name by now would be there twice, and the copy would have its project (§17.2). And
// it would delete a folder that has its old name again.
func (e *engine) answered(rec contract.ChangeRecord) {
	if rec.DeviceID != e.deviceID() || rec.Seq <= e.meta.LastCommit {
		return
	}
	at := map[string]*contract.Entry{}
	for _, it := range rec.Items {
		at[it.Path] = it.Entry
	}
	var made []change
	res := contract.CommitResult{Seq: rec.Seq}
	for _, c := range e.unsure.batch {
		if c.op == contract.OpDelete {
			continue
		}
		en := at[c.path]
		if en == nil || en.Kind != c.kind || en.ContentID != c.contentID() {
			return // another commit
		}
		made, res.Results = append(made, c), append(res.Results, contract.CommitResultItem{Entry: en})
	}
	if len(made) == 0 {
		return
	}
	for p, en := range at {
		if en == nil {
			e.delRec(p) // it was gone from here then, and what is there by now came later
		}
	}
	e.committed(made, res)
	e.unsure = sentCommit{}
}

// committed records a successful commit: new versions, the local stats they were made from, and
// this device's deletes for the guard window (the moves of the upload round left out, as
// needGuard leaves them out).
func (e *engine) committed(batch []change, res contract.CommitResult) {
	counted := e.guardDeletes(batch, e.movePuts)
	self := e.deviceID()
	whole := true // nothing of the commit is still to come from the router
	for i, c := range batch {
		e.paid(c.path)
		if whole = whole && c.keeps == "" && !(i < len(res.Results) && res.Results[i].Kept != nil); c.keeps != "" {
			if c.conflictOf != nil { // else it is a folder around it (onePathEach)
				e.warnBranch(c.path, c.conflictOf.Path, c.conflictOf.DeviceName)
			}
			continue // the pull brings it, once its objects are here
		}
		var en *contract.Entry
		if i < len(res.Results) {
			en = res.Results[i].Entry
		}
		version := res.Seq
		if e.signs() {
			if en != nil { // of all that the answer says only the number counts: this device knows what it sent
				version, en = en.Version, nil
			}
			e.tookOwn(c)
		}
		switch c.op {
		case contract.OpDelete:
			switch {
			case i < len(res.Results) && res.Results[i].Kept != nil && !e.signs():
				e.deleteKept(c.path, res.Results[i].Kept)
			case c.recursive:
				e.delTree(c.path)
				e.clearPathWarns(contract.WarnDeleteKept, c.path)
			default:
				e.delRec(c.path)
				e.clearPathWarns(contract.WarnDeleteKept, c.path)
			}
		default:
			r := &record{Local: c.st, Mark: c.mark}
			if c.name != c.path {
				r.LocalName = c.name
			}
			if en != nil {
				r.setRemote(en)
				r.NSO = r.NSO || c.override
			} else {
				r.Kind, r.Version, r.ContentID, r.Exec, r.Target, r.Writer = c.kind, version, c.contentID(), c.st.exec(), c.target, self
				r.Size, r.NSO, r.BytesFrom = c.digest.Size, c.override, c.bytesFrom
				if e.signs() && !e.laptop() { // a server that only changes the mode of a computer's text did not write it
					was := e.recs[c.path]
					r.OfServer = !was.remote() || was.OfServer || was.ContentID != c.contentID()
				}
				switch {
				case c.kind == contract.EntryDir:
					r.ContentID, r.Size, r.Exec = "", 0, false
				case c.kind == contract.EntrySymlink && e.signs(): // the answer is not asked for it
					r.Size, r.Exec = int64(len(c.target)), false
				}
			}
			if c.result { // git ignores it, so it is none of the files that the scans compare
				r.Local, r.Result, r.Got = localStat{}, true, &gotResult{V: r.Version, St: c.st}
			} else if c.kind == contract.EntryDir && e.upRules.decide(c.path, true).excluded { // nor is the folder that it lies in (eachPath)
				r.Local = localStat{}
			}
			e.setRec(c.path, r)
			e.sentBack(c)
			e.sent(c.path)
			if c.kind == contract.EntryFile {
				e.wentUp[c.path] = e.clock().Now()
			}
		}
		delete(e.meta.ConflictOf, c.path)
		delete(e.meta.HalfDBs, e.dbFor(c.path)) // the router has the one here
		delete(e.meta.BesideDBs, e.dbFor(c.path))
		delete(e.refused, c.path)
		delete(e.urgentLater, c.path) // what it waited for is over
		delete(e.stand.later, c.path)
		if isRuleFile(c.path) {
			if own, kept := e.meta.OwnRules[c.path]; kept && c.contentID() != own.Next { // a chmod accepts nothing
				e.dropOwnRule(c.path)
			}
			e.rulesChanged()
		}
	}
	e.meta.LastCommit = max(e.meta.LastCommit, res.Seq)
	if counted > 0 {
		at := e.s.id.now()
		if e.signs() {
			at = e.clock().Now() // the hub's clock could end the window
		}
		e.meta.DeleteMarks = append(e.meta.DeleteMarks, deleteMark{At: at.UnixMilli(), Count: counted})
	}
	e.metaDirty = true
	e.mu.Lock()
	if whole && res.Seq == e.known+1 {
		e.known++
	}
	e.mu.Unlock()
	e.noteHead(res.Seq)
}

// commitFailed handles a commit error that names paths and returns the changes to send again.
func (e *engine) commitFailed(ctx context.Context, batch []change, err error, kind stepKind) ([]change, error) {
	if errors.Is(err, errKeptNow) {
		return e.stillIncluded(batch), nil
	}
	if e.bar(batch, err) {
		return batch, nil // stillIncluded takes out what waits now
	}
	if e.signs() {
		if rest, ok, err := e.refusedByWord(ctx, batch, err); ok || err != nil {
			return rest, err
		}
	}
	d := errDetails(err)
	p := detailString(d, "path")
	idx := func(p string) int {
		for i, c := range batch {
			if c.path == p {
				return i
			}
		}
		return -1
	}
	without := func(drop func(c change) bool) []change {
		var out []change
		for _, c := range batch {
			if !drop(c) {
				out = append(out, c)
			}
		}
		return out
	}
	switch contract.CodeOf(err) {
	case contract.CodeConflict:
		items := conflictItems(err)
		if len(items) == 0 {
			if i := idx(p); i >= 0 {
				e.pullForced = true
				e.retryLater(p)
				return without(func(c change) bool { return c.path == p }), nil
			}
			return batch, err
		}
		handled := map[string]bool{}
		var retry []change
		var lost []string    // deletes outside .git that lost to a newer version (delete_kept, reason changed)
		var folders []string // where a big file is
		var stay []string    // folders whose delete lost: what is in them stays too
		var next []string    // folders that go up with the next scan, once the file in their place is deleted (inPlaceOf)
		for _, ci := range items {
			if i := idx(ci.Path); i >= 0 && ci.Data && batch[i].op == contract.OpMkdir {
				folders = append(folders, ci.Path)
			}
		}
		for _, ci := range items {
			i := idx(ci.Path)
			if i < 0 {
				continue
			}
			handled[ci.Path] = true
			if ci.Data && batch[i].op != contract.OpMkdir && underAny(ci.Path, folders) {
				continue // it goes with its folder, which is tried again
			}
			var k known
			if e.signs() {
				c, do, there, err := e.signedConflict(ctx, batch[i], &ci)
				if err != nil {
					return batch, err
				}
				if k = there; do != conflictReal {
					if do == conflictAgain {
						retry = append(retry, c)
					} else if _, again := e.onTop[ci.Path]; again && c.op == contract.OpMkdir {
						next = append(next, ci.Path)
					}
					continue
				}
			}
			if stays, err := e.theirsStays(ctx, batch[i], ci.Current); err != nil { // only a change that checked out makes this one wait
				return batch, err
			} else if stays {
				e.putBack(batch[i])
				continue
			}
			if c := batch[i]; c.keeps != "" || gitMeta(c.path) && ci.Current != nil && ci.Current.ContentID != c.contentID() {
				again, err := e.gitConflict(ctx, c, ci)
				if err != nil {
					return batch, err
				}
				if c.op == contract.OpMkdir && len(again) > 0 {
					// A folder of branches takes the place of a branch: it goes up once that one is gone.
					for _, o := range batch {
						if isUnder(o.path, c.path) {
							handled[o.path] = true
							e.markDirty(o.path)
						}
					}
				}
				e.stoodOn(ci, k, again)
				for _, a := range again {
					// Two HEADs can lose the same commit: one branch keeps it.
					if a.keeps == "" || idx(a.path) < 0 && !slices.ContainsFunc(retry, func(o change) bool { return o.path == a.path }) {
						retry = append(retry, a)
					}
				}
				continue
			}
			if c, again, handled := e.bigConflict(batch[i], ci); handled {
				if again {
					retry = append(retry, c)
				}
				continue
			}
			c, ok := e.resolveConflict(ctx, batch[i], ci.Current)
			if e.signs() && batch[i].op == contract.OpDelete && batch[i].kind == contract.EntryDir && !ok {
				stay = append(stay, ci.Path)
			}
			one := []change{c}
			if e.stoodOn(ci, k, one); ok {
				retry = append(retry, one...)
			} else if _, part, ofDB := e.seenOf(batch[i]); batch[i].op == contract.OpDelete && ci.Current != nil && !inGit(ci.Path) && !(ofDB && part == dbWal) {
				lost = append(lost, ci.Path) // but no -wal: nobody deletes one, it goes with its rows or with its database
			}
		}
		if len(next) > 0 {
			inIt := func(c change) bool { return underAny(c.path, next) }
			for _, c := range batch {
				if inIt(c) {
					handled[c.path] = true
					e.markDirty(c.path)
				}
			}
			retry = slices.DeleteFunc(retry, inIt)
		}
		if len(stay) > 0 {
			inIt := func(c change) bool { return c.op == contract.OpDelete && underAny(c.path, stay) }
			for _, c := range batch {
				handled[c.path] = handled[c.path] || inIt(c)
			}
			retry = slices.DeleteFunc(retry, inIt)
		}
		e.warnChanged(lost)
		if len(handled) == 0 {
			return batch, err
		}
		return append(without(func(c change) bool { return handled[c.path] }), retry...), nil
	case contract.CodeLocked:
		var l contract.Lock
		decodeDetail(d["lock"], &l)
		if l.Path == "" {
			l.Path = p
		}
		e.block(l)
		rest := without(func(c change) bool {
			blocked := e.blockedBy(c.path, c.recursive) != nil || c.path == p
			switch {
			case blocked && e.signs() && e.blockedBy(c.path, c.recursive) == nil: // for no lock that ends and lets it go
				e.hubRefused(err, c)
			case blocked && kind == stepFlush && c.op == contract.OpPut && !inGit(c.path) && !e.isStill(c.path):
				e.flushConflictCopy(c)
			case blocked:
				e.putBack(c)
			}
			return blocked
		})
		return rest, nil
	case contract.CodeMassDeleteGuard:
		var conf contract.GuardConfirmation
		decodeDetail(d, &conf)
		e.holdGuard(conf, batch)
		return nil, nil
	case contract.CodeCaseConflict:
		if e.takesName(p, detailString(d, "existingPath")) {
			return batch, errNameTaken
		}
		if inGit(p) {
			// Under another name git would not find it. It stays as it is, and goes up once the other one is gone (delRec). A name of a kept commit
			// has the id of that commit in it: the other one keeps the same.
			for i, c := range batch {
				if c.keeps == "" && isUnder(c.path, p) {
					e.refused[c.path] = refusal{st: batch[i].st, rule: string(contract.CodeCaseConflict), by: detailString(d, "existingPath")}
					e.refuseIt(c, e.refused[c.path])
				}
			}
			e.pullForced = true
			if rest := without(func(c change) bool { return isUnder(c.path, p) }); len(rest) < len(batch) {
				return rest, nil
			}
			return batch, err
		}
		own := idx(p) >= 0
		if st, _ := e.lstatPath(p); !own && (p == "" || st.Kind == kindNone) {
			return batch, err
		}
		_, cerr := e.conflictCopyLocal(p)
		if own && cerr == nil {
			return without(func(c change) bool { return c.path == p }), nil
		}
		// What is below it goes under the new name, or not now. So nothing else in this commit waits for it.
		below := func(c change) bool { return isUnder(c.path, p) }
		var keeps *keepLocalError
		if errors.As(cerr, &keeps) {
			e.staysTwin(p, detailString(d, "existingPath"), batch)
		} else if cerr != nil { // another program has it open
			e.log.Warn("case conflict copy", "path", p, "err", cerr)
			for _, c := range batch {
				if below(c) {
					e.putBack(c)
				}
			}
		}
		if rest := without(below); len(rest) < len(batch) {
			return rest, nil
		}
		return batch, err
	case contract.CodeParentNotDir, contract.CodeParentMissing, contract.CodeDirNotEmpty:
		blocking, lost := detailString(d, "blockingPath"), ""
		e.pullForced = true
		if dir := parentOf(p); e.signs() && contract.IsCode(err, contract.CodeParentMissing) && dir != "" && idx(dir) < 0 {
			// The hub lacks a folder that this device takes for sent. Asked for, it is taken as deleted or goes up again. Until then all that goes
			// into it waits, at once and not one after the other, and holds up nothing else.
			lost = dir
			e.askFor(dir)
		}
		full := contract.IsCode(err, contract.CodeDirNotEmpty) // and so is each folder above it
		hit := func(c change) bool {
			return c.path == p || full && (c.op == contract.OpDelete && isUnder(p, c.path) || c.op != contract.OpDelete && isUnder(c.path, p)) || (blocking != "" && isUnder(c.path, blocking)) || lost != "" && c.op != contract.OpDelete && isUnder(c.path, lost)
		}
		rest := without(hit)
		if len(rest) == len(batch) {
			return batch, err
		}
		// The deletes that are sent again stay deletes: a folder that was refused comes back
		// without the entries the owner deleted, also when the commit sent again fails.
		again := map[string]bool{}
		for _, c := range rest {
			if c.op == contract.OpDelete {
				again[c.path] = true
			}
		}
		for _, c := range batch {
			switch {
			case !hit(c):
			case e.onlySaid(c, contract.CodeOf(err), again):
				e.hubRefused(err, c)
			case c.op == contract.OpDelete:
				if contract.IsCode(err, contract.CodeDirNotEmpty) {
					// What kept the folder may come with the next pull: the warning names it then.
					newer, unsynced := e.keptBelow(c.path)
					if e.signs() { // what came back on this disk since is this device's own
						newer = slices.DeleteFunc(newer, func(q string) bool { return again[q] })
					}
					e.warnKept(c.path, newer, int64(len(newer)), unsynced, int64(len(unsynced)))
					e.keptRefresh = append(e.keptRefresh, c.path)
				}
				stay := again
				if e.signs() { // the folder comes back alone: that something is in it says nothing of the files that were deleted here
					stay = map[string]bool{}
					for q := range e.recs {
						if q != c.path && isUnder(q, c.path) {
							stay[q] = true
						}
					}
				}
				e.restoreTree(c.path, stay)
			case e.signs() && c.path == p && c.kind != contract.EntryDir && !inGit(p) && contract.IsCode(err, contract.CodeDirNotEmpty):
				// The folder that this file took the place of has something new, and stays: both are there.
				if _, err := e.conflictCopyLocal(p); err != nil {
					e.log.Warn("a file in the place of a folder that stays", "path", p, "err", err)
					e.retryLater(p)
				} else {
					e.restoreTree(p, again)
				}
			default:
				e.retryLater(c.path)
			}
		}
		return rest, nil
	case contract.CodeNotFound:
		if i := idx(p); i >= 0 && batch[i].op == contract.OpDelete {
			if e.signs() {
				e.takeStamp(p, batch[i].k) // deleted here, whatever is shown there later
				e.delRec(p)
			} else {
				e.delTree(p)
			}
			return without(func(c change) bool { return c.path == p }), nil
		}
		return batch, err
	case contract.CodeNeverSyncedPath, contract.CodeInvalidPath, contract.CodeProtectedPath:
		i := idx(p)
		if i < 0 {
			return batch, err
		}
		e.refused[p] = refusal{st: batch[i].st, rule: string(contract.CodeOf(err))}
		e.refuseIt(batch[i], e.refused[p])
		return without(func(c change) bool { return c.path == p }), nil
	case contract.CodeIdempotencyMismatch, contract.CodeIdempotencyExpired, contract.CodeBlobMissing:
		clear(e.there) // the router's cleanup took what was there
		return batch, nil
	case contract.CodeNotGitAuthority:
		i := idx(p)
		if i < 0 {
			return batch, err
		}
		e.gitLoser(ctx, batch[i])
		return without(func(c change) bool { return c.path == p }), nil
	case contract.CodeInvalidRequest:
		// A router from before D-328 takes every delete as covering its subtree: it refuses a
		// folder's entries and the folder as plain deletes in one commit. The entries go now, the
		// folders in a later round, by themselves (state.md §4.1).
		if detailString(d, "reason") != "overlapping_changes" {
			return batch, err
		}
		above := func(c change) bool {
			return c.op == contract.OpDelete && !c.recursive && slices.ContainsFunc(batch, func(o change) bool {
				return o.path != c.path && isUnder(o.path, c.path)
			})
		}
		rest := without(above)
		if len(rest) == len(batch) {
			return batch, err
		}
		for _, c := range batch {
			if above(c) {
				e.retryLater(c.path)
			}
		}
		return rest, nil
	}
	return batch, err
}

// resolveConflict handles one failed base (state.md §4.2, §8): an intended result that is already
// current is done (CR-39); a path deleted remotely is put again with base absent; git's own objects
// are the same object either way, and what git derives from them overwrites (two versions of any
// other .git file: gitConflict); a machine's version of a rules file waits for review (holdRules);
// otherwise the local version becomes a conflict copy and the remote one is materialized. Of a database (state.md §8.3) both
// files are fetched, and the copy is made when they are here.
func (e *engine) resolveConflict(ctx context.Context, c change, current *contract.Entry) (change, bool) {
	switch c.op {
	case contract.OpPut:
		if current != nil && current.Kind == c.kind && (current.ContentID == c.contentID() || gitObject(c.path)) {
			e.adoptEntry(c, current)
			return change{}, false
		}
		if current == nil {
			c.base = contract.BaseAbsent()
			return c, true
		}
		if inGit(c.path) && e.signs() { // over what it saw, and over nothing else
			c.base = contract.BaseVersion(current.Version)
			return c, true
		}
		if inGit(c.path) && !c.base.Any {
			c.base = contract.BaseAny()
			return c, true
		}
		if e.holdRules(ctx, c, current) {
			return change{}, false
		}
	case contract.OpMkdir:
		if current != nil && current.Kind == contract.EntryDir {
			if c.movedFrom.path != "" && !c.base.Absent { // another folder was here before the one that moved
				c.base = contract.BaseVersion(current.Version)
				return c, true
			}
			e.adoptEntry(c, current)
			return change{}, false
		}
		if current == nil {
			c.base = contract.BaseAbsent()
			return c, true
		}
	case contract.OpDelete:
		if current == nil {
			e.delTree(c.path)
			return change{}, false
		}
		if e.holdRules(ctx, c, current) {
			return change{}, false
		}
		if !e.copyLater(c.path) { // else it is the -wal of a database that is here
			// Outside .git the owner is told (commitFailed, warnChanged).
			e.restoreTree(c.path, nil)
		}
		return change{}, false
	}
	if inGit(c.path) {
		e.gitLoser(ctx, c)
		return change{}, false
	}
	if e.copyLater(c.path) {
		return change{}, false
	}
	if current != nil && e.reviewable(ctx, c.path, current.DeviceID, current) { // it waits for the review, and so does the laptop's
		e.refetch[c.path] = false
		return change{}, false
	}
	if _, err := e.conflictCopyLocal(c.path); err != nil && !errors.Is(err, errInUse) { // held: the fetch below waits for it
		e.log.Warn("conflict copy", "path", c.path, "err", err)
		if !kept(err) {
			e.retryLater(c.path)
		}
		return change{}, false
	}
	e.refetch[c.path] = false
	return change{}, false
}

// adoptEntry records that the router already holds this change's result.
func (e *engine) adoptEntry(c change, en *contract.Entry) {
	r := &record{Local: c.st, Mark: c.mark}
	if c.name != c.path {
		r.LocalName = c.name
	}
	r.setRemote(en)
	e.setRec(c.path, r)
	e.sentBack(c)
	e.sent(c.path)
	delete(e.meta.ConflictOf, c.path)
	e.metaDirty = true
}

// restoreTree marks p and the observed paths below it that are missing locally for download from
// the index (a delete the router did not take). again: the paths whose deletes are sent again
// (commitFailed); those below p, and what is below them, stay as they are.
func (e *engine) restoreTree(p string, again map[string]bool) {
	for q, r := range e.recs {
		if !isUnder(q, p) || !r.observed() || sentAgain(q, p, again) || e.keptPath(q) {
			continue
		}
		if st, err := e.lstatPath(q); err == nil && st.Kind != kindNone {
			continue
		}
		c := *r
		c.Local, c.LocalName = localStat{}, ""
		e.setRec(q, &c)
		e.refetch[q] = false
	}
}

// sentAgain reports whether q, a path at or below p, is one of the paths of again or below one
// that lies below p.
func sentAgain(q, p string, again map[string]bool) bool {
	for len(again) > 0 && q != p && q != "" {
		if again[q] {
			return true
		}
		q = parentOf(q)
	}
	return false
}

// deleteKept handles a recursive delete the router applied in part (state.md §4.1): what another
// writer added or changed after this device's last pull stays, with the folders above it. The
// files and symlinks below p are forgotten, as after a delete that took everything: what stayed
// comes with the pull as the other writer's change, and a file the owner put back on the disk in
// the meantime is a new local file, which the next scan uploads. With its record kept, this
// device's own delete coming back through the feed would remove it (D-331). The folders are
// looked up in the index again, which makes those that stayed and drops those that went.
func (e *engine) deleteKept(p string, kept *contract.KeptEntries) {
	e.warnKept(p, kept.Paths, kept.Count, nil, 0)
	for q, r := range e.recs {
		switch {
		case !isUnder(q, p):
		case r.Kind != contract.EntryDir:
			e.delRec(q)
		default:
			c := *r
			c.Local, c.LocalName = localStat{}, ""
			e.setRec(q, &c)
			e.refetch[q] = false
		}
	}
	e.pullForced = true
}

// Reasons of the warning delete_kept (details.reason, files-api.md §3.2).
const (
	// keptNewer: another device wrote the entries, and this device had not received them when it
	// deleted the folder.
	keptNewer = "newer"
	// keptNotSynced: some of the entries are not on this device's disk (ignored or never synced
	// here, waiting for review, refused by this disk); the message names both kinds.
	keptNotSynced = "not_synced"
	// keptChanged: the deleted entry itself changed on another device; its newer version is back.
	keptChanged = "changed"
)

// keptNamesMax is how many paths a delete_kept message names; details.kept lists KeptPathsMax.
const keptNamesMax = 5

// keptBelow lists the files and symlinks below folder p that keep it after a delete, in two
// groups. newer: entries another device wrote that are on this disk or on their way to it (a
// download that waits, a path fetched again after a conflict). unsynced: entries this device does
// not keep on its disk (ignored or never synced here, held for review, refused by this disk).
// Not listed: entries the owner deleted here whose deletes are still to go (their records are
// observed, the disk has nothing), and entries this device wrote and has on its disk, which are
// the owner's own, put there after the delete.
func (e *engine) keptBelow(p string) (newer, unsynced []string) {
	self := e.deviceID()
	group := map[string]bool{} // path → not on this disk
	below := func(q string) bool { return q != p && isUnder(q, p) }
	for q, r := range e.recs {
		if !below(q) || r.Kind == contract.EntryDir || e.putBackHere[q] {
			continue
		}
		_, coming := e.refetch[q]
		if _, waits := e.stand.still[q]; waits {
			coming = true
		}
		if r.observed() && !coming {
			if st, err := e.lstatPath(q); r.Writer == self || err == nil && st.Kind == kindNone {
				continue
			}
		}
		group[q] = !r.observed() && !coming
	}
	for q, it := range e.deferred {
		if below(q) && it.op != contract.OpDelete && !it.isDir() && !group[q] {
			group[q] = false
		}
	}
	for q, s := range e.stand.still {
		if below(q) && s.file && !group[q] {
			group[q] = false
		}
	}
	for q, r := range e.meta.Reviews {
		if below(q) && r.Kind == reviewProtected && r.Entry != nil && r.Entry.Kind != contract.EntryDir {
			group[q] = true
		}
	}
	for _, q := range e.warnedKeys(contract.WarnUnsafePath) {
		if below(q) {
			group[q] = true
		}
	}
	maps.DeleteFunc(group, func(q string, _ bool) bool { return e.keptPath(q) })
	for q, off := range group {
		if off {
			unsynced = append(unsynced, q)
		} else {
			newer = append(newer, q)
		}
	}
	sort.Strings(newer)
	sort.Strings(unsynced)
	return newer, unsynced
}

// warnKept tells the owner that deleting folder p left entries in place (delete_kept, state.md
// §4.1): which ones and why, in the message (what the status page shows) and in the details.
// newer and unsynced are the two groups of keptBelow (the router's kept list is all newer); nNewer
// and nUnsynced count them, the lists may be shorter. The warning stays until a later delete of p
// goes through or p is gone everywhere.
func (e *engine) warnKept(p string, newer []string, nNewer int64, unsynced []string, nUnsynced int64) {
	kept := append(append([]string{}, newer...), unsynced...)
	sort.Strings(kept)
	kept = kept[:min(len(kept), contract.KeptPathsMax)]
	reason := keptNewer
	if nUnsynced > 0 {
		reason = keptNotSynced
	}
	const off = "ignored or never synced here, waiting for your review, or refused by this disk"
	var msg string
	switch {
	case nNewer+nUnsynced == 0:
		msg = fmt.Sprintf("Deleting %s did not remove the folder: something new is in it, from another device or saved here since. The folder is back here.", p)
	case nUnsynced == 0:
		msg = fmt.Sprintf("Deleting %s left %s in place that another device wrote and this device had not received when it deleted the folder: %s. The folder is back here with them; delete it again to remove them.",
			p, entriesText(nNewer), namesText(newer, nNewer))
	case nNewer == 0:
		msg = fmt.Sprintf("Deleting %s left %s in place that this device does not sync (%s): %s. Delete them on a device that has them, or on the web page.",
			p, entriesText(nUnsynced), off, namesText(unsynced, nUnsynced))
	default:
		msg = fmt.Sprintf("Deleting %s left %s in place. Another device wrote %s that this device had not received when it deleted the folder: %s. This device does not sync %s (%s): %s. The folder is back here.",
			p, entriesText(nNewer+nUnsynced), entriesText(nNewer), namesText(newer, nNewer), entriesText(nUnsynced), off, namesText(unsynced, nUnsynced))
	}
	e.warn(contract.WarnDeleteKept, p, msg, map[string]any{"path": p, "kept": kept, "count": nNewer + nUnsynced, "reason": reason})
	e.log.Warn("a delete left entries in place", "path", p, "kept", kept, "count", nNewer+nUnsynced, "reason", reason)
}

// warnChanged tells the owner that the deletes of paths, one answer of the router, lost to newer
// versions another device wrote (delete_kept, reason changed): the newer versions are materialized
// again. Each gets a warning of its own, up to KeptPathsMax per answer: one answer may name up to
// commitMaxChanges of them, and the router drops a device.status over 256 KiB. The last of those
// warnings then names the rest (files-api.md §3.2).
func (e *engine) warnChanged(paths []string) {
	sort.Strings(paths)
	for i, p := range paths {
		rest := paths[i:]
		if i < contract.KeptPathsMax-1 || len(rest) == 1 {
			msg := fmt.Sprintf("Deleting %s did not go through: another device changed it after this device last synced, and its newer version is back here.", p)
			e.warn(contract.WarnDeleteKept, p, msg, map[string]any{"path": p, "kept": []string{p}, "count": int64(1), "reason": keptChanged})
			e.log.Warn("a delete lost to a newer version", "path", p)
			continue
		}
		n := int64(len(rest))
		msg := fmt.Sprintf("Deleting %s did not go through: another device changed them after this device last synced, and their newer versions are back here.", namesText(rest, n))
		e.warn(contract.WarnDeleteKept, p, msg, map[string]any{"path": p, "kept": rest[:min(len(rest), contract.KeptPathsMax)], "count": n, "reason": keptChanged})
		e.log.Warn("deletes lost to newer versions", "paths", rest, "count", n)
		return
	}
}

func entriesText(n int64) string {
	if n == 1 {
		return "1 entry"
	}
	return fmt.Sprintf("%d entries", n)
}

// namesText names the first keptNamesMax of n paths (list may hold fewer than n).
func namesText(list []string, n int64) string {
	shown := list[:min(len(list), keptNamesMax)]
	out := strings.Join(shown, ", ")
	if rest := n - int64(len(shown)); rest > 0 {
		out += fmt.Sprintf(" and %d more", rest)
	}
	return out
}

// keptAfterPull runs once a pull is through and keeps delete_kept in step with what it brought
// (state.md §4.1, §9). A folder the router refused with dir_not_empty, and a folder whose held
// delete the owner confirmed and that is still there at its old version once the confirming
// commit is pulled, name the entries that are in them now: what another device added shows only
// after the pull. A warning whose entry is gone everywhere goes.
func (e *engine) keptAfterPull() {
	refresh := e.keptRefresh
	e.keptRefresh = nil
	rest := e.confirmed[:0]
	for _, g := range e.confirmed {
		if e.feedPos < g.seq {
			rest = append(rest, g)
			continue
		}
		for _, p := range g.paths {
			if r := e.recs[p]; r != nil && r.Kind == contract.EntryDir && r.Version < g.seq {
				refresh = append(refresh, p)
			}
		}
	}
	e.confirmed = rest
	for _, p := range refresh {
		if r := e.recs[p]; r != nil && r.Kind == contract.EntryDir {
			newer, unsynced := e.keptBelow(p)
			e.warnKept(p, newer, int64(len(newer)), unsynced, int64(len(unsynced)))
		}
	}
	clear(e.putBackHere)
	for _, p := range e.warnedKeys(contract.WarnDeleteKept) {
		if e.recs[p] == nil {
			e.clearWarn(contract.WarnDeleteKept, p)
		}
	}
}

// retryLater queues a path for another scan on the next git-lock retry tick.
func (e *engine) retryLater(p string) {
	if e.isStill(p) { // for days, perhaps (state.md §8.4)
		if e.stand.later[p] = true; e.stand.laterAt.IsZero() {
			e.stand.laterAt = e.clock().Now().Add(contract.RootLookIntervalMs * time.Millisecond)
		}
		return
	}
	e.urgentLater[p] = true
	if e.deferAt.IsZero() || e.deferAt.After(e.clock().Now().Add(contract.GitLockRetryMs*1e6)) {
		e.deferAt = e.clock().Now().Add(contract.GitLockRetryMs * 1e6)
	}
}

// chunkOpener opens bytes [off, off+size) of a local file without following symlinks. On a Windows PC it reads them, at most
// chunkMaxBytes, and closes the file before they go up: no program can put a new file in the place of one that is open (D-1144).
func (e *engine) chunkOpener(name string, off, size int64) func() (io.ReadCloser, error) {
	fs := e.fs
	return func() (io.ReadCloser, error) {
		f, _, err := fs.openFile(name)
		if err != nil {
			return nil, err
		}
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			f.Close()
			return nil, err
		}
		if fs.windows {
			defer f.Close()
			piece, err := io.ReadAll(io.LimitReader(f, size))
			return io.NopCloser(bytes.NewReader(piece)), err
		}
		return struct {
			io.Reader
			io.Closer
		}{io.LimitReader(f, size), f}, nil
	}
}
