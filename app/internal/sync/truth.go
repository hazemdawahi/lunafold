package sync

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The true numbers of the status (config.md §3, D-680). owed holds each local change that the router does not have, by its
// path. A look at the folder puts it there (noteOwed), before its first byte moves. It goes when its commit was answered or
// the disk is as the router has it (setRec), or when a look at its place finds nothing to send any more. pending, left, busy
// and firsts say what is done with it next; what is counted, and what the status names, is here.

// owedChange is a local change that the router does not have.
type owedChange struct {
	since int64 // when a look found it, in ms
	n     int64 // its place in owedAge
	first bool  // it waits with the first copy of its project (firsts)
	gone  bool  // of those: a delete
	// held: a program keeps it from being read, and no look says more of it (unreadPaths).
	held    bool
	refused *refusedUpload
}

// refusedUpload is the router's no to a change, one that does not end by itself.
type refusedUpload struct {
	code    contract.ErrorCode
	since   int64
	tries   int
	retryAt time.Time
	noRoom  bool // the round tries it again, once there may be room or a new day (refusedNow)
	gone    bool // it was a delete
}

type owedAt struct {
	path string
	n    int64
}

// truth is what the status counts, guarded by engine.mu.
type truth struct {
	owed map[string]*owedChange
	// owedAge has the paths of owed as they came, so the first one that is still owed is the oldest; owedN counts them.
	owedAge    []owedAt
	owedN      int64
	owedFirsts int
	refusals   map[string]*refusedUpload // those of owed
	refusal    *contract.ErrorBody       // the last one
	freed      bool                      // a refusal ended by itself: what waited behind it in its commit can go (retryFreed)
	// known is the newest position up to which every change is here: applied, and this device's own commits after it.
	known      int64
	lookedOnce bool // the first look at the whole folder since the start has ended
	online     bool

	largeIn map[string]int64 // the files of aloneBytes or more that come down now, with their sizes

	warnGen  int // counts the changes of st.warnings
	lastTold toldView
	telling  bool      // OnStatus may be called: not before Start may return, which holds what a listener asks for
	tellAt   time.Time // when a change of the counts is told that came too soon after the last one; zero: none waits

	pausedUntil time.Time // zero: the pause has no end

	// Owned by the run goroutine.
	unreadOwed map[string]bool     // the paths of owed that are held
	blamed     []string            // the files whose pieces the router refused in the round that runs (send)
	behindNew  bool                // pending has others than behindOf knew
	behindOf   map[string]bool     // the projects of pending while the router refuses all (publish)
	inRound    bool                // a round runs (step)
	wasPaused  bool                // work found the folder paused
	pausedLook bool                // a look during a pause took what it found (lookPaused)
	copies     []string            // those that handleLoss made
	lossCopies map[string][]string // the copies that a warning lease_lost_edits is about, by its key
	signedOut                      // signed_out.go
}

// owe puts paths on the list.
func (e *engine) owe(paths ...string) {
	now := e.clock().Now().UnixMilli()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, p := range paths {
		e.oweAt(p, now)
	}
}

// oweAt is owe for one path; e.mu is held.
func (e *engine) oweAt(p string, now int64) *owedChange {
	if o := e.owed[p]; o != nil {
		return o
	}
	if len(e.owedAge) > 2*len(e.owed)+contract.CommitMaxChanges { // most of them went, behind an old one that stays
		e.owedAge = slices.DeleteFunc(e.owedAge, func(a owedAt) bool { return e.owed[a.path] == nil || e.owed[a.path].n != a.n })
	}
	e.owedN++
	o := &owedChange{since: now, n: e.owedN}
	e.owed[p], e.owedAge = o, append(e.owedAge, owedAt{p, o.n})
	return o
}

// paid takes paths off the list: the router has them, or they stay on this device.
func (e *engine) paid(paths ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, p := range paths {
		e.pay(p)
	}
}

// pay is paid for one path; e.mu is held.
func (e *engine) pay(p string) {
	o := e.owed[p]
	if o == nil {
		return
	}
	if o.first {
		e.owedFirsts--
	}
	e.pardon(p, o)
	delete(e.owed, p)
}

// pardon ends the refusal of the change o at p; e.mu is held.
func (e *engine) pardon(p string, o *owedChange) {
	if o.refused == nil {
		return
	}
	o.refused, e.freed = nil, true
	if delete(e.refusals, p); len(e.refusals) == 0 {
		e.refusal = nil
	}
}

