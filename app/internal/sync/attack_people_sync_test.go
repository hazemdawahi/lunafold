package sync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// The hub's storage went back while Gamma was off and its number is higher again. Gamma finds it out, the line breaks before the index was
// listed, and the program ends (the laptop goes to sleep and its battery is empty). At the next start everything has to be found out again.
func TestAttackTheListingAfterAHubThatWentBackIsCut(t *testing.T) {
	for _, past := range []int64{3, -2} {
		t.Run(fmt.Sprint(past), func(t *testing.T) {
			c, a, b := withPlan(t)
			g := c.device("Gamma", contract.DeviceLaptop)
			g.apply()
			was := c.base.Copy()
			g.puts("work/of-gamma.txt", "only here")
			for i := range 8 {
				a.puts(fmt.Sprintf("work/lost%d.txt", i), "x")
			}
			g.apply()
			knew := c.base.Head(testNS)
			g.stop()
			a.stop()

			c.base = was
			b.on(was)
			for i := 0; was.Head(testNS) < knew+past; i++ {
				b.puts(fmt.Sprintf("work/late%d.txt", i), "late")
			}
			g.st.Storage = was.As(g.id, g.name)
			var broken atomic.Bool // the line, once the feed told that the hub is another one
			g.st.onChanges = func() { broken.Store(true) }
			g.st.onAsk = func() error {
				if broken.Load() {
					return contract.NewError(contract.CodeUnavailable, "")
				}
				return nil
			}
			g.begin()
			_, err := g.s.Apply(testCtx(t), testNS)
			t.Log("the first look:", err)
			g.stop()
			g.st.onChanges, g.st.onAsk = nil, nil
			g.start()
			rounds(4, g, b)
			g.rescan()
			rounds(2, g, b)
			if text, _ := b.read("work/of-gamma.txt"); text != "only here" {
				t.Errorf("what Gamma wrote is on Gamma alone (Beta has %q), and Gamma says %s", text, g.report().State)
			}
			if text, _ := b.read("work/lost7.txt"); text != "x" {
				t.Errorf("lost7.txt is not at the hub, and Gamma says %s", g.report().State)
			}
		})
	}
}

// A server wrote a database without a -wal, and later one with. The hub's storage goes back to the first one, and the server is removed.
// The computers have the second one. It has to go up again, and what a person writes in it too.
func TestAttackTheHubWentBackAndTheServerIsRemoved(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	s := c.device("gpu-box", contract.DeviceMachine)
	a.puts("shop/a.txt", "a")
	s.apply()
	s.putDB(shopDB, "1", "")
	s.flush()
	rounds(1, a, b)
	was := c.base.Copy()
	s.putDB(shopDB, "1", "2")
	s.flush()
	rounds(1, a, b)
	a.holdsDB(shopDB, "1", "2")
	b.holdsDB(shopDB, "1", "2")
	a.stop()
	b.stop()
	s.stop()
	c.base = was
	c.signs.takeOff(a.id, s.id)
	a.on(was)
	b.on(was)
	work := func(n int) {
		for range n {
			for _, d := range []*device{a, b} {
				d.inEngine(func(e *engine) { e.keeps.at = time.Time{} })
			}
			rounds(1, a, b)
		}
	}
	work(8)
	if en, there := c.entry(shopWal); !there || en.Signed.By == s.id {
		t.Errorf("the hub has no -wal: the last rows are on the computers alone. Alpha waits for %q, Beta for %q", a.halves(), b.halves())
	}
	a.putDB(shopDB, "1", "2 and 3")
	work(8)
	if wal, _ := b.read(shopWal); wal != walText("1", "2 and 3") {
		t.Errorf("what a person wrote on Alpha does not come to Beta: %q; %+v", wal, a.report().State)
	}
	n := c.device("Neu", contract.DeviceLaptop)
	rounds(2, n)
	if wal, _ := n.read(shopWal); wal != walText("1", "2 and 3") {
		t.Errorf("a new computer has %q", wal)
	}
}

