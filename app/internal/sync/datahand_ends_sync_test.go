//go:build darwin || linux

package sync_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A big file ends when it becomes an ordinary one. A device that has a copy of before hears of it in the feed and by a word of the router,
// late or twice, in any order, after a restart, or while a transfer holds the file. The version of the end decides then, and not what
// the device heard first (data-moves.md §4.5, D-997).

// gives has d make the big file at p an ordinary one again: there is room for it, and then none any more. It returns the word of that end.
func (w *town) gives(d *hand, p string) contract.DataSet {
	w.t.Helper()
	d.scan() // it knows its own big files
	for range 4 {
		w.roomBig(int64(len(weights("one"))) * 10)
		if d.scan(); !w.hubLive(p) {
			break
		}
	}
	w.roomBig(0)
	w.isOrdinary(p)
	set, _ := w.hub.Get(handNS, p)
	return set
}

// waits is as long as a change waits before it is tried again.
func waits() { time.Sleep(contract.GitLockRetryMs*time.Millisecond + 100*time.Millisecond) }

// rests is settle, also for what waited.
func (w *town) rests() {
	w.t.Helper()
	w.settle()
	waits()
	w.settle()
}

// ends lets the devices come to rest, and then each has text at p, or nothing, and no copy beside it.
func (w *town) ends(p, text string) {
	w.t.Helper()
	w.rests()
	w.same()
	for _, d := range w.devs {
		d.has(p, text)
		d.noCopies()
	}
}