// putBack notes changes that wait for a later round.
func (e *engine) putBack(changes ...change) {
	if len(changes) == 0 {
		return
	}
	e.pending, e.behindNew = append(e.pending, changes...), true
	now := e.clock().Now().UnixMilli()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range changes {
		e.oweAt(c.path, now)
	}
}

// noteOwed takes what the look out found, with the changes that come of it. It says nothing of what it did not cover, nor of
// what is looked at again in a moment.
func (e *engine) noteOwed(out *scanOut, changes []change) {
	found := make(map[string]bool, len(changes)) // true: a version is here, false: a delete
	for _, c := range changes {
		found[c.path] = found[c.path] || c.op != contract.OpDelete
	}
	for _, waits := range []map[string]bool{e.left, e.busy} {
		for p := range waits {
			found[p] = true
		}
	}
	for p, it := range out.items {
		if it.unstable && it.held || len(out.torn) > 0 && it.st.Kind != kindDir && underAny(p, out.torn) && !e.recs[p].has(it) {
			found[p] = true
		}
	}
	now := e.clock().Now().UnixMilli()
	e.mu.Lock()
	defer e.mu.Unlock()
	for p, o := range e.owed {
		if _, still := found[p]; !still && !o.held && !e.urgent[p] && !e.urgentLater[p] && !e.stand.later[p] && out.covers(p) {
			e.pay(p)
		}
	}
	for p, here := range found {
		o := e.oweAt(p, now)
		if o.held = false; o.refused != nil && o.refused.gone == here {
			e.pardon(p, o) // what was refused is over
		}
	}
	e.lookedOnce = e.lookedOnce || out.full
}

// oweUnread keeps the list in step with what a program holds (unreadPaths), of which a look can say nothing.
func (e *engine) oweUnread(unread []string) {
	if len(unread) == 0 && len(e.unreadOwed) == 0 {
		return
	}
	now := e.clock().Now().UnixMilli()
	e.mu.Lock()
	defer e.mu.Unlock()
	for p := range e.unreadOwed {
		if o := e.owed[p]; o == nil || !o.held {
			delete(e.unreadOwed, p)
		} else if !slices.Contains(unread, p) {
			e.pay(p)
			delete(e.unreadOwed, p)
		}
	}
	for _, p := range unread {
		if e.owed[p] == nil {
			e.oweAt(p, now).held = true
			e.unreadOwed[p] = true
		}
	}
}

// settled takes the changes of a batch off the list that its answer ended (commitFailed): neither those to send again (next)
// nor those that wait for a look.
func (e *engine) settled(batch, next []change) {
	again := make(map[string]bool, len(next))
	for _, c := range next {
		again[c.path] = true
	}
	for _, c := range batch {
		_, waits := e.firsts[waitKey{c.path, c.op == contract.OpDelete}]
		if !again[c.path] && !waits && !e.urgent[c.path] && !e.urgentLater[c.path] && !e.stand.later[c.path] && !e.left[c.path] {
			e.paid(c.path)
		}
	}
}

// oldest is when the oldest change of the list was found, 0 when there is none; e.mu is held.
func (e *engine) oldest() int64 {
	for len(e.owedAge) > 0 {
		if o := e.owed[e.owedAge[0].path]; o != nil && o.n == e.owedAge[0].n {
			return o.since
		}
		e.owedAge = e.owedAge[1:]
	}
	return 0
}

// refuse notes that the router refused changes of batch with err, unless a later round may get past that by itself. blamed
// are the paths of the files whose pieces it refused (send); without them it named one, or refused the whole commit.
func (e *engine) refuse(err error, batch []change) {
	blamed := e.blamed
	e.blamed = nil
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code == contract.CodeLocked && ce.Retryable { // but with a Book it is a refusal like any other (hubRefused)
		return
	}
	noRoom := contract.IsRouterFull(err) || ce.Code == contract.CodePlatformQuotaExceeded
	if noRoom && e.sending != nil || !noRoom && ce.Retryable { // a first copy waits for that (SyncWaiting)
		return
	}
	if p := detailString(ce.Details, "path"); p != "" {
		blamed = []string{p}
	}
	in := func(only func(c change) bool) (paths []string) {
		for _, c := range batch {
			if only(c) {
				paths = append(paths, c.path)
			}
		}
		return paths
	}
	put := map[string]bool{}
	for _, c := range batch {
		put[c.path] = put[c.path] || c.op != contract.OpDelete
	}
	paths := in(func(c change) bool { return slices.Contains(blamed, c.path) })
	if len(paths) == 0 {
		paths = in(func(c change) bool { return c.op == contract.OpPut })
	}
	if len(paths) == 0 {
		paths = in(func(change) bool { return true })
	}
	now, wait := e.clock().Now(), e.refusedNow(err)
	body := ce.Body()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.freed = false // the next try of these takes the others along
	for _, p := range paths {
		o := e.oweAt(p, now.UnixMilli())
		if o.refused == nil {
			o.refused = &refusedUpload{since: now.UnixMilli()}
			e.refusals[p] = o.refused
		}
		r := o.refused
		r.code, r.noRoom, r.gone, r.tries = ce.Code, noRoom, !put[p], r.tries+1
		if !noRoom {
			wait = e.refusedWait(r.tries)
		}
		r.retryAt = now.Add(wait)
	}
	e.refusal = &body
}

