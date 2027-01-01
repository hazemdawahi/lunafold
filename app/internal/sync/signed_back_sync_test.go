package sync

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// dbSays says in one line what d has of the database, and whether it says that it waits.
func (d *device) dbSays() string {
	x, _ := d.read(shopDB)
	w, _ := d.read(shopWal)
	s := fmt.Sprintf("%s: db %q wal %q waits %v", d.name, rowsOf(x), w, d.halves())
	for _, n := range d.conflictCopies("shop", "app.db") {
		t, _ := d.read("shop/" + n)
		if strings.HasPrefix(t, dbHeader) {
			t = "db " + rowsOf(t)
		}
		s += fmt.Sprintf("; %s = %q", n, t)
	}
	return s
}

func (c *cluster) hubPair() string {
	x, w := c.nowAt(shopDB), c.nowAt(shopWal)
	one := func(s shown) string {
		switch {
		case s.entry != nil:
			text := c.textOf(s.entry)
			if strings.HasPrefix(text, dbHeader) {
				text = "db " + rowsOf(text)
			}
			return fmt.Sprintf("%q by %s at %d before %d", text, s.entry.Signed.By, s.entry.Signed.Stamp, s.entry.Signed.Before)
		case s.gone != nil:
			return fmt.Sprintf("deleted by %s at %d before %d", s.gone.Signed.By, s.gone.Signed.Stamp, s.gone.Signed.Before)
		}
		return "nothing"
	}
	return "hub: " + one(x) + " | " + one(w)
}

// The hub hides the -wal of the newest version from Beta for a while, by the real delete from the last time that the program closed the
// database, or by showing nothing. Then it tells the truth again.
func TestTheHubHidesAWalForAWhile(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		oldDelete, betaWrites, relist bool
	}{
		{"the old delete, Beta only looks", true, false, false},
		{"the old delete, Beta only looks, listed again", true, false, true},
		{"the old delete, Beta writes", true, true, false},
		{"the old delete, Beta writes, listed again", true, true, true},
		{"nothing, Beta writes, listed again", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			a.putDB(shopDB, "1", "2")
			a.flush()
			b.apply()
			b.holdsDB(shopDB, "1", "2")
			a.putDB(shopDB, "3", "")
			a.flush()
			b.apply()
			b.holdsDB(shopDB, "3", "")
			old := c.nowAt(shopWal)
			if old.gone == nil {
				t.Fatal("no delete of the -wal at the hub")
			}
			if !tc.oldDelete {
				old = shown{}
			}
			b.lie(func(l *lies) { l.instead[shopWal] = old })
			a.putDB(shopDB, "3", "4")
			a.flush()
			for range 2 {
				b.apply()
				b.rescan()
			}
			t.Log("hidden:", b.dbSays())
			if w, _ := b.read(shopWal); w == "" && len(b.halves()) == 0 {
				t.Errorf("SILENT: Beta has the newest database without its last rows and says nothing")
			}
			if tc.betaWrites {
				b.putDB(shopDB, "5", "")
				b.flush()
				t.Log("Beta wrote:", c.hubPair())
			}
			b.truth()
			settle := func(what string) {
				for range 3 {
					for _, d := range []*device{a, b} {
						d.rescan()
						d.flush()
						d.apply()
					}
				}
				t.Log(what, c.hubPair())
				t.Log("   ", a.dbSays())
				t.Log("   ", b.dbSays())
			}
			if tc.relist {
				b.relists()
				a.relists()
			}
			settle("honest again:")
			if len(a.halves())+len(b.halves()) > 0 {
				t.Errorf("STUCK: the hub is honest again and %v and %v wait", a.halves(), b.halves())
			}
			b.putDB(shopDB, "7", "")
			settle("Beta wrote once more:")
			if x := c.nowAt(shopDB).entry; x == nil || !strings.Contains(c.textOf(x), "rows 7") {
				t.Errorf("STUCK: what Beta wrote last never went up")
			}
			a.putDB(shopDB, "9", "")
			settle("Alpha wrote once more:")
			if x := c.nowAt(shopDB).entry; x == nil || !strings.Contains(c.textOf(x), "rows 9") {
				t.Errorf("STUCK: what Alpha wrote last never went up")
			}
			b.restart()
			a.restart()
			settle("after a restart:")
			if len(a.halves())+len(b.halves()) > 0 {
				t.Errorf("STUCK after a restart: %v and %v wait", a.halves(), b.halves())
			}
			for _, d := range []*device{a, b} {
				kept, here := d.keptTexts(), textsIn(t, d.abs("shop"))
				if kept[walText("3", "4")]+here[walText("3", "4")] == 0 {
					t.Logf("%s has the rows 4 of Alpha nowhere", d.name)
				}
			}
		})
	}
}

