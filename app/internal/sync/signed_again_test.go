package sync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// fakeHub is an honest hub with an index, and the disk of one computer beside it.
type fakeHub struct {
	t       *testing.T
	s       *stampBook
	items   map[string]incoming
	perPage int
	// saves are the saves so far, commits the paths of each commit.
	saves   int
	commits [][]string
	// taken over by somebody between the page and the commit
	others map[string]bool
	// fail is asked before each commit.
	fail func() error

	disk     map[string]string // path to text
	copies   map[string]string
	secret   map[string]bool // protected
	never    map[string]bool
	landed   []string
	landFail error

	review   map[string]bool   // waits for the person
	kept     map[string]string // in kept/files
	keepFail map[string]error
	sent     []string // over what the hub has

	coming, invented, keptGone map[string]bool
}

const keptPlace = "~/.lunafold/kept/files/"

func newFakeHub(t *testing.T, s *stampBook) *fakeHub {
	return &fakeHub{t: t, s: s, items: map[string]incoming{}, perPage: 2, others: map[string]bool{}, disk: map[string]string{}, copies: map[string]string{}, secret: map[string]bool{}, never: map[string]bool{}, review: map[string]bool{}, kept: map[string]string{}, keepFail: map[string]error{}}
}

func (h *fakeHub) page(_ context.Context, cursor string) (items []incoming, next string, err error) {
	paths := slices.Sorted(maps.Keys(h.items))
	i, _ := slices.BinarySearch(paths, cursor)
	end := min(i+h.perPage, len(paths))
	for _, p := range paths[i:end] {
		items = append(items, h.items[p])
	}
	if end < len(paths) {
		next = paths[end]
	}
	return items, next, nil
}

func (h *fakeHub) sign(_ context.Context, changes []incoming) (map[string]bool, error) {
	if h.fail != nil {
		if err := h.fail(); err != nil {
			return nil, err
		}
	}
	refused := map[string]bool{}
	var paths []string
	for _, c := range changes {
		if h.others[c.Path] {
			refused[c.Path] = true
			continue
		}
		was := h.items[c.Path]
		if (was.Entry == nil) != (c.Entry == nil) || c.Entry != nil && c.Entry.ContentID != was.Entry.ContentID {
			h.t.Errorf("%s: signing changed what is there", c.Path)
		}
		h.items[c.Path] = c
		paths = append(paths, c.Path)
	}
	h.commits = append(h.commits, paths)
	return refused, nil
}

func (h *fakeHub) save() error { h.saves++; return saveStamps(h.t, h.s, nil, nil) }

func (h *fakeHub) here(p string) bool { _, ok := h.disk[p]; return ok }

func (h *fakeHub) stands(e contract.Entry) (standing, error) {
	text, ok := h.disk[e.Path]
	switch {
	case !ok:
		return standsNone, nil
	case e.Kind == contract.EntryDir && text == "/", digestBytes([]byte(text)).ContentID == e.ContentID:
		return standsTaken, nil
	}
	return standsOwn, nil
}

func (h *fakeHub) waits(p string) bool { return h.review[p] }

func (h *fakeHub) comes(in incoming) bool { return h.coming[in.Path] }

func (h *fakeHub) ever(in incoming) bool { return !h.invented[in.Path] }

func (h *fakeHub) hasKept(p string) bool { return h.keptGone[p] }

func (h *fakeHub) keep(_ context.Context, e contract.Entry) error {
	if err := h.keepFail[e.Path]; err != nil {
		return err
	}
	if _, twice := h.kept[e.Path]; twice {
		h.t.Errorf("%s is kept twice", e.Path)
	}
	h.kept[e.Path] = textOf[e.ContentID]
	return nil
}

func (h *fakeHub) over(p string) {
	if _, ok := h.disk[p]; !ok || h.s.unsaved() {
		h.t.Errorf("%s: sent with nothing here, or before what is kept was written down", p)
	}
	h.sent = append(h.sent, p)
}

func (h *fakeHub) syncs(p string) bool     { return !h.never[p] }
func (h *fakeHub) protected(p string) bool { return h.secret[p] }

func (h *fakeHub) fits(_ context.Context, db, wal contract.Entry) (bool, error) {
	return wal.Version >= db.Version, nil
}

func (h *fakeHub) land(_ context.Context, e contract.Entry, wal ...contract.Entry) error {
	if h.landFail != nil {
		return h.landFail
	}
	for _, e := range append([]contract.Entry{e}, wal...) {
		if is, _ := h.stands(e); is == standsOwn || is == standsTaken && len(wal) == 0 {
			h.t.Errorf("%s is written over", e.Path)
		}
		h.disk[e.Path] = textOf[e.ContentID]
		h.landed = append(h.landed, e.Path)
	}
	return nil
}

