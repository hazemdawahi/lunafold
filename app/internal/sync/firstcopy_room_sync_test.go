package sync

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// First copies on a router whose room and free day end (state.md §2.5, files-api.md §3.3). Sizes are made up: what
// these tests call a GB is a MB, a project is a folder with a .git.

const gb = 1 << 20

// fullHub is the router's storage: what can wait is stored up to budget less reserve, what cannot up to budget.
type fullHub struct {
	mu              gosync.Mutex
	base            *fakes.Storage
	budget, reserve int64
	used            int64
	old             bool // a router from before D-805: it tells no room
	refuses         bool // it tells its room, and stores nothing: its own database is full
	// On a used-up day (until resetAt by clk) uploads that can wait are refused, with dayNow all others too.
	clk      contract.Clock
	resetAt  time.Time
	dayNow   bool
	requests []string // every check, put and commit: its kind, and " now" when it says so
	asks     int      // the contents that the checks asked for
}

func (c *cluster) full(budget, reserve int64, clk contract.Clock) *fullHub {
	c.hub = &fullHub{base: c.base, budget: budget, reserve: reserve, clk: clk}
	return c.hub
}

func (h *fullHub) change(fn func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fn()
}

func (h *fullHub) day(ctx context.Context) error {
	if left := h.resetAt.Sub(h.clk.Now()); left > 0 && (h.dayNow || !contract.UploadNow(ctx)) {
		err := contract.NewError(contract.CodePlatformQuotaExceeded, "the day is used up")
		err.RetryAfterMs = left.Milliseconds()
		return err
	}
	return nil
}

func (h *fullHub) asked(ctx context.Context, what string, contents int) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if contract.UploadNow(ctx) {
		what += " now"
	}
	h.requests, h.asks = append(h.requests, what), h.asks+contents
	h.tell()
}

// told is the room in the answer of a check; the fake storage hands it out.
func (h *fullHub) tell() {
	wait, now := max(h.budget-h.reserve-h.used, 0), max(h.budget-h.used, 0)
	h.base.SetRoom(&wait, &now)
	if h.old {
		h.base.SetRoom(nil, nil)
	}
}

func (h *fullHub) store(ctx context.Context, st *fakes.Storage, blobs []contract.BlobSource) error {
	if h == nil {
		return st.PutBlobs(ctx, blobs)
	}
	h.asked(ctx, "put", 0)
	h.mu.Lock()
	defer h.mu.Unlock()
	defer h.tell()
	limit := h.budget
	if !contract.UploadNow(ctx) {
		limit -= h.reserve
	}
	for _, b := range blobs {
		if err := h.day(ctx); err != nil {
			return err
		}
		if h.used >= limit || h.refuses {
			return noRoom()
		}
		_, there := st.Blob(b.SHA256)
		if err := st.PutBlobs(ctx, []contract.BlobSource{b}); err != nil {
			return err // nothing of it is stored, as of a file that changed meanwhile
		}
		if !there {
			h.used += b.Size
		}
	}
	return nil
}

func noRoom() error {
	return contract.NewError(contract.CodeInsufficientStorage, "no room").WithDetails(map[string]any{"limitName": "storageBudgetBytes"})
}

// sent counts the requests since the last call, and those that cannot wait.
func (h *fullHub) sent() (all, now int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.requests {
		if strings.HasSuffix(r, " now") {
			now++
		}
	}
	all, h.requests = len(h.requests), nil
	return all, now
}

// text is n bytes that no other name has.
func text(name string, n int) string {
	line := name + " "
	return strings.Repeat(line, n/len(line)+1)[:n]
}

// project writes a repository of about size bytes, last used that many days ago.
func (d *device) project(name string, size int, days int) {
	d.t.Helper()
	at := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	files := map[string]int{"/a.txt": size / 2, "/src/b.txt": size / 2, "/.git/HEAD": 40, "/.git/refs/heads/main": 41}
	for f, n := range files {
		d.write(name+f, text(name+f, n))
		d.setMtime(name+f, at)
	}
}

// whole reports whether the router has every file of the project as this device has it; part: whether it has any.
func (d *device) whole(name string) (whole, part bool) {
	d.t.Helper()
	whole = true
	err := filepath.WalkDir(d.abs(name), func(p string, en os.DirEntry, err error) error {
		if err != nil || en.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(d.root, p)
		rel = filepath.ToSlash(rel)
		here, _ := d.read(rel)
		if _, ok := d.c.entry(rel); ok && d.c.remoteContent(rel) == here {
			part = true
		} else {
			whole = false
		}
		return nil
	})
	if err != nil {
		d.t.Fatal(err)
	}
	return whole, part
}

// there checks which of names the router has whole; it must have nothing of the others.
func (d *device) there(names []string, want ...string) {
	d.t.Helper()
	for _, n := range names {
		whole, part := d.whole(n)
		if want := slices.Contains(want, n); whole != want || part != want {
			d.t.Fatalf("%s: the router has %s: whole %v, a part %v; want %v", d.name, n, whole, part, want)
		}
	}
}

// allUp: nothing waits, and nothing is on its way.
func (r *retryRig) allUp() bool { return r.d.waiting() == nil && r.d.report().PendingUploads == 0 }

func (d *device) waiting() *contract.SyncWaiting { return d.s.Status()[0].Waiting }

// quiet checks that the status has no error and that nothing of what waits holds a handoff.
func (d *device) quiet() {
	d.t.Helper()
	if st := d.s.Status()[0]; st.LastError != nil {
		d.t.Fatalf("%s: an error while first copies wait: %+v", d.name, st.LastError)
	}
	if p := d.s.PendingPaths(testNS); len(p) != 0 {
		d.t.Fatalf("%s: paths that wait hold a handoff: %v", d.name, p)
	}
}

// eight is a folder of eight projects of 1 GB, p1 used last.
func eight(d *device) {
	for i := 1; i <= 8; i++ {
		d.project(fmt.Sprintf("p%d", i), gb, i)
	}
}

var eightNames = []string{"p1", "p2", "p3", "p4", "p5", "p6", "p7", "p8"}

// newFullRig is a laptop with files on a router with room for first copies.
func newFullRig(t *testing.T, room int64, before func(d *device)) (*retryRig, *fullHub) {
	t.Helper()
	c := newCluster(t)
	clk := fakes.NewClock(time.Now())
	h := c.full(room+gb/2, gb/2, clk)
	h.tell()
	d := c.device("Alpha", contract.DeviceLaptop, withClock(clk), withBefore(before))
	return &retryRig{t: t, ctx: testCtx(t), c: c, clk: clk, d: d, e: d.s.engine(testNS)}, h
}

// 8 GB meet a room of 3: the newest projects that fit are there whole, and nothing of the others. Work in one of them
// goes on in the usual seconds, the router is asked at most six times an hour, and all goes up once there is room.
func TestTheNewestProjectsGoUpFirst(t *testing.T) {
	r, h := newFullRig(t, 3*gb, eight)
	r.d.there(eightNames, "p1", "p2")
	r.d.quiet()
	w := r.d.waiting()
	if w == nil || w.For != contract.WaitForRoom || w.Until != nil || w.Files != 6*4 || w.Bytes != 6*(gb+40+41) {
		t.Fatalf("what waits: %+v", w)
	}
	if st := r.d.report(); st.State != contract.SyncIdle || st.PendingUploads == 0 {
		t.Fatalf("while projects wait: %s, %d pending", st.State, st.PendingUploads)
	}
	if _, now := h.sent(); now != 0 {
		t.Fatalf("%d uploads of a first copy said that they cannot wait", now)
	}

	r.edit("p1/a.txt", "a new line")
	// Two or three seconds; the word of a slow Mac's disk comes later than this clock goes.
	r.until("the edit", 100*time.Millisecond, 20*time.Second, func() bool { return r.c.remoteContent("p1/a.txt") == "a new line" })
	if all, now := h.sent(); all != 3 || now != 2 { // the check and the put; a commit says nothing
		t.Fatalf("the edit took %d requests, %d of them said now", all, now)
	}
	r.advance(time.Hour, 10*time.Second)
	if all, _ := h.sent(); all < 5 || all > 6 {
		t.Fatalf("%d requests in an hour in which nothing changed", all)
	}
	r.d.there(eightNames, "p1", "p2")
	r.d.quiet()

	h.change(func() { h.budget = 20 * gb; h.tell() })
	r.until("the rest", 10*time.Second, 11*time.Minute, r.allUp)
	r.d.there(eightNames, eightNames...)
	if st := r.d.report(); st.PendingUploads != 0 || len(r.e.meta.First) != 0 {
		t.Fatalf("after all went up: %+v, first copies %v", st, r.e.meta.First)
	}
}

