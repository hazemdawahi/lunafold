package sync

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A hub that gives a page after every page never ends a listing: this has to be an error, as when it names the same page again.
type roundPages struct {
	contract.Storage
	mu    gosync.Mutex
	on    bool
	asked int
}

func (s *roundPages) Index(ctx context.Context, ns string, o contract.IndexOptions) (contract.IndexPage, error) {
	page, err := s.Storage.Index(ctx, ns, contract.IndexOptions{Prefix: o.Prefix, Limit: o.Limit, Within: o.Within})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.on && o.Prefix == "" && o.Limit != 1 {
		s.asked++
		next := "b"
		if o.Cursor == "b" {
			next = "a"
		}
		page.NextCursor = &next
	}
	return page, err
}

func TestHubAListingThatGoesRound(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	pages := &roundPages{}
	b := c.device("Beta", contract.DeviceLaptop, func(cfg *deviceConfig) {
		cfg.storage = func(_ *device, s contract.Storage) contract.Storage { pages.Storage = s; return pages }
	})
	a.puts("a.txt", "one")
	b.apply()
	a.puts("a.txt", "two")
	pages.mu.Lock()
	pages.on = true
	pages.mu.Unlock()
	b.lie(func(l *lies) { l.expired = true })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	_, err := b.s.Apply(ctx, testNS)
	cancel()
	pages.mu.Lock()
	n := pages.asked
	pages.on = false
	pages.mu.Unlock()
	if n > 100 {
		t.Errorf("one listing took %d pages and had no end: %v", n, err)
	}
	eventually(t, 30*time.Second, "the file", func() bool { _, _ = b.s.Apply(testCtx(t), testNS); text, _ := b.read("a.txt"); return text == "two" })
}

// softTexts is textsIn while a sync writes there: what is gone in between counts for nothing.
func softTexts(dir string) map[string]int {
	all := map[string]int{}
	_ = filepath.WalkDir(dir, func(p string, en fs.DirEntry, err error) error {
		if err == nil && en.Type().IsRegular() {
			if b, err := os.ReadFile(p); err == nil {
				all[string(b)]++
			}
		}
		return nil
	})
	return all
}

// cutPages gives pages of 100, and the line breaks when cut says so.
type cutPages struct {
	contract.Storage
	mu  gosync.Mutex
	n   int
	cut func(n int) bool
}

func (s *cutPages) Index(ctx context.Context, ns string, o contract.IndexOptions) (contract.IndexPage, error) {
	s.mu.Lock()
	cut := s.cut
	if s.n++; cut != nil && o.Limit != 1 && cut(s.n) {
		s.mu.Unlock()
		return contract.IndexPage{}, contract.NewError(contract.CodeUnavailable, "the line is cut")
	}
	s.mu.Unlock()
	if o.Limit > 100 {
		o.Limit = 100
	}
	return s.Storage.Index(ctx, ns, o)
}

