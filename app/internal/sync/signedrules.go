package sync

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The rules of signed changes (state.md §18). They decide and do nothing: no disk, no network, no record is touched here. The
// engine tells them what lies at a path and what this device knows of it (K), and gets back what happens there.

// incoming is one change of one path as the hub gives it: of the index, the feed, one entry, the current of a 409 or the history.
type incoming struct {
	Path   string
	Entry  *contract.Entry        // nil: a delete
	Signed *contract.ChangeSigned // nil: it came without
}

// signBook is what the rules ask of the Book (package signing).
type signBook interface {
	CheckChange(ns string, e contract.Entry, s contract.ChangeSigned) (contract.Machine, error)
	// SignChange signs with this stamp. A database and its -wal need the same one.
	SignChange(ns string, e contract.Entry, before, stamp int64) (contract.ChangeSigned, error)
	Me() string
	Place() int
}

// signedRules are the rules for one space.
type signedRules struct {
	ns   string
	book signBook
	// why is the reason for an error of CheckChange.
	why func(error) reason
	// stays reports a path in a folder that stays on this computer only, by its own records (keep-here.md §10).
	stays func(path string) bool
	// server: this machine is one. A computer carries out no server's delete of an object of git.
	server bool
}

// checked is a change after steps 1 to 5 of state.md §18.4.
type checked struct {
	incoming
	Why reason // "": it checks out
	By  contract.Machine
	K   known // what this device knows of the path when it took it
	// Saw is the stamp of the newest text there that its writer can have seen: Before, or less of a machine that was lost. Until, of such a one,
	// is the time of the list that took it off; 0: it is of no such one (ofLost).
	Saw, Until int64
	// From is where the way to this change begins that was shown here: the `before` of its first step, when each one after that has the stamp
	// of the one in front as its own, in this pull or while they wait here (shownFrom). 0: nobody knows of a step before it.
	From int64
}

// ofLost is c as a change of a machine that the person lost: whoever has its keys now cannot know what was signed after until (state.md §18.8).
func (c checked) ofLost(until int64) checked {
	c.Until, c.Saw, c.K.Saw = until, min(c.Saw, until), min(c.K.Saw, until)
	return c
}

// stampMax is the largest number that JavaScript holds exactly (files-api.md §8.10).
const stampMax = 1<<53 - 1

// goneEntry is what a signed delete says of its path.
func goneEntry(p string) contract.Entry {
	return contract.Entry{Path: p, Kind: contract.EntryKind(contract.ChangeGone)}
}

func (in incoming) entry() contract.Entry {
	if in.Entry == nil {
		return goneEntry(in.Path)
	}
	return *in.Entry
}

// check goes through steps 1 to 5 of state.md §18.4, in their order: is it used at all? The stamps come after it (plan).
func (r signedRules) check(in incoming) checked {
	c := checked{incoming: in}
	if in.Signed == nil {
		c.Why = reasonUnsigned
		return c
	}
	e, s := in.entry(), *in.Signed
	switch contract.SignedChangeKind(e.Kind) {
	case contract.ChangeFile, contract.ChangeSymlink, contract.ChangeDir:
	case contract.ChangeGone:
		if in.Entry != nil { // a delete has no entry
			c.Why = reasonFormat
			return c
		}
	default:
		c.Why = reasonFormat
		return c
	}
	by, err := r.book.CheckChange(r.ns, e, s)
	if err != nil {
		c.Why = cmp.Or(r.why(err), reasonList) // an error without a reason: the change waits
	}
	early := c.Why == reasonFormat || c.Why == reasonList || c.Why == reasonUnknownWriter
	switch {
	case early:
	case r.stays != nil && r.stays(in.Path):
		if c.Why = reasonNotAllowed; err == nil {
			c.By = by // a computer did nothing wrong there (usePath)
		}
	case err != nil:
	case e.Path != in.Path: // a good change of another path
		c.Why = reasonSignature
	case s.Before < 0 || s.Stamp <= s.Before || s.Stamp > stampMax: // its machine signed numbers that lock the path
		c.Why = reasonNotAllowed
	case by.Kind == contract.KindServer && s.Stamp > 2*contract.StampClockMaxMs: // so would a server's near the largest one
		c.Why = reasonNotAllowed
	}
	if c.Why == "" {
		c.By, c.K, c.Saw = by, knownOf(r.ns, e, s), s.Before
	}
	return c
}

