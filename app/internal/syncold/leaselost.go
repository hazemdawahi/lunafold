package sync

import (
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// loss is a session lease that this device lost while a turn ran in a folder of the space (state.md
// §8.2, D-407). Until it is known whether another device had the session since (settle), and then until a
// pull went through, the folder stays as it is: nothing in it is committed, renamed, restored or deleted.
// When another one had it, what changed below Root after LastAck and up to Until is the lost run's; earlier
// changes were made under the lease, later ones are a person's. The sync state keeps it across restarts.
type loss struct {
	Root string `json:"root"`
	// Session and Epoch name the lease. Taken: another device had the session since, or nobody can tell.
	Session string `json:"session,omitempty"`
	Epoch   int64  `json:"epoch,omitempty"`
	Taken   bool   `json:"taken,omitempty"`
	// LastAck and Until are Unix ns, as the times of files. Until is 0 while the agent may still write.
	LastAck int64 `json:"lastAck"`
	Until   int64 `json:"until,omitempty"`
	// Gone are the known entries that were missing when the agent was gone: the run's deletes. Other are
	// the known folders in whose place the run had put another one by then, with the inode of that one.
	// Noted: both have been looked for.
	Gone  []string          `json:"gone,omitempty"`
	Other map[string]uint64 `json:"other,omitempty"`
	Noted bool              `json:"noted,omitempty"`
	// Held is what is left of Root when a program held something there while the rest was handled, on a Windows
	// PC (D-424): one file, or the folder that all of it is in. look is when it is looked at again.
	Held string `json:"held,omitempty"`
	look heldFile
}

// place is what stays as it is: the session's folder, or what is left of it.
func (l *loss) place() string { return cmp.Or(l.Held, l.Root) }

// lossKey names a lost lease.
type lossKey struct {
	session string
	epoch   int64
}

func (l *loss) key() lossKey { return lossKey{l.Session, l.Epoch} }

// lostRoot is the space path of a session cwd ("" for the space root).
func lostRoot(cwd string) string {
	root := nfc(cwd)
	if root == "." || root == "/" {
		root = ""
	}
	return root
}

// errLeaseLostPending stops a commit that has a path in a session folder whose lease loss was just
// reported; the round runs again once it is recorded.
var errLeaseLostPending = errors.New("sync: a lease loss is being handled")

// leaseLostPending runs before local changes are committed. It has the lease oracle fence every
// lease past its deadline first (modes.md §5.5), so a process that was stopped past a fence
// (SIGSTOP, a paused VM) and wakes with its upload long due does not commit its late edits (state.md
// §8.2). It reports whether batch has a path in a session folder whose loss is not recorded yet;
// the next round then scans everything again.
func (e *engine) leaseLostPending(batch []change) bool {
	if dc, ok := e.s.deps.Leases.(interface{ CheckDeadlines() }); ok {
		dc.CheckDeadlines()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.lostReports {
		for _, c := range batch {
			if isUnder(c.path, r.Root) || isUnder(r.Root, c.path) {
				e.fullDue = true
				return true
			}
		}
	}
	return false
}

// takeLosses records what OnLeaseLost reported. A second report of a lease ends its first one, which said
// that the agent may still write.
func (e *engine) takeLosses() {
	e.mu.Lock()
	reports := e.lostReports
	e.lostReports = nil
	for i := range reports {
		reports[i].Taken = e.lossTaken(reports[i].key())
	}
	e.mu.Unlock()
	if len(reports) == 0 {
		return
	}
	for _, r := range reports {
		open := slices.IndexFunc(e.meta.Losses, func(l loss) bool { return l.Until == 0 && l.key() == r.key() && l.Root == r.Root })
		if open >= 0 {
			e.meta.Losses[open].Until = r.Until
		} else {
			e.meta.Losses = append(e.meta.Losses, r)
		}
	}
	e.metaDirty = true
	if e.ensureRoot() == nil {
		e.noteGone()
	}
	e.persist()
}

// lossTaken reports whether SettleLoss said of the lease that another device had the session since. e.mu is held.
func (e *engine) lossTaken(k lossKey) bool {
	kept, settled := e.settledLosses[k]
	return settled && !kept
}

// settle ends the wait for who had the session of a lost lease since (SettleLoss). When it stayed here, its
// folder is an ordinary one again, also while the agent still stops, and a full scan commits what is in it.
// Else handleLosses comes, once the agent is gone.
func (e *engine) settle(k lossKey, kept bool) {
	e.takeLosses() // reported right before
	if kept {
		e.meta.Losses = slices.DeleteFunc(e.meta.Losses, func(l loss) bool { return l.key() == k })
		e.fullDue, e.deferAt = true, e.clock().Now()
	}
	for i := range e.meta.Losses {
		if l := &e.meta.Losses[i]; l.key() == k {
			l.Taken = true
		}
	}
	e.metaDirty = true
	e.persist()
}

// takeSettled writes down what SettleLoss said right before a stop, whose task does not run any more. Else the next start asks
// the router again, and the folder waits until it answers.
func (e *engine) takeSettled() {
	e.mu.Lock()
	settled := maps.Clone(e.settledLosses)
	e.mu.Unlock()
	for k, kept := range settled {
		if slices.ContainsFunc(e.meta.Losses, func(l loss) bool { return !l.Taken && l.key() == k }) {
			e.settle(k, kept)
		}
	}
}

// loadLosses goes on with the losses an earlier process left. Its agents ended with it, and who had the
// sessions since is asked again (OpenLosses), but for a loss that an older program kept without its session.
func (e *engine) loadLosses() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.meta.Losses {
		l := &e.meta.Losses[i]
		if l.Until == 0 {
			l.Until, e.metaDirty = e.clock().Now().UnixNano(), true
		}
		if l.Session == "" {
			l.Taken, e.metaDirty = true, true
		}
		if !l.Taken {
			e.openLosses = append(e.openLosses, contract.LostLease{SessionID: l.Session, Epoch: l.Epoch, SpaceID: e.ns, Cwd: l.Root,
				LastAck: time.Unix(0, l.LastAck), Until: time.Unix(0, l.Until)})
		}
	}
}

// noteGone looks for the known entries that are missing in each folder whose agent is gone, and for the
// known folders that are another one by now.
func (e *engine) noteGone() {
	for i := range e.meta.Losses {
		l := &e.meta.Losses[i]
		if l.Until == 0 || l.Noted {
			continue
		}
		l.Other = map[string]uint64{}
		for p := range e.recs {
			switch {
			case !isUnder(p, l.Root):
			case !e.missing(p):
				if ino := e.otherFolder(p); ino != 0 && e.fs.changeTime(e.localPath(p)) > l.LastAck {
					l.Other[p] = ino
				}
			case !e.wentBefore(p, l.LastAck):
				l.Gone = append(l.Gone, p)
			}
		}
		sort.Strings(l.Gone)
		l.Noted, e.metaDirty = true, true
	}
}

// wentBefore reports whether the watcher found the missing entry p, or a folder above it, gone by the
// time at.
func (e *engine) wentBefore(p string, at int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for ; p != ""; p = parentOf(p) {
		if t, ok := e.wentAt[e.localPath(p)]; ok && t.UnixNano() <= at {
			return true
		}
	}
	return false
}

// missing reports whether the known entry p is not on this disk. A branch whose file git moved into
// packed-refs is there, and what a drive took out of sight is not gone.
func (e *engine) missing(p string) bool {
	r := e.recs[p]
	if !r.observed() || e.away(p, r.Local) {
		return false
	}
	st, err := e.lstatPath(p)
	return err == nil && (st.Kind == kindNone || entryKindOf(st.Kind) != r.Kind) && !e.packedAway(p)
}

// otherFolder is the inode of the folder at p when that is another one than this device knew there, else 0.
func (e *engine) otherFolder(p string) uint64 {
	r := e.recs[p]
	if st, err := e.lstatPath(p); err == nil && st.Kind == kindDir && r != nil && r.Local.Kind == kindDir && st.Ino != r.Local.Ino && !e.away(p, r.Local) {
		return st.Ino
	}
	return 0
}

// lostRoots are the folders that stay as they are.
func (e *engine) lostRoots() []string {
	var out []string
	for _, l := range e.meta.Losses {
		out = append(out, l.place())
	}
	return out
}

// lossAt reports whether p is in, or above, a folder that stays as it is.
func (e *engine) lossAt(p string) bool {
	return slices.ContainsFunc(e.lostRoots(), func(l string) bool { return isUnder(p, l) || isUnder(l, p) })
}

// lossTime is when the next loss is handled, right after a pull. It is known (ok) once no agent may write any
// more and other devices had the sessions since.
func (e *engine) lossTime() (at time.Time, ok bool) {
	for i, l := range e.meta.Losses {
		if l.Until == 0 || !l.Taken {
			return at, false
		}
		if i == 0 || l.look.next.Before(at) {
			at = l.look.next
		}
	}
	return at, len(e.meta.Losses) > 0
}

func (e *engine) lossDue() bool {
	at, ok := e.lossTime()
	return ok && !e.clock().Now().Before(at)
}

// handleLosses runs right after a pull. The new holder's versions that waited then take their place,
// and a full scan commits what a person changed. What a program holds waits, alone.
func (e *engine) handleLosses(ctx context.Context) error {
	handled := false
	for i := 0; i < len(e.meta.Losses); {
		l := &e.meta.Losses[i]
		if e.clock().Now().Before(l.look.next) {
			i++
			continue
		}
		if e.lossKept(l) {
			e.meta.Losses, e.metaDirty = slices.Delete(e.meta.Losses, i, i+1), true
			continue
		}
		e.copies = nil
		paths, held, err := e.handleLoss(ctx, *l)
		if errors.Is(err, errInUse) {
			l.look = e.lookLater(l.look)
			i++
			continue
		} else if err != nil {
			return err
		}
		if len(paths) > 0 {
			sort.Strings(paths)
			e.warn(contract.WarnLeaseLostEdits, l.place(), "what a reply still changed after its session lease was lost was kept as conflict copies",
				map[string]any{"spaceId": e.ns, "cwd": l.Root, "paths": paths})
			if delete(e.lossCopies, l.place()); len(e.copies) > 0 {
				e.lossCopies[l.place()] = e.copies // the warning ends with the last of them (endWarnings)
			}
		}
		e.metaDirty = true
		if len(held) == 0 {
			e.meta.Losses = slices.Delete(e.meta.Losses, i, i+1)
			handled = true
			continue
		}
		l.look = e.lookLater(l.look)
		i++
		left := held[0]
		for _, p := range held {
			for !isUnder(p, left) {
				left = parentOf(left)
			}
		}
		handled = handled || len(paths) > 0 || left != l.Held || l.Other != nil
		l.Held, l.Gone, l.Other = left, nil, nil
	}
	if !handled {
		return nil
	}
	e.persist()
	e.fullDue, e.deferAt = true, e.clock().Now()
	// What the run changed or deleted is put back before a person's work of hours goes up.
	if err := e.fetchPaths(ctx); err != nil {
		return err
	}
	return e.retryDeferred(ctx)
}

// handleLoss undoes the lost run's deletes and makes conflict copies of what it wrote; it returns
// their paths. A repository in which git wrote after the run was over is a person's as a whole: his
// commits build on the run's, and the old files beside them would be changes that undo it. The same
// holds for one whose .git is not in the folder, where the run's commits stay in any case. The folders
// that a person moved keep their records here, by which the next scan names them (findMoved). held are
// the places it could not handle because a program holds something there; an errInUse says that it could
// handle nothing yet.
func (e *engine) handleLoss(ctx context.Context, l loss) (paths, held []string, err error) {
	repos := map[string]bool{}
	taken := func(g string) bool {
		if _, ok := repos[g]; !ok {
			repos[g] = g != "" && (!isUnder(g, l.Root) || e.gitAfter(g, l.Until))
		}
		return repos[g]
	}
	committed := map[string]map[string]bool{} // by .git directory: the content ids that git has in such a repository
	place := l.place()
	dir := place
	if st, err := e.lstatPath(place); l.Held != "" && err == nil && st.Kind != kindDir {
		dir = parentOf(place)
	}
	pf, ex := e.upRules.frame(parentOf(dir))
	if dir == "" {
		pf, ex = e.rootFrame(), false
	}
	if ex && e.rulesUnread(parentOf(dir)) {
		return nil, nil, errInUse
	}
	if ex || (dir != "" && e.rules.decide(pf, dir, true).excluded) {
		return e.undoDeletes(l, taken, committed, nil), nil, nil
	}
	rules, err := e.knownRules(ctx, place)
	if err != nil {
		return nil, nil, err
	}
	out := newScanOut(false)
	out.peek = true
	if err := e.walk(dir, e.localPath(dir), pf, dir == place, out); err != nil {
		return nil, nil, err
	}
	if out.unseen[dir] {
		return nil, nil, errInUse
	}
	if _, err := e.hashItems(ctx, out); err != nil {
		return nil, nil, err
	}
	if e.shifted() {
		return nil, nil, errRootMissing
	}
	blobs := map[string]map[string]bool{}
	for p, it := range out.items {
		g := e.repoOf(p, out)
		if it.digest == nil || inGit(p) || !taken(g) {
			continue
		}
		if blobs[g] == nil {
			blobs[g], committed[g] = e.indexBlobs(g), map[string]bool{}
		}
		if blobs[g][e.blobID(it.name)] {
			committed[g][it.digest.ContentID] = true
		}
	}
	places := e.takePlaces(l)
	if st, err := e.lstatPath(place); err == nil && st.Kind == kindDir && place != "" { // it can be another one itself
		out.items[place] = &localItem{path: place, name: e.localPath(place), st: st}
	}
	e.findMoved(out)
	paths = e.undoDeletes(l, taken, committed, out.moved)
	var came []string // folders from outside of this one, where what the run moves is an ordinary move
	for p, from := range out.moved {
		if !isUnder(from.path, l.Root) {
			came = append(came, p)
		}
	}
	late := func(c change) bool {
		return isUnder(c.path, place) && !(underAny(c.path, came) && c.st.MtimeNs <= l.LastAck) && e.wroteIn(l, c, places)
	}
	ordinary := func(p string) bool { // in .git: objects, new files, and what a person's repository has
		g, _, _ := gitDirOf(p)
		return gitObject(p) || !e.recs[p].remote() && e.held(p) == nil || taken(g)
	}
	hold := func(p string) {
		if dir, ok := strings.CutSuffix(p, gitExcludeRel); ok { // for a rule file its folder waits: what the run let in stays here
			p = strings.TrimSuffix(dir, "/")
		} else if isRuleFile(p) {
			p = parentOf(p)
		}
		held = append(held, p)
	}
	for p, it := range out.items {
		if out.unseen[p] && isUnder(p, place) || it.held && late(change{path: p, st: it.st}) && !(inGit(p) && ordinary(p)) {
			hold(p)
		}
	}
	wrote := e.diff(out)
	wrote = slices.DeleteFunc(wrote, func(c change) bool { // before a copy changes the time of its folder
		en := e.held(c.path)
		return c.op != contract.OpPut || en != nil && en.ContentID == c.contentID() || !late(c)
	})
	for _, c := range wrote {
		if c.conflictOf != nil {
			continue // a conflict copy not committed yet stays one
		}
		if orig := copiedFrom(c.path, e.deviceName()); orig != "" && e.recs[c.path] == nil && e.held(c.path) == nil {
			// Made for this loss by a process that was killed before it saved that.
			e.noteConflictCopy(c.path, orig)
			e.copies = append(e.copies, c.path)
			e.noteAside(orig, c.path, false)
			if e.missing(orig) { // and before the router's version was back
				e.fetchAgain(orig)
			}
			if paths = append(paths, orig); isRuleFile(orig) {
				text, _ := e.fs.readFile(c.name, maxRuleBytes)
				e.undoneRule(orig, text)
				delete(rules, orig)
			}
			continue
		}
		var rule []byte
		if isRuleFile(c.path) {
			if a := parentOf(c.path); a != "" && e.recs[a] == nil && e.held(a) == nil {
				continue // in a folder that the run made or moved: it stays, and so does what it keeps here
			}
			rule, _ = e.fs.readFile(c.name, maxRuleBytes)
		}
		if inGit(c.path) {
			// No conflict copies inside .git (state.md §12.3): objects and new files commit normally;
			// a file the new holder has loses as on a non-authority device.
			if ordinary(c.path) {
				continue
			}
			if !e.gitLoses(ctx, c) {
				hold(c.path)
				continue
			}
			if paths = append(paths, c.path); isRuleFile(c.path) {
				rules[c.path] = rule
			}
			continue
		}
		if g := e.repoOf(c.path, out); committed[g][c.contentID()] && taken(g) {
			continue
		}
		cp, err := e.setAside(c.path, nil) // what the run wrote is no rule of the owner's (undoneRule)
		if err != nil {
			e.log.Warn("lease lost: conflict copy", "path", c.path, "err", err)
			if errors.Is(err, errInUse) {
				hold(c.path)
			}
			continue
		}
		e.copies = append(e.copies, cp)
		if r := e.recs[c.path]; r != nil && r.remote() {
			e.refetch[c.path] = false
		}
		if paths = append(paths, c.path); isRuleFile(c.path) {
			rules[c.path] = rule
		}
	}
	for p, data := range rules {
		if !e.recs[p].observed() {
			e.undoneRule(p, data)
		}
	}
	return paths, held, nil
}

// knownRules has the rule files below root that are not as this device knew them count as they were, beside what they
// say now (steady): what a lost run let in stays here. The uploads remember what a file said when it was synced last,
// and after a restart the router has it. When another version is there, nobody knows it any more, and nothing new in
// that folder is looked at. It returns what these files say now, nil for one that is gone.
func (e *engine) knownRules(ctx context.Context, root string) (map[string][]byte, error) {
	changed := map[string][]byte{}
	for p, r := range e.recs {
		if !isRuleFile(p) || !isUnder(p, root) || !r.observed() || !r.remote() || r.Kind != contract.EntryFile || e.keptPath(p) {
			continue
		}
		l := e.ruleLooks[p]
		data, err := e.fs.readFile(e.localPath(p), maxRuleBytes)
		if e.fs.unread(err) {
			if st, err := e.lstatPath(p); err != nil || !unchanged(st, r.Local) {
				l.st = localStat{} // what it says now is not known: its folder waits (childFrame)
				e.ruleLooks[p] = l
			}
			continue
		}
		if err == nil && digestBytes(data).ContentID == r.ContentID {
			continue
		}
		changed[p] = data
		if own, kept := e.meta.OwnRules[p]; kept && e.laptop() {
			l.was = []byte(own.Data)
		} else if l.was = l.synced; digestBytes(l.synced).ContentID != r.ContentID {
			if l.was, err = e.syncedText(ctx, p, r); err != nil {
				return nil, err
			}
		}
		l.now = l.was
		e.ruleLooks[p] = l
	}
	return changed, nil
}

// unknownRules stand for a rule file whose text nobody knows: they exclude all there is.
const unknownRules = "*"

// syncedText is what the version of p that r names says, or unknownRules when the router has another one by now.
func (e *engine) syncedText(ctx context.Context, p string, r *record) ([]byte, error) {
	en, err := e.indexEntry(ctx, p)
	if err != nil || en == nil || en.ContentID != r.ContentID || en.Size > maxRuleBytes {
		return []byte(unknownRules), err
	}
	var text []byte
	for _, c := range en.Chunks {
		rc, err := e.s.deps.Storage.GetBlob(ctx, c.SHA256, nil)
		if contract.IsCode(err, contract.CodeNotFound) {
			return []byte(unknownRules), nil
		} else if err != nil {
			return nil, err
		}
		part, err := io.ReadAll(io.LimitReader(rc, c.Size))
		if err = errors.Join(err, rc.Close()); err != nil {
			return nil, err
		}
		text = append(text, part...)
	}
	if digestBytes(text).ContentID != r.ContentID {
		return []byte(unknownRules), nil
	}
	return text, nil
}

// undoneRule has the rule file p count as this device knew it, now that the version data of a lost run is undone (nil:
// the run deleted it). On a laptop the lines that the run added count as well until the owner decides (state.md §10.1):
// what only they keep here may be a secret that the run wrote.
func (e *engine) undoneRule(p string, data []byte) {
	r, l, before := e.recs[p], e.ruleLooks[p], ""
	if r.remote() {
		l.now, before = l.was, string(l.was)
		e.ruleLooks[p] = l
	}
	if !e.laptop() {
		return
	}
	own, kept := e.meta.OwnRules[p]
	if before == unknownRules {
		own = ownRule{Absent: data == nil, Data: string(data), More: before}
	} else {
		lines := strings.Split(before, "\n")
		added := slices.DeleteFunc(strings.Split(string(data), "\n"), func(s string) bool {
			return strings.TrimSpace(s) == "" || s[0] == '#' || s[0] == '!' || slices.Contains(lines, s)
		})
		if len(added) == 0 {
			return
		}
		if before != "" && !strings.HasSuffix(before, "\n") {
			before += "\n"
		}
		own.Absent, own.Data = false, before+strings.Join(added, "\n")+"\n"
	}
	if !kept {
		it := applyItem{path: p, op: contract.OpDelete, writer: e.deviceID()}
		if r.remote() {
			own.Next = r.ContentID
			it = applyItem{seq: r.Version, path: p, op: contract.OpPut, writer: r.Writer,
				entry: &contract.Entry{Path: p, Kind: r.Kind, Version: r.Version, ContentID: r.ContentID, Size: r.Size, DeviceID: r.Writer}}
		}
		e.addReview(it, reviewRules)
	}
	e.setOwnRule(p, own)
}

// held is the router's version of p that waits until the loss is handled, nil without one. In a folder that is filled
// again (state.md §9) nothing has a record yet, and it says what the router knows.
func (e *engine) held(p string) *contract.Entry { return e.deferred[p].entry }

// takePlaces makes each folder that the lost run put in the place of a known one that one: what was in it
// comes back, and the project there stays the one it was (state.md §17.2). A folder that a person put there
// since is another one. It returns the paths.
func (e *engine) takePlaces(l loss) []string {
	var places []string
	for p, ino := range l.Other {
		if e.otherFolder(p) == ino {
			places = append(places, p)
		}
	}
	for p, r := range e.recs {
		if underAny(p, places) && e.otherFolder(p) != 0 {
			cp := *r
			cp.Local, _ = e.lstatPath(p)
			e.setRec(p, &cp)
			e.forgetFormer(p)
		}
	}
	return places
}

// wroteIn reports whether the lost run wrote the file of c, or moved it there: a move keeps the time of
// the writing, and what moved, the file or a new folder above it, has the move's as its change time.
// places are the known places where the run put another folder (takePlaces).
func (e *engine) wroteIn(l loss, c change, places []string) bool {
	during := func(ns int64) bool { return ns > l.LastAck && ns <= l.Until }
	if c.st.MtimeNs > l.LastAck {
		return during(c.st.MtimeNs)
	}
	if r := e.recs[c.path]; r.observed() && r.Local.Ino == c.st.Ino {
		return false // written in its place, under the lease still
	}
	if underAny(c.path, places) {
		return true
	}
	for p := c.path; ; p = parentOf(p) {
		if during(e.fs.changeTime(e.localPath(p))) {
			return true
		}
		if a := parentOf(p); a == "" || a == l.Root || e.recs[a] != nil || e.held(a) != nil {
			return false
		}
	}
}

// repoOf is the .git directory of the repository that p is a file of ("": none), as the scan out saw it,
// and where that did not look, or without one, as this device knew it.
func (e *engine) repoOf(p string, out *scanOut) string {
	for p != "" {
		p = parentOf(p)
		g := joinPath(p, ".git")
		if out != nil && out.covers(g) {
			if it := out.items[g]; it != nil && it.st.Kind == kindDir {
				return g
			}
		} else if r := e.recs[g]; r.observed() && r.Kind == contract.EntryDir {
			return g
		}
	}
	return ""
}

// gitAfter reports whether git wrote HEAD, the index or the branch that is checked out in the .git
// directory g after ns.
func (e *engine) gitAfter(g string, ns int64) bool {
	names := []string{"HEAD", "index"}
	if data, err := e.fs.readFile(e.localPath(joinPath(g, "HEAD")), maxRefBytes); err == nil {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "ref: "); ok {
			names = append(names, ref)
		}
	}
	return slices.ContainsFunc(names, func(n string) bool {
		st, err := e.lstatPath(joinPath(g, n))
		return err == nil && st.MtimeNs > ns
	})
}

