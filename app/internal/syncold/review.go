package sync

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Review kinds.
const (
	// reviewProtected: a machine's change to a protected path, not materialized (state.md §10.4).
	reviewProtected = "protected"
	// reviewRules: another principal's rule-file change, materialized; uploads keep the laptop's
	// own rules until accepted (state.md §10.1).
	reviewRules = "rules"
)

// ReviewItem is a remote change waiting for `lunafold review` on a laptop.
type ReviewItem struct {
	Namespace string
	Path      string
	Kind      string // "protected" or "rules"
	Writer    string // device id of the writer
	Seq       int64
	// Entry is the remote entry; nil when the change deletes the path.
	Entry *contract.Entry
	// Stamp is that of the change (state.md §18.1); 0: nobody signed it.
	Stamp int64
}

// same says whether it is the same change of the path: by whom, with which stamp and what it holds.
func (r ReviewItem) same(o reviewItem) bool {
	return r.Writer == o.Writer && r.Stamp == o.K.Stamp && r.ContentID() == entryContent(o.Entry) && (r.Entry == nil) == (o.Entry == nil)
}

// ContentID names what the change holds; "" for a delete, a folder, and a file from before --recover.
func (r ReviewItem) ContentID() string { return entryContent(r.Entry) }

func entryContent(e *contract.Entry) string {
	if e == nil {
		return ""
	}
	return e.ContentID
}

func (e *engine) addReview(it applyItem, kind string) {
	if e.meta.Reviews == nil {
		e.meta.Reviews = map[string]reviewItem{}
	}
	ri := reviewItem{Path: it.path, Kind: kind, Entry: it.entry, Writer: it.writer, Seq: it.seq, Signed: it.signed, K: it.k}
	if old, ok := e.meta.Reviews[it.path]; ok && old.Kind == reviewProtected && kind == reviewProtected {
		ri.Restore = old.Restore // a failed restore's version: the next reject still puts it back
	}
	if it.entry == nil && kind == reviewProtected {
		ri.Whole = e.goesWith(it.path)
	}
	e.meta.Reviews[it.path] = ri
	e.metaDirty = true
	if ri.Whole != "" {
		if it.path != joinPath(ri.Whole, "HEAD") {
			return // the question about a repository is there once
		}
		for p, r := range e.meta.Reviews { // the file .git that leads there can wait since before
			if r.Whole == "" && e.deleteHeld(p) {
				r.Whole = e.goesWith(p)
				e.meta.Reviews[p] = r
			}
		}
	}
	e.reviewWarning()
}

// goesWith is the submodule or the linked worktree with which another device's delete of p goes (goesWhole): p is in it, or is the file .git
// that leads there.
func (e *engine) goesWith(p string) string {
	if baseOf(p) == ".git" {
		p = joinPath(e.leadsIn(p), "HEAD")
	}
	return e.goesWhole(p)
}

func (e *engine) dropReview(p string) {
	if _, ok := e.meta.Reviews[p]; ok {
		delete(e.meta.Reviews, p)
		e.metaDirty = true
		e.reviewWarning()
	}
}

// reviewHeld reports a protected path whose remote change waits for review: local changes to it
// wait too (a commit would silently overwrite the pending change).
func (e *engine) reviewHeld(p string) bool {
	r, ok := e.meta.Reviews[p]
	return ok && r.Kind == reviewProtected
}

// askNoMore has what waited for the owner in part, a submodule or a linked worktree inside a .git, come after all once it is not protected
// there any more: the HEAD of part is on this disk now, or it went (protects).
func (e *engine) askNoMore(ctx context.Context, part string) {
	if !e.isPart(part) {
		return
	}
	was := len(e.meta.Reviews)
	for p, r := range e.meta.Reviews {
		if r.Kind == reviewProtected && isUnder(p, part) && !e.reviewable(ctx, p, r.Writer, r.Entry) {
			delete(e.meta.Reviews, p)
			e.refetch[p] = false
		}
	}
	if len(e.meta.Reviews) < was {
		e.metaDirty = true
		e.reviewWarning()
	}
}

// deleteHeld reports whether the delete of p waits for the owner's yes.
func (e *engine) deleteHeld(p string) bool { return e.reviewHeld(p) && e.meta.Reviews[p].Entry == nil }