// whatItIs is what makes two entries the same to a person: a time alone does not count.
type whatItIs struct {
	Kind contract.EntryKind
	ID   string // of a file and a link
	Exec bool
}

func contentOf(e contract.Entry) whatItIs {
	switch e.Kind {
	case contract.EntryDir:
		return whatItIs{Kind: e.Kind}
	case contract.EntrySymlink:
		return whatItIs{Kind: e.Kind, ID: e.ContentID}
	}
	return whatItIs{Kind: e.Kind, ID: e.ContentID, Exec: e.Exec}
}

// standing says what lies at a path.
type standing int

const (
	// standsNone: nothing.
	standsNone standing = iota
	// standsTaken: the content of K, also when only its time moved.
	standsTaken
	// standsOwn: something that no other machine has: it changed here since, or was never sent.
	standsOwn
)

// here is what this device has at a path, and knows of it.
type here struct {
	Is standing
	K  known
	// Content is of what lies there; with standsNone, of the entry that K stands for.
	Content whatItIs
	// Base, with standsOwn, is of the entry that K stands for: the text that was written over here. The zero value: not known.
	Base whatItIs
	// OfServer: a server wrote what lies there. The zero value, a computer did or nobody knows: then no server takes it away for good.
	OfServer bool
	// NoExec: this disk has no executable bit, so two files never differ in it (D-425).
	NoExec bool
	// Lost: nothing is there, or a file of git without its text, and no person did that: the disk lost it (state.md §9, §12.3).
	Lost bool
	// Sent is the sum of the change that this device sent and got no answer to; "": none.
	Sent string
	// Until is checked.Until of the change K: its clock can have been ahead of the list that took it off.
	Until int64
}

// seenBy reports whether the writer of c saw what is known here.
func (h here) seenBy(c checked) bool { return c.Saw >= h.K.Stamp || h.Until > 0 && c.Saw >= h.Until }

func (h here) same(e *contract.Entry) bool { return h.is(h.Content, e) }

func (h here) is(a whatItIs, e *contract.Entry) bool {
	if e == nil {
		return false
	}
	b := contentOf(*e)
	if h.NoExec {
		a.Exec, b.Exec = false, false
	}
	return a == b
}

// deleted: a person or a program deleted it here, and the hub has not heard of it.
func (h here) deleted() bool { return h.Is == standsNone && h.K.is() && !h.K.Gone && !h.Lost }

// unseen: c is older than the delete that is known here, and newer than what that one's writer knew: its clock was ahead, or the hub's
// storage went back. It lands, K stays that delete, and what landed goes up again on top of it (usePath).
func (h here) unseen(c checked) bool { return h.K.unseen(c) && (h.Is == standsNone || !h.K.Gone) }

func (k known) unseen(c checked) bool {
	return c.Entry != nil && k.is() && k.Saw < c.K.Stamp && c.K.Stamp < k.Stamp && (k.Saw > 0 || !k.Gone) && (k.Gone || !inGit(c.Path))
}

// deed is what happens at a path.
type deed int

const (
	// deedNone: nothing.
	deedNone deed = iota
	// deedKnow: only K moves. The content is here already, or there was nothing to delete, or this device wrote over that very
	// text since: then what is here is still its own, and goes up on top.
	deedKnow
	// deedLand: the change lands, by all rules of state.md §5 to §12.
	deedLand
	// deedBoth: what is here becomes a conflict copy first, then the change lands. In .git both commits stay in git's own way
	// (state.md §12.3).
	deedBoth
	// deedStays: a delete that is not carried out. The file stays, K is that delete, and the file goes up on top of it.
	deedStays
)

