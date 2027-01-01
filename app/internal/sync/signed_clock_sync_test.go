package sync

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

const aYear = 365 * 24 * time.Hour

// looksAtKept has d look at kept/files n times, an hour after each other by its clock.
func (d *device) looksAtKept(clk *fakes.Clock, n int) {
	d.t.Helper()
	d.inEngine(func(e *engine) {
		for range n {
			clk.Advance(time.Hour)
			if err := e.sweepKept(clk.Now()); err != nil {
				d.t.Fatal(err)
			}
		}
	})
}

// seesTheLines is Seen, and waits until it is noted.
func (d *device) seesTheLines() {
	d.t.Helper()
	d.s.Seen()
	d.inEngine(func(*engine) {})
}

// The clock of a machine is wrong, for an hour or for good, by a year or by twenty, ahead or behind, with a restart in between or without.
// What it keeps for 30 days is there as long as it did not run for 30 days, and then it goes.
func TestAWrongClockEmptiesNothing(t *testing.T) {
	const hours = contract.SetupKeptDays * 24
	for name, kind := range map[string]contract.DeviceKind{"a server": contract.DeviceMachine, "a computer": contract.DeviceLaptop} {
		for what, wrong := range map[string]time.Duration{"a year ahead": aYear, "twenty years ahead": 20 * aYear, "a day ahead": 24 * time.Hour, "a year behind": -aYear} {
			for _, restarts := range []bool{false, true} {
				t.Run(name+", "+what+map[bool]string{true: ", with restarts"}[restarts], func(t *testing.T) {
					c := newCluster(t)
					clk := fakes.NewClock(time.Now())
					d := c.device("Alpha", kind, withClock(clk))
					d.puts("work/a.txt", "the only copy")
					d.inEngine(func(e *engine) {
						if err := e.keepFirst("work/a.txt"); err != nil {
							t.Error(err)
						}
					})
					clk.Advance(time.Second)
					d.seesTheLines()
					d.looksAtKept(clk, 1)
					for range 5 {
						clk.Advance(wrong)
						if restarts {
							d.restart()
						}
						d.looksAtKept(clk, 20)
						clk.Advance(-wrong)
						if restarts {
							d.restart()
						}
						d.looksAtKept(clk, 20)
					}
					d.wantKept("the only copy")
					clk.Advance(wrong) // and now it stays wrong
					d.looksAtKept(clk, hours-250)
					d.wantKept("the only copy")
					clk.Advance(-wrong)
					d.looksAtKept(clk, 300)
					d.wantKept()
				})
			}
		}
	}
}

// The person saw the lines while the clock was a year ahead. What is kept afterwards he has not seen: its days do not begin, and its line is
// said.
func TestWhatWasSeenWithTheClockAhead(t *testing.T) {
	c := newCluster(t)
	clk := fakes.NewClock(time.Now().Add(aYear))
	d := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
	d.puts("work/a.txt", "the only copy")
	d.seesTheLines()
	clk.Advance(-aYear)
	d.inEngine(func(e *engine) {
		if err := e.keepFirst("work/a.txt"); err != nil {
			t.Error(err)
		}
		lines, _, err := e.signedLines()
		if err != nil || !slices.ContainsFunc(lines, func(c signedCount) bool { return c.Reason == reasonReplaced }) {
			t.Error("the line of what was kept is not said", lines, err)
		}
	})
	clk.Advance(aYear + 40*24*time.Hour)
	d.looksAtKept(clk, 40*24)
	d.wantKept("the only copy")
	d.seesTheLines()
	d.looksAtKept(clk, 31*24)
	d.wantKept()
}

// The clock was an hour ahead at a look and is right again, and then a file is kept. Its line waits for the next look, also when nobody looks
// until the clock is where it was.
func TestTheLineAfterALookWithTheClockAhead(t *testing.T) {
	c := newCluster(t)
	clk := fakes.NewClock(time.Now().Add(time.Hour))
	d := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
	d.puts("work/a.txt", "one")
	d.seesTheLines()
	clk.Advance(-time.Hour)
	said := func(when string, want bool) {
		t.Helper()
		d.inEngine(func(e *engine) {
			lines, _, err := e.signedLines()
			if err != nil || slices.ContainsFunc(lines, func(c signedCount) bool { return c.Reason == reasonReplaced }) != want {
				t.Errorf("%s: want the line %v: %v %v", when, want, lines, err)
			}
		})
	}
	clk.Advance(5 * time.Minute)
	d.inEngine(func(e *engine) {
		if err := e.keepFirst("work/a.txt"); err != nil {
			t.Error(err)
		}
	})
	said("at once", true)
	clk.Advance(65 * time.Minute)
	said("when the clock is where it was", true)
	d.seesTheLines()
	said("once he saw it", false)
}

