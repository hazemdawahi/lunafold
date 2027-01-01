package sync

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// The storm of signed changes (state.md §18): three computers and a server, each with the real file sync, and programs that write in
// databases with a -wal. What happens in it is rare, and each of it lost a text once: the server is taken off the list, a clock is wrong
// from one start to the next, the hub's storage goes back to another day, the hub shows one machine what it had at a path before, a program is
// killed at a save, and a disk is put back to an older image. Then all of it is over, and this holds:
//
//	LOST    every row and every text that no person replaced or deleted is on a disk, in the folder or in kept/files
//	KEPT    what is in kept/files is there until the end: no machine ran for 30 days
//	MIX     no program finds a -wal beside a database that it was not written for
//	SIDES   all have the same files, the hub too, and a computer that comes at the end gets them
//	ROWS    every such row is in a database of the folder on each computer. Where a clock was wrong, or the hub was not as it should be, a
//	        row that is in no folder any more can be in kept/files alone: the end of a story counts them
//	WAITS   no database waits for its other half
//	MOVES   no commit follows
//
// In half of the seeds the hub's storage goes back (seed&2), and in half of them it shows old answers (seed&1). In every eighth all clocks are
// right and the hub is as it should be (seed%8 == 4). Two kinds of stories are left open and can turn a long run red (D-1626): a change on top
// of what its writer never saw, by a clock that is ahead (1500574), and two machines that give one stamp (7934: the clocks here stand still).
// A failure names its seed. One alone, with every step, or more of them:
//
//	LUNAFOLD_TEST_SEED=232 LUNAFOLD_TEST_SEEDS=1 go test -run '^TestStormSigned$' ./internal/sync/
//	LUNAFOLD_TEST_STORM=20m LUNAFOLD_TEST_SEED=100000 go test -timeout 40m -run '^TestStormSigned$' ./internal/sync/
func TestStormSigned(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("what is killed as here leaves its folders open there (skipKills)")
	}
	number := func(name string, or int64) int64 {
		if n, err := strconv.ParseInt(os.Getenv(name), 10, 64); err == nil {
			return n
		}
		return or
	}
	seed, seeds := number("LUNAFOLD_TEST_SEED", 0), number("LUNAFOLD_TEST_SEEDS", 60)
	if testing.Short() {
		seeds = min(seeds, 10)
	}
	seedAt := func(i int64) int64 { return seed + i }
	if seed == 0 { // these first: each one lost a row or a text once, or left a computer without it
		once := []int64{3001935, 3003015, 3004374, 3001002, 1300323, 2197, 1196, 1395, 1160, 1809, 50151, 1300915, 1501046, 1500603, 3743, 1100343, 1300286, 1501443, 700161, 1549, 7934}
		seedAt = func(i int64) int64 {
			if n := int64(len(once)); i >= n {
				return i - n + 1
			}
			return once[i]
		}
	}
	var end time.Time
	if d, err := time.ParseDuration(os.Getenv("LUNAFOLD_TEST_STORM")); err == nil {
		end, seeds = time.Now().Add(d), 1<<40
	}
	sky := newStormSky(t)
	var next atomic.Int64
	var mu gosync.Mutex
	met := map[string]int{}
	t.Cleanup(func() { t.Logf("%d seeds from %d on: %v", next.Load(), seedAt(0), met) })
	for worker := range min(8, 2*runtime.GOMAXPROCS(0)) {
		t.Run(fmt.Sprint("part ", worker), func(t *testing.T) {
			t.Parallel()
			for !t.Failed() {
				i := next.Add(1) - 1
				if i >= seeds || !end.IsZero() && time.Now().After(end) {
					next.Add(-1)
					return
				}
				w := newSignedStorm(t, sky, seedAt(i))
				w.runs()
				mu.Lock()
				for what, n := range w.met {
					met[what] += n
				}
				mu.Unlock()
				if len(w.problems) > 0 {
					t.Errorf("LUNAFOLD_TEST_SEED=%d breaks a promise:\n  %s\nwhat happened:\n  %s\nhow it stands:\n  %s", w.seed, strings.Join(w.problems, "\n  "),
						strings.Join(w.trace, "\n  "), strings.Join(w.state(), "\n  "))
				}
				w.ends()
			}
		})
	}
}