// The server wrote a version of the database with a -wal that Alpha never took. Alpha keeps it and has its own go up on top, and the program
// ends right before that. After the start the old -wal has to go with it, else no other computer can use the database.
func TestAttackAStopBeforeTheDatabaseGoesUpAgain(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a := c.device("Alpha", contract.DeviceLaptop)
	s := c.device("gpu-box", contract.DeviceMachine)
	a.putDB(shopDB, "1", "")
	a.flush()
	s.apply()
	a.stop()
	s.putDB(shopDB, "2", "3")
	s.flush()
	s.stop()
	c.signs.takeOff(a.id, s.id)
	a.onCommit(func(req contract.CommitRequest) error {
		for _, ch := range req.Changes {
			if ch.Path == shopDB && ch.Op == contract.OpPut {
				return errors.New("asleep")
			}
		}
		return nil
	})
	a.begin()
	eventually(t, 30*time.Second, "Alpha looked at what the server left", func() bool {
		_, _ = a.s.Flush(testCtx(t), testNS)
		done := false
		a.inEngine(func(e *engine) {
			var w againWork
			_, err := e.stamps.getWork(keyAgain, &w)
			done = err == nil && w.Done
		})
		return done
	})
	a.stop()
	a.onCommit(nil)
	a.start()
	rounds(3, a)
	a.holdsDB(shopDB, "1", "")
	if en, there := c.entry(shopWal); there {
		t.Errorf("the hub has the -wal of %s beside the database of %s", en.Signed.By, c.mustEntry(shopDB).Signed.By)
	}
	n := c.device("Neu", contract.DeviceLaptop)
	rounds(3, n)
	if db, _ := n.read(shopDB); db != dbText("1") {
		t.Errorf("a new computer has no database: %q; it waits for %q", rowsOf(db), n.halves())
	}
}

// full makes kept/files of d a place where nothing can be written, as on a full disk, until free is called.
func (d *device) full() (free func()) {
	d.t.Helper()
	kept := filepath.Join(filepath.Dir(d.stateDir), "kept")
	if _, err := os.Lstat(kept); err == nil {
		d.t.Fatal("something is kept already")
	}
	if err := os.WriteFile(kept, nil, 0o600); err != nil {
		d.t.Fatal(err)
	}
	return func() {
		if err := os.Remove(kept); err != nil {
			d.t.Fatal(err)
		}
	}
}

// There is no room for what has to be kept first: nothing goes, and it goes on by itself once there is room.
func TestAttackNoRoomForWhatIsKept(t *testing.T) {
	t.Run("a -wal goes", func(t *testing.T) {
		_, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
		a.putDB(shopDB, "1", "2")
		rounds(2, a, b)
		b.holdsDB(shopDB, "1", "2")
		free := b.full()
		a.tick()
		a.remove(shopWal)
		a.flush()
		for range 3 {
			_ = b.s.Rescan(testCtx(t), testNS)
			_, _ = b.s.Apply(testCtx(t), testNS)
			if wal, _ := b.read(shopWal); wal != walText("1", "2") {
				t.Fatalf("the -wal went although nothing could be kept: %q", wal)
			}
		}
		free()
		eventually(t, time.Minute, "it goes on", func() bool {
			_ = b.s.Rescan(testCtx(t), testNS)
			_, _ = b.s.Apply(testCtx(t), testNS)
			_, there := b.read(shopWal)
			return !there
		})
		b.holdsDB(shopDB, "1", "")
		if kept := b.keptTexts(); kept[walText("1", "2")] == 0 {
			t.Errorf("the rows of the -wal are not kept: %d", len(kept))
		}
	})
	t.Run("a server that left", func(t *testing.T) {
		c := newCluster(t)
		c.ownList()
		a := c.device("Alpha", contract.DeviceLaptop)
		s := c.device("gpu-box", contract.DeviceMachine)
		a.putDB(shopDB, "1", "")
		a.puts("shop/a.txt", "of Alpha")
		a.flush()
		s.apply()
		a.stop()
		s.putDB(shopDB, "2", "3")
		s.puts("shop/a.txt", "of the server")
		s.flush()
		s.stop()
		c.signs.takeOff(a.id, s.id)
		free := a.full()
		a.start()
		look := func() {
			a.inEngine(func(e *engine) { e.keeps.at = time.Time{} })
			_, _ = a.s.Flush(testCtx(t), testNS)
			_, _ = a.s.Apply(testCtx(t), testNS)
		}
		for range 5 {
			look()
			if en := c.mustEntry("shop/a.txt"); en.Signed.By != s.id {
				t.Fatal("the text of the server went although nothing could be kept")
			}
			if en := c.mustEntry(shopDB); en.Signed.By != s.id {
				t.Fatal("the database of the server went although nothing could be kept")
			}
		}
		free()
		a.inEngine(func(e *engine) { // the hour is over
			var w againWork
			if _, err := e.stamps.getWork(keyAgain, &w); err != nil {
				t.Error(err)
			}
			w.From = 1
			if err := e.stamps.setWork(keyAgain, w); err != nil {
				t.Error(err)
			}
		})
		eventually(t, time.Minute, "it goes on", func() bool {
			look()
			return c.mustEntry("shop/a.txt").Signed.By == a.id && c.mustEntry(shopDB).Signed.By == a.id
		})
		a.holdsDB(shopDB, "1", "")
		kept := a.keptTexts()
		for _, text := range []string{"of the server", dbText("2"), walText("2", "3")} {
			if kept[text] == 0 {
				t.Errorf("%.20q is not kept", text)
			}
		}
		if en, there := c.entry(shopWal); there {
			t.Errorf("the hub has the -wal of %s beside the database of Alpha", en.Signed.By)
		}
	})
}