func TestHandTheVersionOfTheEndDecides(t *testing.T) {
	const p, none = "p/m.pt", "(none)"
	tell := func(d *hand, sets ...contract.DataSet) { d.s.Told(handNS, sets) }
	deletes := func(d *hand) { d.remove(p); d.scan() }
	writes := func(d *hand, text string) { d.write(p, text); d.scan(); d.look(); d.scan() }
	for name, c := range map[string]struct {
		want string
		play func(w *town, lap, gpu *hand) // both have the big file "one"
	}{
		"written and deleted again while a transfer holds it": {none, func(w *town, lap, gpu *hand) {
			w.gives(gpu, p)
			deletes(gpu)
			writes(gpu, "small")
			lap.hold(p, true)
			lap.scan()
			deletes(gpu)
			lap.hold(p, false)
			waits()
			lap.scan()
		}},
		"deleted again right after the feed was read": {none, func(w *town, lap, gpu *hand) {
			w.gives(gpu, p)
			deletes(gpu)
			writes(gpu, "small")
			then := func() { deletes(gpu) }
			lap.st.after.Store(&then)
			lap.scan()
		}},
		"two ends, and the word of the first alone": {none, func(w *town, lap, gpu *hand) {
			first := w.gives(gpu, p)
			writes(gpu, weights("two"))
			w.isData(p) // and no transfer brings it here
			tell(lap, first)
			lap.scan()
			lap.has(p, "one")
			w.gives(gpu, p)
			deletes(gpu)
			lap.scan()
		}},
		"the word of the first end after that of the second": {none, func(w *town, lap, gpu *hand) {
			first := w.gives(gpu, p)
			writes(gpu, weights("two"))
			lap.takes()
			lap.has(p, "two")
			second := w.gives(gpu, p)
			deletes(gpu)
			tell(lap, second)
			tell(lap, first)
			lap.scan()
		}},
		"the first end waited here, and the second comes much later": {none, func(w *town, lap, gpu *hand) {
			lap.hold(p, true)
			tell(lap, w.gives(gpu, p))
			lap.scan()
			writes(gpu, "small")
			writes(gpu, weights("two"))
			w.isData(p)
			lap.scan()
			lap.hold(p, false)
			w.ends(p, "two")
			second := w.gives(gpu, p)
			deletes(gpu)
			tell(lap, second)
			lap.scan()
		}},
		"deleted while it waited, and then there is room for it": {none, func(w *town, lap, gpu *hand) {
			gpu.hold(p, true)
			w.gives(lap, p)
			gpu.scan()
			deletes(lap)
			gpu.hold(p, false)
			waits()
			gpu.scan()
			w.roomBig(int64(len(weights("one"))) * 10)
			gpu.scan()
			gpu.scan()
		}},
		"the program starts again before the word comes": {none, func(w *town, lap, gpu *hand) {
			w.gives(gpu, p)
			deletes(gpu)
			w.roomBig(int64(len(weights("one"))) * 10)
			lap.scan()
			lap.restart()
			lap.scan()
			if _, has := w.st.Entry(handNS, p); has {
				w.t.Error("the deleted file went up again")
			}
		}},
		"the router keeps no big files for a while": {none, func(w *town, lap, gpu *hand) {
			w.gives(gpu, p)
			deletes(gpu)
			lap.scan()
			w.on.Store(false)
			lap.scan()
			w.on.Store(true)
		}},
		"given back here while a transfer holds it, and deleted there": {none, func(w *town, lap, gpu *hand) {
			gpu.hold(p, true)
			w.gives(gpu, p)
			lap.scan()
			deletes(lap)
			gpu.scan()
			gpu.hold(p, false)
		}},
		"given back here, then a stop, and deleted there": {none, func(w *town, lap, gpu *hand) {
			gpu.hold(p, true)
			w.gives(gpu, p)
			gpu.stop()
			lap.scan()
			deletes(lap)
			gpu.start()
			gpu.scan()
			gpu.hold(p, false)
		}},
		"given back here while a transfer holds it, and written there": {"small", func(w *town, lap, gpu *hand) {
			gpu.hold(p, true)
			w.gives(gpu, p)
			lap.scan()
			writes(lap, "small")
			gpu.scan()
			gpu.hold(p, false)
		}},
		"edited here before it heard of the end": {"EDIT", func(w *town, lap, gpu *hand) {
			w.gives(gpu, p)
			deletes(gpu)
			lap.write(p, weights("EDIT"))
			lap.look()
		}},
		"edited here in the moment in which it is let go": {"EDIT", func(w *town, lap, gpu *hand) {
			w.gives(gpu, p)
			deletes(gpu)
			lap.write(p, weights("EDIT"))
			then := func() { lap.look() }
			lap.asks.Store(&then)
			lap.scan()
			w.isData(p)
		}},
		"taken over here, then deleted there and big once more": {"two", func(w *town, lap, gpu *hand) {
			tell(lap, w.gives(gpu, p))
			for has := true; has && !w.t.Failed(); _, has = lap.layer.Here(handNS, p) { // its file sync takes the file, and reads no feed
				time.Sleep(10 * time.Millisecond)
			}
			deletes(gpu)
			writes(gpu, weights("two"))
			w.isData(p) // so the feed calls the ordinary version a big file by now, and its delete comes with that word
		}},
		"the router has forgotten the end": {"one", func(w *town, lap, gpu *hand) {
			lap.stop()
			w.gives(gpu, p)
			w.hub.Forget(handNS, p)
			lap.start()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, lap, gpu := pair(t)
			w.repo(lap)
			lap.write(p, weights("one"))
			w.settle()
			w.isData(p)
			gpu.has(p, "one")
			c.play(w, lap, gpu)
			w.ends(p, c.want)
		})
	}
}

// A change that waits for a transfer asks the router nothing: a transfer can take hours.
func TestHandWaitsWithoutAsking(t *testing.T) {
	const p = "p/m.pt"
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write(p, weights("one"))
	w.settle()
	lap.hold(p, true)
	w.gives(gpu, p)
	lap.scan()
	before := lap.st.asked.Load()
	waits()
	waits()
	if n := lap.st.asked.Load() - before; n > 0 {
		t.Errorf("%d questions while it waits", n)
	}
	lap.hold(p, false)
	w.ends(p, "one")
}

