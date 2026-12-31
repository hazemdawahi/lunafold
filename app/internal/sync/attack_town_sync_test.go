//go:build darwin || linux

package sync_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// anywhere reports whether a device has the text in any file.
func (d *hand) anywhere(text string) bool {
	for _, have := range d.files() {
		if have == text {
			return true
		}
	}
	return false
}

// The hub and the laptop have the program of now, the server still has the one of before, with a newer big text that nobody else has.
func TestAttackTheServerIsNotUpdated(t *testing.T) {
	for name, does := range map[string]func(lap *hand){
		"nobody does anything":          func(*hand) {},
		"the laptop edits its own":      func(lap *hand) { lap.write("p/m.pt", "an edit on the laptop") },
		"the laptop deletes its own":    func(lap *hand) { lap.remove("p/m.pt") },
		"the laptop renames its own":    func(lap *hand) { lap.rename("p/m.pt", "p/n.pt") },
		"the laptop renames the folder": func(lap *hand) { lap.rename("p", "q") },
	} {
		for _, older := range []string{"small", "big"} {
			for _, restart := range []bool{false, true} {
				t.Run(fmt.Sprint(name, ", older is ", older, ", restart ", restart), func(t *testing.T) {
					w, lap, gpu := pair(t)
					w.repo(lap)
					lap.write("p/m.pt", "small one")
					w.settle()
					if older == "big" {
						lap.write("p/m.pt", weights("big one"))
						w.settle()
						gpu.has("p/m.pt", "big one")
					}
					lap.stop() // the lid is closed while the server writes a newer one
					gpu.write("p/m.pt", weights("the newest, only on gpu"))
					w.settle()
					if !w.marked("p/m.pt") {
						t.Fatal("it is no big file")
					}
					// The update of the hub and of the laptop. The server keeps the program of before, and hears that this hub has no such way.
					w.routerAsleep()
					w.on.Store(false)
					w.st.NewerOn("p/m.pt", "gpu")
					if restart {
						gpu.restart()
					} else {
						gpu.router.SetState(contract.ConnConnecting)
						gpu.router.SetState(contract.ConnReady)
					}
					gpu.scan()
					lap.old = true
					lap.start()
					does(lap)
					for range 6 {
						lap.scan()
						gpu.scan()
					}
					t.Logf("lap has %v\ngpu has %v", lap.files(), gpu.files())
					if !gpu.anywhere("the newest, only on gpu") && !lap.anywhere("the newest, only on gpu") {
						t.Errorf("LOST: the newest text of the server is on no disk")
					}
					// Then the server gets the program of now too.
					w.st.NewerOn("p/m.pt", "")
					gpu.stop()
					gpu.old = true
					gpu.start()
					w.settle()
					for _, d := range w.devs {
						if !d.anywhere("the newest, only on gpu") {
							t.Errorf("after the update %s lacks the newest text: %v", d.id, d.files())
						}
					}
				})
			}
		}
	}
}

// The server is new and the laptop is not: the same the other way round.
func TestAttackTheLaptopIsNotUpdated(t *testing.T) {
	for _, what := range []string{"nothing", "edit", "delete"} {
		t.Run(what, func(t *testing.T) {
			w, lap, gpu := pair(t)
			w.repo(lap)
			lap.write("p/m.pt", "small one")
			w.settle()
			gpu.stop()
			lap.write("p/m.pt", weights("the newest, only on lap"))
			w.settle()
			w.routerAsleep()
			w.on.Store(false)
			w.st.NewerOn("p/m.pt", "lap")
			lap.router.SetState(contract.ConnConnecting)
			lap.router.SetState(contract.ConnReady)
			gpu.old = true
			gpu.start()
			switch what {
			case "edit":
				gpu.write("p/m.pt", "an edit on gpu")
			case "delete":
				gpu.remove("p/m.pt")
			}
			for range 6 {
				gpu.scan()
				lap.scan()
			}
			t.Logf("lap has %v\ngpu has %v", lap.files(), gpu.files())
			if !lap.anywhere("the newest, only on lap") {
				t.Errorf("LOST: the newest text of the laptop is on no disk")
			}
		})
	}
}