func (h *fakeHub) beside(_ context.Context, e contract.Entry, wal ...contract.Entry) error {
	for _, e := range append([]contract.Entry{e}, wal...) {
		h.copies[e.Path] = textOf[e.ContentID]
	}
	return nil
}

// textOf are the texts of the entries of these tests, by content id.
var textOf = map[string]string{}

func hubFile(p, text string, version int64) contract.Entry {
	e := fakeFile(p, text, version)
	textOf[e.ContentID] = text
	return e
}

const day = int64(24 * 3600 * 1000)

// afterRemoval is a computer that had taken work/a.txt, the delete of work/old.txt and a database with its -wal from gpu-box,
// and that knows by now that gpu-box is not on the list any more. The database has the size of one, by which the walk knows it.
func afterRemoval(t *testing.T, mine bool) (*stampBook, *fakeHub, *fakeBook) {
	t.Helper()
	s := fakeStamps(t, t.TempDir())
	h := newFakeHub(t, s)
	list := fakeListOfThree
	for i, e := range []contract.Entry{hubFile("work/a.txt", "from the server", 1), goneEntry("work/old.txt"), hubFile("work/x.db", dbText("rows"), 3), hubFile("work/x.db-wal", "more", 3)} {
		stamp := int64(1000 + i)
		if i == 3 {
			stamp-- // one stamp for both
		}
		it := signedBy(t, boxID, list, e, 10, stamp)
		h.items[e.Path] = it
		if _, err := s.take(e.Path, knownOf(fakeSpace, it.entry(), *it.Signed)); err != nil {
			t.Fatal(err)
		}
		if it.Entry != nil {
			h.disk[e.Path] = textOf[e.ContentID]
		}
	}
	// of another machine, and one of gpu-box that this computer never took
	h.items["work/b.txt"] = signedBy(t, pcID, list, hubFile("work/b.txt", "of the pc", 5), 0, 2000)
	h.items["work/late.txt"] = signedBy(t, boxID, list, hubFile("work/late.txt", "nobody saw it", 6), 0, 3000)
	next := contract.MachineList{N: 2, Machines: list.Machines[:2]}
	if err := s.machinesLeft(list, next, macID, mine, 5000); err != nil {
		t.Fatal(err)
	}
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	return s, h, &fakeBook{me: macID, list: next}
}

func TestAComputerSignsAgainWhatItHadTaken(t *testing.T) {
	s, h, mac := afterRemoval(t, true)
	pc := (&fakeBook{me: pcID, list: mac.list}).rules()
	if due, err := s.againDue(5000); err != nil || due != 5000 {
		t.Fatal(due, err)
	}
	if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]reason{"work/a.txt": "", "work/old.txt": reasonUnknownWriter, "work/x.db": "", "work/x.db-wal": "", "work/b.txt": "", "work/late.txt": reasonUnknownWriter} {
		if c := pc.check(h.items[p]); c.Why != want {
			t.Errorf("%s is %q for the others, want %q", p, c.Why, want)
		}
	}
	a, db, wal := h.items["work/a.txt"].Signed, h.items["work/x.db"].Signed, h.items["work/x.db-wal"].Signed
	if a.Before != 1000 || a.Stamp != ownStamp(5000, 0) || a.By != macID {
		t.Error("before is the stamp of the entry", a)
	}
	if db.Stamp != wal.Stamp || db.By != wal.By {
		t.Error("a database and its -wal do not belong together any more", db, wal)
	}
	wantK(t, s, "work/a.txt", knownOf(fakeSpace, h.items["work/a.txt"].entry(), *a))
	if k, _ := s.at("work/old.txt"); k.is() {
		t.Error("the delete of a server that left counts here", k)
	}
	lines, err := s.nobodyTook(5000, keptPlace)
	if err != nil || len(lines) != 1 || lines[0].line() != "gpu-box wrote 1 file before it was removed, and no machine took it. To see one: lunafold restore <path> (work/late.txt)" {
		t.Fatal(lines, err)
	}
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	if due, err := s.againDue(5000); err != nil || due != 0 {
		t.Fatal("it begins again", due, err)
	}
	if lines, err := s.nobodyTook(5000+aYear.Milliseconds(), keptPlace); err != nil || len(lines) != 1 {
		t.Fatal("the clock was a year behind when the walk ended, and nobody could read it", lines, err)
	}
	for range 24 { // it ran for a day since
		if _, err := s.countDays(nil, time.Hour, false); err != nil {
			t.Fatal(err)
		}
	}
	if lines, err := s.nobodyTook(5000+contract.HistoryRetentionDays*day-1, keptPlace); err != nil || len(lines) != 1 {
		t.Fatal(lines, err)
	}
	if lines, err := s.nobodyTook(5000+contract.HistoryRetentionDays*day, keptPlace); err != nil || len(lines) != 0 {
		t.Fatal("named for ever", lines, err)
	}
}

