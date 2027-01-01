package sync

import (
	"cmp"
	"context"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
)

// One file that cannot go waits alone (state.md §2.5, D-1370). It is a unit of its own among the first copies: a file of aloneBytes
// or more from the start, and a smaller one of a project that the router has once there is no room for it. So the hold, the used-up
// day, the new try and the count are those of the first copies, and nothing else waits behind it. Of a .git the unit is all that
// changed in it, since a branch must not go before the objects that it names, and of a database it is both files. The small ones have a
// unit each only while they wait: they are sent together, like any other changes (sendSmall).
// While the data layer has the big files (handing) none of this happens.

// Variables so tests can shorten them: aloneBytes is dataMinBytes, maxFileBytes the limit of one file.
var (
	aloneBytes   int64 = contract.DataMinBytes
	maxFileBytes int64 = contract.MaxFileBytes
)

// ruleNoRoom is the invalid_name rule of what waits for room at the router, ruleNotWhole that of a file that left each of its rounds for
// gitLockMaxWaitMs (noteUnwhole).
const (
	ruleNoRoom   = "no_room"
	ruleNotWhole = "not_whole"
)

// aloneKey is the unit of the change at p when it waits alone.
func (e *engine) aloneKey(p string) string {
	if g, _, ok := gitDirOf(p); ok {
		return g
	}
	return e.dbFor(p)
}

// waitAlone has c wait in the unit key. small: it cannot wait by itself, so it may take the last part of the room (roomNow).
func (e *engine) waitAlone(c change, key string, small bool) {
	was, had := e.lone[key]
	e.wait(c, key)
	e.lone[key] = small && (was || !had)
}

func bigPut(c change) bool {
	return c.op == contract.OpPut && c.kind == contract.EntryFile && c.digest.Size >= aloneBytes
}

// takeAlone takes what waits alone out of the changes of a scan (takeFirst); waits says which of them wait already.
func (e *engine) takeAlone(changes []change, waits []bool) {
	if e.handing {
		return
	}
	keys := maps.Clone(e.lone) // the scan looked at a part of these: the rest of the unit still waits
	for _, c := range changes {
		if bigPut(c) {
			keys[e.aloneKey(c.path)] = false
		}
	}
	if len(keys) == 0 {
		return
	}
	for _, c := range slices.Collect(maps.Values(e.firsts)) {
		key := e.aloneKey(c.path)
		if small, alone := keys[key]; alone && c.unit != key {
			e.waitAlone(c.change, key, small)
		}
	}
	for i, c := range changes {
		key := e.aloneKey(c.path)
		if small, alone := keys[key]; alone && !waits[i] {
			e.waitAlone(c, key, small)
			waits[i] = true
		}
	}
}

// withoutAlone takes what goes with a unit that waits out of a batch: the rest of its .git, the delete of the place where its file was
// before, under whatever name, and the delete of a folder around that place.
func (e *engine) withoutAlone(batch []change) []change {
	if len(e.lone) == 0 {
		return batch
	}
	at, above := newPlaces{}, map[string]string{} // the folders in which such a delete waits → its unit
	waits := func(c change, unit string) {
		for d := parentOf(c.path); c.op == contract.OpDelete && d != "" && above[d] == ""; d = parentOf(d) {
			above[d] = unit
		}
	}
	for _, c := range e.firsts {
		if _, alone := e.lone[c.unit]; alone {
			at.add(c)
			waits(c.change, c.unit)
		}
	}
	return slices.DeleteFunc(slices.Clone(batch), func(c change) bool {
		unit, _, _ := gitDirOf(c.path)
		if _, alone := e.lone[unit]; !alone && c.op == contract.OpDelete {
			if put, moved := e.newPlace(at, c.path); moved {
				unit = put.unit
			} else if c.kind == contract.EntryDir {
				unit = above[c.path]
			}
		}
		small, alone := e.lone[unit]
		if alone = alone && unit != ""; alone {
			e.waitAlone(c, unit, small)
			waits(c, unit)
		}
		return alone
	})
}