// wholeOf is the submodule or the linked worktree with which the delete of p waits for the owner (goesWith). "": p is a question of its own.
func (e *engine) wholeOf(p string) string {
	if whole := e.meta.Reviews[p].Whole; whole != "" && e.deleteHeld(joinPath(whole, "HEAD")) {
		return whole
	}
	return ""
}

// heldWith lists the deletes that wait with part (wholeOf).
func (e *engine) heldWith(part string) (held []reviewItem) {
	for p, r := range e.meta.Reviews {
		if e.wholeOf(p) == part {
			held = append(held, r)
		}
	}
	return held
}

// refuseDeletes takes back the deletes of paths, which another device made: the next scan sends to the router what is here, on top of them.
func (e *engine) refuseDeletes(paths ...string) {
	for _, p := range paths {
		e.took(applyItem{path: p, signedItem: signedItem{k: e.meta.Reviews[p].K}})
		delete(e.meta.Reviews, p)
		e.delRec(p)
		e.markDirty(p)
	}
	e.metaDirty = true
	e.reviewWarning()
}

// decideWhole is the owner's answer to a server's delete of part, a submodule or a linked worktree: with a yes all of it goes, but for work
// in there that the server had not seen (repoStays), and with a no all of it stays and goes back to every device (state.md §10.4).
func (e *engine) decideWhole(ctx context.Context, part string, yes bool) error {
	if err := e.ensureRoot(); err != nil {
		return err
	}
	if !yes && !e.welcomed() {
		return errNoWelcome
	}
	var items []applyItem
	var paths []string
	writers := map[string]bool{}
	held := e.heldWith(part)
	slices.SortFunc(held, func(a, b reviewItem) int { return cmp.Compare(b.Path, a.Path) }) // what is in a folder before the folder
	for _, r := range held {
		items = append(items, applyItem{seq: r.Seq, path: r.Path, op: contract.OpDelete, writer: r.Writer, force: true, refetch: true, signedItem: signedItem{signed: r.Signed}})
		paths, writers[r.Writer] = append(paths, r.Path), true
	}
	if !yes {
		e.refuseDeletes(paths...)
		return e.scanAndUpload(ctx, false, paths, stepRescan)
	}
	if err := e.applyItems(ctx, items); err != nil {
		return err
	}
	for _, p := range paths {
		delete(e.meta.Reviews, p)
	}
	e.metaDirty = true
	e.reviewWarning()
	for w := range writers {
		if err := e.signYes(w); err != nil {
			return err
		}
	}
	return nil
}

// reviewWarning keeps warning protected_change_pending {paths} in step with the queue.
func (e *engine) reviewWarning() {
	var paths []string
	for _, r := range e.reviewList() {
		if r.Kind == reviewProtected {
			paths = append(paths, r.Path)
		}
	}
	if len(paths) == 0 {
		e.clearWarn(contract.WarnProtectedChangePending, "")
		return
	}
	e.warn(contract.WarnProtectedChangePending, "", "changes to protected files wait for `lunafold review`",
		map[string]any{"namespace": e.ns, "paths": paths})
}