// wrongHead is what the hub answers for a part of a piece, which nobody can check.
type wrongHead struct {
	contract.Storage
	head string
}

func (s wrongHead) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	if r != nil && r.Offset == 0 && r.Length == int64(len(dbHeader)) {
		return io.NopCloser(strings.NewReader(s.head)), nil
	}
	return s.Storage.GetBlob(ctx, sha, r)
}

// A new computer: the hub shows the new database with the old -wal, and says that the database is no database.
func TestTheHubSaysItIsNoDatabase(t *testing.T) {
	for _, head := range []string{dbHeader, "no database here!"[:len(dbHeader)]} {
		t.Run(fmt.Sprintf("%.6q", head), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			b := c.device("Beta", contract.DeviceLaptop, func(d *deviceConfig) {
				d.storage = func(_ *device, st contract.Storage) contract.Storage { return wrongHead{st, head} }
			})
			b.apply()
			b.stop()
			a.putDB(shopDB, "1", "2")
			a.flush()
			old := c.nowAt(shopWal)
			a.putDB(shopDB, "3", "4")
			a.flush()
			now := c.nowAt(shopDB)
			b.lie(func(l *lies) { l.instead[shopWal], l.instead[shopDB], l.expired = old, now, true })
			b.start()
			for range 3 {
				b.apply()
				b.rescan()
				b.flush()
			}
			t.Log(b.dbSays())
			x, _ := b.read(shopDB)
			w, _ := b.read(shopWal)
			if x != "" && w != walText("3", "4") {
				t.Errorf("Beta has the database %q with the -wal %q and says %v", rowsOf(x), w, b.halves())
			}
			b.truth()
			for range 3 {
				b.rescan()
				b.apply()
				b.flush()
				a.apply()
			}
			t.Log("honest again:", c.hubPair())
			t.Log(b.dbSays())
			t.Log(a.dbSays())
			b.noMixture()
		})
	}
}

// Alpha's clock was a year ahead when its program closed the database. The hub's storage goes back, and Beta, which never saw that, writes.
func TestAPairFromNextYear(t *testing.T) {
	for _, betaWal := range []string{"6", ""} {
		for _, single := range []bool{false, true} {
			t.Run(fmt.Sprintf("Beta's -wal %q, file %v", betaWal, single), func(t *testing.T) {
				c := newCluster(t)
				now := time.Now()
				clk := fakes.NewClock(now.Add(aYear))
				a, b := c.device("Alpha", contract.DeviceLaptop, withClock(clk)), c.device("Beta", contract.DeviceLaptop)
				b.putDB(shopDB, "1", "2")
				b.write("shop/x.txt", "one")
				b.flush()
				a.apply()
				a.holdsDB(shopDB, "1", "2")
				was := c.base.Copy()
				b.stop()
				a.putDB(shopDB, "3", "")
				a.flush()
				t.Log("Alpha closed it:", c.hubPair())
				clk.Advance(-aYear)
				a.stop()

				c.base = was
				b.on(was)
				b.putDB(shopDB, "5", betaWal)
				b.flush()
				t.Log("the hub went back, Beta wrote:", c.hubPair())
				a.on(was)
				settle := func(what string) {
					for range 4 {
						for _, d := range []*device{a, b} {
							clk.Advance(2 * time.Hour)
							d.rescan()
							d.flush()
							d.apply()
						}
					}
					t.Log(what, c.hubPair())
					t.Log("   ", a.dbSays())
					t.Log("   ", b.dbSays())
				}
				settle("both on:")
				if len(a.halves())+len(b.halves()) > 0 {
					t.Errorf("STUCK: an honest hub, and %v and %v wait", a.halves(), b.halves())
				}
				a.putDB(shopDB, "7", "8")
				settle("Alpha, which used it last, changed something:")
				if x := c.nowAt(shopDB).entry; x == nil || !strings.Contains(c.textOf(x), "rows 7") {
					t.Errorf("STUCK: what Alpha wrote never went up")
				}
				if len(a.halves())+len(b.halves()) > 0 {
					t.Errorf("STUCK: %v and %v wait", a.halves(), b.halves())
				}
			})
		}
	}
}

// skewed is the clock of a machine that is set wrong.
type skewed struct {
	contract.Clock
	by time.Duration
}

func (s skewed) Now() time.Time { return s.Clock.Now().Add(s.by) }