// signedStorm is one seed. The storm in it gives its devices what they need (storm_test.go).
type signedStorm struct {
	*storm
	sky  *stormSky
	seed int64
	ds   []*signedDevice // those of the list
	box  *signedDevice   // the server; nil once it was taken off
	n    int
	// over are the rows and texts that a person replaced or deleted, having them on the disk, and those that only a machine had whose disk
	// is no part of the workspace any more.
	over    map[string]bool
	written map[string]bool
	// aside are the rows that the server alone had in its folder when it left: they may be in kept/files alone (state.md §18.8).
	aside map[string]bool
	days  []*fakes.Storage // the hub as it was
	past  map[string][]shown
	met   map[string]int
}

type signedDevice struct {
	*stormDevice
	wrong time.Duration       // what its clock is ahead by
	odd   time.Duration       // and at every second start
	kept  map[string][]string // what is in kept/files, with its rows and texts
	image string              // a copy of its disk
	inIt  map[string][]string
	stale int // for so many steps the hub shows it something of before
	// keeps are the paths of which the hub kept something back: only a listing tells it then. Nothing is lost, and no other text needs it.
	keeps map[string]bool
}

var (
	stormToken = regexp.MustCompile(`\b[tr]\d+\b`)
	stormDBs   = []string{"shop/app.db", "b.db"}
	stormTexts = []string{"a.txt", "shop/b.txt", "shop/notes/c.txt"}
)

func newSignedStorm(t *testing.T, sky *stormSky, seed int64) *signedStorm {
	w := &signedStorm{storm: &storm{t: t, c: newCluster(t), rnd: rand.New(rand.NewSource(seed)), placed: map[stormText]int{}, counts: map[string]int{},
		unanswered: map[stormText]bool{}}, sky: sky, seed: seed, over: map[string]bool{}, written: map[string]bool{}, aside: map[string]bool{}, past: map[string][]shown{}, met: map[string]int{}}
	w.c.ownList()
	for i, name := range []string{"Alpha", "Beta", "Gamma", "Box"} {
		d := w.device(name, map[bool]contract.DeviceKind{true: contract.DeviceMachine, false: contract.DeviceLaptop}[name == "Box"], i)
		if w.rnd.Intn(4) == 0 && !w.exact() {
			d.odd = w.wrongBy()
		}
		w.ds = append(w.ds, d)
		if name == "Box" {
			w.box = d
		}
	}
	for _, d := range w.ds {
		if d.name != "Gamma" { // it comes later
			w.boots(d)
		}
	}
	return w
}

func (w *signedStorm) device(name string, kind contract.DeviceKind, i int) *signedDevice {
	d := &stormDevice{device: &device{t: w.t, c: w.c, id: "dev_" + strings.ToLower(name), name: name, kind: kind, stateDir: filepath.Join(w.t.TempDir(), "state"), stopped: true},
		w: w.storm, ns: fmt.Sprintf("spc_signed_%d_%s", w.seed, name), clk: fakes.NewClock(time.Now()), thaw: make(chan struct{}),
		left: map[string]string{}, gone: map[stormText]bool{}, mine: map[string]bool{}, sent: map[stormText]bool{},
		unknown: map[stormText]bool{}, known: map[stormText]bool{}, folders: map[string]int64{}}
	w.c.mu.Lock()
	w.c.kinds[d.id] = kind
	w.c.mu.Unlock()
	d.root = filepath.Join(w.t.TempDir(), name)
	d.write("keep-"+name+".txt", "this folder is never empty")
	d.st = &testStorage{Storage: w.c.base.As(d.id, name), c: w.c, id: d.id}
	d.store = &stormStore{testStorage: d.st, d: d, rnd: rand.New(rand.NewSource(w.seed*1000 + int64(i))), share: 0.1, page: 1 + int(w.seed+int64(i))%5}
	d.router = fakes.NewRouter()
	d.router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: d.id, DeviceName: name, Kind: kind, ServerTime: time.Now().UnixMilli(),
		Spaces: []contract.Space{{SpaceID: d.ns, Name: "test", CaseInsensitive: true}}})
	w.sky.mu.Lock()
	w.sky.by[d.ns] = d
	w.sky.mu.Unlock()
	return &signedDevice{stormDevice: d, kept: map[string][]string{}}
}

func (w *signedStorm) ends() {
	for _, d := range w.storm.ds {
		d.end()
	}
	for _, d := range w.ds {
		d.end()
	}
	w.sky.mu.Lock()
	defer w.sky.mu.Unlock()
	maps.DeleteFunc(w.sky.by, func(_ string, d *stormDevice) bool { return d.w == w.storm })
}

func (w *signedStorm) wrongBy() time.Duration {
	by := []time.Duration{time.Hour, 7 * 24 * time.Hour, 365 * 24 * time.Hour, -time.Hour, -40 * 24 * time.Hour}
	return by[w.rnd.Intn(len(by))]
}