// The owner allows more, or a new storage changes the budget: the rest does not wait for the end of its ten minutes.
func TestAChangedBudgetEndsTheWait(t *testing.T) {
	r, h := newFullRig(t, 3*gb, eight)
	h.change(func() { h.budget = 20 * gb })
	if err := r.e.call(r.ctx, func(context.Context) error { r.d.cfg.settings.StorageBudgetBytes = 20 * gb; return nil }); err != nil {
		t.Fatal(err)
	}
	r.until("the rest", 5*time.Second, time.Minute, r.allUp)
	r.d.there(eightNames, eightNames...)
}

// A project that is larger than the whole room waits, and smaller, older ones pass it.
func TestAProjectLargerThanTheRoom(t *testing.T) {
	names := []string{"huge", "small", "old"}
	r, _ := newFullRig(t, 3*gb, func(d *device) {
		d.project("huge", 5*gb, 1)
		d.project("small", gb, 2)
		d.project("old", gb, 3)
	})
	r.d.there(names, "small", "old")
	r.d.quiet()

	// A new project that fits does not wait for the end of a hold: the router is asked for it once.
	r.d.project("new", gb/2, 0)
	r.e.notify([]string{"new"}, false)
	r.until("the new project", 100*time.Millisecond, 5*time.Second, func() bool { w, _ := r.d.whole("new"); return w })
	r.d.there(names, "small", "old")
}

