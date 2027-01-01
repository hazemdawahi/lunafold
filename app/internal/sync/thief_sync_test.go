package sync

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// thief has the lost laptop: its folder was copied before the list without it came. The hub takes all that he sends.
type thief struct {
	c  *cluster
	id string
	d  *signing.Disk
}

func (c *cluster) stolen(d *device) thief {
	c.t.Helper()
	d.stop()
	dir := c.t.TempDir()
	signtest.CopyDir(c.t, dir, c.signs.seatOf(d.id).m.Dir)
	return thief{c, d.id, signing.Open(dir)}
}

// sends signs ch over what the hub has now, and gives it to the hub.
func (th thief) sends(ch contract.Change) {
	c := th.c
	c.t.Helper()
	before := c.stampAt(ch.Path)
	s, err := th.d.SignChangeAt(testNS, sentEntry(ch), before, max(time.Now().UnixMilli(), before)+1000)
	if err != nil {
		c.t.Fatal(err)
	}
	s.By = th.id
	ch.Signed = &s
	c.base.SetUnchecked(true)
	defer c.base.SetUnchecked(false)
	if _, err := c.base.As(th.id, "Old").Commit(testCtx(c.t), testNS, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()), Changes: []contract.Change{ch}}); err != nil {
		c.t.Fatalf("the hacked hub did not take %s: %v", ch.Path, err)
	}
}

func (d *device) tellsAll(when string, paths ...string) {
	d.t.Helper()
	for _, p := range paths {
		text, there := d.read(p)
		who := "nobody"
		if now := d.c.nowAt(p); now.entry != nil && now.entry.Signed != nil {
			who = now.entry.Signed.By
		} else if now.gone != nil {
			who = now.gone.Signed.By + " (gone)"
		}
		d.t.Logf("%s, %s: %s = %q (there %v); at the hub by %s", when, d.name, p, text, there, who)
	}
	d.t.Logf("%s, %s: folder %q, kept %v, says %q", when, d.name, d.names(""), d.keptTexts(), d.signedLine(reasonUnknownWriter))
}

// The person wrote on the new computer after the loss, and that one has looked at everything. Another computer was off. The thief and his hub
// write over the new texts, with a change that says it saw them.
func TestThiefAfterTheLossThroughAComputerThatWasOff(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	clk := fakes.NewClock(time.Now())
	old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop, withClock(clk))
	old.puts("notes.txt", "one")
	b.apply()
	b.mustRead("notes.txt", "one")
	b.stop()
	th := c.stolen(old)
	n := c.newer(old.id)
	n.mustRead("notes.txt", "one")
	c.allBy(n.id, "notes.txt")
	n.puts("notes.txt", "written after the loss")
	n.puts("thesis.txt", "new after the loss")
	n.restart()
	n.apply()
	n.stop()

	th.sends(c.fileChange("notes.txt", "of the thief", contract.BaseVersion(c.mustEntry("notes.txt").Version)))
	th.sends(contract.Delete("thesis.txt", contract.BaseVersion(c.mustEntry("thesis.txt").Version), false))
	th.sends(c.fileChange("run.sh", "of the thief", contract.BaseAbsent()))

	clk.Advance(time.Minute)
	b.start()
	b.apply()
	b.tellsAll("in its first look", "notes.txt", "thesis.txt", "run.sh")
	if text, _ := b.read("notes.txt"); text == "of the thief" {
		t.Log("KNOWN A1: a text that the thief signed after the loss landed on the computer that was off")
	}
	for range 4 {
		clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
		b.flush()
		b.apply()
	}
	b.tellsAll("ten minutes later", "notes.txt", "thesis.txt", "run.sh")
	n.start()
	n.apply()
	n.flush()
	n.tellsAll("back on", "notes.txt", "thesis.txt", "run.sh")
	if text, _ := n.read("notes.txt"); text != "written after the loss" && !slices.ContainsFunc(n.conflictCopies("", "notes.txt"), func(p string) bool { text, _ := n.read(p); return text == "written after the loss" }) {
		t.Errorf("HOLE A2: what the person wrote after the loss is neither at its place nor beside it on the computer that wrote it, but %q", text)
	}
	if !n.exists("thesis.txt") {
		t.Error("HOLE A3: a file that was made after the loss is gone on the computer that made it")
	}
	if n.exists("run.sh") {
		t.Log("KNOWN A4: a file of the thief is on a computer that had looked at everything")
	}
}