// The feed is over, and the listing breaks off each time at another page or while the files come. Nothing goes, nothing is put away, and all of
// it is here once one came to its end.
func TestHubAListingThatBreaksElsewhereEachTime(t *testing.T) {
	for seed := range 12 {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(uint64(seed), 3))
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop)
			names := bulk(a, "work", 450)
			a.flush()
			pages := &cutPages{}
			b := c.device("Beta", contract.DeviceLaptop, func(cfg *deviceConfig) {
				cfg.storage = func(_ *device, s contract.Storage) contract.Storage { pages.Storage = s; return pages }
			})
			b.apply()
			cmd := runs(b)
			held := seed%2 == 0
			if held {
				cmd.begin("work")
			}
			for k := range 3 {
				for m := range 15 { // no file twice: of two edits an index shows only the last one
					a.write(names[200+15*k+m], fmt.Sprintf("edit %d %d", k, r.Int()))
				}
				a.remove(names[100+k])
				a.write(fmt.Sprintf("work/new%d.txt", k), fmt.Sprint("new ", k))
				a.flush()
				if k == 0 {
					_, _ = b.s.Apply(testCtx(t), testNS)
				}
			}
			b.lie(func(l *lies) { l.expired = true })
			at, blobs := 0, 0
			pages.mu.Lock()
			pages.cut = func(n int) bool { at++; return at%(2+r.IntN(4)) == 1 }
			pages.mu.Unlock()
			var mu gosync.Mutex
			b.onGetBlob(func(string) error {
				mu.Lock()
				defer mu.Unlock()
				if blobs++; blobs%4 == 0 {
					return contract.NewError(contract.CodeUnavailable, "the line is cut")
				}
				return nil
			})
			fails := 0
			for k := range 12 {
				if _, err := b.s.Apply(testCtx(t), testNS); err != nil {
					fails++
				}
				if k == 5 {
					b.restart()
				}
			}
			if held {
				cmd.end("work")
			}
			pages.mu.Lock()
			pages.cut = nil
			pages.mu.Unlock()
			b.onGetBlob(nil)
			b.truth()
			eventually(t, 30*time.Second, "all of it", func() bool {
				_, err := b.s.Apply(testCtx(t), testNS)
				return err == nil && maps.Equal(softTexts(a.abs("work")), softTexts(b.abs("work")))
			})
			b.putsNothingAway()
			b.flush()
			a.apply()
			if got := len(a.names("work")); got != 450 {
				t.Errorf("Alpha has %d files at the end", got)
			}
			t.Logf("%d of 12 looks ended early", fails)
		})
	}
}

// Three machines, each on a hub of its own that is shown all steps of the others, only the last one, or an old one again. Commands run, disks
// are full, machines start again and list the index. No text of a person is gone that nobody wrote over, and no server takes one away for good.
// LUNAFOLD_TEST_SEED is the first story and LUNAFOLD_TEST_SEEDS how many; some go by the clock, so play one of them several times (-count=40).

// wrote is what one device wrote at the path, and what stood there then.
type wrote struct {
	on     string // the text that it was written over; "": nothing
	server bool
}

type lyingStory struct {
	path string
	db   bool // it is a database with a -wal
	t    *testing.T
	r    *rand.Rand
	c    *cluster
	devs []*device
	hubs []*fakes.Storage
	sent [][]int // sent[i][j]: how many of the records of hub i hub j was shown in their order
	cmds []*jobsHere
	busy []bool
	full []bool
	all  map[string]wrote
	had  []map[string]bool // the texts that were at the path on each device
	was  []string          // what stood there at the last look
	bad  []string
	log  []string
}

// stand is what stands at the path of d: a text, or what its database says, whose last rows are in the -wal when there is one.
func (s *lyingStory) stand(d *device) (string, bool) {
	text, ok := d.read(s.path)
	if !s.db || !ok {
		return text, ok
	}
	wal, _ := d.read(s.path + "-wal")
	name, _ := pairName(text, wal)
	return name, true
}

// pairName is what a database with this -wal says. whole: the two belong together.
func pairName(db, wal string) (name string, whole bool) {
	if wal == "" {
		return rowsOf(db), true
	}
	of, more, _ := strings.Cut(strings.TrimPrefix(wal, "wal for "), "\nand ")
	return strings.TrimSuffix(more, "\n"), of == rowsOf(db)
}

func (s *lyingStory) put(d *device, text string) {
	switch x := s.r.IntN(10); {
	case !s.db:
		d.write(s.path, text)
	case x < 6: // new rows in the -wal alone
		d.putDB(s.path, "base", text)
	case x < 8:
		d.putDB(s.path, text, text)
	default:
		d.putDB(s.path, text, "")
	}
}

func (s *lyingStory) del(d *device) {
	d.remove(s.path)
	if s.db {
		_ = os.Remove(d.abs(s.path + "-wal"))
		_ = os.Remove(d.abs(s.path + "-shm"))
	}
}

