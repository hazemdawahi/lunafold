package sync

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// What a hub can send that is not true, not the newest, or not all of it, and what real folders have afterwards (state.md §18.5, §18.15).
// In every story the text of a person is on the disk at the end.

// said is the last that a hub said of p.
func said(t *testing.T, hub *fakes.Storage, p string) (last contract.ChangeItem) {
	t.Helper()
	for _, rec := range hub.Records(testNS, 0) {
		for _, it := range rec.Items {
			if it.Path == p {
				last = it
			}
		}
	}
	if last.Path == "" {
		t.Fatalf("the hub never said a word of %s", p)
	}
	return last
}

// shows has a hub say these items now, whatever it had and whoever signed them.
func shows(t *testing.T, hub *fakes.Storage, items ...contract.ChangeItem) {
	t.Helper()
	hub.SetUnchecked(true)
	defer hub.SetUnchecked(false)
	for _, it := range items {
		_, err := hub.As("dev_hub", "Hub").Commit(testCtx(t), testNS,
			contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()), Changes: []contract.Change{again(it)}})
		if err != nil {
			t.Fatalf("the hub cannot show %s: %v", it.Path, err)
		}
	}
}

// textsIn are the files and links below a folder, by what is in them: how many there are of each.
func textsIn(t *testing.T, dir string) map[string]int {
	t.Helper()
	all := map[string]int{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil || e.IsDir():
			return err
		case e.Type()&fs.ModeSymlink != 0:
			to, err := os.Readlink(p)
			all["link to "+to]++
			return err
		}
		b, err := os.ReadFile(p)
		all[string(b)]++
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// keptIn is what is in d's kept/files.
func (d *device) keptIn() (all map[string]int) {
	d.t.Helper()
	d.inEngine(func(e *engine) { all = textsIn(d.t.(*testing.T), e.keptFiles.dir) })
	return all
}

func (d *device) wantTexts(dir string, want map[string]int) {
	d.t.Helper()
	if got := textsIn(d.t.(*testing.T), d.abs(dir)); !maps.Equal(got, want) {
		d.t.Errorf("%s has in %s %v, want %v; the names are %q", d.name, dir, got, want, d.names(dir))
	}
}

func rounds(n int, devs ...*device) {
	for range n {
		for _, d := range devs {
			d.flush()
			d.apply()
		}
	}
}

// bothWays runs a story with the feed, and with the index.
func bothWays(t *testing.T, story func(t *testing.T, index bool)) {
	t.Helper()
	for _, index := range []bool{false, true} {
		name := "feed"
		if index {
			name = "index"
		}
		t.Run(name, func(t *testing.T) { story(t, index) })
	}
}

// Who the hub says that sent a commit changes nothing: the signature says who wrote it.
func TestSignedInTheWriterIsTheOneThatSigned(t *testing.T) {
	c, a, b := two(t, map[string]string{"work/a.txt": "one"})
	other := c.base.Copy()
	a.write("work/a.txt", "two")
	a.flush()
	b.on(other)
	brings(t, c.base, other, "work/a.txt") // from dev_hub
	b.apply()
	b.mustRead("work/a.txt", "two")
	b.write("work/a.txt", "mine")
	a.write("work/a.txt", "three")
	a.flush()
	brings(t, c.base, other, "work/a.txt")
	b.apply()
	b.mustRead("work/a.txt", "three")
	b.wantTexts("work", map[string]int{"mine": 1, "three": 1})
}

// hiddenFrom gives each device only its own changes while do runs, and then the same hub with all of them, taken in the order of devs.
func hiddenFrom(t *testing.T, c *cluster, do func(), devs ...*device) {
	t.Helper()
	common := c.base.Copy()
	var hubs []*fakes.Storage
	for _, d := range devs {
		hubs = append(hubs, common.Copy())
		d.on(hubs[len(hubs)-1])
	}
	do()
	rounds(2, devs...)
	all := common.Copy()
	all.SetUnchecked(true)
	for _, h := range hubs {
		for _, rec := range h.Records(testNS, common.Head(testNS)) {
			for _, it := range rec.Items { // a hub has a folder or a file at a name
				if now, there := all.Entry(testNS, it.Path); there && it.Entry != nil && now.Kind != it.Entry.Kind {
					if _, err := all.As("dev_hub", "Hub").Commit(testCtx(t), testNS, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()),
						Changes: []contract.Change{contract.Delete(it.Path, contract.BaseAny(), now.Kind == contract.EntryDir)}}); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		relay(t, h, all, common.Head(testNS))
	}
	all.SetUnchecked(false)
	c.base = all
	for _, d := range devs {
		d.stop()
		d.st.Storage = all.As(d.id, d.name)
		d.lie(func(l *lies) { l.expired = true })
		d.start()
	}
	rounds(4, devs...)
}

// Each of two computers got only its own change, and later both: both texts are on both, and each copy is there once. A file that became
// a link or a folder is a delete and a new entry, so the other computer sees that a step was hidden: its own text is in its kept/files.
func TestSignedInNeitherSawTheOther(t *testing.T) {
	link := func(to string) func(d *device) {
		return func(d *device) { d.remove("work/a"); d.symlink("work/a", to) }
	}
	text := func(s string) func(d *device) { return func(d *device) { d.write("work/a", s) } }
	folder := func(d *device) { d.remove("work/a"); d.write("work/a/in.txt", "in a folder") }
	for _, tc := range []struct {
		name  string
		a, b  func(d *device)
		ofA   string
		ofB   string
		steps bool
	}{
		{"two texts", text("of Alpha"), text("of Beta"), "of Alpha", "of Beta", false},
		{"the same text", text("of both"), text("of both"), "of both", "of both", false},
		{"two links", link("alpha"), link("beta"), "link to alpha", "link to beta", true},
		{"a link and a text", link("alpha"), text("of Beta"), "link to alpha", "of Beta", true},
		{"a folder and a text", folder, text("of Beta"), "in a folder", "of Beta", true},
		{"a delete and a text", func(d *device) { d.remove("work/a") }, text("of Beta"), "", "of Beta", false},
	} {
		for i := range 4 {
			name, turned, later := tc.name, i%2 == 1, i/2 // later: whose change has the higher stamp
			if turned {
				name += ", turned round"
			}
			name += []string{", Alpha's is later", ", Beta's is later"}[later]
			t.Run(name, func(t *testing.T) {
				var clocks []*laterClock
				c, a, b := two(t, map[string]string{"work/a": "one", "work/b.txt": "b"}, func(d *deviceConfig) {
					clocks = append(clocks, &laterClock{Clock: contract.SystemClock})
					d.clock = clocks[len(clocks)-1]
				})
				devs := []*device{a, b}
				if turned {
					slices.Reverse(devs)
				}
				hiddenFrom(t, c, func() { tc.a(a); tc.b(b); clocks[later].by.Store(int64(5 * time.Second)) }, devs...)
				// What the hub shows last has the lower stamp: it is not used, and the other one goes over it. The text that was there is
				// in the kept/files of the computer that wrote it. A file that was deleted here comes back by no lower stamp.
				older := turned != (later == 0)
				want := map[string]int{"b": 1, tc.ofA: 1, tc.ofB: 1}
				delete(want, "")
				for d, own := range map[*device]string{a: tc.ofA, b: tc.ofB} {
					got := textsIn(t, d.abs("work"))
					if !tc.steps && !older {
						d.wantTexts("work", want)
					} else if own != "" && got[own]+d.keptIn()[own] == 0 {
						t.Errorf("%s has %q nowhere: %v, and in kept/files %v", d.name, own, got, d.keptIn())
					}
				}
				if older && tc.ofA == "" {
					return
				}
				// Now and then what is in the folder comes to Beta before the folder itself has its place, and waits for the next try.
				for until := time.Now().Add(10 * time.Second); !maps.Equal(textsIn(t, a.abs("work")), textsIn(t, b.abs("work"))) && time.Now().Before(until); {
					time.Sleep(gitRetry / 4)
					rounds(1, a, b)
				}
				if an, bn := textsIn(t, a.abs("work")), textsIn(t, b.abs("work")); !maps.Equal(an, bn) || an["b"] != 1 || len(an) < 2 {
					t.Errorf("Alpha has %v, Beta has %v", an, bn)
				}
				if an, bn := a.names("work"), b.names("work"); !slices.Equal(an, bn) {
					t.Errorf("the names are %q and %q", an, bn)
				}
			})
		}
	}
}

// Alpha's text was hidden from the server, which then wrote twice. Alpha gets only the second one, whose before is above everything.
func TestSignedInAHiddenStepIsKeptFirst(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mine, second func(d *device)
		want, kept   map[string]int
	}{
		{"a text", func(d *device) { d.write("work/a", "of the server") }, func(d *device) { d.write("work/a", "the second") },
			map[string]int{"the second": 1, "b": 1}, map[string]int{"of the server": 1}},
		{"a delete", func(d *device) { d.write("work/a", "of the server") }, func(d *device) { d.remove("work/a") },
			map[string]int{"b": 1}, map[string]int{"of the server": 1}},
		{"a link", func(d *device) { d.remove("work/a"); d.symlink("work/a", "mine") }, func(d *device) { d.write("work/a", "the second") },
			map[string]int{"the second": 1, "b": 1}, map[string]int{"link to mine": 1}},
		{"the same text", func(d *device) { d.write("work/a", "the second") }, func(d *device) { d.write("work/a", "the second") },
			map[string]int{"the second": 1, "b": 1}, map[string]int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bothWays(t, func(t *testing.T, index bool) {
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/a": "one", "work/b.txt": "b"}))
				a.flush()
				m := c.device("Box", contract.DeviceMachine) // its kept/files are its own
				m.apply()
				hidden := c.base.Copy()
				a.on(hidden)
				tc.mine(m)
				m.flush()
				// A delete and a put of one path in one moment: each number after the first is up to a second above the one before. Alpha's are higher.
				time.Sleep(time.Until(time.UnixMilli(m.knows("work/a").Stamp + 1)))
				a.write("work/a", "first")
				a.flush()
				tc.second(a)
				a.flush()
				brings(t, hidden, c.base, "work/a")
				if index {
					m.relists()
				}
				m.apply()
				m.wantTexts("work", tc.want)
				if got := m.keptIn(); !maps.Equal(got, tc.kept) {
					t.Errorf("kept/files has %v, want %v", got, tc.kept)
				}
				rounds(2, m)
				m.wantTexts("work", tc.want)
				if got := m.keptIn(); !maps.Equal(got, tc.kept) {
					t.Errorf("later kept/files has %v, want %v", got, tc.kept)
				}
			})
		})
	}
}