func (w *signedStorm) problem(kind, f string, a ...any) {
	if text := kind + ": " + fmt.Sprintf(f, a...); !slices.Contains(w.problems, text) {
		w.problems = append(w.problems, text)
	}
}

// boots starts the program of d with the clock that it has at this start.
func (w *signedStorm) boots(d *signedDevice) {
	if d.odd != 0 {
		by := d.odd
		if d.wrong != 0 {
			by = 0
		}
		w.sets(d, by)
	}
	if len(d.kept) > 0 && w.rnd.Intn(4) == 0 {
		w.sets(d, 365*24*time.Hour) // the days of what is kept do not end by the clock
	}
	d.boot()
}

// even: the hours that passed on one computer passed on all of them.
func (w *signedStorm) even() {
	if !w.exact() {
		return
	}
	var now time.Time
	for _, d := range w.ds {
		if at := d.clk.Now(); at.After(now) {
			now = at
		}
	}
	for _, d := range w.ds {
		d.clk.Advance(now.Sub(d.clk.Now()))
	}
}

// exact: in this story every clock is right and the hub is as it should be, so nothing but what a server replaced is in kept/files alone.
func (w *signedStorm) exact() bool { return w.seed%8 == 4 }

func (w *signedStorm) sets(d *signedDevice, by time.Duration) {
	if by != d.wrong && !w.exact() {
		d.clk.Advance(by - d.wrong)
		d.wrong = by
		w.met["clocks"]++
		w.say(d.stormDevice, "has a clock that is wrong by %v", by)
	}
}

// does has a person or a program do something in the folder of d, between two things that the file sync does.
func (d *signedDevice) does(fn func()) {
	if d.up() {
		if err := d.s.engine(d.ns).call(context.Background(), func(context.Context) error { fn(); return nil }); err == nil {
			return
		}
	}
	fn()
}

func tokens(text string) []string { return stormToken.FindAllString(text, -1) }

// signedDBText is a database with these rows, in pages.
func signedDBText(rows []string) string {
	text := dbHeader + "rows " + strings.Join(rows, ",") + "\n"
	return text + strings.Repeat("\x00", (len(text)/dbPageMin+1)*dbPageMin-len(text))
}

// openDB is what a program finds: the rows of the database and those of its -wal. fits: they belong together, the -wal was written for this
// database or its rows are in it by now.
func openDB(db, wal string) (rows, more []string, fits bool) {
	rows = tokens(db)
	if wal == "" {
		return rows, nil, true
	}
	head, tail, _ := strings.Cut(wal, "\nand ")
	base := tokens(head)
	more = tokens(tail)
	return rows, more, slices.Equal(rows, base) || slices.Equal(rows, append(base, more...))
}

func (w *signedStorm) token(kind string) string { w.n++; return kind + strconv.Itoa(w.n) }

func (w *signedStorm) replaces(text string) {
	for _, k := range tokens(text) {
		w.over[k] = true
	}
}

// person writes or deletes a file.
func (w *signedStorm) person(d *signedDevice) {
	p, deletes, seen := stormTexts[w.rnd.Intn(len(stormTexts))], w.rnd.Intn(4) == 0, w.rnd.Intn(3) > 0
	text := w.token("t")
	text += " " + strings.Repeat("x", w.n)
	d.does(func() {
		d.tick()
		was, here := d.read(p)
		if w.replaces(was); deletes {
			if here {
				_ = os.Remove(d.abs(p))
				w.say(d.stormDevice, "deletes %s (%.6s)", p, was)
			}
			return
		}
		d.write(p, text)
		w.wrote(text)
		w.say(d.stormDevice, "saves %s = %.6s over %.6q", p, text, was)
	})
	d.tell(p, seen)
}

