package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the person hears about signed changes, and what he answers: the lines of state.md §18.13, and the deletes that wait for
// his yes (§18.7).

// holdDeletes takes the deletes that wait for the person out of the changes that are ready to go. When these and those of the
// last massDeleteWindowMs are too many, all of them wait. A file that goes up under another name in the same round is a move. One that
// stands under another name at the hub is not counted, and waits with the others when these are too many.
func (e *engine) holdDeletes(ready []change) ([]change, error) {
	if !e.signs() {
		return ready, nil
	}
	now := e.nowMs()
	for i, m := range e.meta.DeleteMarks {
		if m.At > now { // from a clock that was ahead: it counts from now on, and not until that time
			e.meta.DeleteMarks[i].At, e.metaDirty = now, true
		}
	}
	force := e.forceGuard
	e.forceGuard, e.keeps.said = false, nil
	waits, err := e.deletedYet()
	if err != nil {
		return nil, err
	}
	said, err := e.stamps.ready(func(p string) bool { return !e.isHere(p) })
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(ready, func(c change) bool { return c.op == contract.OpDelete }) {
		return ready, nil
	}
	yes := map[string]bool{}
	for _, p := range said {
		yes[p] = true
	}
	puts, stays := putIDs(ready), e.movedTo(ready)
	dbs := map[string]bool{}
	for _, c := range ready {
		if c.op != contract.OpDelete {
			dbs[walOf(c.path)] = true
		}
	}
	asks := func(c change) bool {
		if c.counted == 0 && dbs[c.path] {
			return false // the -wal that this version of its database is without: one half alone would be worse
		}
		r := e.recs[c.path]
		return c.op == contract.OpDelete && !yes[c.path] && !(r != nil && r.ContentID != "" && puts[r.ContentID])
	}
	var n, recent int64
	for _, c := range ready {
		if r := e.recs[c.path]; asks(c) && !waits[c.path] && !(r != nil && stays[r.ContentID]) {
			n += c.counted
		}
	}
	since := now - contract.MassDeleteWindowMs
	e.meta.DeleteMarks = slices.DeleteFunc(e.meta.DeleteMarks, func(m deleteMark) bool { return m.At <= since })
	for _, m := range e.meta.DeleteMarks {
		recent += m.Count
	}
	many := n > 0 && (force || tooMany(n, recent, 0, e.settings()) && tooMany(n, recent, e.tracked(), e.settings()))
	above := map[string]bool{}
	var out, held []change
	for _, c := range ready {
		switch {
		case !asks(c):
			if waits[c.path] { // it was moved after all
				if err := e.stamps.letGo(c.path); err != nil {
					return nil, err
				}
				delete(waits, c.path)
			}
			out = append(out, c)
		case many || waits[c.path]:
			held = append(held, c)
			waits[c.path] = true
		default:
			out = append(out, c)
		}
	}
	for p := range waits {
		for p = parentOf(p); p != "" && !above[p]; p = parentOf(p) {
			above[p] = true
		}
	}
	out = slices.DeleteFunc(out, func(c change) bool { // a folder stays with what waits in it
		stays := c.op == contract.OpDelete && above[c.path]
		if stays {
			held = append(held, c)
		}
		return stays
	})
	for _, c := range held {
		if err := e.stamps.hold(c.path, c.kind == contract.EntryDir); err != nil {
			return nil, err
		}
		e.hold(c.path)
		e.paid(c.path)
	}
	if many {
		e.meta.DeleteMarks = append(e.meta.DeleteMarks, deleteMark{At: e.nowMs(), Count: n})
		e.metaDirty = true
		e.log.Warn("many deletes wait for the owner", "deletes", n)
		return out, e.saveStamps() // before anything of this round goes
	}
	e.keeps.said = yes
	return out, nil
}