// brings has the hub to show the last that the hub from said of p.
func brings(t *testing.T, from, to *fakes.Storage, p string) {
	t.Helper()
	it := said(t, from, p)
	if it.Entry != nil {
		for _, ch := range it.Entry.Chunks {
			data, _ := from.Blob(ch.SHA256)
			to.AddBlob(data)
		}
	}
	shows(t, to, it)
}

// In a feed without holes every step is there: nothing is kept, and there is no copy.
func TestSignedInEveryStepWasShown(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/a": "one"}))
	a.flush()
	m := c.device("Box", contract.DeviceMachine)
	m.apply()
	m.write("work/a", "two")
	m.flush()
	for _, s := range []string{"three", "four", "five"} {
		a.apply()
		a.write("work/a", s)
		a.flush()
	}
	m.apply()
	m.wantTexts("work", map[string]int{"five": 1})
	a.remove("work/a")
	a.flush()
	a.write("work/a", "six")
	a.flush()
	m.apply()
	m.wantTexts("work", map[string]int{"six": 1})
	if got := m.keptIn(); len(got) != 0 {
		t.Errorf("kept/files has %v", got)
	}
}

// A file that became a link or a folder is a delete and a new entry of one commit. It arrives, and is no news to the one that did it.
func TestSignedInAFileBecomesSomethingElse(t *testing.T) {
	bothWays(t, func(t *testing.T, index bool) {
		c, a, b := two(t, map[string]string{"work/a": "one", "work/b": "two", "work/c.txt": "c"})
		round := func(want map[string]int) {
			t.Helper()
			if a.flush(); index {
				b.relists()
			}
			b.apply()
			b.wantTexts("work", want)
			sent := len(a.st.requests())
			rounds(2, a, b)
			for _, d := range []*device{a, b} {
				d.wantTexts("work", want)
				// The index shows only the last of the two changes, so what was here is kept first.
				if got := d.keptIn(); len(got) != 0 && !index {
					t.Errorf("%s: kept/files has %v", d.name, got)
				}
			}
			if n := len(a.st.requests()) - sent; n != 0 {
				t.Errorf("Alpha sent %d more commits for what it had sent", n)
			}
		}
		a.remove("work/a")
		a.symlink("work/a", "c.txt")
		a.remove("work/b")
		a.write("work/b/in.txt", "in b")
		round(map[string]int{"link to c.txt": 1, "in b": 1, "c": 1})
		a.remove("work/a")
		a.write("work/a", "a file again")
		a.remove("work/b")
		a.write("work/b", "b too")
		round(map[string]int{"a file again": 1, "b too": 1, "c": 1})
		if got := c.remotePaths("work"); !slices.Equal(got, []string{"work", "work/a", "work/b", "work/c.txt"}) {
			t.Errorf("the hub has %q", got)
		}
	})
}

