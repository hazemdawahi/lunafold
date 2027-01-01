//go:build darwin || linux

package sync_test

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The separate way for very large files falls asleep (data-moves.md §2.1): what a program with it left on a disk, in the records of
// the file sync and at the router, and then the program without it on the same folders.

// routerAsleep: the router has no such way any more.
func (w *town) routerAsleep() {
	w.st.SetData(nil)
	w.st.SetRoomBig(nil)
	w.budget.Add(1)
}

// asleep gives the devices the program of now, and the router too.
func (w *town) asleep(devs ...*hand) {
	w.t.Helper()
	w.routerAsleep()
	for _, d := range devs {
		d.stop()
	}
	for _, d := range devs {
		d.old = true
		d.start()
	}
}

// kept are the files of the data layer of before, its records, its copies and its trash, with what is in them.
func (d *hand) kept() map[string]string {
	out := map[string]string{}
	for _, dir := range []string{filepath.Join(d.dir, "state"), filepath.Join(d.dir, "work", ".lunafold-data")} {
		_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
			if err != nil || !e.Type().IsRegular() || dir == filepath.Join(d.dir, "state") && !strings.HasPrefix(e.Name(), "data.db") {
				return nil
			}
			b, err := os.ReadFile(p)
			ok(d.t, err)
			out[p] = contract.SHA256Hex(b)
			return nil
		})
	}
	return out
}

func (d *hand) newer() (out []string) {
	for _, w := range d.s.Warnings() {
		if w.Code == contract.WarnUnsafePath && w.Details["rule"] == "newer_elsewhere" {
			out = append(out, fmt.Sprint(w.Details["path"], " on ", w.Details["device"]))
		}
	}
	return out
}

// Every kind of file that the data layer knew is there after it fell asleep, with its text, and everybody has what syncs.
func TestAsleepNothingIsLost(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	for _, p := range []string{"p/grown.pt", "p/edited.pt", "p/elsewhere.pt", "p/gone.pt", "p/both.pt", "p/shrunk.pt"} {
		lap.write(p, "small "+p)
	}
	w.settle()
	for _, p := range []string{"p/grown.pt", "p/edited.pt", "p/elsewhere.pt", "p/gone.pt", "p/both.pt", "p/shrunk.pt", "p/new.pt", "p/new-gone.pt"} {
		lap.write(p, weights("big "+p))
	}
	lap.write("p/.gitignore", "data/\n")
	lap.write("p/data/mine.bin", weights("ignored"))
	gpu.write("p/runs/of-gpu.pt", weights("made on gpu"))
	w.settle()
	for _, d := range w.devs {
		d.has("p/grown.pt", "big p/grown.pt")
	}
	if !w.marked("p/grown.pt") {
		t.Fatal("the program of before did not make it a big file")
	}
	// While no program runs, or right before that.
	lap.stop()
	gpu.stop()
	lap.write("p/edited.pt", weights("edited while off"))
	gpu.write("p/elsewhere.pt", weights("edited on gpu"))
	lap.write("p/both.pt", weights("of lap"))
	gpu.write("p/both.pt", weights("of gpu"))
	lap.write("p/shrunk.pt", "small once more")
	lap.remove("p/gone.pt")
	lap.remove("p/new-gone.pt")
	before := map[*hand]map[string]string{lap: lap.files(), gpu: gpu.files()}
	kept := map[*hand]map[string]string{lap: lap.kept(), gpu: gpu.kept()}

	w.asleep(lap, gpu)
	w.settle()

	for _, d := range w.devs {
		after := slices.Collect(maps.Values(d.files()))
		for p, text := range before[d] {
			if !slices.Contains(after, text) {
				// Another device's edit took its place, and the trash has it.
				d.trashed(text)
			}
			if d.read(p) == "(none)" {
				t.Errorf("%s: %s is gone", d.id, p)
			}
		}
		for p, text := range map[string]string{"p/grown.pt": "big p/grown.pt", "p/new.pt": "big p/new.pt", "p/edited.pt": "edited while off",
			"p/shrunk.pt": "small once more", "p/runs/of-gpu.pt": "made on gpu", "p/main.py": "print()"} {
			d.has(p, text)
			w.isEntry(p, d)
		}
		// Both texts are on each device, one of them under another name. Of a file that was edited on one device alone the other one
		// still brings the big text of before, on top of the same entry: these are two edits too, and each stays.
		for stem, want := range map[string][]string{"p/both": {"of gpu", "of lap"}, "p/elsewhere": {"big p/elsewhere.pt", "edited on gpu"}} {
			var both []string
			for p, text := range d.files() {
				if strings.HasPrefix(p, stem) {
					both = append(both, text)
				}
			}
			if slices.Sort(both); !slices.Equal(both, want) {
				t.Errorf("%s has %q of %s, want %q", d.id, both, stem, want)
			}
		}
		// Nobody can tell a delete of before from a file that never came, so it is not deleted anywhere.
		d.has("p/gone.pt", "big p/gone.pt")
		d.has("p/new-gone.pt", "big p/new-gone.pt")
		if now := d.kept(); !maps.Equal(now, kept[d]) {
			t.Errorf("%s: the records or the copies of before changed: %d files, had %d", d.id, len(now), len(kept[d]))
		}
	}
	if got := len(w.devs[1].files()) - len(w.devs[0].files()); got != 0 {
		t.Logf("lap has %v\ngpu has %v", lap.files(), gpu.files())
	}
	lap.has("p/data/mine.bin", "ignored")

	// From now on they are files as any other, through a restart too.
	lap.restart()
	lap.write("p/grown.pt", weights("next"))
	gpu.remove("p/new.pt")
	w.settle()
	gpu.has("p/grown.pt", "next")
	lap.has("p/new.pt", "(none)")
}