// Random stories with a hub that goes back to an older state, again and again, while machines are on or off. In the end all have the same, and
// every text that nobody who had seen it wrote over or deleted is somewhere.
func TestAHubThatGoesBackAgainAndAgain(t *testing.T) {
	for seed := range int64(48) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewSource(seed))
			c := newCluster(t)
			var devs []*device
			for i, name := range []string{"Alpha", "Beta", "Gamma"} {
				var opts []deviceOption
				if by := []time.Duration{0, aYear, -aYear, 0}[(int(seed)+i)%4]; by != 0 && seed%2 == 0 {
					opts = append(opts, withClock(skewed{contract.SystemClock, by}))
				}
				devs = append(devs, c.device(name, contract.DeviceLaptop, opts...))
			}
			var story []string
			say := func(f string, a ...any) { story = append(story, fmt.Sprintf(f, a...)) }
			saves := []*fakes.Storage{c.base.Copy()}
			alive := map[string]string{} // text -> where it was written
			n, back := 0, 0
			over := func(d *device, p string) {
				if text, ok := d.read(p); ok && text != "" {
					delete(alive, text)
				}
			}
			withDB := seed%3 != 0
			for range 26 {
				d := devs[r.Intn(len(devs))]
				p := fmt.Sprintf("work/%d.txt", r.Intn(3))
				switch k := r.Intn(12); {
				case k < 4 && !d.stopped:
					n++
					text := fmt.Sprintf("text %d of %s", n, d.name)
					d.tick()
					over(d, p) // right before it: a text that lands in between would count as lost
					d.write(p, text)
					alive[text] = d.name + " " + p
					say("%s writes %q at %s", d.name, text, p)
				case k == 4 && !d.stopped:
					if d.exists(p) {
						over(d, p)
						d.remove(p)
						say("%s deletes %s", d.name, p)
					}
				case k < 7 && withDB && !d.stopped:
					over(d, shopDB)
					over(d, shopWal)
					n++
					rows, more := fmt.Sprintf("%d of %s", n, d.name), ""
					if r.Intn(2) == 0 {
						more = fmt.Sprintf("more %d", n)
						alive[walText(rows, more)] = d.name + " " + shopWal
					}
					d.putDB(shopDB, rows, more)
					alive[dbText(rows)] = d.name + " " + shopDB
					say("%s has the database %q with %q", d.name, rows, more)
				case k == 7:
					if d.stopped {
						d.on(c.base)
						say("%s on", d.name)
					} else {
						d.stop()
						say("%s off", d.name)
					}
				case k == 8:
					saves = append(saves, c.base.Copy())
					say("saved %d at %d", len(saves)-1, c.base.Head(testNS))
				case k == 9 && back < 3:
					back++
					i := r.Intn(len(saves))
					say("the hub goes from %d back to save %d at %d", c.base.Head(testNS), i, saves[i].Head(testNS))
					c.base = saves[i].Copy()
					for _, o := range devs {
						if !o.stopped {
							o.reconnects(c.base)
						}
					}
				default:
					if !d.stopped {
						d.flush()
						d.apply()
						say("%s syncs, hub at %d", d.name, c.base.Head(testNS))
					}
				}
			}
			for _, d := range devs {
				if d.stopped {
					d.on(c.base)
				}
			}
			for range 7 {
				for _, d := range devs {
					d.rescan()
					d.flush()
					d.apply()
				}
			}
			trees := make([]map[string]string, len(devs))
			all := map[string]bool{}
			for i, d := range devs {
				trees[i] = map[string]string{}
				_ = filepath.WalkDir(d.root, func(p string, en os.DirEntry, err error) error {
					if err == nil && en.Type().IsRegular() && !strings.HasSuffix(p, "-shm") {
						b, _ := os.ReadFile(p)
						if len(b) == 0 && strings.HasSuffix(p, "-wal") {
							return nil
						}
						rel, _ := filepath.Rel(d.root, p)
						trees[i][filepath.ToSlash(rel)] = string(b)
						all[string(b)] = true
					}
					return nil
				})
				for text := range d.keptTexts() {
					all[text] = true
				}
			}
			bad := false
			fail := func(f string, a ...any) { bad = true; t.Errorf(f, a...) }
			for i := range devs[1:] {
				if a, b := fmt.Sprint(shortTree(trees[0])), fmt.Sprint(shortTree(trees[i+1])); a != b {
					fail("DIFFERENT: %s has %s\n and %s has %s", devs[0].name, a, devs[i+1].name, b)
				}
			}
			for _, d := range devs {
				if w := d.halves(); len(w) > 0 {
					fail("STUCK: %s waits for %v", d.name, w)
				}
				d.noMixture()
			}
			for text, at := range alive {
				if !all[text] {
					fail("LOST: %.40q, written by %s", text, at)
				}
			}
			if bad {
				t.Log(strings.Join(story, "\n"))
				t.Log(c.hubPair())
			}
		})
	}
}