// step is one thing that happens at a path.
type step struct {
	Do deed
	In checked // the change; K becomes In.K when the step is done
	// Keep: what is here goes into kept/files first, unless it becomes a conflict copy anyway (state.md §18.5).
	Keep bool
	// Hidden: a step between what is here and the change was not shown here. So nobody can tell whether its writer knew what is here.
	Hidden bool
	// OfServer is here.OfServer once the step is done, to be kept in the record of the file.
	OfServer bool
	// Was is the change that was here, with deedBoth: the copy has its machine and its time in the name (copyName), so that every
	// machine makes the same one. The zero value: what is here is this device's own, and the copy has its name, as ever.
	Was known
}

// signedPlan is what happens at one path after a pull, an index or a 409.
type signedPlan struct {
	// Steps are done one after the other. There is more than one only when neither of two changes of one pull saw the other, or
	// when something comes on top of this device's own change whose answer was lost.
	Steps []step
	// Send: what is here, or that it was deleted here, goes up after the steps, with Before and on top of Base. Those two are set
	// whenever the plan knows what the hub has now.
	Send   bool
	Before int64
	Base   *contract.Base
	// Wait: this device signs nothing for the path (state.md §18.12), neither a change nor a delete.
	Wait bool
	// Not are the changes that were not used, for the notes and for `lunafold status`.
	Not []checked
}

// plan decides about one path. items are its changes of one pull in the order of the feed, each through check; or the one
// that the index or a 409 shows. now: the last of them is what the hub has there now, and without any it has nothing there.
func (r signedRules) plan(h here, items []checked, now bool) signedPlan {
	var out signedPlan
	var next *step  // decided and not in out.Steps: a later change can take its place without being fetched
	was, on := h, h // was: what lies there when next begins
	put := func(s step) { next = &s }
	flush := func() {
		if next != nil {
			out.Steps, next, was = append(out.Steps, *next), nil, on
		}
	}
	for _, c := range items {
		if c.Why != "" {
			out.Not = append(out.Not, c)
			continue
		}
		if !r.server && c.Entry == nil && c.By.Kind == contract.KindServer && namedByContent(c.Path) {
			continue
		}
		do := judge(on, c)
		if do == deedLand && c.Entry == nil && next != nil && next.Do == deedBoth {
			flush() // a delete makes no copy of what was here
		}
		if do == deedLand && next != nil && next.Do == deedKnow && h.Sent != "" && next.In.K.Sum == h.Sent {
			flush() // this device's own change is recorded first: what comes on top of it finds nothing unsent here, and its way begins there
		}
		comes := next != nil && next.In.Entry != nil && (next.Do == deedLand || next.Do == deedBoth)
		hidden := on.hidden(c)
		if c.From == 0 {
			if c.From = c.Signed.Before; next != nil && c.From == next.In.K.Stamp {
				c.From = next.In.From
			}
		}
		keep := hidden || !comes && c.By.Kind == contract.KindServer && !on.OfServer
		switch do {
		case deedNone:
			continue
		case deedKnow:
			if next != nil && (next.Do == deedLand || next.Do == deedBoth) { // what is decided still has to happen
				next.In = c
			} else {
				put(step{Do: do, In: c})
			}
		case deedLand:
			s := step{Do: do, In: c, Keep: keep && on.Is == standsTaken, Hidden: hidden && on.Is == standsTaken}
			if next != nil && (next.Do == deedLand || next.Do == deedBoth) {
				s.Do, s.Keep, s.Hidden, s.Was = next.Do, s.Keep || next.Keep, s.Hidden || next.Hidden, next.Was
			}
			put(s)
		case deedBoth:
			s := step{Do: do, In: c}
			if on.Is == standsTaken {
				s.Was = on.K
			}
			if comes { // its text has to be here before it can be kept beside the other
				flush()
			}
			put(s)
		case deedStays:
			if comes {
				flush()
			}
			put(step{Do: do, In: c})
		}
		on = after(on, c, do)
		next.OfServer = on.OfServer
		if next.Keep || next.Do == deedBoth || next.Do == deedStays {
			next.In.From = 0 // what is here is put away or beside for it: what comes on top of it later, alone, has to do that too
		}
	}
	if next != nil && (next.Do == deedLand || next.Do == deedBoth) {
		switch {
		case was.Is != standsNone && !was.Lost && was.same(next.In.Entry), was.Is == standsNone && next.In.Entry == nil: // there and back again
			next = &step{Do: deedKnow, In: next.In, OfServer: was.OfServer && next.In.By.Kind == contract.KindServer}
		case was.Is == standsNone || was.Content.Kind == contract.EntryDir || namedByContent(next.In.Path):
			next.Keep, next.Hidden = false, false
		case next.In.Until > 0 && next.In.Entry == nil:
			next.Keep = true // a lost machine deleted it. What comes on top of a delete replaces the file, as ever
		}
	}
	flush()
	if now {
		r.settle(&out, on, items)
	}
	return out
}