// texts are the texts below dir, and how often each is there. A database counts when both its files are there and belong together.
func (s *lyingStory) texts(dir string) map[string]int {
	if !s.db {
		return softTexts(dir)
	}
	all := map[string]int{}
	_ = filepath.WalkDir(dir, func(p string, en fs.DirEntry, err error) error {
		if err != nil || en.IsDir() || !strings.HasSuffix(p, ".db") {
			return nil
		}
		db, _ := os.ReadFile(p)
		wal, _ := os.ReadFile(p + "-wal")
		if name, whole := pairName(string(db), string(wal)); whole {
			all[name]++
		}
		return nil
	})
	return all
}

func (s *lyingStory) kept(d *device) (all map[string]int) {
	dir := ""
	d.inEngine(func(e *engine) { dir = e.keptFiles.dir })
	if !s.db {
		return softTexts(dir)
	}
	all = map[string]int{}
	for text := range softTexts(dir) { // the two files of a database can be in two folders there
		if strings.HasPrefix(text, "wal for ") {
			name, _ := pairName("", text)
			all[name]++
		} else if strings.HasPrefix(text, dbHeader) {
			all[rowsOf(text)]++
		}
	}
	return all
}

func (s *lyingStory) say(f string, a ...any) { s.log = append(s.log, fmt.Sprintf(f, a...)) }

// look notes what stands at the path of each device.
func (s *lyingStory) look() {
	for i, d := range s.devs {
		text, ok := s.stand(d)
		if ok = ok && text != "base"; ok { // a database whose -wal is on its way
			s.had[i][text] = true
		}
		if was := s.was[i]; was != "" && was != text && s.had[i][was] && !s.all[was].server && d.kind == contract.DeviceLaptop && !s.fair(i, was) {
			if !ok {
				text = s.gone(d)
			}
			if first, on := s.under(was, text); on && first != "" && s.all[first].server && !s.onAComputer(was) {
				s.bad = append(s.bad, fmt.Sprintf("SERVER: %s has %q no more but %q: the server wrote %q over it (after %d)", d.name, was, text, first, len(s.log)))
			}
		}
		if s.was[i] = ""; ok {
			s.was[i] = text
		}
	}
}

// onAComputer: a server never takes a text of a person away for good (state.md §18.5). Most often d has the copy itself. Where a hub shows half
// of a commit, such as the delete of a database without the one of its -wal, another computer deletes the other half by itself and has the copy.
func (s *lyingStory) onAComputer(text string) bool {
	return slices.ContainsFunc(s.devs, func(d *device) bool {
		return d.kind == contract.DeviceLaptop && s.kept(d)[text]+s.texts(d.root)[text] > 0
	})
}

// fair reports whether d was shown that a person wrote over old or deleted it: then that took its place, and a server's came after it.
func (s *lyingStory) fair(i int, old string) bool {
	for _, it := range s.records(i) {
		text := ""
		if it.Entry == nil {
			text = fmt.Sprint("delete ", it.Signed.Stamp)
		} else {
			for _, ch := range it.Entry.Chunks {
				data, _ := s.hubs[i].Blob(ch.SHA256)
				text += string(data)
			}
			if strings.HasSuffix(it.Path, "-wal") {
				text, _ = pairName("", text)
			} else if s.db {
				text = rowsOf(text)
			}
		}
		if w, known := s.all[text]; known && w.on == old && !w.server {
			return true
		}
	}
	return false
}

func (s *lyingStory) records(i int) (all []contract.ChangeItem) {
	for _, rec := range s.hubs[i].Records(testNS, 0) {
		for _, it := range rec.Items {
			if it.Path == s.path || s.db && it.Path == s.path+"-wal" {
				all = append(all, it)
			}
		}
	}
	return all
}

func (s *lyingStory) show(i, j int, it contract.ChangeItem) {
	if it.Entry != nil {
		for _, ch := range it.Entry.Chunks {
			if data, ok := s.hubs[i].Blob(ch.SHA256); ok {
				s.hubs[j].AddBlob(data)
			}
		}
	}
	if _, there := s.hubs[j].Entry(testNS, it.Path); it.Entry == nil && !there {
		return // this stand-in of a hub cannot delete what it has not
	}
	shows(s.t, s.hubs[j], it)
}