// program is one that has a database: it commits a row, takes the rows of the -wal into the database, empties the -wal or deletes it.
func (w *signedStorm) program(d *signedDevice) {
	p, seen, x := stormDBs[w.rnd.Intn(len(stormDBs))], w.rnd.Intn(3) > 0, w.rnd.Intn(100)
	wal, row := walOf(p), w.token("r")
	d.does(func() {
		d.tick()
		db, here := d.read(p)
		more, _ := d.read(wal)
		rows, late, fits := openDB(db, more)
		if here && !fits {
			w.problem("MIX", "a program on %s finds %s with %q and a -wal %q", d.name, p, rows, more)
		}
		all := slices.Clone(rows)
		for _, r := range late {
			if !slices.Contains(all, r) {
				all = append(all, r)
			}
		}
		say := func(what string) {
			w.wrote(d.now(p) + " " + d.now(wal))
			w.say(d.stormDevice, "%s: %s: %v and %v", p, what, tokens(d.now(p)), tokens(d.now(wal)))
		}
		switch {
		case !here:
			_ = os.Remove(d.abs(wal))
			if d.write(p, signedDBText([]string{row})); x < 50 {
				d.write(wal, walHeader+"wal for "+row+"\nand "+w.token("r")+"\n")
			}
			say("a new database")
		case x < 55:
			if len(late) > 0 && len(all) == len(rows) { // every row is in the database: it begins the -wal anew
				late = nil
			}
			d.write(wal, walHeader+"wal for "+strings.Join(rows, ",")+"\nand "+strings.Join(append(late, row), ",")+"\n")
			say("a commit")
		case x < 75:
			d.write(p, signedDBText(all))
			_ = os.Remove(d.abs(wal))
			say("is closed")
		case x < 85:
			if d.write(p, signedDBText(all)); more != "" {
				d.write(wal, "")
			}
			say("a checkpoint that empties the -wal")
		case x < 95:
			d.write(p, signedDBText(all))
			say("a checkpoint that leaves the -wal")
		default:
			w.replaces(db + " " + more)
			_ = os.Remove(d.abs(p))
			_ = os.Remove(d.abs(wal))
			say("is deleted")
		}
	})
	d.tell(p, seen)
	d.tell(wal, seen)
}

func (d *signedDevice) now(p string) string { text, _ := d.read(p); return text }

func (d *signedDevice) keptDir() string {
	if d.kind == contract.DeviceMachine {
		return filepath.Join(d.stateDir, "kept")
	}
	return filepath.Join(filepath.Dir(d.stateDir), "kept")
}

var zzRaw func(d *signedDevice, p, k string)

// holds are the rows and texts on the disk of d, in its folder and in kept/files, or in those of dirs. What only a temporary file has goes
// with it.
func (d *signedDevice) holds(dirs ...string) map[string]bool {
	has := map[string]bool{}
	if len(dirs) == 0 {
		dirs = []string{d.root, d.keptDir()}
	}
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
			if err == nil && e.Type().IsRegular() && !strings.HasPrefix(e.Name(), tmpPrefix) {
				b, _ := os.ReadFile(p)
				db := strings.HasSuffix(p, "-wal") || strings.HasSuffix(p, "-journal") || strings.HasSuffix(p, "-shm") || strings.HasSuffix(p, ".db")
				for _, k := range tokens(string(b)) {
					if db && k[0] == 't' { // no text of a person: random bytes of a database
						if zzRaw != nil {
							zzRaw(d, p, k)
						}
						continue
					}
					has[k] = true
				}
			}
			return nil
		})
	}
	return has
}

// looks looks for what must never happen, after each step.
func (w *signedStorm) looks(when string) {
	missing := func() (out []string) {
		has := map[string]bool{}
		for _, d := range w.ds {
			maps.Copy(has, d.holds())
		}
		for _, k := range slices.Sorted(maps.Keys(w.written)) {
			if !w.over[k] && !has[k] {
				out = append(out, k)
			}
		}
		return out
	}
	lost := missing()
	for try := 0; len(lost) > 0 && try < 5; try++ { // a file gets another name right now
		time.Sleep(5 * time.Millisecond)
		lost = missing()
	}
	if len(lost) > 0 {
		w.problem("LOST", "%q are on no disk (%s)", lost, when)
		for _, k := range lost {
			w.over[k] = true
		}
	}
	for _, d := range w.ds {
		names, _ := os.ReadDir(filepath.Join(d.keptDir(), "files"))
		now := map[string][]string{}
		for _, n := range names {
			now[n.Name()] = slices.Collect(maps.Keys(d.holds(filepath.Join(d.keptDir(), "files", n.Name()))))
		}
		has := d.holds()
		for n, texts := range d.kept {
			// One that could not be finished goes again, and what is in it is still in the folder.
			if _, still := now[n]; !still && slices.ContainsFunc(texts, func(k string) bool { return !has[k] }) {
				w.problem("KEPT", "%s has no %q in kept/files any more (%s)", d.name, n, when)
			}
		}
		if len(now) > len(d.kept) {
			w.met["kept"] += len(now) - len(d.kept)
			if d.up() && d.kind == contract.DeviceLaptop && w.rnd.Intn(2) == 0 {
				d.s.Seen()
				w.say(d.stormDevice, "shows the status: something was kept")
			}
		}
		d.kept = now
	}
}