// Other lists count here than before, so all that was known is forgotten, and the program ends before the index was listed. What is here
// is the same as at the hub: nothing of it becomes a copy later.
func TestAttackAStopAfterOtherLists(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.puts("work/a.txt", "one")
	rounds(1, a, b)
	b.inEngine(func(e *engine) {
		if err := e.stamps.setWork(keyList, listTip{N: e.keeps.tip.N, Hash: "another chain"}); err != nil {
			t.Error(err)
		}
		e.keeps.tip = listTip{}
		e.persist()
	})
	b.stop()
	b.st.onAsk = func() error { return contract.NewError(contract.CodeUnavailable, "") }
	b.begin()
	_, _ = b.s.Apply(testCtx(t), testNS)
	known := false
	b.inEngine(func(e *engine) { k, _ := e.stamps.at("work/a.txt"); known = k.is() })
	b.stop()
	b.st.onAsk = nil
	b.start()
	b.apply()
	a.puts("work/a.txt", "two")
	rounds(2, a, b)
	if text, _ := b.read("work/a.txt"); text != "two" || len(b.names("work")) != 1 {
		t.Errorf("Beta has %q: %q (it knew the file after the lists: %v)", text, b.names("work"), known)
	}
}

// Beta deletes a database while Alpha commits a row to it. With a -wal that changes the -wal alone, so the database that comes is the very one
// that Beta deleted; but Beta never saw that row. It stays in a database that a program can open.
func TestAttackADeletedDatabaseWithANewRow(t *testing.T) {
	for _, first := range []string{"the delete", "the row", "the row, and Beta did not hear of it", "the row, and Beta was off", "two rows, and Beta was off",
		"the row, and Beta did not hear of it and wrote a file", "the row, and Beta was off and wrote a file"} {
		t.Run(first, func(t *testing.T) {
			c, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
			a.putDB(shopDB, "1", "")
			rounds(2, a, b)
			b.holdsDB(shopDB, "1", "")
			if strings.Contains(first, "was off") {
				b.stop()
			}
			a.putDB(shopDB, "1", "2")
			b.remove(shopDB)
			if strings.HasSuffix(first, "wrote a file") { // it goes up with the delete
				b.write("shop/new.txt", "new")
			}
			switch first {
			case "the delete":
				b.rescan()
				a.flush()
			case "the row":
				a.flush()
				b.apply()
			case "the row, and Beta was off", "the row, and Beta was off and wrote a file":
				a.flush()
				b.start()
			case "two rows, and Beta was off":
				a.flush()
				a.putDB(shopDB, "1", "2 and 3")
				a.flush()
				b.start()
			default:
				a.flush()
				b.rescan()
			}
			rounds(3, b, a)
			for _, d := range []*device{a, b} {
				if d.noMixture(); d.exists(shopWal) && !d.exists(shopDB) {
					t.Errorf("%s has the -wal alone: the next program that opens the database throws the row away", d.name)
				}
			}
			if _, wal := c.entry(shopWal); wal {
				if _, db := c.entry(shopDB); !db {
					t.Error("the hub has the -wal alone")
				}
			}
		})
	}
}

