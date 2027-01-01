package sync

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// Somebody has the lost laptop with its keys, and the hub takes and shows all that he sends (state.md §18.8).
type finder struct {
	c  *cluster
	id string
	d  *signing.Disk
}

// found stops d and gives its keys to whoever found it. Their folder is a copy: d's own hears of the lists that come.
func (c *cluster) found(d *device) finder {
	c.t.Helper()
	d.stop()
	dir := c.t.TempDir()
	signtest.CopyDir(c.t, dir, c.signs.seatOf(d.id).m.Dir)
	return finder{c, d.id, signing.Open(dir)}
}

// sends signs each change as one that saw what the hub has now.
func (f finder) sends(changes ...contract.Change) {
	c := f.c
	c.t.Helper()
	c.base.SetUnchecked(true)
	defer c.base.SetUnchecked(false)
	for _, ch := range changes {
		before := c.stampAt(ch.Path)
		s, err := f.d.SignChangeAt(testNS, sentEntry(ch), before, max(time.Now().UnixMilli(), before)+1000)
		if err != nil {
			c.t.Fatal(err)
		}
		s.By, ch.Signed = f.id, &s
		if _, err := c.base.As(f.id, "Old").Commit(testCtx(c.t), testNS, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()), Changes: []contract.Change{ch}}); err != nil {
			c.t.Fatalf("the hub did not take %s: %v", ch.Path, err)
		}
	}
}

func (f finder) writes(p, text string, base *contract.Base) { f.sends(f.c.fileChange(p, text, base)) }

func (f finder) deletes(paths ...string) {
	for _, p := range paths {
		f.sends(contract.Delete(p, contract.BaseVersion(f.c.mustEntry(p).Version), false))
	}
}

// What the person wrote after the loss stays on the computer that wrote it, though another one that was off takes for good what the finder wrote
// over it, and signs that again.
func TestAFinderWritesOverWhatCameAfterTheLoss(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	clk := fakes.NewClock(time.Now())
	old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop, withClock(clk))
	old.puts("notes.txt", "one")
	b.apply()
	b.stop()
	f := c.found(old)
	n := c.newer(old.id)
	c.allBy(n.id, "notes.txt")
	n.puts("notes.txt", "written after the loss")
	n.puts("thesis.txt", "new after the loss")
	n.stop()
	f.writes("notes.txt", "of the finder", contract.BaseVersion(c.mustEntry("notes.txt").Version))
	f.deletes("thesis.txt")

	clk.Advance(time.Minute)
	b.start()
	b.apply()
	for range 4 {
		clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
		b.flush()
		b.apply()
	}
	n.start()
	n.apply()
	n.flush()
	texts := slices.Collect(maps.Values(n.texts("")))
	for _, want := range []string{"written after the loss", "new after the loss"} {
		if !slices.Contains(texts, want) {
			t.Errorf("%q is gone on the computer that wrote it: %q", want, texts)
		}
	}
}

// The finder empties the folder, and then the person says that the laptop is lost. A computer that was off has everything still: each file goes
// into kept/files before it goes here, and one line says so. Without room for that copy the file stays.
func TestAFinderEmptiesTheFolder(t *testing.T) {
	for _, how := range []string{"the new one is not on yet", "the new one signed first", "no room for the copy"} {
		t.Run(how, func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			names := bulk(old, "work", 60)
			old.flush()
			b.apply()
			b.allThere(names, true)
			b.stop()
			f := c.found(old)
			f.deletes(names...)
			if how == "the new one signed first" {
				c.newer(old.id).apply()
			} else {
				c.signs.byCode("Newer", []string{old.id}, nil)
			}
			if how == "no room for the copy" {
				if err := os.WriteFile(filepath.Join(filepath.Dir(b.stateDir), "kept"), nil, 0o600); err != nil { // no folder can be made there
					t.Fatal(err)
				}
			}
			b.start()
			b.apply()
			b.flush()
			here := len(b.texts("work"))
			if how == "no room for the copy" {
				if here != len(names) {
					t.Fatalf("%d of %d files are here, and no copy could be made", here, len(names))
				}
				return
			}
			kept := b.keptTexts()
			for _, p := range names {
				if !b.exists(p) && kept["text "+p] != 1 {
					t.Fatalf("%s is neither here nor in kept/files", p)
				}
			}
			if here < len(names) {
				b.onlySays("Old deleted ")
			}
			if line := b.signedLine(reasonReplaced); !strings.Contains(line, "lunafold restore") {
				t.Errorf("%d are here, and it says %q", here, line)
			}
		})
	}
}

