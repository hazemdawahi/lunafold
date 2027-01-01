package sync

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
)

// The storm: three computers and two servers with the real file sync around the stand-in hub. A seed gives a list of steps:
// people save, rename and delete, also in the moment in which a version arrives; requests fail before or after the hub did the
// work; computers go offline, start again, join late, or are killed in the middle. Then everything heals, and this must hold:
//
//	sides   all have the same files, and nothing waits
//	LOST    every text that somebody left is on a disk or in the hub's history
//	GONE    the refs of a repository whose folder nobody deleted or renamed are there (TestStormCapitals)
//	UNDONE  what somebody deleted is not back
//	COPY    nobody has a conflict copy of a text that is not his
//	TEMP    no file of Lunafold's own is left behind
//	MOVES   no commit follows
//
// A failure names its seed and its steps. More of them, or one alone:
//
//	LUNAFOLD_SYNC_STORM_FROM=232 LUNAFOLD_SYNC_STORM_SEEDS=1 go test -run '^TestStorm$' ./internal/sync/

func TestStorm(t *testing.T) { runStorm(t, false, false, false) }

// TestStormCapitals is the storm in which people also change only the capitals of a file's or a folder's name, on a disk that takes the
// two for one place. All have the same capitals at the end, and everything else holds as before (D-1565). A repository is in c/d, where
// nobody works: its branches would go with the old name of a folder. LUNAFOLD_SYNC_STORM_FROM, _SEEDS and _STEPS are for this one too.
func TestStormCapitals(t *testing.T) {
	if !diskOpens(t, "a", "A") {
		t.Skip("this disk keeps the two names apart")
	}
	runStorm(t, false, false, true)
}

// TestStormLimits is the storm with files of all sizes under small limits: some are over the limit of one file, the router's room is
// full for a while, and its day ends and begins. At rest every file is on every device, or the one that has it names it, with its
// size, the limit and the rule (SILENT). Then there is room for all: nothing waits any more but what is over the limit of one file, and
// everybody has the same. LUNAFOLD_SYNC_STORM_FROM, _SEEDS and _STEPS are for this one too.
func TestStormLimits(t *testing.T) {
	tiny(t, 3000, 40_000)
	runStorm(t, true, false, false)
}

func runStorm(t *testing.T, limits, holds, capitals bool) {
	number := func(name string, or int) int {
		if v, err := strconv.Atoi(os.Getenv("LUNAFOLD_SYNC_STORM_" + name)); err == nil {
			return v
		}
		return or
	}
	from, seeds, steps := number("FROM", 1), number("SEEDS", 30), number("STEPS", 80)
	sky := newStormSky(t)
	var mu gosync.Mutex
	found := map[string]int{}
	start := time.Now()
	t.Cleanup(func() {
		t.Logf("%d seeds from %d with %d steps in %v: %v", seeds, from, steps, time.Since(start).Round(time.Millisecond), found)
	})
	for seed := from; seed < from+seeds; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			w := newStorm(t, sky, int64(seed), limits)
			if holds {
				w.holds = rand.New(rand.NewSource(int64(seed) * 104729))
			}
			if capitals {
				w.capitals, w.recased = rand.New(rand.NewSource(int64(seed)*15485863)), map[string]bool{}
				w.repository()
			}
			for range steps {
				w.step()
			}
			w.heal()
			w.check()
			if limits {
				w.roomy = true
				w.heal()
				w.check()
			}
			mu.Lock()
			defer mu.Unlock()
			for kind, n := range w.counts {
				found[kind] += n
			}
			if len(w.problems) > 0 {
				t.Errorf("seed %d, %d steps:\n  %s\nwhat happened:\n  %s", seed, steps, strings.Join(w.problems, "\n  "), strings.Join(w.trace, "\n  "))
			}
		})
	}
}

// stormSky holds what every storm of the test shares: the places where the sync can be stopped, or met, in the middle of its work.
type stormSky struct {
	mu gosync.Mutex
	by map[string]*stormDevice // by the id of its workspace
}

func newStormSky(t *testing.T) *stormSky {
	sky := &stormSky{by: map[string]*stormDevice{}}
	remove, replace, swap, move := removeEntry, replaceEntry, swapEntry, moveEntry
	saveGate = func(space string) bool {
		sky.mu.Lock()
		d := sky.by[space]
		sky.mu.Unlock()
		return d == nil || d.gate()
	}
	removeEntry = func(h dirHandle, n string, dir bool) error { sky.touch(h, n); return remove(h, n, dir) }
	replaceEntry = func(h dirHandle, a, b string) error { sky.touch(h, a, b); return replace(h, a, b) }
	swapEntry = func(h dirHandle, a, b string) error { sky.touch(h, a, b); return swap(h, a, b) }
	moveEntry = func(h dirHandle, a string, to dirHandle, b string) error {
		sky.touch(h, a)
		sky.touch(to, b)
		return move(h, a, to, b)
	}
	t.Cleanup(func() {
		saveGate, removeEntry, replaceEntry, swapEntry, moveEntry = nil, remove, replace, swap, move
	})
	return sky
}

var stormFile = regexp.MustCompile(`^[fF]\d\.txt$`)

// touch runs right before the disk changes the entries names of the folder h: after the last look of the sync at them. Somebody
// who waits for such a moment saves the file then. A Windows PC keeps a file from changing in it in another way (state.md §5.4).
func (sky *stormSky) touch(h dirHandle, names ...string) {
	if runtime.GOOS == "windows" {
		return
	}
	sky.keepsStill(h, names)
	sky.mu.Lock()
	var waiting []*stormDevice
	for _, d := range sky.by {
		if d.waitsForMoment() {
			waiting = append(waiting, d)
		}
	}
	sky.mu.Unlock()
	for _, d := range waiting {
		for _, dir := range stormDirs {
			if !d.isFolder(h, dir) {
				continue
			}
			for _, n := range names {
				if stormFile.MatchString(n) && d.momentIsNow() {
					d.save(d.w.book(dir+n), false, "in the moment of a change")
				}
			}
		}
	}
}

