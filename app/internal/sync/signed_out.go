package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What goes up from a device with a Book (state.md §18.1): each change names one path and is signed right before it is sent, on
// top of K. Without a Book none of this is asked.

// signedBytes is what a signature adds to a change in the body of a commit, a little more than it is.
const signedBytes = 320

// signedOut are the changes that were sent and of which this device does not know whether the hub stored them, by path, the
// newest last. They are on the disk before the request goes: after a crash in between this device still knows its own.
type signedOut struct {
	sentTo   map[string][]known
	sentRead bool
}

const keySent = "sent"

// loadSent reads them once. When nobody can read them, a change of this device can come back as somebody else's: then both texts stay.
func (e *engine) loadSent() map[string][]known {
	if !e.sentRead {
		e.sentTo = map[string][]known{}
		err := e.stamps.view(bucketSigned, func(b *bolt.Bucket) error {
			if text := b.Get([]byte(keySent)); text != nil {
				return json.Unmarshal(text, &e.sentTo)
			}
			return nil
		})
		if err != nil {
			e.log.Warn("reading what was sent last", "err", err)
		}
		e.sentRead = true
		e.pullForced = e.pullForced || len(e.sentTo) > 0 // the feed knows what became of it, and is read before the next commit
	}
	return e.sentTo
}

// noteSending writes down what the next request holds.
func (e *engine) noteSending(batch []change) {
	if at := os.Getenv("TRACE"); at != "" { // TRIAL
		for _, c := range batch {
			if strings.HasPrefix(c.path, strings.TrimSuffix(at, "*")) {
				fmt.Printf("TRACE %s %s sends %v base %+v k %+v\n", e.s.deps.StateDir+" "+e.deviceID(), c.path, c.op, c.base, c.k)
			}
		}
	}
	sent := e.loadSent()
	for p, list := range sent {
		if k, err := e.stamps.at(p); err == nil {
			list = slices.DeleteFunc(list, func(s known) bool { return s.Stamp <= k.Stamp })
		}
		if sent[p] = list; len(list) == 0 {
			delete(sent, p)
		}
	}
	for _, c := range batch {
		if !isObject(c.path) && c.keeps == "" && !slices.Contains(sent[c.path], c.k) { // the commit of another one lands here first
			sent[c.path] = append(sent[c.path], c.k)
		}
	}
	err := e.s.store.db.Update(func(tx *bolt.Tx) error {
		sb, err := tx.CreateBucketIfNotExists([]byte(e.ns))
		if err != nil {
			return err
		}
		return putTexts(sb, bucketSigned, map[string]*map[string][]known{keySent: &sent})
	})
	if err != nil { // the change goes all the same: at worst a crash right now leaves a copy too many
		e.log.Warn("writing down what is sent", "err", err)
	}
}

// notStored forgets a request that the hub refused.
func (e *engine) notStored(batch []change) {
	for _, c := range batch {
		e.sentTo[c.path] = slices.DeleteFunc(e.sentTo[c.path], func(s known) bool { return s == c.k })
		if len(e.sentTo[c.path]) == 0 {
			delete(e.sentTo, c.path)
		}
	}
}

// sentSum is the sum of a change of p that this device sent and whose answer it does not know: the one among shown, else the newest.
// "": there is none.
func (e *engine) sentSum(p string, shown ...string) (sum string) {
	for _, s := range e.loadSent()[p] {
		if sum = s.Sum; slices.Contains(shown, sum) {
			return sum
		}
	}
	return sum
}

// sentCame takes in a change of this device whose answer was lost, when the hub shows it at version. true: its record is as if the
// answer had come, so what moved on here since goes up as a change of its own. false: it is from before a restart, and only K says it.
func (e *engine) sentCame(p string, k known, version int64) bool {
	for _, c := range e.unsure.batch {
		if c.path == p && c.k == k && c.keeps == "" {
			e.committed([]change{c}, contract.CommitResult{Seq: version})
			if c.op == contract.OpDelete {
				e.markDirty(p) // what is there by now came later
			}
			return true
		}
	}
	return false
}

// tookOwn moves K of c's path to the change that the hub stored now.
func (e *engine) tookOwn(c change) {
	delete(e.sentTo, c.path)
	delete(e.onTop, c.path)
	if _, err := e.stamps.take(c.path, c.k); err != nil {
		e.log.Warn("the stamp of a change that was sent", "path", c.path, "err", err)
	}
	e.stamps.unnote(c.path)
}

