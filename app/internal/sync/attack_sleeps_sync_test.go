//go:build darwin || linux

package sync_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A random story that begins with the way for big files awake and in which it falls asleep, the router first, last or in between, with
// programs that are killed at a random step of their first start. Then the story goes on, and in the end every text that nobody took
// away is somewhere, and all have the same.
func TestAttackAStoryFallsAsleep(t *testing.T) {
	n, seed := 60, rand.Uint64()>>1
	if v, err := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_STORIES")); err == nil {
		n = v
	}
	if v, err := strconv.ParseUint(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 64); err == nil {
		seed = v
	}
	for i := range n {
		at := seed + uint64(i)
		t.Run(fmt.Sprint("seed ", at), func(t *testing.T) { t.Parallel(); fallsAsleep(t, newTown(t), at) })
	}
}

func fallsAsleep(t *testing.T, w *town, seed uint64) {
	s := &story{town: w, r: rand.New(rand.NewPCG(seed, 11)), alive: map[string]bool{}, last: map[string]map[*hand]string{}, loose: map[string]bool{}, fresh: map[*hand]bool{}, cut: map[string]bool{},
		paths: storyPaths, held: map[*hand]map[string]bool{}}
	if seed%4 >= 2 {
		s.paths, w.pack = packPaths, 1
	}
	defer func() {
		if t.Failed() {
			t.Logf("LUNAFOLD_TEST_SEED=%d LUNAFOLD_TEST_STORIES=1, killed at %q", seed, w.died)
		}
	}()
	lap := w.device("lap", contract.DeviceLaptop)
	w.device("gpu", contract.DeviceMachine)
	w.repo(lap)
	for range 4 + s.r.IntN(8) {
		s.step(lap)
		if t.Failed() {
			return
		}
	}
	if s.r.IntN(3) == 0 {
		s.rest()
	}
	// What the program of before had put into its trash is its own: that stays on the disk (data-moves.md §2.1).
	for _, d := range s.devs {
		trash, err := d.store.Trash()
		ok(t, err)
		for _, old := range trash {
			ok(t, d.store.ReadManifest(old.Set, func(f contract.DataFile) error {
				for text := range s.alive {
					for _, all := range []string{text, weights(text)} {
						if f.ContentID() == contract.ContentID([]contract.Chunk{{SHA256: contract.SHA256Hex([]byte(all)), Size: int64(len(all))}}) {
							s.say("%q was in the trash of %s", text, d.id)
							delete(s.alive, text)
						}
					}
				}
				return nil
			}))
		}
	}
	routerFirst := seed%2 == 0
	s.say("the way falls asleep, the router first: %v", routerFirst)
	if routerFirst {
		w.routerAsleep()
	}
	for _, i := range s.r.Perm(len(s.devs)) {
		d := s.devs[i]
		s.say("%s gets the program of now", d.id)
		d.stop()
		d.old, d.waiting = true, 0
		if s.r.IntN(2) == 0 {
			w.mu.Lock()
			w.cutAt = w.points + 1 + s.r.IntN(8)
			w.mu.Unlock()
		}
		d.start()
		d.scan()
		d.revive()
		if !routerFirst && s.r.IntN(2) == 0 { // a person goes on while only a part is new
			p := s.paths[s.r.IntN(len(s.paths))]
			s.write(d, p)
			d.scan()
			d.revive()
		}
	}
	if !routerFirst {
		s.say("the router sleeps")
		w.routerAsleep()
		for _, d := range s.devs {
			d.router.SetState(contract.ConnConnecting)
			d.router.SetState(contract.ConnReady)
			d.scan()
			d.revive()
		}
	}
	w.hub = fakes.NewDataHub(nil) // nobody asks it any more
	w.sleeps = true
	for _, p := range s.paths {
		s.loose[p] = true // who wrote last while a part was old is not the question here
	}
	for range 4 + s.r.IntN(6) {
		s.step(lap)
		if t.Failed() {
			return
		}
	}
	s.rest()
	for _, d := range w.devs {
		d.stop()
	}
}