func TestSignedInANewDatabaseWithAnOldWal(t *testing.T) {
	bothWays(t, func(t *testing.T, index bool) {
		c, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
		a.putDB("shop/app.db", "1", "2")
		a.flush()
		b.apply()
		b.holdsDB("shop/app.db", "1", "2")
		wal := said(t, c.base, "shop/app.db-wal")
		a.putDB("shop/app.db", "1, 2, 3", "4")
		a.flush()
		shows(t, c.base, wal)
		if index {
			b.relists()
		}
		b.apply()
		got := textsIn(t, b.abs("shop"))
		if got[dbText("1, 2, 3")] > 0 && got[walText("1", "2")] > 0 {
			t.Fatalf("a new database stands beside an old -wal: %q", b.names("shop"))
		}
		rounds(3, a, b)
		for _, d := range []*device{a, b} {
			d.holdsDB("shop/app.db", "1, 2, 3", "4")
			if n := d.conflictCopies("shop", "app.db"); len(n) != 0 {
				t.Errorf("%s has %q", d.name, n)
			}
		}
	})
}

// Two halves of a database that neither saw the other: both databases are whole on both.
func TestSignedInTwoDatabases(t *testing.T) {
	c, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
	a.putDB("shop/app.db", "1", "2")
	rounds(2, a, b)
	hiddenFrom(t, c, func() { a.putDB("shop/app.db", "of Alpha", "a"); b.putDB("shop/app.db", "of Beta", "b") }, a, b)
	for _, d := range []*device{a, b} {
		got := textsIn(t, d.abs("shop"))
		for _, s := range []string{dbText("of Alpha"), walText("of Alpha", "a"), dbText("of Beta"), walText("of Beta", "b")} {
			if got[s] != 1 {
				t.Errorf("%s has %q %d times; the names are %q", d.name, s, got[s], d.names("shop"))
			}
		}
	}
	if an, bn := a.names("shop"), b.names("shop"); !slices.Equal(withoutShm(an), withoutShm(bn)) {
		t.Errorf("the names are %q and %q", an, bn)
	}
}