var stormDirs = []string{"", "a/", "a/b/", "c/", "c/d/", "c/d/e/"}

// stormFolder is a folder that a device wrote at a commit of the hub.
type stormFolder struct {
	path, by string
	seq      int64
}

// stormText names a text at a place.
type stormText struct{ path, text string }

// storm is one seed.
type storm struct {
	t   *testing.T
	c   *cluster
	rnd *rand.Rand // of the steps; everything that runs beside them has its own
	ds  []*stormDevice

	mu       gosync.Mutex
	trace    []string
	texts    int               // how many were written: each has another length, so no clock of a disk is too slow to tell two apart
	placed   map[stormText]int // how often somebody put this text there
	problems []string
	counts   map[string]int
	// unanswered are the files that the hub took from a device whose program ended before it knew.
	unanswered map[stormText]bool
	limits     *rand.Rand      // of the limits; nil: there are none
	holds      *rand.Rand      // of the commands that keep their files; nil: there are none (standstill_storm_test.go)
	capitals   *rand.Rand      // of the names that get other capitals; nil: none does
	recased    map[string]bool // those that did, as the books have them
	refs       []string        // of the repository that nobody changes
	roomy      bool            // there is room for all at the end
}

func newStorm(t *testing.T, sky *stormSky, seed int64, limits bool) *storm {
	w := &storm{t: t, c: newCluster(t), rnd: rand.New(rand.NewSource(seed)), placed: map[stormText]int{}, counts: map[string]int{}, unanswered: map[stormText]bool{}}
	if limits {
		w.limits = rand.New(rand.NewSource(seed * 7919))
		w.c.full(60_000, 8000, fakes.NewClock(time.Now())).tell()
	}
	for i := range 5 {
		name, kind := "Laptop"+strconv.Itoa(i), contract.DeviceLaptop
		if i >= 3 {
			name, kind = "Server"+strconv.Itoa(i), contract.DeviceMachine
		}
		d := &stormDevice{device: &device{t: t, c: w.c, id: "dev_" + strings.ToLower(name), name: name, kind: kind, stateDir: filepath.Join(t.TempDir(), "state"), stopped: true},
			w: w, ns: fmt.Sprintf("spc_storm_%d_%s", seed, name), clk: fakes.NewClock(time.Now()), thaw: make(chan struct{}),
			left: map[string]string{}, gone: map[stormText]bool{}, mine: map[string]bool{}, sent: map[stormText]bool{},
			unknown: map[stormText]bool{}, known: map[stormText]bool{}, folders: map[string]int64{}}
		w.c.kinds[d.id] = kind
		d.root = filepath.Join(t.TempDir(), name)
		d.write("keep-"+name+".txt", "this folder is never empty") // else the sync asks before it deletes everything
		d.st = &testStorage{Storage: w.c.base.As(d.id, name), c: w.c, id: d.id}
		d.store = &stormStore{testStorage: d.st, d: d, rnd: rand.New(rand.NewSource(seed*1000 + int64(i))), share: 0.15}
		d.router = fakes.NewRouter()
		d.router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: d.id, DeviceName: name, Kind: kind, ServerTime: time.Now().UnixMilli(),
			Spaces: []contract.Space{{SpaceID: d.ns, Name: "test", CaseInsensitive: true}}})
		sky.mu.Lock()
		sky.by[d.ns] = d
		sky.mu.Unlock()
		w.ds = append(w.ds, d)
	}
	t.Cleanup(func() {
		for _, d := range w.ds {
			d.end()
			sky.mu.Lock()
			delete(sky.by, d.ns)
			sky.mu.Unlock()
		}
	})
	for _, d := range w.ds[:3] {
		d.boot() // the others join later, one computer never saw an empty workspace
	}
	return w
}

func (w *storm) say(d *stormDevice, f string, a ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.trace = append(w.trace, d.name+" "+fmt.Sprintf(f, a...))
}

func (w *storm) bad(kind, f string, a ...any) {
	w.counts[kind]++
	w.problems = append(w.problems, kind+": "+fmt.Sprintf(f, a...))
}

// step is one step of a random device.
func (w *storm) step() {
	rnd := w.rnd
	if w.limits != nil && w.limits.Intn(6) == 0 {
		w.limit()
	}
	if w.holds != nil && w.holds.Intn(4) == 0 {
		w.hold()
	}
	if w.capitals != nil && w.capitals.Intn(5) == 0 {
		w.recase()
	}
	d := w.ds[rnd.Intn(len(w.ds))]
	file := func() string { return stormDirs[rnd.Intn(len(stormDirs))] + "f" + strconv.Itoa(rnd.Intn(4)) + ".txt" }
	seen := rnd.Intn(3) > 0 // the watcher tells of it at once; else a scan finds it
	x := rnd.Intn(100)
	switch {
	case x < 30:
		d.save(file(), seen, "")
		return
	case x < 38:
		d.delete(file(), seen)
		return
	case x < 40:
		d.delete(strings.TrimSuffix(stormDirs[1+rnd.Intn(len(stormDirs)-1)], "/"), seen)
		return
	case x < 47:
		d.rename(file(), file(), seen)
		return
	case x < 50:
		d.store.set(0.15, true)
		w.say(d, "goes offline")
		return
	case x < 54:
		d.store.set(0.15, false)
		w.say(d, "comes back")
		return
	case x < 58 && d.up():
		w.hurry(d, file(), file())
		return
	}
	kill := 0
	if x >= 90 || !d.up() && rnd.Intn(3) == 0 {
		if kill = 1 + rnd.Intn(4); runtime.GOOS == "windows" {
			kill = 0 // what is ended like this leaves its folders open there (skipKills)
		}
		d.killAt(kill)
	}
	if !d.up() {
		if kill == 0 && rnd.Intn(2) == 0 {
			return // it stays off for a while
		}
		w.say(d, "starts")
		d.boot()
	}
	budget := time.Duration(20+rnd.Intn(200)) * time.Millisecond
	switch rnd.Intn(3) {
	case 0:
		w.say(d, "flush: %v", d.run(budget, d.flush))
	case 1:
		w.meet(d, budget)
	default:
		w.say(d, "time passes: %v", d.passes(1+rnd.Intn(5), rnd))
	}
	switch {
	case kill > 0 && d.disarm():
		d.die()
		w.say(d, "is killed at save %d", kill)
	case kill > 0 || x >= 86:
		d.stop()
		d.forgets()
		w.say(d, "stops")
	}
}