// movedTo are the contents that stay when the deletes of ready go: what its puts upload, and with a Book also what stands at another path of
// the hub, neither deleted with them nor waiting for a yes. A rename that was cut between two commits left its new names there.
func (e *engine) movedTo(ready []change) map[string]bool {
	stays := putIDs(ready)
	if !e.signs() {
		return stays
	}
	goes := map[string]bool{} // the paths
	gone := map[string]bool{} // their contents
	for _, c := range ready {
		if r := e.recs[c.path]; c.op == contract.OpDelete {
			if goes[c.path] = true; r != nil && r.ContentID != "" {
				gone[r.ContentID] = true
			}
		}
	}
	if len(gone) == 0 {
		return stays
	}
	waits, err := e.stamps.waiting()
	if err != nil {
		return stays
	}
	for _, p := range waits {
		goes[p] = true
	}
	for p, r := range e.recs {
		if gone[r.ContentID] && !goes[p] && r.remote() {
			stays[r.ContentID] = true
		}
	}
	return stays
}

// deletedYet are the deletes that wait, without those whose file is here again: these wait no more.
func (e *engine) deletedYet() (map[string]bool, error) {
	paths, err := e.stamps.waiting()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range paths {
		if e.isHere(p) {
			if err := e.stamps.letGo(p); err != nil {
				return nil, err
			}
			continue
		}
		out[p] = true
	}
	return out, nil
}

// tracked is how many files this device has records of, those in a .git left out: a share of deletes is of what they are counted
// from (state.md §9, guardDeletes).
func (e *engine) tracked() (n int64) {
	for p, r := range e.recs {
		if r.remote() && r.Kind != contract.EntryDir && !inGit(p) {
			n++
		}
	}
	return n
}

// dropHeld ends the wait of all deletes: they are of the device or the folder of before.
func (e *engine) dropHeld() {
	if !e.signs() {
		return
	}
	paths, err := e.stamps.bringBack()
	if err != nil {
		e.log.Error("the deletes that wait", "err", err, "count", len(paths))
	}
}

var (
	_ contract.DeletesHolder = (*Syncer)(nil)
	_ contract.SyncerDeletes = (*Syncer)(nil)
	_ contract.Comparer      = (*Syncer)(nil)
	_ contract.ListsFollower = (*Syncer)(nil)
)