// state is what the hub and each device have, for a failure.
func (w *signedStorm) state() (out []string) {
	for _, p := range w.c.remotePaths("") {
		if en := w.c.mustEntry(p); en.Kind == contract.EntryFile && !strings.HasPrefix(p, "keep-") && en.Signed != nil {
			out = append(out, fmt.Sprintf("the hub: %s %v, version %d of %s, stamp %d on %d", p, tokens(w.text(en.Chunks)), en.Version, en.Signed.By, en.Signed.Stamp, en.Signed.Before))
		}
	}
	for _, d := range w.ds {
		for _, dir := range []string{d.root, d.keptDir()} {
			_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
				if err == nil && e.Type().IsRegular() && !strings.HasPrefix(e.Name(), "keep-") {
					b, _ := os.ReadFile(p)
					at, _ := filepath.Rel(filepath.Dir(dir), p)
					out = append(out, fmt.Sprintf("%s: %s %v", d.name, at, tokens(string(b))))
				}
				return nil
			})
		}
		if d.up() {
			d.does(func() {
				for _, p := range append(slices.Clone(stormTexts), "shop/app.db", "shop/app.db-wal", "b.db", "b.db-wal") {
					k, _ := d.s.engine(d.ns).stamps.at(p)
					out = append(out, fmt.Sprintf("%s knows of %s: %d of %s, gone %v, saw %d", d.name, p, k.Stamp, k.By, k.Gone, k.Saw))
				}
			})
		}
	}
	return out
}

func (w *signedStorm) wrote(text string) {
	for _, k := range tokens(text) {
		w.written[k] = true
	}
}

func (w *signedStorm) step(i int) {
	rnd := w.rnd
	for _, p := range append(slices.Clone(stormDBs), "shop/app.db-wal", "b.db-wal", "a.txt") {
		if at := w.c.nowAt(p); at != (shown{}) {
			w.past[p] = append(w.past[p], at)
		}
	}
	d := w.ds[rnd.Intn(len(w.ds))]
	w.even()
	if d.stale > 0 {
		if d.stale--; d.stale == 0 {
			w.truth(d)
			w.say(d.stormDevice, "hears the truth again")
		}
	}
	switch x := rnd.Intn(100); {
	case x < 16:
		w.person(d)
	case x < 42:
		w.program(d)
	case x < 45:
		d.store.set(0.1, true)
		w.say(d.stormDevice, "goes offline")
	case x < 50:
		d.store.set(0.1, false)
		w.say(d.stormDevice, "comes back")
	case x < 53:
		if !d.up() {
			w.sets(d, w.wrongBy())
		}
	case x < 55:
		if d.up() && d.kind == contract.DeviceLaptop {
			d.s.Seen()
			w.say(d.stormDevice, "shows the status")
		}
	case x < 58:
		w.days = append(w.days, w.c.base.Copy())
	case x < 60 && w.seed&2 != 0:
		w.goesBack()
	case x < 63 && i > 15:
		w.takesOff()
	case x < 66 && w.seed&1 != 0:
		w.lies(d)
	case x < 69:
		w.puts(d)
	default:
		w.program2(d, rnd)
	}
	w.looks(fmt.Sprint("after step ", i))
}

// program2 has the file sync of d work for a while. It can be killed in it.
func (w *signedStorm) program2(d *signedDevice, rnd *rand.Rand) {
	kill := 0
	if rnd.Intn(6) == 0 {
		kill = 1 + rnd.Intn(6)
		d.killAt(kill)
	}
	if !d.up() {
		if kill == 0 && rnd.Intn(3) == 0 {
			return // it stays off for a while
		}
		w.say(d.stormDevice, "starts")
		w.boots(d)
	}
	switch rnd.Intn(5) {
	case 0:
		w.say(d.stormDevice, "flush: %v", d.run(2*time.Second, d.flush))
	case 1, 2:
		w.say(d.stormDevice, "pull: %v", d.run(2*time.Second, d.pull))
	case 3:
		w.say(d.stormDevice, "time passes: %v", d.passes(1+rnd.Intn(5), rnd))
	default:
		by := []time.Duration{11 * time.Minute, 90 * time.Minute, 7 * time.Hour, 26 * time.Hour}[rnd.Intn(4)]
		d.clk.Advance(by)
		w.say(d.stormDevice, "%v pass: %v", by, d.passes(2, rnd))
	}
	switch {
	case kill > 0 && d.disarm():
		w.dies(d)
		w.say(d.stormDevice, "is killed at save %d", kill)
		w.met["kills"]++
	case kill > 0 || rnd.Intn(6) == 0:
		d.stop()
		w.say(d.stormDevice, "stops")
	}
}

