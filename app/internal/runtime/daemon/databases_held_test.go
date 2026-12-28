//go:build unix

package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
)

// Each test here holds a line of databases.go that only protects: without it something starts, and no other test sees it.

// The fetch takes minutes: at its end another program has shop's port.
func TestThePortIsTakenDuringTheFetch(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	w.docker.During["pull"] = func() { answers(t, port) }
	w.start()
	w.soon(func() (here bool) {
		w.docker.Change(func() { here = len(w.docker.Images) > 0 })
		return here && !w.busy()
	})
	w.looks()
	if did := w.did(); slices.Contains(did, "up") {
		t.Fatalf("did %q, %s", did, w.states())
	}
	w.until(w.c, noted("which another program has here"))
}

// What cannot be written down does not start: the next start of the daemon would start it again. It is not tried without a rest,
// and once it can be written down, it goes on.
func TestNothingStartsThatIsNotWrittenDown(t *testing.T) {
	for name, set := range map[string]func(w *databaseWorld) (started func() bool){
		"Docker": func(w *databaseWorld) func() bool {
			port, up := freePort(t), false
			w.composed("shop", 1, port)
			w.docker.During["up -d"] = func() { answers(t, port) }
			return func() bool { up = up || slices.Contains(w.did(), "up"); return up }
		},
		"Homebrew": func(w *databaseWorld) func() bool {
			w.project("shop", 1, shop(""))
			w.proof("shop")
			w.homebrew(freePort(t), "redis").comes()
			return func() bool { return homebrew.Started(w.opts.Home, "redis") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newDatabaseWorld(t)
			started := set(w)
			memory := filepath.Join(w.paths.StateDir, "ready.json")
			if err := os.MkdirAll(memory, 0o700); err != nil { // no file takes the place of a folder
				t.Fatal(err)
			}
			w.start()
			rest := func() (ends time.Time) {
				w.d.ready.mu.Lock()
				defer w.d.ready.mu.Unlock()
				return w.d.ready.rests["databases"]
			}
			w.soon(func() bool { return !rest().IsZero() || started() })
			was := rest()
			if !started() { // a start would hold up the looks
				w.looks()
			}
			if started() || rest() != was {
				t.Fatalf("started: %v, rests until %s, then %s", started(), was, rest())
			}
			if err := os.Remove(memory); err != nil {
				t.Fatal(err)
			}
			w.d.ready.mu.Lock()
			delete(w.d.ready.rests, "databases")
			w.d.ready.mu.Unlock()
			w.d.ready.wake()
			w.soon(started)
		})
	}
}

// Everything was back when the old laptop got one more service: its formula comes here too, and nothing starts it.
func TestAFormulaThatComesLater(t *testing.T) {
	w := newDatabaseWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	b := w.homebrew(freePort(t))
	b.comes()
	w.start()
	w.until(w.c, both(readyAre(1, 1), in(contract.RestoreEverything)))
	w.looks()
	w.formulae("redis")
	w.list.Homebrew.Formulae[0].Started = true
	w.tell()
	w.d.ready.wake()
	w.soon(func() bool { return b.here("redis") })
	w.looks()
	if n := b.did("services"); n != 0 {
		t.Errorf("%d starts, %s", n, w.memory())
	}
}

// Somebody answers at the formula's port, such as a tunnel to a server: Homebrew's does not start, also once that one is gone.
func TestSomebodyIsAtAFormulasPort(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	b := w.homebrew(port, "postgresql@18")
	b.comes()
	end := answers(t, port)
	w.start()
	w.soon(func() bool { return b.here("postgresql@18") })
	w.looks()
	end()
	w.looks()
	if n := b.did("services"); n != 0 {
		t.Fatalf("%d starts, %s", n, w.memory())
	}

	// He comes between a look and the start.
	answers(t, port)
	r, was := w.d.ready, start{State: isWaiting, Brought: true}
	r.looking.Lock()
	defer r.looking.Unlock()
	r.mu.Lock()
	r.mem.Formulae = map[string]start{"postgresql@18": was}
	r.mu.Unlock()
	if r.startFormula(t.Context(), "postgresql@18", was, port); b.did("services") != 0 {
		t.Errorf("it started: %s", w.memory())
	}
}