func withoutShm(names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return strings.HasSuffix(n, "-shm") })
}

// A folder that stays on this computer takes nothing, whoever signed it.
func TestSignedInAFolderThatStaysHere(t *testing.T) {
	bothWays(t, func(t *testing.T, index bool) {
		c := newCluster(t)
		a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"mine/a.txt": "of Alpha", "work/b.txt": "b"}))
		a.flush()
		b := c.device("Beta", contract.DeviceLaptop, func(cfg *deviceConfig) { cfg.keeping = true })
		b.apply()
		b.keep("mine")
		b.rescan()
		b.write("mine/a.txt", "private")
		b.flush()
		a.write("mine/a.txt", "again of Alpha")
		a.write("mine/new.txt", "new of Alpha")
		a.write("work/b.txt", "b2")
		if a.flush(); index {
			b.relists()
		}
		b.apply()
		b.mustRead("mine/a.txt", "private")
		b.mustRead("work/b.txt", "b2")
		if b.exists("mine/new.txt") {
			t.Error("a file came into a folder that stays here")
		}
	})
}

// A hub that shows an old version again and again gets the file once in each full rescan interval, not each time.
func TestSignedInGoesUpAgainOnceInAnInterval(t *testing.T) {
	clk := fakes.NewClock(time.Now())
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/a.txt": "one"}))
	a.flush()
	old := said(t, c.base, "work/a.txt")
	a.write("work/a.txt", "two")
	a.flush()
	a.stop()
	b := c.device("Beta", contract.DeviceLaptop, withClock(clk))
	b.apply()
	lie := func() (sent int) {
		n := len(b.st.requests())
		shows(t, c.base, old)
		b.apply()
		b.flush()
		b.mustRead("work/a.txt", "two")
		for _, r := range b.st.requests()[n:] {
			sent += len(slices.DeleteFunc(requestPaths(r), func(p string) bool { return p != "work/a.txt" }))
		}
		return sent
	}
	if n := lie(); n != 1 {
		t.Errorf("the file went up %d times after the first lie", n)
	}
	if n := lie(); n != 0 {
		t.Errorf("the file went up %d times after the second lie", n)
	}
	clk.Advance(time.Hour + time.Minute)
	if n := lie(); n != 1 {
		t.Errorf("the file went up %d times an hour later", n)
	}
}