// refusedWait is the wait after the given number of refusals in a row.
func (e *engine) refusedWait(tries int) time.Duration {
	wait := e.s.opts.FullRescanInterval
	if shift := tries - 1; shift < 16 {
		wait = min(wait, contract.UploadRefusedRetryMs*time.Millisecond<<shift)
	}
	return wait
}

// retryRefused has the refused changes that are due, or all of them, looked at again, and with them what waited behind them in
// their round. Those without room have a time of their own (refusedNow).
func (e *engine) retryRefused(all bool) {
	now, due := e.clock().Now(), false
	e.mu.Lock()
	for p, r := range e.refusals {
		if !r.noRoom && (all || !now.Before(r.retryAt)) {
			e.urgent[p], due = true, true
			r.retryAt = now.Add(e.refusedWait(r.tries)) // in case the router does not answer now
		}
	}
	e.mu.Unlock()
	if !due {
		return
	}
	e.lookAtPending()
	if all && !e.hinted {
		e.retryAt = time.Time{}
	}
}

// lookAtPending has the next round look again at all that waits, but for what waits for a lock or a decision.
func (e *engine) lookAtPending() {
	for _, c := range e.pending {
		if e.blockedBy(c.path, c.recursive) == nil && !e.heldByGuard(c.path) {
			e.urgent[c.path] = true
		}
	}
}

// retryFreed sends what waited behind a refused change that is over: nobody else would, until the next full look.
func (e *engine) retryFreed() {
	e.mu.Lock()
	freed := e.freed
	e.freed = false
	e.mu.Unlock()
	if freed {
		e.lookAtPending()
	}
}

// refusedDue is when the next refused change is tried again; zero: none is.
func (e *engine) refusedDue() (at time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.refusals {
		if !r.noRoom && (at.IsZero() || r.retryAt.Before(at)) {
			at = r.retryAt
		}
	}
	return at
}

// problems are the oldest refused changes for the status; e.mu is held.
func (e *engine) problems() []contract.SyncProblem {
	list := make([]contract.SyncProblem, 0, len(e.refusals))
	for p, r := range e.refusals {
		at := r.retryAt.UnixMilli()
		list = append(list, contract.SyncProblem{Path: p, Code: r.code, Since: r.since, RetryAt: &at})
	}
	slices.SortFunc(list, func(a, b contract.SyncProblem) int {
		if a.Since != b.Since {
			return int(min(max(a.Since-b.Since, -1), 1))
		}
		return strings.Compare(a.Path, b.Path)
	})
	return list[:min(len(list), contract.SyncProblemsMax)]
}

// level reports whether everything is looked at and in its place, as far as the engine goroutine knows, which says so only
// between two rounds; the counts of the status say the rest. A folder that a lost lease keeps as it is may hold anything.
func (e *engine) level() bool {
	return !e.inRound && !e.fullDue && !e.welcomeScan && !e.pullForced && len(e.urgent) == 0 && len(e.urgentLater) == 0 && len(e.stand.later) == 0 && len(e.meta.Losses) == 0
}

// stateNow is the one place that works out the state of the folder (config.md §3); e.mu is held. level: see there. moving: a
// first copy goes up, or will in a moment, and does not wait for room or a new day.
func (e *engine) stateNow(level, moving bool) contract.SyncState {
	switch {
	case e.rootIssue != "":
		return contract.SyncPausedRootMissing
	case e.paused != "":
		return contract.SyncPaused
	case len(e.meta.Guards) > 0 || e.keeps.asks:
		return contract.SyncGuardPending
	case e.st.lastErr != nil:
		return contract.SyncError
	case !e.lookedOnce || !level || moving || e.st.pendingUp > int64(e.owedFirsts) || e.st.pendingDown > 0:
		return contract.SyncSyncing
	}
	return contract.SyncIdle
}

