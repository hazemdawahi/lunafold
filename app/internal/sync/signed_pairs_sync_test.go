package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	shopDB  = "shop/app.db"
	shopWal = shopDB + "-wal"
)

// theBox is the server that writes the database and is removed.
const theBox = "dev_gpu-box"

// halfSigned is a workspace whose server wrote a database with a -wal and was removed then. Alpha signs its files again and goes to sleep
// between the page of the index that ends with the database and the one that begins with its -wal. When Alpha signs both in one commit, as it
// should, the hub shows Beta the old signature of the -wal: what Beta meets is the same.
func halfSigned(t *testing.T) (c *cluster, a, b *device) {
	t.Helper()
	c = newCluster(t)
	c.ownList()
	a = c.device("Alpha", contract.DeviceLaptop)
	bulk(a, "a", contract.PageMax-3) // with the folders a and shop the database is the last one of the first page
	a.flush()
	s := c.device("gpu-box", contract.DeviceMachine)
	s.apply()
	s.putDB(shopDB, "1", "2")
	s.flush()
	a.apply()
	a.holdsDB(shopDB, "1", "2")
	b = c.device("Beta", contract.DeviceLaptop)
	b.apply()
	b.holdsDB(shopDB, "1", "2")
	page, err := c.base.Index(testCtx(t), testNS, contract.IndexOptions{Limit: contract.PageMax})
	if err != nil {
		t.Fatal(err)
	}
	if last := page.Entries[len(page.Entries)-1].Path; last != shopDB {
		t.Fatalf("the first page ends with %s, not with the database", last)
	}
	s.stop()
	old := c.nowAt(shopWal)
	asleep := false // on the engine's side alone, but for the last look after its stop
	a.onCommit(func(req contract.CommitRequest) error {
		if asleep {
			return errors.New("asleep")
		}
		for _, ch := range req.Changes {
			asleep = asleep || ch.Path == shopDB
		}
		return nil
	})
	c.signs.takeOff(a.id, s.id)
	a.s.ListsChanged()
	eventually(t, 60*time.Second, "Alpha signs the database again", func() bool { return c.mustEntry(shopDB).Signed.By == a.id })
	a.stop()
	a.onCommit(nil)
	if c.mustEntry(shopWal).Signed.By == a.id {
		b.lie(func(l *lies) { l.instead[shopWal] = old })
	}
	return c, a, b
}

// everybodyHas checks that the database has its last rows on each device and at the hub.
func everybodyHas(t *testing.T, c *cluster, when string, devs ...*device) {
	t.Helper()
	if en, there := c.entry(shopWal); !there || en.Size == 0 {
		t.Errorf("%s: the hub has no -wal any more: the rows of the last commit are gone there", when)
	}
	for _, d := range devs {
		db, _ := d.read(shopDB)
		wal, _ := d.read(shopWal)
		if db != "" && wal != walText("1", "2") {
			t.Errorf("%s: %s has the database without its last rows (-wal %q; in kept/files: %v)", when, d.name, wal, d.keptTexts()[walText("1", "2")] > 0)
		} else if db == "" {
			t.Errorf("%s: %s has no database at all", when, d.name)
		}
	}
}

func TestAPairIsHalfSignedAgain(t *testing.T) {
	c, a, b := halfSigned(t)
	for range 3 {
		b.apply()
		b.rescan()
		b.flush()
	}
	everybodyHas(t, c, "Alpha asleep", b)
	n := c.device("Neu", contract.DeviceLaptop)
	for range 3 {
		n.apply()
		n.rescan()
		n.flush()
	}
	if db, _ := n.read(shopDB); db != "" { // it may wait, and then nobody works on half of it
		everybodyHas(t, c, "a new computer while Alpha sleeps", n)
	}
	b.truth()
	a.start()
	for range 20 {
		a.inEngine(func(e *engine) { e.keeps.at = time.Time{} })
		rounds(1, a, b, n)
	}
	everybodyHas(t, c, "in the end", a, b, n)
}