// isEntry fails when the router's entry has other bytes than the file at p.
func (w *town) isEntry(p string, d *hand) {
	w.t.Helper()
	b, err := os.ReadFile(d.abs(p))
	ok(w.t, err)
	en, has := w.st.Entry(handNS, p)
	if !has || en.ContentID != contract.ContentID([]contract.Chunk{{SHA256: contract.SHA256Hex(b), Size: int64(len(b))}}) && en.Size != int64(len(b)) {
		w.t.Errorf("%s: the router has %+v of what %s has", p, en, d.id)
	}
}

// The program of before was killed at any step of a hand-over, and then comes the program of now, which is itself killed at any
// step: the newest text is on every device, once.
func TestAsleepAfterAnyStep(t *testing.T) {
	for name, play := range map[string]func(w *town, lap *hand) string{
		"to big": func(w *town, lap *hand) string {
			lap.write("p/m.pt", weights("one"))
			return "one"
		},
		"to ordinary": func(w *town, lap *hand) string {
			lap.write("p/m.pt", weights("one"))
			w.settle()
			lap.git("p", "add", "m.pt")
			return "one"
		},
	} {
		for _, in := range []string{"before", "now"} {
			t.Run(name+", killed in the program of "+in, func(t *testing.T) {
				t.Parallel()
				for n := 1; ; n++ {
					w, lap, gpu := pair(t)
					w.repo(lap)
					lap.write("p/m.pt", "small")
					w.settle()
					want := play(w, lap)
					cut := func() { w.mu.Lock(); w.cutAt = w.points + n; w.mu.Unlock() }
					if in == "before" {
						cut()
						for range 2 {
							for _, d := range []*hand{lap, gpu} {
								if !d.isDead() {
									d.scan()
								}
								if !d.isDead() {
									d.look()
								}
								if !d.isDead() {
									d.takes()
								}
							}
						}
					} else {
						w.settle()
					}
					lap.old, gpu.old = true, true
					w.st.SetData(nil)
					w.st.SetRoomBig(nil)
					w.budget.Add(1)
					for _, d := range []*hand{lap, gpu} {
						if d.isDead() {
							d.revive()
						} else {
							d.restart()
						}
					}
					if in == "now" {
						lap.write("p/new.pt", weights("another"))
						cut()
					}
					w.settle()
					for _, d := range w.devs {
						d.has("p/m.pt", want)
						d.noCopies()
						d.stop()
					}
					if t.Failed() {
						t.Fatalf("killed at step %d, %s", n, w.died)
					}
					if w.died == "" {
						if n < 3 {
							t.Errorf("only %d steps", n-1)
						}
						return
					}
				}
			})
		}
	}
}

// The devices are new before the router is: that one still keeps the big file itself and takes no text at its path. The file stays as it
// is, without a copy, and goes up once the router is new, without a restart of the devices. What is written meanwhile stays too.
func TestAsleepBeforeTheRouterIs(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	for _, p := range []string{"p/m.pt", "p/edited.pt"} {
		lap.write(p, "small")
	}
	w.settle()
	for _, p := range []string{"p/m.pt", "p/edited.pt"} {
		lap.write(p, weights("one"))
	}
	w.settle()
	for _, d := range w.devs {
		d.stop()
		d.st.sent()
		d.old = true
		d.start()
		d.scan()
		if got := d.st.sent(); len(got) > 0 {
			t.Errorf("%s sends %+v", d.id, got)
		}
		d.has("p/m.pt", "one")
		d.noCopies()
	}
	gpu.write("p/edited.pt", weights("two"))
	gpu.scan()

	w.routerAsleep()
	for _, d := range w.devs {
		d.router.SetState(contract.ConnConnecting)
		d.router.SetState(contract.ConnReady)
		d.scan()
	}
	w.settle()
	for _, d := range w.devs {
		d.has("p/m.pt", "one")
		w.isEntry("p/m.pt", d)
		if all := slices.Collect(maps.Values(d.files())); !slices.Contains(all, "two") || !slices.Contains(all, "one") {
			t.Errorf("%s has %v", d.id, d.files())
		}
	}
	if a, b := lap.files(), gpu.files(); !maps.Equal(a, b) {
		t.Errorf("lap has %v\ngpu has %v", a, b)
	}
}

// The router has an older version only, and the machine with the newer one still has the program of before: the file is there as it
// was, and has a warning with that machine's name until the newer one comes.
func TestAsleepANewerOneElsewhereIsNamed(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/m.pt", "small")
	lap.write("p/other.pt", "small too")
	w.settle()
	gpu.write("p/m.pt", weights("grew on gpu"))
	gpu.scan()
	gpu.look()
	if !w.marked("p/m.pt") {
		t.Fatal("it is no big file")
	}
	gpu.stop() // it is off when the others get the program of now
	w.st.NewerOn("p/m.pt", "gpu")
	w.asleep(lap)
	mac := w.join("mac", contract.DeviceLaptop, true)
	w.settle()
	for _, d := range []*hand{lap, mac} {
		d.has("p/m.pt", "small")
		d.has("p/other.pt", "small too")
		if got := d.newer(); !slices.Equal(got, []string{"p/m.pt on gpu"}) {
			t.Errorf("%s names %q", d.id, got)
		}
	}
	lap.restart()
	w.settle()
	if got := lap.newer(); len(got) != 1 {
		t.Errorf("after a restart it names %q", got)
	}

	// That machine gets the program of now.
	w.st.NewerOn("p/m.pt", "")
	gpu.old = true
	gpu.start()
	w.settle()
	for _, d := range w.devs {
		d.has("p/m.pt", "grew on gpu")
		d.noCopies()
		if got := d.newer(); len(got) != 0 {
			t.Errorf("%s still names %q", d.id, got)
		}
	}
}
