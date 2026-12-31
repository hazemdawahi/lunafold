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
		t.Error("HOLE A1: a text that the thief signed after the loss landed on the computer that was off")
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
	if text, _ := n.read("notes.txt"); text != "written after the loss" {
		t.Errorf("HOLE A2: what the person wrote after the loss is not at its place any more on the computer that wrote it, but %q", text)
	}
	if !n.exists("thesis.txt") {
		t.Error("HOLE A3: a file that was made after the loss is gone on the computer that made it")
	}
	if n.exists("run.sh") {
		t.Error("HOLE A4: a file of the thief is on a computer that had looked at everything")
	}
	kept := n.keptTexts()
	for _, text := range []string{"written after the loss", "new after the loss"} {
		if kept[text] == 0 {
			t.Errorf("HOLE A5: %q is not in kept/files either", text)
		}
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
		t.Error("HOLE A6: a command on this server would run a text that the thief signed after the loss")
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
		t.Error("HOLE B1: the lost laptop counts again two years later")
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
	if here < len(names) {
		t.Errorf("HOLE C1: %d files that a computer still had went when it heard that the laptop is lost; kept/files has %d", len(names)-here, len(b.keptTexts()))
	}
}
