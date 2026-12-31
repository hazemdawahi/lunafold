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
// is for all of them, and it ends when all are back.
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
		if c.op != contract.OpDelete || c.kind == contract.EntryDir || c.phase != phaseMain || inGit(c.path) || out.items[c.path] != nil ||
			!e.recs[c.path].observed() {
			continue
		}
		if _, _, ok := e.seenOf(c); ok {
			continue // a database goes with its -wal, or not at all
		}
		dir := parentOf(c.path)
		if _, known := folders[dir]; !known {
			at := dir // or the first folder above it that is there: a program that keeps its document as a folder takes all of it away
			st, err := e.lstatPath(at)
			for err == nil && st.Kind != kindDir && at != "" {
				at = parentOf(at)
				st, err = e.lstatPath(at)
			}
			folders[dir] = err == nil && st.Kind == kindDir && young(st)
		}
		left = append(left, i)
		lately[i] = folders[dir] || e.wentLately(c.path)
	}
	here := map[int]bool{}
	for end := time.Now().Add(e.s.opts.GoneLook); len(left) > 0; {
		over := !time.Now().Before(end)
		e.listed = folderNames{}
		left = slices.DeleteFunc(left, func(i int) bool {
			st, err := e.lstatPath(changes[i].path)
			emptied := changes[i].op == contract.OpPut
			found := st.Kind != kindNone && (!emptied || st.Kind != kindFile || st.Size > 0)
			switch last := over || !lately[i]; {
			case !last && (err != nil || !found):
				return false
			case err != nil, found && (emptied || !e.renamedIn(out, changes[i].path)):
				here[i] = true // a disk that does not answer tells of no delete
			}
			return true // back, or gone for good. What has the name in other capitals now is another path's (state.md §5.3)
		})
		e.listed = folderNames{}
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
	var found []string
	for i := range here {
		found = append(found, changes[i].path)
	}
	for i, c := range changes {
		if c.op == contract.OpDelete && c.kind == contract.EntryDir && c.phase == phaseMain && slices.ContainsFunc(found, func(p string) bool { return isUnder(p, c.path) }) {
			here[i] = true // the folder of a file that is back
		}
		if !here[i] {
			stay = append(stay, c)
			continue
		}
		c.name = e.localPath(c.path)
		e.left[c.path] = true // the next look takes it
		back = append(back, c)
	}
	return stay, back, nil
}

// renamedIn reports whether the file at p, which the look out did not find, is there under a name in other capitals that out saw. One that came
// after that look goes with the next one, and the delete of the old name with it.
func (e *engine) renamedIn(out *scanOut, p string) bool {
	other, err := e.otherName(p)
	return err == nil && other != "" && out.items[other] != nil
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