// A computer was off while the server gave the big file back and deleted it. When it starts, its file sync is quicker than the records of
// the big files, or its feed is gone, and the word comes a round later. What a person changed here meanwhile stays.
func TestHandStartsBeforeItsRecordsAreOpen(t *testing.T) {
	const p = "p/m.pt"
	for i := range 32 {
		small, edited, late, gone, rounds := i&1 > 0, i&2 > 0, i&4 > 0, i&8 > 0, i>>4
		t.Run(fmt.Sprintf("born small %v, edited %v, records open late %v, feed gone %v, %d rounds before the word", small, edited, late, gone, rounds), func(t *testing.T) {
			t.Parallel()
			w, lap, gpu := pair(t)
			w.repo(lap)
			if small {
				lap.write(p, "small")
				w.settle()
			}
			lap.write(p, weights("one"))
			w.settle()
			w.isData(p)
			lap.stop()
			w.gives(gpu, p)
			gpu.remove(p)
			gpu.scan()
			w.roomBig(int64(len(weights("one"))) * 10)
			want := "(none)"
			if edited {
				want = "EDIT"
				lap.write(p, weights(want))
			}
			if gone {
				lap.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed is gone"))
			}
			w.late = late
			lap.start()
			lap.shut.Store(false)
			for range rounds {
				lap.scan()
			}
			if _, has := w.st.Entry(handNS, p); has && !edited {
				t.Error("the deleted file went up again")
			}
			w.ends(p, want)
		})
	}
}

// A small file took the place of a big one, and a device takes it from the index and not from the feed: it joins, or its feed is gone. Its
// file sync is quicker than the records of the big files, so that file waits, and the program starts again before they are open. The
// project is not whole until the file is here.
func TestHandWaitsFromTheIndexOverAStart(t *testing.T) {
	const p = "p/m.pt"
	for name, c := range map[string]struct {
		id     string
		kind   contract.DeviceKind
		before bool // it was there before, and its feed is gone
	}{
		"a computer joins": {"mac", contract.DeviceLaptop, false},
		"a server joins":   {"gpu2", contract.DeviceMachine, false},
		"its feed is gone": {"mac", contract.DeviceLaptop, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, lap, gpu := pair(t)
			w.repo(lap)
			var joins *hand
			if c.before {
				joins = w.device(c.id, c.kind)
				w.settle()
				joins.stop()
			}
			lap.write(p, weights("one"))
			w.settle()
			w.isData(p)
			w.gives(gpu, p)
			gpu.write(p, "small")
			w.rests()
			w.late = true
			if c.before {
				joins.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed is gone"))
				joins.start()
			} else {
				joins = w.device(c.id, c.kind)
			}
			for range 3 {
				joins.has("p/main.py", "print()")
				joins.has(p, "(none)")
				if seq, holds := joins.s.AppliedIn(handNS, "p"); holds != p || seq >= w.st.Head(handNS) {
					t.Errorf("%d of %d are here, and %q waits", seq, w.st.Head(handNS), holds)
				}
				joins.restart()
			}
			w.ends(p, "small")
			if seq, holds := joins.s.AppliedIn(handNS, "p"); holds != "" || seq < w.st.Head(handNS) {
				t.Errorf("at the end %d of %d are here, and %q waits", seq, w.st.Head(handNS), holds)
			}
		})
	}
}

// Another computer deletes a big file for everyone while this one is off, and then the router has room for it, or git tracks it.
func TestHandDeletedForAllWhileItWasOff(t *testing.T) {
	const p = "p/m.pt"
	for i := range 4 {
		late, tracked := i&1 > 0, i&2 > 0
		t.Run(fmt.Sprintf("records open late %v, tracked %v", late, tracked), func(t *testing.T) {
			t.Parallel()
			w, lap, _ := pair(t)
			mac := w.device("mac", contract.DeviceLaptop)
			w.repo(lap)
			lap.write(p, weights("one"))
			w.settle()
			w.isData(p)
			mac.has(p, "one")
			lap.stop()
			if tracked {
				mac.git("p", "add", "-f", "m.pt") // and it is deleted before anything looked at that
			}
			mac.remove(p)
			for range 3 {
				mac.scan()
				mac.look()
			}
			if w.hubLive(p) {
				t.Fatal("the big file is not deleted")
			}
			w.roomBig(int64(len(weights("one"))) * 10)
			w.late = late
			lap.start()
			w.ends(p, "(none)")
		})
	}
}

// One device gives a big file back, and then deletes, edits or writes it again. The other one hears of that in pieces, with starts, kills at
// every step, transfers that hold the file and records that open late in between, and now and then a person there is at the file too.
// Where nobody was, both have what the first one made of it, and no copy. LUNAFOLD_TEST_STORIES is how many orders there are,
// LUNAFOLD_TEST_SEED the first one.
func TestHandOrders(t *testing.T) { orders(t, newTown) }