// He empties a repository. Each text of it, its commits too, is still on a computer that was off.
func TestAFinderEmptiesARepository(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	old.mkdir("proj")
	old.gitIn("proj", "init", "-q", "-b", "main")
	old.commitIn("proj", "one")
	old.commitIn("proj", "two")
	r := &repo{t: t, c: c, devs: []*device{old, b}}
	r.settle()
	b.stop()
	was := b.texts("proj")
	f := c.found(old)
	paths := c.remotePaths("proj")
	slices.Sort(paths)
	slices.Reverse(paths) // what is in a folder goes before it
	f.deletes(paths...)
	c.signs.byCode("Newer", []string{old.id}, nil)
	b.start()
	b.apply()
	b.flush()
	here, kept := slices.Collect(maps.Values(b.texts("proj"))), b.keptTexts()
	for p, text := range was {
		if !slices.Contains(here, text) && kept[text] == 0 {
			t.Errorf("%s is neither here nor in kept/files", p)
		}
	}
}

// A computer has looked at everything with a list of its own that the hub had not taken, and the hub has another computer's in its place. The lost
// one counts no second time, also after a restart.
func TestAListThatIsThrownAwayBeginsNoSecondLook(t *testing.T) {
	for _, restart := range []bool{false, true} {
		c := newCluster(t)
		c.ownList()
		old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
		old.puts("notes.txt", "one")
		b.apply()
		b.stop()
		f := c.found(old)
		named := func(name string) func(l *contract.MachineList) {
			return func(l *contract.MachineList) { l.Machines[0].Name = name }
		}
		m := c.signs.seatOf(c.signs.byCode("Newer", []string{old.id}, nil)).m
		if err := m.Add(c.signs.w.Next(slices.Index(c.signs.w.M, m), named("Mine"))); err != nil {
			t.Fatal(err)
		}
		n := c.device("Newer", contract.DeviceLaptop)
		c.allBy(n.id, "notes.txt")
		n.apply()
		if restart {
			n.stop()
		}
		c.signs.change(b.id, named("Theirs"))
		f.writes("run.sh", "of the finder", contract.BaseAbsent())
		if restart {
			n.start()
		}
		n.s.ListsChanged()
		n.apply()
		n.apply()
		if n.exists("run.sh") {
			t.Errorf("restart %v: the lost computer counts once more", restart)
		}
	}
}

// A computer without a line has a list of its own, and the code makes another one with the same number. What that one says of the lost computer
// counts here too: its newest texts come, and no older one goes over them.
func TestTheListOfTheCodeTakesThePlaceOfOneThatNobodyHas(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	old, b := c.device("Old", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	old.puts("a.txt", "one")
	b.apply()
	line := func(ask func() error) {
		b.st.mu.Lock()
		defer b.st.mu.Unlock()
		b.st.onAsk = ask
	}
	line(func() error { return errors.New("no line") })
	old.puts("a.txt", "two")
	old.puts("new.txt", "new")
	old.stop()
	m := c.signs.seatOf(b.id).m
	if err := m.Add(c.signs.w.Next(slices.Index(c.signs.w.M, m), func(l *contract.MachineList) { l.Machines[1].Name = "Mine" })); err != nil {
		t.Fatal(err)
	}
	b.s.ListsChanged()
	_, _ = b.s.Apply(testCtx(t), testNS)
	c.signs.byCode("Newer", []string{old.id}, nil)
	line(nil)
	b.s.ListsChanged()
	for range 3 {
		b.apply()
		b.flush()
	}
	b.mustRead("a.txt", "two")
	b.mustRead("new.txt", "new")
	if got := c.remoteContent("a.txt"); got != "two" {
		t.Errorf("an older text went over the newest one at the hub: %q", got)
	}
	n := c.device("Newer", contract.DeviceLaptop)
	n.mustRead("a.txt", "two")
	noConflictCopies(t, c, n)
}