// book is p as the books of the storm have it: where people change capitals, "a/f1.txt" and "A/F1.txt" are one file.
func (w *storm) book(p string) string {
	if w.capitals == nil {
		return p
	}
	return strings.ToLower(p)
}

// recase gives a file or a folder of a random device other capitals.
func (w *storm) recase() {
	rnd := w.capitals
	d, want := w.ds[rnd.Intn(len(w.ds))], strings.TrimSuffix(stormDirs[1+rnd.Intn(len(stormDirs)-1)], "/")
	if rnd.Intn(3) == 0 {
		want = stormDirs[rnd.Intn(len(stormDirs))] + "f" + strconv.Itoa(rnd.Intn(4)) + ".txt"
	}
	seen := rnd.Intn(3) > 0
	for p := range d.tree() {
		p = strings.TrimSuffix(p, "/")
		if w.book(p) != want {
			continue
		}
		n := baseOf(p)
		to := strings.ToUpper(n[:1]) + n[1:]
		if to == n {
			to = strings.ToLower(n[:1]) + n[1:]
		}
		if to = joinPath(parentOf(p), to); os.Rename(d.abs(p), d.abs(to)) != nil {
			return // a program has it, or it went away
		}
		w.say(d, "gives %s other capitals: %s", p, to)
		w.recased[want] = true
		d.tell(p, seen)
		d.tell(to, seen)
		return
	}
}