// HeldDeletes are the deletes of every space that wait for the person, spaces without any left out.
func (s *Syncer) HeldDeletes(ctx context.Context) ([]contract.HeldDeletes, error) {
	out := []contract.HeldDeletes{}
	for _, e := range s.sortedEngines() {
		if !e.signs() {
			continue
		}
		err := e.callFirst(ctx, func(context.Context) error {
			if _, err := e.deletedYet(); err != nil {
				return err
			}
			text, ok, err := e.stamps.question()
			if err != nil || !ok {
				return err
			}
			paths, err := e.stamps.waiting()
			if err != nil {
				return err
			}
			place, folders, count, err := e.stamps.where()
			out = append(out, contract.HeldDeletes{Text: text, Place: place, Folders: folders, FolderCount: count, Paths: paths[:min(len(paths), reportPaths)]})
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DeletedHere is contract.SyncerDeletes.
func (s *Syncer) DeletedHere(ns, folder string) []string {
	e := s.engine(ns)
	if e == nil || !e.signs() {
		return nil
	}
	paths, err := e.stamps.heldPaths(func(d *heldDelete) bool { return !d.Said && !d.Dir })
	if err != nil {
		return nil // a flush fails by the same error, and RefusedIn names the whole folder
	}
	return e.shown(slices.DeleteFunc(paths, func(p string) bool {
		_, err := os.Lstat(filepath.Join(e.root, filepath.FromSlash(p)))
		return err == nil || !isUnder(p, folder) // the next round lets go of one that is here again
	}))
}

// ConfirmDeletes takes the person's yes, signed on this computer for exactly the deletes that wait in the space. They go out with
// the next round, each signed.
func (s *Syncer) ConfirmDeletes(ctx context.Context, ns string, yes contract.Signed) error {
	e, err := s.signing(ns)
	if err != nil {
		return err
	}
	if !e.laptop() {
		return contract.NewError(contract.CodeForbidden, "Only a computer can say yes to this. Delete the files there.")
	}
	return e.callFirst(ctx, func(context.Context) error {
		if _, err := e.deletedYet(); err != nil {
			return err
		}
		if err := e.stamps.yes(e.book, yes); err != nil {
			return err
		}
		e.meta.DeleteMarks, e.metaDirty, e.fullDue = nil, true, true // what he said yes to makes no other delete one too many
		return e.saveStamps()
	})
}

// RejectDeletes brings the files back whose deletes wait: they come again from the hub. It returns how many files that are.
func (s *Syncer) RejectDeletes(ctx context.Context, ns string) (files int64, err error) {
	e, err := s.signing(ns)
	if err != nil {
		return 0, err
	}
	err = e.callFirst(ctx, func(context.Context) error {
		if _, err := e.deletedYet(); err != nil {
			return err
		}
		paths, err := e.stamps.bringBack()
		if err != nil {
			return err
		}
		for _, p := range paths {
			r := e.recs[p]
			if r == nil {
				continue // the hub has nothing of it
			}
			if r.Kind != contract.EntryDir {
				files++
			}
			e.fetchAgain(p)
		}
		e.meta.DeleteMarks, e.metaDirty = nil, true
		return e.saveStamps()
	})
	return files, err
}

// signing is the engine of a space, for what only a device with a Book has.
func (s *Syncer) signing(ns string) (*engine, error) {
	e := s.engine(ns)
	if e == nil {
		return nil, unknownNamespace(ns)
	}
	if !e.signs() {
		return nil, contract.NewError(contract.CodeNotSupported, "this device signs no changes")
	}
	return e, nil
}

// ListsChanged says that there is a newer list of machines: each folder looks at once what follows from it.
func (s *Syncer) ListsChanged() {
	for _, e := range s.engineList() {
		if e.signs() {
			e.post(func(context.Context) { e.pullForced = true })
		}
	}
}

// recoverIfAsked begins the one walk after `--recover` (trust.md §16.4) when the person said that he takes the files of the cloud copy.
// It comes with the list, before anything goes up: from then on nothing goes over a file there that this walk has not seen.
func (e *engine) recoverIfAsked() error {
	if !e.laptop() {
		return nil
	}
	hash, err := os.ReadFile(contract.RecoveredFile(e.s.deps.StateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	first := e.book.Since(0, "")
	said := strings.Fields(string(hash))
	if len(first) == 0 || len(said) == 0 || said[0] != first[0].Hash || slices.Contains(said[1:], e.ns) {
		return nil // of a chain that is over, or this folder had its walk
	}
	if begun, err := e.stamps.beginRecover(e.nowMs(), first[0].Hash); err != nil || !begun {
		return err
	}
	e.keeps.at = time.Time{}
	return e.saveStamps()
}

// endRecover writes behind the yes that a whole walk of this folder is over: a sync database that begins anew begins no other one.
func (e *engine) endRecover() error {
	var w recoverWork
	if ok, err := e.stamps.getWork(keyRecover, &w); err != nil || !ok || w.Left == nil {
		return err
	}
	file := contract.RecoveredFile(e.s.deps.StateDir)
	said, err := os.ReadFile(file)
	if err != nil || slices.Contains(strings.Fields(string(said)), e.ns) {
		return err
	}
	if err := e.saveStamps(); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString("\n" + e.ns + "\n")
	return errors.Join(err, f.Close())
}

// recovered are the protected files of before `--recover` that nobody has here and that wait for `lunafold review` (state.md §18.8).
func (e *engine) recovered() []string {
	if !e.signs() {
		return nil
	}
	paths, err := e.stamps.toReview()
	if err != nil {
		e.log.Error("what waits for review", "err", err)
	}
	return paths
}

// recoveredAnswer is the person's answer to one of them. A no leaves it at the hub, where no machine uses it.
func (e *engine) recoveredAnswer(p string, yes bool) error {
	if err := errors.Join(e.stamps.reviewed(yes, p), e.saveStamps()); err != nil {
		return err
	}
	e.reviewWarning()
	e.keeps.at = time.Time{}
	e.signal()
	return nil
}

// CompareAnswer answers another machine's question which stamps this one knows (state.md §18.10). It waits for no round.
func (s *Syncer) CompareAnswer(q contract.CompareRequest) (contract.Signed, error) {
	e, err := s.signing(q.SpaceID)
	if err != nil {
		return contract.Signed{}, err
	}
	fs, err := openRoot(e.root, false)
	if err != nil {
		return contract.Signed{}, err
	}
	defer fs.Close()
	var stays func(rel string, dir bool) contract.KeepState
	if e.space.Kept != nil {
		stays = e.space.Look()
	}
	return e.stamps.compareAnswer(e.book, q, e.nowMs(), func(p string) bool {
		st, err := fs.lstat(p)
		return err == nil && st.Kind != kindNone
	}, func(p string) bool { return stays != nil && stays(p, true) != contract.KeepNone })
}

// noteReplaced notes that what was here at the paths lies in kept/files now.
func (e *engine) noteReplaced(paths ...string) {
	now := e.clock().Now()
	seen, _, err := e.linesSeen(now)
	if err := errors.Join(err, e.stamps.replaced(now.UnixMilli(), seen, paths...)); err != nil {
		e.log.Error("counting what was kept", "err", err)
	}
}

// toldSigned names what the lines of noteSigned were made of: the last save, the list and whether somebody could be asked.
type toldSigned struct {
	save  int
	list  int64
	asked bool
}

// noteSigned is saySigned between two rounds: a pull can note thousands.
func (e *engine) noteSigned() {
	if !e.inRound {
		e.saySigned()
	}
}

// saySigned brings the warnings change_not_used up to date, one for each line. A round has it done once, before its commits: a hub can hold
// those up for opTimeout, and what it showed has its line meanwhile.
func (e *engine) saySigned() {
	if !e.signs() {
		return
	}
	now, at := toldSigned{save: e.stamps.lastSave(), list: e.keeps.tip.N, asked: e.keeps.asked}, e.nowMs()
	if now == e.keeps.told && !e.stamps.unsaved() {
		e.mu.Lock()
		e.keeps.saidMs = at
		e.mu.Unlock()
		return
	}
	lines, asks, err := e.signedLines()
	if err != nil {
		e.log.Error("what was not used", "err", err)
		return
	}
	e.keeps.told = now
	keys := map[string]bool{}
	for _, c := range lines {
		key := strings.Join([]string{string(c.Reason), c.Machine}, "\x00")
		if c.Gone || c.Removed {
			key += fmt.Sprint("\x00", c.Gone, c.Removed, c.Place != "")
		}
		if c.Reason == reasonOpened {
			key += "\x00" + c.Place
		}
		keys[key] = true
		details := map[string]any{"reason": string(c.Reason), "count": c.Count}
		if len(c.Paths) > 0 {
			details["paths"] = c.Paths
		}
		if c.Machine != "" {
			details["deviceName"] = c.Machine
		}
		e.warn(contract.WarnChangeNotUsed, key, c.line(), details)
	}
	for _, key := range e.warnedKeys(contract.WarnChangeNotUsed) {
		if !keys[key] {
			e.dropWarn(contract.WarnChangeNotUsed, key)
		}
	}
	e.mu.Lock()
	e.keeps.asks, e.keeps.saidMs = asks, at
	e.mu.Unlock()
}

// everSigned reports whether a machine that a list ever had signed what c says of its path.
func (e *engine) everSigned(c checked) bool {
	return c.Why == reasonOlder || c.Signed != nil && e.book.Ever(e.ns, c.entry(), *c.Signed)
}

// signedLines are all lines of state.md §18.13 that hold now. asks: deletes wait for the person.
func (e *engine) signedLines() (lines []signedCount, asks bool, err error) {
	notes, err := e.stamps.allNotes()
	if err != nil {
		return nil, false, err
	}
	list, me := e.book.List(), e.book.Me()
	name := func(id string) string {
		for _, m := range list.Machines {
			if m.ID == id {
				return m.Name
			}
		}
		return ""
	}
	here := func(p string) bool {
		if e.fs == nil { // it stops before its folder was there
			return false
		}
		st, err := e.lstatPath(p)
		return err == nil && st.Kind != kindNone
	}
	more, err := e.stamps.moreNotes()
	if err != nil {
		return nil, false, err
	}
	place := homeName(e.keptFiles.dir)
	left, err := e.stamps.nobodyTook(e.nowMs(), place)
	if err != nil {
		return nil, false, err
	}
	for _, c := range left { // the line that names the machine says more
		for _, p := range c.Paths {
			if notes[p].Reason == reasonUnknownWriter {
				delete(notes, p)
			}
		}
	}
	lines = append(countNotes(notes, more, name, here), left...)
	seen, _, err := e.linesSeen(e.clock().Now())
	if err != nil {
		return nil, false, err
	}
	c, ok, err := e.stamps.replacedLine(seen, place)
	if err != nil {
		return nil, false, err
	}
	if ok {
		lines = append(lines, c)
	}
	emptied, err := e.stamps.emptiedLines(seen, place)
	if err != nil {
		return nil, false, err
	}
	lines = append(lines, emptied...)
	for _, p := range slices.Sorted(maps.Keys(e.keeps.unopened)) {
		u := e.keeps.unopened[p]
		if !here(p) || !e.clock().Now().Before(u.at.Add(2*contract.KeepHereAgainMs*time.Millisecond)) { // or it is closed again
			continue
		}
		if !here(u.name) {
			u.name = "a folder" // it moved here, and the hub is not to hear where to
		}
		lines = append(lines, signedCount{Reason: reasonOpened, Count: 1, Place: u.name})
	}
	compared, err := e.stamps.comparedLines()
	if err != nil {
		return nil, false, err
	}
	for _, c := range compared {
		if c.Reason != reasonNotCompared || e.keeps.asked {
			lines = append(lines, c)
		}
	}
	c, asks, err = e.stamps.deletesLine(!e.laptop(), name(me))
	if asks {
		lines = append(lines, c)
	}
	for i := range lines { // nor what is in a folder that stays on this computer
		lines[i].Paths = e.shown(slices.Clone(lines[i].Paths))
	}
	return lines, asks, err
}

// homeName is a folder as a person reads it: "~/.lunafold/kept/files/" on a computer.
func homeName(dir string) string {
	parent := filepath.Dir(filepath.Dir(dir))
	if filepath.Base(parent) == ".lunafold" {
		dir = "~/" + filepath.ToSlash(strings.TrimPrefix(dir, filepath.Dir(parent)+string(filepath.Separator)))
	}
	return dir + "/"
}

// tip is the list that the stamps belong to, as follow wrote it down.
func (s *stampBook) tip() (tip listTip, err error) {
	err = s.view(bucketSigned, func(b *bolt.Bucket) error {
		if json.Unmarshal(b.Get([]byte(keyList)), &tip) != nil {
			tip = listTip{}
		}
		return nil
	})
	return tip, err
}

// lastSave is the number of the last save of the database.
func (s *stampBook) lastSave() (n int) {
	_ = s.db.db.View(func(tx *bolt.Tx) error { n = tx.ID(); return nil })
	return n
}