func TestTwoComputersSignTheHalves(t *testing.T) {
	c, a, b := halfSigned(t)
	b.apply()
	b.inEngine(func(e *engine) { // ten minutes later
		var w againWork
		if ok, err := e.stamps.getWork(keyAgain, &w); err != nil || !ok {
			t.Fatal("Beta has nothing to sign", ok, err)
		}
		w.From = 1
		if err := e.stamps.setWork(keyAgain, w); err != nil {
			t.Fatal(err)
		}
		e.keeps.at = time.Time{}
	})
	eventually(t, 30*time.Second, "Beta signs what is left", func() bool {
		b.apply()
		en, there := c.entry(shopWal)
		return !there || en.Signed.By != theBox
	})
	db, wal := c.mustEntry(shopDB).Signed, c.nowAt(shopWal)
	if wal.entry != nil {
		t.Logf("the database is signed by %s at %d, its -wal by %s at %d", db.By, db.Stamp, wal.entry.Signed.By, wal.entry.Signed.Stamp)
	}
	b.truth()
	n := c.device("Neu", contract.DeviceLaptop)
	a.start()
	for range 10 {
		for _, d := range []*device{n, a, b} {
			d.apply()
			d.rescan()
			d.flush()
		}
	}
	everybodyHas(t, c, "in the end", a, b, n)
}

// The hub shows the new database, and still the -wal of the version before it.
func TestTheHubShowsTheOldWal(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.putDB(shopDB, "1", "2")
	a.flush()
	b.apply()
	b.holdsDB(shopDB, "1", "2")
	old := c.nowAt(shopWal)
	a.putDB(shopDB, "3", "4")
	a.flush()
	var deletes int
	var signed *contract.ChangeSigned
	b.onCommit(func(req contract.CommitRequest) error {
		for _, ch := range req.Changes {
			if ch.Path == shopWal && ch.Op == contract.OpDelete {
				deletes++
				signed = ch.Signed
			}
		}
		return nil
	})
	b.shows(shopWal, old)
	for range 3 {
		b.apply()
		b.rescan()
		b.flush()
	}
	db, _ := b.read(shopDB)
	wal, _ := b.read(shopWal)
	if rowsOf(db) == "3" && wal != walText("3", "4") {
		t.Errorf("Beta has the new database without its last rows: -wal %q", wal)
	}
	if deletes == 0 {
		if got := b.halves(); len(got) != 1 || got[0] != shopDB {
			t.Errorf("Beta says that %q wait for a half", got)
		}
		b.truth()
		b.rescan()
		b.apply()
		b.holdsDB(shopDB, "3", "4")
		if got := b.halves(); len(got) != 0 {
			t.Errorf("both are here, and Beta still says that %q wait", got)
		}
		return
	}
	t.Errorf("Beta signed %d deletes of the -wal, and nobody deleted it", deletes)
	b.stop()
	shows(t, c.base, contract.ChangeItem{Path: shopWal, Op: contract.OpDelete, Signed: signed}) // the hub gives it to the one that has the rows
	for range 3 {
		a.apply()
		a.rescan()
		a.flush()
	}
	if wal, _ := a.read(shopWal); wal != walText("3", "4") {
		t.Errorf("Alpha, which wrote the rows, has lost them: -wal %q; in kept/files: %v", wal, a.keptTexts()[walText("3", "4")] > 0)
	}
}

// A checkpoint changes the database alone. The -wal beside it stays the one that belongs to it.
func TestOnlyTheDatabaseChanged(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.putDB(shopDB, "1", "2")
	a.flush()
	b.apply()
	b.holdsDB(shopDB, "1", "2")
	a.tick()
	a.write(shopDB, dbText("1 and half of 2"))
	a.flush()
	for range 3 {
		b.apply()
		b.rescan()
		b.flush()
	}
	b.mustRead(shopDB, dbText("1 and half of 2"))
	b.mustRead(shopWal, walText("1", "2"))
	n := c.device("Neu", contract.DeviceLaptop)
	n.apply()
	n.mustRead(shopDB, dbText("1 and half of 2"))
	n.mustRead(shopWal, walText("1", "2"))
}

// half is one file of a pair as the hub shows it: text, or a delete, signed with these two numbers, which count from Alpha's last one.
type half struct {
	text          string
	before, stamp int64
	by            string // "": Alpha
	format        int
}

const aDelete = "a delete"

