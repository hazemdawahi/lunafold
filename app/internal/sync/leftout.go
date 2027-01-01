package sync

import (
	"errors"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What git ignored in a folder that another device deleted or renamed stays on this disk, and nothing of it goes up by itself (state.md
// §8.1). While nothing of the space is in that folder, the text of its rule files goes on counting for uploads (spaceMeta.LeftRules,
// used.go). Once something is, those rules go, so that every edit there goes up, and what they left out by then stays back path by path
// (spaceMeta.LeftOut).

// reasonLeft is the reason of a decision about such a file.
const reasonLeft = "left"

// leftKey is the spelling under which spaceMeta.LeftOut is asked: that of the disk, where it folds names.
func (e *engine) leftKey(p string) string {
	if f := e.diskFold(); f != contract.FoldNone {
		return ignoreKey(p, f)
	}
	return p
}

// staysBack reports whether p is one of spaceMeta.LeftOut. What is in such a folder is not asked about (ruleView.frame).
func (e *engine) staysBack(p string) bool {
	if len(e.meta.LeftOut) == 0 {
		return false
	}
	if e.leftKeys == nil {
		e.leftKeys = map[string]bool{}
		for q := range e.meta.LeftOut {
			e.leftKeys[e.leftKey(q)] = true
		}
	}
	return e.leftKeys[e.leftKey(p)]
}

// orLeft is the decision d of the rules about p, unless p stays here since its folder went.
func (e *engine) orLeft(p string, d decision) decision {
	if !d.excluded && e.staysBack(p) {
		return decision{excluded: true, reason: reasonLeft}
	}
	if d.reason == "gitignore" || d.reason == "lunafoldignore" {
		for rule := range e.meta.LeftRules {
			if isUnder(p, ruledBy(rule)) {
				d.reason = reasonLeft
			}
		}
	}
	return d
}

// lineKeeps reports whether a line of an ignore file keeps p on this disk, also one of a file that went with its folder. The record of p
// does not say so before the first look with that line. While nobody can read the file, no line is known (D-1683).
func (e *engine) lineKeeps(p string, isDir bool) bool {
	at, d := p, e.upRules.decide(p, isDir)
	for d.reason == "parent" && at != "" {
		at = parentOf(at)
		d = e.upRules.decide(at, true)
	}
	return (d.reason == "gitignore" || d.reason == "lunafoldignore" || d.reason == reasonLeft) && !underAny(p, e.rulesUnknown())
}

// endLeftRules drops the left rules that when names: something of the space is in their folder again. What they leave out on this disk
// is noted before.
func (e *engine) endLeftRules(when func(p string) bool) {
	v := &ruleView{e: e, leftOnly: true}
	for p := range e.meta.LeftRules {
		if dir := ruledBy(p); when(p) {
			if f, out := v.frame(dir); !out { // else the left rules of a folder above name it, and it is noted with them
				e.noteLeft(v, dir, e.localPath(dir), f)
			}
		}
	}
	e.dropLeftRules(when)
}

// noteLeft notes what v leaves out in the folder dir, whose local name is name: the topmost paths. f are the rules in it, and nil says that
// all of it is left out.
func (e *engine) noteLeft(v *ruleView, dir, name string, f *frame) {
	fd, err := e.fs.openDir(name, false)
	if err != nil {
		if (e.fs.unread(err) || errors.Is(err, fs.ErrPermission)) && !e.recs[dir].remote() {
			e.noteOut(dir) // nobody can say now what is in it
		}
		return
	}
	defer closeDir(fd)
	names, kinds, _ := e.fs.list(fd)
	for _, n := range names {
		p, kind, in := joinPath(dir, nfc(n)), kinds[n], (*frame)(nil)
		if kind == kindNone {
			st, _ := statEntry(fd, n)
			kind = st.Kind
		}
		if f != nil {
			d := v.decideIn(f, p, kind == kindDir)
			if out := d.reason == "gitignore" || d.reason == "lunafoldignore"; d.excluded && !out || !out && kind != kindDir {
				continue
			} else if !out {
				in, _ = v.frame(p)
			}
		}
		if r := e.recs[p]; in == nil && !(r.remote() && r.observed()) { // the hub can have one of this name from before the line
			e.noteOut(p)
		} else if kind == kindDir {
			e.noteLeft(v, p, joinPath(name, n), in)
		}
	}
}

func (e *engine) noteOut(p string) {
	if e.meta.LeftOut == nil {
		e.meta.LeftOut = map[string]int64{}
	}
	e.meta.LeftOut[p], e.metaDirty, e.leftKeys = 0, true, nil
}

// replaces reports whether it puts another folder in the place of one that is here (state.md §4.1), a new project under the old name.
func (e *engine) replaces(it applyItem) bool {
	r := e.recs[it.path]
	return it.entry != nil && it.entry.Kind == contract.EntryDir && it.writer != e.deviceID() && r.observed() && r.remote() && r.Kind == contract.EntryDir && e.comes(it)
}

// comesBack looks at what other devices put with these changes, before any of it is here. The left rules of the folders around it end. A
// path that stays back and gets an entry is an ordinary one from then on. If it is a folder, what is in it here stays back.
func (e *engine) comesBack(items []applyItem) {
	if len(e.meta.LeftRules)+len(e.meta.LeftOut) == 0 || e.mine() != nil {
		return
	}
	var puts []applyItem
	for _, it := range items {
		if it.op != contract.OpDelete && it.writer != e.deviceID() && e.comes(it) {
			puts = append(puts, it)
		}
	}
	keys := make([]string, len(puts)) // on a disk that folds names a folder that comes in other capitals is the one that is here
	for i, it := range puts {
		keys[i] = e.leftKey(it.path)
	}
	e.endLeftRules(func(p string) bool {
		dir := e.leftKey(ruledBy(p))
		return slices.ContainsFunc(keys, func(key string) bool { return isUnder(key, dir) }) ||
			slices.ContainsFunc(puts, func(it applyItem) bool { return isUnder(p, it.path) && e.replaces(it) })
	})
	for _, it := range puts {
		for i := 1; i <= len(it.path); i++ {
			p := it.path[:i]
			if i < len(it.path) && it.path[i] != '/' || !e.staysBack(p) {
				continue
			}
			maps.DeleteFunc(e.meta.LeftOut, func(q string, _ int64) bool { return e.leftKey(q) == e.leftKey(p) })
			if i < len(it.path) || it.entry != nil && it.entry.Kind == contract.EntryDir {
				e.noteLeft(nil, p, e.localPath(p), nil)
			}
			e.metaDirty = true
			e.rulesChanged()
		}
	}
	if e.metaDirty {
		e.persist()
	}
}

// rulesFollow has what is kept of the rule files below the folder old count under now too, the name in other capitals that the folder is about to
// get on this disk: the owner's own copies, and the text of those that went with their folder. Under the old name alone nothing would leave out
// what they name here (D-1770). done ends the ones of the name that the folder has no more, and takes the questions about them along.
func (e *engine) rulesFollow(old, now string) (done func(renamed bool)) {
	at := map[string]string{}
	for p, own := range maps.Clone(e.meta.OwnRules) {
		if isUnder(p, old) {
			at[p] = now + p[len(old):]
			e.setOwnRule(at[p], own)
		}
	}
	for p, text := range maps.Clone(e.meta.LeftRules) {
		if isUnder(p, old) {
			at[p] = now + p[len(old):]
			e.meta.LeftRules[at[p]], e.metaDirty = text, true
		}
	}
	if len(at) > 0 {
		e.persist() // this program may be killed in between
	}
	return func(renamed bool) {
		for p, q := range at {
			if r, waits := e.meta.Reviews[p]; renamed && waits && r.Kind == reviewRules {
				delete(e.meta.Reviews, p)
				r.Path = q
				e.meta.Reviews[q] = r
			}
			if !renamed {
				p = q
			}
			delete(e.meta.OwnRules, p)
			delete(e.meta.LeftRules, p)
			e.metaDirty = true
		}
		if len(at) > 0 {
			e.rulesChanged()
			e.reviewWarning()
			e.persist()
		}
	}
}

// goesAgain ends the left rules of the folders from which one of these changes goes up: a file that they do not name.
func (e *engine) goesAgain(changes []change) {
	if len(e.meta.LeftRules) > 0 && e.mine() == nil {
		e.endLeftRules(func(p string) bool {
			return slices.ContainsFunc(changes, func(c change) bool { return c.op == contract.OpPut && !c.result && isUnder(c.path, ruledBy(p)) })
		})
	}
}

// rulesGo reports whether the delete of a rule file that speaks of p waits here, for a program that holds it. It names p only until then.
func (e *engine) rulesGo(p string) bool {
	for q, it := range e.deferred {
		if it.op == contract.OpDelete && isRuleFile(q) && isUnder(e.leftKey(p), e.leftKey(ruledBy(q))) {
			return true
		}
	}
	return false
}

// settleLeft drops the notes of what is not there any more, and of what a rule file there leaves out as well. A program that saves a file can
// take it away for a moment.
func (e *engine) settleLeft(out *scanOut) {
	if len(e.meta.LeftOut) == 0 || !out.full {
		return
	}
	there := map[string]bool{}
	for p, why := range out.home {
		if why == contract.HomeLeft {
			there[e.leftKey(strings.TrimSuffix(p, "/"))] = true
		}
	}
	seen := e.spelledIn(out)
	now, n := e.clock().Now().UnixMilli(), len(e.meta.LeftOut)
	for note, missed := range maps.Clone(e.meta.LeftOut) {
		p, since, goes := seen(note), int64(0), false
		switch {
		case !out.covers(p) || e.keptPath(p):
			since = missed
		case there[e.leftKey(p)]:
		case out.excludedAt(p): // the uploads take a rule file that nobody can read for "*"
			goes = e.downRules.decide(p, out.home[p+"/"] != "").excluded && !e.rulesGo(p)
		case missed == 0:
			since = now
		default:
			since, goes = missed, now-missed >= contract.GitLockMaxWaitMs
		}
		if goes {
			delete(e.meta.LeftOut, note)
		} else if since != missed {
			e.meta.LeftOut[note], e.metaDirty = since, true
		}
	}
	if len(e.meta.LeftOut) < n {
		e.metaDirty = true
		e.rulesChanged()
	}
}

// spelledIn gives a noted path the names that the look out has for the folders that it did not look into, or that a rule leaves out. On a disk
// that folds names a folder can have other capitals by now than in its note, and by those the look would say that nothing is there (D-1770).
func (e *engine) spelledIn(out *scanOut) func(note string) string {
	if e.diskFold() == contract.FoldNone {
		return func(note string) string { return note }
	}
	names := map[string]string{}
	for _, all := range [][]string{out.alone, slices.Collect(maps.Keys(out.unseen)), slices.Collect(maps.Keys(out.excluded))} {
		for _, p := range all {
			names[e.leftKey(p)] = p
		}
	}
	return func(note string) string {
		for q := note; q != ""; q = parentOf(q) {
			if p, ok := names[e.leftKey(q)]; ok {
				return p + note[len(q):]
			}
		}
		return note
	}
}
