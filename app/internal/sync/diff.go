package sync

import (
	"sort"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Commit phases: a path changing kind is deleted in a commit of its own first (a path appears once
// per commit); .git files go objects (with everything else), then refs, then other top-level
// files, then the index, and last the objects that git deleted: gc replaces them by a pack, which
// must be on the other devices before they go (state.md §12, CR-13).
const (
	phasePre = iota
	phaseMain
	phaseRefs
	phaseGitTop
	phaseIndex
	phaseGone
	phaseCount
)

// change is one local change to commit.
type change struct {
	path       string
	name       string
	op         contract.CommitOp
	kind       contract.EntryKind
	st         localStat
	digest     Digest
	target     string
	base       *contract.Base
	recursive  bool
	conflictOf *contract.ConflictOf
	override   bool
	// result: a command was asked for it by its name, and cut: that one was cut off soon after it wrote it (results.go).
	result, cut bool
	phase       int
	// counted: file and symlink entries this change deletes (mass-delete guard, state.md §9).
	counted int64
	// affected: index entries a recursive delete removes, itself included (commitMaxAffectedEntries).
	affected int
	// seen: the feed position a recursive delete of a folder gone from the disk was made at; the
	// router leaves what was written after it (state.md §4.1). nil: the whole subtree goes (the
	// reject of a held folder, review.go). With movedFrom, what was written after it did not move.
	seen *int64
	// movedFrom: the place this folder had before it was renamed or moved on this disk (findMoved).
	movedFrom origin
	// turn sorts the changes of a phase before anything else does (nameMoved).
	turn int
	// mark goes into the record of a folder (markFolders).
	mark *folderMark
	// keeps is the commit a kept git branch holds that this device commits for another one
	// (keepStored): its file is not on this disk yet, and its content is on the router.
	keeps string
	// message is the message of the commit, for a change that is committed alone (commitExact).
	message string
	// fromData: what is at the path was a big file until now, at this version (giveBack, foldersOverBig).
	fromData *int64
	// bytesFrom is the other writer whose bytes this file has (nameWriters).
	bytesFrom string
	// k is what this device knows of the path once the router has stored the change as it was signed (signBatch).
	k known
	// over is the stamp of a version that this device did not take and that the owner refused (review.go): the change goes on top of it.
	over int64
	// again: the hub showed less than this device knows, and the file goes up on top of that (sendAgain). Its record went only for it.
	again bool
}

// since is the version of the path that the change was made on, 0 when there was none.
func (c change) since() int64 {
	if c.base == nil || c.base.Version == nil {
		return 0
	}
	return *c.base.Version
}

const (
	turnFirst = -2
	turnGit   = -1
	turnLast  = 1
)

// affectedEntries is what the change counts against commitMaxAffectedEntries (state.md §4.2 step 7).
func (c change) affectedEntries() int { return max(c.affected, 1) }

func gitUploadPhase(p string) int {
	_, inner, ok := gitDirOf(p)
	repo, _ := objectsOf(p)
	switch {
	case !ok || inner == "" || repo != "": // the objects of a submodule go before its refs too
		return phaseMain
	case inner == "packed-refs" || inner == "refs" || strings.HasPrefix(inner, "refs/"):
		return phaseRefs
	case inner == stashLog || strings.HasSuffix(inner, "/"+stashLog):
		return phaseRefs // right before its ref, as git writes the two and takes them away: who has the ref alone begins a new list
	case inSubmodule(inner): // as in the .git around it: an index that went up before its branch could not say who moved that (checkedOutBy)
		switch refs := strings.Contains(inner+"/", "/refs/") || baseOf(inner) == "packed-refs"; {
		case refs && isRefFile(inner):
			return phaseRefs
		case isIndex(inner):
			return phaseIndex
		}
		return phaseGitTop
	case inner == "worktrees" || strings.HasPrefix(inner, "worktrees/"):
		return phaseRefs // with the branch: whoever sees that it moved sees in which worktree (letBranchGo)
	case inner == "index":
		return phaseIndex
	}
	return phaseGitTop
}

// gitMeta reports a path inside a .git directory other than objects: no conflict copies there,
// the git authority decides (state.md §12.3).
func gitMeta(p string) bool {
	_, inner, ok := gitDirOf(p)
	return ok && inner != "" && inner != "objects" && !strings.HasPrefix(inner, "objects/")
}

// gitObject reports a content-addressed file in .git/objects (a loose object, or a file of a pack, whose
// name ends with a hash of what is in it): two versions of one hold the same objects, so they never
// conflict (state.md §12.3).
func gitObject(p string) bool {
	repo, _ := objectFile(p)
	return baseOf(repo) == ".git"
}

// createChange makes the put or mkdir that uploads a local item.
func (e *engine) createChange(it *localItem, base *contract.Base) (change, bool) {
	top, again := e.onTop[it.path]
	if again {
		base = top.base // what the router shows there is older than what this device knows, or nobody signed it
	}
	c := change{path: it.path, name: it.name, st: it.st, base: base, again: again, override: it.override, phase: gitUploadPhase(it.path)}
	switch it.kind() {
	case contract.EntryDir:
		c.op, c.kind = contract.OpMkdir, contract.EntryDir
	case contract.EntrySymlink:
		c.op, c.kind, c.target = contract.OpPut, contract.EntrySymlink, it.target
	default:
		if it.digest == nil {
			return change{}, false
		}
		c.op, c.kind, c.digest = contract.OpPut, contract.EntryFile, *it.digest
	}
	if co, ok := e.meta.ConflictOf[it.path]; ok && c.op == contract.OpPut {
		co := co
		c.conflictOf = &co
	}
	if len(e.inPlaceOf(c)) > 0 {
		c.base = contract.BaseAbsent()
	}
	return c, true
}

func deleteChange(p string, r *record, phase int) change {
	c := change{path: p, name: p, op: contract.OpDelete, kind: r.Kind, base: contract.BaseVersion(r.Version), phase: phase}
	if r.Kind != contract.EntryDir && !inGit(p) && !r.Line { // the data layer's delete counts for a line of a pack
		c.counted = 1
	}
	return c
}

// inGit reports a path inside a .git directory; its deletes never count toward the guard (CR-13).
func inGit(p string) bool { _, inner, ok := gitDirOf(p); return ok && inner != "" }

// diff compares a scan with the records and returns the changes to commit. Deletes are inferred
// only for paths observed on disk under the current tree identity (record.observed, state.md §9),
// and not for git refs that are in packed-refs now (packedAway). What is as the router has it is
// recorded at once (adopt), but a folder that is another one than recorded, and what is in it, only
// after the upload (adoptLate): until then the router speaks of the one before (state.md §4.1).
func (e *engine) diff(out *scanOut) []change {
	adopt := func(p string, it *localItem) {
		switch {
		case out.peek:
		case e.another(out, p) || e.another(out, parentOf(p)):
			out.late = append(out.late, it)
		default:
			e.adopt(p, it)
		}
	}
	if !out.peek {
		e.nameCommits(out)
	}
	e.unpackScanned(out)
	if !out.peek {
		e.mendStashes(out)
		e.usedAgain(out)
		e.objectsOfWhoLeft(out)
	}
	held := e.whatWaits(out)
	for p, it := range out.big {
		if held.inPlace(p) {
			out.stays(p, it.st)
			delete(out.big, p)
		}
	}
	var changes, deletes []change
	var conflicts, swapped []string
	paths := make([]string, 0, len(out.items))
	for p := range out.items {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		it := out.items[p]
		if !it.unstable && !out.peek && e.reviewHeld(p) {
			e.nameHeld(p)
		}
		if it.unstable || e.reviewHeld(p) || underAny(p, out.torn) || out.leftAlone(p) || it.st.Kind != kindDir && e.aboveKept(p) {
			continue
		}
		rec := e.recs[p]
		if held.inPlace(p) { // what a program made in the place of what waits waits with it
			if it.st.Kind != kindDir && !(rec.observed() && unchanged(it.st, rec.Local)) {
				out.stays(p, it.st)
			}
			continue
		}
		if it.st.Mounted = underAny(p, e.mounts); rec.observed() && e.away(p, rec.Local) {
			if unchanged(it.st, rec.Local) {
				adopt(p, it) // the recorded one: the drive came while it was written, or its folder is a volume now
			} else if !sameContent(it, rec) {
				rec = nil // it came into sight with its drive: the version recorded here is another file, and can be a newer one
			}
		}
		kind := it.kind()
		if rec.left() {
			if it.st.Kind == kindDir && it.st.Ino == rec.Local.Ino {
				// With signatures its delete does not come a second time. Git needs empty folders, too: without refs/ it finds no repository.
				goes := e.handing || e.signs() && !(inGit(p) && e.isRepo(e.repoIn(p)))
				if goes && !out.peek && e.removeDir(e.localPath(p)) == nil {
					e.delRec(p) // the last one in it is gone too, a big file or a mark
				}
				continue // with something in it that syncs the router makes it again, as that one's parent
			}
			rec = nil
		}
		if base, back := e.backs[p]; back && kind == contract.EntryFile && !out.peek {
			if c, ok := e.giveBack(p, it, rec, base); ok {
				changes = append(changes, c)
			}
			continue
		}
		if kind == contract.EntrySymlink && !out.peek && e.handing && e.belongsToData(p) {
			if c, ok := e.linkOverBig(p, it, rec); ok {
				changes = append(changes, c)
			}
			continue
		}
		switch {
		case rec == nil:
			if c, ok := e.createChange(it, contract.BaseAbsent()); ok {
				changes = append(append(changes, e.inPlaceOf(c)...), c)
			}
		case !rec.observed():
			// A remote entry not materialized here (excluded before, restored, or a copy pending).
			if sameContent(it, rec) || (gitObject(p) && rec.Kind == kind) {
				adopt(p, it)
				e.saidKeys = false // it goes along again, and nothing goes up (sayKeys)
				continue
			}
			if inGit(p) {
				if e.refetch[p] || e.deferred[p].force {
					continue // lost to the git authority: the remote version is on its way (gitLoser)
				}
				if isPackedRefs(p) && !out.peek {
					e.refetch[p] = true // it names refs that this device never saw: they come first, and what is only here gets its files (unpack)
					continue
				}
				if c, ok := e.createChange(it, contract.BaseVersion(rec.Version)); ok && rec.Kind == kind {
					changes = append(changes, c)
				}
				continue
			}
			conflicts = append(conflicts, p)
		case it.edited:
			conflicts = append(conflicts, p) // the edit is kept as a copy, and the link stays a link
		case rec.Kind != kind:
			if rec.Kind == contract.EntryDir {
				// Its recorded subtree is gone too and is deleted with it (dir_not_empty otherwise).
				swapped = append(swapped, p)
				deletes = append(deletes, deleteChange(p, rec, phasePre))
			} else {
				changes = append(changes, deleteChange(p, rec, phasePre))
			}
			if c, ok := e.createChange(it, contract.BaseAbsent()); ok {
				changes = append(changes, c)
			}
		default:
			switch kind {
			case contract.EntryDir:
				if out.moved[p].path != "" || out.left[p] {
					// A folder that moved, or another one in this place, which can hold the very files of the one before:
					// by the new version of its entry the router tells them apart (state.md §4.1).
					if c, ok := e.createChange(it, contract.BaseVersion(rec.Version)); ok {
						changes = append(changes, c)
					}
				} else if rec.Local.Ino != it.st.Ino || rec.Local.BirthNs != it.st.BirthNs || rec.LocalName != localNameFor(it) {
					adopt(p, it)
				}
			case contract.EntrySymlink:
				if unchanged(it.st, rec.Local) {
					continue
				}
				if it.target == rec.Target {
					adopt(p, it)
					continue
				}
				if c, ok := e.createChange(it, contract.BaseVersion(rec.Version)); ok {
					changes = append(changes, c)
				}
			default:
				if (unchanged(it.st, rec.Local) && it.st.exec() == rec.Exec) || it.digest == nil {
					continue
				}
				if it.digest.ContentID == rec.ContentID && it.st.exec() == rec.Exec {
					adopt(p, it)
					if !out.peek && e.warned(contract.WarnUnsafePath, p) { // another version stayed out while this file was being saved
						e.refetch[p] = false
					}
					continue
				}
				if c, ok := e.createChange(it, contract.BaseVersion(rec.Version)); ok {
					changes = append(changes, c)
				}
			}
		}
	}
	for _, p := range conflicts {
		if rec := e.recs[p]; e.isStill(p) { // the file here stays, and both versions are made when the command ended (state.md §8.4)
			e.waitStill(p, stillName{seq: rec.Version, writer: rec.Writer, file: rec.Kind != contract.EntryDir})
			if c, ok := e.createChange(out.items[p], contract.BaseVersion(rec.Version)); ok {
				changes = append(changes, c)
			}
			continue
		}
		if e.copyLater(p) {
			continue // a database: its other version makes the copy when it is here
		}
		if _, err := e.conflictCopyLocal(p); err != nil {
			e.log.Warn("conflict copy", "path", p, "err", err)
		}
		e.refetch[p] = false
	}
	for _, k := range e.warnedKeys(contract.WarnSettingsContainsSecret) {
		if p, _, _ := strings.Cut(k, "\x00"); !out.peek && out.items[p] == nil && out.covers(p) { // gone, or ignored by now
			e.clearPathWarns(contract.WarnSettingsContainsSecret, p)
		}
	}
	e.sayKeys(out)
	for _, p := range e.seeBig(out) { // something else had this path, and goes as below
		rec := e.recs[p]
		if rec.Kind == contract.EntryDir {
			swapped = append(swapped, p)
		}
		deletes = append(deletes, deleteChange(p, rec, phasePre))
	}
	pruned, waits, awaited, unknown := e.pruned(out), e.waitForHeld(), e.rulesAwaited(), e.rulesUnknown()
	for p, rec := range e.recs {
		inSwapped := underAny(p, swapped)
		if !rec.observed() || out.items[p] != nil || out.big[p] != nil || out.over[p] || out.unseen[p] || !(out.covers(p) || inSwapped) || e.reviewHeld(p) || underAny(p, out.torn) || e.packedAway(p) {
			continue
		}
		if aboveAny(p, out.torn) {
			continue // it goes with what is in it: the router refuses it before, and all of it would come back (restoreTree)
		}
		if e.recordStays(p) {
			continue
		}
		if rec.left() {
			if !out.excluded[p] || !e.bigBelow(p) { // else it still waits, beside its new name (normalizeNames)
				e.delRec(p)
			}
			continue
		}
		if awaited || held.waits(p) { // what stays here is not known now, or the delete waits for it (closeDeletes)
			deletes = append(deletes, deleteChange(p, rec, phaseMain))
			continue
		}
		if out.excludedAt(p) && underAny(p, unknown) {
			continue // a delete or an edit that nobody may forget: it goes once the rules are here (D-1683)
		}
		if out.excludedAt(p) || e.rules.keptHome(p, rec.NSO) {
			// Not synced here, or gone from this disk while the list grew.
			r := *rec
			if rec.Kind != contract.EntryDir {
				r.Got = &gotResult{V: rec.Version, St: rec.Local} // git ignores it from now on, and a result can take its place
			}
			if r.Local = (localStat{}); e.handing && rec.Kind == contract.EntryFile {
				r.Was = &rec.Local // the data layer asks whether the file is still the entry's (Entry)
			}
			r.Data, r.Line = r.Data && !r.Line, false
			e.setRec(p, &r)
			continue
		}
		if e.away(p, rec.Local) || e.goneBig(p, rec) {
			continue
		}
		if back, ok := pruned[p]; ok && !back {
			e.retryLater(p)
			continue
		} else if ok || e.olderPacked(p) {
			e.fetchAgain(p)
			continue
		}
		if waits[p] && !inSwapped {
			e.heldUp[p] = false
			continue
		}
		phase := phaseMain
		switch repo, _ := objectsOf(p); {
		case inSwapped:
			phase = phasePre
		case repo != "":
			phase = phaseGone
		}
		deletes = append(deletes, deleteChange(p, rec, phase))
	}
	deletes = e.withLinks(out, deletes)
	deletes = append(deletes, e.oldWals(out)...)
	deletes, changes = e.closeDeletes(out, held, deletes, changes)
	if e.handing {
		deletes = e.keepBigFolders(deletes, swapped)
	}
	e.refsTogether(deletes, changes)
	if !out.peek {
		e.fetchPassed()
	}
	changes = append(e.shapeDeletes(e.withResults(deletes)), changes...)
	if e.handing && !out.peek {
		changes = e.foldersOverBig(changes)
	}
	e.nameMoved(out, changes)
	if e.signs() {
		e.newNamesFirst(changes)
	}
	markFolders(out, changes)
	return e.leaveKept(changes)
}

// refsTogether has a branch that went go up with the one that took its place and the HEAD that left it. A folder, or a branch,
// with something new below its name goes before them, as ever: the router takes no commit that has both. What goes with its repository
// stays with that one's HEAD: another device takes a branch that the router still has then for one that nobody saw (refStays).
func (e *engine) refsTogether(deletes, changes []change) {
	taken := map[string]bool{}
	for _, c := range changes {
		for a := parentOf(c.path); c.phase == phaseRefs && a != "" && !taken[a]; a = parentOf(a) {
			taken[a] = true
		}
	}
	before := map[string]bool{}
	for _, c := range deletes {
		before[c.path] = taken[c.path]
	}
	var whole []string
	if e.signs() { // without a Book it goes as one delete
		whole = wholeRepos(deletes)
	}
	for i, c := range deletes {
		goes := c.phase == phaseMain && gitUploadPhase(c.path) == phaseRefs && !underAny(c.path, whole)
		for a := c.path; goes && a != ""; a = parentOf(a) {
			goes = !before[a]
		}
		if goes {
			deletes[i].phase = phaseRefs
		}
	}
}

func localNameFor(it *localItem) string {
	if it.name == it.path {
		return ""
	}
	return it.name
}

// another reports whether the scan found another folder at p than the recorded one. A drive that came or went is none.
func (e *engine) another(out *scanOut, p string) bool {
	it, r := out.items[p], e.recs[p]
	return it != nil && it.st.Kind == kindDir && r.observed() && r.Local.Kind == kindDir && anotherDir(r.Local, it.st) && !e.away(p, r.Local)
}

// adoptLate adopts what diff left for after the upload, but for what is in a folder that waits still (filter), and a folder in
// whose old place it is: that one's files wait under their old names (waitForHeld), and its record says which folder they are in.
func (e *engine) adoptLate(out *scanOut) {
	if len(out.late) == 0 {
		return
	}
	waits := e.waitForHeld()
	for _, it := range out.late { // a folder comes before what is in it
		if e.recs[it.path] != nil && !waits[it.path] && !e.another(out, parentOf(it.path)) {
			e.adopt(it.path, it)
		}
	}
}

// adopt records that a local item already matches its record's remote entry.
func (e *engine) adopt(p string, it *localItem) {
	r := *e.recs[p]
	r.Local, r.LocalName, r.Mark, r.Was, r.Data, r.Line, r.Edited, r.Never = it.st, localNameFor(it), nil, nil, false, false, false, false
	e.setRec(p, &r)
}

// unwritten lists the paths of the remote changes this device read from the feed and did not write
// to its disk: those that wait to be applied or fetched, those that wait for a folder nobody may
// read here (D-706), those a laptop holds for review (state.md §10.4) and those this disk refused
// (unsafe_path), and those inside a .git whose file had changed here (spaceMeta.Passed). The local tree does not show them, so a
// delete of a folder above one must not name it as seen.
func (e *engine) unwritten() []string {
	var out []string
	for q := range e.deferred {
		out = append(out, q)
	}
	for q := range e.stand.still {
		out = append(out, q)
	}
	for q := range e.meta.Shut {
		out = append(out, q)
	}
	for q := range e.refetch {
		out = append(out, q)
	}
	for q, r := range e.meta.Reviews {
		if r.Kind == reviewProtected {
			out = append(out, q)
		}
	}
	for q, seq := range e.meta.Passed {
		if r := e.recs[q]; r != nil && r.Version >= seq {
			delete(e.meta.Passed, q)
			e.metaDirty = true
		} else {
			out = append(out, q)
		}
	}
	return append(out, e.warnedKeys(contract.WarnUnsafePath)...)
}

// fetchPassed has a version of spaceMeta.Passed come again that no change of this device will meet: the router never had a file of this
// device there and it is gone, or it is once more as it was when the two last agreed. A ref can be that in packed-refs too. One that is no
// branch and that both made has only this name for what it is here, so that is kept first.
func (e *engine) fetchPassed() {
	for p, seq := range e.meta.Passed {
		r := e.recs[p]
		st, err := e.lstatPath(p)
		if err != nil || r != nil && r.Version >= seq {
			continue
		}
		g, inner := e.repoPath(p)
		f, _ := e.packedRefs(g)
		id := f.refs[inner]
		packed := st.Kind == kindNone && id != "" && e.synced(g, inner, id)
		if packed && r == nil {
			if err := e.keepCommit(p, id, e.deviceName(), time.Unix(0, f.st.MtimeNs)); err != nil {
				e.retryLater(p)
				continue
			}
		}
		if st.Kind == kindNone && r == nil && !e.packedAway(p) || packed || e.asSynced(p, st, r) {
			delete(e.meta.Passed, p)
			e.refetch[p], e.metaDirty = false, true
		}
	}
}

// holdsAny reports whether one of paths is p or below it.
func holdsAny(p string, paths []string) bool {
	for _, q := range paths {
		if isUnder(q, p) {
			return true
		}
	}
	return false
}

// shapeDeletes orders deletes deepest first. When the device is caught up with the feed, a deleted
// directory whose recorded subtree is entirely deleted becomes one recursive delete of what this
// device saw: it names the feed position, and the router leaves what was written after it
// (state.md §4.1). A directory above a remote change this device read and did not write (unwritten)
// is not folded: the feed position would name that change as seen. Nor is one with a record newer
// than the feed position (a version taken from the index or from a conflict, whose commit the
// pull has not read): the router would keep that entry, which this device had and its owner
// deleted, and bring it back. Otherwise the entries and the directory go as separate deletes, each
// with its own base, and the router answers dir_not_empty when something else is inside. So they always do on a device that signs.
func (e *engine) shapeDeletes(deletes []change) []change {
	if len(deletes) == 0 {
		return nil
	}
	deleted := map[string]bool{}
	hasDir := false
	for _, c := range deletes {
		deleted[c.path] = true
		hasDir = hasDir || c.kind == contract.EntryDir
	}
	if hasDir && e.feedPos >= e.headSeq() && !e.signs() { // one signature is for one path
		total, gone, files := map[string]int{}, map[string]int{}, map[string]int64{}
		newer := map[string]bool{} // a record at or below the path is newer than the feed position
		for q, r := range e.recs {
			if r.Version > e.feedPos {
				newer[q] = true
			}
			for a := parentOf(q); ; a = parentOf(a) {
				total[a]++
				if r.Version > e.feedPos {
					newer[a] = true
				}
				if deleted[q] {
					gone[a]++
					if r.Kind != contract.EntryDir && !inGit(q) {
						files[a]++
					}
				}
				if a == "" {
					break
				}
			}
		}
		sort.Slice(deletes, func(i, j int) bool { return deletes[i].path < deletes[j].path })
		unwritten := e.unwritten()
		var collapsed []string
		var kept []change
		for _, c := range deletes {
			under := false
			for _, d := range collapsed {
				if isUnder(c.path, d) {
					under = true
					break
				}
			}
			if under {
				continue
			}
			// A subtree above commitMaxAffectedEntries stays per-entry deletes; its smaller child
			// subtrees may still collapse (state.md §4.2 step 7 answers 413 too_large otherwise).
			if c.kind == contract.EntryDir && total[c.path] == gone[c.path] && total[c.path]+1 <= contract.CommitMaxAffectedEntries &&
				!holdsAny(c.path, unwritten) && !newer[c.path] {
				seen := e.feedPos
				c.recursive, c.seen = total[c.path] > 0, &seen
				c.counted = files[c.path]
				c.affected = total[c.path] + 1
				collapsed = append(collapsed, c.path)
			}
			kept = append(kept, c)
		}
		deletes = kept
	}
	// A folder goes with the last of what is in it.
	last := map[string]int{}
	for _, c := range deletes {
		for a := parentOf(c.path); a != "" && last[a] < c.phase; a = parentOf(a) {
			last[a] = c.phase
		}
	}
	for i, c := range deletes {
		if c.phase != phasePre {
			deletes[i].phase = max(c.phase, last[c.path])
			if dir := parentOf(c.path); isRuleFile(c.path) && deleted[dir] && !inGit(c.path) { // after every other file in it (sortChanges)
				deletes[i].phase = max(c.phase, last[dir])
			}
		}
	}
	sort.SliceStable(deletes, func(i, j int) bool {
		di, dj := strings.Count(deletes[i].path, "/"), strings.Count(deletes[j].path, "/")
		if di != dj {
			return di > dj
		}
		return deletes[i].path < deletes[j].path
	})
	return deletes
}