// Files that git ignores and that only the way of before carried: what the update leaves, and who says so.
func TestAttackWhatGitIgnores(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/.gitignore", "data/\nruns/\n")
	lap.write("p/data/train.bin", weights("the data"))
	w.settle()
	gpu.has("p/data/train.bin", "the data")
	lap.stop()
	gpu.write("p/runs/result.pt", weights("the result of a night"))
	w.settle()
	w.asleep(lap, gpu)
	w.settle()
	t.Logf("lap has %v\ngpu has %v", lap.files(), gpu.files())
	for _, d := range w.devs {
		var says []string
		for _, m := range d.s.Warnings() {
			says = append(says, fmt.Sprint(m.Code, " ", m.Details))
		}
		t.Logf("%s says %q", d.id, says)
	}
}

// A large file becomes small and a small one large, in both orders on two machines, with a kill at each step, in the ordinary way.
func TestAttackSizesCross(t *testing.T) {
	big, small := weights("large text"), "small text"
	for name, first := range map[string]string{"large to small": big, "small to large": small} {
		for _, order := range []string{"lap first", "gpu first", "at once"} {
			t.Run(name+", "+order, func(t *testing.T) {
				t.Parallel()
				for n := 1; ; n++ {
					w := newOrdinaryTown(t)
					w.reads = true
					lap, gpu := w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
					w.repo(lap)
					lap.write("p/m.pt", first)
					w.settle()
					other := map[string]string{big: small + " of ", small: big[:10] + " of "}[first]
					long := func(s string) string {
						if first == small {
							return weights(s)
						}
						return s
					}
					w.mu.Lock()
					w.cutAt = w.points + n
					w.mu.Unlock()
					texts := []string{}
					says := func(d *hand) { s := other + d.id; texts = append(texts, s); d.write("p/m.pt", long(s)) }
					round := func(d *hand) {
						if !d.isDead() {
							d.scan()
						}
						if d.isDead() {
							d.revive()
						}
					}
					switch order {
					case "lap first":
						says(lap)
						round(lap)
						says(gpu)
						round(gpu)
					case "gpu first":
						says(gpu)
						round(gpu)
						says(lap)
						round(lap)
					default:
						says(lap)
						says(gpu)
					}
					w.settle()
					for _, d := range w.devs {
						for _, s := range texts {
							if !d.anywhere(strings.TrimRight(s, "\n")) {
								t.Errorf("killed at step %d (%s): %s lacks %q: %v", n, w.died, d.id, s, d.files())
							}
						}
						d.stop()
					}
					if t.Failed() {
						t.FailNow()
					}
					if w.died == "" {
						t.Logf("%d steps", n-1)
						return
					}
				}
			})
		}
	}
}

var (
	oldStories = []uint64{1179539477533028675, 3912039481204896450, 9046350980824422231, 8223635186703948511, 1943572480207456129, 4570356205096534693,
		4707237552949682871, 5799817887341537646, 7449385672297372571, 8942088323861284990, 2363231421282776674, 8682797564298754021}
	oldOrders = []uint64{1531816658908989279, 6945907892885123211, 8319652328082373232, 820117601706422078}
)

func TestAttackOldSeeds(t *testing.T) {
	for i, at := range slices.Concat(oldStories, oldOrders) {
		for again := range 3 {
			t.Run(fmt.Sprint(at, " ", again), func(t *testing.T) {
				t.Parallel()
				if i < len(oldStories) {
					tell(t, newOrdinaryTown(t), at)
				} else {
					hearsInPieces(t, newOrdinaryTown(t), at)
				}
			})
		}
	}
}