// The clock of a server was a year ahead when it wrote a file. Gamma took it. Alpha has a file of its own there and never took that one. The
// server is removed: what the person wrote on Alpha stays in the folder, whatever the server's stamp says.
func TestAttackAServerWithAClockAheadIsRemoved(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a, g := c.device("Alpha", contract.DeviceLaptop), c.device("Gamma", contract.DeviceLaptop)
	s := c.device("gpu-box", contract.DeviceMachine, withClock(fakes.NewClock(time.Now().Add(365*24*time.Hour))))
	a.stop()
	s.puts("shop/a.txt", "of the server")
	s.putDB(shopDB, "1", "")
	s.flush()
	g.apply()
	if text, _ := g.read("shop/a.txt"); text != "of the server" {
		t.Fatalf("Gamma has %q", text)
	}
	s.stop()
	a.write("shop/a.txt", "of a person")
	a.putDB(shopDB, "3", "4")
	c.signs.takeOff(a.id, s.id)
	a.start()
	for range 8 {
		for _, d := range []*device{a, g} {
			d.inEngine(func(e *engine) { e.keeps.at = time.Time{} })
			d.flush()
			d.apply()
		}
	}
	for _, d := range []*device{a, g} {
		in := textsIn(t, d.abs("shop"))
		for _, text := range []string{"of a person", dbText("3"), walText("3", "4")} {
			if in[text] == 0 {
				t.Errorf("%s has no %.20q in the folder: %q", d.name, text, d.names("shop"))
			}
		}
	}
}

// The hub's storage went back, so its version numbers come again. Alpha knows the database as version n with rows of its own that nobody took
// yet; by now version n is a commit of Beta. The rows of both stay, in a database that opens.
func TestAttackTheNumbersOfAHubThatWentBackComeAgain(t *testing.T) {
	for _, more := range []bool{false, true} {
		t.Run(fmt.Sprint("Alpha wrote one more row ", more), func(t *testing.T) {
			c, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
			a.putDB(shopDB, "1", "")
			rounds(2, a, b)
			was := c.base.Copy()
			a.putDB(shopDB, "1", "2")
			a.flush()
			n := c.mustEntry(shopWal).Version
			a.stop()
			c.base = was
			b.on(was)
			b.putDB(shopDB, "1", "9")
			b.flush()
			if again := c.mustEntry(shopWal).Version; again != n {
				t.Fatalf("version %d, not %d again", again, n)
			}
			mine := walText("1", "2")
			if more {
				mine = walText("1", "2 and 3")
				a.write(shopWal, mine)
			}
			a.on(was)
			rounds(4, a, b)
			for _, d := range []*device{a, b} {
				d.noMixture()
				in := textsIn(t, d.abs("shop"))
				for _, text := range []string{mine, walText("1", "9")} {
					if in[text] == 0 {
						t.Errorf("%s has no %q in the folder: %q; kept: %v", d.name, text, d.names("shop"), d.keptTexts()[text])
					}
				}
			}
		})
	}
}