// A delete of a computer that left is signed again, one of a server is forgotten, also after a restart. One that somebody else made
// meanwhile, or that another machine of the list signed, stays as it is.
func TestWhoseDeleteIsSignedAgain(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	h := newFakeHub(t, s)
	list := fakeListOfThree
	for p, by := range map[string]string{"by-pc": pcID, "by-box": boxID, "newer-here": boxID, "by-mac": macID} {
		it := signedBy(t, by, list, goneEntry(p), 10, 1000)
		h.items[p] = it
		k := knownOf(fakeSpace, it.entry(), *it.Signed)
		if p == "newer-here" {
			k = known{Stamp: 1500, By: macID, Gone: true, Sum: "own"}
		}
		if _, err := s.take(p, k); err != nil {
			t.Fatal(err)
		}
	}
	mac := &fakeBook{me: macID, list: contract.MachineList{N: 2, Machines: list.Machines[:1]}}
	if err := s.machinesLeft(list, mac.list, macID, true, 5000); err != nil {
		t.Fatal(err)
	}
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.keptGone = map[string]bool{"by-box": true}                       // a computer had written what it deleted
	for id, waits := range map[string]bool{boxID: false, pcID: true} { // nothing waits for a delete that nobody signs again
		if left, err := s.leftBy(shownBy(id, "by", true)); err != nil || left != waits {
			t.Error("a file goes over the delete of", id, "only later:", left, err)
		}
	}
	if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(slices.Concat(h.commits...)); got != "[by-pc]" {
		t.Error("signed again:", got)
	}
	s = reopen(t, s)
	const line = "gpu-box deleted 1 file before you removed it. It is in ~/.lunafold/kept/files/. (by-box)"
	if lines, err := s.nobodyTook(5000, keptPlace); err != nil || len(lines) != 1 || lines[0].line() != line {
		t.Error(lines, err)
	}
	for p, want := range map[string]int64{"by-pc": ownStamp(5000, 0), "by-box": 0, "newer-here": 1500, "by-mac": 1000} {
		if k, err := s.at(p); err != nil || k.Stamp != want {
			t.Error(p, k, err)
		}
	}
}

