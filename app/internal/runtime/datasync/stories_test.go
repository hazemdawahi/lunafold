//go:build darwin || linux

package datasync

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

var (
	stories = flag.Int("stories", 60, "how many random stories")
	first   = flag.Int("first", 0, "the number of the first one")
	packs   = flag.Bool("packs", false, "with packs in half of them")
	story   = flag.Int("story", -1, "tell only this one")
)

// Two laptops and a server on which people and programs write, delete and rename as they like, while lines are cut, answers are
// lost, disks fill, computers sleep and every program is stopped in the middle of a step. When it is quiet at last, every device
// has what the router has, and no text is gone that nobody replaced or deleted himself: it is in its place, or beside it as a
// conflict copy. What a laptop had and only the server replaced is there too, or in a trash (data.md §5.6: of a path's versions of
// one day that one device made only the newest waits there).
func TestStoriesOfThreeDevices(t *testing.T) {
	flushed := diskFlush
	diskFlush = func(string, []string) error { return nil }
	t.Cleanup(func() { diskFlush = flushed }) // after the last story
	from, to := *first, *first+*stories
	if *story >= 0 {
		from, to = *story, *story+1
	}
	for n := from; n < to; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()
			dirs := []string{t.TempDir(), t.TempDir(), t.TempDir()}
			synctest.Test(t, func(t *testing.T) { tellStory(t, uint64(n), dirs) })
		})
	}
}

var errCrash = errors.New("the program is stopped here")