// sendSmall sends the small files that waited for room as other changes go, many to a request and to a commit, as many as have room by
// now, the smallest first. all: the time of the new try has come, else only what needs no room. A router that said no to them is asked
// for its room first, and then gets one request of files before the rest follows.
func (e *engine) sendSmall(ctx context.Context, kind stepKind, all bool) error {
	small := func() (units []*firstUnit) {
		for key, u := range e.firstUnits() {
			if e.lone[key] && (all || !e.told[key]) {
				units = append(units, u)
			}
		}
		slices.SortFunc(units, func(a, b *firstUnit) int { return cmp.Or(cmp.Compare(a.bytes, b.bytes), cmp.Compare(a.key, b.key)) })
		return units
	}
	units := small()
	if len(units) == 0 {
		return nil
	}
	if all {
		e.s.hold.Clear() // so that a new refusal shows
	}
	if _, tells := e.room(true); tells && e.told[units[0].key] && units[0].bytes > 0 {
		hashes := slices.Sorted(maps.Keys(units[0].cost))
		if err := e.ask(contract.WithUpload(ctx, true), hashes[:min(len(hashes), contract.FreeBlobMissingQueryMax)]); err != nil {
			return err
		}
		units = small() // what it has of them costs nothing
	}
	for most := contract.BlobBatchMaxCount; len(units) > 0; most, units = math.MaxInt, small() {
		free, tells := e.room(true)
		var list []change
		n := 0
		for _, u := range units[:min(most, len(units))] {
			if free -= u.bytes; tells && u.bytes > 0 && free < 0 {
				break
			}
			list, n = append(list, e.takeUnit(u)...), n+1
		}
		if n == 0 {
			e.holdRoom()
			return nil
		}
		if err := e.uploadNow(ctx, list, kind); err != nil || !e.s.hold.Ready(e.clock().Now()) {
			return err
		}
	}
	return nil
}

// holdRoom has what waits for room wait for the next try.
func (e *engine) holdRoom() {
	e.roomSeen, _ = e.room(!e.laptop())
	e.why = &contract.SyncWaiting{For: contract.WaitForRoom} // a day that was used up before is over: it took the question
	e.noteBudget()
	e.s.hold.Refused(pace.ReasonRoom, e.clock().Now(), time.Time{})
}

// putAside takes the files out of a batch that have no room, the largest first: missing is what the router just said it lacks of them.
// all: it refused although there seemed to be room, so all of them wait when what it says now does not tell which. What needs no room
// goes on, the deletes that make some too, but not the one of the place where the text of a waiting file was before (oldPlace,
// withoutAlone).
func (e *engine) putAside(batch []change, missing []string, all bool) []change {
	free, known := e.room(true)
	if e.handing || !all && !known {
		return batch
	}
	lacks := map[string]bool{}
	for _, h := range missing {
		lacks[h] = true
	}
	cost, counted := map[string]int64{}, map[[2]string]bool{} // a file can have one content many times
	for _, c := range batch {
		for _, ch := range c.digest.Chunks {
			if once := [2]string{e.aloneKey(c.path), ch.SHA256}; c.op == contract.OpPut && lacks[ch.SHA256] && !counted[once] {
				counted[once] = true
				cost[e.aloneKey(c.path)] += ch.Size + contract.BlobOverheadBytes
			}
		}
	}
	out := map[string]bool{}
	for _, key := range slices.SortedFunc(maps.Keys(cost), func(a, b string) int { return cmp.Or(cmp.Compare(cost[a], cost[b]), cmp.Compare(a, b)) }) {
		if known && cost[key] > free {
			out[key] = true
		} else {
			free -= cost[key]
		}
	}
	if len(out) == 0 && all {
		for key := range cost {
			out[key] = true
		}
	}
	if len(out) == 0 {
		return batch
	}
	var rest, waits []change
	for _, c := range batch {
		if key := e.aloneKey(c.path); !out[key] {
			rest = append(rest, c)
		} else {
			e.waitAlone(c, key, true)
			waits = append(waits, c)
		}
	}
	for _, c := range waits {
		if i := e.oldPlace(c, rest); i >= 0 {
			e.waitAlone(rest[i], e.aloneKey(c.path), true)
			rest = slices.Delete(rest, i, i+1)
		}
	}
	for key := range out {
		e.told[key] = true
	}
	e.holdRoom()
	return rest
}

// oldPlace finds the delete in list of the place that the text of the new file c may have had before, -1 for none: a text of about its
// size in the same project, as a program leaves it that saves into a new file. withoutAlone finds the same file on the disk, whatever
// its size. A larger file that is deleted goes at once: that is how room is made.
func (e *engine) oldPlace(c change, list []change) int {
	if c.op != contract.OpPut || c.since() != 0 || inGit(c.path) {
		return -1
	}
	best, off, in, at := -1, int64(0), e.projects(), newPlaces{}
	at.add(waitChange{change: c})
	for i, d := range list {
		r := e.recs[d.path]
		if d.op != contract.OpDelete || d.kind != contract.EntryFile || !r.observed() || in.of(d.path, false) != in.of(c.path, false) {
			continue
		}
		if _, same := e.newPlace(at, d.path); same {
			return -1
		}
		old, now := r.Local.Size, c.digest.Size
		if max(old, now) > contract.SingleChunkMaxBytes || max(old, now) > 2*min(old, now) {
			continue
		}
		if by := max(old, now) - min(old, now); best < 0 || by < off {
			best, off = i, by
		}
	}
	return best
}

// smallWaits reports whether a file waits for room that cannot wait by itself: the newest work of a project is only here, which is an
// error of the folder.
func (e *engine) smallWaits() bool {
	for key, small := range e.lone {
		if small && e.told[key] {
			return true
		}
	}
	return false
}