// A database and its -wal are signed in one commit with one stamp, wherever a page of the index or a commit ends, or neither is.
func TestTheHalvesAreSignedTogether(t *testing.T) {
	const db, wal = "work/x.db", "work/x.db-wal"
	begin := func(t *testing.T, take ...contract.Entry) (*stampBook, *fakeHub, *fakeBook) {
		s := fakeStamps(t, t.TempDir())
		h := newFakeHub(t, s)
		h.kept = map[string]string{}
		list := fakeListOfThree
		for _, e := range take {
			it := signedBy(t, boxID, list, e, 10, 1000)
			h.items[e.Path] = it
			if _, err := s.take(e.Path, knownOf(fakeSpace, it.entry(), *it.Signed)); err != nil {
				t.Fatal(err)
			}
			if it.Entry != nil {
				h.disk[e.Path] = textOf[e.ContentID]
			}
		}
		next := contract.MachineList{N: 2, Machines: list.Machines[:2]}
		if err := s.machinesLeft(list, next, macID, true, 5000); err != nil {
			t.Fatal(err)
		}
		if err := saveStamps(t, s, nil, nil); err != nil {
			t.Fatal(err)
		}
		return s, h, &fakeBook{me: macID, list: next}
	}
	together := func(t *testing.T, h *fakeHub, r signedRules) {
		t.Helper()
		n := 0
		for _, paths := range h.commits {
			if len(paths) > contract.CommitMaxChanges {
				t.Errorf("a commit of %d", len(paths))
			}
			i := slices.Index(paths, db)
			if i >= 0 {
				n++
			}
			if i >= 0 != slices.Contains(paths, wal) {
				t.Errorf("one half alone in a commit of %d", len(paths))
			}
		}
		x, w := h.items[db], h.items[wal]
		if n != 1 || r.check(x).Why != "" || r.check(w).Why != "" || x.Signed.Stamp != w.Signed.Stamp || x.Signed.By != w.Signed.By {
			t.Errorf("signed in %d commits, by %s at %d and by %s at %d", n, x.Signed.By, x.Signed.Stamp, w.Signed.By, w.Signed.Stamp)
		}
	}

	for _, perPage := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("%d in a page", perPage), func(t *testing.T) {
			s, h, mac := begin(t, hubFile("work/a.txt", "a", 1), hubFile(db, dbText("rows"), 3), hubFile(wal, "more", 3))
			h.perPage = perPage
			if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
				t.Fatal(err)
			}
			together(t, h, mac.rules())
		})
	}
	for _, before := range []int{contract.CommitMaxChanges - 2, contract.CommitMaxChanges - 1, contract.CommitMaxChanges} {
		t.Run(fmt.Sprintf("behind %d others", before), func(t *testing.T) {
			var take []contract.Entry
			for i := range before { // of the size of a database, so that they are signed in one row with it
				take = append(take, hubFile(fmt.Sprintf("work/a%04d", i), dbText("a"), 1))
			}
			s, h, mac := begin(t, append(take, hubFile(db, dbText("rows"), 3), hubFile(wal, "more", 3))...)
			h.perPage = contract.PageMax
			if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
				t.Fatal(err)
			}
			together(t, h, mac.rules())
		})
	}
	t.Run("the server deleted the -wal", func(t *testing.T) { // without that delete the others would wait for a -wal
		s, h, mac := begin(t, hubFile(db, dbText("rows"), 3), goneEntry(wal))
		if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
			t.Fatal(err)
		}
		together(t, h, mac.rules())
		if k, _ := s.at(wal); !k.Gone || k.By != macID {
			t.Error("this computer does not know of its own delete", k)
		}
	})
	t.Run("one that went to sleep signed the database alone", func(t *testing.T) { // as a program before this one did it
		s, h, mac := begin(t, hubFile(db, dbText("rows"), 3), hubFile(wal, "more", 3))
		h.items[db] = signedBy(t, pcID, mac.list, *h.items[db].Entry, 1000, 4000)
		if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
			t.Fatal(err)
		}
		together(t, h, mac.rules())
	})
	t.Run("a -wal that this computer never took", func(t *testing.T) {
		s, h, mac := begin(t, hubFile(db, dbText("rows"), 3))
		h.items[wal] = signedBy(t, boxID, fakeListOfThree, hubFile(wal, "of another version", 2), 0, 900)
		if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
			t.Fatal(err)
		}
		if h.kept[wal] != "of another version" || fmt.Sprint(h.sent) != "["+db+"]" || !s.free[wal] {
			t.Error("kept", h.kept, "sent", h.sent, "free", s.free)
		}
		if got := slices.Concat(h.commits...); slices.Contains(got, wal) || slices.Contains(got, db) {
			t.Error("signed", got)
		}
	})
	t.Run("the hub hides the -wal", func(t *testing.T) {
		s, h, mac := begin(t, hubFile(db, dbText("rows"), 3), hubFile(wal, "more", 3))
		it := h.items[wal]
		delete(h.items, wal)
		if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil || len(slices.Concat(h.commits...)) != 0 {
			t.Fatal("the database is signed without it", h.commits, err)
		}
		h.items[wal] = it
		if due, err := s.againDue(5000); err != nil || due == 0 {
			t.Fatal("it is never looked at again", due, err)
		}
		if err := s.signAgain(t.Context(), h, mac.rules(), 5000+contract.FullRescanIntervalS*1000); err != nil {
			t.Fatal(err)
		}
		together(t, h, mac.rules())
	})
}

func TestAnotherComputerWaitsAndSignsWhatIsLeft(t *testing.T) {
	s, h, mac := afterRemoval(t, false)
	if err := s.signAgain(t.Context(), h, mac.rules(), 5000+contract.SignAgainWaitMs-1); err != nil || len(h.commits) != 0 {
		t.Fatal("too early", h.commits, err)
	}
	// the first one had time for one file
	h.items["work/a.txt"] = signedBy(t, pcID, mac.list, *h.items["work/a.txt"].Entry, 1000, 6000)
	if err := s.signAgain(t.Context(), h, mac.rules(), 5000+contract.SignAgainWaitMs); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(slices.Concat(h.commits...)); got != "[work/x.db work/x.db-wal]" {
		t.Error(got)
	}
	if lines, err := s.nobodyTook(5000+contract.SignAgainWaitMs, keptPlace); err != nil || len(lines) != 0 {
		t.Error("only the computer that removed it names them", lines, err)
	}
}