// Both computers have a database with its -wal. The hub's storage goes back to before that -wal, and the program on Alpha closes the
// database, so it has none any more. That version comes to Beta.
func TestAttackAClosedDatabaseAndAHubThatWentBack(t *testing.T) {
	c, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
	a.putDB(shopDB, "1", "")
	rounds(2, a, b)
	was := c.base.Copy()
	a.putDB(shopDB, "1", "2")
	rounds(2, a, b)
	b.holdsDB(shopDB, "1", "2")
	c.base = was
	a.on(was)
	b.on(was)
	a.putDB(shopDB, "1 and 2", "")
	rounds(4, a, b)
	if db, _ := b.read(shopDB); db != dbText("1 and 2") {
		t.Errorf("Beta has %.12q and waits for %q", db, b.halves())
	}
	b.putDB(shopDB, "1 and 2 and 5", "")
	rounds(4, b, a)
	if db, _ := a.read(shopDB); db != dbText("1 and 2 and 5") {
		t.Errorf("what a person wrote on Beta since does not come to Alpha, which has %.12q; Beta waits for %q", db, b.halves())
	}
}

// Beta wrote a file and a database, and the hub's storage went back to before that. Alpha, with a clock that is an hour behind, writes both.
// Neither saw the other, so on both computers both texts are in the folder.
func TestAttackAClockBehindAndAHubThatWentBack(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withClock(fakes.NewClock(time.Now().Add(-time.Hour))))
	b := c.device("Beta", contract.DeviceLaptop)
	b.puts("shop/a.txt", "of the beginning")
	b.putDB(shopDB, "1", "")
	b.flush()
	a.apply()
	was := c.base.Copy()
	b.puts("shop/a.txt", "of Beta")
	b.putDB(shopDB, "5", "")
	b.flush()
	c.base = was
	a.on(was)
	a.write("shop/a.txt", "of Alpha")
	a.putDB(shopDB, "1", "9")
	a.flush()
	b.on(was)
	for range 6 {
		rounds(1, a, b)
		for _, d := range []*device{a, b} {
			d.rescan()
		}
	}
	for _, d := range []*device{a, b} {
		d.noMixture()
		in := textsIn(t, d.abs("shop"))
		for _, text := range []string{"of Alpha", "of Beta", dbText("5"), walText("1", "9")} {
			if in[text] == 0 {
				t.Errorf("%s has no %.20q in the folder: %q; kept: %v; it waits for %q", d.name, text, d.names("shop"), d.keptTexts()[text], d.halves())
			}
		}
	}
}

// Two people work in one database, and neither has heard of the other. On Alpha the program goes on, so its row is in the -wal alone and the
// database is the very file that Beta knows; on Beta the program closed it, so there is no -wal. Beta sends last. Both rows stay.
func TestAttackTwoPeopleInOneDatabase(t *testing.T) {
	for _, closed := range []bool{true, false} {
		t.Run(fmt.Sprint("closed on Beta ", closed), func(t *testing.T) {
			_, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
			a.putDB(shopDB, "1", "")
			rounds(2, a, b)
			mine := dbText("1 and 6")
			if closed {
				b.putDB(shopDB, "1 and 6", "")
			} else {
				b.putDB(shopDB, "1", "6")
				mine = walText("1", "6")
			}
			a.putDB(shopDB, "1", "9")
			a.flush()
			b.rescan()
			rounds(4, b, a)
			for _, d := range []*device{a, b} {
				d.noMixture()
				in := textsIn(t, d.abs("shop"))
				for _, text := range []string{mine, walText("1", "9")} {
					if in[text] == 0 {
						t.Errorf("%s has no %.24q in the folder: %q; kept: %v; it waits for %q", d.name, text, d.names("shop"), d.keptTexts()[text], d.halves())
					}
				}
			}
		})
	}
}

