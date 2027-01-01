package sync

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// statusData is the published view of an engine, guarded by engine.mu.
type statusData struct {
	state       contract.SyncState
	pendingUp   int64
	pendingDown int64
	oldestUp    int64 // when the oldest change of pendingUp was found, in ms
	// pendingDown is what the round that runs has still to bring (toCome) and what waits for another try (waitDown), and at
	// least leastDown: 1 while a newer position is known (countDown).
	toCome, waitDown, leastDown int64
	pausedFor                   contract.SyncPauseReason
	pausedUntil                 int64
	lastErr                     *contract.ErrorBody
	noRight                     string                // engine.noRight
	shortFor                    contract.JobResultWhy // why short and shortWhole wait
	waiting                     *contract.SyncWaiting
	behind                      map[string]bool // the projects of which something waits here (Behind); never changed in place
	inside                      map[string]bool // those in the folder of one of them that do not wait (spaceMeta.Inside), as behind
	short                       []string        // the units of single files that have no room (nameWaits), for Unsent
	shortWhole                  []string        // and those of whole projects, for the same
	warnings                    map[string]contract.Warning
	guards                      []contract.LocalGuard
	reviews                     []ReviewItem
	flushCopies                 []string
	inUse                       []string // versions of others that a program keeps from this disk
	unsent                      []string // stuckNames when the last round ended
	wrote                       []string // the files that went up with the last flush and were other ones at its end
	lastSyncAt                  int64
	// noSpace: a remote version waits because the disk is full (Apply and WaitApplied fail fast).
	noSpace bool
	// whole: nothing that changed here is missing in unsent.
	whole bool
}

// SpaceReport is the per-space status beyond contract.NamespaceSyncStatus: the daemon's
// DaemonSpaceStatus and guards (config.md §3), device.status warnings, and the review queue.
type SpaceReport struct {
	SpaceID          string
	Path             string
	State            contract.SyncState
	AppliedSeq       int64
	PendingUploads   int64
	PendingDownloads int64
	LastSyncAt       *int64
	LastError        *contract.ErrorBody
	Guards           []contract.LocalGuard
	Warnings         []contract.Warning
	Reviews          []ReviewItem
}

func (e *engine) status() contract.NamespaceSyncStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.view()
}

// view is the status as it was published; e.mu is held.
func (e *engine) view() contract.NamespaceSyncStatus {
	e.touchSync()
	st := contract.NamespaceSyncStatus{Namespace: e.ns, State: e.st.state, AppliedSeq: e.applied, PendingUploads: e.st.pendingUp,
		PendingDownloads: e.st.pendingDown, LastError: e.lastError(), Waiting: e.st.waiting, LastSyncAt: atOrNil(e.st.lastSyncAt)}
	st.Projects, st.Counting = e.within(), e.st.leastDown > e.st.toCome+e.st.waitDown
	st.OldestPendingAt = atOrNil(min(e.st.oldestUp, e.clock().Now().UnixMilli())) // not in the future of a clock that was set back
	if e.st.state == contract.SyncPaused {
		st.PausedReason = contract.SyncPauseReason(e.st.pausedFor)
		st.PausedUntil = atOrNil(e.st.pausedUntil)
	}
	if n := int64(len(e.refusals)); n > 0 {
		st.Problems, st.ProblemCount = e.problems(), &n
	}
	return st
}

// lastError is what the status says of the last round; e.mu is held.
func (e *engine) lastError() *contract.ErrorBody {
	if e.st.noRight != "" {
		return errNoRight(e.st.noRight)
	}
	return e.st.lastErr
}

// atOrNil is a time in ms for the status, nil for 0.
func atOrNil(at int64) *int64 {
	if at == 0 {
		return nil
	}
	return &at
}

