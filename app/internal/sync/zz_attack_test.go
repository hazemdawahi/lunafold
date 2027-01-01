package sync

import (
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

func (d *device) zzSays(t *testing.T, what string) {
	t.Helper()
	t.Logf("%s: kept %v, line: %q", what, d.keptTexts(), d.signedLine(reasonReplaced))
}

// A command on a server deletes a file of the computer, and gives another one a new name.
func TestZZDeleteOfAServer(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/a.txt": "one", "work/b.txt": "two", "work/c.txt": "three"}))
	a.flush()
	box := c.device("gpu-box", contract.DeviceMachine)
	box.apply()
	box.remove("work/a.txt")
	box.flush()
	a.apply()
	t.Log("a.txt is here:", a.exists("work/a.txt"))
	a.zzSays(t, "after rm on the server")
	box.remove("work/b.txt")
	box.write("work/renamed.txt", "two")
	box.flush()
	a.apply()
	t.Log("b.txt is here:", a.exists("work/b.txt"), "renamed:", a.exists("work/renamed.txt"))
	a.zzSays(t, "after mv on the server")
}

// A command on a server writes a database that no program has open: there is no -wal anywhere.
func TestZZDatabaseOfAServer(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/app.db": dbText("1")}))
	a.flush()
	box := c.device("gpu-box", contract.DeviceMachine)
	box.apply()
	box.write("work/app.db", dbText("2"))
	box.flush()
	a.apply()
	t.Log("a -wal is here:", a.exists("work/app.db-wal"))
	a.zzSays(t, "one database")
}

// The same server writes the same file again and again.
func TestZZTheSameFileAgain(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/a.txt": "one"}))
	a.flush()
	box := c.device("gpu-box", contract.DeviceMachine)
	box.apply()
	for _, s := range []string{"two", "three", "four"} {
		box.write("work/a.txt", s)
		box.flush()
		a.apply()
		a.zzSays(t, "the server wrote "+s)
	}
}

// The clock was an hour ahead at a look and is right again. What is kept then goes unread once that hour is over.
func TestZZClockAnHourAhead(t *testing.T) {
	c := newCluster(t)
	clk := fakes.NewClock(time.Now().Add(time.Hour))
	d := c.device("Alpha", contract.DeviceLaptop, withClock(clk))
	d.puts("work/a.txt", "the only copy")
	d.seesTheLines()
	clk.Advance(-time.Hour)
	clk.Advance(5 * time.Minute)
	has := func(when string) bool {
		var ok bool
		d.inEngine(func(e *engine) {
			lines, _, err := e.signedLines()
			if err != nil {
				t.Error(err)
			}
			ok = slices.ContainsFunc(lines, func(c signedCount) bool { return c.Reason == reasonReplaced })
		})
		t.Log(when, "the line is said:", ok)
		return ok
	}
	d.inEngine(func(e *engine) {
		if err := e.keepFirst("work/a.txt"); err != nil {
			t.Error(err)
		}
	})
	if !has("at once") {
		t.Error("not said at once")
	}
	clk.Advance(30 * time.Minute)
	has("half an hour later")
	clk.Advance(30 * time.Minute)
	if !has("an hour later, and nobody looked") {
		t.Error("the line went, and nobody read it")
	}
}

// One look less than 15 s after the change, as `status --watch` makes it, and then the same text for days.
func TestZZOneLookOfWatch(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	at := int64(1000 * day)
	if err := s.replaced(at, 0, "a"); err != nil {
		t.Fatal(err)
	}
	if err := s.see(at+1000, at+500); err != nil {
		t.Fatal(err)
	}
	e := &engine{stamps: s, s: &Syncer{deps: contract.SyncDeps{Role: contract.DeviceLaptop}}}
	for _, days := range []int64{1, 3, 30, 300} {
		seen, _, _ := e.linesSeen(time.UnixMilli(at + days*day))
		c, ok, err := s.replacedLine(seen, "~/.lunafold/kept/files/")
		t.Log(days, "days later:", ok, c.line(), err)
	}
}

// 100 files, twice.
func TestZZManyFilesTwice(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	var names []string
	for i := range 100 {
		names = append(names, "src/"+string(rune('a'+i/10))+string(rune('0'+i%10))+".js")
	}
	for range 2 {
		if err := s.replaced(1000*day, 0, names...); err != nil {
			t.Fatal(err)
		}
	}
	c, _, _ := s.replacedLine(0, "~/.lunafold/kept/files/")
	t.Log(c.line())
}
