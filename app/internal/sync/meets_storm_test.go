package sync

import (
	"context"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// meets is what a signed storm does more, with right clocks and an honest hub: commands that keep files, results by name, older versions that
// come back, names that change, folders that go, a hub without room, computers that leave with changes under way, and new ones with files of
// their own.
type meets struct {
	rnd    *rand.Rand
	what   map[string]bool // the steps that this run plays; nil: all
	left   int             // computers that left
	late   map[string]bool // texts that only the hub had when their computer left
	n      int
	result map[string]string // the last text that a machine sent, by path
	lands  int
	disk   map[string]bool // whose disk is full
}

var meetTexts = []string{"a.txt", "shop/b.txt", "shop/notes/c.txt", "shop/notes/d.txt", "shop/old/c.txt", "z/e.txt"}

func TestMeets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipKills")
	}
	was := stormDirs
	stormDirs = []string{"", "shop/", "shop/notes/", "shop/old/", "shop/out/", "z/"}
	wasSettle := resultSettle
	resultSettle = 0
	t.Cleanup(func() { stormDirs, resultSettle = was, wasSettle })
	tiny(t, 3000, 40_000)
	from, long, only := int64(firstSeed()), 2*time.Minute, map[string]bool(nil)
	if d, err := time.ParseDuration(os.Getenv("LUNAFOLD_TEST_STORM")); err == nil {
		long = d
	}
	seeds := int64(1 << 40)
	if n, err := strconv.ParseInt(os.Getenv("LUNAFOLD_TEST_SEEDS"), 10, 64); err == nil {
		seeds, long = n, 40*time.Minute
	}
	if v := os.Getenv("MEETS"); v != "" {
		only = map[string]bool{}
		for _, s := range strings.Split(v, ",") {
			only[s] = true
		}
	}
	end := time.Now().Add(long)
	sky := newStormSky(t)
	var next, red atomic.Int64
	var mu gosync.Mutex
	met := map[string]int{}
	t.Cleanup(func() { t.Logf("%d seeds from %d on, %d red: %v", next.Load(), from, red.Load(), met) })
	for worker := range min(8, 2*runtime.GOMAXPROCS(0)) {
		t.Run(fmt.Sprint("part ", worker), func(t *testing.T) {
			t.Parallel()
			for {
				i := next.Add(1) - 1
				if i >= seeds || time.Now().After(end) || red.Load() > 40 {
					next.Add(-1)
					return
				}
				seed := from + i
				w := newSignedStorm(t, sky, seed*8+4)
				w.meets = &meets{rnd: rand.New(rand.NewSource(seed * 6007)), what: only, late: map[string]bool{}, result: map[string]string{}, disk: map[string]bool{}}
				w.c.full(1<<40, 0, fakes.NewClock(time.Now())).tell()
				w.ds[0].write("shop/.gitignore", "out/\n")
				w.runs()
				mu.Lock()
				for what, n := range w.met {
					met[what] += n
				}
				mu.Unlock()
				if len(w.problems) > 0 {
					red.Add(1)
					t.Errorf("MEETS_SEED=%d breaks a promise:\n  %s\nwhat happened:\n  %s\nhow it stands:\n  %s\nEND %d", seed, strings.Join(w.problems, "\n  "),
						strings.Join(w.trace, "\n  "), strings.Join(w.state(), "\n  "), seed)
				}
				w.ends()
			}
		})
	}
}

func (w *signedStorm) plays(what string) bool { return w.meets.what == nil || w.meets.what[what] }