// The same orders with the separate way for big files asleep, as Lunafold runs.
func TestHandOrdersAsleep(t *testing.T) { orders(t, newOrdinaryTown) }

func orders(t *testing.T, town func(testing.TB) *town) {
	orders, seed := 80, rand.Uint64()>>1
	if testing.Short() {
		orders = 8
	}
	if n, err := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_STORIES")); err == nil {
		orders = n
	}
	if n, err := strconv.ParseUint(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 64); err == nil {
		seed = n
	}
	workers := min(8, runtime.GOMAXPROCS(0))
	for worker := range workers {
		t.Run(fmt.Sprint("part ", worker), func(t *testing.T) {
			t.Parallel()
			for i := worker; i < orders && !t.Failed(); i += workers {
				at := seed + uint64(i)
				t.Run(fmt.Sprint("seed ", at), func(t *testing.T) { hearsInPieces(t, town(t), at) })
			}
		})
	}
	// Orders that went wrong once: a look took a file that was let go of for a new one, and a look from before that brought a deleted file back.
	for _, at := range []uint64{2319790824892822875, 700200219} {
		t.Run(fmt.Sprint("once wrong, seed ", at), func(t *testing.T) { t.Parallel(); hearsInPieces(t, town(t), at) })
	}
}

func hearsInPieces(t *testing.T, w *town, seed uint64) {
	const p = "p/m.pt"
	s := &story{town: w, r: rand.New(rand.NewPCG(seed, 13)), alive: map[string]bool{}, last: map[string]map[*hand]string{}, loose: map[string]bool{}, fresh: map[*hand]bool{}, cut: map[string]bool{}}
	defer func() {
		if t.Failed() {
			t.Logf("LUNAFOLD_TEST_SEED=%d LUNAFOLD_TEST_STORIES=1, killed at %q", seed, w.died)
		}
	}()
	lap := w.device("lap", contract.DeviceLaptop)
	makes, hears := w.device("gpu", contract.DeviceMachine), lap
	w.repo(lap)
	if seed%4 == 0 {
		makes, hears = hears, makes
	}
	if s.r.IntN(2) == 0 {
		lap.write(p, "small")
		w.settle()
	}
	s.puts(lap, p, true)
	w.settle()
	if !w.sleeps {
		w.isData(p)
	}
	w.reads, w.late = true, s.r.IntN(2) == 0
	killIn := func(steps int) (left int) { // the program of the one that hears is killed in so many steps; 0: it is not
		w.mu.Lock()
		defer w.mu.Unlock()
		left = max(0, w.cutAt-w.points)
		if w.cutAt = 0; steps > 0 {
			w.cutAt = w.points + steps
		}
		return left
	}
	hear := func() {
		for range s.r.IntN(4) {
			if hears.s == nil {
				if s.r.IntN(2) == 0 {
					s.say("%s comes back", hears.id)
					hears.start()
					hears.revive()
				}
				continue
			}
			switch what := s.r.IntN(14); {
			case what < 4:
				hears.scan()
			case what < 7:
				hears.hears()
			case what < 8:
				hears.look()
			case what < 9:
				hears.takes()
			case what < 10:
				s.say("%s starts again", hears.id)
				hears.restart()
			case what < 11:
				s.say("%s goes off", hears.id)
				hears.stop()
			case what < 12:
				killIn(1 + s.r.IntN(8))
				s.say("%s will be killed", hears.id)
				hears.scan()
			case what < 13:
				yes := s.r.IntN(2) == 0
				s.say("a transfer holds it on %s: %v", hears.id, yes)
				hears.hold(p, yes)
			default:
				time.Sleep(contract.GitLockRetryMs * time.Millisecond)
			}
			if hears.s != nil {
				hears.revive()
			}
		}
	}
	works := func() { // the other one's program runs on
		left := killIn(0)
		makes.scan()
		makes.look()
		makes.scan()
		killIn(left)
	}
	room := int64(len(weights("one"))) * 10
	byRoom := makes == lap || s.r.IntN(3) > 0 // else git gives it back, on the server
	hear()
	if byRoom {
		s.say("there is room")
		w.roomBig(room)
	} else {
		s.say("%s: git add", makes.id)
		makes.git("p", "add", "-f", "m.pt")
	}
	works()
	hear()
	acted, theirs := false, makes.read(p)
	for range 1 + s.r.IntN(3) {
		_, ordinary := w.st.Entry(handNS, p)
		switch what := s.r.IntN(8); {
		case what < 4 && ordinary && !w.marked(p) && makes.read(p) != "(none)":
			s.takes(makes, p)
			theirs = "(none)"
		case what < 7:
			s.puts(makes, p, what < 6)
			theirs = makes.read(p)
		case byRoom:
			now := room * int64(s.r.IntN(2))
			s.say("room for %d bytes", now)
			w.roomBig(now)
		}
		works()
		hear()
		if s.r.IntN(5) == 0 {
			acted = true
			if s.r.IntN(4) == 0 {
				s.takes(hears, p)
			} else {
				s.puts(hears, p, s.r.IntN(3) > 0)
			}
			hear()
		}
	}
	killIn(0)
	hears.hold(p, false)
	if hears.s == nil {
		s.say("%s comes back", hears.id)
		hears.start()
	}
	hears.revive()
	s.say("rest")
	w.rests()
	w.same()
	for _, d := range w.devs {
		if got := d.read(p); !acted && got != theirs {
			t.Errorf("%s has %q, and %s alone made it %q", d.id, got, makes.id, theirs)
		}
		if !acted {
			d.noCopies()
		}
	}
	files := fmt.Sprintf("%q", hears.files())
	for text := range s.alive {
		if !strings.Contains(files, strconv.Quote(text)) {
			t.Errorf("%q is in no folder: %s", text, files)
		}
	}
	for _, d := range w.devs {
		d.stop()
	}
}