// reviewList is what the owner is asked about. A submodule or a linked worktree that a server deletes is one question, with the path of its
// folder in the .git.
func (e *engine) reviewList() []ReviewItem {
	out := make([]ReviewItem, 0, len(e.meta.Reviews))
	for p, r := range e.meta.Reviews {
		if whole := e.wholeOf(p); whole != "" {
			if p != joinPath(whole, "HEAD") {
				continue
			}
			p = whole
		}
		out = append(out, ReviewItem{Namespace: e.ns, Path: p, Kind: r.Kind, Writer: r.Writer, Seq: r.Seq, Entry: r.Entry, Stamp: r.K.Stamp})
	}
	for _, p := range e.recovered() {
		out = append(out, ReviewItem{Namespace: e.ns, Path: p, Kind: reviewProtected})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (e *engine) reviewItem(p string) (reviewItem, error) {
	r, ok := e.meta.Reviews[p]
	if !ok {
		return reviewItem{}, contract.NewError(contract.CodeNotFound, "no review is pending for "+p).WithDetails(map[string]any{"path": p})
	}
	return r, nil
}

func anotherWaits(p string) error {
	return contract.NewError(contract.CodeConflict, "another change of "+p+" waits by now: look at it first").WithDetails(map[string]any{"path": p})
}

// acceptReview applies a held change: a protected path is materialized (or deleted); a rule file's
// change now also governs uploads. only: the change that the person said yes to, where he signed it.
func (e *engine) acceptReview(ctx context.Context, p string, only ...ReviewItem) error {
	if e.rulesFile(p) && e.reviewHeld(p) { // a rule taken back a moment ago would come back with it (takeBack)
		if err := e.scanAndUpload(ctx, false, []string{p}, stepRescan); err != nil {
			return err
		}
	}
	r, err := e.reviewItem(p)
	if err != nil {
		return err
	}
	if len(only) > 0 && !only[0].same(r) {
		return anotherWaits(p)
	}
	if err := e.ensureRoot(); err != nil {
		return err
	}
	if r.Kind == reviewRules {
		e.dropOwnRule(p)
		e.rulesChanged()
		return nil
	}
	// A path the disk holds under another name the space keeps apart (".mcp.jſon" where .mcp.json
	// is, on APFS) would overwrite that other path, or not be written at all: it stays held.
	if _, local, _, collision, err := e.diskName(p); err != nil {
		return err
	} else if collision {
		return contract.NewError(contract.CodeConflict, "this disk holds "+p+" as "+local+
			", another path of the space; accepting would overwrite it, so reject the change instead").
			WithDetails(map[string]any{"path": p, "localPath": local, "rule": "name_collision"})
	}
	it := applyItem{seq: r.Seq, path: p, op: contract.OpDelete, entry: r.Entry, writer: r.Writer, force: true, refetch: true,
		signedItem: signedItem{signed: r.Signed}}
	if r.Entry != nil {
		it.op = contract.OpPut
		if r.Entry.Kind == contract.EntryDir {
			it.op = contract.OpMkdir
		}
	}
	if err := e.applyItems(ctx, []applyItem{it}); err != nil {
		return err
	}
	if _, kept := e.meta.OwnRules[p]; kept && (it.entry == nil || e.onDisk(it)) {
		e.dropOwnRule(p) // the accepted version governs uploads too
		e.rulesChanged()
	}
	e.dropReview(p)
	return e.signYes(r.Writer)
}

// rejectReview keeps the laptop's version (state.md §10.4); a rule file gets the laptop's own copy
// back. The path becomes what the laptop's scans upload there (ownVersion). When the laptop keeps
// its entry local, holds the path under another name or never had it, the path gets back the
// remote version the laptop last applied (restore, files-api.md §8.4); when it deleted its copy, or
// has no version at all, the held version is deleted. A held version of another kind (a machine's
// folder over the laptop's file) is deleted first, in a commit of its own: a path changes kind only
// through a delete. The commits carry the held version as base and get none of the upload's
// conflict handling, so a reject the router refuses keeps the review and returns the error. message is
// that of the commits (takeBack), empty for the owner's reject.
func (e *engine) rejectReview(ctx context.Context, p, message string) error {
	r, err := e.reviewItem(p)
	if err != nil {
		return err
	}
	if err := e.ensureRoot(); err != nil {
		return err
	}
	if r.Kind == reviewRules {
		if own, ok := e.ownCopy(p); ok {
			if err := e.restoreOwnRule(p, own); err != nil {
				return err
			}
		}
		e.dropOwnRule(p)
		e.rulesChanged()
		e.markDirty(p)
		return e.scanAndUpload(ctx, false, nil, stepRescan)
	}
	if e.keepAgain(); e.keptPath(p) {
		e.dropReview(p) // nothing of a kept folder goes up, and its own version is on this disk: "Sync again" asks once more
		return nil
	}
	held := r.Entry
	base := contract.BaseAbsent()
	if held != nil {
		base = contract.BaseVersion(held.Version)
	}
	st, err := e.lstatPath(p)
	if err != nil {
		return err
	}
	own, override := false, false
	if st.Kind != kindNone {
		if own, override, err = e.ownVersion(p); err != nil {
			return err
		}
	}
	rec := e.recs[p]
	var put *change
	var restore *record
	switch {
	case own:
		c, err := e.localVersion(p, st, override)
		if err != nil {
			return err
		}
		put = &c
	case st.Kind == kindNone && rec.observed():
		// The laptop deleted its copy: its version is none.
	case rec.remote() && (held == nil || rec.Version < held.Version):
		restore = rec
	case r.Restore != nil:
		// A newer held version is deleted first, then this one restored.
		restore = r.Restore
	}
	var kind contract.EntryKind
	switch {
	case put != nil:
		kind = put.kind
	case restore != nil:
		kind = restore.Kind
	case held == nil:
		e.dropReview(p)
		return nil
	}
	if !e.welcomed() {
		return errNoWelcome
	}
	if restore != nil && held != nil && held.Kind != kind {
		if err := e.restorable(ctx, p, restore); err != nil {
			return err
		}
	}
	e.dropReview(p)
	deleted := false
	if held != nil && held.Kind != kind {
		del := change{path: p, name: e.localPath(p), op: contract.OpDelete, kind: held.Kind, base: base,
			recursive: held.Kind == contract.EntryDir, phase: phasePre, message: message, over: r.K.Stamp}
		if err = e.commitExact(ctx, del); err == nil {
			deleted, base = true, contract.BaseAbsent()
		}
	}
	switch {
	case err != nil:
	case put != nil:
		put.base, put.message, put.over = base, message, r.K.Stamp
		err = e.commitExact(ctx, *put)
	case restore != nil:
		err = e.restoreVersion(ctx, p, restore, base, r.K.Stamp)
	}
	if err != nil {
		// The path keeps its review; once the held version is deleted, the next reject restores.
		again := r.Restore
		if deleted {
			held, again = nil, restore
		}
		e.addReview(applyItem{seq: r.Seq, path: p, entry: held, writer: r.Writer, signedItem: signedItem{signed: r.Signed, k: r.K}}, reviewProtected)
		ri := e.meta.Reviews[p]
		ri.Restore = again
		e.meta.Reviews[p] = ri
	}
	return err
}

// localVersion is the change that commits the laptop's entry at p as the disk holds it.
func (e *engine) localVersion(p string, st localStat, override bool) (change, error) {
	it := &localItem{path: p, name: e.localPath(p), st: st, override: override}
	switch st.Kind {
	case kindFile:
		if e.fs.windows {
			if e.windowsFile(it, newGitIndexes(e)); it.link {
				break
			}
		}
		d, hst, err := e.hashFile(it.name)
		if err != nil {
			return change{}, err
		}
		if e.fs.windows {
			hst.Mode = it.st.Mode
		}
		it.digest, it.st = &d, hst
	case kindSymlink:
		t, err := e.fs.readlink(it.name)
		if err != nil {
			return change{}, err
		}
		it.target = t
	}
	c, ok := e.createChange(it, nil)
	if !ok {
		return change{}, contract.NewError(contract.CodeInternal, "sync: cannot read "+p)
	}
	if c.kind == contract.EntryFile && !e.secretsOK(c) { // saved with a key since ownVersion looked
		return change{}, contract.NewError(contract.CodeConflict, "sync: "+p+" changed while it was read; try again").
			WithDetails(map[string]any{"path": p})
	}
	return c, nil
}

// commitExact commits one change as it is, its blobs first, without the conflict copies, retries
// and adoptions of an upload round: a review decision reaches the router as decided, or fails.
func (e *engine) commitExact(ctx context.Context, c change) error {
	batch, err := e.sendBlobs(ctx, []change{c})
	if err != nil {
		return err
	}
	if len(batch) == 0 {
		return contract.NewError(contract.CodeConflict, "sync: "+c.path+" changed while it was read; try again").
			WithDetails(map[string]any{"path": c.path})
	}
	if e.leaseLostPending(batch) {
		return errLeaseLostPending
	}
	for batch = e.eachPath(batch); len(batch) > 0; {
		n := min(len(batch), contract.CommitMaxChanges)
		res, err := e.commit(ctx, batch[:n], false)
		if err != nil {
			return err
		}
		e.committed(batch[:n], res)
		batch = batch[n:]
	}
	return nil
}

// restorable fails unless the router still holds version rec of p, which may have left the history
// (state.md §7.2): a reject that deletes the held version before it restores checks this first.
func (e *engine) restorable(ctx context.Context, p string, rec *record) error {
	if rec.Kind == contract.EntryDir {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	page, err := e.s.deps.Storage.History(cctx, e.ns, contract.HistoryOptions{Path: p, BeforeSeq: rec.Version + 1, Limit: 1})
	if err != nil {
		return err
	}
	if len(page.Versions) == 0 || page.Versions[0].Seq != rec.Version || page.Versions[0].Entry == nil {
		return contract.NewError(contract.CodeNotFound, "the version of "+p+" this laptop last had is no longer in the history").
			WithDetails(map[string]any{"path": p, "seq": rec.Version})
	}
	return nil
}

// restoreVersion puts back version rec of p over base (a folder is made again) and records it with
// the local side as it was: the laptop's own entry there stays local. A version the laptop never
// had on its disk is fetched.
func (e *engine) restoreVersion(ctx context.Context, p string, rec *record, base *contract.Base, over ...int64) error {
	if rec.Kind == contract.EntryDir {
		return e.commitExact(ctx, change{path: p, name: e.localPath(p), op: contract.OpMkdir, kind: contract.EntryDir,
			st: rec.Local, base: base, phase: phaseMain, over: slices.Max(append(over, 0))})
	}
	if e.signs() {
		return e.sendVersion(ctx, p, rec, base, slices.Max(append(over, 0)))
	}
	done, err := e.mayName(ctx, []change{{op: contract.OpPut, path: p, kind: rec.Kind}})
	if err != nil {
		return err
	}
	defer done()
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	res, err := e.s.deps.Storage.Restore(cctx, e.ns, contract.RestoreRequest{IdempotencyKey: contract.NewULID(e.s.id.now()),
		Path: p, Seq: rec.Version, Base: base})
	if err != nil {
		return err
	}
	nr := *rec
	if len(res.Results) > 0 && res.Results[0].Entry != nil {
		nr.setRemote(res.Results[0].Entry)
	} else {
		nr.Version, nr.Writer = res.Seq, e.deviceID()
	}
	e.setRec(p, &nr)
	if !nr.observed() {
		e.refetch[p] = false
	}
	e.meta.LastCommit = max(e.meta.LastCommit, res.Seq)
	e.metaDirty = true
	e.noteHead(res.Seq)
	return nil
}

// sendVersion is restoreVersion with a Book: this computer sends the version that it had, as a change of its own (state.md §18.14). Its
// pieces are at the hub.
func (e *engine) sendVersion(ctx context.Context, p string, rec *record, base *contract.Base, over int64) error {
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	en, err := e.s.deps.Storage.EntryAt(cctx, e.ns, p, rec.Version)
	cancel()
	if err != nil {
		return err
	}
	if c := e.signed.check(incoming{Path: p, Entry: &en, Signed: en.Signed}); c.Why != "" || en.ContentID != rec.ContentID {
		return contract.NewError(contract.CodeNotFound, "the version of "+p+" this computer last had is no longer in the history").
			WithDetails(map[string]any{"path": p, "seq": rec.Version})
	}
	st := localStat{Kind: kindFile, Mode: 0o644, MtimeNs: en.MtimeMs * int64(time.Millisecond), Size: en.Size}
	if en.Exec {
		st.Mode = 0o755
	}
	batch := []change{{path: p, name: e.localPath(p), op: contract.OpPut, kind: en.Kind, st: st, target: en.Target, base: base, override: rec.NSO,
		digest: Digest{ContentID: en.ContentID, Size: en.Size, Chunks: en.Chunks}, phase: phaseMain, over: over}}
	res, err := e.commit(ctx, batch, false)
	if err != nil {
		return err
	}
	e.committed(batch, res)
	nr := *e.recs[p]
	nr.Local, nr.LocalName = rec.Local, rec.LocalName // what is here stays as it was
	if e.setRec(p, &nr); !nr.observed() {
		e.refetch[p] = false
	}
	return nil
}

// restoreOwnRule writes the laptop's own rule file content back (or removes the file).
func (e *engine) restoreOwnRule(p string, own ownRule) error {
	name := e.localPath(p)
	if own.Absent {
		return e.fs.remove(name, false)
	}
	_, err := e.fs.writeFile(name, false, 0, func(w ioWriter) error {
		_, err := w.Write([]byte(own.Data))
		return err
	}, nil)
	return err
}

// Reviews lists the remote changes of ns waiting for `lunafold review`.
func (s *Syncer) Reviews(ns string) []ReviewItem {
	if e := s.engine(ns); e != nil {
		return e.shownReport(e.report()).Reviews
	}
	return nil
}

// ReviewIn says whether a change at or below path waits for the owner's answer on this computer, also while a click on the folder
// is on its way: the click waits for the answer.
func (s *Syncer) ReviewIn(ns, path string) bool {
	e := s.engine(ns)
	if e == nil || path == "" {
		return false
	}
	in := e.below(path)
	e.mu.Lock()
	wait := e.st.reviews
	e.mu.Unlock()
	return slices.ContainsFunc(wait, func(r ReviewItem) bool { return in(r.Path) })
}

// AcceptReview applies a held change of ns at path.
func (s *Syncer) AcceptReview(ctx context.Context, ns, path string) error {
	e := s.engine(ns)
	if e == nil {
		return unknownNamespace(ns)
	}
	return e.decide(ctx, path, true, func(ctx context.Context) error { return e.acceptReview(ctx, path) })
}

// AcceptReviewOf applies exactly the change that Reviews gave: another one that waits at its path by now is a conflict.
func (s *Syncer) AcceptReviewOf(ctx context.Context, r ReviewItem) error {
	e := s.engine(r.Namespace)
	if e == nil {
		return unknownNamespace(r.Namespace)
	}
	return e.decide(ctx, r.Path, true, func(ctx context.Context) error { return e.acceptReview(ctx, r.Path, r) }, r)
}

// RejectReview keeps this laptop's version of path and commits it over the held change.
func (s *Syncer) RejectReview(ctx context.Context, ns, path string) error {
	e := s.engine(ns)
	if e == nil {
		return unknownNamespace(ns)
	}
	return e.decide(ctx, path, false, func(ctx context.Context) error { return e.rejectReview(ctx, path, "") })
}

// decide runs the owner's decision on the change of p that waits for review. None is taken while the folder waits for what
// becomes of a lost run (state.md §8.2): a reject would send what the run wrote, and an accept would bring back a rule that
// the owner took back meanwhile, since nothing in that folder is looked at (takeBack).
// only: as in acceptReview.
func (e *engine) decide(ctx context.Context, p string, yes bool, fn func(ctx context.Context) error, only ...ReviewItem) error {
	return e.callFirst(ctx, func(ctx context.Context) error {
		if slices.Contains(e.recovered(), p) {
			return e.recoveredAnswer(p, yes)
		}
		whole := cmp.Or(e.wholeOf(p), e.wholeOf(joinPath(p, "HEAD")))
		r, err := e.reviewItem(p)
		if err != nil && whole == "" {
			if _, comes := e.refetch[p]; yes && inGit(p) && (comes || e.recs[p].remote()) {
				return nil // it came by itself since it was asked about (askNoMore)
			}
			return err
		}
		if e.askStill(); yes && r.Kind != reviewRules && e.isStill(p) { // it would only wait like the others, and the question would come again
			return contract.NewError(contract.CodeConflict, "a command keeps the files of this project until it ends; say yes to "+p+" then, or stop the command first").
				WithDetails(map[string]any{"path": p, "rule": "command"})
		}
		e.takeLosses() // also one that was reported a moment ago
		if e.lossAt(p) {
			return contract.NewError(contract.CodeConflict, "a session lost its connection in that folder, and Lunafold still looks at what it wrote there; try again in a moment").
				WithDetails(map[string]any{"path": p, "rule": "lease_lost"})
		}
		if whole != "" {
			if len(only) > 0 && !only[0].same(e.meta.Reviews[joinPath(whole, "HEAD")]) {
				return anotherWaits(p)
			}
			return e.decideWhole(ctx, whole, yes)
		}
		return fn(ctx)
	})
}