// indexBlobs are the ids of the blobs that the index of the .git directory g names.
func (e *engine) indexBlobs(g string) map[string]bool {
	data, err := e.fs.readFile(e.localPath(joinPath(g, "index")), 1<<30)
	ids := map[string]bool{}
	for _, id := range indexObjects(data) {
		ids[id] = err == nil
	}
	return ids
}

// blobID is the id that git gives the content of the local file name, "" when it cannot be read.
func (e *engine) blobID(name string) string {
	f, st, err := e.fs.openFile(name)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", st.Size)
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// undoDeletes fetches again what the lost run deleted, unless it is there again, or a person has deleted a
// folder above it since or moved another one there (moved, as findMoved saw it). In a repository that is a person's now (taken) git's own files stay as they
// are, and so does the old name of a file that git has under another one (committed: content ids). What
// the run moved comes back at its old place, too, and with it the project there: what is at the new one
// is a copy. It returns the topmost paths.
func (e *engine) undoDeletes(l loss, taken func(g string) bool, committed map[string]map[string]bool, moved map[string]origin) []string {
	gone, back := map[string]bool{}, map[string]bool{}
	for _, p := range l.Gone {
		gone[p] = true
	}
	later := func(p string) bool {
		for a := parentOf(p); a != ""; a = parentOf(a) {
			if _, his := moved[a]; his || !gone[a] && e.missing(a) {
				return true
			}
		}
		return false
	}
	var top []string
	for _, p := range l.Gone { // sorted: a folder comes before what is in it
		if g, _, _ := gitDirOf(p); !e.missing(p) || later(p) || inGit(p) && taken(g) || committed[e.repoOf(p, nil)][e.recs[p].ContentID] {
			continue
		}
		e.fetchAgain(p)
		e.forgetFormer(p)
		if back[p] = true; !back[parentOf(p)] {
			top = append(top, p)
		}
	}
	return top
}