// What this device knows of a path outlives a restart, another folder and an index that is read anew.
func TestSignedInKnowsAfterARestart(t *testing.T) {
	c, a, b := two(t, map[string]string{"work/a.txt": "one"})
	old := said(t, c.base, "work/a.txt")
	a.write("work/a.txt", "two")
	a.flush()
	b.apply()
	b.stop()
	shows(t, c.base, old)
	b.start()
	rounds(1, b)
	b.mustRead("work/a.txt", "two")

	b.stop()
	shows(t, c.base, old)
	b.root = filepath.Join(t.TempDir(), "Another") // the workspace has another folder on this computer now
	if err := os.MkdirAll(b.root, 0o755); err != nil {
		t.Fatal(err)
	}
	b.start()
	b.apply()
	if got, there := b.read("work/a.txt"); there && got != "two" {
		t.Errorf("an old version came into the new folder: %q", got)
	}
}

// The program is killed after it has put its own text aside and before the other one is there: nothing is gone after the next start.
func TestSignedInKilledBeforeItLands(t *testing.T) {
	for _, own := range []bool{false, true} { // a version that the hub took, or an edit that never went up
		name := "a version of the hub"
		if own {
			name = "an edit"
		}
		t.Run(name, func(t *testing.T) {
			var dead atomic.Bool
			t.Cleanup(func() { saveGate = nil }) // after the devices have stopped
			saveGate = func(string) bool { return !dead.Load() }
			c, a, b := two(t, map[string]string{"work/a": "one", "work/b.txt": "b"})
			cut := errors.New("the program is dead")
			kill := func() {
				b.st.mu.Lock()
				b.st.onGetBlob = func(string) error { dead.Store(true); return cut }
				b.st.mu.Unlock()
			}
			revive := func() {
				b.stop()
				dead.Store(false)
				b.st.mu.Lock()
				b.st.onGetBlob = nil
				b.st.mu.Unlock()
				b.start()
			}
			hidden := c.base.Copy()
			a.on(hidden)
			b.write("work/a", "of Beta")
			if !own {
				b.flush()
			}
			a.write("work/a", "of Alpha") // the later one
			a.flush()
			brings(t, hidden, c.base, "work/a")
			kill()
			_, _ = b.s.Apply(testCtx(t), testNS)
			if !dead.Load() {
				t.Fatal("nothing was fetched, so nobody was killed")
			}
			if got := textsIn(t, b.abs("work")); got["of Beta"] == 0 && b.keptIn()["of Beta"] == 0 {
				t.Fatalf("the text is nowhere while the program is dead: %v", got)
			}
			revive()
			rounds(2, b)
			b.wantTexts("work", map[string]int{"of Alpha": 1, "of Beta": 1, "b": 1})
		})
	}
}