// dies is die, and what is in kept/files is there for the next program.
func (w *signedStorm) dies(d *signedDevice) {
	was := d.keptDir()
	d.die()
	at := filepath.Join(w.t.TempDir(), "state") // kept/ is beside it, and no other device's
	if err := os.Rename(d.stateDir, at); err != nil {
		w.t.Fatal(err)
	}
	d.stateDir = at
	if err := os.Rename(was, d.keptDir()); err != nil && !os.IsNotExist(err) {
		w.t.Fatal(err)
	}
}

// goesBack puts the hub's storage back to another day. Every machine is connected anew.
func (w *signedStorm) goesBack() {
	if len(w.days) == 0 {
		return
	}
	at := w.rnd.Intn(len(w.days))
	was := w.c.base.Head(testNS)
	w.c.base.GoBack(w.days[at])
	w.days = w.days[:at]
	w.met["the hub went back"]++
	w.say(w.ds[0].stormDevice, "and all others: the hub goes back from %d to %d", was, w.c.base.Head(testNS))
	for _, d := range w.ds {
		wel, _ := d.router.Welcome()
		wel.ServerTime++
		if d.router.SetWelcome(wel); d.up() {
			d.s.OnHead(d.ns, w.c.base.Head(testNS))
		}
	}
}

// takesOff takes the server off the list. Its disk is no part of the workspace any more: what no computer has of it is over.
func (w *signedStorm) takesOff() {
	if w.box == nil {
		return
	}
	box := w.box
	w.box = nil
	box.stop()
	has, inFolder := map[string]bool{}, map[string]bool{}
	w.ds = slices.DeleteFunc(w.ds, func(d *signedDevice) bool { return d == box })
	for _, d := range w.ds {
		maps.Copy(has, d.holds())
		maps.Copy(inFolder, d.holds(d.root))
	}
	for k := range box.holds() {
		if !has[k] {
			w.over[k] = true
			if k[0] == 't' {
				for _, d := range w.ds {
					for _, dir := range []string{d.root, d.keptDir()} {
						_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
							if err == nil && e.Type().IsRegular() && !strings.HasPrefix(e.Name(), tmpPrefix) {
								if b, _ := os.ReadFile(p); slices.Contains(tokens(string(b)), k) {
									w.t.Logf("ZZ FALSE MATCH: %s, which the server alone has, is in the bytes of %s", k, filepath.Base(p))
								}
							}
							return nil
						})
					}
				}
			}
		}
		w.aside[k] = !inFolder[k]
	}
	w.storm.ds = append(w.storm.ds, box.stormDevice) // for its end
	by := w.ds[w.rnd.Intn(2)]
	w.c.signs.takeOff(by.id, box.id)
	w.met["removals"]++
	w.say(by.stormDevice, "takes the server off the list")
	for _, d := range w.ds {
		if d.up() {
			d.s.ListsChanged()
		}
	}
}

// lies has the hub show d what it had at one half of a database before, or nothing, as a copy of it that is behind.
func (w *signedStorm) lies(d *signedDevice) {
	p := append(slices.Clone(stormDBs), "shop/app.db-wal", "b.db-wal", "a.txt")[w.rnd.Intn(5)]
	at := shown{}
	if n := len(w.past[p]); n > 0 && w.rnd.Intn(4) > 0 {
		at = w.past[p][max(0, n-1-w.rnd.Intn(12))]
	}
	d.lie(func(l *lies) { l.instead[p] = at })
	if d.keeps == nil {
		d.keeps = map[string]bool{}
	}
	d.keeps[strings.TrimSuffix(p, "-wal")] = true
	d.stale = 1 + w.rnd.Intn(6)
	w.met["stale answers"]++
	switch {
	case at.entry != nil:
		w.say(d.stormDevice, "is shown the %s of %s at %d for a while", p, at.entry.Signed.By, at.entry.Version)
	case at.gone != nil:
		w.say(d.stormDevice, "is shown the delete of %s for a while", p)
	default:
		w.say(d.stormDevice, "is shown no %s for a while", p)
	}
}

// truth ends what the hub hides from d. What its feed left out meanwhile comes with a listing alone: with people another computer finds that
// (state.md §18.15), and none of these compares.
func (w *signedStorm) truth(d *signedDevice) {
	hid := false
	d.lie(func(l *lies) { hid = l.hid })
	if d.truth(); hid {
		d.lie(func(l *lies) { l.expired = true })
	}
}