func (e *engine) report() SpaceReport {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.touchSync()
	r := SpaceReport{SpaceID: e.ns, Path: e.root, State: e.st.state, AppliedSeq: e.applied,
		PendingUploads: e.st.pendingUp, PendingDownloads: e.st.pendingDown, LastError: e.lastError(), LastSyncAt: atOrNil(e.st.lastSyncAt),
		Guards: append([]contract.LocalGuard(nil), e.st.guards...), Reviews: append([]ReviewItem(nil), e.st.reviews...)}
	keys := make([]string, 0, len(e.st.warnings))
	for k := range e.st.warnings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		r.Warnings = append(r.Warnings, e.st.warnings[k])
	}
	return r
}

// publish copies the loop-owned state into the status fields.
func (e *engine) publish() {
	guards := []contract.LocalGuard{}
	if e.rootIssue != "" {
		var n int64
		for _, r := range e.recs {
			if r.observed() && r.Kind != contract.EntryDir {
				n++
			}
		}
		guards = append(guards, contract.LocalGuard{SpaceID: e.ns, Reason: contract.LocalGuardRootMissing, DeleteCount: n})
	}
	// Every held guard is one the router holds (409 mass_delete_guard): it keeps the router's reason.
	for _, g := range e.meta.Guards {
		id, reason := g.ConfirmationID, g.Reason
		if reason == "" {
			reason = string(contract.GuardServerThreshold) // an answer without a reason
		}
		guards = append(guards, contract.LocalGuard{SpaceID: e.ns, Reason: reason, DeleteCount: g.DeleteCount, ChangeCount: g.ChangeCount, ConfirmationID: &id})
	}
	e.noteSigned()
	reviews, waiting := e.reviewList(), e.waiting()
	e.nameWaits()
	e.noteKept()
	var inUse []string
	for _, p := range e.warnedKeys(contract.WarnUnsafePath) {
		if e.unsafeRule(p) == "in_use" { // another device's version of it is not on this disk (D-424)
			inUse = append(inUse, p)
		}
	}
	e.oweUnread(e.unreadPaths())
	// One warning per space while remote versions wait for room on the disk (D-320): it names the
	// first of them and says how many wait.
	if n := len(e.noSpace); n > 0 {
		first := ""
		for p := range e.noSpace {
			if first == "" || p < first {
				first = p
			}
		}
		e.warn(contract.WarnUnsafePath, diskFullKey, skipMessages["disk_full"], map[string]any{"path": first, "rule": "disk_full", "count": n})
	} else {
		e.clearWarn(contract.WarnUnsafePath, diskFullKey)
	}
	behind := map[string]bool{}
	if e.scans == 0 {
		maps.Copy(behind, e.meta.First) // the first scan finds what is left of them
	}
	moving := false
	var short, shortWhole []string
	in := e.projects()
	for unit := range e.firstSums {
		if _, alone := e.lone[unit]; alone && e.told[unit] {
			short = append(short, unit)
		} else if e.told[unit] {
			shortWhole = append(shortWhole, unit)
		}
		behind[e.unitProject(in, unit)] = true
		moving = moving || waiting == nil || !e.told[unit] // what waits for room can wait for days
	}
	if e.denied {
		if e.behindNew {
			e.behindNew, e.behindOf = false, map[string]bool{}
			for _, c := range e.pending {
				e.behindOf[in.of(c.path, c.kind == contract.EntryDir)] = true
			}
		}
		maps.Copy(behind, e.behindOf)
	}
	level, down := e.level(), int64(len(e.deferred)+len(e.refetch)+len(e.stand.still)+e.soonBack())
	e.mu.Lock()
	up, oldest := int64(len(e.owed)), e.oldest()
	// A name that changed while something was on its way may be the next one to send: no idle before it was looked at.
	soon := level && !moving && up == int64(e.owedFirsts) && e.st.toCome+down == 0 && e.st.state != contract.SyncIdle
	e.mu.Unlock()
	if up == 0 || soon || e.backoff > 0 { // or no round gets as far as to look at the folder
		if n, since := e.putOff(soon); n > 0 {
			up += n
			oldest = cmp.Or(oldest, since)
		}
	}
	stuck := e.stuckNames()
	e.mu.Lock()
	e.touchSync()
	e.st.guards, e.st.reviews, e.st.inUse, e.st.behind, e.st.unsent = guards, reviews, inUse, behind, stuck
	e.st.inside, e.st.short, e.st.shortWhole, e.st.shortFor = maps.Clone(e.meta.Inside), short, shortWhole, contract.JobResultNoRoom
	if waiting != nil && waiting.For == contract.WaitForDay {
		e.st.shortFor = contract.JobResultDay
	}
	e.st.whole = e.looked && len(e.urgent) == 0
	e.st.noRight = e.noRight
	e.st.waiting, e.st.pendingUp, e.st.oldestUp, e.st.pausedFor, e.st.pausedUntil = waiting, up, oldest, "", 0
	if e.st.waitDown = down; e.head > e.known {
		e.st.leastDown = 1
	} else {
		e.st.leastDown = 0
	}
	e.countDown()
	if r := contract.SyncPauseReason(e.paused); r == contract.SyncPauseUser || r == contract.SyncPauseSpaceTooLarge {
		if e.st.pausedFor = r; !e.pausedUntil.IsZero() {
			e.st.pausedUntil = e.pausedUntil.UnixMilli()
		}
	}
	if full := len(e.noSpace) > 0; full != e.st.noSpace {
		e.st.noSpace = full
		if full { // wake WaitApplied callers
			close(e.appliedCh)
			e.appliedCh = make(chan struct{})
		}
	}
	e.st.state = e.stateNow(level, moving)
	e.touchSync()
	e.mu.Unlock()
	e.tell()
}