// What a server writes over a computer's text, or deletes, lands, and the text is in kept/files of each computer. Its own texts are not.
func TestSignedInAServerTakesNoTextForGood(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/a": "one", "work/b": "two", "work/c": "three"}))
	a.flush()
	m := c.device("Box", contract.DeviceMachine)
	m.apply()
	m.write("work/a", "of the server")
	m.remove("work/b")
	m.flush()
	a.apply()
	a.wantTexts("work", map[string]int{"of the server": 1, "three": 1})
	want := map[string]int{"one": 1, "two": 1}
	if got := a.keptIn(); !maps.Equal(got, want) {
		t.Errorf("kept/files has %v, want %v", got, want)
	}
	m.write("work/a", "of the server, again")
	m.flush()
	a.apply()
	a.mustRead("work/a", "of the server, again")
	if got := a.keptIn(); !maps.Equal(got, want) {
		t.Errorf("kept/files has %v after a server wrote over its own text, want %v", got, want)
	}

	// It signs the computer's text once more, so K names the server, and deletes it then.
	en := c.mustEntry("work/c")
	seat := c.signs.seatOf("dev_box").m
	s, err := seat.SignChangeAt(testNS, en, en.Signed.Stamp, en.Signed.Stamp+1)
	if err != nil {
		t.Fatal(err)
	}
	s.By = "dev_box"
	en.Signed = &s
	shows(t, c.base, contract.ChangeItem{Path: "work/c", Op: contract.OpPut, Entry: &en})
	a.apply()
	a.restart()
	m.apply()
	m.remove("work/c")
	m.flush()
	a.apply()
	if a.exists("work/c") {
		t.Error("the delete of the server did not land")
	}
	if want["three"] = 1; !maps.Equal(a.keptIn(), want) {
		t.Errorf("kept/files has %v, want %v", a.keptIn(), want)
	}
}

// What a machine wrote before it left the list lands, though the computer had only read of it by then, also after a restart. What it signs
// later does not.
func TestSignedInCountsWhatCameBeforeAMachineLeft(t *testing.T) {
	bothWays(t, func(t *testing.T, index bool) {
		c := newCluster(t)
		c.ownList()
		a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/a": "one", "work/b": "two"}))
		a.flush()
		m := c.device("Box", contract.DeviceLaptop)
		m.apply()
		a.stop()
		m.write("work/a", "of the other one")
		m.write("work/new/c", "new")
		m.remove("work/b")
		m.flush()
		m.stop()
		a.st.mu.Lock()
		a.st.onGetBlob = func(string) error { return errors.New("no answer") } // its pieces do not come for now
		a.st.mu.Unlock()
		a.start()
		if err := a.s.ReadChanges(testCtx(t), testNS); err != nil {
			t.Fatal(err)
		}
		late := again(said(t, c.base, "work/a")) // signed before the removal, and shown after it
		// Signed before the removal too, but nobody saw it until then.
		seat := c.signs.seatOf(m.id).m
		later := c.fileChange("work/later", "after it left", contract.BaseAbsent())
		sig, err := seat.SignChangeAt(testNS, sentEntry(later), 0, time.Now().UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		sig.By, later.Signed = m.id, &sig
		c.signs.takeOff(a.id, m.id)
		c.base.SetUnchecked(true)
		if _, err := c.base.As("dev_hub", "Hub").Commit(testCtx(t), testNS, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()),
			Changes: []contract.Change{late, later}}); err != nil {
			t.Fatal(err)
		}
		c.base.SetUnchecked(false)
		a.s.ListsChanged()
		a.restart()
		a.st.mu.Lock()
		a.st.onGetBlob = nil
		a.st.mu.Unlock()
		if index {
			a.relists()
		}
		want := map[string]int{"of the other one": 1, "new": 1}
		eventually(t, 20*time.Second, "what it wrote before to land", func() bool {
			a.flush()
			a.apply()
			return maps.Equal(textsIn(t, a.abs("work")), want)
		})
		rounds(2, a)
		a.wantTexts("work", want)
		if a.exists("work/later") {
			t.Error("a change that nobody saw before its machine left was used")
		}
		if got := a.keptIn(); len(got) != 0 {
			t.Errorf("kept/files has %v", got)
		}
	})
}

