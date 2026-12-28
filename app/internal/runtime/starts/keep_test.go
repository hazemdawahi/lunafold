//go:build !windows

package starts

import (
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A start for a project that is kept on one computer is refused, and one that waits when the click comes ends, with the words
// that the agent hears.
func TestAStartInAKeptProject(t *testing.T) {
	kept := &fakes.Kept{}
	in(t, func(w *world) {
		w.applied = 3 // it waits for its files
		w.o.Spaces = func() []contract.LocalSpace {
			return []contract.LocalSpace{{SpaceID: space, Path: w.space, Name: "dev", Kept: kept}}
		}
	}, func(t *testing.T, w *world) {
		id := w.starts()
		after(time.Minute)
		if n := w.note(id); n.State != waits {
			t.Fatalf("it is %s", n.State)
		}
		kept.Set("search-model", contract.KeepStopping)
		set(w, &w.applied, 9)
		after(time.Minute)
		w.notStarted(id, files, "This project stays on this computer only.")
		m := w.msg()
		m.Cwd = "search-model/src"
		if r := w.ask(m); r.State != contract.JobStartRefused || r.Why != contract.JobStartFolder {
			t.Errorf("the answer is %+v", r)
		}
		if w.calls.Load() != 0 {
			t.Error("lunafold-sh was called")
		}
	})
}
