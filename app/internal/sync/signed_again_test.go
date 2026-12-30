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

func (h *fakeHub) land(_ context.Context, e contract.Entry) error {
	if h.landFail != nil {
		return h.landFail
	}
	if h.here(e.Path) {
		h.t.Errorf("%s is written over", e.Path)
	}
	h.disk[e.Path] = textOf[e.ContentID]
	h.landed = append(h.landed, e.Path)
	return nil
}

func (h *fakeHub) beside(_ context.Context, e contract.Entry) error {
	h.copies[e.Path] = textOf[e.ContentID]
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
// and that knows by now that gpu-box is not on the list any more.
func afterRemoval(t *testing.T, mine bool) (*stampBook, *fakeHub, *fakeBook) {
	t.Helper()
	s := fakeStamps(t, t.TempDir())
	h := newFakeHub(t, s)
	list := fakeListOfThree
	for i, e := range []contract.Entry{hubFile("work/a.txt", "from the server", 1), goneEntry("work/old.txt"), hubFile("work/x.db", "rows", 3), hubFile("work/x.db-wal", "more", 3)} {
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
	if due, err := s.againDue(); err != nil || due != 5000 {
		t.Fatal(due, err)
	}
	if err := s.signAgain(t.Context(), h, mac.rules(), 5000); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]reason{"work/a.txt": "", "work/old.txt": "", "work/x.db": "", "work/x.db-wal": "", "work/b.txt": "", "work/late.txt": reasonUnknownWriter} {
		if c := pc.check(h.items[p]); c.Why != want {
			t.Errorf("%s is %q for the others, want %q", p, c.Why, want)
		}
	}
	a, db, wal := h.items["work/a.txt"].Signed, h.items["work/x.db"].Signed, h.items["work/x.db-wal"].Signed
	if a.Before != 1000 || a.Stamp != 5000 || a.By != macID {
		t.Error("before is the stamp of the entry", a)
	}
	if db.Stamp != wal.Stamp || db.By != wal.By {
		t.Error("a database and its -wal do not belong together any more", db, wal)
	}
	wantK(t, s, "work/a.txt", knownOf(fakeSpace, h.items["work/a.txt"].entry(), *a))
	if k, _ := s.at("work/old.txt"); !k.Gone || k.By != macID {
		t.Error("the delete", k)
	}
	lines, err := s.nobodyTook(5000, keptPlace)
	if err != nil || len(lines) != 1 || lines[0].line() != "gpu-box wrote 1 file before it was removed, and no machine took it. To see one: lunafold restore <path> (work/late.txt)" {
		t.Fatal(lines, err)
	}
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	if due, err := s.againDue(); err != nil || due != 0 {
		t.Fatal("it begins again", due, err)
	}
	if lines, err := s.nobodyTook(5000+contract.HistoryRetentionDays*day-1, keptPlace); err != nil || len(lines) != 1 {
		t.Fatal(lines, err)
	}
	if lines, err := s.nobodyTook(5000+contract.HistoryRetentionDays*day, keptPlace); err != nil || len(lines) != 0 {
		t.Fatal("named for ever", lines, err)
	}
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
	if got := fmt.Sprint(slices.Concat(h.commits...)); got != "[work/old.txt work/x.db work/x.db-wal]" {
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
	if slices.Sort(all); fmt.Sprint(all) != "[work/a.txt work/old.txt work/x.db work/x.db-wal]" {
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
	h.keepFail["work/room.txt"] = errors.New("no space left on device")
	if _, err := s.take("work/older.txt", known{Stamp: 4500, By: macID}); err != nil {
		t.Fatal(err)
	}
	now := int64(5000 + contract.SignAgainWaitMs)
	if left, err := s.leftBy(boxID); err != nil || !left {
		t.Fatal("the engine may send over it at once", err)
	}
	if left, err := s.leftBy(pcID); err != nil || left {
		t.Fatal("over one of a machine of the list it may", err)
	}
	if err := s.signAgain(t.Context(), h, mac.rules(), now); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"work/late.txt": "nobody saw it", "work/a.txt": "a second one"}; !maps.Equal(h.kept, want) {
		t.Error("kept", h.kept)
	}
	if slices.Sort(h.sent); fmt.Sprint(h.sent) != "[work/a.txt work/late.txt work/older.txt work/same.txt]" {
		t.Error("sent", h.sent)
	}
	const line = "gpu-box wrote 2 files before it was removed, and no machine took them. They are in ~/.lunafold/kept/files/. (work/a.txt, work/late.txt)"
	if lines, err := s.nobodyTook(now, keptPlace); err != nil || len(lines) != 1 || lines[0].line() != line {
		t.Error(lines, err)
	}
	// The one without room waits, over a restart, and the engine still sends nothing over it.
	due, err := s.againDue()
	if left, err2 := s.leftBy(boxID); err != nil || err2 != nil || !left || due != now+contract.FullRescanIntervalS*1000 {
		t.Fatal(due, left, err, err2)
	}
	if err := h.save(); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	h.s, h.sent = s, nil
	delete(h.keepFail, "work/room.txt")
	h.review["work/review.txt"] = false
	h.disk["work/review.txt"] = "starts programs"                                 // the yes
	for _, p := range []string{"work/a.txt", "work/older.txt", "work/same.txt"} { // the hub has them; late.txt did not get there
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
	if left, err := s.leftBy(boxID); err != nil || left {
		t.Error("over for ever", left, err)
	}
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
	if err := s.beginRecover(5000); err != nil {
		t.Fatal(err)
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
	if err := cmp.Or(s.reviewed(true), h.save()); err != nil {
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
	add(hubFile("later.txt", "of the hub", 9))
	if err := s.takeOver(t.Context(), h, mac.rules()); err != nil || h.here("later.txt") {
		t.Fatal("the door stays open", err)
	}
}

func TestANoToTheProtectedFilesAfterRecover(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	h := newFakeHub(t, s)
	mac := &fakeBook{me: macID, list: contract.MachineList{N: 1, Machines: fakeListOfThree.Machines[:1]}}
	h.items[".mcp.json"] = signedBy(t, boxID, fakeListOfThree, hubFile(".mcp.json", "starts programs", 4), 0, 1000)
	h.secret[".mcp.json"] = true
	if err := errors.Join(s.beginRecover(5000), s.takeOver(t.Context(), h, mac.rules()), s.reviewed(false), s.takeOver(t.Context(), h, mac.rules())); err != nil {
		t.Fatal(err)
	}
	if due, err := s.recoverDue(); err != nil || due || h.here(".mcp.json") || len(h.commits) != 0 {
		t.Fatal(due, err, h.disk, h.commits)
	}
}