// What the hub shows in the name of the machine that left has to be the very change that was taken.
func TestSigningAgainIsNoStampForTheHub(t *testing.T) {
	s, h, mac := afterRemoval(t, true)
	for p, change := range map[string]func(it *incoming, e *contract.Entry){
		"work/a.txt":    func(_ *incoming, e *contract.Entry) { *e = hubFile(e.Path, "of the hub", 9) },
		"work/x.db":     func(_ *incoming, e *contract.Entry) { e.MtimeMs++ },
		"work/x.db-wal": func(it *incoming, _ *contract.Entry) { it.Signed.Stamp += 5000 },
	} {
		it := h.items[p]
		e, sg := *it.Entry, *it.Signed
		it.Entry, it.Signed = &e, &sg
		change(&it, &e)
		h.items[p] = it
	}
	h.items["work/old.txt"] = incoming{Path: "work/old.txt", Entry: new(contract.Entry), Signed: h.items["work/old.txt"].Signed}
	*h.items["work/old.txt"].Entry = hubFile("work/old.txt", "back again", 9)
	if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
		t.Fatal(err)
	}
	if len(h.commits) != 0 {
		t.Fatal("signed for the hub:", h.commits)
	}
}

func TestSigningAgainGoesOnAfterAnErrorAndARestart(t *testing.T) {
	s, h, mac := afterRemoval(t, true)
	h.perPage = 5 // the -wal comes in the second commit
	quota := contract.NewError(contract.CodePlatformQuotaExceeded, "the day is used up")
	tries := 0
	h.fail = func() error {
		if tries++; tries == 2 {
			return quota
		}
		return nil
	}
	if err := s.signAgain(t.Context(), h, mac.rules(), 5000); !errors.Is(err, quota) {
		t.Fatal(err)
	}
	first := slices.Concat(h.commits...)
	s = reopen(t, s)
	h.s, h.commits = s, nil
	if err := s.signAgain(t.Context(), h, mac.rules(), 7000); err != nil {
		t.Fatal(err)
	}
	all := append(first, slices.Concat(h.commits...)...)
	if slices.Sort(all); fmt.Sprint(all) != "[work/a.txt work/x.db work/x.db-wal]" {
		t.Fatal("each one once:", all)
	}
	if a, b := h.items["work/x.db"].Signed.Stamp, h.items["work/x.db-wal"].Signed.Stamp; a != b {
		t.Fatal("a cut between a database and its -wal parts them", a, b)
	}
}

// Somebody wrote the file between the page and the commit: the stamp stays, and the engine meets the new text like any 409.
func TestSigningAgainLeavesWhatIsNewer(t *testing.T) {
	s, h, mac := afterRemoval(t, true)
	h.others["work/a.txt"] = true
	before, _ := s.at("work/a.txt")
	if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
		t.Fatal(err)
	}
	wantK(t, s, "work/a.txt", before)
}