// state is the state that was published last.
func (e *engine) state() contract.SyncState {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.state
}

// countDown works out the changes of others that are not on this disk yet; e.mu is held.
func (e *engine) countDown() { e.st.pendingDown = max(e.st.toCome+e.st.waitDown, e.st.leastDown) }

// showApply tells how many changes of the router a round has still to bring (arrived lowers the number).
func (e *engine) showApply(changes int) {
	e.mu.Lock()
	e.st.toCome = int64(changes)
	e.mu.Unlock()
	e.publish()
}

// arrived counts changes that are here now, or that need no download.
func (e *engine) arrived(changes int) {
	e.mu.Lock()
	e.st.toCome = max(e.st.toCome-int64(changes), 0)
	e.countDown()
	e.mu.Unlock()
	e.tell()
}

// putOff counts the files, up to pendingPathsMax, that wait for a round because the folder has not come to rest for longer
// than a debounce, and says since when. It looks once a debounce. now: what the watcher named counts at once.
func (e *engine) putOff(now bool) (files, since int64) {
	at, step := e.clock().Now(), e.s.opts.FileSyncDebounce
	e.mu.Lock()
	var names []string
	switch {
	case e.dirtySince.IsZero() || !now && at.Sub(e.dirtySince) <= step:
		e.putOffAt, e.putOffN = time.Time{}, 0
	case at.Sub(e.putOffAt) >= step || now && e.putOffN == 0:
		names, e.putOffAt, e.putOffN = slices.Collect(maps.Keys(e.dirty)), at, 0
	}
	if now && e.dirtyAll { // nobody knows what changed
		names, e.putOffN = nil, 1
	}
	names = slices.DeleteFunc(names, func(name string) bool { return e.owed[nfc(name)] != nil }) // counted already
	if !e.dirtySince.IsZero() {
		since = e.dirtySince.UnixMilli()
	}
	e.mu.Unlock()
	in := e.projects()
	for _, name := range names {
		if e.fs != nil && e.putOffN < contract.PendingPathsMax && e.changed(in, name, now) {
			e.putOffN++
		}
	}
	return e.putOffN, since
}