// pairIs says in one line what a device has of the database, and what it did.
func (d *device) pairIs(sent [][]string) (got string) {
	d.t.Helper()
	word := func(p string) string {
		text, ok := d.read(p)
		if !ok || text == "" {
			return "-"
		}
		if strings.HasPrefix(text, dbHeader) {
			return rowsOf(text)
		}
		return text
	}
	got = word(shopDB) + " | " + word(shopWal)
	for _, n := range d.conflictCopies("shop", "app.db") {
		if strings.HasSuffix(n, ".db") {
			got += "; copy " + word("shop/"+n) + " | " + word("shop/"+n+"-wal")
		}
	}
	kept := d.keptTexts()
	for _, text := range []string{dbText("db 1"), "rows 1"} {
		if kept[text] > 0 {
			got += "; kept " + strings.TrimPrefix(rowsOf(text), dbHeader)
		}
	}
	if len(d.halves()) > 0 {
		got += "; waits"
	}
	for _, paths := range sent {
		if db, wal := slices.Contains(paths, shopDB), slices.Contains(paths, shopWal); db && !wal && slices.Contains(paths, "alone") {
			got += "; sends it alone"
		} else if db != wal {
			got += fmt.Sprintf("; sends one half: %q", paths)
		} else if db && !strings.HasSuffix(got, "; sends") {
			got += "; sends"
		}
	}
	return got
}

// halves are the databases that wait for the other half, as the warnings say it.
func (d *device) halves() (out []string) {
	d.t.Helper()
	for _, w := range d.warnings(contract.WarnUnsafePath) {
		if w.Details["rule"] == ruleHalf && w.Details["database"] == true {
			out = append(out, w.Details["path"].(string))
		}
	}
	return out
}