// Nobody took what gpu-box wrote last, and there is a file here: its text is kept first, and only then the own one goes over it.
func TestWhatNobodyTookIsKeptBeforeTheOwnFileGoesUp(t *testing.T) {
	s, h, mac := afterRemoval(t, false) // also on a computer that did not remove it
	add := func(e contract.Entry, stamp int64) {
		h.items[e.Path] = signedBy(t, boxID, fakeListOfThree, e, 0, stamp)
	}
	h.disk["work/late.txt"] = "written here"
	add(hubFile("work/a.txt", "a second one", 7), 4000) // above K
	add(hubFile("work/same.txt", "the same", 7), 4000)
	h.disk["work/same.txt"] = "the same"
	add(hubFile("work/room.txt", "no room for it", 7), 4000)
	h.disk["work/room.txt"] = "here too"
	add(hubFile("work/older.txt", "seen long ago", 7), 4000)
	h.disk["work/older.txt"] = "newer"
	add(hubFile("work/review.txt", "starts programs", 7), 4000)
	h.disk["work/review.txt"], h.review["work/review.txt"] = "before it", true
	add(hubFile("work/coming.txt", "checked out before", 7), 4000)
	h.disk["work/coming.txt"], h.coming = "before it", map[string]bool{"work/coming.txt": true} // its pieces are still to come
	add(hubFile("work/not of the box.txt", "made up", 7), 4000)
	h.disk["work/not of the box.txt"], h.invented = "mine", map[string]bool{"work/not of the box.txt": true}
	h.keepFail["work/room.txt"] = errors.New("no space left on device")
	if _, err := s.take("work/older.txt", known{Stamp: 4500, By: macID}); err != nil {
		t.Fatal(err)
	}
	now := int64(5000 + contract.SignAgainWaitMs)
	if left, err := s.leftBy(shownBy(boxID, "work/room.txt", false)); err != nil || !left {
		t.Fatal("the engine may send over it at once", err)
	}
	if left, err := s.leftBy(shownBy(pcID, "work/b.txt", false)); err != nil || left {
		t.Fatal("over one of a machine of the list it may", err)
	}
	if err := s.signAgain(t.Context(), h, mac.rules(), now); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"work/late.txt": "nobody saw it", "work/a.txt": "a second one"}; !maps.Equal(h.kept, want) {
		t.Error("kept", h.kept)
	}
	if slices.Sort(h.sent); fmt.Sprint(h.sent) != "[work/a.txt work/late.txt work/not of the box.txt work/older.txt work/same.txt]" {
		t.Error("sent", h.sent)
	}
	const line = "gpu-box wrote 2 files before it was removed, and no machine took them. They are in ~/.lunafold/kept/files/. (work/a.txt, work/late.txt)"
	if lines, err := s.nobodyTook(now, keptPlace); err != nil || len(lines) != 1 || lines[0].line() != line {
		t.Error(lines, err)
	}
	// The one without room waits, over a restart, and the engine still sends nothing over it.
	due, err := s.againDue(now)
	if left, err := s.leftBy(shownBy(boxID, "work/a.txt", false)); err != nil || left {
		t.Error("another path waits for it", err)
	}
	if left, err2 := s.leftBy(shownBy(boxID, "work/room.txt", false)); err != nil || err2 != nil || !left || due != now+contract.FullRescanIntervalS*1000 {
		t.Fatal(due, left, err, err2)
	}
	if err := h.save(); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	h.s, h.sent = s, nil
	delete(h.keepFail, "work/room.txt")
	h.review["work/review.txt"] = false
	h.coming, h.disk["work/coming.txt"] = nil, "checked out before" // it landed
	if _, err := s.take("work/coming.txt", knownOf(fakeSpace, h.items["work/coming.txt"].entry(), *h.items["work/coming.txt"].Signed)); err != nil {
		t.Fatal(err)
	}
	h.disk["work/review.txt"] = "starts programs"                                                            // the yes
	for _, p := range []string{"work/a.txt", "work/older.txt", "work/same.txt", "work/not of the box.txt"} { // the hub has them; late.txt did not get there
		h.items[p] = signedBy(t, macID, mac.list, hubFile(p, h.disk[p], 8), 4500, 6000)
	}
	if err := s.signAgain(t.Context(), h, mac.rules(), due); err != nil {
		t.Fatal(err)
	}
	if h.kept["work/room.txt"] != "no room for it" || fmt.Sprint(h.sent) != "[work/late.txt work/review.txt work/room.txt]" {
		t.Error(h.kept, h.sent)
	}
	if lines, err := s.nobodyTook(due, keptPlace); err != nil || len(lines) != 1 || lines[0].Count != 3 {
		t.Error(lines, err)
	}
	if by := h.items["work/coming.txt"].Signed.By; by != macID {
		t.Error("what landed was not signed again", by)
	}
	if left, err := s.leftBy(shownBy(boxID, "work/room.txt", false)); err != nil || left {
		t.Error("over for ever", left, err)
	}
	// Shut before the own file went up: what the walk kept is free all the same, and nothing else.
	if err := h.save(); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	if left, err := s.leftBy(shownBy(boxID, "work/room.txt", false)); err != nil || left {
		t.Error("after a restart its own file waits for a walk that is over", left, err)
	}
	if due, err := s.againDue(due); err != nil || due != 0 {
		t.Error("and the walk begins once more", due, err)
	}
	another := shownBy(boxID, "work/room.txt", false)
	another.Signed.Stamp++
	s = reopen(t, s)
	if left, err := s.leftBy(another); err != nil || !left {
		t.Error("a text that nobody kept is gone over", left, err)
	}
}

// shownBy is what the hub shows at p: a text of id, or its delete.
func shownBy(id, p string, gone bool) incoming {
	it := incoming{Path: p, Signed: &contract.ChangeSigned{By: id, Stamp: 4000}}
	if !gone {
		it.Entry = &contract.Entry{Path: p, Kind: contract.EntryFile}
	}
	return it
}

func TestWhoLeft(t *testing.T) {
	list := fakeListOfThree
	without := contract.MachineList{N: 2, Machines: list.Machines[:2]}
	newKey := contract.MachineList{N: 3, Machines: slices.Clone(list.Machines[:2])}
	newKey.Machines[0].Day = "mac-2"
	names := func(s *stampBook) string {
		var w againWork
		if _, err := s.getWork(keyAgain, &w); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range w.Left {
			out = append(out, fmt.Sprint(l.Name, " ", l.Mine))
		}
		return strings.Join(out, ", ") + fmt.Sprint(" from ", w.From)
	}
	s := fakeStamps(t, t.TempDir())
	left := func(before, after contract.MachineList, mine bool, now int64, want string) {
		t.Helper()
		if err := s.machinesLeft(before, after, macID, mine, now); err != nil || names(s) != want {
			t.Fatalf("%s, want %s (%v)", names(s), want, err)
		}
	}
	left(list, list, true, 1, " from 0")
	left(without, list, true, 1, " from 0") // one came in
	left(list, without, false, 100, fmt.Sprint("gpu-box false from ", 100+contract.SignAgainWaitMs))
	// this computer has new keys: its own entries at once, and the others with them
	left(without, newKey, false, 200, "gpu-box false, MacBook Air false from 200")
}