// puts makes an image of the disk of d, or puts the last one back: the folder, what the program knows, and kept/files.
func (w *signedStorm) puts(d *signedDevice) {
	if d.up() {
		return
	}
	copies := func(from, to string) {
		if err := os.RemoveAll(to); err != nil {
			w.t.Fatal(err)
		}
		if _, err := os.Stat(from); err == nil {
			if err := os.CopyFS(to, os.DirFS(from)); err != nil {
				w.t.Fatal(err)
			}
		}
	}
	parts := map[string]string{"root": d.root, "state": d.stateDir, "kept": d.keptDir()}
	if d.image == "" {
		d.image = w.t.TempDir()
		for name, dir := range parts {
			copies(dir, filepath.Join(d.image, name))
		}
		d.inIt = maps.Clone(d.kept)
		w.say(d.stormDevice, "makes an image of its disk")
		return
	}
	mine, others := d.holds(), map[string]bool{}
	for _, o := range w.ds {
		if o != d {
			maps.Copy(others, o.holds())
		}
	}
	for _, name := range []string{"root", "state", "kept"} {
		copies(filepath.Join(d.image, name), parts[name])
	}
	for k := range mine {
		if !others[k] {
			w.over[k] = true // it was on this disk alone
		}
	}
	d.kept, d.image = d.inIt, ""
	w.met["images"]++
	w.say(d.stormDevice, "gets the image back")
}

// tree is the folder without what never travels.
func (d *signedDevice) tree() map[string]string {
	all := d.stormDevice.tree()
	maps.DeleteFunc(all, func(p, text string) bool {
		return strings.HasSuffix(p, "-shm") || strings.HasSuffix(p, "-wal") && text == ""
	})
	return all
}

func (w *signedStorm) runs() {
	for i := range 70 {
		if w.step(i); len(w.problems) > 0 {
			return
		}
	}
	w.say(w.ds[0].stormDevice, "and all others heal")
	for _, d := range w.ds {
		w.truth(d)
		d.store.set(0, false)
		if !d.up() {
			w.boots(d)
		}
	}
	round := func() {
		for _, d := range w.ds {
			d.clk.Advance(7 * time.Hour)
			w.even()
			if err := d.passes(3, w.rnd); err != nil {
				w.say(d.stormDevice, "healed, time passes: %v", err)
			}
			if err := d.run(time.Minute, func(ctx context.Context) error { return d.s.Rescan(ctx, d.ns) }); err != nil {
				w.say(d.stormDevice, "healed, scan: %v", err)
			}
			if err := d.run(time.Minute, d.flush); err != nil {
				w.say(d.stormDevice, "healed, flush: %v", err)
			}
			if err := d.run(time.Minute, d.pull); err != nil {
				w.say(d.stormDevice, "healed, pull: %v", err)
			}
		}
		w.looks("when all heal")
	}
	calm := 0
	for i := 0; i < 16 && calm < 2; i++ {
		head := w.c.base.Head(testNS)
		if round(); w.c.base.Head(testNS) == head && w.wrong() == nil {
			calm++
		} else {
			calm = 0
		}
	}
	head := w.c.base.Head(testNS)
	if wrong := w.wrong(); wrong != nil {
		w.problems = append(w.problems, wrong...)
		return
	}
	round()
	if now := w.c.base.Head(testNS); now != head {
		w.problem("MOVES", "a commit follows when all is done (%d, then %d)", head, now)
	}
	n := w.device("Neu", contract.DeviceLaptop, 9)
	w.ds = append(w.ds, n)
	n.store.set(0, false)
	n.boot()
	for range 3 {
		round()
	}
	w.problems = append(w.problems, w.wrong()...)
}