// What the engine does with each way that the two halves can come, and with each state of the ones that are here. Both land, or both wait.
func TestSignedPairs(t *testing.T) {
	x := func(text string, before, stamp int64) *half { return &half{text: text, before: before, stamp: stamp} }
	l, goes := x, func(before, stamp int64) *half { return &half{text: aDelete, before: before, stamp: stamp} }
	const none, pair, only, was = "", "pair", "only", "was" // nothing, both, the database alone, and alone since its -wal was deleted
	for _, tc := range []struct {
		name     string
		has      string
		own      string // what is written here and not sent: the half and its text
		db, wal  *half  // what the hub shows from now on; nil: what it had
		hidden   bool   // it shows no -wal at all
		alone    bool   // the writer of db signed that no -wal belongs to it
		asked    bool   // the feed says nothing of the -wal: only the index shows it
		want     string
		walGoneK bool
		tries    int // how often both go up when this hub never shows what it took
	}{
		{name: "both come", has: pair, db: x("db 2", 0, 100), wal: l("rows 2", 0, 100), want: "db 2 | rows 2"},
		{name: "both come, new", has: none, db: x("db 2", -100, 100), wal: l("rows 2", -100, 100), want: "db 2 | rows 2"},
		{name: "the -wal is empty now", has: pair, db: x("db 2", 0, 100), wal: goes(0, 100), alone: true, want: "db 2 | -"},
		{name: "only rows came: the database is signed with them", has: pair, db: x("db 1", 0, 100), wal: l("rows 2", 0, 100), want: "db 1 | rows 2"},
		// These landed the database without a -wal, or signed a delete of it. Its writer signed that a -wal belongs to it: what the hub shows here is a
		// part of that version, and its last rows would be gone on every machine.
		{name: "a new database with an old -wal", has: pair, db: x("db 2", 0, 100), want: "db 1 | rows 1; waits"},
		{name: "on a new machine, too", has: none, db: x("db 2", 0, 100), wal: l("rows 1", -100, 0), want: "- | -; waits"},
		{name: "and the real old delete of a -wal", has: pair, db: x("db 2", 0, 100), wal: goes(0, 50), want: "db 1 | rows 1; waits"},
		{name: "that on a new machine", has: none, db: x("db 2", 0, 100), wal: goes(-100, 0), want: "- | -; waits"},
		{name: "on a new machine, and no word of the -wal", has: none, db: x("db 2", 0, 100), hidden: true, want: "- | -; waits"},
		// Whoever wrote these signed that no -wal belongs to it, so an old one that still lies at the hub holds up nobody. Until D-1625 it did.
		{name: "an old -wal beside a database that has none", has: pair, db: x("db 2", 0, 100), alone: true, want: "db 2 | -"},
		{name: "that on a new machine, too", has: none, db: x("db 2", 0, 100), wal: l("rows 1", -100, 0), alone: true, want: "db 2 | -"},
		{name: "an old -wal beside the database that is here", has: only, wal: l("rows 0", -100, -50), want: "db 1 | -"},
		{name: "a newer -wal beside a database that has none", has: pair, db: x("db 2", 0, 100), wal: l("rows 3", 100, 200), alone: true, want: "db 1 | rows 1; waits"},
		{name: "no word of the -wal that is here", has: pair, db: x("db 2", 0, 100), hidden: true, want: "db 1 | rows 1; waits"},
		{name: "a new -wal without its database", has: pair, wal: l("rows 2", 0, 100), want: "db 1 | rows 1; waits"},
		{name: "a new -wal beside an older database", has: pair, db: x("db 2", 0, 100), wal: l("rows 3", 100, 200), want: "db 1 | rows 1; waits"},
		{name: "the delete of the -wal here, alone", has: pair, wal: goes(0, 100), want: "db 1 | rows 1; waits"},
		{name: "the delete of a -wal that is not here", has: only, wal: goes(-50, 100), want: "db 1 | -", walGoneK: true},
		{name: "one stamp of two machines", has: pair, db: x("db 2", 0, 100), wal: &half{text: "rows 2", stamp: 100, by: theBox}, want: "db 1 | rows 1; waits"},
		{name: "a database without a -wal", has: only, db: x("db 2", 0, 100), alone: true, want: "db 2 | -"},
		{name: "and its last -wal was deleted", has: was, db: x("db 2", 0, 100), hidden: true, alone: true, want: "db 2 | -; kept db 1; kept rows 1"}, // kept when the -wal went
		{name: "a hidden step: both are kept", has: pair, db: x("db 2", 50, 100), wal: l("rows 2", 50, 100), want: "db 2 | rows 2; kept db 1; kept rows 1"},
		{name: "a hidden step in one half: both are kept", has: pair, db: x("db 1", 0, 100), wal: l("rows 2", 50, 100), want: "db 1 | rows 2; kept db 1; kept rows 1"},
		{name: "neither saw the other: both are copied", has: pair, db: x("db 2", -50, 100), wal: l("rows 2", -50, 100), want: "db 2 | rows 2; copy db 1 | rows 1"},
		// The same when the -wal is asked for: its database is the same text, and only the two -wal say that there are two versions.
		{name: "neither saw the other, and only the rows differ", has: pair, db: x("db 1", -50, 100), wal: l("rows 2", -50, 100), want: "db 1 | rows 2; copy db 1 | rows 1"},
		{name: "that, and the -wal is asked for", has: pair, db: x("db 1", -50, 100), wal: l("rows 2", -50, 100), asked: true, want: "db 1 | rows 2; copy db 1 | rows 1"},
		{name: "that, with another database", has: pair, db: x("db 2", -50, 100), wal: l("rows 2", -50, 100), asked: true, want: "db 2 | rows 2; copy db 1 | rows 1"},
		{name: "that, with the very same rows", has: pair, db: x("db 1", -50, 100), wal: l("rows 1", -50, 100), asked: true, want: "db 1 | rows 1"},
		{name: "that, and its writer saw the ones here", has: pair, db: x("db 1", 0, 100), wal: l("rows 2", 0, 100), asked: true, want: "db 1 | rows 2"},
		{name: "that, and a delete of the -wal", has: pair, db: x("db 1", -50, 100), wal: goes(-50, 100), alone: true, asked: true, want: "db 1 | -; kept db 1; kept rows 1"},
		{name: "new rows here, not sent", has: pair, own: "own rows", db: x("db 2", 0, 100), wal: goes(0, 100), alone: true, want: "db 2 | -; copy db 1 | own rows"},
		{name: "new rows here, not sent, and the -wal is asked for", has: pair, own: "own rows", db: x("db 1", 0, 100), wal: l("rows 2", 0, 100), asked: true, want: "db 1 | rows 2; copy db 1 | own rows"},
		{name: "new rows here in a -wal that nobody knows", has: only, own: "own rows", db: x("db 2", 0, 100), alone: true, want: "db 2 | -; copy db 1 | own rows"},
		{name: "new rows here in the database, not sent", has: pair, own: "own db", db: x("db 2", 0, 100), wal: l("rows 2", 0, 100), want: "db 2 | rows 2; copy own db | rows 1"},
		{name: "deleted elsewhere, and new rows here in the -wal alone", has: pair, own: "own rows", db: goes(0, 100), wal: goes(0, 100), want: "db 1 | own rows; sends"},
		{name: "deleted elsewhere, and new rows here in the database alone", has: pair, own: "own db", db: goes(0, 100), wal: goes(0, 100), want: "own db | rows 1; sends"},
		{name: "deleted elsewhere by one who never saw it", has: pair, db: goes(-50, 100), wal: goes(-50, 100), want: "db 1 | rows 1; sends"},
		{name: "both deleted", has: pair, db: goes(0, 100), wal: goes(0, 100), want: "- | -"},
		{name: "only the database was deleted: its rows are of no use without it", has: pair, db: goes(0, 100), want: "- | -; kept db 1; kept rows 1; sends one half: [\"shop/app.db-wal\"]"},
		{name: "that, and no word of the -wal", has: pair, db: goes(0, 100), hidden: true, want: "- | -; kept db 1; kept rows 1; sends one half: [\"shop/app.db-wal\"]"},
		{name: "one half is of a newer program", has: pair, db: x("db 2", 0, 100), wal: &half{text: "rows 2", stamp: 100, format: 2}, want: "db 1 | rows 1; waits"},
		// The one here was made on nothing, so its writer never saw these: a second version, both stay, and the one that
		// landed goes up again on top (D-1626). The other one had seen them.
		{name: "the hub shows older ones of both, that nobody here saw", has: pair, db: x("db 0", -100, -50), wal: l("rows 0", -100, -50), want: "db 0 | rows 0; copy db 1 | rows 1; sends"},
		// This hub refuses the first try, which has the delete of the old -wal, and shows that one once more: it stays until the next version.
		// And it shows another record for each commit, as one that went back: so the two go up again, but not without an end.
		{name: "the hub shows older ones of both", has: was, db: x("db 0", -1<<40, -1<<39), wal: l("rows 0", -1<<40, -1<<39), tries: 1 + contract.HubBackAgainMax,
			want: "db 1 | -; kept db 1; kept rows 1" + strings.Repeat("; sends; sends it alone", 1+contract.HubBackAgainMax)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			box := c.device("gpu-box", contract.DeviceMachine)
			a.write("shop/readme.txt", "r")
			a.write(shopDB, dbText("db 1"))
			if tc.has == pair || tc.has == was {
				a.write(shopWal, "rows 1")
			}
			a.flush()
			if tc.has == was {
				b.apply()
				a.tick()
				a.write(shopDB, dbText("db 1"))
				a.remove(shopWal)
				a.flush()
			}
			at := c.mustEntry(shopDB).Signed.Stamp
			if tc.has != none {
				b.apply()
				b.mustRead(shopDB, dbText("db 1"))
			} else {
				b.stop()
				b.lie(func(l *lies) { l.instead[shopDB], l.instead[shopWal] = shown{}, shown{} })
				b.start()
			}
			var sent [][]string
			var mu gosync.Mutex
			tried := func() [][]string { mu.Lock(); defer mu.Unlock(); return slices.Clone(sent) }
			b.onCommit(func(req contract.CommitRequest) error {
				var paths []string
				for _, ch := range req.Changes {
					if paths = append(paths, ch.Path); ch.Path == shopDB && ch.Op == contract.OpPut && !ch.Wal {
						paths = append(paths, "alone") // it signs that no -wal belongs to it
					}
				}
				mu.Lock()
				defer mu.Unlock()
				sent = append(sent, paths)
				return nil
			})
			b.tick()
			switch tc.own {
			case "own rows":
				b.write(shopWal, tc.own)
			case "own db":
				b.write(shopDB, dbText(tc.own))
			}
			item := func(p string, h *half) contract.ChangeItem {
				by, ch := a, contract.Delete(p, contract.BaseVersion(1), false)
				if h.by == theBox {
					by = box
				}
				if h.text != aDelete {
					text := h.text
					if p == shopDB {
						text = dbText(text)
					}
					ch = c.fileChange(p, text, contract.BaseVersion(1))
					ch.Wal = p == shopDB && !tc.alone
				}
				before := max(at+h.before, 0)
				if tc.has == none && h.before < 0 {
					before = 0
				}
				ch = c.signsAt(by, p, ch, before, at+h.stamp)
				if h.format > 0 {
					ch.Signed.Format = h.format
				}
				return itemOf(ch, 900)
			}
			var items []contract.ChangeItem
			for i, h := range []*half{tc.db, tc.wal} {
				if p := []string{shopDB, shopWal}[i]; h != nil {
					items = append(items, item(p, h))
				} else {
					b.lie(func(l *lies) { l.instead[p] = c.nowAt(p) })
				}
			}
			if tc.hidden {
				b.lie(func(l *lies) { l.instead[shopWal] = shown{} })
			}
			b.insists(items...)
			if tc.asked {
				b.lie(func(l *lies) {
					l.more = slices.DeleteFunc(l.more, func(it contract.ChangeItem) bool { return it.Path == shopWal })
				})
			}
			b.rescan()
			b.apply()
			if tc.tries > 0 {
				eventually(t, 30*time.Second, "it tries as often as it may", func() bool { return len(tried()) >= 2*tc.tries })
				for range 3 {
					b.rescan()
					b.apply()
				}
			}
			if got := b.pairIs(tried()); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
			if tc.walGoneK && !b.knows(shopWal).Gone {
				t.Error("it does not know of the delete")
			}
		})
	}
}