// hidden reports whether a step between what is here and c was not shown here: nobody can tell then whether the writer of c knew what is here.
func (h here) hidden(c checked) bool {
	return c.Signed.Before > h.K.Stamp && (c.From == 0 || c.From != h.K.Stamp)
}

// namedByContent reports an object of git, also of a submodule: its name says what is in it.
func namedByContent(p string) bool {
	_, object := objectFile(p)
	return object != ""
}

// judge is the table of state.md §18.5 for one change that checks out.
func judge(h here, c checked) deed {
	if namedByContent(c.Path) { // it has no K, and §12.2 decides about its delete
		if c.Entry != nil && h.Is != standsNone && !h.Lost {
			return deedKnow
		}
		return deedLand
	}
	same := h.Is != standsNone && h.same(c.Entry)
	switch {
	case h.K.is() && h.K.Sum != "" && c.K.Sum == h.K.Sum: // the very one that is known
		if h.Lost && c.Entry != nil {
			return deedLand
		}
		return deedNone
	case c.K.Stamp < h.K.Stamp:
		switch {
		case !h.unseen(c) || same || h.Sent != "" && c.K.Sum == h.Sent: // its own, which something else took the place of here
			return deedNone
		case h.Is == standsNone:
			return deedLand
		}
		return deedBoth // K stays, and what landed goes up again on top of it
	case h.Sent != "" && c.K.Sum == h.Sent: // this device's own, whose answer was lost. What was written since goes on top of it
		return deedKnow
	case c.K.Stamp == h.K.Stamp && (same || h.Is == standsNone && h.K.Gone): // two machines, one moment, and nothing here that could go
		return deedNone
	case h.Is == standsNone:
		if c.Entry == nil || h.deleted() && h.same(c.Entry) && !halfOfPair(c.Path, c.Entry) { // a database with a -wal comes back as a whole
			return deedKnow
		}
		return deedLand
	case same, h.Is == standsOwn && !h.Lost && h.is(h.Base, c.Entry): // or it is the very text that was written over here
		return deedKnow
	case h.Is == standsOwn || !h.K.is():
		if c.Entry == nil {
			return deedStays
		}
		return deedBoth
	case h.seenBy(c) && c.K.Stamp > h.K.Stamp:
		return deedLand
	case c.Entry == nil:
		return deedStays
	}
	return deedBoth // neither saw the other
}

// halfOfPair: e is a database that went up with a -wal, or a -wal: what is in one of the two says nothing about the rows of both.
func halfOfPair(p string, e *contract.Entry) bool {
	_, part := dbOf(p)
	return e.Wal || part == dbWal && !inGit(p)
}

// after is what is here when do was done with c.
func after(h here, c checked, do deed) here {
	was := h
	h.K, h.Until, h.Lost = c.K, c.Until, false
	if c.K.Stamp < was.K.Stamp { // unseen: what that one's writer had seen stays seen
		h.K.Saw = max(c.K.Saw, was.K.Saw)
	}
	if c.K.Sum == h.Sent || do == deedLand || do == deedBoth { // what this device sent does not speak of another one's text
		h.Sent = ""
	}
	switch {
	case do == deedStays:
		h.Is, h.Base = standsOwn, whatItIs{}
	case do == deedKnow && was.Is == standsNone:
		if c.Entry != nil {
			h.Content = contentOf(*c.Entry)
		}
	case do == deedKnow && !was.same(c.Entry) && !namedByContent(c.Path): // this device's own change, and another text since
		h.Is, h.Base = standsOwn, whatItIs{}
		if c.Entry != nil {
			h.Base = contentOf(*c.Entry)
		}
	case c.Entry == nil:
		h.Is, h.Content = standsNone, whatItIs{}
	default:
		h.Is, h.Content = standsTaken, contentOf(*c.Entry)
		h.OfServer = c.By.Kind == contract.KindServer && (do != deedKnow || h.OfServer) // a server that signs a computer's text did not write it
	}
	return h
}

