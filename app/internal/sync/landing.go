package sync

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Remote versions on their way to the disk (state.md §6, D-702): what is about to be written is noted first, so a program that is
// killed in the middle knows its own files again.

// landPage is how many files a page has at most; a variable for the tests.
var landPage = contract.PageMax

// landPages writes the jobs in pages (pageEnd), and records each one before the next. unread are the jobs that failed before
// they were begun; they are recorded with the last page.
func (e *engine) landPages(ctx context.Context, jobs, unread []*dlJob) error {
	var full error
	for from := 0; ; {
		to := pageEnd(jobs, from)
		page := jobs[from:to]
		inOrder(page)
		var items []applyItem
		for _, j := range page {
			if j.config == nil && j.rules == nil { // the disk gets other bytes than the version has: they are compared as they arrive
				items = append(items, j.it)
			}
		}
		e.noteLanding(items) // saves the records of the page before as well
		e.runJobs(ctx, page)
		if to == len(jobs) {
			page = slices.Concat(page, unread)
		}
		err := e.finishJobs(ctx, page)
		if e.meta.Landing != nil {
			e.meta.Landing, e.metaDirty = nil, true // in one save with the records
		}
		if to == len(jobs) {
			return cmp.Or(err, full)
		}
		if err != nil && !contract.IsCode(err, contract.CodeInsufficientStorage) {
			for _, j := range slices.Concat(jobs[to:], unread) {
				e.deferItem(j.it) // the round is over, and nothing that it took is forgotten
			}
			return err
		}
		full, from = cmp.Or(full, err), to // a full disk may have room for the files of the next page
	}
}

// inOrder has the files of a page that take the place of others keep the order in which they were written (D-707): those of the
// newest second get the present time, and those of each second before it one second less, all within arrivalOrderMaxS. So make
// still sees that an output which syncs too is older than its source.
func inOrder(page []*dlJob) {
	var secs []int64
	for _, j := range page {
		if j.it.stood {
			secs = append(secs, j.it.entry.MtimeMs/1000)
		}
	}
	slices.Sort(secs)
	secs = slices.Compact(secs)
	now, step := time.Now(), min(time.Second, contract.ArrivalOrderMaxS*time.Second/time.Duration(max(1, len(secs))))
	for _, j := range page {
		if i, _ := slices.BinarySearch(secs, j.it.entry.MtimeMs/1000); j.it.stood && i < len(secs)-1 {
			j.mtime = now.Add(-step * time.Duration(len(secs)-1-i)).UnixMilli()
		}
	}
}

// pageEnd is where the page of jobs that begins at from ends.
func pageEnd(jobs []*dlJob, from int) int { return min(from+landPage, len(jobs)) }

// noteLanding saves the versions that are about to come to the disk, before the first of them is there, with all that changed
// since the last save: the records of those before them, and what went aside as a conflict copy.
func (e *engine) noteLanding(items []applyItem) {
	if len(items) == 0 {
		return
	}
	e.meta.Landing, e.metaDirty = make(map[string]record, len(items)), true
	for _, it := range items {
		var r record
		r.setRemote(it.entry)
		r.K, r.OfServer = it.k, it.ofServer
		e.meta.Landing[it.path] = r
	}
	e.persist()
}

// settleLanding records what a page that was cut left on the disk, once the folder is open: a path with exactly the version
// that was noted has it. All else is what it was without the note. It asks the hub for nothing.
func (e *engine) settleLanding() {
	for p, was := range e.meta.Landing {
		if have := e.recs[p]; have.observed() && have.Version >= was.Version && !e.signs() {
			continue
		}
		if e.outside.at(p, was.Kind == contract.EntryDir) != placeHere {
			continue // not for this disk any more: what lies there is as any other file outside the list (skip)
		}
		if _, waits := e.meta.OwnRules[p]; waits || e.fs.windows && was.Kind == contract.EntrySymlink {
			continue // the pull says what comes with it: a review, or that no link can be made here
		}
		if d := e.downRules.decide(p, was.Kind == contract.EntryDir); d.excluded && !e.rules.overrideEntry(d, was.NSO) {
			continue
		}
		if e.diskFold() != contract.FoldNone {
			// The name first: the file of another name must not count as this one (D-704). Which names the space tells apart
			// is not known before the hub's welcome, so it has to be the very name.
			if name, _, _, collision, err := e.diskName(p); err != nil || collision || name != p {
				continue
			}
		}
		en := &contract.Entry{Path: p, Kind: was.Kind, Version: was.Version, ContentID: was.ContentID, Size: was.Size, Exec: was.Exec,
			Target: was.Target, DeviceID: was.Writer, NeverSyncOverride: was.NSO, BytesFrom: was.BytesFrom}
		name := e.localPath(p)
		cur, err := e.lstatPath(p)
		if err != nil {
			continue
		}
		if same, _ := e.localMatches(name, cur, en); same {
			e.recordEntry(p, en, cur, name)
			e.recs[p].OfServer = was.OfServer
			e.took(applyItem{path: p, signedItem: signedItem{k: was.K}})
			e.clearWarn(contract.WarnUnsafePath, p)
		}
	}
	if e.meta.Landing != nil {
		e.meta.Landing, e.metaDirty = nil, true
	}
}

// waitsShut puts the remote change of p on the list of those that wait for a folder which nobody may look into here, when err,
// from a look at p, says that this is why it cannot be made (D-706). It holds nothing else back, and the folder has its own
// warning (leaveShut).
func (e *engine) waitsShut(p string, err error) bool {
	if e.fs.windows || !errors.Is(err, fs.ErrPermission) {
		return false
	}
	if e.meta.Shut == nil {
		e.meta.Shut = map[string]bool{}
	}
	e.meta.Shut[p], e.metaDirty = true, true
	return true
}

// shutNow is waitsShut for a change that has not looked at p, or that failed after it did.
func (e *engine) shutNow(p string) bool {
	_, err := e.lstatPath(p)
	return e.waitsShut(p, err)
}

// retryShut has the versions on that list fetched again when their folder can be read now, or is somewhere else: then they
// come to their own place, beside it.
func (e *engine) retryShut() {
	for p := range e.meta.Shut {
		if _, err := e.lstatPath(p); errors.Is(err, fs.ErrPermission) {
			continue
		}
		delete(e.meta.Shut, p)
		e.metaDirty = true
		if _, queued := e.refetch[p]; !queued {
			e.refetch[p] = false
		}
	}
}