// nameWaits has a warning name what waits for room, with its size and the limit: a file, a project, or the .git of one. And it names the
// files that never got to the router whole.
func (e *engine) nameWaits() {
	const prefix = "\x00alone\x00" // no valid path, so a look at the file does not end it
	named := map[string]map[string]any{}
	if e.why != nil && e.why.For == contract.WaitForRoom {
		for _, unit := range slices.Sorted(maps.Keys(e.told)) {
			sum := e.firstSums[unit]
			if sum.files == 0 || len(named) == contract.SyncProblemsMax {
				continue
			}
			d := map[string]any{"path": unit, "rule": ruleNoRoom, "bytes": sum.bytes, "files": sum.files, "limit": e.mostFor(unit)}
			if _, inner, git := gitDirOf(unit); git && inner == "" {
				d["project"] = parentOf(unit)
			}
			named[prefix+unit] = d
		}
	}
	for unit, since := range e.unwhole {
		e.mu.Lock()
		o := e.owed[unit]
		e.mu.Unlock()
		if o == nil { // it is up, or gone
			delete(e.unwhole, unit)
		} else if e.clock().Now().Sub(since) >= contract.GitLockMaxWaitMs*time.Millisecond && named[prefix+unit] == nil && len(named) < contract.SyncProblemsMax {
			named[prefix+unit] = map[string]any{"path": unit, "rule": ruleNotWhole}
		}
	}
	for _, key := range e.warnedKeys(contract.WarnInvalidName) {
		if strings.HasPrefix(key, prefix) && named[key] == nil {
			e.dropWarn(contract.WarnInvalidName, key)
		}
	}
	for key, d := range named {
		e.mu.Lock()
		same := reflect.DeepEqual(e.st.warnings[warnKey(contract.WarnInvalidName, key)].Details, d)
		e.mu.Unlock()
		if !same {
			what := "the router has no room for it"
			if d["rule"] == ruleNotWhole {
				what = "it was not whole each time that it was about to go up"
			}
			e.warn(contract.WarnInvalidName, key, what, d)
		}
	}
}

// mostFor is the most that the router holds when unit is in it: what can wait never gets the last part of the router's own storage, which
// is kept for the newest work (files-api.md §3.3). A budget of up to doRoomBytes is that storage's.
func (e *engine) mostFor(unit string) int64 {
	most := e.settings().StorageBudgetBytes
	if _, alone := e.lone[unit]; !e.lone[unit] && (alone || e.laptop()) && most <= contract.DoRoomBytes && most > contract.DoRoomReserveBytes {
		most -= contract.DoRoomReserveBytes
	}
	return most
}

// noteUnwhole notes since when nothing of a single file went up although its rounds had it: it changes again and again, or what belongs
// together was never whole. After gitLockMaxWaitMs nameWaits names it, as a database that a program has open is named after that time.
func (e *engine) noteUnwhole(unit string, went bool) {
	if went || inGit(unit) {
		delete(e.unwhole, unit)
	} else if _, was := e.unwhole[unit]; !was {
		e.unwhole[unit] = e.clock().Now()
	}
}

// An object of git over maxFileBytes never goes, and nothing else of that .git goes before it (filter): on the other machines git would
// find a branch without its commits. So it is also when a line in .lunafoldignore names it: a line brings nobody the commits in it. What
// git-lfs keeps is no such object: git has the pointer, and its commits are whole without the file.

// overLimit names a file over maxFileBytes, which stays here.
func (e *engine) overLimit(p string, st localStat, out *scanOut) {
	details := map[string]any{"path": p, "rule": "maxFileBytes", "bytes": st.Size, "limit": maxFileBytes}
	if repo, _ := objectsOf(p); repo != "" { // also of a submodule
		g, _, _ := gitDirOf(p)
		details["project"] = parentOf(g)
		e.tooLarge[p] = true
	}
	e.warn(contract.WarnInvalidName, p, "the file is larger than maxFileBytes and is not synced", details)
	out.excluded[p], out.over[p] = true, true
	out.stays(p, st)
	out.never[len(out.never)-1].Why = contract.JobResultTooLarge
}

// noteTooLarge takes what the scan out says of them.
func (e *engine) noteTooLarge(out *scanOut) {
	for p := range e.tooLarge {
		if out.covers(p) && !out.over[p] {
			delete(e.tooLarge, p)
			e.fullDue = true // what waited behind it
		}
	}
}

// tooLargeAt reports whether the change at p waits for such a file.
func (e *engine) tooLargeAt(p string) bool {
	g, _, ok := gitDirOf(p)
	if !ok {
		return false
	}
	for q := range e.tooLarge {
		if isUnder(q, g) {
			return true
		}
	}
	return false
}