// A machine signs a file with the largest number, and leaves: the path is not locked by it.
func TestSignedInAHighNumberLeavesWithItsMachine(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.write("work/a", "one")
	a.flush()
	b.apply()
	m := c.device("Box", contract.DeviceLaptop)
	high := c.fileChange("work/a", "with a high number", contract.BaseVersion(c.mustEntry("work/a").Version))
	sig, err := c.signs.seatOf(m.id).m.SignChangeAt(testNS, sentEntry(high), c.stampAt("work/a"), contract.StampClockMaxMs+1000)
	if err != nil {
		t.Fatal(err)
	}
	sig.By, high.Signed = m.id, &sig
	if _, err := c.base.As(m.id, m.name).Commit(testCtx(t), testNS, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()),
		Changes: []contract.Change{high}}); err != nil {
		t.Fatal(err)
	}
	rounds(1, a, b)
	a.mustRead("work/a", "with a high number")
	if k := a.knows("work/a"); k.Stamp <= contract.StampClockMaxMs {
		t.Fatalf("Alpha knows %+v", k)
	}
	m.stop()
	c.signs.takeOff(a.id, m.id)
	for _, d := range []*device{a, b} {
		d.s.ListsChanged()
		if k := d.knows("work/a"); k.is() && k.By == m.id {
			t.Errorf("%s still knows %+v", d.name, k)
		}
	}
	a.write("work/a", "goes on")
	a.flush()
	if k := a.knows("work/a"); k.Stamp > contract.StampClockMaxMs {
		t.Errorf("Alpha signed above it: %+v", k)
	}
	rounds(2, b, a)
	for _, d := range []*device{a, b} {
		got := textsIn(t, d.abs("work"))
		if got["goes on"] != 1 {
			t.Errorf("%s has %v", d.name, got)
		}
	}
}

// A database that was deleted elsewhere, with rows here that no other machine has: it stays whole, and goes up again.
func TestSignedInADeletedDatabaseWithRowsOfItsOwn(t *testing.T) {
	c, a, b := two(t, map[string]string{"shop/readme.txt": "r"})
	a.putDB("shop/app.db", "1", "2")
	rounds(1, a, b)
	b.holdsDB("shop/app.db", "1", "2")
	hidden := c.base.Copy()
	a.on(hidden)
	a.remove("shop/app.db")
	a.remove("shop/app.db-wal")
	a.flush()
	b.write("shop/app.db-wal", walText("1", "2, and of Beta"))
	for _, p := range []string{"shop/app.db", "shop/app.db-wal"} {
		brings(t, hidden, c.base, p)
	}
	rounds(3, b)
	b.holdsDB("shop/app.db", "1", "2, and of Beta")
	a.on(c.base)
	rounds(2, a, b)
	a.holdsDB("shop/app.db", "1", "2, and of Beta")
}