// settle compares what is here after the steps with what the hub has now: does something go up again, or wait?
func (r signedRules) settle(out *signedPlan, h here, items []checked) {
	var c *checked
	base := contract.BaseAbsent()
	if len(items) > 0 {
		c = &items[len(items)-1]
		if c.Entry != nil {
			base = contract.BaseVersion(c.Entry.Version)
		}
	}
	if c != nil && (c.Why == reasonFormat || c.Why == reasonList) {
		out.Wait = true // something is there that this device cannot read, or not yet
		return
	}
	shown := c != nil && c.Why == ""
	if shown && (c.K.Stamp < h.K.Stamp || c.K.Stamp == h.K.Stamp && c.Entry != nil && h.Is == standsNone && h.K.Gone) {
		old := *c
		old.Why = reasonOlder
		out.Not = append(out.Not, old)
		shown = false
	}
	switch {
	case h.Is == standsOwn, h.deleted():
		out.Send = true
	case h.Is == standsTaken: // the hub shows less than this device knows: nothing, an older one or one that does not check out
		out.Send = !shown || h.K.Gone || c.Entry != nil && !h.same(c.Entry) // or it landed over a change that did not see it (unseen)
	case h.Is == standsNone && h.K.Gone: // the hub forgot a delete, and shows an entry that its writer had seen
		out.Send = !shown && c != nil && c.Why == "" && c.Entry != nil && c.K.Stamp <= h.K.Saw
	}
	out.Before, out.Base = h.K.Stamp, base
}

// belongs reports whether a -wal is that of a database: one machine wrote them with one stamp.
func belongs(db, wal known) bool { return db.is() && db.Stamp == wal.Stamp && db.By == wal.By }

// walSeen is what the hub has at the -wal of a database. The zero value: nothing, or a delete that does not count.
type walSeen struct {
	k   known // of the entry or the delete that counts
	not bool  // there is an entry that does not count, or one that is older than what this device knows
}

// Why a database and what the hub has at its -wal do not belong together.
const (
	halfNot     = "the -wal that your hub shows beside it is an older one than this machine had, or no machine on your list signed it"
	halfMissing = "your hub does not show the -wal that belongs to it"
	halfOther   = "the -wal that your hub shows beside it belongs to another version of it"
)

// pairOf decides about a database, which is here or comes with the K db, and its -wal, of which this device knows wal (state.md §18.11).
// "": the hub has all of it, so it lands: with the -wal when that is an entry, else without one. Any other answer is why both wait.
func pairOf(db, wal known, hub walSeen) (why string) {
	switch w := hub.k; {
	case hub.not:
		return halfNot
	case !w.is():
		if wal.is() && !wal.Gone {
			return halfMissing
		}
	case belongs(db, w), w.Gone && w.Stamp < db.Stamp: // it was written without one since that delete
	default:
		return halfOther
	}
	return ""
}

// goneName stands in a conflict copy's name for a machine that is on the list no more.
const goneName = "removed machine"

// copyName is the name of the conflict copy of p when the text that was there is that of the change k: every machine with
// the same list makes the same one. there says what lies at a path: nothing, that text, or another one. here: the copy lies there
// already, and nothing has to be written.
func copyName(p string, k known, list contract.MachineList, there func(path string) (is, same bool)) (cp string, here bool) {
	name := goneName
	if i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool { return m.ID == k.By }); i >= 0 {
		name = list.Machines[i].Name
	}
	cp = conflictPath(p, name, time.UnixMilli(k.Stamp), func(q string) bool {
		is, same := there(q)
		here = is && same
		return is && !same
	})
	return cp, here
}

// signedPut is a change of this device with its signature, ready to go up.
type signedPut struct {
	Change contract.Change
	Signed contract.ChangeSigned
	K      known // what this device knows of the path once the hub has stored it
}