func shortTree(m map[string]string) (out []string) {
	for p, text := range m {
		if strings.HasPrefix(text, dbHeader) {
			text = "db " + rowsOf(text)
		}
		out = append(out, p+"="+strings.ReplaceAll(text, "\n", " "))
	}
	slices.Sort(out)
	return out
}

// The hub's storage goes back twice within an hour, as when the owner tries one restore point after the other. Gamma sent its files again
// after the first time. After the second one the hub has them no more.
func TestTheHubGoesBackTwice(t *testing.T) {
	for _, higher := range []bool{false, true} {
		t.Run(fmt.Sprintf("past its number again %v", higher), func(t *testing.T) {
			c := newCluster(t)
			clk := fakes.NewClock(time.Now())
			b, g := c.device("Beta", contract.DeviceLaptop), c.device("Gamma", contract.DeviceLaptop, withClock(clk))
			b.puts(plan, "one")
			g.apply()
			save := c.base.Copy()
			clk.Advance(time.Second)
			g.puts("work/mine.txt", "of Gamma")
			clk.Advance(time.Second)
			g.puts(plan, "two")
			b.apply()
			b.mustRead(plan, "two")
			b.stop()
			back := func() {
				knew := c.base.Head(testNS)
				c.base = save.Copy()
				if higher {
					for i := 0; c.base.Head(testNS) <= knew+1; i++ {
						c.commitAs("dev_other", "Other", c.fileChange(fmt.Sprintf("work/late%d.txt", i), "late", contract.BaseAbsent()))
					}
				}
				g.reconnects(c.base)
				for range 3 {
					clk.Advance(2 * time.Minute)
					g.apply()
					g.rescan()
					g.flush()
				}
			}
			has := func(when string, must bool) {
				t.Helper()
				_, mine := c.entry("work/mine.txt")
				text := c.textOf(c.nowAt(plan).entry)
				t.Logf("%s: the hub has mine.txt %v and the plan %q; Gamma says %s", when, mine, text, g.report().State)
				if must && (!mine || text != "two") {
					t.Errorf("%s: what Gamma wrote is not at the hub", when)
				}
			}
			back()
			has("after the first time", true)
			back()
			has("after the second time", true)
			for range 4 {
				clk.Advance(time.Hour)
				g.apply()
				g.rescan()
				g.flush()
			}
			has("four hours later", true)
			g.restart()
			for range 2 {
				g.apply()
				g.rescan()
				g.flush()
			}
			has("after a restart", true)
			n := c.device("Neu", contract.DeviceLaptop)
			n.apply()
			text, _ := n.read(plan)
			t.Logf("a new computer has mine.txt %v and the plan %q", n.exists("work/mine.txt"), text)
		})
	}
}

// A hub that went back shows a file again that was deleted. The delete goes up once more (D-1701): a computer that was off loses the file
// too, and what it wrote since stays.
func TestTheHubForgotADelete(t *testing.T) {
	const p = "work/1.txt"
	for _, tc := range []struct{ name, late, want string }{
		{"the other one only slept", "", ""},
		{"the other one wrote it meanwhile", "two of Gamma", "two of Gamma"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			a, b, g := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop), c.device("Gamma", contract.DeviceLaptop)
			a.puts(p, "one")
			b.apply()
			g.apply()
			g.mustRead(p, "one")
			g.stop()
			save := c.base.Copy()
			a.remove(p)
			a.flush()
			b.apply()
			if b.exists(p) {
				t.Fatal("the delete did not come to Beta")
			}
			if tc.late != "" {
				g.write(p, tc.late)
			}
			c.base = save
			a.reconnects(c.base)
			b.reconnects(c.base)
			c.round(a, b)
			if en := c.nowAt(p).entry; en != nil {
				t.Errorf("the hub still shows %q", c.textOf(en))
			}
			g.on(c.base)
			c.round(a, b, g)
			for _, d := range []*device{a, b, g} {
				if got, _ := d.read(p); got != tc.want {
					t.Errorf("%s has %q, want %q", d.name, got, tc.want)
				}
			}
		})
	}
}