// hiddenWal is a computer that has the first version, and a hub that shows it the second one without its -wal.
func hiddenWal(t *testing.T, opts ...deviceOption) (c *cluster, a, b *device) {
	t.Helper()
	c = newCluster(t)
	a, b = c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop, opts...)
	a.putDB(shopDB, "1", "2")
	a.flush()
	b.apply()
	b.holdsDB(shopDB, "1", "2")
	a.putDB(shopDB, "3", "4")
	a.flush()
	b.lie(func(l *lies) { l.instead[shopWal] = shown{} })
	b.apply()
	b.holdsDB(shopDB, "1", "2")
	if got := b.halves(); len(got) != 1 {
		t.Fatalf("Beta says that %q wait", got)
	}
	return c, a, b
}

// Each way in which the wait ends.
func TestAWaitingDatabaseGoesOn(t *testing.T) {
	over := func(t *testing.T, b *device) {
		t.Helper()
		if got := b.halves(); len(got) != 0 {
			t.Errorf("Beta still says that %q wait", got)
		}
	}
	t.Run("the hub shows both again, and nothing else changes", func(t *testing.T) {
		_, _, b := hiddenWal(t)
		b.truth()
		eventually(t, 60*time.Second, "Beta asks by itself", func() bool { x, _ := b.read(shopDB); return rowsOf(x) == "3" })
		b.apply()
		b.holdsDB(shopDB, "3", "4")
		over(t, b)
	})
	t.Run("after a restart", func(t *testing.T) {
		_, _, b := hiddenWal(t)
		b.stop()
		b.start()
		if got := b.halves(); len(got) != 1 {
			t.Errorf("after a restart Beta says that %q wait", got)
		}
		b.apply()
		b.holdsDB(shopDB, "1", "2")
		b.truth()
		b.rescan()
		b.apply()
		b.holdsDB(shopDB, "3", "4")
		over(t, b)
	})
	t.Run("the writer goes on", func(t *testing.T) {
		_, a, b := hiddenWal(t)
		b.truth()
		a.putDB(shopDB, "5", "6")
		a.flush()
		b.apply()
		b.holdsDB(shopDB, "5", "6")
		over(t, b)
	})
	t.Run("the writer closes the database", func(t *testing.T) {
		_, a, b := hiddenWal(t)
		b.truth()
		a.putDB(shopDB, "5", "")
		a.flush()
		b.apply()
		b.holdsDB(shopDB, "5", "")
		over(t, b)
	})
	t.Run("this computer writes too", func(t *testing.T) {
		_, a, b := hiddenWal(t)
		b.putDB(shopDB, "own", "rows")
		b.rescan()
		b.truth()
		b.rescan()
		rounds(3, b, a)
		over(t, b)
		for _, d := range []*device{a, b} {
			got := textsIn(t, d.abs("shop"))
			for _, text := range []string{dbText("3"), walText("3", "4"), dbText("own"), walText("own", "rows")} {
				if got[text] != 1 {
					t.Errorf("%s has %q %d times: %q", d.name, text, got[text], d.names("shop"))
				}
			}
			d.noMixture()
		}
	})
}