// Where a folder is here the hub shows a file that no machine signed, or the other way round. A path changes its kind only through a
// delete, so what is here goes up in its place, or it gets a name beside it. Nothing else waits for it.
func TestSignedInTheHubShowsAnotherKind(t *testing.T) {
	for _, known := range []bool{true, false} { // what is here was at the hub before, or it is new
		name := "new here"
		if known {
			name = "known"
		}
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"work/was/in.txt": "in", "work/text": "text"}
			start := map[string]string{"work/other": "other"}
			if known {
				maps.Copy(start, files)
			}
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(start))
			a.flush()
			a.stop()
			var says []contract.Change
			if known {
				says = append(says, contract.Delete("work/was", contract.BaseAny(), true), contract.Delete("work/text", contract.BaseAny(), false))
			}
			says = append(says, c.fileChange("work/was", "of the hub", contract.BaseAbsent()), contract.Mkdir("work/text", contract.BaseAbsent(), time.Now().UnixMilli()),
				c.fileChange("work/text/x", "of the hub, too", contract.BaseAbsent()))
			c.base.SetUnchecked(true)
			for _, ch := range says {
				if _, err := c.base.As("dev_hub", "Hub").Commit(testCtx(t), testNS, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()),
					Changes: []contract.Change{ch}}); err != nil {
					t.Fatal(err)
				}
			}
			c.base.SetUnchecked(false)
			if !known {
				for p, s := range files {
					a.write(p, s)
				}
			}
			a.write("work/new", "new")
			a.start()
			rounds(3, a)
			want := map[string]int{"in": 1, "text": 1, "other": 1, "new": 1}
			a.wantTexts("work", want)
			a.mustRead("work/was/in.txt", "in")
			t.Logf("Alpha has %q", a.names("work"))
			b := c.device("Beta", contract.DeviceLaptop)
			rounds(2, b)
			b.wantTexts("work", want)
		})
	}
}

// What a server wrote waits for the owner, and the server is taken off the list. The question stays, a yes puts the file here and signs it
// for the machines that come later, and a no keeps what was here.
func TestSignedInTheOwnerAnswersAfterTheServerLeft(t *testing.T) {
	for _, yes := range []bool{true, false} {
		name, want := "no", "one"
		if yes {
			name, want = "yes", "of the server"
		}
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"work/.mcp.json": "one"}))
			a.flush()
			m := c.device("Box", contract.DeviceMachine)
			m.apply()
			m.write("work/.mcp.json", "of the server")
			m.flush()
			a.apply()
			if got := a.toReview(); !slices.Equal(got, []string{"work/.mcp.json"}) {
				t.Fatalf("%v waits", got)
			}
			m.stop()
			c.signs.takeOff(a.id, m.id)
			a.s.ListsChanged()
			rounds(2, a)
			a.relists()
			rounds(1, a)
			if got := a.toReview(); !slices.Equal(got, []string{"work/.mcp.json"}) {
				t.Fatalf("%v waits once the server left", got)
			}
			a.mustRead("work/.mcp.json", "one")
			answer := a.s.RejectReview
			if yes {
				answer = a.s.AcceptReview
			}
			if err := answer(testCtx(t), testNS, "work/.mcp.json"); err != nil {
				t.Fatal(err)
			}
			a.mustRead("work/.mcp.json", want)
			eventually(t, 20*time.Second, "Alpha to sign it", func() bool {
				rounds(1, a)
				return c.mustEntry("work/.mcp.json").Signed.By == a.id
			})
			b := c.device("Beta", contract.DeviceLaptop)
			b.apply()
			b.mustRead("work/.mcp.json", want)
		})
	}
}

// What this computer sent comes back in the feed once the drive that it lies on has gone. Nothing is written in the place of the drive,
// and what is changed on the drive goes up when it is back.
func TestSignedInNothingTakesThePlaceOfADrive(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	drive := newInsideDrive(a, "drive", true)
	a.write("a.txt", "a")
	a.write("drive/b.txt", "b")
	a.flush()
	drive.now(func(*engine) { drive.swap() })
	for range 2 {
		a.restart()
		a.relists()
		a.flush()
		if got := a.names("drive"); len(got) != 0 {
			t.Fatalf("in the place of the drive stands %q", got)
		}
	}
	drive.now(func(e *engine) {
		e.volumes = drive.list
		drive.swap()
	})
	a.flush()
	a.write("drive/b.txt", "changed on the drive")
	a.flush()
	if got := c.remoteContent("drive/b.txt"); got != "changed on the drive" {
		t.Errorf("the hub has %q", got)
	}
	noConflictCopies(t, c, a)
}