// signBatch gives each change of req its signature, and batch the K that it makes. A database and its -wal get one stamp.
func (e *engine) signBatch(batch []change, req *contract.CommitRequest, before []int64) error {
	now := e.clock().Now().UnixMilli()
	last := map[string]int64{} // a path can stand twice in it: a file that became a link is a delete and a put on top of that
	for i := 0; i < len(batch); {
		n := i + 1
		if pairAt(batch, n) {
			n++
		}
		for j := i; j < n; j++ {
			before[j] = max(before[j], last[batch[j].path])
		}
		puts, err := e.signed.sign(now, req.Changes[i:n], before[i:n:n]) // nextStamp appends to it
		if err != nil {
			if ce := (*contract.Error)(nil); !errors.As(err, &ce) { // no list yet, or none that this machine can read: later
				err = contract.NewError(contract.CodeUnavailable, "sync: this machine cannot sign: "+err.Error())
			}
			return err
		}
		for j, p := range puts {
			c := p.Change
			c.Signed = &p.Signed
			req.Changes[i+j], batch[i+j].k = c, p.K
			last[c.Path] = p.K.Stamp
		}
		i = n
	}
	return nil
}

// stampsOf are the K that the changes of batch go on top of.
func (e *engine) stampsOf(batch []change) ([]int64, error) {
	before := make([]int64, len(batch))
	for i, c := range batch {
		k, err := e.stamps.at(c.path)
		if err != nil {
			return nil, err
		}
		before[i] = max(k.Stamp, c.over)
	}
	return before, nil
}

// onePathEach has each change of batch name one path (state.md §18.1): a folder's delete is one for each entry that this device
// knows in it, and a folder that the hub lacks above a new file gets a mkdir of its own.
func (e *engine) onePathEach(batch []change) []change {
	batch = slices.Clone(batch)
	names := map[string]bool{}
	for _, c := range batch {
		names[c.path] = true
	}
	var more []change
	for i, c := range batch {
		if c.op != contract.OpDelete {
			for p := parentOf(c.path); p != "" && !names[p] && !e.recs[p].remote(); p = parentOf(p) {
				names[p] = true
				name := e.localPath(p)
				st, err := e.fs.lstat(name)
				comes := err == nil && st.Kind == kindNone && c.keeps != "" // it lands here with the pull, like the commit in it
				if comes {
					st = localStat{Kind: kindDir, MtimeNs: c.st.MtimeNs}
				}
				if err != nil || st.Kind != kindDir {
					break // it went meanwhile: the hub says so
				}
				if d, ok := e.createChange(&localItem{path: p, name: name, st: st}, contract.BaseAbsent()); ok {
					d.phase, d.turn = c.phase, c.turn
					if comes {
						d.keeps = c.keeps
					}
					more = append(more, d)
				}
			}
			continue
		}
		if !c.recursive {
			continue
		}
		batch[i].recursive, batch[i].seen, batch[i].affected = false, nil, 0
		if batch[i].counted > 0 && c.kind == contract.EntryDir {
			batch[i].counted = 0 // the files in it count for themselves
		}
		for q, r := range e.recs {
			if q != c.path && isUnder(q, c.path) && r.remote() && !names[q] {
				names[q] = true
				d := deleteChange(q, r, c.phase)
				d.turn = c.turn
				more = append(more, d)
			}
		}
	}
	batch = append(batch, more...)
	sortChanges(batch) // what goes again after a conflict stands behind the others
	return together(batch)
}

// eachPath is onePathEach for a device with a Book. Without one the batch goes as it is.
func (e *engine) eachPath(batch []change) []change {
	if !e.signs() {
		return batch
	}
	return e.onePathEach(batch)
}