// Loose files, folders without git, and repositories below other folders are projects of their own.
func TestProjectsOfAPath(t *testing.T) {
	c := newCluster(t)
	d := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{
		"notes.txt": "n", "plain/x/y.txt": "y", "work/loose.txt": "l", "work/a/.git/HEAD": "h", "work/a/sub/.git/HEAD": "h",
		"work/tree/.git": "gitdir: elsewhere", "repo/.git/HEAD": "h"}))
	want := map[string]string{"notes.txt": "", "plain": "plain", "plain/x": "plain", "plain/x/y.txt": "plain", "work": "work",
		"work/loose.txt": "work", "work/a": "work/a", "work/a/sub/.git/HEAD": "work/a", "work/a/.git": "work/a", "work/tree/f": "work/tree",
		"repo/.git/HEAD": "repo"}
	check := func(want map[string]string) {
		t.Helper()
		if err := d.s.engine(testNS).call(testCtx(t), func(context.Context) error {
			in := d.s.engine(testNS).projects()
			for p, u := range want {
				if got := in.of(p, !strings.Contains(filepath.Base(p), ".") && filepath.Base(p) != "HEAD" && filepath.Base(p) != "f"); got != u {
					t.Errorf("the project of %s is %q, want %q", p, got, u)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(want)
	d.write(".git/HEAD", "h")
	check(map[string]string{"notes.txt": "", "plain/x/y.txt": "", "plain": "", "work": "", "work/loose.txt": "", "work/a": "work/a", ".git/HEAD": ""})
}

// What is changed, added and deleted in a project while it waits costs no request, and goes up as it is then.
func TestAProjectIsEditedWhileItWaits(t *testing.T) {
	r, h := newFullRig(t, 3*gb, eight)
	h.sent()
	r.edit("p5/a.txt", "edited while it waits")
	r.edit("p5/new.txt", "added")
	r.d.remove("p5/src/b.txt")
	r.e.notify([]string{"p5/src/b.txt"}, false)
	r.advance(10*time.Second, time.Second)
	if all, _ := h.sent(); all != 0 {
		t.Fatalf("%d requests for a project that waits", all)
	}
	if w := r.d.waiting(); w == nil || w.Files != 6*4 {
		t.Fatalf("what waits: %+v", w)
	}
	h.change(func() { h.budget = 20 * gb })
	r.until("the rest", 10*time.Second, 11*time.Minute, r.allUp)
	r.d.there(eightNames, eightNames...)
	r.c.noEntry("p5/src/b.txt")
}

// On a used-up day first copies are not asked for before it ends, and everything else goes on.
func TestFirstCopiesOnAUsedUpDay(t *testing.T) {
	r, h := newFullRig(t, 100*gb, func(d *device) { d.project("p1", gb, 1) })
	h.change(func() { h.resetAt = r.clk.Now().Add(5 * time.Hour).Truncate(time.Minute) })
	r.d.project("p2", gb, 2)
	r.d.project("p3", gb, 3)
	r.e.notify([]string{"p2", "p3"}, false)
	r.until("the refusal", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.waiting() != nil })
	names := []string{"p1", "p2", "p3"}
	r.d.there(names, "p1")
	w := r.d.waiting()
	if w.For != contract.WaitForDay || w.Until == nil || w.Files != 8 {
		t.Fatalf("what waits: %+v", w)
	}
	if off := *w.Until - h.resetAt.UnixMilli(); off != 0 {
		t.Fatalf("the day ends %d ms beside its end", off)
	}
	h.sent()
	r.edit("p1/a.txt", "work goes on")
	r.until("the edit", 100*time.Millisecond, 3*time.Second, func() bool { return r.c.remoteContent("p1/a.txt") == "work goes on" })
	h.sent()
	r.d.project("p4", gb, 0) // a new project does not ask either
	r.e.notify([]string{"p4"}, false)
	r.advance(4*time.Hour+50*time.Minute, time.Minute)
	if all, _ := h.sent(); all != 0 {
		t.Fatalf("%d requests on a day that is used up", all)
	}
	r.d.quiet()
	r.until("the next day", 10*time.Second, 15*time.Minute, r.allUp)
	r.d.there(append(names, "p4"), append(names, "p4")...)
}

// A person reads when the rest goes up as a time of the clock, so a moment beside midnight is midnight.
func TestTheDayEndsOnAFullMinute(t *testing.T) {
	midnight := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	for _, beside := range []time.Duration{-3 * time.Second, -10 * time.Millisecond, 0, 80 * time.Millisecond, 3 * time.Second} {
		if got := time.UnixMilli(*dayEnd(midnight.Add(beside))).UTC(); !got.Equal(midnight) {
			t.Errorf("%v beside midnight is %v", beside, got)
		}
	}
}

// The flush of a session's move takes the session's project along, also one that waits, in the last part of the room and
// of the day, and none of the others. One at rest takes none that waits.
func TestAFlushTakesTheProjectOfItsSession(t *testing.T) {
	r, h := newFullRig(t, 3*gb, eight)
	h.change(func() { h.budget, h.resetAt = 5*gb, r.clk.Now().Add(5*time.Hour) })
	flush := func(ctx context.Context, first ...string) {
		t.Helper()
		if _, err := r.d.s.Flush(ctx, testNS, first...); err != nil {
			t.Fatal(err)
		}
	}
	behind := func(want bool, folders ...string) {
		t.Helper()
		for _, f := range folders {
			if got := r.d.s.Behind(testNS, f); got != want {
				t.Fatalf("something of %s waits here: %v", f, got)
			}
		}
	}
	h.sent()
	r.d.write("p2/a.txt", "the last words")
	flush(contract.WithFlushFolder(r.ctx, "p2"))
	r.d.quiet()
	r.d.there(eightNames, "p1", "p2")
	behind(false, "p1", "p2/src", "")
	behind(true, "p3", "p6/src")

	r.d.write("p2/a.txt", "a session at rest")
	flush(contract.WithFlushChanges(r.ctx), "p2/a.txt", "p6/a.txt", "p6/not-there.txt") // the paths that its turn touched
	r.d.there(eightNames, "p1", "p2")
	if p := r.d.s.PendingPaths(testNS); !slices.Equal(p, []string{"p6/a.txt"}) {
		t.Fatalf("what of the turn is not up: %v", p)
	}
	flush(contract.WithFlushFolder(r.ctx, "p6/src"), "p7/a.txt")
	r.d.there(eightNames, "p1", "p2", "p6")
	if p := r.d.s.PendingPaths(testNS); !slices.Equal(p, []string{"p7/a.txt"}) {
		t.Fatalf("what of the turn is not up: %v", p)
	}
	behind(false, "p6/src")
	if _, now := h.sent(); now == 0 {
		t.Fatal("the flush did not say that it cannot wait")
	}
	if w := r.d.waiting(); w == nil || w.Files != 5*4 {
		t.Fatalf("what waits: %+v", w)
	}
	flush(r.ctx) // without a session: complete without what waits
	r.d.quiet()
	r.d.there(eightNames, "p1", "p2", "p6")
}

// The project of a session that goes to another device does not fit into the last part of the room either. The flush
// says so, before the first byte, and that part stays for what cannot wait.
func TestAFlushOfAProjectThatCannotFit(t *testing.T) {
	r, h := newFullRig(t, 2*gb, func(d *device) {
		d.project("p1", gb, 1)
		d.project("large", 5*gb, 2)
	})
	before := h.used
	r.d.write("p1/a.txt", "of the same turn")
	_, err := r.d.s.Flush(contract.WithFlushFolder(r.ctx, "large"), testNS)
	if !contract.IsRouterFull(err) {
		t.Fatalf("the flush of what cannot fit: %v", err)
	}
	r.d.quiet() // the engine goes on
	r.d.there([]string{"p1", "large"}, "p1")
	if !r.d.s.Behind(testNS, "large") {
		t.Fatal("nothing says that the project is only here")
	}
	if h.used-before > 100 {
		t.Fatalf("%d bytes of the last part went to a project that cannot fit", h.used-before)
	}
}

// All contents of a project go before its first commit. So when the day ends in it, or something else took the room, no
// other device gets half of it, and it goes on where it was.
func TestAProjectGoesWholeOrWaitsWhole(t *testing.T) {
	for _, why := range []contract.WaitReason{contract.WaitForDay, contract.WaitForRoom} {
		t.Run(string(why), func(t *testing.T) {
			r, h := newFullRig(t, 100*gb, func(d *device) { d.project("p1", gb, 1) })
			for i := range 40 { // more than one part of putFirst
				r.d.write(fmt.Sprintf("big/%d.bin", i), text(fmt.Sprint(i), gb))
			}
			r.d.write("big/.git/HEAD", "ref: refs/heads/main\n")
			var puts atomic.Int64 // several at the same time
			r.d.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
				if puts.Add(1) > 1 {
					return nil
				}
				h.change(func() {
					if h.resetAt = r.clk.Now().Add(5 * time.Hour); why == contract.WaitForRoom {
						h.resetAt, h.budget = time.Time{}, h.used+h.reserve
					}
				})
				return nil
			}
			r.e.notify([]string{"big"}, false)
			r.until("the refusal", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.waiting() != nil })
			r.d.there([]string{"p1", "big"}, "p1")
			if w := r.d.waiting(); w.For != why || w.Files != 41 {
				t.Fatalf("what waits: %+v", w)
			}
			if _, half := r.c.base.Blob(contract.SHA256Hex([]byte(text("0", gb)))); !half {
				t.Fatal("the refusal did not come in the middle of the project")
			}
			sent := h.used
			h.change(func() { h.resetAt, h.budget = r.clk.Now(), 100*gb })
			r.until("the rest", 10*time.Second, 6*time.Hour, r.allUp)
			r.d.there([]string{"p1", "big"}, "p1", "big")
			if again := h.used - sent; again > 41*gb-(sent-gb) {
				t.Fatalf("%d bytes went after the wait, %d before it", again, sent)
			}
		})
	}
}

// What an agent makes on a server is nowhere else, so it does not wait as a first copy does: the last part of the room is
// for it, and when that is full too the flush says so.
func TestANewFolderOnAServerDoesNotWait(t *testing.T) {
	r, h := newFullRig(t, 2*gb, func(d *device) { d.project("p1", gb, 1) })
	h.change(func() { h.budget = h.used + h.reserve })
	m := r.c.device("Gpu", contract.DeviceMachine, withClock(r.clk))
	s := &retryRig{t: t, ctx: r.ctx, c: r.c, clk: r.clk, d: m, e: m.s.engine(testNS)}
	m.project("results", gb/4, 0)
	s.e.notify([]string{"results"}, false)
	s.until("the folder", 100*time.Millisecond, 3*time.Second, func() bool { whole, _ := m.whole("results"); return whole })
	r.d.apply()
	r.d.mustRead("results/a.txt", text("results/a.txt", gb/8))
	h.change(func() { h.budget = h.used })
	m.write("more/a.txt", "of the next run")
	if _, err := m.s.Flush(contract.WithFlushChanges(r.ctx), testNS); !contract.IsRouterFull(err) {
		t.Fatalf("a flush that left something on the server: %v", err)
	}
	if p := m.s.PendingPaths(testNS); !slices.Equal(p, []string{"more"}) || !m.s.Behind(testNS, "more") || m.s.Behind(testNS, "results") {
		t.Fatalf("what is only on the server: %v", p)
	}
}

// A new project of an agent on a server goes whole, like every first copy: when the room ends in the middle of it, no other
// machine gets half of it, and a file that was moved into it stays where it was. Everything else that the server has goes
// on, and so does a session there whose own project is up.
func TestANewProjectOnAServerGoesWhole(t *testing.T) {
	for name, room := range map[string]int64{"in its files": gb, "after its files": 2*gb + 100} {
		t.Run(name, func(t *testing.T) {
			r, h := newFullRig(t, 4*gb, func(d *device) { d.project("p1", gb, 1) })
			m := r.c.device("Gpu", contract.DeviceMachine, withClock(r.clk))
			h.change(func() { h.budget = h.used + room })
			m.project("clone", 2*gb, 0)
			if err := os.Rename(m.abs("p1/src/b.txt"), m.abs("clone/src/of-p1.txt")); err != nil {
				t.Fatal(err)
			}
			for i, f := range []struct {
				ctx  context.Context
				fits bool
			}{
				{r.ctx, false}, {contract.WithFlushChanges(r.ctx), false},
				{contract.WithFlushFolder(r.ctx, "clone/src"), false}, {contract.WithFlushFolder(r.ctx, "p1"), true},
			} {
				edit := fmt.Sprint("edit ", i)
				m.write("p1/a.txt", edit)
				if _, err := m.s.Flush(f.ctx, testNS); f.fits && err != nil || !f.fits && !contract.IsRouterFull(err) {
					t.Fatalf("flush %d while a project stays on the server: %v", i, err)
				}
				if p := m.s.PendingPaths(testNS); !slices.Equal(p, []string{"clone", "p1/src/b.txt"}) {
					t.Fatalf("what is only on the server after flush %d: %v", i, p)
				}
				r.d.apply()
				r.d.mustRead("p1/a.txt", edit)
			}
			s := &retryRig{t: t, ctx: r.ctx, c: r.c, clk: r.clk, d: m, e: m.s.engine(testNS)}
			s.pause()
			s.edit("p1/a.txt", "live")
			s.until("the edit", 100*time.Millisecond, 3*time.Second, func() bool { return r.c.remoteContent("p1/a.txt") == "live" })
			if w := m.waiting(); w == nil || w.For != contract.WaitForRoom || w.Files != 5 || s.failed() {
				t.Fatalf("what waits on the server: %+v", w)
			}
			m.there([]string{"clone"})
			r.d.apply()
			if r.d.exists("clone") || !r.d.exists("p1/src/b.txt") {
				t.Fatal("the other machine has a part of the new project, or lost the file that moved into it")
			}

			h.change(func() { h.budget = 8 * gb })
			s.until("the rest", 10*time.Second, 11*time.Minute, s.allUp)
			m.there([]string{"clone", "p1"}, "clone", "p1")
			r.d.apply()
			r.d.mustRead("clone/src/of-p1.txt", text("p1/src/b.txt", gb/2))
			if r.d.exists("p1/src/b.txt") {
				t.Fatal("the file is at its old place too")
			}
		})
	}
}

// A repository appears around a project that waits: what waited goes on waiting as the project that it was.
func TestARepositoryAroundAProjectThatWaits(t *testing.T) {
	r, h := newFullRig(t, 2*gb, func(d *device) {
		d.project("p1", gb, 1)
		d.project("work/large", 5*gb, 2)
	})
	r.d.write("work/.git/HEAD", "ref: refs/heads/main\n")
	r.d.write("work/notes.txt", "small")
	r.e.notify([]string{"work/.git", "work/notes.txt"}, false)
	r.advance(time.Minute, time.Second)
	r.d.there([]string{"p1", "work/large"}, "p1")
	if got := r.c.remoteContent("work/notes.txt"); got != "small" {
		t.Fatalf("the new repository does not go: %q", got)
	}
	r.d.quiet()
	if w := r.d.waiting(); w == nil || w.For != contract.WaitForRoom || w.Files != 4 {
		t.Fatalf("what waits: %+v", w)
	}
	h.change(func() { h.budget = 20 * gb })
	r.until("the rest", 10*time.Second, 11*time.Minute, r.allUp)
	r.d.there([]string{"p1", "work"}, "p1", "work")
}

// While projects wait, each look asks for one content and not for all of them: on a bucket every one is a read that
// counts (config.md §9).
func TestAWaitAsksForOneContent(t *testing.T) {
	r, h := newFullRig(t, 3*gb, eight)
	asked := func() (n int) {
		h.change(func() { n, h.asks = h.asks, 0 })
		return n
	}
	if n := asked(); n != 8*4 && n != 8*4+1 { // and one for the rescan with which the device begins, unless that is its first look
		t.Fatalf("the first look asked for %d contents", n)
	}
	r.advance(time.Hour, 10*time.Second)
	if n := asked(); n < 5 || n > 6 {
		t.Fatalf("%d contents were asked for in an hour in which nothing changed", n)
	}
	h.change(func() { h.budget = 20 * gb })
	r.until("the rest", 10*time.Second, 11*time.Minute, r.allUp)
	if n := asked(); n != 1 {
		t.Fatalf("%d contents were asked for again once there was room", n)
	}
}

// A device is killed in the middle of a first copy. It goes on with that project first, though another was used later.
func TestAFirstCopyThatWasCutGoesOn(t *testing.T) {
	r, h := newFullRig(t, 5*gb/2, func(d *device) {})
	r.d.project("begun", 2*gb, 2)
	saved := filepath.Join(t.TempDir(), "sync.db")
	commits := 0
	r.d.st.onCommit = func(req contract.CommitRequest) error {
		if commits++; commits == 2 { // after the files, before the refs
			data, err := os.ReadFile(filepath.Join(r.d.stateDir, "sync.db"))
			if err == nil {
				err = os.WriteFile(saved, data, 0o600)
			}
			if err != nil {
				t.Error(err)
			}
		}
		if commits > 1 {
			return routerDown()
		}
		return nil
	}
	r.e.notify([]string{"begun"}, false)
	r.until("the cut", 100*time.Millisecond, 10*time.Second, func() bool { return commits > 1 })
	r.d.stop()
	if err := os.Rename(saved, filepath.Join(r.d.stateDir, "sync.db")); err != nil {
		t.Fatal(err)
	}
	if whole, part := r.d.whole("begun"); whole || !part {
		t.Fatalf("the first copy was not cut: whole %v, a part %v", whole, part)
	}
	r.d.st.onCommit = nil
	r.d.project("newer", gb, 0)
	h.sent()
	r.d.start()
	r.d.there([]string{"begun", "newer"}, "begun")
	r.d.quiet()
	h.change(func() { h.budget = 20 * gb })
	r.e = r.d.s.engine(testNS)
	r.until("the rest", 10*time.Second, 11*time.Minute, r.allUp)
	r.d.there([]string{"begun", "newer"}, "begun", "newer")
}

// halfCopy leaves the first copy of the project begun with its files and without its refs in the router, which has no more room.
func halfCopy(t *testing.T, r *retryRig, h *fullHub) {
	t.Helper()
	commits := 0
	r.d.st.onCommit = func(contract.CommitRequest) error {
		if commits++; commits > 1 { // after the files, before the refs
			return routerDown()
		}
		return nil
	}
	r.d.project("begun", gb, 2)
	r.e.notify([]string{"begun"}, false)
	r.until("the cut", 100*time.Millisecond, 10*time.Second, func() bool { return commits > 1 })
	if whole, part := r.d.whole("begun"); whole || !part {
		t.Fatalf("the first copy was not cut: whole %v, a part %v", whole, part)
	}
	h.change(func() { h.budget = 0 })
	r.d.st.onCommit = nil
}

// The first copy of a project was cut in the middle. Then the owner deletes it and gives its place to a project that the
// router has, with a new file for which there is no room. So the move waits with that first copy, however often the computer
// looks, and the router still hears of it: the project keeps its id (state.md §4.1, D-922).
func TestAProjectTakesThePlaceOfAFirstCopyThatWaits(t *testing.T) {
	r, h := newFullRig(t, 20*gb, func(d *device) {})
	router := newHub(r.d)
	r.d.write("keep.txt", "the space is never empty")
	r.d.project("old", gb/2, 3)
	r.e.notify([]string{"keep.txt", "old"}, false)
	r.until("the older project", 100*time.Millisecond, 10*time.Second, func() bool { return r.committed("old/.git/HEAD") && r.allUp() })
	first := router.ids()
	router.reset()
	halfCopy(t, r, h)
	r.d.remove("begun")
	r.d.mv("old", "begun")
	r.d.write("begun/new.bin", text("new", gb))
	r.e.notify([]string{"begun", "old"}, false)
	for i := range 3 {
		r.advance(5*time.Minute, 5*time.Second)
		if !r.committed("old/.git/HEAD") || r.d.waiting() == nil {
			t.Fatal("the project is not at its old place in the router, or nothing waits")
		}
		r.edit("begun/note.txt", fmt.Sprint(i))
	}
	h.change(func() { h.budget = 20 * gb })
	r.until("the project at its new place", 10*time.Second, 11*time.Minute, func() bool { return !r.committed("old") && r.allUp() })
	r.d.there([]string{"begun"}, "begun")
	router.want(t, first, []string{"begun <- old"}, map[string]string{"begun": "old"})
}

// The same, but the owner makes the project again at its place, with the same files and a new one for which there is no room.
// Another computer deletes the half copy that it got. The project here is another one, which nobody deleted: it keeps its
// files, and goes up whole once there is room.
func TestAProjectMadeAgainWhileItsFirstCopyWaits(t *testing.T) {
	r, h := newFullRig(t, 20*gb, func(d *device) {})
	r.edit("keep.txt", "the space is never empty")
	r.until("the first file", 100*time.Millisecond, 10*time.Second, func() bool { return r.committed("keep.txt") })
	halfCopy(t, r, h)
	other := r.c.device("Beta", contract.DeviceLaptop, withClock(r.clk))
	if !other.exists("begun/a.txt") {
		t.Fatal("the other computer has no half copy")
	}
	// Made beside the old one: in its place, a disk of Linux can give it the old one's inode, and it counts as that one.
	r.d.write("again/a.txt", text("begun/a.txt", gb/2))
	r.d.write("again/src/b.txt", text("begun/src/b.txt", gb/2))
	r.d.write("again/.git/HEAD", "ref: refs/heads/main\n")
	r.d.write("again/new.bin", text("new", gb))
	r.d.remove("begun")
	r.d.mv("again", "begun")
	r.e.notify([]string{"begun"}, false)
	r.advance(5*time.Minute, 5*time.Second)
	if r.d.waiting() == nil {
		t.Fatal("nothing waits")
	}
	other.remove("begun")
	other.flush()
	r.c.noEntry("begun/a.txt")
	r.d.apply()
	r.advance(5*time.Minute, 5*time.Second)
	want := []string{"begun/.git/HEAD", "begun/a.txt", "begun/new.bin", "begun/src/b.txt"}
	for _, p := range want {
		if !r.d.exists(p) {
			t.Errorf("%s is gone here", p)
		}
	}
	h.change(func() { h.budget = 20 * gb })
	r.until("the project", 10*time.Second, 11*time.Minute, r.allUp)
	other.apply()
	for _, p := range want {
		r.c.mustEntry(p)
		if !other.exists(p) {
			t.Errorf("%s is not on the other computer", p)
		}
	}
}

// A project that the router has moves into a new one for which there is no room, and another one takes its old place. The
// router hears of both at once, so both keep their ids. What changes in it later goes up as well, also after a restart, and
// nothing else of the new one does: no part of a repository that moved there either (state.md §2.5, D-994).
func TestAProjectMovesIntoOneThatWaits(t *testing.T) {
	r, h := newFullRig(t, 20*gb, func(d *device) {})
	router := newHub(r.d)
	r.d.write("keep.txt", "the space is never empty")
	r.d.project("api", gb/2, 3)
	r.d.project("web", gb/2, 4)
	r.d.project("shop", gb/2, 5)
	r.d.write("shop/lib/one.txt", "a part of shop")
	r.e.notify([]string{"keep.txt", "api", "web", "shop"}, false)
	r.until("the projects", 100*time.Millisecond, 10*time.Second, func() bool {
		return r.committed("api/.git/HEAD") && r.committed("web/.git/HEAD") && r.committed("shop/.git/HEAD") && r.allUp()
	})
	first := router.ids()
	router.reset()
	h.change(func() { h.budget = h.used + gb/4 }) // edits have room, first copies have none
	r.d.project("mono", gb, 0)
	r.d.mv("api", "mono/api")
	r.d.mv("web", "api")
	r.d.mv("shop/lib", "mono/lib")
	r.e.notify([]string{"mono", "api", "web", "shop"}, false)
	r.until("both moves", time.Second, time.Minute, func() bool { return r.committed("mono/api/.git/HEAD") && !r.committed("web") })
	router.want(t, first, []string{"api <- web", "mono/api <- api"}, map[string]string{"mono/api": "api", "api": "web", "shop": "shop"})
	waits := func(when string) {
		t.Helper()
		r.advance(time.Minute, time.Second)
		for _, p := range []string{"mono/a.txt", "mono/.git", "mono/lib"} {
			if r.committed(p) {
				t.Fatalf("%s: %s is in the router, and the rest of its project waits", when, p)
			}
		}
		if w := r.d.waiting(); w == nil || w.For != contract.WaitForRoom || w.Files != 5 {
			t.Fatalf("%s: what waits: %+v", when, w)
		}
		if !r.committed("shop/lib/one.txt") {
			t.Fatalf("%s: the only stored version of a file that waits went", when)
		}
		if r.d.s.Behind(testNS, "mono/api") || !r.d.s.Behind(testNS, "mono") {
			t.Fatalf("%s: a session in mono/api is behind %v, one in mono %v", when, r.d.s.Behind(testNS, "mono/api"), r.d.s.Behind(testNS, "mono"))
		}
		r.d.quiet()
	}
	waits("after the moves")
	r.edit("mono/api/a.txt", "edited while mono waits")
	r.edit("mono/api/new.txt", "made while mono waits")
	r.until("the edits", 100*time.Millisecond, 5*time.Second, func() bool {
		return r.committed("mono/api/new.txt") && r.c.remoteContent("mono/api/a.txt") == "edited while mono waits"
	})
	waits("after the edits")
	r.d.restart()
	r.e = r.d.s.engine(testNS)
	r.edit("mono/api/a.txt", "edited after a restart")
	r.until("the edit after a restart", 100*time.Millisecond, 5*time.Second, func() bool {
		return r.c.remoteContent("mono/api/a.txt") == "edited after a restart"
	})
	waits("after a restart")
	h.change(func() { h.budget = 20 * gb })
	r.until("the rest", 10*time.Second, 11*time.Minute, r.allUp)
	r.d.there([]string{"mono", "api", "shop"}, "mono", "api", "shop")
	r.c.noEntry("shop/lib")
	router.want(t, first, []string{"mono/lib <- shop/lib"}, map[string]string{"mono/api": "api", "api": "web", "shop": "shop", "mono": ""})
}

// What waits for room moves on, alone, with a folder around it or with a project in it that the router has. However often the
// computer looks, it is still new: nothing of it goes as something that cannot wait, which would end in an error for all
// projects. And the one that the router has keeps its id, and its edits go up (state.md §2.5, D-994).
func TestWhatWaitsMovesOn(t *testing.T) {
	cases := []struct {
		name  string
		steps func(d *device, look func())
		cut   bool   // the first copy of the project begun was cut before
		known string // where api is then, which the router has
		waits []string
		moves []string
		now   map[string]string
	}{
		{"a first copy that was cut", func(d *device, look func()) { d.mv("begun", "renamed") }, true, "api", []string{"renamed"},
			[]string{"renamed <- begun"}, map[string]string{"renamed": "", "api": "api", "web": "web", "shop": "shop"}},
		{"a first copy that was cut, and two others move up", func(d *device, look func()) {
			d.mv("begun", "renamed")
			d.mv("web", "begun")
			d.mv("shop", "web")
		}, true, "api", []string{"renamed"}, []string{"begun <- web", "renamed <- begun stale", "web <- shop"},
			map[string]string{"renamed": "", "api": "api", "begun": "web", "web": "shop"}},
		{"with a project in it", func(d *device, look func()) {
			d.repo("mono")
			d.mv("api", "mono/api")
			look()
			d.mv("mono", "suite")
		}, false, "suite/api", []string{"suite"}, []string{"mono/api <- api", "suite <- mono"},
			map[string]string{"suite": "", "suite/api": "api", "web": "web", "shop": "shop"}},
		{"with a project in it, and another one takes its place", func(d *device, look func()) {
			d.repo("mono")
			d.mv("api", "mono/api")
			look()
			d.mv("mono", "suite")
			d.mv("web", "mono")
		}, false, "suite/api", []string{"suite"}, []string{"mono <- web", "mono/api <- api", "suite <- mono"},
			map[string]string{"suite": "", "suite/api": "api", "mono": "web", "shop": "shop"}},
		{"only a folder in it", func(d *device, look func()) {
			d.repo("mono")
			d.mkdir("mono/packages")
			d.mv("api", "mono/packages/api")
			look()
			d.mv("mono/packages", "mono/pkgs")
		}, false, "mono/pkgs/api", []string{"mono"}, []string{"mono/packages/api <- api", "mono/pkgs <- mono/packages"},
			map[string]string{"mono": "", "mono/pkgs/api": "api", "web": "web", "shop": "shop"}},
		{"a folder without git", func(d *device, look func()) {
			d.write("jobs/big.bin", text("jobs", 2*gb))
			d.mv("api", "jobs/api")
			look()
			d.mv("jobs", "tasks")
		}, false, "tasks/api", []string{"tasks"}, []string{"jobs/api <- api", "tasks <- jobs"},
			map[string]string{"tasks/api": "api", "web": "web", "shop": "shop"}},
		{"a folder that becomes a repository", func(d *device, look func()) {
			d.write("jobs/big.bin", text("jobs", 2*gb))
			d.mv("api", "jobs/api")
			look()
			d.repo("jobs")
			look()
			d.remove("jobs/.git")
			look()
			d.repo("jobs")
		}, false, "jobs/api", []string{"jobs"}, []string{"jobs/api <- api"},
			map[string]string{"jobs": "", "jobs/api": "api", "web": "web", "shop": "shop"}},
		{"with the folder around it", func(d *device, look func()) {
			d.repo("work/mono")
			look()
			d.mv("work", "desk")
		}, false, "api", []string{"desk/mono"}, []string{"desk <- work"},
			map[string]string{"desk/mono": "", "api": "api", "web": "web", "shop": "shop"}},
		{"a project moves out of it, and a new one is at its place", func(d *device, look func()) {
			d.repo("mono")
			d.mv("api", "mono/api")
			look()
			d.mv("mono/api", "last")
			d.repo("mono/api")
			d.write("mono/api/big.bin", text("mono/api", 2*gb))
		}, false, "last", []string{"mono", "mono/api"}, []string{"last <- mono/api", "mono/api <- api"},
			map[string]string{"mono": "", "mono/api": "", "last": "api", "web": "web", "shop": "shop"}},
		{"a first copy that was cut, to the place of the project that took its own", func(d *device, look func()) {
			d.mv("begun", "renamed")
			look()
			d.mv("api", "begun")
			look()
			d.mv("renamed", "api")
		}, true, "begun", []string{"api"}, []string{"api <- begun stale", "begun <- api"},
			map[string]string{"api": "", "begun": "api", "web": "web", "shop": "shop"}},
		{"a first copy that was cut, there and back with a project in it", func(d *device, look func()) {
			d.mv("api", "begun/api")
			look()
			d.mv("begun", "renamed")
			look()
			d.mv("renamed", "begun")
		}, true, "begun/api", []string{"begun"}, []string{"begun <- renamed", "begun/api <- api", "renamed <- begun"},
			map[string]string{"begun": "", "begun/api": "api", "web": "web", "shop": "shop"}},
		{"a project takes its place, and leaves one that moves too", func(d *device, look func()) {
			d.mv("web", "api/web")
			d.mv("begun", "renamed")
			look()
			d.mv("api/web", "begun")
			d.mv("api", "last")
		}, true, "last", []string{"renamed"}, []string{"api/web <- web", "begun <- api/web", "last <- api", "renamed <- begun stale"},
			map[string]string{"renamed": "", "last": "api", "begun": "web", "shop": "shop"}},
		{"a folder around it whose bare folder is up", func(d *device, look func()) {
			d.write("jobs/big.bin", text("jobs", 2*gb))
			d.repo("jobs/mono")
			d.write("jobs/mono/big.bin", text("jobs/mono", 2*gb))
			d.mv("api", "jobs/mono/api")
			look()
			d.mv("jobs/mono/api", "jobs/api")
			look()
			d.mv("jobs", "tasks")
		}, false, "tasks/api", []string{"tasks", "tasks/mono"}, []string{"jobs/api <- jobs/mono/api", "jobs/mono/api <- api", "tasks <- jobs", "tasks/mono <- jobs/mono"},
			map[string]string{"tasks/api": "api", "tasks/mono": "", "web": "web", "shop": "shop"}},
		{"one of two takes the place of the other", func(d *device, look func()) {
			d.repo("mono")
			d.repo("mono/part")
			d.mv("api", "mono/part/api")
			look()
			d.mv("mono", "last")
			d.mv("last/part", "mono")
		}, false, "mono/api", []string{"mono", "last"}, []string{"last <- mono stale", "mono <- mono/part", "mono/part/api <- api"},
			map[string]string{"mono": "", "mono/api": "api", "last": "", "web": "web", "shop": "shop"}},
		{"in a folder that the router has, which moves into another new one", func(d *device, look func()) {
			d.mv("api", "work/api")
			d.repo("work/two")
			d.write("work/two/big.bin", text("work/two", 2*gb))
			look()
			d.repo("mono")
			d.mv("work", "mono/work")
		}, false, "mono/work/api", []string{"mono", "mono/work/two"}, []string{"mono/work <- work", "work/api <- api"},
			map[string]string{"mono": "", "mono/work/api": "api", "mono/work/two": "", "web": "web", "shop": "shop"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, h := newFullRig(t, 20*gb, func(d *device) {})
			router := newHub(r.d)
			r.d.write("keep.txt", "the space is never empty")
			r.d.write("work/notes.txt", "a folder without git that the router has")
			for i, p := range []string{"api", "web", "shop"} {
				r.d.project(p, gb/2, 3+i)
			}
			look := func() {
				t.Helper()
				paths, err := filepath.Glob(r.d.abs("*"))
				if err != nil {
					t.Fatal(err)
				}
				for i, p := range paths {
					paths[i] = filepath.Base(p)
				}
				r.e.notify(append(paths, "begun", "mono", "jobs", "work", "mono/packages", "mono/api"), false)
				r.advance(20*time.Second, time.Second)
			}
			look()
			first := router.ids()
			router.reset()
			if tc.cut {
				halfCopy(t, r, h)
				r.d.write("begun/big.bin", text("begun", 2*gb))
			}
			h.change(func() { h.budget = h.used + gb/4 }) // edits have room, first copies have none
			r.advance(20*time.Second, time.Second)
			tc.steps(r.d, func() {
				for _, p := range []string{"mono", "work/mono"} {
					if r.d.exists(p) {
						r.d.write(p+"/big.bin", text(p, 2*gb))
					}
				}
				look()
			})
			look()
			for i := range 3 {
				edit := fmt.Sprint("edit ", i)
				r.edit(tc.known+"/a.txt", edit)
				for _, p := range tc.waits {
					r.edit(p+"/note.txt", edit)
				}
				r.advance(20*time.Second, time.Second)
				if st := r.d.s.Status()[0]; st.LastError != nil || st.Waiting == nil {
					t.Fatalf("look %d: what waits: %+v, an error: %+v", i, st.Waiting, st.LastError)
				}
				if !r.committed(tc.known+"/a.txt") || r.c.remoteContent(tc.known+"/a.txt") != edit || r.d.s.Behind(testNS, tc.known) {
					t.Fatalf("look %d: an edit of a project that the router has waits", i)
				}
				if now := router.ids(); now[tc.known] != first["api"] {
					t.Fatalf("look %d: that project is another one in the router: %v, was %v", i, now, first)
				}
				for _, p := range tc.waits {
					if r.committed(p+"/big.bin") || r.committed(p+"/note.txt") || !r.d.s.Behind(testNS, p) {
						t.Fatalf("look %d: a part of %s is up, or nothing says that it waits", i, p)
					}
				}
			}
			r.d.quiet()
			h.change(func() { h.budget = 40 * gb })
			r.until("the rest", 10*time.Second, 11*time.Minute, r.allUp)
			r.d.there(append(tc.waits, tc.known), append(tc.waits, tc.known)...)
			router.want(t, first, tc.moves, tc.now)
		})
	}
}

// A small new project goes up in a folder without git that waits for room. From then on it is one that the router has: its
// edits go up and it keeps its id, also when that folder moves there and back.
func TestASmallProjectInAFolderThatWaits(t *testing.T) {
	r, h := newFullRig(t, 20*gb, func(d *device) {})
	router := newHub(r.d)
	r.d.write("keep.txt", "the space is never empty")
	r.e.notify([]string{"keep.txt"}, false)
	r.until("the first file", 100*time.Millisecond, 10*time.Second, func() bool { return r.committed("keep.txt") && r.allUp() })
	h.change(func() { h.budget = h.used + gb })
	r.d.write("jobs/big.bin", text("jobs", 4*gb))
	r.d.repo("jobs/small")
	r.e.notify([]string{"jobs"}, false)
	r.until("the small project", time.Second, 11*time.Minute, func() bool { return r.committed("jobs/small/README.md") })
	r.advance(20*time.Second, time.Second)
	id, at := router.ids()["jobs/small"], "jobs"
	for _, to := range []string{"tasks", "jobs", "tasks"} {
		r.d.mv(at, to)
		r.e.notify([]string{at, to}, false)
		r.advance(20*time.Second, time.Second)
		at = to
		r.edit(at+"/small/README.md", "edited in "+at)
		r.edit(at+"/small/new.md", "new in "+at)
		r.advance(20*time.Second, time.Second)
		if !r.committed(at+"/small/new.md") || r.c.remoteContent(at+"/small/README.md") != "edited in "+at || r.d.s.Behind(testNS, at+"/small") {
			t.Fatalf("in %s an edit of the small project waits", at)
		}
		if now := router.ids(); id == 0 || now[at+"/small"] != id {
			t.Fatalf("in %s it is another one in the router: %v, was %d", at, now, id)
		}
		if r.committed(at+"/big.bin") || !r.d.s.Behind(testNS, at) {
			t.Fatalf("in %s the large file is up, or nothing says that it waits", at)
		}
		r.d.quiet()
	}
}

// The same, and the device is killed when the commit with the bare folder of the new project went through. After it the
// new project is still one that waits, though the router has its folder.
func TestAKillAfterAMoveIntoOneThatWaits(t *testing.T) {
	r, h := newFullRig(t, 20*gb, func(d *device) {})
	router := newHub(r.d)
	r.d.write("keep.txt", "the space is never empty")
	r.d.project("api", gb/2, 3)
	r.e.notify([]string{"keep.txt", "api"}, false)
	r.until("the project", 100*time.Millisecond, 10*time.Second, func() bool { return r.committed("api/.git/HEAD") && r.allUp() })
	first := router.ids()
	router.reset()
	h.change(func() { h.budget = h.used + gb/4 })
	saved, commits := filepath.Join(t.TempDir(), "sync.db"), 0
	r.d.st.onCommit = func(contract.CommitRequest) error {
		if commits++; commits > 1 {
			return routerDown()
		}
		data, err := os.ReadFile(filepath.Join(r.d.stateDir, "sync.db"))
		if err == nil {
			err = os.WriteFile(saved, data, 0o600)
		}
		if err != nil {
			t.Error(err)
		}
		return nil
	}
	r.d.project("mono", gb, 0)
	r.d.mv("api", "mono/api")
	r.e.notify([]string{"mono", "api"}, false)
	r.until("the kill", 100*time.Millisecond, 10*time.Second, func() bool { return commits > 1 })
	r.d.stop()
	if err := os.Rename(saved, filepath.Join(r.d.stateDir, "sync.db")); err != nil {
		t.Fatal(err)
	}
	r.d.st.onCommit = nil
	r.d.start()
	r.e = r.d.s.engine(testNS)
	r.until("the project at its new place", time.Second, time.Minute, func() bool { return r.committed("mono/api/.git/HEAD") && !r.committed("api") })
	r.advance(time.Minute, time.Second)
	if w := r.d.waiting(); w == nil || w.Files != 4 || r.committed("mono/a.txt") || r.committed("mono/.git") {
		t.Fatalf("the new project does not wait as a whole: %+v", w)
	}
	r.d.quiet()
	h.change(func() { h.budget = 20 * gb })
	r.until("the rest", 10*time.Second, 11*time.Minute, r.allUp)
	r.d.there([]string{"mono"}, "mono")
	router.want(t, first, []string{"mono/api <- api"}, map[string]string{"mono/api": "api", "mono": ""})
}

// A project waits at the place of a first copy that was cut (TestAProjectTakesThePlaceOfAFirstCopyThatWaits). Another one
// takes its old place: then both moves are told at once, and nobody takes the one for the other.
func TestAMoveThatWaitsGoesBeforeItsPlaceIsTaken(t *testing.T) {
	r, h := newFullRig(t, 20*gb, func(d *device) {})
	router := newHub(r.d)
	r.d.write("keep.txt", "the space is never empty")
	r.d.project("old", gb/2, 3)
	r.d.project("other", gb/2, 4)
	r.e.notify([]string{"keep.txt", "old", "other"}, false)
	r.until("the older projects", 100*time.Millisecond, 10*time.Second, func() bool {
		return r.committed("old/.git/HEAD") && r.committed("other/.git/HEAD") && r.allUp()
	})
	first := router.ids()
	router.reset()
	halfCopy(t, r, h)
	r.d.remove("begun")
	r.d.mv("old", "begun")
	r.d.write("begun/new.bin", text("new", gb))
	r.e.notify([]string{"begun", "old"}, false)
	r.advance(5*time.Minute, 5*time.Second)
	if !r.committed("old/.git/HEAD") || r.d.waiting() == nil {
		t.Fatal("the project is not at its old place in the router, or nothing waits")
	}
	r.d.mv("other", "old")
	r.e.notify([]string{"old", "other"}, false)
	r.advance(5*time.Minute, 5*time.Second)
	h.change(func() { h.budget = 20 * gb })
	r.until("both projects at their new places", 10*time.Second, 11*time.Minute, func() bool {
		return r.committed("begun/new.bin") && r.committed("old/.git/HEAD") && !r.committed("other") && r.allUp()
	})
	r.d.there([]string{"begun", "old"}, "begun", "old")
	router.want(t, first, []string{"begun <- old", "old <- other"}, map[string]string{"begun": "old", "old": "other"})
}

// Two computers have the same folder. What one of them brought does not wait on the other one, nothing is there twice, and
// the rest arrives on both.
func TestTwoComputersWithTheSameFolder(t *testing.T) {
	r, h := newFullRig(t, 3*gb, eight)
	b := r.c.device("Beta", contract.DeviceLaptop, withClock(r.clk), withBefore(eight))
	for _, d := range []*device{r.d, b} {
		d.there(eightNames, "p1", "p2")
		d.quiet()
		if w := d.waiting(); w == nil || w.Files != 6*4 {
			t.Fatalf("%s: what waits: %+v", d.name, w)
		}
	}
	h.change(func() { h.budget = 20 * gb })
	r.d.rescan() // he asks for it on one of them
	r.d.there(eightNames, eightNames...)
	b.apply()
	if w := b.waiting(); w != nil {
		t.Fatalf("%s still waits with what is there: %+v", b.name, w)
	}
	for _, d := range []*device{r.d, b} {
		d.flush()
		for _, p := range eightNames {
			if got := d.conflictCopies(p, "a.txt"); len(got) != 0 {
				t.Fatalf("%s has conflict copies: %v", d.name, got)
			}
		}
	}
	r.d.there(eightNames, eightNames...)
}

// Files and folders move between a project that is there and one that waits, both ways. What was at the old place stays
// in the router until the new place is there.
func TestMovesBetweenProjectsThereAndWaiting(t *testing.T) {
	r, h := newFullRig(t, 3*gb, func(d *device) {
		d.project("there", gb, 1)
		d.write("there/out.txt", "moves out")
		d.write("there/dir/one.txt", "a folder of one")
		d.project("waits", 5*gb, 2)
		d.write("waits/in.txt", "moves in")
	})
	names := []string{"there", "waits"}
	r.d.there(names, "there")
	move := func(from, to string) {
		t.Helper()
		if err := os.Rename(r.d.abs(from), r.d.abs(to)); err != nil {
			t.Fatal(err)
		}
		r.e.notify([]string{from, to}, false)
	}
	move("waits/in.txt", "there/in.txt")
	r.until("the file that moved in", 100*time.Millisecond, 3*time.Second, func() bool { _, ok := r.c.entry("there/in.txt"); return ok })
	move("there/out.txt", "waits/out.txt")
	move("there/dir/one.txt", "waits/one.txt")
	r.d.remove("there/dir")
	r.e.notify([]string{"there/dir"}, false)
	r.advance(5*time.Minute, 5*time.Second)
	if got := r.c.remoteContent("there/out.txt") + "|" + r.c.remoteContent("there/dir/one.txt"); got != "moves out|a folder of one" {
		t.Fatalf("the only stored version went: %q", got)
	}
	r.d.quiet()
	r.d.restart() // it is found again
	r.e = r.d.s.engine(testNS)
	if got := r.c.remoteContent("there/out.txt"); got != "moves out" {
		t.Fatalf("the only stored version went at a start: %q", got)
	}

	h.change(func() { h.budget = 20 * gb })
	r.until("the rest", 10*time.Second, 11*time.Minute, r.allUp)
	r.d.there(names, names...)
	r.c.noEntry("there/out.txt")
	r.c.noEntry("there/dir")
	if g := r.d.s.Guards(); len(g) != 0 {
		t.Fatalf("a move asks the owner: %+v", g)
	}
}

// Work does not wait for a first copy that runs: an edit goes between two parts of its contents, and between two of its
// commits.
func TestAnEditGoesBeforeAFirstCopyThatRuns(t *testing.T) {
	for _, in := range []string{"its contents", "its commits"} {
		t.Run(in, func(t *testing.T) {
			r, h := newFullRig(t, 200*gb, func(d *device) { d.project("p1", gb, 1) })
			size, files := 80*gb, 0 // more than two parts of putFirst
			if in == "its commits" {
				size, files = gb, 2*firstPutCount
			}
			r.d.project("p2", size, 2)
			for i := range files {
				r.d.write(fmt.Sprintf("p2/f%d.txt", i), fmt.Sprint(i))
			}
			r.d.project("p3", gb, 3)
			var once gosync.Once
			edit := func() error {
				once.Do(func() {
					r.edit("p1/a.txt", "meanwhile")
					r.d.setMtime("p1/a.txt", r.clk.Now()) // else it is still being written, on this clock
					r.clk.Advance(time.Second)
				})
				return nil
			}
			if in == "its contents" {
				r.d.st.onPutBlobs = func(context.Context, []contract.BlobSource) error { return edit() }
			} else {
				r.d.st.onCommit = func(req contract.CommitRequest) error {
					if strings.HasPrefix(req.Changes[0].Path, "p2") {
						return edit()
					}
					return nil
				}
			}
			h.change(func() { h.asks = 0 })
			r.e.notify([]string{"p2", "p3"}, false)
			r.until("the first copies", 100*time.Millisecond, 10*time.Second, func() bool { w, _ := r.d.whole("p3"); return w })
			paths := r.d.st.committedPaths()
			last := func(prefix string) (at int) {
				for i, p := range paths {
					if strings.HasPrefix(p, prefix) {
						at = i
					}
				}
				return at
			}
			if last("p1/a.txt") > last("p2/") {
				t.Fatalf("the edit waited for the first copy: %v", paths)
			}
			r.d.there([]string{"p1", "p2", "p3"}, "p1", "p2", "p3")
			chunks := 2*max(1, size/2/contract.ChunkMaxBytes) + 2 + files + 4 + 1 // of p2 and p3, and the edit
			if h.asks > chunks {
				t.Fatalf("%d contents were asked for, there are %d", h.asks, chunks)
			}
		})
	}
}

// Also the last part of the room is full. That is an error, and it is asked for again now and then, not at every pass.
// Everything keeps its order: the old name of a file that got a new one stays in the router until the new one is there.
func TestWhenNothingFitsAnyMore(t *testing.T) {
	r, h := newFullRig(t, 3*gb, func(d *device) {
		d.project("p1", gb, 1)
		d.write("p1/notes.md", "the notes of a year")
	})
	h.change(func() { h.budget = 1 })
	h.sent()
	r.edit("p1/a.txt", "first")
	r.until("the refusal", 100*time.Millisecond, 5*time.Second, r.failed)
	if e := r.d.s.Status()[0].LastError; e.Code != contract.CodeInsufficientStorage {
		t.Fatalf("the error: %+v", e)
	}
	h.sent()
	for i := range 6 {
		r.edit("p1/more.txt", fmt.Sprintf("edit %d", i))
		r.advance(10*time.Minute, 20*time.Second)
	}
	if all, _ := h.sent(); all < 6 || all > 2*7 { // a check and a put each time
		t.Fatalf("%d requests in an hour on a full router", all)
	}
	r.d.remove("p1/notes.md")
	r.d.write("p1/notes-2.md", "the notes of a year, and a line")
	r.e.notify([]string{"p1/notes.md", "p1/notes-2.md"}, false)
	r.advance(25*time.Minute, 10*time.Second)
	if _, ok := r.c.entry("p1/more.txt"); ok {
		t.Fatal("something was stored on a full router")
	}
	if got := r.c.remoteContent("p1/notes.md"); got != "the notes of a year" {
		t.Fatalf("the notes are only here: %q", got)
	}
	if !r.d.s.Behind(testNS, "p1") {
		t.Fatal("nothing says that changes of the project are only here")
	}
	h.change(func() { h.budget = 20 * gb })
	r.until("the edits", 10*time.Second, 11*time.Minute, func() bool { return !r.failed() })
	r.d.there([]string{"p1"}, "p1")
	r.c.noEntry("p1/notes.md")
	if r.d.s.Behind(testNS, "p1") {
		t.Fatal("the project is there, and is said to be only here")
	}
}

// The same on a day that is used up for everything: nothing is asked before it ends.
func TestWhenTheDayIsUsedUpForAll(t *testing.T) {
	r, h := newFullRig(t, 3*gb, func(d *device) { d.project("p1", gb, 1) })
	h.change(func() { h.resetAt, h.dayNow = r.clk.Now().Add(2*time.Hour), true })
	r.edit("p1/a.txt", "at night")
	r.until("the refusal", 100*time.Millisecond, 5*time.Second, r.failed)
	h.sent()
	for range 11 {
		r.edit("p1/more.txt", r.clk.Now().String())
		r.advance(10*time.Minute, time.Minute)
	}
	if all, _ := h.sent(); all != 0 {
		t.Fatalf("%d requests before the day ended", all)
	}
	r.until("the edits", 10*time.Second, 15*time.Minute, func() bool { return !r.failed() })
	r.d.there([]string{"p1"}, "p1")
}

// dayClock is the clock of a computer that slept for `by`, or that was set by so much: the time of day is another one, and
// the reading by which Go compares two moments stands still, as the timers do.
type dayClock struct {
	*fakes.Clock
	by atomic.Int64
}

func (c *dayClock) Now() time.Time {
	now := c.Clock.Now()
	at := now.Add(time.Duration(c.by.Load()))
	reading := func(t *time.Time) *int64 { return &(*[2]int64)(unsafe.Pointer(t))[1] }
	*reading(&at) = *reading(&now)
	return at
}

// An edit that waits for the next day goes up when that begins, by the clock on the wall.
func TestAnEditGoesUpWithTheNewDay(t *testing.T) {
	const hour = time.Hour
	begin := func(t *testing.T) (r *retryRig, h *fullHub, clk *dayClock, up func() bool) {
		c := newCluster(t)
		clk = &dayClock{Clock: fakes.NewClock(time.Now())}
		h = c.full(100*gb, gb, clk.Clock)
		h.tell()
		d := c.device("Alpha", contract.DeviceLaptop, withClock(clk), withFiles(map[string]string{"a.txt": "a"}))
		r = &retryRig{t: t, ctx: testCtx(t), c: c, clk: clk.Clock, d: d, e: d.s.engine(testNS)}
		h.change(func() { h.resetAt, h.dayNow = r.clk.Now().Add(3*hour), true })
		r.edit("a.txt", "an evening's work")
		r.until("the refusal", 100*time.Millisecond, 5*time.Second, r.failed)
		h.sent()
		r.advance(hour, time.Minute)
		var wake, at time.Time
		if err := r.e.call(r.ctx, func(context.Context) error {
			wake, at = r.e.nextWake(), r.e.retryAt
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if at != at.Round(0) { // == compares the other reading too
			t.Errorf("the end of the wait has the reading that stands still in a sleep: %v", at)
		}
		if in := wake.Sub(clk.Now()); in > contract.ReconnectMaxMs*time.Millisecond {
			t.Errorf("the next look at the clock is %v away", in)
		}
		if all, _ := h.sent(); all != 0 {
			t.Errorf("%d requests before the day ended", all)
		}
		return r, h, clk, func() bool { return c.remoteContent("a.txt") == "an evening's work" }
	}
	t.Run("the computer slept over it", func(t *testing.T) {
		r, h, clk, up := begin(t)
		clk.by.Store(int64(9 * hour))
		h.change(func() { h.resetAt = time.Time{} })
		r.until("the edit after the sleep", time.Second, 2*time.Minute, up)
	})
	t.Run("the platform begins it two minutes late", func(t *testing.T) {
		r, h, _, up := begin(t)
		r.advance(2*hour-time.Minute, time.Minute)
		h.change(func() { h.resetAt = h.resetAt.Add(24 * hour) }) // its no names the next midnight already
		r.advance(3*time.Minute, 10*time.Second)
		if all, _ := h.sent(); all == 0 {
			t.Fatal("nothing was asked when the day began")
		}
		h.change(func() { h.resetAt = time.Time{} })
		r.until("the edit in the new day", 10*time.Second, contract.UploadHoldRetryMs*time.Millisecond, up)
	})
	t.Run("the clock was ten hours ahead and is set", func(t *testing.T) {
		r, h, clk, up := begin(t)
		clk.by.Store(-int64(10 * hour))
		r.advance(2*hour-2*time.Minute, time.Minute)
		if all, _ := h.sent(); all > 2 { // a check and a put
			t.Errorf("%d requests before the day ended", all)
		}
		r.until("the edit in the new day", 10*time.Second, 5*time.Minute, up)
	})
}

// A router from before D-805 tells no room. Everything goes, and only its refusal makes a project wait: no longer the
// whole workspace.
func TestFirstCopiesOnAnOlderRouter(t *testing.T) {
	r, h := newFullRig(t, 3*gb, func(d *device) { d.project("p1", gb, 1) })
	h.change(func() { h.old, h.reserve, h.budget = true, 0, 2*gb+gb/4; h.tell() })
	r.d.project("p2", gb/2, 2)
	r.d.project("p3", 3*gb, 3)
	r.e.notify([]string{"p2", "p3"}, false)
	r.until("the refusal", 100*time.Millisecond, 5*time.Second, func() bool { return r.d.waiting() != nil })
	if w, _ := r.d.whole("p2"); !w {
		t.Fatal("the project that fits is not there")
	}
	r.d.quiet()
	there := 0
	for _, p := range []string{"p3/a.txt", "p3/src/b.txt"} { // either can be the first one
		half := contract.SHA256Hex([]byte(text(p, 3*gb/2)))
		if _, ok := r.c.base.Blob(half); ok {
			there++
			r.c.base.DropBlob(half) // the router's cleanup takes what no commit named (state.md §2.2)
		}
	}
	if there != 1 {
		t.Fatalf("the refusal did not come in the middle of the project: %d halves are there", there)
	}
	h.change(func() { h.budget = 20 * gb })
	r.edit("p1/a.txt", "an edit")
	r.until("the edit", 100*time.Millisecond, 3*time.Second, func() bool { return r.c.remoteContent("p1/a.txt") == "an edit" })
	r.until("the rest", 10*time.Second, 11*time.Minute, r.allUp)
	r.d.there([]string{"p1", "p2", "p3"}, "p1", "p2", "p3")
}

// A device that was updated has records and no list of first copies: the router has each of those projects, and a new
// file in one of them cannot wait.
func TestAfterTheUpdateProjectsAreThere(t *testing.T) {
	r, h := newFullRig(t, 3*gb, func(d *device) { d.project("p1", gb, 1) })
	if err := r.e.call(r.ctx, func(context.Context) error { r.e.meta.First, r.e.metaDirty = nil, true; return nil }); err != nil {
		t.Fatal(err)
	}
	h.change(func() { h.budget, h.reserve = 3*gb, 3*gb; h.tell() })
	r.d.restart()
	r.e = r.d.s.engine(testNS)
	r.edit("p1/new.txt", "after the update")
	r.until("the new file", 100*time.Millisecond, 3*time.Second, func() bool { _, ok := r.c.entry("p1/new.txt"); return ok })
}

// A rule that the owner takes back reaches a full router and one whose day is used up: it goes as an upload that cannot
// wait, also over a machine's version.
func TestARuleTakenBackOnAFullRouter(t *testing.T) {
	for _, over := range []bool{false, true} {
		t.Run(fmt.Sprintf("over a machine's version %v", over), func(t *testing.T) {
			var own []string
			if over {
				own = []string{npm}
			}
			c, l, m := shop(t, own...)
			h := c.full(gb, gb, contract.SystemClock)
			h.change(func() { h.resetAt = time.Now().Add(time.Hour); h.tell() })
			l.write("new/big.txt", text("big", gb))
			l.write(shopRules, allowing(ls))
			l.flush()
			c.noEntry("new/big.txt")
			m.apply()
			if got, _ := m.read(shopRules); strings.Contains(got, rm) {
				t.Fatalf("the machine still allows it: %s", got)
			}
		})
	}
}

// The client says which uploads can wait, and hears the room.
func TestStorageSaysWhatCanWait(t *testing.T) {
	answer := `{"missing":[],"room":7,"roomNow":9}`
	s, stub := newStubStorage(t, StorageOptions{}, func(w http.ResponseWriter, r *http.Request, body []byte, n int) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/missing"):
			_, _ = w.Write([]byte(answer))
		case strings.HasSuffix(r.URL.Path, "/batch"):
			fmt.Fprintf(w, `{"results":[{"sha256":%q,"status":"stored"},{"sha256":%q,"status":"stored"}]}`, contract.SHA256Hex([]byte("a")), contract.SHA256Hex([]byte("b")))
		default:
			fmt.Fprintf(w, `{"sha256":%q,"size":1}`, contract.SHA256Hex([]byte("a")))
		}
	})
	src := func(s string) contract.BlobSource { return blobOf([]byte(s)) }
	if _, known := s.Room(false); known {
		t.Error("a room before the first answer")
	}
	for _, now := range []bool{true, false} {
		ctx, before := contract.WithUpload(testCtx(t), now), len(stub.Calls())
		if _, err := s.MissingBlobs(ctx, []string{contract.SHA256Hex([]byte("a"))}); err != nil {
			t.Fatal(err)
		}
		if err := s.PutBlobs(ctx, []contract.BlobSource{src("a")}); err != nil {
			t.Fatal(err)
		}
		if err := s.PutBlobs(ctx, []contract.BlobSource{src("a"), src("b")}); err != nil {
			t.Fatal(err)
		}
		calls := stub.Calls()[before:]
		if len(calls) != 3 {
			t.Fatalf("%d calls", len(calls))
		}
		for _, c := range calls {
			// Nothing marks one that cannot wait: so did every version before.
			want := map[bool]string{true: "", false: contract.UploadHeaderWait}[now]
			if got := c.header.Get(contract.UploadHeader); got != want {
				t.Errorf("now %v: %s %s says %q", now, c.method, c.path, got)
			}
		}
	}
	for now, want := range map[bool]int64{false: 7, true: 9} {
		if free, known := s.Room(now); !known || free != want {
			t.Errorf("room, now %v: %d, %v", now, free, known)
		}
	}
	answer = `{"missing":[]}` // an older router took over
	if _, err := s.MissingBlobs(testCtx(t), []string{contract.SHA256Hex([]byte("a"))}); err != nil {
		t.Fatal(err)
	}
	for _, now := range []bool{false, true} {
		if _, known := s.Room(now); known {
			t.Errorf("now %v: a room though the last answer had none", now)
		}
	}
}