// A file of before that came by another computer's new signature is not named any more.
func TestNobodyTookForgetsWhatCame(t *testing.T) {
	s, h, mac := afterRemoval(t, true)
	if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
		t.Fatal(err)
	}
	if _, err := s.take("work/late.txt", known{Stamp: 9000, By: pcID}); err != nil {
		t.Fatal(err)
	}
	if lines, err := s.nobodyTook(5000, keptPlace); err != nil || len(lines) != 0 {
		t.Fatal(lines, err)
	}
}

func TestTakeOverAfterRecover(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	h := newFakeHub(t, s)
	mac := &fakeBook{me: macID, list: contract.MachineList{N: 1, Machines: fakeListOfThree.Machines[:1]}}
	before := contract.MachineList{N: 7, Machines: fakeListOfThree.Machines} // of the chain that is over
	add := func(e contract.Entry) { h.items[e.Path] = signedBy(t, boxID, before, e, 0, 1000) }
	add(hubFile("same.txt", "the same", 1))
	add(hubFile("missing.txt", "not here", 2))
	add(hubFile("other.txt", "of the hub", 3))
	add(hubFile(".mcp.json", "starts programs", 4))
	add(hubFile("never.txt", "never syncs", 5))
	add(goneEntry("deleted.txt"))
	add(contract.Entry{Path: "folder", Kind: contract.EntryDir, Version: 6})
	bad := hubFile("bad.txt", "one text", 7)
	bad.ContentID = hubFile("bad.txt", "another one", 7).ContentID
	add(bad)
	unsigned := hubFile("unsigned.txt", "from before signatures", 8)
	h.items["unsigned.txt"] = incoming{Path: "unsigned.txt", Entry: &unsigned}
	h.disk = map[string]string{"same.txt": "the same", "other.txt": "mine", "deleted.txt": "still here", "folder": "/"}
	h.secret[".mcp.json"], h.never["never.txt"] = true, true

	if due, err := s.recoverDue(); err != nil || due {
		t.Fatal("without --recover", due, err)
	}
	if err := s.takeOver(t.Context(), h, mac.rules()); err != nil || len(h.commits) != 0 {
		t.Fatal("without --recover nothing is taken over", h.commits, err)
	}
	if begun, err := s.beginRecover(5000, "chain"); err != nil || !begun {
		t.Fatal(begun, err)
	}
	if left, err := s.leftBy(shownBy(boxID, "work/room.txt", false)); err != nil || !left {
		t.Fatal("this computer's own files would go over what nobody looked at", left, err)
	}
	h.landFail = errors.New("the connection broke")
	if err := s.takeOver(t.Context(), h, mac.rules()); err == nil {
		t.Fatal("a file that did not come is signed")
	}
	h.landFail = nil
	if err := h.save(); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	h.s = s
	if err := s.takeOver(t.Context(), h, mac.rules()); err != nil {
		t.Fatal(err)
	}
	signedNow := func() string {
		var out []string
		for p, it := range h.items {
			if mac.rules().check(it).Why == "" {
				if it.Signed.Before != 0 {
					t.Errorf("%s: before is %d", p, it.Signed.Before)
				}
				out = append(out, p)
			}
		}
		slices.Sort(out)
		return fmt.Sprint(out)
	}
	if got := signedNow(); got != "[folder missing.txt same.txt unsigned.txt]" {
		t.Error("signed:", got)
	}
	if h.disk["other.txt"] != "mine" || h.copies["other.txt"] != "of the hub" || h.disk["missing.txt"] != "not here" || h.disk["deleted.txt"] != "still here" {
		t.Error(h.disk, h.copies)
	}
	if review, err := s.toReview(); err != nil || fmt.Sprint(review) != "[.mcp.json]" || h.here(".mcp.json") {
		t.Fatal(review, err)
	}
	if due, err := s.recoverDue(); err != nil || due {
		t.Fatal("it waits for the person", due, err)
	}
	if err := cmp.Or(s.reviewed(true, ".mcp.json"), h.save()); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	h.s = s
	if err := s.takeOver(t.Context(), h, mac.rules()); err != nil || h.disk[".mcp.json"] != "starts programs" {
		t.Fatal(h.disk, err)
	}
	if due, err := s.recoverDue(); err != nil || due {
		t.Fatal(due, err)
	}
	// only this once: what turns up later in the name of an old machine is not taken over
	if begun, err := s.beginRecover(6000, "chain"); err != nil || begun {
		t.Fatal("the same yes counts twice", err)
	}
	if left, err := s.leftBy(shownBy(boxID, "work/room.txt", false)); err != nil || left {
		t.Fatal("it holds the files up for ever", left, err)
	}
	add(hubFile("later.txt", "of the hub", 9))
	if err := s.takeOver(t.Context(), h, mac.rules()); err != nil || h.here("later.txt") {
		t.Fatal("the door stays open", err)
	}
}