func (w *signedStorm) meet2(i int) {
	m := w.meets
	rnd := m.rnd
	d := w.ds[rnd.Intn(len(w.ds))]
	at := func() string { return meetTexts[rnd.Intn(len(meetTexts))] }
	seen := rnd.Intn(3) > 0
	switch x := rnd.Intn(100); {
	case x < 26:
		p, deletes := at(), rnd.Intn(5) == 0
		m.n++
		text := "t" + strconv.Itoa(100000+m.n) + " " + strings.Repeat("y", m.n%97)
		if rnd.Intn(8) == 0 {
			text += strings.Repeat("z", 3500)
		}
		d.does(func() {
			d.tick()
			was, here := d.read(p)
			if deletes {
				if here {
					w.replaces(was)
					_ = os.Remove(d.abs(p))
					w.say(d.stormDevice, "deletes %s (%.7s)", p, was)
				}
				return
			}
			if os.MkdirAll(filepath.Dir(d.abs(p)), 0o755) != nil {
				return
			}
			w.replaces(was)
			d.write(p, text)
			w.wrote(text)
			w.say(d.stormDevice, "saves %s = %.7s over %.7q", p, text, was)
		})
		d.tell(p, seen)
	case x < 34 && w.plays("rename"):
		p, q := at(), at()
		d.does(func() {
			d.tick()
			text, here := d.read(p)
			if !here || p == q || os.MkdirAll(filepath.Dir(d.abs(q)), 0o755) != nil {
				return
			}
			was, _ := d.read(q)
			if os.Rename(d.abs(p), d.abs(q)) == nil {
				w.replaces(was)
				w.say(d.stormDevice, "renames %s to %s (%.7s over %.7q)", p, q, text, was)
			}
		})
		d.tell(p, seen)
		d.tell(q, seen)
	case x < 39 && w.plays("folder"):
		p, q := "shop/notes", "shop/old"
		if rnd.Intn(2) == 0 {
			p, q = q, p
		}
		d.does(func() {
			d.tick()
			if st, err := os.Stat(d.abs(p)); err != nil || !st.IsDir() {
				return
			}
			if rnd.Intn(4) == 0 {
				for q, text := range d.tree() {
					if isUnder(q, p) {
						w.replaces(text)
					}
				}
				_ = os.RemoveAll(d.abs(p))
				w.say(d.stormDevice, "deletes the folder %s", p)
				return
			}
			if _, err := os.Lstat(d.abs(q)); err == nil {
				return
			}
			if os.Rename(d.abs(p), d.abs(q)) == nil {
				w.say(d.stormDevice, "renames the folder %s to %s", p, q)
			}
		})
		d.tell(p, seen)
		d.tell(q, seen)
	case x < 57 && w.plays("hold"):
		w.holds2(d)
	case x < 69 && w.plays("restore"):
		w.restores(d, at())
	case x < 81 && w.plays("result"):
		w.sendsResults(d)
	case x < 84 && w.plays("disk"):
		if full := !m.disk[d.name]; full {
			m.disk[d.name] = true
			d.onGetBlob(func(string) error {
				if toDisk() {
					return &os.PathError{Op: "write", Path: "tmp", Err: syscall.ENOSPC}
				}
				return nil
			})
			w.say(d.stormDevice, "has a full disk")
			w.met["full disks"]++
		} else {
			w.diskHasRoom(d)
		}
	case x < 89 && w.plays("room"):
		what := ""
		w.c.hub.change(func() {
			switch h := w.c.hub; rnd.Intn(4) {
			case 0:
				h.budget, what = h.used, "has no room left"
			case 1:
				h.budget, what = h.used+int64(rnd.Intn(4000)), "has little room"
			default:
				h.budget, what = 1<<40, "has room"
			}
		})
		w.say(d.stormDevice, "and all others: the hub %s", what)
	case x < 91 && w.plays("leave") && i > 12 && m.left == 0:
		w.leaves2(d)
	case x < 94 && w.plays("new") && i > 8 && (m.lands < 2 || os.Getenv("OLD") != "" && len(w.ds) < 7):
		m.lands++
		n := w.device("New"+strconv.Itoa(m.lands), contract.DeviceLaptop, 10+m.lands)
		for range rnd.Intn(4) {
			p := at()
			m.n++
			text := "t" + strconv.Itoa(100000+m.n) + " own"
			was, _ := n.read(p)
			w.replaces(was)
			n.write(p, text)
			w.wrote(text)
			w.say(n.stormDevice, "has %s = %.7s before it comes", p, text)
		}
		w.ds = append(w.ds, n)
		w.boots(n)
		w.say(n.stormDevice, "comes: a new computer")
		w.met["new computers"]++
	default:
		w.program2(d, w.rnd)
	}
}

func (w *signedStorm) diskHasRoom(d *signedDevice) {
	if w.meets.disk[d.name] {
		delete(w.meets.disk, d.name)
		d.onGetBlob(nil)
		w.say(d.stormDevice, "has room on its disk again")
	}
}

func (w *signedStorm) holds2(d *signedDevice) {
	rnd := w.meets.rnd
	if in := d.commandsIn(); len(in) > 0 && rnd.Intn(5) < 3 {
		i := rnd.Intn(len(in))
		w.say(d.stormDevice, "a command in %q ends", in[i])
		if d.up() && d.s.WaitsIn(d.ns, in[i]) != "" {
			w.met["changes waited for the end"]++
		}
		d.setHeld(slices.Delete(in, i, i+1))
		return
	}
	if !d.up() {
		return
	}
	folder := []string{"shop", "shop/notes", "z", ""}[rnd.Intn(4)]
	err := d.run(200*time.Millisecond, func(ctx context.Context) error {
		_, err := d.s.Hold(ctx, d.ns, folder, 0, func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if ctx.Err() == nil {
				d.held = append(d.held, folder)
			}
		})
		return err
	})
	w.say(d.stormDevice, "a command in %q: %v", folder, err)
	if err == nil {
		w.met["commands"]++
	}
}