// The server wrote at a path that Alpha had deleted, and left the list before anybody took it. Gamma comes then, for the first time, with a
// text of its own there and a clock that is behind: it has to hear of the delete, else all others take its text for one that was deleted.
func TestAttackALateComputerWithAClockBehind(t *testing.T) {
	for _, db := range []bool{false, true} {
		t.Run(fmt.Sprint("a database ", db), func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			a, s := c.device("Alpha", contract.DeviceLaptop), c.device("gpu-box", contract.DeviceMachine)
			clk := fakes.NewClock(time.Now().Add(-2 * time.Hour))
			g := c.device("Gamma", contract.DeviceLaptop, withClock(clk))
			g.stop()
			puts := func(d *device, n string) {
				if db {
					d.putDB(shopDB, n, n+" and more")
				} else {
					d.puts("shop/a.txt", "text "+n)
				}
			}
			puts(a, "1")
			a.flush()
			s.apply()
			for _, p := range []string{"shop/a.txt", shopDB, shopWal} {
				if a.exists(p) {
					a.remove(p)
				}
			}
			a.rescan()
			a.flush()
			s.apply()
			a.stop()
			puts(s, "2")
			s.flush()
			s.stop()
			c.signs.takeOff(a.id, s.id)
			a.start()
			g.start()
			puts(g, "3")
			for range 12 {
				clk.Advance(5 * time.Minute) // it is an hour behind at the end
				for _, d := range []*device{g, a} {
					d.inEngine(func(e *engine) { e.keeps.at = time.Time{} })
					d.rescan()
					d.flush()
					d.apply()
				}
			}
			want := []string{"text 3"}
			if db {
				want = []string{dbText("3"), walText("3", "3 and more")}
			}
			in := textsIn(t, a.abs("shop"))
			for _, text := range want {
				if in[text] == 0 {
					t.Errorf("what Gamma wrote never comes to Alpha: %.20q; it has %q and waits for %q", text, a.names("shop"), a.halves())
				}
			}
		})
	}
}

// The connection breaks in the middle of a pull: a part of the version is here, and the place in the feed stays. Then the hub's storage goes back
// to the day before that version. What is here of it has to be noticed, also when others wrote again first.
func TestAttackAHalfPullAndAHubThatWentBack(t *testing.T) {
	for _, more := range []int{0, 3} {
		t.Run(fmt.Sprint("others wrote ", more), func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			s := c.device("gpu-box", contract.DeviceMachine)
			a.puts("shop/a.txt", "a")
			rounds(1, a, b)
			s.apply()
			was := c.base.Copy()
			s.mkdir("shop/notes")
			s.puts("shop/notes/b.txt", strings.Repeat("of the server ", 40_000))
			s.flush()
			b.st.onGetBlob = func(string) error { return contract.NewError(contract.CodeUnavailable, "") }
			_, err := b.s.Apply(testCtx(t), testNS)
			t.Logf("the pull: %v; of it is here: %q", err, b.names("shop"))
			b.st.onGetBlob = nil
			b.stop()
			a.stop()
			s.stop()
			c.base = was
			c.signs.takeOff(a.id, s.id)
			a.on(was)
			for i := range more {
				a.puts(fmt.Sprintf("shop/later%d.txt", i), "later")
				a.flush()
			}
			b.on(was)
			b.puts("shop/notes/c.txt", "of Beta")
			for range 6 {
				for _, d := range []*device{b, a} {
					d.inEngine(func(e *engine) { e.keeps.at = time.Time{} })
				}
				rounds(1, b, a)
			}
			if text, _ := a.read("shop/notes/c.txt"); text != "of Beta" {
				t.Errorf("what a person wrote on Beta is on Beta alone, and Beta says %s", b.report().State)
			}
			for i := range more {
				if !b.exists(fmt.Sprintf("shop/later%d.txt", i)) {
					t.Errorf("later%d.txt never comes to Beta, and Beta says %s", i, b.report().State)
				}
			}
		})
	}
}