// newNamesFirst puts the deletes of a round behind what is new in it (state.md §18.1): a rename that arrives in part leaves the
// file twice and never nowhere. A delete that frees a name for something new stays in front of it.
func (e *engine) newNamesFirst(changes []change) {
	key := func(p string) string { return p }
	if e.s.id.caseInsensitive(e.ns) {
		key = fold
	}
	made := map[string]change{}
	for _, c := range changes {
		if c.op != contract.OpDelete {
			made[key(c.path)] = c
		}
	}
	for i, c := range changes {
		if c.op != contract.OpDelete || c.phase < phaseMain {
			continue
		}
		frees := false
		for d := c.path; d != "" && !frees; d = parentOf(d) {
			n, ok := made[key(d)]
			if frees = ok && (n.path != d || d == c.path); frees { // an object of git in a folder with other capitals now, too
				changes[i].phase = min(c.phase, max(n.phase, phaseMain))
			}
		}
		if !frees && c.phase == phaseMain && c.turn == 0 {
			changes[i].turn = turnLast
		}
	}
	gone := map[string]change{}
	for _, c := range changes {
		if c.op == contract.OpDelete {
			gone[c.path] = c
		}
	}
	for i, c := range changes { // what is in a folder goes before it
		if c.op != contract.OpDelete {
			continue
		}
		for d := parentOf(c.path); d != ""; d = parentOf(d) {
			if in, ok := gone[d]; ok {
				changes[i].turn, changes[i].phase = min(changes[i].turn, in.turn), min(changes[i].phase, in.phase)
			}
		}
	}
}

// guardedChanges are those of ready that may go now, and whether the hub is told that the deletes among them are many. A device with a
// Book lets many deletes wait here, before it signs them (state.md §18.7).
func (e *engine) guardedChanges(ready []change) ([]change, bool, error) {
	if !e.signs() {
		return ready, e.needGuard(ready), nil
	}
	free, err := e.holdDeletes(ready)
	if err != nil {
		return ready, false, err
	}
	return free, false, nil
}

// unreadable are the paths of which the hub has something that this device cannot read yet (state.md §18.12): it signs nothing
// on top of them.
func (e *engine) unreadable() (map[string]bool, error) {
	if !e.signs() {
		return nil, nil
	}
	notes, err := e.stamps.allNotes()
	out := map[string]bool{}
	for p, n := range notes {
		if n.Reason == reasonFormat || n.Reason == reasonList {
			out[p] = true
		}
	}
	return out, err
}

// waitsUnread are the paths that wait for that: they count as not sent.
func (e *engine) waitsUnread() (paths []string) {
	unread, err := e.unreadable()
	if len(unread) == 0 && err == nil {
		return nil
	}
	for _, c := range e.pending {
		if err != nil || overUnread(unread, c) {
			paths = append(paths, c.path)
		}
	}
	return paths
}

// overUnread reports whether c would go on top of one of them. A folder that holds one is not deleted.
func overUnread(unread map[string]bool, c change) bool {
	if unread[c.path] || c.op != contract.OpDelete {
		return unread[c.path]
	}
	for p := range unread {
		if strings.HasPrefix(p, c.path+"/") {
			return true
		}
	}
	return false
}

// walBelongs is what walFits says, by the signatures: does the -wal that this device knows of the hub belong to the database that
// it knows, or to a newer one?
func (e *engine) walBelongs(db string) (fits, newer bool, err error) {
	kd, err := e.stamps.at(db)
	if err != nil {
		return false, false, err
	}
	kw, err := e.stamps.at(walOf(db))
	return belongs(kd, kw) && !kw.Gone, !kw.Gone && kw.Stamp > kd.Stamp, err
}

// conflictDo is what follows for a change that the hub refused with a 409.
type conflictDo int

const (
	// conflictOver: nothing of it is sent again.
	conflictOver conflictDo = iota
	// conflictAgain: it goes again, on another base.
	conflictAgain
	// conflictReal: a machine of the list wrote something else there. Both texts stay, in the way of state.md §8.
	conflictReal
)

