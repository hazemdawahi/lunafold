package disk

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Any order of versions, programs, kills, moves, drops and clean-ups: what a program wrote is never lost, what Lunafold took
// away comes back from the trash, and the space shows what the records say. LUNAFOLD_TEST_STEPS makes it longer.
func TestAnyOrderLosesNothing(t *testing.T) {
	steps := 40
	if n, err := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_STEPS")); err == nil {
		steps = n
	}
	seed := rand.Uint64()
	if n, err := strconv.ParseUint(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 64); err == nil {
		seed = n
	}
	eachMode(t, func(t *testing.T, by keeping) {
		defer func() {
			if t.Failed() {
				t.Logf("LUNAFOLD_TEST_SEED=%d LUNAFOLD_TEST_STEPS=%d", seed, steps)
			}
		}()
		w := &world{t: t, r: rand.New(rand.NewPCG(seed, 1)), src: newDevice(t, "lap-a", laptop, 0), at: "data"}
		if w.d = newDevice(t, "mac-b", machine, by); seed%2 == 0 {
			w.d = newDevice(t, "lap-b", laptop, by)
		}
		for i := range steps {
			w.step(i)
			if t.Failed() {
				return
			}
		}
	})
}

// world has a laptop that makes versions of a pack, and a device that places them while programs write there.
type world struct {
	t       *testing.T
	r       *rand.Rand
	src, d  *device
	at      string // the path of the pack
	version int64
	texts   int
	left    map[string]bool // the files that are the ones that the version here left
}

var places = []string{"a", "b", "c", "sub/d", "sub/e", "sub/deep/f", "g"}

func (w *world) text() []byte {
	w.texts++
	return fmt.Appendf(nil, "text %d%s", w.texts, strings.Repeat(".", w.r.IntN(3))) // often as long as another one
}

// next makes the next version, whose files are at the laptop's data/ whatever the pack's path is.
func (w *world) next() contract.DataSet {
	for range 1 + w.r.IntN(3) {
		p := "data/" + places[w.r.IntN(len(places))]
		if w.r.IntN(4) == 0 {
			_ = os.Remove(w.src.abs(p))
		} else {
			w.src.write(p, w.text())
		}
	}
	w.src.write("data/always", []byte("always"))
	files := []string{}
	for _, n := range append(places, "always") {
		if exists(w.src.abs("data/" + n)) {
			files = append(files, "data/"+n)
		}
	}
	w.version++
	set := w.src.settle("data", w.version, files...)
	w.src.rec.sets[w.at] = set
	set.Path = w.at
	w.src.rec.sets[w.at] = set
	w.mirror()
	return set
}

// mirror gives the laptop its files at the pack's path too: a source without a second copy reads what is in place.
func (w *world) mirror() {
	if w.at != "data" {
		must(w.t, os.RemoveAll(w.src.abs(w.at)))
		must(w.t, os.CopyFS(w.src.abs(w.at), os.DirFS(w.src.abs("data"))))
	}
}

// texts of the space of the machine, by path.
func (w *world) space() map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(w.d.root, func(p string, e fs.DirEntry, _ error) error {
		if e.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(w.d.root, p)
			out[filepath.ToSlash(rel)] = string(b)
		}
		return nil
	})
	return out
}

// lines are the texts that a version has at each path.
func (w *world) lines(s *Store, set contract.DataSet) map[string]string {
	out := map[string]string{}
	must(w.t, s.ReadManifest(set, func(f contract.DataFile) error {
		out[set.FilePath(f.Path)] = f.ContentID()
		return nil
	}))
	return out
}