// nextStamp is the stamp of changes that are signed now, on top of these. A clock that is behind what is known gives no two
// machines the same one: a machine that has the same number for another text would not see that its own was never read.
func nextStamp(now int64, before ...int64) int64 {
	now = min(max(now, 0), contract.StampClockMaxMs)
	b := slices.Max(append([]int64{0}, before...)) // not on top of the caller's own
	if now > b {
		return now
	}
	return b + 1 + now%1000
}

// ownStamp is the first number from stamp on that only the machine with this place gives: its rest is the place. Two that save in one moment,
// or whose clocks are both behind, would else now and then give one number to two texts. Whoever deletes the one then seems to have seen the
// other too, and that one goes without a copy (D-1669).
func ownStamp(stamp int64, place int) int64 {
	return stamp + ((int64(place)-stamp)%contract.StampPlaces+contract.StampPlaces)%contract.StampPlaces
}

// sign makes the signed form of the changes of this device at now, epoch milliseconds: before is K of each path, or Before of its
// plan. All of them get one stamp: one change alone, or a database with its -wal.
func (r signedRules) sign(now int64, changes []contract.Change, before []int64) ([]signedPut, error) {
	if len(changes) != len(before) {
		return nil, errors.New("signed: a change without what it replaces")
	}
	stamp := ownStamp(nextStamp(now, before...), r.book.Place())
	out := make([]signedPut, 0, len(changes))
	for i, c := range changes {
		c.Wal = c.Op == contract.OpPut && slices.ContainsFunc(changes, func(o contract.Change) bool { return o.Op == contract.OpPut && o.Path == walOf(c.Path) })
		e, err := r.signable(&c, now)
		if err != nil {
			return nil, err
		}
		s, err := r.book.SignChange(r.ns, e, before[i], stamp)
		if err != nil {
			return nil, err
		}
		out = append(out, signedPut{Change: c, Signed: s, K: knownOf(r.ns, e, s)})
	}
	return out, nil
}

// signable is the entry that c makes, and c as it may go up (state.md §18.1): the hub changes nothing of it any more.
func (r signedRules) signable(c *contract.Change, now int64) (contract.Entry, error) {
	if c.Recursive != nil && *c.Recursive {
		return contract.Entry{}, fmt.Errorf("signed: a delete of %q with all that is in it names more than one path", c.Path)
	}
	mtime := func() int64 {
		m := int64(0)
		if c.MtimeMs != nil {
			m = min(max(*c.MtimeMs, 0), max(now, 0))
		}
		c.MtimeMs = &m
		return m
	}
	switch c.Op {
	case contract.OpDelete:
		return goneEntry(c.Path), nil
	case contract.OpMkdir:
		return contract.Entry{Path: c.Path, Kind: contract.EntryDir, MtimeMs: mtime()}, nil
	case contract.OpPut:
	default:
		return contract.Entry{}, fmt.Errorf("signed: %s names two paths", c.Op)
	}
	if c.BytesFrom == r.book.Me() {
		c.BytesFrom = ""
	}
	e := contract.Entry{
		Path: c.Path, Kind: c.Kind, MtimeMs: mtime(), Chunks: c.Chunks, ContentID: c.ContentID, Target: c.Target,
		NeverSyncOverride: c.NeverSyncOverride, BytesFrom: c.BytesFrom, Result: c.Result, Cut: c.Cut, Wal: c.Wal,
	}
	if c.Size != nil {
		e.Size = *c.Size
	}
	if c.Kind == contract.EntryFile && c.Exec != nil {
		e.Exec = *c.Exec
	}
	return e, nil
}

// eachDelete is the delete of a folder path by path, the deepest first: versions are those of its entries, the folder's own too.
func eachDelete(versions map[string]int64) []contract.Change {
	paths := make([]string, 0, len(versions))
	for p := range versions {
		paths = append(paths, p)
	}
	slices.SortFunc(paths, func(a, b string) int { return strings.Compare(b, a) }) // what is in a folder comes after it in this order
	out := make([]contract.Change, 0, len(paths))
	for _, p := range paths {
		out = append(out, contract.Delete(p, contract.BaseVersion(versions[p]), false))
	}
	return out
}
