//go:build darwin || linux

package sync_test

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the router can carry it carries (data.md §2.1): the straight path is for what it has no room for.

const muchRoom = 4 << 30

// film writes a file that is big by its size alone, with this text at its end.
func (d *hand) film(p, text string) {
	d.t.Helper()
	ok(d.t, os.MkdirAll(d.abs("p"), 0o755))
	f, err := os.Create(d.abs(p + ".tmp"))
	ok(d.t, err)
	_, err = f.WriteAt([]byte(text), 70<<20)
	ok(d.t, err)
	ok(d.t, f.Close())
	ok(d.t, os.Rename(d.abs(p+".tmp"), d.abs(p)))
}

func sameBytes(t *testing.T, a, b *hand, p string) {
	t.Helper()
	x, err := os.ReadFile(a.abs(p))
	ok(t, err)
	if y, err := os.ReadFile(b.abs(p)); err != nil || !bytes.Equal(x, y) {
		t.Errorf("%s does not have %s as %s has it: %d bytes, %v", b.id, p, a.id, len(y), err)
	}
}

// A film and a weights file reach every computer through the router, a new one while the first is off, and a server too. Nobody
// says a word of data.
func TestHandRoomForAll(t *testing.T) {
	for _, server := range []bool{false, true} {
		t.Run(map[bool]string{false: "two computers", true: "and a server"}[server], func(t *testing.T) {
			w := newTown(t)
			w.realWays()
			w.roomBig(muchRoom)
			lap, mac := w.device("lap", contract.DeviceLaptop), w.device("mac", contract.DeviceLaptop)
			if server {
				w.device("gpu", contract.DeviceMachine)
			}
			w.repo(lap)
			lap.film("p/film.mov", "one")
			lap.write("p/m.pt", weights("one"))
			w.settle()
			lap.stop()
			w.device("new", contract.DeviceLaptop)
			w.settle()
			for _, d := range w.devs[1:] {
				sameBytes(t, lap, d, "p/film.mov")
				d.has("p/m.pt", "one")
			}
			lap.start()
			mac.write("p/m.pt", weights("two"))
			w.settle()
			lap.remove("p/film.mov")
			w.settle()
			for _, d := range w.devs {
				d.has("p/m.pt", "two")
				d.noCopies()
				if d.read("p/film.mov") != "(none)" {
					t.Errorf("%s still has the film", d.id)
				}
			}
			w.same()
			if said := w.hub.All(handNS); len(said) > 0 {
				t.Errorf("the router heard of big files: %+v", said)
			}
		})
	}
}

// Two computers change a big file that the router carries, both offline: a conflict copy on both, as for any file.
func TestHandRoomBothChange(t *testing.T) {
	w := newTown(t)
	w.realWays()
	w.roomBig(muchRoom)
	lap, mac := w.device("lap", contract.DeviceLaptop), w.device("mac", contract.DeviceLaptop)
	w.repo(lap)
	lap.write("p/m.pt", weights("one"))
	w.settle()
	lap.write("p/m.pt", weights("two"))
	mac.write("p/m.pt", weights("three"))
	w.settle()
	for _, d := range w.devs {
		if got := d.texts("p/m.pt"); !slices.Equal(got, []string{"three", "two"}) {
			t.Errorf("%s has %q", d.id, got)
		}
	}
	w.same()
}