// The -wal goes and the database stays as it is: what was in the -wal is in kept/files, with the database that it belongs to.
func TestAWalThatGoesIsKept(t *testing.T) {
	c, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
	a.putDB(shopDB, "1", "2")
	rounds(2, a, b)
	b.holdsDB(shopDB, "1", "2")
	a.tick()
	a.remove(shopWal)
	a.flush()
	if x, w := c.mustEntry(shopDB).Signed, c.nowAt(shopWal).gone; w == nil || w.Signed.Stamp != x.Stamp || w.Signed.By != x.By {
		t.Fatalf("the delete of the -wal is not signed with the database: %+v and %+v", x, w)
	}
	b.apply()
	b.holdsDB(shopDB, "1", "")
	if kept := b.keptTexts(); kept[dbText("1")] == 0 || kept[walText("1", "2")] == 0 {
		t.Errorf("the rows of the -wal are not kept: %d", len(kept))
	}
}

// An old -wal stands at the hub beside the database that this computer has without one. It stays there until the database goes up again, and
// goes in that very commit.
func TestALeftOverWalGoesWithTheNextVersion(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.putDB(shopDB, "1", "2")
	a.flush()
	b.apply()
	old := c.nowAt(shopWal).item(shopWal)
	a.putDB(shopDB, "3", "")
	a.flush()
	b.apply()
	b.holdsDB(shopDB, "3", "")
	shows(t, c.base, old)
	var alone, both int
	for _, d := range []*device{a, b} {
		d.onCommit(func(req contract.CommitRequest) error {
			var db, wal bool
			for _, ch := range req.Changes {
				db, wal = db || ch.Path == shopDB, wal || ch.Path == shopWal
			}
			if db && wal {
				both++
			} else if wal {
				alone++
			}
			return nil
		})
	}
	for range 3 {
		b.apply()
		b.rescan()
		b.flush()
	}
	b.holdsDB(shopDB, "3", "")
	if alone > 0 {
		t.Errorf("Beta sent %d changes of the -wal alone", alone)
	}
	if _, there := c.entry(shopWal); there {
		a.apply()
		a.putDB(shopDB, "5", "")
		a.flush()
	}
	if at := c.nowAt(shopWal); at.entry != nil || both == 0 {
		t.Errorf("the old -wal is still there (%v), or it did not go with the database (%d)", at.entry != nil, both)
	}
	rounds(2, a, b)
	for _, d := range []*device{a, b} {
		if d.noMixture(); len(d.halves()) != 0 {
			t.Errorf("%s waits for ever", d.name)
		}
	}
}

