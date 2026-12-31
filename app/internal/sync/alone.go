package sync

import (
	"cmp"
	"maps"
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
// changed in it, since a branch must not go before the objects that it names, and of a database it is both files.
// While the data layer has the big files (handing) none of this happens.

// Variables so tests can shorten them: aloneBytes is dataMinBytes, maxFileBytes the limit of one file.
var (
	aloneBytes   int64 = contract.DataMinBytes
	maxFileBytes int64 = contract.MaxFileBytes
)

// ruleNoRoom is the invalid_name rule of what waits for room at the router.
const ruleNoRoom = "no_room"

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

// withoutAlone takes what belongs to a .git that waits out of a batch.
func (e *engine) withoutAlone(batch []change) []change {
	if len(e.lone) == 0 {
		return batch
	}
	return slices.DeleteFunc(slices.Clone(batch), func(c change) bool {
		g, _, ok := gitDirOf(c.path)
		small, alone := e.lone[g]
		if ok && alone {
			e.waitAlone(c, g, small)
		}
		return ok && alone
	})
}

// putAside takes the files out of a batch that have no room, the largest first: missing is what the router just said it lacks of them.
// all: it refused although there seemed to be room, so each of them is tried by itself. What needs no room goes on, the deletes that
// make some too, but not the one of the place where the text of a waiting file was before (oldPlace).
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
	out := map[string]bool{} // true: it is certain that it has no room
	for _, key := range slices.SortedFunc(maps.Keys(cost), func(a, b string) int { return cmp.Or(cmp.Compare(cost[a], cost[b]), cmp.Compare(a, b)) }) {
		short := known && cost[key] > free
		if !short {
			free -= cost[key]
		}
		if short || all {
			out[key] = short
		}
	}
	if len(out) == 0 {
		return batch
	}
	var rest, waits []change
	for _, c := range batch {
		if key := e.aloneKey(c.path); !mapHas(out, key) {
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
	e.roomSeen, _ = e.room(!e.laptop())
	e.why = &contract.SyncWaiting{For: contract.WaitForRoom} // a day that was used up before is over: it took the question
	for key, short := range out {
		if short {
			e.told[key] = true
		}
	}
	e.noteBudget()
	e.s.hold.Refused(pace.ReasonRoom, e.clock().Now(), time.Time{})
	return rest
}

func mapHas(m map[string]bool, key string) bool { _, ok := m[key]; return ok }

// oldPlace finds the delete in list of the place that the new file c had before it was changed too, -1 for none: the same file on the
// disk, or a text of about its size in the same project. A larger file that is deleted goes at once: that is how room is made.
func (e *engine) oldPlace(c change, list []change) int {
	if c.op != contract.OpPut || c.since() != 0 || inGit(c.path) {
		return -1
	}
	best, off, in := -1, int64(0), e.projects()
	for i, d := range list {
		r := e.recs[d.path]
		if d.op != contract.OpDelete || d.kind != contract.EntryFile || !r.observed() || in.of(d.path, false) != in.of(c.path, false) {
			continue
		}
		old, now := r.Local.Size, c.digest.Size
		if max(old, now) > contract.SingleChunkMaxBytes || max(old, now) > 2*min(old, now) {
			continue
		}
		by := max(old, now) - min(old, now)
		if r.Local.Ino == c.st.Ino {
			by = -1
		}
		if best < 0 || by < off {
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

// nameWaits has a warning name what waits for room, with its size and the limit: a file, a project, or the .git of one.
func (e *engine) nameWaits() {
	const prefix = "\x00" + ruleNoRoom + "\x00" // no valid path, so a look at the file does not end it
	named := map[string]map[string]any{}
	if e.why != nil && e.why.For == contract.WaitForRoom {
		for _, unit := range slices.Sorted(maps.Keys(e.told)) {
			sum := e.firstSums[unit]
			if sum.files == 0 || len(named) == contract.SyncProblemsMax {
				continue
			}
			d := map[string]any{"path": unit, "rule": ruleNoRoom, "bytes": sum.bytes, "files": sum.files, "limit": e.settings().StorageBudgetBytes}
			if _, inner, git := gitDirOf(unit); git && inner == "" {
				d["project"] = parentOf(unit)
			}
			named[prefix+unit] = d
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
			e.warn(contract.WarnInvalidName, key, "the router has no room for it", d)
		}
	}
}

// A file in a .git that is over maxFileBytes never goes, and nothing else of that .git goes before it (filter): on the other machines
// git would find a branch without its commits.

// noteTooLarge takes what the scan out says of them.
func (e *engine) noteTooLarge(out *scanOut) {
	for p := range e.tooLarge {
		if out.covers(p) && !out.excluded[p] {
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