// The router has no room for a film: the code beside it goes on, the server gets the film on the straight path, and the other
// computer does not. With room again it reaches that one by itself, and no version is lost on the way.
func TestHandNoRoomThenRoom(t *testing.T) {
	w := newTown(t)
	w.realWays()
	lap, mac, gpu := w.device("lap", contract.DeviceLaptop), w.device("mac", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
	w.repo(lap)
	lap.write("p/m.pt", weights("one"))
	lap.write("p/n.pt", weights("other"))
	lap.write("p/new.py", "code")
	w.settle()
	mac.has("p/new.py", "code")
	gpu.has("p/m.pt", "one")
	mac.has("p/m.pt", "(none)")
	w.isData("p/m.pt")
	gpu.write("p/m.pt", weights("two"))
	w.settle()
	lap.has("p/m.pt", "two")

	w.roomBig(3 << 20 / 2) // for one of them
	w.settle()
	if one, two := w.hubLive("p/m.pt"), w.hubLive("p/n.pt"); one == two {
		t.Errorf("m.pt is a big file: %v, and n.pt: %v", one, two)
	}
	w.roomBig(muchRoom)
	w.settle()
	for _, d := range w.devs {
		d.has("p/m.pt", "two")
		d.has("p/n.pt", "other")
		d.noCopies()
	}
	w.isOrdinary("p/m.pt")
	w.isOrdinary("p/n.pt")
	w.same()
}

// A project that comes to a router with room for its code alone does not wait for its films, and what is renamed, or is there already
// as another file, needs no room.
func TestHandNoRoomForWhatIsThere(t *testing.T) {
	w := newTown(t)
	w.realWays()
	w.roomBig(muchRoom)
	lap, mac := w.device("lap", contract.DeviceLaptop), w.device("mac", contract.DeviceLaptop)
	w.repo(lap)
	lap.write("p/m.pt", weights("one"))
	w.settle()
	w.roomBig(0)
	lap.rename("p/m.pt", "p/n.pt")
	lap.write("p/copy.pt", weights("one"))
	lap.write("q/film.pt", weights("new"))
	lap.write("q/main.py", "code")
	w.settle()
	mac.has("p/m.pt", "(none)")
	mac.has("p/n.pt", "one")
	mac.has("p/copy.pt", "one")
	mac.has("q/main.py", "code")
	mac.has("q/film.pt", "(none)")
	if set := w.isData("q/film.pt"); set.Home != "lap" {
		t.Errorf("it is said to be on %s", set.Home)
	}
}

// The router refuses an upload that it had room for a moment ago: the big file becomes the data layer's, and the rest goes on.
func TestHandRoomGoneMeanwhile(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run(map[bool]string{true: "a new project", false: "a change"}[first], func(t *testing.T) {
			w := newTown(t)
			w.realWays()
			w.roomBig(muchRoom)
			lap, gpu := w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
			w.repo(lap)
			p := "p/"
			if first {
				p = "q/"
			}
			lap.write(p+"m.pt", weights("one"))
			lap.write(p+"a.py", "code")
			lap.st.fullSize, gpu.st.fullSize = int64(len(weights("one"))), int64(len(weights("one")))
			w.settle()
			gpu.has(p+"a.py", "code")
			gpu.has(p+"m.pt", "one")
			w.isData(p + "m.pt")
			w.same()
		})
	}
}

// The server's file had no room once. When it has, the computer gives it to the file sync, and the server does not take it back.
func TestHandRoomForTheServersFile(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	gpu.write("p/m.pt", weights("one"))
	w.settle()
	w.isData("p/m.pt")
	w.roomBig(int64(len(weights("one"))) + contract.BlobOverheadBytes*2) // for this one alone
	lap.scan()
	w.isOrdinary("p/m.pt")
	w.settle()
	w.isOrdinary("p/m.pt")
	w.same()
	gpu.has("p/m.pt", "one")
}

// While the router does not say how much room there is, a big file waits and nothing is said of it. Everything else goes on.
func TestHandRoomUnknown(t *testing.T) {
	w := newTown(t)
	w.realWays()
	w.roomBig(muchRoom)
	lap, mac := w.device("lap", contract.DeviceLaptop), w.device("mac", contract.DeviceLaptop)
	w.repo(lap)
	lap.write("p/m.pt", weights("one"))
	lap.write("p/main.py", "print(2)")
	lap.st.silent.Store(true)
	_ = lap.s.Rescan(handCtx, handNS)
	lap.look()
	if _, has := w.st.Entry(handNS, "p/m.pt"); has || len(w.hub.All(handNS)) > 0 {
		t.Error("somebody said the file")
	}
	if left := lap.s.UnsentPaths(handNS); !slices.Contains(left, "p/m.pt") {
		t.Errorf("only %q wait", left)
	}
	lap.st.silent.Store(false)
	w.settle()
	mac.has("p/m.pt", "one")
	mac.has("p/main.py", "print(2)")
	w.isOrdinary("p/m.pt")
}

// A computer without a way to the others changes a file that is a big one: its version stays with it, and the others go on with
// theirs. With a way it goes to them.
func TestHandNobodyCouldFetchIt(t *testing.T) {
	w := newTown(t)
	w.realWays()
	lap, mac, gpu := w.device("lap", contract.DeviceLaptop), w.device("mac", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
	w.repo(lap)
	lap.write("p/m.pt", "small")
	w.settle()
	lap.write("p/m.pt", weights("one"))
	w.settle()
	mac.has("p/m.pt", "small")
	mac.write("p/m.pt", weights("mine"))
	w.settle()
	gpu.write("p/m.pt", weights("two"))
	w.settle()
	lap.has("p/m.pt", "two")
	mac.has("p/m.pt", "mine")
	if set := w.isData("p/m.pt"); set.Home != "gpu" {
		t.Errorf("the current version is of %s", set.Home)
	}
	w.ways(func(from, to *hand) bool { return from.kind != to.kind })
	w.settle()
	for _, d := range []*hand{lap, gpu} {
		if got := strings.Join(d.texts("p/m.pt"), " "); !strings.Contains(got, "two") {
			t.Errorf("%s has %q", d.id, got)
		}
	}
	if len(w.where("mine")) == 0 {
		t.Error("what the computer wrote is nowhere")
	}
}