// touchSync moves the time of the last sync while this device is connected and has nothing left to do; e.mu is held.
func (e *engine) touchSync() {
	if e.online && e.st.state == contract.SyncIdle && len(e.owed) == 0 {
		e.st.lastSyncAt = e.clock().Now().UnixMilli()
	}
}

// setOnline notes whether the router is connected.
func (e *engine) setOnline(online bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.touchSync()
	e.online = online
}

// toldView is what a listener of OnStatus heard of last. Its state is told at once when it changes, its counts once every syncTellIntervalMs.
type toldView struct {
	state  contract.NamespaceSyncStatus // without the counts
	counts [6]int64
	guards []contract.LocalGuard
	warns  map[string]contract.Warning
	gen    int
	at     time.Time
}

// tell calls OnStatus when the view differs from the one that was told last. Any goroutine may call it, without e.mu.
func (e *engine) tell() {
	fn := e.s.deps.OnStatus
	if fn == nil {
		return
	}
	e.mu.Lock()
	news := e.telling && e.toTell()
	e.mu.Unlock()
	if news {
		fn(e.ns)
	}
}

// toTell reports whether there is something to tell now, and notes it as told; e.mu is held.
func (e *engine) toTell() bool {
	const tellEvery = contract.SyncTellIntervalMs * time.Millisecond
	now := e.clock().Now()
	v := toldView{state: e.view(), guards: e.st.guards, warns: e.lastTold.warns, gen: e.warnGen, at: now}
	v.counts = [6]int64{v.state.PendingUploads, v.state.PendingDownloads, v.state.AppliedSeq}
	if at := v.state.OldestPendingAt; at != nil {
		v.counts[3] = *at
	}
	if w := v.state.Waiting; w != nil {
		v.counts[4], v.counts[5] = w.Files, w.Bytes
		v.state.Waiting = &contract.SyncWaiting{For: w.For}
	}
	v.state.PendingUploads, v.state.PendingDownloads, v.state.AppliedSeq = 0, 0, 0
	v.state.OldestPendingAt, v.state.LastSyncAt = nil, nil
	if v.gen != e.lastTold.gen {
		v.warns = maps.Clone(e.st.warnings)
	}
	same := reflect.DeepEqual(v.state, e.lastTold.state) && reflect.DeepEqual(v.guards, e.lastTold.guards) &&
		(v.gen == e.lastTold.gen || reflect.DeepEqual(v.warns, e.lastTold.warns))
	e.tellAt = time.Time{}
	switch {
	case same && v.counts == e.lastTold.counts:
		e.lastTold.gen = v.gen
		return false
	case same && now.Sub(e.lastTold.at) < tellEvery && !now.Before(e.lastTold.at):
		e.tellAt = e.lastTold.at.Add(tellEvery)
		return false
	}
	e.lastTold = v
	return true
}

// ownerPause is the owner's pause of a folder in spaceMeta (config.md §3, D-681).
type ownerPause struct {
	Until int64 `json:"until,omitempty"` // ms; 0: no end
}

// pausedReason is why the folder is paused, "" when it is not. A pause ends at its time by the clock on the wall, which goes on while
// a computer sleeps, or once it has lasted as long as it should, when somebody sets that clock back.
func (e *engine) pausedReason() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now := e.clock().Now(); e.paused != "" && !e.pausedUntil.IsZero() && (!now.Before(e.pausedUntil) || !now.Round(0).Before(e.pausedUntil.Round(0))) {
		e.paused, e.pausedUntil = "", time.Time{}
	}
	return e.paused
}

// setPaused pauses the folder for reason until that time (zero: no end), or ends its pause ("").
func (e *engine) setPaused(reason string, until time.Time) {
	e.mu.Lock()
	e.paused, e.pausedUntil = reason, until
	e.mu.Unlock()
	e.signal()
}

// cutRound ends the round that runs in the background. It gives back what it took (scanRound).
func (e *engine) cutRound() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, cut := range []context.CancelCauseFunc{e.lossCut, e.retryCut} {
		if cut != nil {
			cut(errGiveWay)
		}
	}
}