func (w *signedStorm) restores(d *signedDevice, p string) {
	top := func(p string) string { first, _, _ := strings.Cut(p, "/"); return first }
	if !d.up() || d.kind != contract.DeviceLaptop || slices.ContainsFunc(d.commandsIn(), func(in string) bool { return in == "" || top(in) == top(p) }) {
		return
	}
	list := w.c.at(p)
	if len(list) == 0 {
		return
	}
	v := list[w.meets.rnd.Intn(len(list))]
	var now *contract.Entry
	if en, is := w.c.entry(p); is {
		now = &en
	}
	d.tick()
	was, _ := d.read(p)
	kept, same, err := d.past().File(context.Background(), p, *v.Entry, v.Seq, now)
	text, _ := d.read(p)
	w.say(d.stormDevice, "brings %s back as of %d: %.7s over %.7q, kept %q, same %v, %v", p, v.Seq, text, was, filepath.Base(kept), same, err)
	if err == nil && !same { // finding M3: the text that comes back can go again, so it is not asked for
		w.met["older versions"]++
	}
	d.tell(p, w.meets.rnd.Intn(2) == 0)
}

// sendsResults: a command ends on d. Its results have names below shop/out, which git ignores.
func (w *signedStorm) sendsResults(d *signedDevice) {
	rnd := w.meets.rnd
	p := []string{"shop/out/r.txt", "shop/out/x/s.txt"}[rnd.Intn(2)]
	if rnd.Intn(3) > 0 {
		w.meets.n++
		text := "t" + strconv.Itoa(100000+w.meets.n) + " result"
		d.does(func() {
			d.tick()
			if os.MkdirAll(filepath.Dir(d.abs(p)), 0o755) != nil {
				return
			}
			was, _ := d.read(p)
			w.replaces(was)
			d.write(p, text)
			w.wrote(text)
			w.say(d.stormDevice, "writes the result %s = %.7s over %.7q", p, text, was)
		})
	}
	if !d.up() || rnd.Intn(4) == 0 {
		return
	}
	if ignore, _ := d.read("shop/.gitignore"); ignore == "" {
		return
	}
	d.clk.Advance(3 * time.Second)
	err := d.run(2*time.Second, func(ctx context.Context) error {
		said, err := d.s.SendResults(ctx, d.ns, []string{"shop/out"}, contract.ResultsEnd{At: d.clk.Now().UnixMilli()})
		w.say(d.stormDevice, "sends its results: %+v", said)
		return err
	})
	w.say(d.stormDevice, "results: %v", err)
	w.met["results sent"]++
}

// leaves2 takes a computer off the list, as `lunafold remove` does: the one that removes it looks at all that the hub has first.
func (w *signedStorm) leaves2(out *signedDevice) {
	var by *signedDevice
	n := 0
	for _, d := range w.ds {
		if d.kind == contract.DeviceLaptop && d != out {
			n++
			if by == nil && d.up() && d.name != "Gamma" && !strings.HasPrefix(d.name, "New") {
				by = d
			}
		}
	}
	if out.kind != contract.DeviceLaptop || by == nil || n < 2 || w.c.signs.seatOf(out.id) == nil || w.c.signs.seatOf(by.id) == nil {
		return
	}
	if err := by.run(5*time.Second, func(ctx context.Context) error { return by.s.ReadChanges(ctx, by.ns) }); err != nil {
		return
	}
	w.meets.left++
	hub := map[string]bool{}
	for _, p := range w.c.remotePaths("") {
		if en := w.c.mustEntry(p); en.Kind == contract.EntryFile {
			for _, k := range tokens(w.text(en.Chunks)) {
				hub[k] = true
			}
		}
	}
	out.stop()
	has := map[string]bool{}
	w.ds = slices.DeleteFunc(w.ds, func(d *signedDevice) bool { return d == out })
	for _, d := range w.ds {
		maps.Copy(has, d.holds())
	}
	for k := range out.holds() {
		switch {
		case has[k]:
		case hub[k]:
			w.meets.late[k] = true
		default:
			w.over[k] = true
		}
	}
	w.storm.ds = append(w.storm.ds, out.stormDevice)
	w.c.signs.takeOff(by.id, out.id)
	w.met["computers left"]++
	w.say(by.stormDevice, "takes %s off the list; only the hub has %v", out.name, slices.Sorted(maps.Keys(w.meets.late)))
	for _, d := range w.ds {
		if d.up() {
			d.s.ListsChanged()
		}
	}
}

func isResultPath(p string) bool { return p == "shop/out" || strings.HasPrefix(p, "shop/out/") }