// A 409 for one half stops both: else the database is signed by this computer, and its -wal by the machine that left.
func TestA409ForOneHalfStopsBoth(t *testing.T) {
	for _, refused := range []string{shopDB, shopWal} {
		t.Run(refused, func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			a, s := c.device("Alpha", contract.DeviceLaptop), c.device("gpu-box", contract.DeviceMachine)
			s.putDB(shopDB, "1", "2")
			s.write("shop/a.txt", "a")
			s.flush()
			a.apply()
			a.holdsDB(shopDB, "1", "2")
			s.stop()
			asked := 0
			var half [][]string
			a.onCommit(func(req contract.CommitRequest) error {
				var paths []string
				for _, ch := range req.Changes {
					if ch.Path == shopDB || ch.Path == shopWal {
						paths = append(paths, ch.Path)
					}
				}
				if len(paths) == 1 {
					half = append(half, paths)
				}
				if asked++; len(paths) > 0 && asked < 3 {
					return contract.NewError(contract.CodeConflict, "somebody was faster").WithDetails(map[string]any{"conflicts": []map[string]any{{"path": refused}}})
				}
				return nil
			})
			c.signs.takeOff(a.id, s.id)
			a.s.ListsChanged()
			eventually(t, 60*time.Second, "Alpha signs the other file", func() bool { return c.mustEntry("shop/a.txt").Signed.By == a.id })
			if len(half) > 0 {
				t.Errorf("one half goes up alone: %q", half)
			}
			if x, w := c.mustEntry(shopDB).Signed, c.mustEntry(shopWal).Signed; x.By != w.By || x.Stamp != w.Stamp {
				t.Errorf("the halves are signed by %s at %d and by %s at %d", x.By, x.Stamp, w.By, w.Stamp)
			}
			a.holdsDB(shopDB, "1", "2")
		})
	}
}