// The clock was a year ahead when files were kept. Once the person saw the line, it is over at the next look.
func TestTheLineOfWhatWasKeptWithTheClockAhead(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	now := int64(1000 * day)
	if err := errors.Join(s.replaced(now+aYear.Milliseconds(), 0, "a"), s.see(now, now)); err != nil {
		t.Fatal(err)
	}
	if err := s.see(now+contract.ValuesLookIntervalMs, now+1); err != nil {
		t.Fatal(err)
	}
	seen, _, err := (&engine{stamps: s, s: &Syncer{deps: contract.SyncDeps{Role: contract.DeviceLaptop}}}).linesSeen(time.UnixMilli(now + day))
	if c, ok, err2 := s.replacedLine(seen, ""); errors.Join(err, err2) != nil || ok {
		t.Fatal("said for a year", c, err, err2)
	}
}

// What lies in kept/files cannot be listed for a moment. Nothing of it goes or is forgotten then, and the sync goes on.
func TestKeptFilesThatCannotBeListed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may read everything")
	}
	c := newCluster(t)
	clk := fakes.NewClock(time.Now())
	d := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
	d.puts("work/a.txt", "the only copy")
	d.inEngine(func(e *engine) {
		if err := e.keepFirst("work/a.txt"); err != nil {
			t.Error(err)
		}
	})
	d.seesTheLines()
	clk.Advance(40 * 24 * time.Hour)
	d.inEngine(func(e *engine) {
		if err := setClosed(e.keptFiles.dir, true); err != nil {
			t.Fatal(err)
		}
		if err := e.countKept(clk.Now(), false); err == nil {
			t.Error("it counts what it did not see")
		}
		if err := e.sweepKept(clk.Now()); err != nil {
			t.Error("the sync stops for it:", err)
		}
		if err := setClosed(e.keptFiles.dir, false); err != nil {
			t.Fatal(err)
		}
		var w keptDays
		if _, err := e.stamps.getWork(keyDays, &w); err != nil || len(w.From) != 1 {
			t.Error("its days are forgotten", w, err)
		}
	})
	d.wantKept("the only copy")
}

// Between two looks no more than an hour counts, and nothing that goes back. Days that began are over after a restart too, and the name of
// a folder that is gone is forgotten.
func TestDaysAreCountedNotRead(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	count := func(passed time.Duration, begin bool, names ...string) map[string]bool {
		t.Helper()
		young, err := s.countDays(names, passed, begin)
		if err != nil {
			t.Fatal(err)
		}
		return young
	}
	if !count(0, false, "a")["a"] || !count(aYear, true, "a")["a"] {
		t.Fatal("its days are over before they began")
	}
	for i := range contract.SetupKeptDays * 24 {
		if !count([]time.Duration{aYear, -aYear, 0}[i%3], false, "a", "b")["a"] {
			t.Fatal("over after", i)
		}
	}
	if err := saveStamps(t, s, nil, nil); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	for range contract.SetupKeptDays * 24 {
		count(time.Hour, false, "a", "b")
	}
	if young := count(0, false, "a", "b"); young["a"] || !young["b"] {
		t.Fatal(young)
	}
	count(0, false, "b")
	if !count(0, false, "a", "b")["a"] {
		t.Fatal("a folder that is there anew has the days of the one before")
	}
}

// The clock was wrong in the moment when the list without the server came. Signing again begins ten minutes later at the latest, for until
// then nothing goes over any file that the server wrote.
func TestAListThatCameWithTheClockAhead(t *testing.T) {
	me := contract.Machine{ID: "dev_me", Name: "Me", Kind: contract.KindComputer, Day: "me"}
	box := contract.Machine{ID: "dev_box", Name: "gpu-box", Kind: contract.KindServer, Day: "box"}
	before, after := contract.MachineList{Machines: []contract.Machine{me, box}}, contract.MachineList{Machines: []contract.Machine{me}}
	now := time.Now().UnixMilli()
	for what, wrong := range map[string]time.Duration{"right": 0, "a year ahead": aYear, "half an hour ahead": 30 * time.Minute, "a year behind": -aYear} {
		t.Run(what, func(t *testing.T) {
			s := fakeStamps(t, t.TempDir())
			if err := s.machinesLeft(before, after, me.ID, false, now+wrong.Milliseconds()); err != nil {
				t.Fatal(err)
			}
			if err := saveStamps(t, s, nil, nil); err != nil {
				t.Fatal(err)
			}
			s = reopen(t, s)
			due, err := s.againDue(now)
			if err != nil {
				t.Fatal(err)
			}
			if left, err := s.leftBy(shownBy(box.ID, "a.txt", false)); err != nil || !left {
				t.Fatal("nothing waits for it", err)
			}
			if due == 0 || due > now+contract.SignAgainWaitMs {
				t.Errorf("signing again waits %d minutes, and until then nothing here goes over a file of gpu-box", (due-now)/60000)
			}
		})
	}
}
