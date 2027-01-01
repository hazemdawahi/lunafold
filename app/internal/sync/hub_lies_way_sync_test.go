package sync

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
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

// The text of a person, over which a server wrote or which it deleted, and on that a computer goes on. In one pull it is put away first. It has
// to be so as well when the change waits here in between.
func TestHubAServerStepBetween(t *testing.T) {
	for _, how := range []string{"at once", "a command", "a command, one by one", "a command and a restart", "no room", "no room, one by one"} {
		for _, gone := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, a delete: %v", how, gone), func(t *testing.T) {
				t.Parallel()
				const p = "work/a.txt"
				c := newCluster(t)
				b := c.device("Mac", contract.DeviceLaptop)
				b.write(p, "of the person")
				b.flush()
				cmd := runs(b)
				s := c.device("Box", contract.DeviceMachine)
				s.apply()
				s.mustRead(p, "of the person")
				switch {
				case strings.HasPrefix(how, "a command"):
					cmd.begin("work")
				case strings.HasPrefix(how, "no room"):
					b.onGetBlob(func(string) error { return syscall.ENOSPC })
				}
				if gone {
					s.remove(p)
				} else {
					s.write(p, "of the server")
				}
				s.flush()
				if strings.HasSuffix(how, "one by one") {
					_, _ = b.s.Apply(testCtx(t), testNS)
				}
				n := c.device("New", contract.DeviceLaptop)
				n.apply()
				n.write(p, "of the new one")
				n.flush()
				_, _ = b.s.Apply(testCtx(t), testNS)
				if strings.HasSuffix(how, "restart") {
					b.restart()
					_, _ = b.s.Apply(testCtx(t), testNS)
				}
				if strings.HasPrefix(how, "a command") {
					cmd.end("work")
				}
				b.onGetBlob(nil)
				eventually(t, 30*time.Second, "the newest text", func() bool {
					_, _ = b.s.Apply(testCtx(t), testNS) // on a full disk it says so
					text, _ := b.read(p)
					return text == "of the new one"
				})
				rounds(2, b, s, n)
				all := 0
				for _, d := range []*device{b, s, n} {
					all += textsIn(t, d.root)["of the person"] + d.keptIn()["of the person"]
				}
				if got := b.keptIn(); got["of the person"] != 1 {
					t.Errorf("kept/files of the Mac has %v; the text of the person is in %d places of all machines", got, all)
				}
			})
		}
	}
}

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

// Stories.

// wrote is what one device wrote at the path, and what stood there then.
type wrote struct {
	on     string // the text that it was written over; "": nothing
	server bool
}

type lyingStory struct {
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
	log  []string
}

const storyPath = "work/a.txt"

func (s *lyingStory) say(f string, a ...any) { s.log = append(s.log, fmt.Sprintf(f, a...)) }

// look notes what stands at the path of each device.
func (s *lyingStory) look() {
	for i, d := range s.devs {
		if text, ok := d.read(storyPath); ok {
			s.had[i][text] = true
		}
	}
}

func (s *lyingStory) records(i int) (all []contract.ChangeItem) {
	for _, rec := range s.hubs[i].Records(testNS, 0) {
		for _, it := range rec.Items {
			if it.Path == storyPath {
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
	if _, there := s.hubs[j].Entry(testNS, storyPath); it.Entry == nil && !there {
		return // this stand-in of a hub cannot delete what it has not
	}
	shows(s.t, s.hubs[j], it)
}

// gone is the name of the delete that d knows at the path, as s.all has it.
func (s *lyingStory) gone(d *device) string {
	if k := d.knows(storyPath); k.Gone {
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
		if at := d.knows(storyPath).Stamp; at > 0 {
			time.Sleep(time.Until(time.UnixMilli(at + 2)))
		}
		was, ok := d.read(storyPath)
		if !ok {
			was = s.gone(d)
		}
		text := fmt.Sprintf("%d of %s", n, d.name)
		s.all[text] = wrote{was, d.kind != contract.DeviceLaptop}
		d.tick()
		d.write(storyPath, text)
		delete(s.had[i], was) // this person's own doing
		s.look()
		s.flush(i)
		s.say("%d: %s writes over %q", n, d.name, was)
	case x < 34:
		if was, ok := d.read(storyPath); ok && !s.busy[i] && !s.full[i] {
			d.tick()
			d.remove(storyPath)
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
			s.show(i, j, all[len(all)-1])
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
	if _, here := d.read(storyPath); !here {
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
	for i, d := range s.devs {
		folder, kept := textsIn(s.t, d.root), d.keptIn()
		for text := range s.had[i] {
			if folder[text] > 0 || kept[text] > 0 {
				continue
			}
			for now := range s.now(d, folder) {
				if first, ok := s.under(text, now); ok {
					if first != "" && s.all[first].server && !s.all[text].server && d.kind == contract.DeviceLaptop {
						bad = append(bad, fmt.Sprintf("SERVER: %s has %q no more: the server wrote %q over it", d.name, text, first))
					}
					goto next
				}
			}
			bad = append(bad, fmt.Sprintf("HIDDEN: %s has %q no more, and nothing that it has was written on top of it: %v, kept %v", d.name, text, folder, kept))
		next:
		}
	}
	return bad
}

func TestHubLyingStories(t *testing.T) {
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
			s := &lyingStory{t: t, r: rand.New(rand.NewPCG(uint64(seed), 7)), c: newCluster(t), all: map[string]wrote{"first": {}}}
			for i, name := range []string{"Mac", "Desk", "Box"} {
				kind := contract.DeviceLaptop
				if i == 2 {
					kind = contract.DeviceMachine
				}
				d := s.c.device(name, kind)
				if i == 0 {
					d.write(storyPath, "first")
					d.flush()
				}
				d.apply()
				s.devs = append(s.devs, d)
				s.cmds = append(s.cmds, runs(d))
				s.had = append(s.had, map[string]bool{})
			}
			s.busy, s.full = make([]bool, 3), make([]bool, 3)
			common := s.c.base.Copy()
			for _, d := range s.devs {
				h := common.Copy()
				s.hubs = append(s.hubs, h)
				d.on(h)
				s.sent = append(s.sent, []int{1, 1, 1})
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