// signedConflict looks at what the hub says is at the path of c (state.md §18.2, end). it.Current becomes the whole entry, with its
// signer as the writer, and k is its K (stoodOn).
func (e *engine) signedConflict(ctx context.Context, c change, it *conflictItem) (out change, do conflictDo, k known, err error) {
	if at := os.Getenv("TRACE"); at != "" && strings.HasPrefix(c.path, strings.TrimSuffix(at, "*")) { // TRIAL
		defer func() {
			cur := contract.ChangeSigned{}
			if it.Current != nil && it.Current.Signed != nil {
				cur = *it.Current.Signed
			}
			fmt.Printf("TRACE %s %s conflict of %v: current %v gone %v, by %s %d->%d: do %v base %+v k %+v\n", e.s.deps.StateDir+" "+e.deviceID(), c.path, c.op, it.Current != nil, it.Gone, cur.By, cur.Before, cur.Stamp, do, out.base, k)
		}()
	}
	delete(e.onTop, c.path)
	in := incoming{Path: c.path}
	if it.Current == nil && it.Gone == nil && c.op == contract.OpDelete { // nothing signed says that it is gone there
		if it.Current, it.Gone, err = e.indexNow(ctx, c.path); err != nil {
			return c, conflictOver, k, err
		}
	}
	switch en := it.Current; {
	case en != nil:
		if en.Kind == contract.EntryFile && len(en.Chunks) == 0 && en.Size > 0 { // a 409 leaves the pieces out
			if whole := *en; c.op == contract.OpPut && en.ContentID == c.contentID() {
				whole.Chunks = c.digest.Chunks
				en = &whole
			} else if en, err = e.indexEntry(ctx, c.path); err != nil {
				return c, conflictOver, k, err
			} else if en == nil {
				return c, conflictAgain, k, nil // deleted since: the next answer says it
			}
			it.Current = en
		}
		in.Entry, in.Signed = en, en.Signed
	case it.Gone != nil && it.Gone.Path == c.path:
		in.Signed = &it.Gone.Signed
	}
	before, err := e.stamps.at(c.path)
	if err != nil {
		return c, conflictOver, k, err
	}
	var items []checked
	if in.Entry != nil || in.Signed != nil {
		got := e.signed.check(in)
		if got.Why == reasonList || got.Why == reasonUnknownWriter { // there may be a newer list
			if err := e.freshList(ctx); err != nil {
				return c, conflictOver, k, err
			}
			got = e.signed.check(in)
		}
		if e.oldHalf(got) {
			got.Why = reasonOlder
			c.over = max(c.over, in.Signed.Stamp) // its database here has seen it: with no K of its own this -wal would be refused for ever
		}
		items = append(items, got)
		if k = got.K; got.Why == "" && in.Entry != nil {
			it.Current = signerOn(in.Entry, got.By)
		}
	}
	if (isObject(c.path) || c.keeps != "") && in.Entry != nil && items[0].Why == "" {
		return c, conflictReal, k, nil // git's own way: two versions of an object hold the same, and a kept commit is kept once
	}
	h := here{Is: standsOwn, K: before, Content: whatItIs{Kind: c.kind}, NoExec: e.fs.windows, Sent: e.sentSum(c.path, k.Sum)}
	r := e.recs[c.path]
	switch {
	case c.op == contract.OpDelete:
		if h.Is = standsNone; r != nil {
			h.Content = r.content()
		}
	case c.kind != contract.EntryDir:
		h.Content.ID, h.Content.Exec = c.contentID(), c.kind == contract.EntryFile && c.st.exec()
	}
	if c.op == contract.OpDelete && c.kind == contract.EntryDir && in.Entry != nil && k.Stamp > before.Stamp && in.Entry.Version != c.since() {
		return c, conflictReal, k, nil // somebody made it anew: that is another folder, and it stays with what is in it
	}
	if k.Stamp > before.Stamp && in.Entry != nil && !halfOfPair(c.path, in.Entry) && r.observed() && r.remote() && r.content() == contentOf(*in.Entry) {
		// The very text that this change was made on: it was only signed again, or came back meanwhile.
		c.base = contract.BaseVersion(in.Entry.Version)
		e.takeStamp(c.path, k)
		return c, conflictAgain, k, nil
	}
	if c.op != contract.OpDelete && in.Entry != nil && items[0].Why == "" && (in.Entry.Kind == contract.EntryDir) != (c.kind == contract.EntryDir) {
		return c, conflictReal, k, nil // a folder that stays, for what is new in it, where this device has a file now, or the other way round
	}
	plan := e.signed.plan(h, items, true)
	for _, n := range plan.Not {
		if !e.oldHalf(checked{incoming: n.incoming, K: n.K}) {
			e.noteNotUsed(n)
		}
	}
	if plan.Send && c.op != contract.OpDelete && in.Entry != nil && items[0].Why == "" && k.Sum == before.Sum && !c.again &&
		(!r.remote() || r.observed() && e.away(c.path, r.Local)) {
		return c, conflictReal, k, nil // another folder or drive than before, or it was left out for a while: nobody knows that this comes after it
	}
	if plan.Send && in.Entry != nil && in.Signed != nil && !plan.Wait && !(c.op == contract.OpMkdir && in.Entry.Kind == contract.EntryDir) {
		// A machine that left signed it, and it may be nowhere else: signAgain keeps it first (state.md §18.8). A folder has no text, and
		// were it to wait, no file in it could go.
		if plan.Wait, err = e.stamps.leftBy(in.Signed.By, in.Path, false); err != nil {
			return c, conflictOver, k, err
		}
		plan.Wait = plan.Wait || e.fromWhoLeft(items) // a server leaves it to a computer
	}
	if plan.Wait {
		e.putBack(c)
		return c, conflictOver, k, nil
	}
	for _, s := range plan.Steps {
		if s.Do == deedLand || s.Do == deedBoth {
			return c, conflictReal, k, nil
		}
		e.takeStamp(c.path, s.In.K)
	}
	switch {
	case c.op == contract.OpDelete && in.Entry == nil: // it is gone there too
		e.takeStamp(c.path, c.k) // this device's own delete: an old version never comes back here
		e.delRec(c.path)
		return c, conflictOver, k, nil
	case plan.Send:
		if en := in.Entry; en != nil && c.op != contract.OpDelete && (en.Kind == contract.EntryDir) != (c.kind == contract.EntryDir) {
			if c.again { // that delete did not go: the folder there has something in it
				return c, conflictReal, k, nil
			}
			e.onTop[c.path] = shownThere{plan.Base, en.Kind} // the next scan sends it, and before it the delete, in a commit of its own (inPlaceOf)
			e.delRec(c.path)
			e.markDirty(c.path)
			return c, conflictOver, k, nil
		}
		c.base = plan.Base
		return c, conflictAgain, k, nil
	case c.op == contract.OpDelete:
		e.delRec(c.path)
		return c, conflictOver, k, nil
	}
	return c, conflictReal, k, nil // the same content: resolveConflict records it
}