// wrong is what is not as it has to be when all is done.
func (w *signedStorm) wrong() (out []string) {
	hub := map[string]string{}
	for _, p := range w.c.remotePaths("") {
		if en := w.c.mustEntry(p); en.Kind == contract.EntryDir {
			hub[p+"/"] = ""
		} else {
			hub[p] = w.text(en.Chunks)
		}
	}
	short := func(text string) string { return fmt.Sprintf("%q", tokens(text)) }
	for _, d := range w.ds {
		tree := d.tree()
		rows := map[string]bool{}
		for _, text := range tree {
			for _, k := range tokens(text) {
				rows[k] = true
			}
		}
		keptBack := func(p string) bool { // it is not here at all: no half of it is
			p = strings.TrimSuffix(p, "-wal")
			return d.keeps[p] && tree[p] == "" && tree[p+"-wal"] == ""
		}
		for _, db := range stormDBs {
			if keptBack(db) {
				for _, k := range tokens(hub[db] + hub[db+"-wal"]) {
					rows[k] = true
				}
			}
		}
		for _, k := range slices.Sorted(maps.Keys(w.written)) {
			if k[0] != 'r' || w.over[k] || w.aside[k] || rows[k] {
				continue
			} else if w.exact() || !w.keptOnly(k) {
				out = append(out, fmt.Sprintf("ROWS: %s has the row %s in no database of the folder", d.name, k))
			} else {
				w.met["rows that only kept/files has"]++
			}
		}
		for _, p := range slices.Sorted(maps.Keys(tree)) {
			if db, is := strings.CutSuffix(p, "-wal"); is && w.emptied(tree[db], tree[p]) || p == "a.txt" && d.keeps[p] {
				continue
			}
			if at, there := hub[p]; !there {
				out = append(out, fmt.Sprintf("SIDES: %s has %s %s, which the hub has not", d.name, p, short(tree[p])))
			} else if at != tree[p] {
				out = append(out, fmt.Sprintf("SIDES: %s has %s with %s, the hub with %s", d.name, p, short(tree[p]), short(at)))
			}
			if db, is := strings.CutSuffix(p, "-wal"); is {
				if _, _, fits := openDB(tree[db], tree[p]); !fits {
					out = append(out, fmt.Sprintf("MIX: %s has %s %s with a -wal %q", d.name, db, short(tree[db]), tree[p]))
				}
			}
		}
		for _, p := range slices.Sorted(maps.Keys(hub)) {
			if p == "a.txt" && d.keeps[p] || keptBack(p) {
				continue
			}
			if db, is := strings.CutSuffix(p, "-wal"); is {
				if at, there := w.c.entry(db); there && !at.Wal {
					continue // an old one beside a database that is whole alone: it goes with the next version
				}
			}
			if _, here := tree[p]; !here && !d.excused(p, w.signer(strings.TrimSuffix(p, "/"))) {
				by := cmp.Or(w.signer(strings.TrimSuffix(p, "/")), "nobody")
				out = append(out, fmt.Sprintf("SIDES: %s has no %s %s, which the hub has of %s", d.name, p, short(hub[p]), by))
			}
		}
		for _, warn := range d.warned() {
			out = append(out, fmt.Sprintf("WAITS: %s says %s", d.name, warn))
		}
	}
	return out
}

// keptOnly reports whether kept/files of a device has the row, and no folder.
func (w *signedStorm) keptOnly(row string) bool {
	return !slices.ContainsFunc(w.ds, func(d *signedDevice) bool { return d.holds(d.root)[row] }) &&
		slices.ContainsFunc(w.ds, func(d *signedDevice) bool { return d.holds(d.keptDir())[row] })
}

// emptied reports whether every row of the -wal is in the database: a checkpoint left it. It may stay where it is.
func (w *signedStorm) emptied(db, wal string) bool {
	rows, more, fits := openDB(db, wal)
	return fits && !slices.ContainsFunc(more, func(k string) bool { return !slices.Contains(rows, k) })
}

// excused reports whether d says why it has nothing at p: it knows a delete whose writer had seen what the hub shows after it went back,
// or a newer one, and an old text never comes back by itself (state.md §18.5); or only a machine that left the list had it, and nobody
// took it (§18.8).
func (d *signedDevice) excused(p, by string) (is bool) {
	d.does(func() {
		e := d.s.engine(d.ns)
		p = strings.TrimSuffix(p, "/")
		k, _ := e.stamps.at(p)
		notes, _ := e.stamps.allNotes()
		_, listed := e.onList(by)
		at, there := d.c.entry(p)
		is = k.Gone && notes[p].Reason == reasonOlder && there && at.Signed != nil && at.Signed.Stamp <= k.Saw || !listed && notes[p].Reason == reasonUnknownWriter
	})
	return is
}

func (w *signedStorm) signer(p string) string {
	if e, there := w.c.entry(p); there && e.Signed != nil {
		return e.Signed.By
	}
	return ""
}

// warned are the databases that wait for a half.
func (d *signedDevice) warned() (out []string) {
	for _, r := range d.s.Report() {
		for _, m := range r.Warnings {
			if r.SpaceID == d.ns && m.Code == contract.WarnUnsafePath && m.Details["rule"] == ruleHalf {
				out = append(out, m.Message)
			}
		}
	}
	return out
}