// swap puts text at p, or nothing, and returns what was there in that very moment: the file sync works beside the person.
func (s *story) swap(d *hand, p, text string) (was string) {
	s.t.Helper()
	side := filepath.Join(d.dir, "side")
	ok(s.t, os.RemoveAll(side))
	read := func() string {
		b, err := os.ReadFile(side)
		ok(s.t, err)
		return short(string(b))
	}
	if text == "" {
		if err := os.Rename(d.abs(p), side); err != nil {
			return "(none)"
		}
		return read()
	}
	ok(s.t, errors.Join(os.MkdirAll(filepath.Dir(d.abs(p)), 0o755), os.WriteFile(side, []byte(text), 0o644)))
	for {
		if swapNames(side, d.abs(p)) == nil {
			return read()
		}
		if moveNew(side, d.abs(p)) == nil {
			return "(none)"
		}
	}
}

// puts has a person write a new text to p, takes delete the file.
func (s *story) puts(d *hand, p string, big bool) {
	s.n++
	text := fmt.Sprintf("text %d", s.n)
	whole := text
	if big {
		whole = weights(text)
	}
	was := s.swap(d, p, whole)
	delete(s.alive, was)
	s.alive[text] = true
	s.did(d, p, text)
	s.say("%s writes %q, big %v, over %q", d.id, text, big, was)
}

func (s *story) takes(d *hand, p string) {
	was := s.swap(d, p, "")
	delete(s.alive, was)
	s.did(d, p, "")
	s.say("%s deletes %q", d.id, was)
}