// repository puts one in c/d of the first device, and sends it.
func (w *storm) repository() {
	id := objectID("base")
	w.ds[0].write("c/d/"+objectPath(id), "zlib bytes of "+id)
	for p, text := range map[string]string{"HEAD": "ref: refs/heads/main\n", "refs/heads/main": id + "\n", "refs/heads/feature/fix": id + "\n", "refs/tags/v1": id + "\n"} {
		w.ds[0].write("c/d/.git/"+p, text)
		w.refs = append(w.refs, "c/d/.git/"+p)
	}
	err := w.ds[0].run(time.Minute, w.ds[0].flush)
	for n := 0; err != nil && n < 60; n++ { // some requests fail
		err = w.ds[0].run(time.Minute, w.ds[0].flush)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

// takenAway reports whether somebody deleted or renamed what was at p, or a folder above it.
func (w *storm) takenAway(p string) bool {
	for _, d := range w.ds {
		for f := range d.folders {
			if isUnder(p, f) {
				return true
			}
		}
		for at := range d.gone {
			if at.path == p {
				return true
			}
		}
	}
	return false
}

// underOther reports whether p, or a folder above it, got other capitals. Two devices that write it at once under two names have two
// entries, and a disk that knows no capitals can hold one of them only under the name of a copy; a file that was deleted meanwhile comes
// with the folder that has the new name. Nothing of it is lost.
func (w *storm) underOther(p string) bool {
	p = w.book(conflictPart.ReplaceAllString(p, ""))
	for q := range w.recased {
		if isUnder(p, q) {
			return true
		}
	}
	return false
}

// limit gives the router another room or another day.
func (w *storm) limit() {
	h, what := w.c.hub, ""
	h.change(func() {
		switch x := w.limits.Intn(6); x {
		case 0:
			h.budget, what = h.used, "has no room left"
		case 1:
			h.budget, what = h.used+int64(w.limits.Intn(20_000)), "has little room"
		case 2, 3:
			h.budget, what = h.used+150_000, "has room"
		case 4:
			h.resetAt, h.dayNow, what = h.clk.Now().Add(2*time.Minute), w.limits.Intn(2) == 0, "has no day left"
		default:
			h.resetAt, what = time.Time{}, "has a new day"
		}
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	w.trace = append(w.trace, "the router "+what)
}

// length is how long the text n is: with limits some are large, and some are over the limit of one file.
func (w *storm) length(n int) int {
	if w.limits == nil {
		return 30 + n
	}
	switch x := n * 7919 % 100; {
	case x < 60:
		return 30 + n
	case x < 75:
		return 1000 + n
	case x < 93:
		return 3000 + n*131%12_000 + n
	}
	return 40_001 + n
}

// waiting is what of d only waits for the limits: paths whose version, or delete, is not in the router. silent are those that no
// warning names. moving: something else is still to do.
func (w *storm) waiting(d *stormDevice) (waits map[string]bool, silent []string, moving bool) {
	waits = map[string]bool{}
	e := d.s.engine(d.ns)
	err := e.call(context.Background(), func(context.Context) error {
		var named []string
		for _, r := range d.s.Report() {
			for _, m := range r.Warnings {
				if rule := m.Details["rule"]; m.Code == contract.WarnInvalidName && r.SpaceID == d.ns && (rule == ruleNoRoom || rule == "maxFileBytes") {
					if m.Details["bytes"].(int64) > 0 && m.Details["limit"] != nil {
						named = append(named, m.Details["path"].(string))
					}
				}
			}
		}
		for k, c := range e.firsts {
			waits[k.path] = true
			if e.told[c.unit] && e.why != nil && e.why.For == contract.WaitForDay && e.s.hold.Reason() == pace.ReasonDay {
				continue // the status says that all of them wait for the next day
			}
			if c.op == contract.OpPut && !slices.Contains(named, c.unit) && len(named) < contract.SyncProblemsMax {
				silent = append(silent, k.path)
			}
		}
		if len(silent) > 0 {
			silent = append(silent, fmt.Sprintf("why %+v, told %v, hold %v until %v, now %v", e.why, e.told, e.s.hold.Reason(), e.s.hold.Next(), e.clock().Now()))
		}
		e.mu.Lock()
		moving = w.roomy && len(e.firsts) > 0 || len(e.owed) > len(waits) || e.st.pendingDown > 0 || len(e.dirty) > 0
		e.mu.Unlock()
		for p, text := range d.tree() {
			if int64(len(text)) > maxFileBytes {
				if waits[p] = true; !slices.Contains(named, p) {
					silent = append(silent, p)
				}
			}
		}
		return nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return waits, silent, moving
}

// holdsOnly reports whether the folder dir has files and each of them only waits for the limits: deleted on another device, it stays
// here for them, and the router makes it again with the first that goes up.
func holdsOnly(tree map[string]string, dir string, waits map[string]bool) bool {
	files := 0
	for p := range tree {
		if strings.HasSuffix(dir, "/") && strings.HasPrefix(p, dir) && !strings.HasSuffix(p, "/") {
			if files++; !waits[p] {
				return false
			}
		}
	}
	return files > 0
}

// atRest reports whether every device has what the router has, but for what only waits for the limits, and what is wrong else.
func (w *storm) atRest() (wrong []string) {
	hub := map[string]string{}
	for _, p := range w.c.remotePaths("") {
		if en := w.c.mustEntry(p); en.Kind == contract.EntryDir {
			hub[p+"/"] = ""
		} else {
			hub[p] = w.text(en.Chunks)
		}
	}
	for _, d := range w.ds {
		waits, _, moving := w.waiting(d)
		if moving {
			wrong = append(wrong, d.name+" is not done "+d.waits())
		}
		tree := d.tree()
		for p := range tree {
			if _, there := hub[p]; !there && !waits[strings.TrimSuffix(p, "/")] && !holdsOnly(tree, p, waits) {
				wrong = append(wrong, d.name+" has "+p+", which the router has not")
			}
		}
		for p, text := range hub {
			if here, ok := tree[p]; (!ok || here != text) && !waits[strings.TrimSuffix(p, "/")] {
				wrong = append(wrong, fmt.Sprintf("%s has %s: %v, as %.30q and not as %.30q", d.name, p, ok, here, text))
			}
		}
	}
	return wrong
}

// hurry sends the file p, and its person deletes it before the answer comes, which is lost, and goes on with q. Only time passes:
// a flush and a pull always ask the hub what became of the first one.
func (w *storm) hurry(d *stormDevice, p, q string) {
	d.save(p, true, "in a hurry")
	d.store.loseNext(true)
	err := d.passes(1, w.rnd)
	d.store.loseNext(false)
	w.say(d, "time passes: %v", err)
	d.delete(p, true)
	d.save(q, true, "right after")
	w.say(d, "time passes: %v", d.passes(2, w.rnd))
}

// meet pulls while somebody saves: once in the very moment in which a version takes its place, and all the time beside it.
func (w *storm) meet(d *stormDevice, budget time.Duration) {
	d.mu.Lock()
	d.moment = w.rnd.Intn(4) // 0: not this time
	d.mu.Unlock()
	over, ended := make(chan struct{}), make(chan struct{})
	if beside := rand.New(rand.NewSource(w.rnd.Int63())); w.rnd.Intn(3) == 0 {
		go func() {
			defer close(ended)
			for range 6 {
				select {
				case <-over:
					return
				default:
					d.save(stormDirs[beside.Intn(len(stormDirs))]+"f"+strconv.Itoa(beside.Intn(4))+".txt", false, "beside a pull")
				}
			}
		}()
	} else {
		close(ended)
	}
	err := d.run(budget, d.pull)
	close(over)
	<-ended
	d.mu.Lock()
	d.moment = 0
	d.mu.Unlock()
	w.say(d, "pull: %v", err)
}

// heal has the network back and every program running, and syncs until nothing moves any more.
func (w *storm) heal() {
	for _, d := range w.ds {
		d.setHeld(nil)
		d.store.set(0, false)
		if !d.up() {
			d.boot()
		}
	}
	w.say(w.ds[0], "and all others heal")
	if w.limits != nil { // the day begins, and the room is any
		w.c.hub.change(func() {
			if w.c.hub.resetAt = (time.Time{}); w.roomy || w.limits.Intn(2) == 0 {
				w.c.hub.budget = 1 << 40
			}
		})
	}
	round := func() int64 {
		for _, d := range w.ds {
			if err := d.passes(3, w.rnd); err != nil {
				w.say(d, "healed, time passes: %v", err)
			}
			if err := d.run(time.Minute, func(ctx context.Context) error { return d.s.Rescan(ctx, d.ns) }); err != nil {
				w.say(d, "healed, scan: %v", err)
			}
		}
		for _, d := range w.ds {
			if err := d.run(time.Minute, d.pull); err != nil {
				w.say(d, "healed, pull: %v", err)
			}
		}
		return w.c.base.Head(testNS)
	}
	head := int64(-1)
	for range 12 {
		now := round()
		if now == head && w.same() {
			break
		}
		head = now
	}
	if now := round(); now != head {
		if w.limits != nil && !w.roomy {
			w.heal() // what waits is tried again now and then, and this was such a moment
			return
		}
		w.bad("MOVES", "a commit follows when all is done (%d, then %d)", head, now)
	}
}

func (w *storm) same() bool {
	if w.limits != nil {
		return len(w.atRest()) == 0
	}
	first := w.ds[0].tree()
	return !slices.ContainsFunc(w.ds, func(d *stormDevice) bool {
		tree := d.tree()
		if len(tree) != len(first) || d.waits() != "" {
			return true
		}
		for p, text := range first {
			if there, ok := tree[p]; !ok || there != text {
				return true
			}
		}
		return false
	})
}

var copyOf = regexp.MustCompile(`\(conflict from (\w+) [^()]*\)[^()]*$`)

var conflictPart = regexp.MustCompile(` \(conflict from [^()]*\)`)

func (w *storm) check() {
	kept := map[string]bool{} // on a disk now, or once in the hub
	var folders []stormFolder
	for since, head := int64(0), w.c.base.Head(testNS); since < head; {
		page, err := w.c.base.Changes(context.Background(), testNS, since, contract.ChangesOptions{})
		if err != nil || page.NextSince <= since {
			w.t.Fatalf("the hub's history ends at %d of %d: %v", since, head, err)
		}
		for _, rec := range page.Changes {
			for _, it := range rec.Items {
				switch {
				case it.Entry == nil:
				case it.Entry.Kind == contract.EntryFile:
					kept[w.text(it.Entry.Chunks)] = true
				case it.Entry.Kind == contract.EntryDir:
					folders = append(folders, stormFolder{w.book(it.Path), rec.DeviceID, rec.Seq})
				}
			}
		}
		since = page.NextSince
	}
	if !w.same() {
		var lines []string
		for _, d := range w.ds {
			lines = append(lines, "    "+d.name+" "+d.waits()+": "+strings.Join(d.list(), " | "))
		}
		if w.limits != nil {
			lines = w.atRest()
		}
		w.bad("sides", "they differ\n%s", strings.Join(lines, "\n"))
	}
	for _, d := range w.ds {
		if w.limits == nil {
			break
		}
		waits, silent, _ := w.waiting(d)
		w.counts["waits and is named"] += len(waits)
		if len(silent) > 0 {
			w.bad("SILENT", "%s says nothing of %q", d.name, silent)
		}
	}
	for _, d := range w.ds {
		tree := d.tree()
		for p, text := range tree {
			kept[text] = true
			if strings.Contains(p, tmpPrefix) {
				w.bad("TEMP", "%s has %s", d.name, p)
			}
		}
	}
	final := map[string]string{}
	for p, text := range w.ds[0].tree() {
		final[w.book(p)] = text
	}
	held := map[string]bool{} // in a folder with the name of a copy, too
	for p := range final {
		held[conflictPart.ReplaceAllString(p, "")] = true
	}
	for _, p := range w.refs {
		if !held[w.book(p)] && !w.takenAway(w.book(p)) {
			w.bad("GONE", "%s is not there, and nobody deleted its folder", p)
		}
	}
	for _, d := range w.ds {
		var waits map[string]bool
		if w.limits != nil {
			waits, _, _ = w.waiting(d)
		}
		for p, text := range d.left {
			if !kept[text] {
				w.bad("LOST", "%s left %q at %s, and it is nowhere", d.name, text, p)
			}
		}
		for at := range d.gone {
			switch text, there := final[at.path]; {
			case waits[at.path]: // the delete waits with a text that was here before, or a text over the limit is there now
			case !there || text != at.text || w.placed[at] > 1: // or somebody else put the same text there again
			case d.anotherFolder(at.path, folders):
				// The whole folder was deleted here while another device wrote it again: it is another folder, and comes whole (D-382).
				w.counts["back with a folder that another device wrote again"]++
			case w.underOther(at.path):
				w.counts["back with other capitals"]++
			case !d.known[at] && !w.unanswered[at]:
				w.bad("UNDONE", "%s deleted %s (%q), and it is back", d.name, at.path, at.text)
			case w.unanswered[at]:
				// A program ended before it knew that the hub had its file. The next one takes it for a new one: a delete by its person
				// is none for it, and that of another device it undoes (D-703).
				w.counts["back after a lost answer and a new start"]++
			default:
				// Its program was killed after the file came and before it was recorded, so for the next one it never came (D-702).
				w.counts["back after a kill before the record"]++
			}
		}
		for p, text := range w.ds[0].tree() {
			if m := copyOf.FindStringSubmatch(p); m != nil && m[1] == d.name && !d.mine[text] {
				if w.underOther(p) {
					w.counts["a copy beside other capitals"]++
					continue
				}
				w.bad("COPY", "%s has a conflict copy that nobody there wrote: %s (%q)", d.name, p, text)
			}
		}
	}
}

func (w *storm) text(chunks []contract.Chunk) string {
	var b strings.Builder
	for _, ch := range chunks {
		data, _ := w.c.base.Blob(ch.SHA256)
		b.Write(data)
	}
	return b.String()
}

// stormDevice is one device, with what its person did.
type stormDevice struct {
	*device
	w     *storm
	ns    string // its own id for the one workspace, so that saveGate knows whose save it is
	store *stormStore
	clk   *fakes.Clock

	hand   gosync.Mutex // the person saves one file after the other
	mu     gosync.Mutex
	saves  int           // the program is killed at the last of so many saves; 0: not
	frozen chan struct{} // closed when it stands still there
	moment int           // somebody saves at the last of so many changes of the disk; 0: not
	over   bool          // nothing is saved any more
	thaw   chan struct{} // closed at the end: the killed programs end too
	dead   []*Syncer

	left map[string]string  // what the person left there last
	gone map[stormText]bool // what the person deleted, or renamed to something else
	mine map[string]bool    // every text the person had a hand in
	sent map[stormText]bool // what the hub took from here
	// unknown is what lay on the disk, and in the hub, when the program ended without a record of it. known are the deletes of such files.
	unknown, known map[stormText]bool
	// unsaid are the folders that the hub took from here, and the program ended before it knew: a delete of one is lost to that version.
	unsaid []string
	// folders are those that the person deleted, each with what the device had seen of the hub then.
	folders map[string]int64
	applied int64    // seen, while no program runs
	held    []string // the folders of the commands that keep their files here; mu guards it
}

func (d *stormDevice) up() bool { return !d.stopped }

// oneFolder is the Book of a device whose own name for the folder is no other device's: what is signed is for the one folder at the hub.
type oneFolder struct{ contract.ChangeBook }

func (b oneFolder) SignChangeAt(_ string, e contract.Entry, before, stamp int64) (contract.ChangeSigned, error) {
	return b.ChangeBook.SignChangeAt(testNS, e, before, stamp)
}

func (b oneFolder) CheckChange(_ string, e contract.Entry, s contract.ChangeSigned) (contract.Machine, error) {
	return b.ChangeBook.CheckChange(testNS, e, s)
}

func (b oneFolder) Ever(_ string, e contract.Entry, s contract.ChangeSigned) bool {
	return b.ChangeBook.Ever(testNS, e, s)
}

func (d *stormDevice) boot() {
	if err := os.MkdirAll(d.stateDir, 0o700); err != nil {
		d.t.Fatal(err)
	}
	space := contract.LocalSpace{SpaceID: d.ns, Path: d.root, Name: "test"}
	opts := Options{FileSyncDebounce: 20 * time.Millisecond, FullRescanInterval: time.Hour, NoWatcher: true}
	if os.Getenv("LUNAFOLD_SYNC_TEST_LOG") != "" {
		opts.Logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})).With("device", d.name)
	}
	book := d.w.c.book(d.id, d.name, d.kind)
	if book != nil {
		book = oneFolder{book}
	}
	s, err := NewWithOptions(contract.SyncDeps{Storage: d.store, Router: d.router, Clock: d.clk, Role: d.kind, StateDir: d.stateDir, Rules: allowLists{},
		Book:     book,
		Settings: func() contract.Settings { return contract.Settings{MassDeleteMinFiles: 100000, MassDeletePercent: 100} },
		Held:     func(string) []string { return d.commandsIn() },
		Spaces:   func() []contract.LocalSpace { return []contract.LocalSpace{space} },
	}, opts)
	if err != nil {
		d.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.mu.Lock()
	frozen := d.frozen
	d.mu.Unlock()
	go func() {
		select {
		case <-frozen: // it is killed while it starts; without a kill this waits for the end of the start
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := s.Start(ctx, []contract.LocalSpace{space}, contract.PathProfile{}); err != nil && ctx.Err() == nil {
		d.t.Fatal(err)
	}
	d.s, d.stopped = s, false
}

// run has the program do one thing, for at most a while, as the runtime does. It returns early when the program is killed.
func (d *stormDevice) run(limit time.Duration, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- fn(ctx) }()
	select {
	case err := <-ended:
		return err
	case <-d.frozen:
		cancel()
		return <-ended
	}
}

func (d *stormDevice) flush(ctx context.Context) error { return d.whole(d.s.Flush(ctx, d.ns)) }

func (d *stormDevice) pull(ctx context.Context) error { return d.whole(d.s.Apply(ctx, d.ns)) }

// whole ends a flush or a pull.
func (d *stormDevice) whole(_ int64, err error) error {
	if err == nil {
		clear(d.unknown) // all that is here has its record now
	}
	return err
}

// passes lets time go by, in turns. In each the program does what is due by itself: it sends, tries again, or pulls.
func (d *stormDevice) passes(turns int, rnd *rand.Rand) error {
	for range turns {
		d.clk.Advance(time.Duration(50+rnd.Intn(60_000)) * time.Millisecond)
		err := d.run(time.Minute, func(ctx context.Context) error {
			for range 2 { // what is due then runs between the two
				if err := d.s.engine(d.ns).call(ctx, func(context.Context) error { return nil }); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// killAt has the program stand still at the n-th save from now: what it did until then is on the disk and in the hub, and
// nothing after it is.
func (d *stormDevice) killAt(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.saves, d.frozen = n, make(chan struct{})
}

// disarm reports whether the program stands still. If not, it is not killed any more.
func (d *stormDevice) disarm() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.saves = 0
	select {
	case <-d.frozen:
		return true
	default:
		return false
	}
}

func (d *stormDevice) gate() bool {
	d.mu.Lock()
	if d.over || d.saves == 0 {
		defer d.mu.Unlock()
		return !d.over
	}
	d.saves--
	if d.saves > 0 {
		d.mu.Unlock()
		return true
	}
	close(d.frozen)
	d.mu.Unlock()
	<-d.thaw
	return false
}

// die leaves the program where it stands. The next one has the folder, and the database as it is.
func (d *stormDevice) die() {
	db, err := os.ReadFile(filepath.Join(d.stateDir, "sync.db"))
	if err != nil {
		d.t.Fatal(err)
	}
	d.stateDir = d.t.TempDir()
	if err := os.WriteFile(filepath.Join(d.stateDir, "sync.db"), db, 0o600); err != nil {
		d.t.Fatal(err)
	}
	now, cancel := context.WithCancel(context.Background())
	cancel()
	_ = d.s.Stop(now)
	d.dead, d.stopped, d.frozen = append(d.dead, d.s), true, nil
	d.forgets()
}

// end stops the program that runs, and those that were killed.
func (d *stormDevice) end() {
	d.stop()
	d.mu.Lock()
	d.over = true
	d.mu.Unlock()
	close(d.thaw)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, s := range d.dead {
		if err := s.Stop(ctx); err != nil {
			d.t.Errorf("%s: a killed program did not end: %v", d.name, err)
		}
	}
}

// forgets looks at what the program that ended had recorded: of a file that it did not record, the next one cannot say that it
// was deleted since.
func (d *stormDevice) forgets() {
	st, err := openStore(d.stateDir)
	if err != nil {
		d.t.Fatal(err)
	}
	defer st.close()
	recs, _, meta, err := st.load(d.ns)
	if err != nil {
		d.t.Fatal(err)
	}
	d.applied = meta.Applied
	for p := range meta.Refetch { // it may wait for a command, and is not on this disk
		if en, there := d.c.entry(p); there && d.w.holds != nil {
			d.applied = min(d.applied, en.Version-1)
		}
	}
	clear(d.unknown)
	d.unsaid = nil
	d.mu.Lock()
	defer d.mu.Unlock()
	spelled := map[string]string{} // in the hub now
	for _, p := range d.c.remotePaths("") {
		spelled[d.w.book(p)] = p
	}
	look := func(p string) {
		p = cmp.Or(spelled[d.w.book(p)], p)
		en, there := d.c.entry(p)
		if r := recs[p]; !there || en.Kind != contract.EntryFile || r.remote() && r.Version == en.Version {
			return
		}
		at := stormText{d.w.book(p), d.w.text(en.Chunks)}
		d.unknown[at] = true
		if d.gone[at] {
			d.known[at] = true
		}
		if d.sent[at] {
			d.w.unanswered[at] = true
		}
	}
	for p := range d.tree() {
		look(p)
		if dir, is := strings.CutSuffix(p, "/"); is {
			dir = cmp.Or(spelled[d.w.book(dir)], dir)
			if en, there := d.c.entry(dir); there && en.DeviceID == d.id && !(recs[dir].remote() && recs[dir].Version == en.Version) {
				d.unsaid = append(d.unsaid, d.w.book(dir))
			}
		}
	}
	for at := range d.gone {
		look(at.path)
	}
}

func (d *stormDevice) waitsForMoment() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.moment > 0
}

func (d *stormDevice) momentIsNow() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.moment == 0 {
		return false
	}
	d.moment--
	return d.moment == 0
}

// isFolder reports whether h is the folder dir of this device.
func (d *stormDevice) isFolder(h dirHandle, dir string) bool {
	mine, err := openDirPath(d.abs(dir))
	if err != nil {
		return false
	}
	defer closeDir(mine)
	a, errA := statAt(mine, ".")
	b, errB := statAt(h, ".")
	return errA == nil && errB == nil && a.Ino == b.Ino && a.Dev == b.Dev
}

// tell has the watcher tell the program of a change.
func (d *stormDevice) tell(p string, seen bool) {
	if seen && d.up() {
		d.s.engine(d.ns).notify([]string{p}, false)
	}
}

// save writes a new text to p as programs do: every second time beside it, and then by a rename.
func (d *stormDevice) save(p string, seen bool, when string) {
	d.hand.Lock()
	defer d.hand.Unlock()
	d.w.mu.Lock()
	d.w.texts++
	n := d.w.texts
	d.w.mu.Unlock()
	text := fmt.Sprintf("%s wrote %d ", d.name, n)
	text += strings.Repeat("x", d.w.length(n)-len(text))
	if os.MkdirAll(filepath.Dir(d.abs(p)), 0o755) != nil {
		return
	}
	d.mu.Lock() // before the text is there: a version may take its place at once
	was := d.left[p]
	d.left[p], d.mine[text] = text, true
	delete(d.gone, stormText{p, text})
	d.mu.Unlock()
	err := error(nil)
	if n%2 == 0 {
		err = os.WriteFile(d.abs(p), []byte(text), 0o644)
	} else {
		beside := filepath.Join(filepath.Dir(d.root), strconv.Itoa(n))
		if err = os.WriteFile(beside, []byte(text), 0o644); err == nil {
			err = os.Rename(beside, d.abs(p))
		}
	}
	if err != nil { // its folder went away meanwhile
		d.mu.Lock()
		if d.left[p] = was; was == "" {
			delete(d.left, p)
		}
		d.mu.Unlock()
		return
	}
	d.w.mu.Lock()
	d.w.placed[stormText{p, text}]++
	d.w.mu.Unlock()
	d.w.say(d, "saves %s = %d %s", p, n, when)
	d.tell(p, seen)
}

// leaves notes that the person took the text away from p.
func (d *stormDevice) leaves(p, text string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	at := stormText{p, text}
	delete(d.left, p)
	for q, own := range d.left { // the text of q lay at p, as a conflict copy
		if own == text {
			delete(d.left, q)
		}
	}
	d.gone[at] = true
	if d.unknown[at] || underAny(p, d.unsaid) {
		d.known[at] = true
	}
}

// delete deletes a file, or a folder with all that is in it.
func (d *stormDevice) delete(p string, seen bool) {
	was := map[string]string{}
	for q, text := range d.tree() {
		if q = d.w.book(q); (q == p || strings.HasPrefix(q, p+"/")) && !strings.HasSuffix(q, "/") {
			was[q] = text
		}
	}
	at := d.seen()
	if len(was) == 0 {
		return
	}
	for range 100 { // the sync may write into the folder at that moment
		if os.RemoveAll(d.abs(p)) == nil {
			break
		}
	}
	if _, file := was[p]; !file {
		if _, before := d.folders[p]; !before {
			d.folders[p] = at
		}
	}
	for q, text := range was {
		if _, there := d.read(q); !there {
			d.leaves(q, text)
		}
	}
	d.w.say(d, "deletes %s: %q", p, was)
	d.tell(p, seen)
}

// anotherFolder reports whether p was in a folder that the person deleted, and that another device wrote since, unseen here then.
func (d *stormDevice) anotherFolder(p string, written []stormFolder) bool {
	for f, seen := range d.folders {
		if isUnder(p, f) && slices.ContainsFunc(written, func(w stormFolder) bool {
			return w.by != d.id && w.seq > seen && isUnder(w.path, f) && isUnder(p, w.path)
		}) {
			return true
		}
	}
	return false
}

// seen is the last commit of the hub that is on this disk.
func (d *stormDevice) seen() int64 {
	if d.up() && d.w.holds != nil {
		seq, _ := d.s.AppliedIn(d.ns, "") // what waits for a command is not on this disk
		return seq
	}
	if d.up() {
		return d.s.engine(d.ns).appliedSeq()
	}
	return d.applied
}

func (d *stormDevice) rename(p, q string, seen bool) {
	text, ok := d.read(p)
	if !ok || p == q || os.MkdirAll(filepath.Dir(d.abs(q)), 0o755) != nil {
		return
	}
	over, was := d.read(q)
	if os.Rename(d.abs(p), d.abs(q)) != nil {
		return
	}
	d.leaves(p, text)
	if was {
		d.leaves(q, over)
	}
	d.mu.Lock()
	d.left[q], d.mine[text] = text, true
	delete(d.gone, stormText{q, text})
	d.mu.Unlock()
	d.w.mu.Lock()
	d.w.placed[stormText{q, text}]++
	d.w.mu.Unlock()
	d.w.say(d, "renames %s to %s: %q", p, q, text)
	d.tell(p, seen)
	d.tell(q, seen)
}

// tree is what is on the disk: a folder ends in "/".
func (d *stormDevice) tree() map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || p == d.root {
			return nil
		}
		rel, _ := filepath.Rel(d.root, p)
		if rel = filepath.ToSlash(rel); strings.Contains(rel, "/.git/objects") {
			return nil // a computer keeps an object that another device deleted (state.md §18.11)
		}
		if e.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		b, _ := os.ReadFile(p)
		out[rel] = string(b)
		return nil
	})
	return out
}

func (d *stormDevice) list() (out []string) {
	for p, text := range d.tree() {
		out = append(out, strings.TrimRight(p+" = "+text, "x "))
	}
	slices.Sort(out)
	return out
}

// waits says what the program still has to do, "" for nothing.
func (d *stormDevice) waits() string {
	for _, r := range d.s.Report() {
		if r.SpaceID == d.ns && r.State == contract.SyncIdle && r.PendingUploads == 0 && r.PendingDownloads == 0 {
			return ""
		} else if r.SpaceID == d.ns {
			return fmt.Sprintf("(%s, %d up, %d down, %+v)", r.State, r.PendingUploads, r.PendingDownloads, r.Warnings)
		}
	}
	return "(no report)"
}

// stormStore is the way from one device to the hub: requests fail, half of them after the hub did the work.
type stormStore struct {
	*testStorage
	d     *stormDevice
	mu    gosync.Mutex
	rnd   *rand.Rand
	share float64 // of the requests that fail
	cut   bool    // offline
	lose  bool    // the answer to the next commit is lost
	page  int     // the most that a page of the index has; 0: as many as were asked for
}

func (s *stormStore) set(share float64, cut bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.share, s.cut = share, cut
}

func (s *stormStore) loseNext(lose bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lose = lose
}

func (s *stormStore) loses() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	lose := s.lose
	s.lose = false
	return lose
}

func (s *stormStore) fails() (before, after bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x := s.rnd.Float64()
	return s.cut || x < s.share/2, x < s.share
}

func (s *stormStore) Commit(ctx context.Context, _ string, req contract.CommitRequest) (contract.CommitResult, error) {
	before, after := s.fails()
	if before {
		return contract.CommitResult{}, routerDown()
	}
	res, err := s.testStorage.Commit(ctx, testNS, req)
	if err != nil {
		return res, err
	}
	var paths []string
	s.d.mu.Lock()
	for _, ch := range req.Changes {
		paths = append(paths, string(ch.Op)+" "+ch.Path)
		if ch.Op == contract.OpPut {
			s.d.sent[stormText{s.d.w.book(ch.Path), s.d.w.text(ch.Chunks)}] = true
		}
	}
	s.d.mu.Unlock()
	if s.loses() || after {
		s.d.w.say(s.d, "commits %d, and the answer is lost: %q", res.Seq, paths)
		return contract.CommitResult{}, routerDown()
	}
	s.d.w.say(s.d, "commits %d: %q", res.Seq, paths)
	return res, nil
}

func (s *stormStore) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	before, after := s.fails()
	if before {
		return routerDown()
	}
	if err := s.testStorage.PutBlobs(ctx, blobs); err != nil || !after {
		return err
	}
	return routerDown()
}

func (s *stormStore) MissingBlobs(ctx context.Context, hashes []string) ([]string, error) {
	if _, fails := s.fails(); fails {
		return nil, routerDown()
	}
	return s.testStorage.MissingBlobs(ctx, hashes)
}

func (s *stormStore) Changes(ctx context.Context, _ string, since int64, o contract.ChangesOptions) (contract.ChangesPage, error) {
	if _, fails := s.fails(); fails {
		return contract.ChangesPage{}, routerDown()
	}
	return s.testStorage.Changes(ctx, testNS, since, o)
}

func (s *stormStore) Index(ctx context.Context, _ string, o contract.IndexOptions) (contract.IndexPage, error) {
	if _, fails := s.fails(); fails {
		return contract.IndexPage{}, routerDown()
	}
	if s.page > 0 && o.Limit > s.page {
		o.Limit = s.page
	}
	return s.testStorage.Index(ctx, testNS, o)
}

func (s *stormStore) Locks(ctx context.Context, _, prefix string) ([]contract.Lock, error) {
	if _, fails := s.fails(); fails {
		return nil, routerDown()
	}
	return s.testStorage.Locks(ctx, testNS, prefix)
}

func (s *stormStore) EntryAt(ctx context.Context, _, p string, atSeq int64) (contract.Entry, error) {
	if _, fails := s.fails(); fails {
		return contract.Entry{}, routerDown()
	}
	return s.testStorage.EntryAt(ctx, testNS, p, atSeq)
}

func (s *stormStore) History(ctx context.Context, _ string, o contract.HistoryOptions) (contract.HistoryPage, error) {
	if _, fails := s.fails(); fails {
		return contract.HistoryPage{}, routerDown()
	}
	return s.testStorage.History(ctx, testNS, o)
}

func (s *stormStore) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	before, after := s.fails()
	if before {
		return nil, routerDown()
	}
	body, err := s.testStorage.GetBlob(ctx, sha, r)
	if err != nil || !after {
		return body, err
	}
	return halfBody{io.MultiReader(io.LimitReader(body, 3), brokenBody{}), body}, nil
}

// halfBody is the body of a download that breaks off, as the client of the hub reports one.
type halfBody struct {
	io.Reader
	io.Closer
}

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, routerDown() }