// The connection breaks right after the first listing. Then the hub's storage goes back, and others write as many versions again.
func TestAttackABrokenLineAfterTheFirstList(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a := c.device("Alpha", contract.DeviceLaptop)
	a.puts("shop/a.txt", "a")
	a.flush()
	was := c.base.Copy()
	for i := range 4 {
		a.puts(fmt.Sprintf("shop/before%d.txt", i), "before")
		a.flush()
	}
	g := c.device("Gamma", contract.DeviceLaptop)
	g.stop()
	g.st.FailNext("Changes", contract.NewError(contract.CodeUnavailable, ""))
	g.begin()
	_, err := g.s.Apply(testCtx(t), testNS)
	t.Log("the first pull:", err)
	rounds(1, g)
	g.stop()
	a.stop()
	c.base = was
	a.on(was)
	for i := range 8 {
		a.puts(fmt.Sprintf("shop/later%d.txt", i), "later")
		a.flush()
	}
	g.on(was)
	rounds(4, g, a)
	for i := range 8 {
		if !g.exists(fmt.Sprintf("shop/later%d.txt", i)) {
			t.Errorf("later%d.txt never comes to Gamma, and Gamma says %s", i, g.report().State)
		}
	}
}

// Beta was off while Alpha's program closed the database, and a program on Beta did the same and wrote one more row. Then the hub's storage
// goes back to before the database, and Alpha sends its own with the number that the -wal once had. The row of Beta comes to Alpha.
func TestARowBesideTheSameDatabaseAfterAHubThatWentBack(t *testing.T) {
	c, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
	was := c.base.Copy()
	a.putDB(shopDB, "1", "2")
	rounds(2, a, b)
	b.holdsDB(shopDB, "1", "2")
	n := c.mustEntry(shopWal).Version
	b.stop()
	a.putDB(shopDB, "1 and 2", "")
	a.flush()
	b.putDB(shopDB, "1 and 2", "3")
	c.base = was
	a.on(was)
	if again := c.mustEntry(shopDB).Version; again != n {
		t.Fatalf("version %d, not %d again", again, n)
	}
	b.on(was)
	rounds(4, b, a)
	b.holdsDB(shopDB, "1 and 2", "3")
	a.holdsDB(shopDB, "1 and 2", "3")
}

// A file of Beta waits on Alpha for its bytes when the hub's storage goes back to before that file. Then it lands, and Alpha is the only one
// that can give it to the hub: Beta was sold.
func TestAFileThatWaitedWhileTheHubWentBack(t *testing.T) {
	c, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
	was := c.base.Copy()
	b.puts("shop/b.txt", "of Beta")
	b.stop()
	a.st.onGetBlob = func(string) error { return contract.NewError(contract.CodeUnavailable, "") }
	_, err := a.s.Apply(testCtx(t), testNS)
	a.st.onGetBlob = nil
	a.inEngine(func(e *engine) {
		if _, waits := e.deferred["shop/b.txt"]; !waits {
			t.Fatalf("the file does not wait (%v)", err)
		}
	})
	c.base.GoBack(was)
	a.reconnects(c.base)
	rounds(4, a)
	a.mustRead("shop/b.txt", "of Beta")
	c.mustEntry("shop/b.txt")
}

// The hub's storage goes back between Gamma's last pull and its commit, and others wrote as many versions again. So the first thing that the
// hub hears from Gamma on the new connection is a file of its own. Gamma still finds out, and what only Gamma has goes up again.
func TestAFileIsSentToAHubThatWentBack(t *testing.T) {
	c, a, b := withPlan(t)
	g := c.device("Gamma", contract.DeviceLaptop)
	g.apply()
	was := c.base.Copy()
	a.puts("work/lost.txt", "x")
	g.apply()
	g.mustRead("work/lost.txt", "x")
	knew := c.base.Head(testNS)
	a.stop()
	c.base = was
	b.on(was)
	for i := 0; was.Head(testNS) < knew+2; i++ {
		b.puts(fmt.Sprintf("work/late%d.txt", i), "late")
	}
	g.write("work/mine.txt", "late") // bytes that the older hub has too
	first := true
	g.onCommit(func(contract.CommitRequest) error { // the line broke since the last pull, and the hub is another one
		if first {
			first = false
			g.st.Storage = was.As(g.id, g.name)
			w, _ := g.router.Welcome()
			w.ServerTime++
			g.router.SetWelcome(w)
		}
		return nil
	})
	g.flush()
	rounds(3, g, b)
	b.mustRead("work/mine.txt", "late")
	b.mustRead("work/lost.txt", "x")
}