// A big file ends, something takes its place, and a program is killed at any step while it takes both over. Started again it knows that
// the file here is the one that ended, though it was big from its first version and has no record: it neither comes back nor stays as a
// copy. So it is with one that has a record, which still calls it big, when the look at the big files comes before the file sync's round.
func TestHandCutWhileABigFileEnds(t *testing.T) {
	const p = "p/m.pt"
	for name, c := range map[string]struct {
		after string
		room  int64
	}{
		"deleted":                   {after: "(none)"},
		"written small":             {after: "small"},
		"written, with room for it": {after: "BIG", room: 10},
	} {
		for _, on := range []struct {
			heads bool
			pc    string
			late  bool // it was an ordinary file before it was big, so it has a record, and the records of the big files open late after a start
		}{{heads: true}, {}, {heads: true, pc: "lap"}, {late: true}} {
			t.Run(fmt.Sprintf("%s, a start reads first %v, on a PC %v, with a record %v", name, on.heads, on.pc != "", on.late), func(t *testing.T) {
				t.Parallel()
				for n := 1; ; n++ {
					w := newTown(t)
					w.pc, w.heads, w.reads = on.pc, on.heads, true
					lap, gpu := w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
					w.repo(lap)
					if on.late {
						lap.write(p, "small once")
						w.settle()
					}
					lap.write(p, weights("one"))
					w.settle()
					w.gives(gpu, p)
					w.roomBig(c.room * int64(len(weights("one"))))
					switch c.after {
					case "(none)":
						gpu.remove(p)
					case "BIG":
						gpu.write(p, weights(c.after))
					default:
						gpu.write(p, c.after)
					}
					gpu.scan()
					cut := func(steps int) { // 0: nobody is killed any more
						w.mu.Lock()
						defer w.mu.Unlock()
						if w.cutAt = 0; steps > 0 {
							w.cutAt = w.points + steps
						}
					}
					cut(n)
					lap.scan()
					w.late = on.late
					lap.revive()
					w.late = false
					cut(0)
					w.settle()
					w.same()
					for _, d := range w.devs {
						d.has(p, c.after)
						d.noCopies()
					}
					if t.Failed() {
						t.Fatalf("killed at step %d, %s", n, w.died)
					}
					for _, d := range w.devs {
						d.stop()
					}
					if w.died == "" {
						if n < 4 {
							t.Errorf("only %d steps", n-1)
						}
						return
					}
				}
			})
		}
	}
}

// A big file that is a program ends and is deleted, and this computer cannot remove it at once: a program on a PC has it open, or its
// folder may not be written. The router has room for it by now. Nobody takes it for a new file while the delete waits.
func TestHandTheDeleteOfAnEndedFileWaits(t *testing.T) {
	const p = "p/w/m.pt"
	if os.Getuid() == 0 {
		t.Skip("nothing holds back a delete by root")
	}
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write(p, weights("one"))
	ok(t, os.Chmod(lap.abs(p), 0o755))
	w.settle()
	w.isData(p)
	w.gives(gpu, p)
	gpu.remove(p)
	gpu.scan()
	w.roomBig(int64(len(weights("one"))) * 10)
	ok(t, os.Chmod(lap.abs("p/w"), 0o555))
	t.Cleanup(func() { _ = os.Chmod(lap.abs("p/w"), 0o755) })
	for range 2 {
		lap.scan()
	}
	lap.has(p, "one")
	if en, has := w.st.Entry(handNS, p); has {
		t.Errorf("it went up again: %+v", en)
	}
	ok(t, os.Chmod(lap.abs("p/w"), 0o755))
	w.ends(p, "(none)")
}

// The records of the big files do not open on a computer: its disk is full, or it may not read them. A change that they can have a word in
// waits, and nobody guesses that word. But it holds back what came after it only for as many tries as a file in use has, the owner hears
// why it is not here, and it comes as soon as they open.
func TestHandTheRecordsDoNotOpen(t *testing.T) {
	const p = "p/m.pt"
	for name, after := range map[string]string{"written": "small", "deleted": "(none)"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, lap, gpu := pair(t)
			w.repo(lap)
			lap.write(p, weights("one"))
			w.settle()
			lap.stop()
			w.gives(gpu, p)
			if gpu.remove(p); after != "(none)" {
				gpu.write(p, after)
			}
			gpu.scan()
			gpu.write("p/other.txt", "other")
			gpu.scan()
			w.late = true
			waits := func(when string) {
				t.Helper()
				lap.has("p/other.txt", "other")
				lap.has(p, "one")
				head := w.st.Head(handNS)
				if at := lap.s.AppliedSeq(handNS); at != head {
					t.Errorf("%s: it holds everything back, at %d of %d", when, at, head)
				}
				if at, holds := lap.s.AppliedIn(handNS, "p"); at >= head || holds != p {
					t.Errorf("%s: its project is said to be here up to %d of %d, held by %q", when, at, head, holds)
				}
			}
			told := func() (rules []any) {
				for _, warning := range lap.s.Warnings() {
					rules = append(rules, warning.Details["path"], warning.Details["rule"])
				}
				return rules
			}
			lap.start()
			for range 4 {
				lap.scan() // the owner's rescan tries at once what waits
			}
			waits("after five tries")
			if got := told(); !slices.Equal(got, []any{p, "big_files_closed"}) {
				t.Errorf("the owner hears %v", got)
			}
			lap.restart()
			waits("after a restart")
			w.ends(p, after)
			if at, holds := lap.s.AppliedIn(handNS, "p"); at != w.st.Head(handNS) || holds != "" {
				t.Errorf("at the end %d of %d are here, and %q waits", at, w.st.Head(handNS), holds)
			}
			if got := told(); len(got) > 0 {
				t.Errorf("at the end the owner still hears %v", got)
			}
		})
	}
}