func (w *world) step(i int) {
	d, t := w.d, w.t
	h, has := d.rec.Here(spaceID, w.at)
	old := map[string]string{}
	if has {
		old = w.lines(d.s, h)
	}
	switch what := w.r.IntN(12); {
	case what < 4 && has: // a program
		p := w.at + "/" + places[w.r.IntN(len(places))]
		switch _, err := os.Stat(d.abs(p)); w.r.IntN(4) {
		case 0:
			_ = os.Remove(d.abs(p))
		case 1:
			if err == nil {
				must(t, os.WriteFile(d.abs(p), w.text(), 0o644)) // in place
			}
		default:
			d.write(p, w.text())
		}
		return
	case what == 4:
		d.clock.Advance(time.Duration(w.r.IntN(48)) * time.Hour)
		w.src.clock.Advance(d.clock.Now().Sub(w.src.clock.Now()))
		must(t, d.s.Tidy(ctx))
		return
	case what == 5 && has && w.r.IntN(2) == 0:
		w.left = nil
		if err := d.s.Drop(ctx, h); err != nil {
			t.Fatal(i, err)
		}
		w.check(i, "drop", old, nil, w.space(), nil)
		return
	}

	before := w.space()
	w.left = map[string]bool{}
	for p, f := range d.rec.files {
		st, err := lfsync.DataStatAt(d.abs(p))
		w.left[p] = err == nil && st.SameFile(f.st)
	}
	op, set, from := "place", contract.DataSet{}, w.at
	switch n := w.r.IntN(8); {
	case has && n == 0:
		op, set = "delete", h
		at := d.now()
		w.version++
		set.Version, set.DeletedAt = w.version, &at
	case has && n == 1:
		op, set = "move", h
		w.version++
		w.at = map[string]string{"data": "datasets/x", "datasets/x": "data"}[w.at]
		set.Version, set.Path = w.version, w.at
		w.src.rec.sets[w.at] = set
		w.mirror()
	default:
		set = w.next()
	}
	kill := -1
	if w.r.IntN(2) == 0 {
		kill = w.r.IntN(60)
		op += fmt.Sprint(", killed at ", kill)
	}
	var err error
	for range 20 {
		if kill >= 0 {
			d.s.before = func(string, string) error {
				if kill--; kill < 0 {
					return errKilled
				}
				return nil
			}
		}
		move := strings.HasPrefix(op, "move")
		if move {
			if _, moved := d.rec.sets[w.at]; moved {
				err = nil
			} else {
				err = d.s.Move(ctx, set, from)
			}
		}
		if set.DeletedAt == nil && (!move || contract.IsCode(err, contract.CodeInvalidState)) {
			if _, err = d.pull(w.src, set, -1); err == nil && !move {
				err = d.s.Place(ctx, set)
			} else if err == nil {
				err = d.s.Move(ctx, set, from)
			}
		} else if set.DeletedAt != nil {
			err = d.s.Place(ctx, set)
		}
		if err == nil {
			d.s.before = nil
			break
		}
		if kill >= 0 {
			t.Fatalf("step %d, %s: %v", i, op, err)
		}
		d.kill()
		d.start()
		kill = -1
		d.s.before = nil
	}
	if err != nil {
		t.Fatalf("step %d, %s: %v", i, op, err)
	}
	new := map[string]string{}
	if set.DeletedAt == nil {
		new = w.lines(d.s, set)
	}
	w.check(i, op, old, new, before, &set)
	if has && (set.DeletedAt != nil || set.ManifestID != h.ManifestID) && w.r.IntN(3) == 0 {
		w.back(i, op, h)
	}
}

func (d *device) now() int64 { return d.clock.Now().UnixMilli() }

// check compares the space with what the table of data.md §5.4 says. old and new are the lines of the versions, before is the
// space as it was.
func (w *world) check(i int, op string, old, new, before map[string]string, set *contract.DataSet) {
	d, t := w.d, w.t
	now := w.space()
	id := func(text string) string {
		if text == "" {
			return ""
		}
		return contentIDOf([]byte(text))
	}
	beside := map[string]bool{}
	for p, text := range now {
		if strings.Contains(p, "(conflict from") {
			beside[text] = true
		}
	}
	for p, text := range before {
		switch got := now[p]; {
		case got == text || strings.Contains(p, "(conflict from") && !strings.HasPrefix(p, w.at):
		case id(text) == old[p]: // the version here left it so
		case !beside[text]:
			t.Errorf("step %d, %s: what a program wrote to %s is gone: %q, now %q", i, op, p, text, got)
		}
	}
	for p, line := range new {
		_, wasThere := before[p]
		if got := id(now[p]); got != line && (old[p] != line || wasThere && got != id(before[p])) {
			t.Errorf("step %d, %s: %s has %q, before %q", i, op, p, now[p], before[p])
		}
	}
	for p := range old {
		if text, there := now[p]; there && new[p] == "" && id(text) == old[p] && w.left[p] {
			t.Errorf("step %d, %s: %s should be gone", i, op, p)
		}
	}
	for p, f := range d.rec.files {
		if st, err := os.Stat(d.abs(p)); set != nil && new[p] != "" && new[p] != old[p] && (err != nil || st.ModTime().UnixNano() != f.st.MtimeNs || st.Size() != f.st.Size) {
			t.Errorf("step %d, %s: the record of %s is not the file, %v", i, op, p, err)
		}
	}
	if len(d.rec.open) != 0 {
		t.Errorf("step %d, %s: open steps %v", i, op, d.rec.open)
	}
	for _, p := range slices.Sorted(maps.Keys(now)) {
		if strings.Contains(p, "lunafold") {
			t.Errorf("step %d, %s: %s in the space", i, op, p)
		}
	}
}

