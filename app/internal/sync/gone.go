package sync

import (
	"context"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// goneLooks is how often a file is looked for in the time that it has to come back. One look at the end would not do: a program that saves again and
// again has taken the file away once more by then.
const goneLooks = 10

// stillGone takes the deletes of files that are back out of changes, and the empty versions of files that have a text again. Word, Excel, vim and others
// take the old file away and then give the new one its name, and a look in between finds nothing there. So a file that the look out did not find is looked
// for once more before its delete goes, and one that went less than goneLookMs ago gets that long to come back (state.md §4.1). A program that writes in
// place, such as Notepad, empties the file first: one that had a text here and was emptied less than goneLookMs ago gets the same time (D-1611). One wait
// is for all of them, and it ends when all are back. A program that keeps its document as a folder (.rtfd, a Keynote package) takes all of that away: then
// the first folder above that is still here says when, and the delete of the folder goes with that of its files, or not.
func (e *engine) stillGone(ctx context.Context, out *scanOut, changes []change) (stay, back []change, err error) {
	var left []int
	lately, folders := map[int]bool{}, map[string]bool{} // folders: whether something in it changed less than goneLookMs ago
	young := func(st localStat) bool { return time.Since(time.Unix(0, st.MtimeNs)) < e.s.opts.GoneLook }
	for i, c := range changes {
		if e.lostItsText(c) {
			left = append(left, i)
			lately[i] = young(c.st)
			continue
		}
		if out.items[c.path] != nil || !e.looksAgain(c) {
			continue
		}
		dir := parentOf(c.path)
		if _, known := folders[dir]; !known {
			at := dir
			st, err := e.lstatPath(at)
			for err == nil && st.Kind != kindDir && at != "" && !e.wentLately(at) {
				at = parentOf(at)
				st, err = e.lstatPath(at)
			}
			folders[dir] = err == nil && (st.Kind != kindDir || young(st))
		}
		left = append(left, i)
		lately[i] = folders[dir] || e.wentLately(c.path)
	}
	here := map[int]bool{}
	for end := time.Now().Add(e.s.opts.GoneLook); len(left) > 0; {
		over := !time.Now().Before(end)
		e.listed = map[string]folderNames{}
		left = slices.DeleteFunc(left, func(i int) bool {
			st, err := e.lstatPath(changes[i].path)
			emptied := changes[i].op == contract.OpPut
			found := st.Kind != kindNone && (!emptied || st.Kind != kindFile || st.Size > 0)
			switch last := over || !lately[i]; {
			case !last && (err != nil || !found):
				return false
			case err != nil, found && (emptied || e.itself(changes[i].path)):
				here[i] = true // a disk that does not answer tells of no delete
			}
			return true // back, or gone for good. What has the name in other capitals now is another path's (state.md §5.3)
		})
		e.listed = nil
		if len(left) == 0 {
			break
		}
		select {
		case <-time.After(e.s.opts.GoneLook / goneLooks):
		case <-ctx.Done():
			return nil, nil, context.Cause(ctx)
		}
	}
	if len(here) == 0 {
		return changes, nil, nil
	}
	holds := map[string]bool{} // the folders of what is back
	for i := range here {
		for d := parentOf(changes[i].path); d != "" && !holds[d]; d = parentOf(d) {
			holds[d] = true
		}
	}
	for i, c := range changes {
		if !here[i] && !(c.op == contract.OpDelete && holds[c.path]) {
			stay = append(stay, c)
			continue
		}
		c.name = e.localPath(c.path)
		e.left[c.path] = true // the next look takes it
		back = append(back, c)
	}
	return stay, back, nil
}

// looksAgain reports whether c deletes a file that is looked for once more before it goes. A database goes with its -wal, or not at all.
func (e *engine) looksAgain(c change) bool {
	_, _, db := e.seenOf(c)
	return c.op == contract.OpDelete && c.kind != contract.EntryDir && c.phase == phaseMain && !inGit(c.path) && e.recs[c.path].observed() && !db
}

// itself reports whether what this disk opens at p has that name, and no other one in other capitals. What it does not say counts as that.
func (e *engine) itself(p string) bool {
	other, err := e.otherName(p)
	return err != nil || other == ""
}

// backAgain reports whether the file that c deletes is here again by now: a round may send for hours (state.md §4.1).
func (e *engine) backAgain(c change) bool {
	if !e.looksAgain(c) {
		return false
	}
	st, err := e.lstatPath(c.path)
	return err != nil || st.Kind != kindNone && e.itself(c.path)
}

// lostItsText reports a file that has nothing in it now and had a text when this device saw it last. A database is taken as its program has it (state.md §8.3).
func (e *engine) lostItsText(c change) bool {
	r := e.recs[c.path]
	if c.op != contract.OpPut || c.kind != contract.EntryFile || c.st.Size > 0 || !r.observed() || r.Local.Kind != kindFile || r.Local.Size == 0 {
		return false
	}
	_, _, db := e.seenOf(c)
	return !db
}

// wentLately reports whether the watcher found p gone less than goneLookMs ago: not every disk notes the time of a delete in the folder.
func (e *engine) wentLately(p string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	at, known := e.wentAt[e.localPath(p)]
	return known && e.clock().Now().Sub(at) < e.s.opts.GoneLook
}

// cameBack has the files that stillGone found again looked at: in this flush, or once nothing changes there any more.
func (e *engine) cameBack(back []change, kind stepKind) {
	for _, c := range back {
		e.movedOn(c)
		if kind == stepBackground {
			e.notify([]string{c.name}, false)
		} else {
			e.markDirty(c.path)
		}
	}
}