// Two changes waited until the records of the big files opened, and the feed brings them no more. The program is killed at any step while
// it takes them: the next start still knows both.
func TestHandCutWhileWhatWaitedComes(t *testing.T) {
	names := []string{"p/a.pt", "p/b.pt"}
	for n := 1; ; n++ {
		w, lap, gpu := pair(t)
		w.repo(lap)
		for _, p := range names {
			lap.write(p, weights(p))
		}
		w.settle()
		lap.stop()
		for _, p := range names {
			w.gives(gpu, p)
		}
		for _, p := range names {
			gpu.write(p, "small")
		}
		gpu.scan()
		w.late = true
		lap.start()
		for range 4 {
			lap.scan()
		}
		if at, head := lap.s.AppliedSeq(handNS), w.st.Head(handNS); at != head {
			t.Fatalf("the feed is at %d of %d", at, head)
		}
		w.late, w.reads = false, true
		lap.shut.Store(false)
		w.mu.Lock()
		w.cutAt = w.points + n
		w.mu.Unlock()
		lap.scan()
		lap.revive()
		w.mu.Lock()
		w.cutAt = 0
		w.mu.Unlock()
		w.rests()
		w.same()
		for _, d := range w.devs {
			for _, p := range names {
				d.has(p, "small")
			}
			d.noCopies()
			d.stop()
		}
		if t.Failed() {
			t.Fatalf("killed at step %d, %s", n, w.died)
		}
		if w.died == "" {
			if n < 4 {
				t.Errorf("only %d steps", n-1)
			}
			return
		}
	}
}

// An agent or git makes a file that only the data layer's records could say more of, before they are open. It goes up soon after they
// are, though nobody touches the folder.
func TestHandANewFileWaitsForTheRecords(t *testing.T) {
	const p = "p/m.pt"
	w, lap, _ := pair(t)
	w.repo(lap)
	lap.stop()
	lap.write(p, weights("tracked"))
	lap.git("p", "add", "-f", "m.pt") // so it is an ordinary one
	w.late = true
	lap.start()
	if _, has := w.st.Entry(handNS, p); has {
		t.Fatal("it went up before anybody could say that no other device deleted it")
	}
	lap.shut.Store(false)
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, has := w.st.Entry(handNS, p); has {
			return
		}
		if time.Now().After(end) {
			t.Fatal("it still waits")
		}
	}
}

// A computer was off for so long that the router has forgotten the big file that ended, so nothing says of its entry that there was one.
// The computer waits with the entry until its records are open, and takes it: its own file from before gives way, or becomes a conflict
// copy when somebody has changed it.
func TestHandTheRouterForgotWhileItWasOff(t *testing.T) {
	const p = "p/m.pt"
	for name, want := range map[string][]string{"unchanged": {"a month of work"}, "changed": {"EDIT", "a month of work"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, lap, gpu := pair(t)
			w.repo(lap)
			lap.write(p, weights("one"))
			w.settle()
			w.isData(p)
			lap.stop()
			w.gives(gpu, p)
			gpu.write(p, "a month of work")
			gpu.scan()
			w.hub.Forget(handNS, p)
			if name == "changed" {
				lap.write(p, weights("EDIT"))
			}
			w.late = true
			lap.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed is gone"))
			lap.start()
			if got := lap.texts(p); len(got) != 1 || got[0] == want[len(want)-1] {
				t.Errorf("before its records are open, it has %q", got)
			}
			w.rests()
			w.same()
			for _, d := range w.devs {
				d.has(p, "a month of work")
				if got := d.texts(p); !slices.Equal(got, want) {
					t.Errorf("%s has %q, want %q", d.id, got, want)
				}
			}
		})
	}
}