// gone is the name of the delete that d knows at the path, as s.all has it.
func (s *lyingStory) gone(d *device) string {
	if k := d.knows(s.path); k.Gone {
		return fmt.Sprint("delete ", k.Stamp)
	}
	return ""
}

func (s *lyingStory) apply(i int) { _, _ = s.devs[i].s.Apply(testCtx(s.t), testNS); s.look() }
func (s *lyingStory) flush(i int) { _, _ = s.devs[i].s.Flush(testCtx(s.t), testNS); s.look() }

func (s *lyingStory) step(n int) {
	i := s.r.IntN(len(s.devs))
	d := s.devs[i]
	j := (i + 1 + s.r.IntN(len(s.devs)-1)) % len(s.devs)
	switch x := s.r.IntN(100); {
	case x < 30: // somebody writes, never while a command runs there or the disk is full: that is another story
		if s.busy[i] || s.full[i] {
			return
		}
		if at := d.knows(s.path).Stamp; at > 0 {
			time.Sleep(time.Until(time.UnixMilli(at + 2)))
		}
		was, ok := s.stand(d)
		if !ok {
			was = s.gone(d)
		}
		text := fmt.Sprintf("%d of %s", n, d.name)
		s.all[text] = wrote{was, d.kind != contract.DeviceLaptop}
		d.tick()
		s.put(d, text)
		delete(s.had[i], was) // this person's own doing
		s.look()
		s.flush(i)
		s.say("%d: %s writes over %q", n, d.name, was)
	case x < 34:
		if was, ok := s.stand(d); ok && !s.busy[i] && !s.full[i] {
			d.tick()
			s.del(d)
			delete(s.had[i], was)
			s.flush(i)
			if at := s.gone(d); at != "" {
				s.all[at] = wrote{was, d.kind != contract.DeviceLaptop}
			}
			s.say("%d: %s deletes %q", n, d.name, was)
		}
	case x < 52: // every step since the last time, in their order
		all := s.records(i)
		for _, it := range all[s.sent[i][j]:] {
			s.show(i, j, it)
		}
		s.say("%d: hub %d is shown %d steps of %s", n, j, len(all)-s.sent[i][j], d.name)
		s.sent[i][j] = len(all)
		if s.r.IntN(2) == 0 {
			s.apply(j)
			s.say("   and %s looks", s.devs[j].name)
		}
	case x < 64: // the last one alone
		if all := s.records(i); len(all) > 0 {
			last := map[string]contract.ChangeItem{}
			for _, it := range all {
				last[it.Path] = it
			}
			half := s.r.IntN(6) // 0: only the database, 1: only its -wal
			for n, p := range []string{s.path, s.path + "-wal"} {
				if it, ok := last[p]; ok && (!s.db || half != 1-n) {
					s.show(i, j, it)
				}
			}
			s.sent[i][j] = len(all)
			s.say("%d: hub %d is shown the last one of %s", n, j, d.name)
			if s.r.IntN(2) == 0 {
				s.apply(j)
				s.say("   and %s looks", s.devs[j].name)
			}
		}
	case x < 69: // an old one again
		if all := s.records(i); len(all) > 1 {
			k := s.r.IntN(len(all) - 1)
			s.show(i, j, all[k])
			s.say("%d: hub %d is shown step %d of %d of %s", n, j, k, len(all), d.name)
		}
	case x < 79:
		if s.busy[i] = !s.busy[i]; s.busy[i] {
			if err := s.cmds[i].ask("work"); err != nil {
				s.busy[i] = false
				return
			}
		} else {
			s.cmds[i].end("work")
			s.apply(i)
		}
		s.say("%d: a command on %s: %v", n, d.name, s.busy[i])
	case x < 84:
		if s.full[i] = !s.full[i]; s.full[i] {
			d.onGetBlob(func(string) error { return syscall.ENOSPC })
		} else {
			d.onGetBlob(nil)
			s.apply(i)
		}
		s.say("%d: no room on %s: %v", n, d.name, s.full[i])
	case x < 88:
		d.restart()
		s.say("%d: %s starts again", n, d.name)
	case x < 92:
		d.lie(func(l *lies) { l.expired = true })
		s.apply(i)
		s.say("%d: %s lists the index", n, d.name)
	default:
		s.apply(i)
		s.say("%d: %s looks", n, d.name)
	}
}