// takeStamp is stamps.take for a place that cannot stop: when it fails, K stays lower, and at worst a copy too many is made.
func (e *engine) takeStamp(p string, k known) {
	if _, err := e.stamps.take(p, k); err != nil {
		e.log.Warn("the stamp of a path", "path", p, "err", err)
	}
}

// noteNotUsed writes down a change that was not used (state.md §18.4).
func (e *engine) noteNotUsed(c checked) {
	n := notUsed{Reason: c.Why, Gone: c.Entry == nil, Delete: c.Entry == nil, Named: e.everSigned(c)}
	if c.Signed != nil {
		n.Stamp, n.By = c.Signed.Stamp, c.Signed.By
	}
	e.stamps.note(c.Path, n)
}

// stoodOn is what follows for K when a 409 showed an entry with the K k that checks out. This device recorded that very entry: K moves.
// It goes on top of it with one of again: the change names k, and K moves when the hub has stored it. Killed in between, this
// device would else say that it had seen what it kept nowhere yet.
func (e *engine) stoodOn(it conflictItem, k known, again []change) {
	if !e.signs() || !k.is() || it.Current == nil {
		return
	}
	v := it.Current.Version
	if r := e.recs[it.Path]; r.observed() && r.Version == v && r.content() == contentOf(*it.Current) { // a hub that went back counts again
		e.takeStamp(it.Path, k)
	}
	for i, c := range again {
		if c.path == it.Path && c.base != nil && (c.base.Any || c.since() == v) {
			again[i].over = max(c.over, k.Stamp)
		}
	}
}

// content is that of the version that r stands for.
func (r *record) content() whatItIs {
	en := contract.Entry{Kind: r.Kind, ContentID: r.ContentID, Exec: r.Exec}
	if r.Kind == contract.EntrySymlink {
		en.ContentID = contract.SymlinkContentID(r.Target)
	}
	return contentOf(en)
}

// tooLargeSigned is the hub's answer to a commit that is over its limits, without asking it.
func tooLargeSigned(changes int, body int) error {
	if changes <= contract.CommitMaxChanges && body+changes*signedBytes <= contract.CommitBodyMaxBytes {
		return nil
	}
	return contract.NewError(contract.CodeTooLarge, fmt.Sprintf("sync: %d changes are too many for one commit", changes))
}
