//go:build darwin || linux

package sync_test

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A big file ends on a server, and the computer that has it too is a Windows PC. The file sync has no content of it there, only what the
// disk says: a file that nobody changed gives way without a copy, and what was deleted stays so. An edit on the PC is kept.
func TestHandABigFileEndsForAPC(t *testing.T) {
	const p = "p/m.pt"
	for name, end := range map[string]struct {
		does func(d *hand)
		want string
	}{
		"deleted":                {func(d *hand) { d.remove(p) }, "(none)"},
		"written small":          {func(d *hand) { d.write(p, "small") }, "small"},
		"a folder took its name": {func(d *hand) { d.remove(p); d.write(p+"/a.txt", "a") }, "(none)"},
	} {
		for _, edited := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", edited on the PC"}[edited], func(t *testing.T) {
				w := newTown(t)
				w.pc = "lap"
				lap, gpu := w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
				w.repo(lap)
				lap.write(p, weights("one"))
				w.settle()
				w.gives(gpu, p)
				end.does(gpu)
				gpu.scan()
				if edited {
					lap.write(p, weights("mine"))
				}
				lap.scan()
				w.settle()
				w.same()
				if edited {
					mine := 0
					for _, text := range lap.files() {
						if text == "mine" {
							mine++
						}
					}
					if mine != 1 {
						t.Errorf("the edit of the PC is there %d times", mine)
					}
					return
				}
				for _, d := range w.devs {
					if d.noCopies(); name != "a folder took its name" {
						d.has(p, end.want)
					}
				}
			})
		}
	}
}