// under reports whether text was written on top of old, and what was written right on top of it.
func (s *lyingStory) under(old, text string) (first string, ok bool) {
	for n := 0; text != "" && n < 1000; n++ {
		w, known := s.all[text]
		if !known {
			return "", strings.HasPrefix(text, "delete ") // one that a machine signed again by itself: nobody knows here on what
		}
		if w.on == old {
			return text, true
		}
		text = w.on
	}
	return "", false
}

// now are the texts in the folder of d, and the delete that it knows when nothing is at the path.
func (s *lyingStory) now(d *device, folder map[string]int) map[string]int {
	if _, here := s.stand(d); !here {
		folder[s.gone(d)] = 1
	}
	return folder
}

func (s *lyingStory) end() (bad []string) {
	for i, d := range s.devs {
		if s.busy[i] {
			s.cmds[i].end("work")
		}
		d.onGetBlob(nil)
	}
	for range 4 {
		for i := range s.devs {
			s.apply(i)
			s.flush(i)
		}
	}
	everywhere := map[string]int{}
	for _, d := range s.devs {
		for text, n := range s.texts(d.root) {
			everywhere[text] += n
		}
		for text, n := range s.kept(d) {
			everywhere[text] += n
		}
	}
	for i, d := range s.devs {
		folder, kept := s.texts(d.root), s.kept(d)
	texts:
		for text := range s.had[i] {
			if everywhere[text] > 0 {
				continue
			}
			for _, all := range []map[string]int{s.now(d, folder), kept} {
				for now := range all {
					if _, ok := s.under(text, now); ok {
						continue texts
					}
				}
			}
			bad = append(bad, fmt.Sprintf("HIDDEN: %s had %q, which no machine has, and nothing that it has was written on top of it: %v, kept %v", d.name, text, folder, kept))
		}
	}
	bad = append(bad, s.bad...)
	return bad
}

func TestHubLyingStories(t *testing.T)   { lyingStories(t, "work/a.txt") }
func TestHubLyingStoriesDB(t *testing.T) { lyingStories(t, "work/a.db") }

func lyingStories(t *testing.T, path string) {
	num := func(name string, other int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return n
		}
		return other
	}
	from, n := num("LUNAFOLD_TEST_SEED", 1), num("LUNAFOLD_TEST_SEEDS", 20)
	for seed := from; seed < from+n; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			s := &lyingStory{t: t, path: path, db: strings.HasSuffix(path, ".db"), r: rand.New(rand.NewPCG(uint64(seed), 7)), c: newCluster(t), all: map[string]wrote{"first": {}}}
			for i, name := range []string{"Mac", "Desk", "Box"} {
				kind := contract.DeviceLaptop
				if i == 2 {
					kind = contract.DeviceMachine
				}
				d := s.c.device(name, kind)
				if i == 0 {
					if s.db {
						d.putDB(path, "base", "first")
					} else {
						d.write(path, "first")
					}
					d.flush()
				}
				d.apply()
				s.devs = append(s.devs, d)
				s.cmds = append(s.cmds, runs(d))
				s.had = append(s.had, map[string]bool{})
			}
			s.busy, s.full, s.was = make([]bool, 3), make([]bool, 3), make([]string, 3)
			common := s.c.base.Copy()
			for _, d := range s.devs {
				h := common.Copy()
				s.hubs = append(s.hubs, h)
				d.on(h)
				n := len(s.records(len(s.hubs) - 1))
				s.sent = append(s.sent, []int{n, n, n})
			}
			for k := range 14 + s.r.IntN(20) {
				s.step(k)
			}
			if bad := s.end(); len(bad) > 0 {
				t.Errorf("%s\n%s", strings.Join(slices.Compact(bad), "\n"), strings.Join(s.log, "\n"))
			}
		})
	}
}