// The same for a server that was off.
func TestThiefAfterTheLossOnAServerThatWasOff(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old, box := c.device("Old", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
	old.puts("run.sh", "one")
	box.apply()
	box.stop()
	th := c.stolen(old)
	n := c.newer(old.id)
	c.allBy(n.id, "run.sh")
	n.puts("run.sh", "written after the loss")
	n.stop()
	th.sends(c.fileChange("run.sh", "of the thief", contract.BaseVersion(c.mustEntry("run.sh").Version)))
	box.start()
	box.apply()
	box.tellsAll("in its first look", "run.sh")
	if text, _ := box.read("run.sh"); text == "of the thief" {
		t.Log("KNOWN A6: a command on this server would run a text that the thief signed after the loss")
	}
}

// Two years later the sync database of the new computer is lost, and it begins anew.
func TestThiefYearsLaterWithAnEmptyDatabase(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	clk := fakes.NewClock(time.Now())
	old := c.device("Old", contract.DeviceLaptop)
	old.puts("notes.txt", "one")
	th := c.stolen(old)
	c.signs.byCode("Newer", []string{old.id}, nil)
	n := c.device("Newer", contract.DeviceLaptop, withClock(clk))
	n.mustRead("notes.txt", "one")
	c.allBy(n.id, "notes.txt")
	n.flush()
	n.stop()
	clk.Advance(2 * 365 * 24 * time.Hour)
	if err := os.Remove(filepath.Join(n.stateDir, "sync.db")); err != nil {
		t.Fatal(err)
	}
	th.sends(c.fileChange("run.sh", "of the thief", contract.BaseAbsent()))
	n.start()
	n.apply()
	n.tellsAll("two years later", "notes.txt", "run.sh")
	if n.exists("run.sh") {
		t.Log("KNOWN B1: the lost laptop counts again two years later")
	}
}

// The new computer made a list of its own while it looked at everything, and the hub took another computer's list in its place.
func TestThiefWhenAListIsThrownAway(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	old.puts("notes.txt", "one")
	b.apply()
	b.stop()
	th := c.stolen(old)
	id := c.signs.byCode("Newer", []string{old.id}, nil)
	seat := c.signs.seatOf(id)
	name := func(to string) func(l *contract.MachineList) {
		return func(l *contract.MachineList) { l.Machines[0].Name = to }
	}
	own := c.signs.w.Next(slices.Index(c.signs.w.M, seat.m), name("Mine"))
	if err := seat.m.Add(own); err != nil {
		t.Fatal(err)
	}
	n := c.device("Newer", contract.DeviceLaptop)
	n.mustRead("notes.txt", "one")
	c.allBy(n.id, "notes.txt")
	n.inEngine(func(e *engine) {
		t.Logf("looked at everything with list %+v, lost now %d", e.meta.LostRead, len(e.lost))
	})
	th.sends(c.fileChange("early.sh", "of the thief", contract.BaseAbsent()))
	n.apply()
	if n.exists("early.sh") {
		t.Fatal("the window was open still")
	}
	c.signs.change(b.id, name("Theirs"))
	n.s.ListsChanged()
	n.apply()
	n.apply()
	n.inEngine(func(e *engine) { t.Logf("list %d, read %+v, lost now %d", e.listN, e.meta.LostRead, len(e.lost)) })
	n.tellsAll("after the other list", "early.sh")
	if n.exists("early.sh") {
		t.Error("HOLE B2: the lost laptop counts again after a list was thrown away")
	}
}

// With an honest hub: whoever has the laptop empties its folder before the person says that it is lost. Another computer was off and has all.
func TestThiefEmptiesTheFolderBeforeTheList(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	names := bulk(old, "work", 60)
	old.flush()
	b.apply()
	b.allThere(names, true)
	b.stop()
	th := c.stolen(old)
	for _, p := range names {
		th.sends(contract.Delete(p, contract.BaseVersion(c.mustEntry(p).Version), false))
	}
	c.signs.byCode("Newer", []string{old.id}, nil)
	b.start()
	b.apply()
	b.flush()
	here := 0
	for _, p := range names {
		if b.exists(p) {
			here++
		}
	}
	t.Logf("%d of %d are there, %d in kept/files, held %d", here, len(names), len(b.keptTexts()), len(b.heldDeletes()))
	if here+len(b.keptTexts()) < len(names) {
		t.Errorf("HOLE C1: %d files that a computer still had went when it heard that the laptop is lost; kept/files has %d", len(names)-here, len(b.keptTexts()))
	}
}

// As TestThiefWhenAListIsThrownAway, and the program starts again later.
func TestThiefWhenAListIsThrownAwayAndARestart(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	old.puts("notes.txt", "one")
	b.apply()
	b.stop()
	th := c.stolen(old)
	id := c.signs.byCode("Newer", []string{old.id}, nil)
	seat := c.signs.seatOf(id)
	name := func(to string) func(l *contract.MachineList) {
		return func(l *contract.MachineList) { l.Machines[0].Name = to }
	}
	if err := seat.m.Add(c.signs.w.Next(slices.Index(c.signs.w.M, seat.m), name("Mine"))); err != nil {
		t.Fatal(err)
	}
	n := c.device("Newer", contract.DeviceLaptop)
	n.mustRead("notes.txt", "one")
	c.allBy(n.id, "notes.txt")
	n.stop()
	c.signs.change(b.id, name("Theirs"))
	th.sends(c.fileChange("early.sh", "of the thief", contract.BaseAbsent()))
	n.start()
	n.apply()
	n.inEngine(func(e *engine) { t.Logf("list %d, read %+v, lost now %d", e.listN, e.meta.LostRead, len(e.lost)) })
	n.tellsAll("after the other list", "early.sh")
	if n.exists("early.sh") {
		t.Error("HOLE B2: the lost laptop counts again after a list was thrown away")
	}
}

// Honest hub: a computer without a line has a list of its own that nobody has yet. Meanwhile the code makes the list with the same number.
func TestThiefHonestTheCodesListInThePlaceOfAnUnsentOne(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	old.puts("a.txt", "one")
	b.apply()
	b.mustRead("a.txt", "one")
	line := func(down bool) {
		b.st.mu.Lock()
		defer b.st.mu.Unlock()
		b.st.onAsk = nil
		if down {
			b.st.onAsk = func() error { return contract.NewError(contract.CodeUnavailable, "no line") }
		}
	}
	line(true)
	old.puts("a.txt", "two")
	old.puts("new.txt", "new")
	old.stop()
	seat := c.signs.seatOf(b.id)
	if err := seat.m.Add(c.signs.w.Next(slices.Index(c.signs.w.M, seat.m), func(l *contract.MachineList) { l.Machines[1].Name = "Mine" })); err != nil {
		t.Fatal(err)
	}
	b.s.ListsChanged()
	_, _ = b.s.Apply(testCtx(t), testNS)
	b.inEngine(func(e *engine) { t.Logf("without a line it follows list %d, %+v", e.listN, e.keeps.tip) })
	c.signs.byCode("Newer", []string{old.id}, nil)
	line(false)
	b.s.ListsChanged()
	for range 3 {
		b.apply()
		b.flush()
	}
	b.inEngine(func(e *engine) {
		t.Logf("then list %d, %+v, book %d, lost %d", e.listN, e.keeps.tip, e.book.List().N, len(e.lost))
	})
	b.tellsAll("with the line", "a.txt", "new.txt")
	if text, _ := b.read("a.txt"); text != "two" || !b.exists("new.txt") {
		t.Errorf("HOLE E1: what the lost computer wrote does not come, a.txt = %q", text)
	}
	if now := c.remoteContent("a.txt"); now != "two" {
		t.Errorf("HOLE E2: an older text went over the newest one at the hub: %q", now)
	}
	n := c.device("Newer", contract.DeviceLaptop)
	n.apply()
	n.tellsAll("the new computer", "a.txt", "new.txt")
	if text, _ := n.read("a.txt"); text != "two" {
		t.Errorf("HOLE E3: the new computer has %q, conflict copies %q", text, n.conflictCopies("", "a.txt"))
	}
}

// A change that he signed for the year after next, whose pieces the hub holds back until long after the look.
func TestThiefHoldsAPieceBack(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old := c.device("Old", contract.DeviceLaptop)
	old.puts("notes.txt", "one")
	th := c.stolen(old)
	later := time.Now().Add(2 * 365 * 24 * time.Hour).UnixMilli()
	ch := c.fileChange("notes.txt", "of the thief", contract.BaseVersion(c.mustEntry("notes.txt").Version))
	s, err := th.d.SignChangeAt(testNS, sentEntry(ch), later-1, later)
	if err != nil {
		t.Fatal(err)
	}
	s.By = th.id
	ch.Signed = &s
	if _, err := c.base.As(th.id, "Old").Commit(testCtx(t), testNS, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()), Changes: []contract.Change{ch}}); err != nil {
		t.Fatal(err)
	}
	c.signs.byCode("Newer", []string{old.id}, nil)
	hold := func(sha string) error {
		if sha == ch.Chunks[0].SHA256 {
			return contract.NewError(contract.CodeUnavailable, "not now")
		}
		return nil
	}
	n := c.device("Newer", contract.DeviceLaptop, func(cfg *deviceConfig) {
		cfg.storage = func(d *device, s contract.Storage) contract.Storage {
			d.st.mu.Lock()
			defer d.st.mu.Unlock()
			d.st.onGetBlob = hold
			return s
		}
	})
	_, _ = n.s.Apply(testCtx(t), testNS)
	n.inEngine(func(e *engine) {
		t.Logf("lost %d, waits %d, ahead %d", len(e.lost), len(e.deferred), len(e.loadAhead()))
	})
	n.write("notes.txt", "written after the loss")
	_, _ = n.s.Flush(testCtx(t), testNS)
	n.tellsAll("held back", "notes.txt")
	n.st.mu.Lock()
	n.st.onGetBlob = nil
	n.st.mu.Unlock()
	n.cfg.storage = nil
	n.restart()
	_, _ = n.s.Apply(testCtx(t), testNS)
	_, _ = n.s.Flush(testCtx(t), testNS)
	n.tellsAll("given at last", "notes.txt")
	if text, _ := n.read("notes.txt"); text != "written after the loss" && len(n.conflictCopies("", "notes.txt")) != 1 {
		t.Errorf("HOLE F1: %q is in the place of what the person wrote after the loss; copies %q", text, n.conflictCopies("", "notes.txt"))
	}
}