func (e *engine) setLastError(err error) {
	var body *contract.ErrorBody
	if err != nil {
		var ce *contract.Error
		if !errors.As(err, &ce) {
			ce = contract.NewError(contract.CodeInternal, err.Error())
			if at := (*fs.PathError)(nil); errors.As(err, &at) && at.Path != "" {
				ce.Details = map[string]any{"path": at.Path}
			}
		}
		b := ce.Body()
		body = &b
	}
	e.mu.Lock()
	if body == nil {
		body = e.refusal // a file that the router refused is still only here
	}
	if body == nil && e.smallWaits() {
		b := routerFull().Body()
		body = &b
	}
	e.st.lastErr = body
	e.mu.Unlock()
}

func warnKey(code contract.WarningCode, key string) string { return string(code) + "\x00" + key }

// diskFullKey is the key of the one unsafe_path warning that says the disk is full. It is no valid
// path, so it is neither fetched again at full rescans (retryUnsafe) nor kept with the state.
const diskFullKey = "\x00disk_full"

// skippedChange is a remote change that was not written here and that full rescans try again: the
// rule and the message of its unsafe_path warning. The engine keeps them with its state
// (spaceMeta.Skipped), so a restarted daemon still reports them and its first scan tries them
// again; in memory only, a restart would leave the file as it is with no sign (D-320).
type skippedChange struct {
	Rule    string `json:"rule,omitempty"`
	Message string `json:"message"`
	// Database: a program has this database open. Own: only a change of this device waits for that, and no version of another.
	Database bool `json:"database,omitempty"`
	Own      bool `json:"own,omitempty"`
}

// skippedChanges are the unsafe_path warnings keyed by a valid path.
func (e *engine) skippedChanges() map[string]skippedChange {
	prefix := string(contract.WarnUnsafePath) + "\x00"
	e.mu.Lock()
	defer e.mu.Unlock()
	var out map[string]skippedChange
	for k, w := range e.st.warnings {
		p, ok := strings.CutPrefix(k, prefix)
		if !ok || pathRule(p) != "" {
			continue
		}
		if out == nil {
			out = map[string]skippedChange{}
		}
		rule, _ := w.Details["rule"].(string)
		db := w.Details["database"] == true
		out[p] = skippedChange{Rule: rule, Message: w.Message, Database: db, Own: db && !e.theirDBs[p]}
	}
	return out
}

// restoreSkipped raises the warnings of the changes a previous run did not write.
func (e *engine) restoreSkipped() {
	for p, s := range e.meta.Skipped {
		details := map[string]any{"path": p}
		if s.Rule != "" {
			details["rule"] = s.Rule
		}
		if s.Database {
			details["database"] = true
		}
		e.warn(contract.WarnUnsafePath, p, s.Message, details)
	}
}

// warn sets a warning (replacing one with the same code and key).
func (e *engine) warn(code contract.WarningCode, key, message string, details map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if details == nil {
		details = map[string]any{}
	}
	e.st.warnings[warnKey(code, key)] = contract.Warning{Code: code, Message: message, Details: details}
	e.warnGen++
}

// unwarn removes the warning at key k of the map; e.mu is held.
func (e *engine) unwarn(k string) {
	if _, ok := e.st.warnings[k]; ok {
		delete(e.st.warnings, k)
		e.warnGen++
	}
}

// clearWarn removes one warning; key "" removes every warning of code.
func (e *engine) clearWarn(code contract.WarningCode, key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if key != "" {
		e.unwarn(warnKey(code, key))
		return
	}
	for k := range e.st.warnings {
		if strings.HasPrefix(k, string(code)+"\x00") {
			e.unwarn(k)
		}
	}
}

// dropWarn removes the warning of code with exactly this key, the empty one too.
func (e *engine) dropWarn(code contract.WarningCode, key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.unwarn(warnKey(code, key))
}

// warned reports whether a warning of code with key is set.
func (e *engine) warned(code contract.WarningCode, key string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.st.warnings[warnKey(code, key)]
	return ok
}

// unsafeRule is the rule of the unsafe_path warning at p, "" when there is none.
func (e *engine) unsafeRule(p string) string { return e.warnRule(contract.WarnUnsafePath, p) }