// keepPause brings the pause in spaceMeta in step with the one that counts (persist).
func (e *engine) keepPause() {
	e.mu.Lock()
	var p *ownerPause
	if e.paused == string(contract.SyncPauseUser) {
		if p = new(ownerPause); !e.pausedUntil.IsZero() {
			p.Until = e.pausedUntil.UnixMilli()
		}
	}
	e.mu.Unlock()
	if was := e.meta.Pause; (p == nil) != (was == nil) || p != nil && *p != *was {
		e.meta.Pause, e.metaDirty = p, true
	}
}

// loadPause goes on with the pause that an earlier process kept. It never lasts longer than one from now could.
func (e *engine) loadPause() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.meta.Pause == nil || e.paused != "" {
		return
	}
	e.paused = string(contract.SyncPauseUser)
	if at := e.meta.Pause.Until; at != 0 {
		until, most := time.UnixMilli(at), e.clock().Now().Add(contract.SyncPauseMaxMs*time.Millisecond)
		e.pausedUntil = minTime(until, most)
	}
}

// goOn ends what a pause left to do: its looks changed nothing (lookPaused), so everything is looked at again.
func (e *engine) goOn() {
	if e.pausedLook {
		e.pausedLook, e.fullDue = false, true
	}
}

// lookPaused looks at what changed while the folder is paused, and counts it. It sends, fetches, renames and records nothing.
func (e *engine) lookPaused(ctx context.Context) {
	if e.ensureRoot() != nil || !e.meta.Materialized {
		return
	}
	now := e.clock().Now()
	full := e.fullDue && !e.pausedLook || !now.Before(e.rescanAt)
	dirty, lost := e.takeDirty(full)
	defer func() {
		e.mu.Lock()
		e.taken = nil
		e.mu.Unlock()
	}()
	if full = full || lost; !full && len(dirty) == 0 {
		return
	}
	e.pausedLook = true
	var dirs []string
	if full {
		e.rescanAt = now.Add(e.s.opts.FullRescanInterval)
	} else {
		dirs = e.scanDirs(dirty)
	}
	out, err := e.look(full, dirs)
	if err == nil {
		_, err = e.hashItems(ctx, out)
	}
	switch {
	case err != nil || e.shifted():
		e.rescanAt = now.Add(contract.ReconnectMaxMs * time.Millisecond)
		e.log.Warn("looking at a paused folder", "err", err)
	case out.full && e.suddenlyEmpty(out) && e.mine() == nil:
		e.rootIssue = "empty"
	default:
		e.noteWaiting(out, dirty)
		e.noteOwed(out, e.seenPaused(out))
	}
}

// seenPaused are the changes that diff would make of out, by path and kind only. A folder that is gone stands for what was in it.
func (e *engine) seenPaused(out *scanOut) (list []change) {
	if e.mine() != nil && e.suddenlyEmpty(out) {
		return nil // all of it comes again after the pause (fillAgain)
	}
	for p, it := range out.items {
		r := e.recs[p]
		if it.unstable || e.reviewHeld(p) || out.leftAlone(p) || r.left() && it.st.Kind == kindDir && it.st.Ino == r.Local.Ino {
			continue
		}
		isFile := it.kind() == contract.EntryFile
		if r.remote() && r.Kind == it.kind() && (r.observed() && unchanged(it.st, r.Local) || sameContent(it, r)) && (!isFile || it.st.exec() == r.Exec) {
			continue
		}
		list = append(list, change{path: p, op: contract.OpPut})
	}
	gone := func(p string) bool {
		r := e.recs[p]
		return p != "" && r.observed() && r.remote() && out.items[p] == nil && out.covers(p) && !out.excludedAt(p) && !e.reviewHeld(p) &&
			!e.packedAway(p) && !e.away(p, r.Local)
	}
	for p := range e.recs {
		if gone(p) && !gone(parentOf(p)) {
			list = append(list, change{path: p, op: contract.OpDelete})
		}
	}
	return list
}

// endWarnings ends the warnings of copies that a lost lease made once the last of them is gone, or has another name, and those
// of a git that let go while nothing of it waited any more.
func (e *engine) endWarnings() {
	for _, g := range e.warnedKeys(contract.WarnGitLocked) {
		if !e.indexLocked(g) {
			e.gitUnlocked(g)
		}
	}
	for place, copies := range e.lossCopies {
		copies = slices.DeleteFunc(copies, func(p string) bool {
			st, err := e.lstatPath(p)
			return err == nil && st.Kind == kindNone
		})
		if e.lossCopies[place] = copies; len(copies) == 0 {
			delete(e.lossCopies, place)
			e.dropWarn(contract.WarnLeaseLostEdits, place)
		}
	}
}
