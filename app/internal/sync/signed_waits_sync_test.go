package sync

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Deletes that wait for a yes and must not, those that must wait and slip out, and what is known of a path from a machine that left
// (state.md §18.3, §18.7).

// A folder of 1,200 files gets another name. The line is cut after the first commit, which has the new names, and before the deletes of
// the old ones. It is a rename all the same, also after a new start.
func TestARenameThatIsCutIsNoDelete(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, again := range []bool{false, true} {
			t.Run(string(kind)+map[bool]string{true: ", and a new start"}[again], func(t *testing.T) {
				c := newCluster(t)
				b, a := c.device("Beta", contract.DeviceLaptop), c.device("Alpha", kind)
				a.write("other.txt", "stays")
				names := bulk(a, "work/shop", 1200)
				a.flush()
				b.apply()
				b.allThere(names, true)
				cut := false
				a.onCommit(func(req contract.CommitRequest) error {
					if !cut && slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Op == contract.OpDelete }) {
						cut = true
						return routerDown()
					}
					return nil
				})
				if err := renameDir(a.abs("work/shop"), a.abs("work/store")); err != nil {
					t.Fatal(err)
				}
				if _, err := a.s.Flush(testCtx(t), testNS); !cut {
					t.Fatalf("no commit was cut: %v", err)
				}
				if again {
					a.restart()
				}
				for range 4 {
					a.goesRound()
				}
				b.apply()
				if held := a.heldDeletes(); len(held) != 0 || b.exists("work/shop") || !b.exists("work/store") {
					t.Errorf("%q; Beta has the old folder: %v, the new one: %v", a.signedLine(reasonDeletes), b.exists("work/shop"), b.exists("work/store"))
				}
			})
		}
	}
}

// A project that is deleted by mistake has files that stand elsewhere too. They wait with the others, so that all of it comes back.
func TestDeletesThatWaitTakeEqualFilesAlong(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	names := append(bulk(a, "work/shop", 60), "work/shop/LICENSE", "work/shop/__init__.py")
	for _, dir := range []string{"other/", "work/shop/"} {
		a.write(dir+"LICENSE", "MIT")
		a.write(dir+"__init__.py", "")
	}
	a.flush()
	if err := os.RemoveAll(a.abs("work/shop")); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if h := a.heldDeletes(); len(h) != 1 || h[0].Text.Count != int64(len(names)) {
		t.Fatalf("held %+v, want %d", h, len(names))
	}
	if _, err := a.s.RejectDeletes(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	a.goesRound()
	a.allThere(names, true)
}

// Deletes from when the clock was a year ahead count for the ten minutes after it is right again, and not for a year.
func TestDeletesOfAClockThatWasAhead(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withClock(fakes.NewClock(time.Now().Add(aYear))))
	first, then := bulk(a, "one", 48), bulk(a, "two", 40)
	a.flush()
	for _, p := range first {
		a.remove(p)
	}
	a.flush()
	a.stop()
	clk := fakes.NewClock(time.Now())
	a.cfg.clock = clk
	a.start()
	clk.Advance((contract.MassDeleteWindowMs/1000 + 1) * time.Second)
	for _, p := range then[:5] {
		a.remove(p)
	}
	a.flush()
	if held := a.heldDeletes(); len(held) != 0 {
		t.Errorf("5 deletes wait for a yes: %q", a.signedLine(reasonDeletes))
	}
}

// 80 deletes wait for the yes. Half of the files were of a server that another computer takes off the list, and signs them again. All 80
// still wait.
func TestHeldDeletesWaitOnWhenTheFilesAreSignedAgain(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	clk := fakes.NewClock(time.Now())
	a := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
	b, s := c.device("Beta", contract.DeviceLaptop), c.device("gpu-box", contract.DeviceMachine)
	of := bulk(s, "work/server", 40)
	s.flush()
	a.write("other.txt", "stays")
	own := bulk(a, "work/own", 40)
	a.flush()
	b.apply()
	a.apply()
	a.allThere(of, true)
	if err := os.RemoveAll(a.abs("work")); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if h := a.heldDeletes(); len(h) != 1 || h[0].Text.Count != 80 {
		t.Fatalf("held %+v", h)
	}
	clk.Advance(20 * time.Minute)
	c.signs.takeOff(b.id, s.id)
	b.s.ListsChanged()
	for range 5 {
		b.flush()
		b.apply()
	}
	for range 5 {
		a.apply()
		a.rescan()
		a.flush()
		clk.Advance(time.Minute)
	}
	b.apply()
	b.allThere(slices.Concat(of, own), true)
	if h := a.heldDeletes(); len(h) != 1 || h[0].Text.Count != 80 {
		t.Errorf("held %+v", h)
	}
}

// A number of a machine that left counts for nothing, so what comes after it is kept over it.
func TestANumberThatDoesNotCountIsWrittenOver(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	save := func() {
		t.Helper()
		if err := s.db.save(s.space, nil, nil, &spaceMeta{}, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.take("f", known{Stamp: contract.StampClockMaxMs + 5, By: "dev_left", Sum: "x", Gone: true}); err != nil {
		t.Fatal(err)
	}
	save()
	s.counts = func(k known) bool { return k.By != "dev_left" }
	now := known{Stamp: time.Now().UnixMilli(), By: "dev_a", Sum: "y"}
	if moved, err := s.take("f", now); err != nil || !moved {
		t.Fatal(moved, err)
	}
	save()
	if k, _ := s.at("f"); k != now {
		t.Errorf("after the save %+v is known, want %+v", k, now)
	}
}

// A server whose clock was a year ahead wrote a file, deleted it and left the list. A computer makes it again: another server gets it, and
// what comes after it, and so does a computer that looks at the list only later.
func TestADeleteOfAServerThatLeftCountsForNothing(t *testing.T) {
	const p = "work/f.txt"
	for _, kind := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		t.Run(string(kind), func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := fakes.NewClock(time.Now())
			a := c.device("Alpha", contract.DeviceLaptop)
			left := c.device("bad-box", contract.DeviceMachine, withClock(fakes.NewClock(time.Now().Add(aYear))))
			other := c.device("other", kind, withClock(clk))
			a.write("keep.txt", "keep")
			a.puts(p, "one")
			left.apply()
			other.apply()
			left.puts(p, "two of the server")
			left.remove(p)
			left.flush()
			other.apply()
			a.apply()
			other.wantNone(p)
			a.wantNone(p)
			c.signs.takeOff(a.id, left.id)
			a.s.ListsChanged()
			other.s.ListsChanged()
			for range 4 {
				a.flush()
				a.apply()
			}
			for _, text := range []string{"three", "four, a little longer"} {
				a.puts(p, text)
				for range 3 {
					other.apply()
					other.flush()
					clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
				}
				other.mustRead(p, text)
			}
			if n := other.conflictCopies("work", "f"); len(n) > 0 {
				t.Errorf("copies that nobody caused: %q", n)
			}
			a.remove(p)
			a.flush()
			other.apply()
			other.wantNone(p)
		})
	}
}