// After --recover a database is taken over with its -wal, or it lies beside the one here with it.
func TestTakeOverTakesBothHalves(t *testing.T) {
	const db, wal = "work/x.db", "work/x.db-wal"
	before := contract.MachineList{N: 7, Machines: fakeListOfThree.Machines}
	mac := &fakeBook{me: macID, list: contract.MachineList{N: 1, Machines: fakeListOfThree.Machines[:1]}}
	for _, c := range []struct {
		name       string
		disk       map[string]string
		walVersion int64
		signed     string
		copies     map[string]string
		kept       string
		sent       string
	}{
		{name: "nothing is here", walVersion: 3, signed: "[work/x.db work/x.db-wal]"},
		{name: "both are here", disk: map[string]string{db: dbText("rows"), wal: "more"}, walVersion: 3, signed: "[work/x.db work/x.db-wal]"},
		{name: "the database alone is here", disk: map[string]string{db: dbText("rows")}, walVersion: 3, signed: "[work/x.db work/x.db-wal]"},
		{name: "another -wal is here", disk: map[string]string{db: dbText("rows"), wal: "own"}, walVersion: 3, signed: "[]",
			copies: map[string]string{db: dbText("rows"), wal: "more"}},
		{name: "another database is here", disk: map[string]string{db: dbText("own")}, walVersion: 3, signed: "[]",
			copies: map[string]string{db: dbText("rows"), wal: "more"}},
		{name: "the -wal is an old one", walVersion: 2, signed: "[work/x.db]", kept: "more", sent: "[work/x.db]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := fakeStamps(t, t.TempDir())
			h := newFakeHub(t, s)
			h.perPage, h.kept = 1, map[string]string{}
			h.items[db] = signedBy(t, boxID, before, hubFile(db, dbText("rows"), 3), 0, 1000)
			h.items[wal] = signedBy(t, boxID, before, hubFile(wal, "more", c.walVersion), 0, 1000)
			maps.Copy(h.disk, c.disk)
			if _, err := s.beginRecover(5000, "chain"); err != nil {
				t.Fatal(err)
			}
			if err := s.takeOver(t.Context(), h, mac.rules()); err != nil {
				t.Fatal(err)
			}
			if err := h.save(); err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(slices.Concat(h.commits...)); got != c.signed || c.signed == "[work/x.db work/x.db-wal]" && len(h.commits) != 1 {
				t.Errorf("signed in %d commits: %s", len(h.commits), got)
			}
			if !maps.Equal(h.copies, c.copies) || h.kept[wal] != c.kept || c.sent != "" && fmt.Sprint(h.sent) != c.sent {
				t.Errorf("copies %q, kept %q, sent %q", h.copies, h.kept, h.sent)
			}
			if c.signed == "[work/x.db work/x.db-wal]" && (h.disk[db] != dbText("rows") || h.disk[wal] != "more") {
				t.Errorf("it signs what is not here: %q", h.disk)
			}
			if due, err := s.recoverDue(); err != nil || due {
				t.Fatal("it is not over", due, err)
			}
		})
	}
}

func TestANoToTheProtectedFilesAfterRecover(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	h := newFakeHub(t, s)
	mac := &fakeBook{me: macID, list: contract.MachineList{N: 1, Machines: fakeListOfThree.Machines[:1]}}
	h.items[".mcp.json"] = signedBy(t, boxID, fakeListOfThree, hubFile(".mcp.json", "starts programs", 4), 0, 1000)
	h.secret[".mcp.json"] = true
	if _, err := s.beginRecover(5000, "chain"); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.takeOver(t.Context(), h, mac.rules()), s.reviewed(false, ".mcp.json"), s.takeOver(t.Context(), h, mac.rules())); err != nil {
		t.Fatal(err)
	}
	if due, err := s.recoverDue(); err != nil || due || h.here(".mcp.json") || len(h.commits) != 0 {
		t.Fatal(due, err, h.disk, h.commits)
	}
}