// warnRule is unsafeRule for any code.
func (e *engine) warnRule(code contract.WarningCode, key string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	rule, _ := e.st.warnings[warnKey(code, key)].Details["rule"].(string)
	return rule
}

// warnedKeys lists the keys of the warnings of code.
func (e *engine) warnedKeys(code contract.WarningCode) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for k := range e.st.warnings {
		if key, ok := strings.CutPrefix(k, string(code)+"\x00"); ok {
			out = append(out, key)
		}
	}
	return out
}

// clearPathWarns removes the path-keyed warnings of code for p and the keys below it.
func (e *engine) clearPathWarns(code contract.WarningCode, p string) {
	prefix := warnKey(code, p)
	e.mu.Lock()
	defer e.mu.Unlock()
	for k := range e.st.warnings {
		if k == prefix || strings.HasPrefix(k, prefix+"/") || strings.HasPrefix(k, prefix+"\x00") {
			e.unwarn(k)
		}
	}
}

func (e *engine) pendingPaths() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := slices.Concat(e.st.inUse, e.st.flushCopies)
	for p, o := range e.owed {
		// What waits with a first copy is nowhere else on a server; a new folder stands for what is in it.
		above := e.owed[parentOf(p)]
		if !o.first || !e.laptop() && !(above != nil && above.first && !above.gone) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// unsentPaths asks the engine goroutine, which knows the rules and what went up (unsentNames). When it does not answer within
// unsentNamesWaitMs (it reads a huge file), the watcher's names, those that its last round left and the files that changed while
// the last flush sent them stand for it, but for those that no computer ever syncs.
func (e *engine) unsentPaths() []string {
	ctx, cancel := context.WithTimeout(context.Background(), contract.UnsentNamesWaitMs*time.Millisecond)
	defer cancel()
	res := make(chan []string, 1)
	if err := e.callFirst(ctx, func(context.Context) error { res <- e.unsentNames(); return nil }); err == nil {
		return <-res
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	names := slices.Concat(e.st.unsent, e.st.wrote, e.taken) // the round that runs has not said yet what became of the last ones
	for name := range e.dirty {
		names = append(names, name)
	}
	for _, name := range names {
		if p := nfc(name); p != "" && pathRule(p) == "" && !contract.IsNeverSynced(p) && lastMatch(builtinPatterns, p, false) <= 0 {
			out = append(out, p)
		}
	}
	return firstPaths(out)
}

// unreadPaths are the paths that wait on a Windows PC because a program keeps something from being read (D-424): those
// files, the ignore files whose folders wait, the new versions that wait with one of them, and what a lost run left there.
func (e *engine) unreadPaths() []string {
	paths := slices.AppendSeq(slices.Collect(maps.Keys(e.inUse)), maps.Values(e.unreadRules))
	for p, named := range e.heldUp {
		if named {
			paths = append(paths, p)
		}
	}
	for _, l := range e.meta.Losses {
		if p := l.place(); p != "" && l.look.tries > 0 {
			paths = append(paths, p)
		}
	}
	return paths
}

// movingNames are the files that changed while a round read or sent them, and those that never stand still.
func (e *engine) movingNames() (names []string) {
	for _, waits := range []map[string]bool{e.left, e.busy} {
		for p := range waits {
			names = append(names, e.localPath(p))
		}
	}
	return names
}

// stuckNames are the files that a round could not read or send as they are, without another look at the disk.
func (e *engine) stuckNames() []string { return append(e.movingNames(), e.unreadPaths()...) }

// unsentNames are the files whose latest bytes are nowhere but here: they changed while a round read or sent them, they
// never stand still, they changed since, or nobody can read them now (state.md §4.1). No name that stays on this device.
func (e *engine) unsentNames() []string {
	if e.fs == nil {
		return nil
	}
	names := append(e.wrote(), e.movingNames()...)
	e.mu.Lock()
	for name := range e.dirty {
		names = append(names, name)
	}
	e.mu.Unlock()
	sort.Strings(names)
	defer e.endBig()
	out, in := append(e.unreadPaths(), e.waitsUnread()...), e.projects()
	for i, name := range names {
		if len(out) < contract.PendingPathsMax && (i == 0 || name != names[i-1]) && e.changed(in, name, false) {
			out = append(out, nfc(name))
		}
	}
	return firstPaths(out)
}

func firstPaths(paths []string) []string {
	sort.Strings(paths)
	paths = slices.Compact(paths)
	return paths[:min(len(paths), contract.PendingPathsMax)]
}

// changed reports whether the local path name has something that would go up and did not: a new or another version, or
// a delete. What goes with the first copy of its project counts only with firsts.
func (e *engine) changed(in projects, name string, firsts bool) bool {
	p := nfc(name)
	if p == "" || pathRule(p) != "" {
		return false
	}
	r := e.recs[p]
	excluded := func(dir bool) bool {
		d := e.upRules.decide(p, dir)
		return d.excluded && !(r != nil && e.rules.overrideEntry(d, r.NSO))
	}
	if e.fs.windows && excluded(false) && excluded(true) {
		return false // whatever it is, and nobody opens it to find that out (walk)
	}
	st, err := e.fs.lstat(name)
	if err != nil || st.Kind != kindNone && !st.Kind.syncs() || st.Size > maxFileBytes && !r.remote() || e.reviewHeld(p) || e.staysOut(p) ||
		e.blockedBy(p, false) != nil || slices.ContainsFunc(e.pending, func(c change) bool { return c.path == p }) {
		return false // the last ones wait for a lock or a guard (pendingPaths)
	}
	if excluded(st.Kind == kindDir) {
		return false
	}
	if e.leftToData(p, name, st) {
		return false // a move waits for no big file
	}
	if !firsts && e.inFirst(in, p, st) {
		return false // goes with its project, and a flush is complete without that (state.md §2.5)
	}
	if st.Kind == kindNone {
		return r.observed() && r.remote() && !e.away(p, r.Local)
	}
	if _, no := e.refusedAt(p, st); no || st.Kind == kindFile && e.settingsSecret(p, name) {
		return false
	}
	// The disk of a Windows PC has no executable bit (windowsFile).
	return !r.observed() || !unchanged(st, r.Local) || st.Kind == kindFile && !e.fs.windows && st.exec() != r.Exec
}

func (s *Syncer) sortedEngines() []*engine {
	list := s.engineList()
	sort.Slice(list, func(i, j int) bool { return list[i].ns < list[j].ns })
	return list
}

// Report returns the status of every space beyond Status: state, guards, warnings and reviews.
func (s *Syncer) Report() []SpaceReport {
	out := []SpaceReport{}
	for _, e := range s.sortedEngines() {
		out = append(out, e.shownReport(e.report()))
	}
	return out
}

// Warnings are the current warnings of every space for device.status (seam S10); details carry
// the spaceId so equal warnings of two spaces stay apart.
func (s *Syncer) Warnings() []contract.Warning {
	out := []contract.Warning{}
	for _, e := range s.sortedEngines() {
		for _, w := range e.shownReport(e.report()).Warnings {
			if _, ok := w.Details["spaceId"]; !ok {
				d := make(map[string]any, len(w.Details)+1)
				maps.Copy(d, w.Details)
				d["spaceId"] = e.ns
				w.Details = d
			}
			out = append(out, w)
		}
	}
	return out
}

// Guards are the local guards of every space (root_missing, and the guards the router holds for
// this device's commits with their own reason) for device.status sync.guards and DaemonStatus.
func (s *Syncer) Guards() []contract.LocalGuard {
	out := []contract.LocalGuard{}
	for _, e := range s.sortedEngines() {
		out = append(out, e.report().Guards...)
	}
	return out
}

var _ contract.BehindTeller = (*Syncer)(nil)

// Behind implements contract.BehindTeller, as of the last round.
func (s *Syncer) Behind(ns, rel string) bool {
	e := s.engine(ns)
	if e == nil {
		return false
	}
	e.mu.Lock()
	behind, inside := e.st.behind, e.st.inside
	e.mu.Unlock()
	if len(behind) == 0 {
		return false
	}
	in := projects{behind, inside, func(dir string) bool {
		_, err := os.Lstat(filepath.Join(e.root, filepath.FromSlash(dir), ".git"))
		return err == nil
	}, map[string]bool{}}
	_, is := behind[in.of(strings.Join(cleanFirstPaths([]string{rel}), ""), true)]
	return is
}

// PendingPaths lists the paths of ns not yet committed, the conflict copies the last Flush made for
// lock-blocked changes, and UnsentPaths (handoff.md §2.1 R4/R6 continuation.pendingPaths, CR-16).
func (s *Syncer) PendingPaths(ns string) []string {
	if e := s.engine(ns); e != nil {
		out := e.shown(append(e.unsentPaths(), e.pendingPaths()...))
		sort.Strings(out)
		return slices.Compact(out)
	}
	return nil
}

// UnsentPaths lists the first paths of ns whose latest bytes are nowhere but here (contract.Syncer, D-608).
func (s *Syncer) UnsentPaths(ns string) []string {
	if e := s.engine(ns); e != nil {
		return e.shown(e.unsentPaths())
	}
	return nil
}

// LongestPath is the path of ns with the most characters on this disk, as Windows counts them
// (UTF-16): "" when ns is unknown or has no files yet, or when ctx ends before its engine answers
// (lunafold doctor, D-426).
func (s *Syncer) LongestPath(ctx context.Context, ns string) string {
	e := s.engine(ns)
	if e == nil {
		return ""
	}
	found := make(chan string, 1)
	_ = e.call(ctx, func(context.Context) error {
		longest, most := "", 0
		for p, r := range e.recs {
			n := 0
			for _, c := range p {
				n += utf16.RuneLen(c)
			}
			if n > most && r.observed() {
				longest, most = p, n
			}
		}
		if longest != "" && e.fs != nil {
			longest = filepath.Join(e.fs.root, filepath.FromSlash(e.localPath(longest)))
		}
		found <- longest
		return nil
	})
	select {
	case p := <-found:
		return p
	default:
		return ""
	}
}

// ScriptsWithCRLF lists the synced scripts of ns whose first line ends with CRLF: Linux looks for an interpreter with a \r in
// its name and finds none (lunafold doctor, D-859). Only a file that is executable or named like a shell script is looked at.
func (s *Syncer) ScriptsWithCRLF(ctx context.Context, ns string) []string {
	e := s.engine(ns)
	if e == nil {
		return nil
	}
	var scripts []string
	root := ""
	if e.call(ctx, func(context.Context) error {
		if e.fs == nil {
			return nil
		}
		root = e.fs.root
		for p, r := range e.recs {
			if r.observed() && r.Kind == contract.EntryFile && !inGit(p) && (r.Exec || strings.HasSuffix(p, ".sh")) {
				scripts = append(scripts, e.localPath(p))
			}
		}
		return nil
	}) != nil {
		return nil
	}
	slices.Sort(scripts)
	return slices.DeleteFunc(scripts, func(p string) bool {
		return ctx.Err() != nil || !crlfScript(filepath.Join(root, filepath.FromSlash(p)))
	})
}

func crlfScript(name string) bool {
	f, err := os.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 256) // Linux reads no more of the line
	n, _ := io.ReadFull(f, head)
	line, _, ended := bytes.Cut(head[:n], []byte("\n"))
	return ended && bytes.HasPrefix(line, []byte("#!")) && bytes.HasSuffix(line, []byte("\r"))
}

// DownloadedBytes is the number of bytes ns has downloaded so far; with AppliedSeq it is the
// progress measure of the handoff stall check (handoff.md §2.2 A2).
func (s *Syncer) DownloadedBytes(ns string) int64 {
	if e := s.engine(ns); e != nil {
		return e.downloaded.Load()
	}
	return 0
}