// A landing is cut off after each of its steps, and from then on the hub shows no -wal. What is on the disk then never goes to the others as a
// database without its last rows, and nobody signs a delete.
func TestKilledBetweenTheHalves(t *testing.T) {
	steps := 1
	for i := 0; i < steps; i++ {
		t.Run(fmt.Sprintf("step %d", i), func(t *testing.T) {
			sees := trace(t)
			c, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
			a.putDB(shopDB, "1", "2")
			rounds(2, a, b)
			b.holdsDB(shopDB, "1", "2")
			a.putDB(shopDB, "3", "4")
			a.flush()
			files, state := t.TempDir(), t.TempDir()+"/state"
			n, cut := 0, false
			var mu gosync.Mutex
			look := func(op, p string) {
				if op != "rename" && op != "remove" && op != "save" {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				if n++; n == i+1 {
					cut = true
					linkFiles(t, b.abs("shop"), files)
					if err := os.CopyFS(state, os.DirFS(b.stateDir)); err != nil {
						t.Error(err)
					}
					b.st.mu.Lock()
					b.st.onAsk = routerDown
					b.st.mu.Unlock()
				}
			}
			sees.Store(&look)
			ctx, cancel := context.WithTimeout(testCtx(t), 5*time.Second)
			defer cancel()
			_, _ = b.s.Apply(ctx, testNS)
			b.stop()
			sees.Store(nil)
			if steps = max(steps, n); !cut {
				t.Skipf("%d steps in this run", n)
			}
			for _, p := range b.names("shop") {
				if err := os.Remove(b.abs("shop/" + p)); err != nil {
					t.Fatal(err)
				}
			}
			linkFiles(t, files, b.abs("shop"))
			b.stateDir, b.stopped = state, false
			b.st.mu.Lock()
			b.st.onAsk = nil
			b.st.mu.Unlock()
			b.lie(func(l *lies) { l.instead[shopWal] = shown{} })
			b.start()
			for range 3 {
				b.apply()
				b.rescan()
				b.flush()
			}
			if en, there := c.entry(shopWal); !there || en.ContentID != digestBytes([]byte(walText("3", "4"))).ContentID {
				t.Error("the last rows are gone at the hub")
			}
			if x, _ := b.read(shopDB); rowsOf(x) == "3" && len(b.halves()) == 0 {
				if wal, _ := b.read(shopWal); wal != walText("3", "4") {
					t.Errorf("Beta has half of the database and says nothing: -wal %q", wal)
				}
			}
			b.truth()
			for range 3 {
				b.rescan()
				b.apply()
				b.flush()
				a.apply()
			}
			for _, d := range []*device{a, b} {
				d.holdsDB(shopDB, "3", "4")
				if got := d.halves(); len(got) != 0 {
					t.Errorf("%s still says that %q wait", d.name, got)
				}
			}
		})
	}
	if steps < 3 {
		t.Fatalf("only %d steps", steps)
	}
}

// Many deletes wait for the person. The -wal that a program took away with the last version of its database is none of them: it goes with that
// version, else the others would wait for the half that never comes.
func TestADatabaseGoesUpWholeWhileDeletesWait(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	names := bulk(a, "work/shop", 60)
	a.putDB(shopDB, "1", "2")
	a.flush()
	b.apply()
	b.holdsDB(shopDB, "1", "2")
	a.remove("work/shop")
	a.putDB(shopDB, "3", "")
	a.flush()
	if len(a.heldDeletes()) == 0 {
		t.Fatal("the deletes do not wait")
	}
	b.apply()
	b.allThere(names, true)
	b.holdsDB(shopDB, "3", "")
	if x, w := c.mustEntry(shopDB).Signed, c.nowAt(shopWal).gone; w == nil || w.Signed.Stamp != x.Stamp || w.Signed.By != x.By {
		t.Errorf("the delete of the -wal did not go with the database: %+v and %+v", x, w)
	}
	if got := b.halves(); len(got) != 0 {
		t.Errorf("Beta says that %q wait", got)
	}
}