// Gamma deleted the database and made a new one without a -wal. Its hub, which went back, shows a pair that the delete had not seen: the new
// one goes up over it, and its -wal alone keeps nobody waiting.
func TestANewDatabaseAgainstAnOlderPair(t *testing.T) {
	c := newCluster(t)
	b := c.device("Beta", contract.DeviceLaptop)
	g := c.device("Gamma", contract.DeviceLaptop, withClock(skewed{contract.SystemClock, 5 * time.Second})) // its delete has the later stamp in every run
	b.putDB(shopDB, "1", "2")
	b.flush()
	g.apply()
	g.holdsDB(shopDB, "1", "2")
	save := c.base.Copy()
	g.stop()
	b.putDB(shopDB, "3", "4")
	b.flush()
	later := c.base.Copy()
	c.base = save
	g.tick()
	g.on(c.base)
	g.remove(shopWal)
	g.remove(shopDB)
	g.flush()
	g.stop()
	g.putDB(shopDB, "5", "")
	c.base = later
	g.on(c.base)
	b.reconnects(c.base)
	c.round(b, g)
	for _, d := range []*device{b, g} {
		if w := d.halves(); len(w) > 0 {
			t.Errorf("%s waits for %q", d.name, w)
		}
		d.holdsDB(shopDB, "5", "")
		t.Log(d.dbSays())
	}
	if b.keptTexts()[walText("3", "4")] == 0 && len(b.conflictCopies("shop", "app.db")) == 0 {
		t.Error("the rows of Beta are nowhere")
	}
}

// round has all devices look and send until each has what the others have.
func (c *cluster) round(devs ...*device) {
	for range 4 {
		for _, d := range devs {
			d.rescan()
			d.flush()
			d.apply()
		}
	}
}

// secondTry is a hub at which something happens once, right before the next commit after one that took the -wal of the database away and was refused.
type secondTry struct {
	contract.Storage
	refused bool
	before  func()
}

func (s *secondTry) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	if s.refused && s.before != nil {
		s.before()
		s.before = nil
	}
	res, err := s.Storage.Commit(ctx, ns, req)
	s.refused = s.refused || s.before != nil && contract.IsCode(err, contract.CodeConflict) &&
		slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Op == contract.OpDelete && c.Path == shopWal })
	return res, err
}

// The hub went back to nothing. Alpha sends its new database, which has no -wal, and the delete of the -wal of before. Between its two tries
// the pair of Gamma comes, whose clock is a year behind: nobody saw the database of the other, so both stay, and nobody waits.
func TestAPairComesBetweenTwoTries(t *testing.T) {
	for _, off := range []bool{false, true} {
		t.Run(fmt.Sprintf("Alpha was off %v", off), func(t *testing.T) {
			c := newCluster(t)
			hub := &secondTry{}
			a := c.device("Alpha", contract.DeviceLaptop, func(cfg *deviceConfig) {
				cfg.storage = func(_ *device, s contract.Storage) contract.Storage { hub.Storage = s; return hub }
			})
			b := c.device("Beta", contract.DeviceLaptop)
			g := c.device("Gamma", contract.DeviceLaptop, withClock(skewed{contract.SystemClock, -aYear}))
			nothing := c.base.Copy()
			b.stop()
			g.stop()
			a.putDB(shopDB, "1", "2")
			a.flush()
			if off {
				a.stop()
			}
			a.putDB(shopDB, "3", "")
			g.putDB(shopDB, "5", "6")

			c.base = nothing
			came := false
			hub.before = func() {
				g.on(c.base)
				g.flush()
				came = c.nowAt(shopWal).entry != nil
			}
			if off {
				a.on(c.base)
			} else {
				a.reconnects(c.base)
			}
			a.flush()
			if !came {
				t.Fatal("the pair of Gamma did not come in between")
			}
			b.on(c.base)
			c.round(a, b, g)
			t.Log(c.hubPair())
			all := map[string]bool{}
			for _, d := range []*device{a, b, g} {
				t.Log(d.dbSays())
				if w := d.halves(); len(w) > 0 {
					t.Errorf("STUCK: %s waits for %v", d.name, w)
				}
				d.noMixture()
				d.holdsDB(shopDB, "5", "6")
				for _, p := range d.conflictCopies("shop", "app.db") {
					text, _ := d.read("shop/" + p)
					all[text] = true
				}
				for text := range d.keptTexts() {
					all[text] = true
				}
			}
			if !all[dbText("3")] {
				t.Error("LOST: the database of Alpha is nowhere")
			}
		})
	}
}