// back restores the version that was replaced or deleted, and looks for all of its files that programs left as they were.
func (w *world) back(i int, op string, h contract.DataSet) {
	d, t := w.d, w.t
	lines := w.lines(d.s, h)
	_, err := d.restore(h.Path, h.Version)
	if contract.IsCode(err, contract.CodeNotFound) && d.by != byClone {
		return // written over in place, or never kept
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("step %d, %s: restoring %d: %v", i, op, h.Version, err)
	}
	there := map[string]bool{}
	for _, text := range w.space() {
		there[contentIDOf([]byte(text))] = true
	}
	for p, line := range lines {
		if !there[line] {
			t.Errorf("step %d, %s: %s of version %d did not come back", i, op, p, h.Version)
		}
	}
}

// Transfers, placing, looks, restores and clean-ups at the same time: nothing waits for ever, and nothing that somebody needs is
// cleaned away.
func TestAllAtOnce(t *testing.T) {
	t.Run("as this disk does", func(t *testing.T) { allAtOnce(t, 0) })
	t.Run("links", func(t *testing.T) { allAtOnce(t, byLink) })
}

func allAtOnce(t *testing.T, by keeping) {
	src := newDevice(t, "lap-a", laptop, 0)
	d := newDevice(t, "mac-b", machine, by)
	sets := make([]contract.DataSet, 6)
	for i := range sets {
		p := fmt.Sprintf("m%d.pt", i)
		src.write(p, noise(uint64(i%4), 6*mib)) // two have the bytes of others
		sets[i] = src.settle(p, 1)
	}
	d.write("own.pt", noise(9, 3*mib))
	own := d.settle("own.pt", 1)
	ended := make(chan struct{})
	var work, tidy sync.WaitGroup
	for _, set := range sets {
		work.Go(func() {
			for cut := 0; ; cut = -1 {
				_, err := d.pull(src, set, cut)
				if err == nil {
					err = d.s.Place(ctx, set)
					if onPC && contract.IsCode(err, contract.CodeInvalidState) {
						continue // the only copy went to the other file with these bytes: they come again
					}
				}
				if errors.Is(err, errCut) {
					continue
				}
				if err != nil {
					t.Error(set.Path, err)
				}
				return
			}
		})
	}
	work.Go(func() {
		for i := range 10 {
			if _, _, err := d.s.Keep(ctx, spaceID, "own.pt"); err != nil {
				t.Error(err)
			}
			at := own
			at.Version = int64(100 + i)
			if err := d.s.Past(ctx, at, false); err != nil {
				t.Error(err)
			}
			if _, err := d.s.Room(spaceID); err != nil {
				t.Error(err)
			}
		}
	})
	tidy.Go(func() {
		for {
			select {
			case <-ended:
				return
			default:
				if err := d.s.Tidy(ctx); err != nil {
					t.Error(err)
				}
			}
		}
	})
	work.Wait()
	close(ended)
	tidy.Wait()
	for i, set := range sets {
		if d.read(set.Path) != src.read(set.Path) {
			t.Errorf("m%d.pt has other bytes", i)
		}
	}
	for _, id := range []string{contentIDOfFile(t, d, "own.pt"), contentIDOfFile(t, d, "m0.pt")} {
		if !onPC && !slices.Contains(d.kept(), id) {
			t.Error("a file that is here lost its kept bytes")
		}
	}
}

// The first uses of a space can come together: they find one data folder. Each device has a part of its own in it, and a machine
// takes the nearest folder that only it can change.
func TestOneDataFolder(t *testing.T) {
	for _, kind := range []contract.DeviceKind{laptop, machine} {
		d := newDevice(t, "mac-b", kind, 0)
		want := filepath.Join(d.o.Folder, "mac-b")
		if kind == machine {
			if d.s.o.Folder = ""; runtime.GOOS == "windows" {
				want = filepath.Join(d.root, ".lunafold-tmp-data", "mac-b") // nobody else can open it there
			}
		}
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				sp, err := d.s.space(spaceID)
				if err != nil {
					t.Error(err)
					return
				}
				defer sp.Close()
				if sp.f.path != want {
					t.Errorf("%s: the data folder is %s, want %s", kind, sp.f.path, want)
				}
			})
		}
		wg.Wait()
	}
	if runtime.GOOS == "windows" {
		return // no bits of a folder say who may change it
	}
	d := newDevice(t, "mac-b", machine, 0)
	d.s.o.Folder = ""
	must(t, os.Chmod(filepath.Dir(d.root), 0o777)) // anybody can put another folder in its place
	if sp, err := d.s.space(spaceID); err == nil {
		defer sp.Close()
		if strings.HasPrefix(sp.f.path, filepath.Dir(d.root)+"/") {
			t.Errorf("the data folder is %s", sp.f.path)
		}
		must(t, os.RemoveAll(filepath.Dir(sp.f.path)))
	}
}

func contentIDOfFile(t *testing.T, d *device, p string) string {
	t.Helper()
	id, err := d.s.contentOf(ctx, d.abs(p))
	must(t, err)
	return id
}