func tellStory(t *testing.T, seed uint64, dirs []string) {
	rng := rand.New(rand.NewPCG(seed, 7))
	time.Sleep(time.Until(time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC))) // files have the time of this clock
	began := time.Now()
	w := newWorld(t, contract.SystemClock)
	w.fast, w.pack = true, 1000
	if rng.IntN(2) == 0 && *packs {
		w.pack = 2
	}
	fills := rng.IntN(3) == 0
	var logged sync.Mutex
	var log []string
	do := func(format string, args ...any) {
		logged.Lock()
		defer logged.Unlock()
		if log = append(log, time.Since(began).Round(time.Second).String()+" "+fmt.Sprintf(format, args...)); len(log) > 20000 {
			panic("it goes round and round:\n" + strings.Join(log[len(log)-60:], "\n"))
		}
	}
	defer func() {
		if t.Failed() {
			t.Logf("story %d:\n%s", seed, strings.Join(log, "\n"))
		}
	}()
	w.trace = do
	sock := &memory{}
	mac, air := w.device(macID, contract.DeviceLaptop, dirs[0], gpuID), w.device(airID, contract.DeviceLaptop, dirs[1], gpuID)
	gpu := w.device(gpuID, contract.DeviceMachine, dirs[2])
	gpu.listen, mac.start, air.start = sock.listen, w.joined(sock), w.joined(sock)
	all := []*device{mac, air, gpu}

	var dice sync.Mutex // the loops ask too
	draw := func(n int) int {
		dice.Lock()
		defer dice.Unlock()
		return rng.IntN(n)
	}
	calm := false
	w.hub.Lose = func(string, string) fakes.DataLoss {
		dice.Lock()
		defer dice.Unlock()
		if calm {
			return fakes.DataHeard
		}
		return []fakes.DataLoss{fakes.DataUnheard, fakes.DataUnanswered, fakes.DataUnanswered, 0, 0, 0, 0, 0, 0, 0, 0, 0}[rng.IntN(12)]
	}
	stopHub := w.runHub()
	for _, d := range all {
		d.up()
		d.online()
	}

	// Who wrote which text, and what became of it by hand. A text is of one file, and is written once.
	type fate struct {
		by       *device
		replaced bool // or deleted, by a person, or by a program that had the only one
		byServer bool
		path     string // where the server replaced it, in this step
		step     int
	}
	texts, step := map[string]*fate{}, 0
	last := map[string]int{} // the step in which a device made its last version of a data set
	setOf := func(p string) string {
		if w.pack == 2 {
			return strings.Split(p, "/")[0] // as far as anybody knows here, it is the folder's pack
		}
		return p
	}
	touch := func(d *device, p string) { // what is at p is about to go, by hand
		d.gone[p] = true
		old := texts[d.read(p)]
		if old == nil {
			return
		}
		if d.kind == contract.DeviceMachine {
			for _, l := range []*device{mac, air} {
				if slices.Contains(slices.Collect(maps.Values(l.texts())), d.read(p)) || old.by == l {
					old.byServer, old.path, old.step = true, p, step
					return
				}
			}
		}
		old.replaced = true
	}
	folders := []string{"data", "runs", "p/data"}
	anyPath := func() string {
		return folders[draw(2)] + "/" + []string{"a.txt", "b.txt", "c.txt", "s/d.txt", "s/e.txt"}[draw(5)]
	}
	aFile := func(d *device) string {
		if files := slices.Sorted(maps.Keys(d.texts())); len(files) > 0 {
			return files[draw(len(files))]
		}
		return ""
	}
	restart := func(d *device) {
		d.end()
		d.mu.Lock()
		d.crash = nil
		d.mu.Unlock()
		d.up()
		d.online()
	}
	for i := range 40 {
		d := all[draw(3)]
		step = i
		switch op := draw(20); op {
		case 0, 1, 2, 3, 4, 5:
			p, s := anyPath(), fmt.Sprintf("text %d of %s\n", i, d.name())
			touch(d, p)
			texts[s], last[d.name()+setOf(p)] = &fate{by: d}, i
			do("%s writes %s: %q", d.name(), p, s)
			d.writeAt(p, s, time.Now().Add(-time.Duration(draw(300))*time.Second-time.Duration(i)))
		case 6, 7:
			if p := aFile(d); p != "" {
				touch(d, p)
				do("%s removes %s: %q", d.name(), p, d.read(p))
				if err := os.Remove(d.path(p)); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
		case 8:
			if p, to := aFile(d), anyPath(); p != "" && p != to {
				if d.read(p) == "" {
					break // it went meanwhile
				}
				d.gone[p] = true
				touch(d, to)
				last[d.name()+setOf(to)] = i
				do("%s renames %s to %s: %q", d.name(), p, to, d.read(p))
				if err := os.MkdirAll(filepath.Dir(d.path(to)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(d.path(p), d.path(to)); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
		case 9:
			do("the lines are cut")
			w.cut()
		case 10:
			do("%s is away from the router", d.name())
			d.offline()
		case 11:
			do("%s is back at the router", d.name())
			d.offline()
			d.online()
		case 12:
			do("%s starts anew", d.name())
			restart(d)
		case 13, 14:
			left := draw(25)
			do("%s is stopped after %d steps", d.name(), left)
			d.end()
			var mu sync.Mutex
			d.crash = func(string, string) error {
				mu.Lock()
				defer mu.Unlock()
				if left--; left < 0 {
					return errCrash
				}
				return nil
			}
			d.up()
			d.online()
			time.Sleep(time.Duration(draw(600)) * time.Second)
			restart(d)
		case 15:
			if d.kind == contract.DeviceLaptop {
				do("%s sleeps", d.name())
				d.loop.Sleeping()
				d.offline()
				w.cut()
				time.Sleep(time.Duration(draw(7200)) * time.Second)
				d.loop.Woke()
				d.online()
			}
		case 16:
			if fills {
				do("%s has a full disk", d.name())
				d.mu.Lock()
				d.free = gib
				d.mu.Unlock()
			}
		case 17:
			do("%s has room", d.name())
			d.mu.Lock()
			d.free = 900 * gib
			d.mu.Unlock()
		case 18:
			do("a program on %s holds everything", d.name())
			d.mu.Lock()
			d.open = []contract.DataOpen{{Path: d.path(""), Folder: true}}
			for p := range d.texts() {
				d.open = append(d.open, contract.DataOpen{Path: d.path(p)})
			}
			d.busy = []contract.DataProject{{SpaceID: spaceID}}
			d.mu.Unlock()
		case 19:
			d.mu.Lock()
			d.open, d.busy = nil, nil
			d.mu.Unlock()
		}
		if draw(3) > 0 {
			d.loop.Changed(spaceID, nil)
		}
		time.Sleep([]time.Duration{0, time.Second, 40 * time.Second, 3 * time.Minute, 10 * time.Minute}[draw(5)])
	}

	do("it gets quiet")
	dice.Lock()
	calm = true
	dice.Unlock()
	w.hub.BringAll()
	for _, d := range all {
		d.mu.Lock()
		d.open, d.busy, d.free = nil, nil, 900*gib
		d.mu.Unlock()
		d.offline()
		d.online()
	}
	bad := "?"
	for i := range 60 {
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if i == 30 && slices.ContainsFunc(w.hub.Hub.All(spaceID), func(s contract.DataSet) bool {
			return s.DeletedAt == nil && !slices.Contains(slices.Collect(maps.Values(w.hub.Hub.Holders(spaceID, s.Path))), s.Version)
		}) {
			do("nobody has a version any more, which the next connection heals")
			for _, d := range all {
				d.offline()
				d.online()
			}
		}
		if bad = w.settled(all...); bad == "" && len(w.hub.Transfers()) == 0 {
			break
		}
	}
	if bad != "" {
		t.Errorf("after ten hours of quiet:\n%s\ntransfers: %d", bad, len(w.hub.Transfers()))
	}
	inPlace, trash := map[string]bool{}, map[string]bool{}
	for _, d := range all {
		for p, s := range d.texts() {
			inPlace[s] = true
			do("%s has %s: %q", d.name(), p, s)
		}
		maps.Copy(trash, d.kept())
	}
	for s, f := range texts {
		switch {
		case inPlace[s] || f.replaced:
		case !f.byServer && !trash[s]:
			t.Errorf("gone, and nobody replaced it: %q", s)
		case !f.byServer:
			t.Errorf("only in a trash, and nobody replaced it: %q", s)
		case last[f.by.name()+setOf(f.path)] > f.step: // of the versions of a day that one device made, only the newest waits in a trash
		case f.by.kind == contract.DeviceLaptop && !fills && !trash[s]:
			t.Errorf("the server replaced it, and no trash has it: %q", s)
		}
	}
	for _, d := range all {
		d.end()
	}
	stopHub()
	w.cut()
	synctest.Wait()
}
