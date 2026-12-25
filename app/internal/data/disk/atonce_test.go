//go:build darwin || linux

package disk

import (
	"iter"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Two versions can have the same bytes, and one is placed while the other one's last piece comes. A kept file gets its name under
// the ledger, as it is linked under it: Linux finds no file to link while its name goes to a new one.
func TestAKeptFileComesUnderTheLedger(t *testing.T) {
	eachMode(t, func(t *testing.T, by keeping) {
		src, d := newDevice(t, "lap-a", laptop, 0), newDevice(t, "mac-b", machine, by)
		src.write("a.pt", noise(1, 2*mib))
		landed := 0
		d.s.before = func(op, what string) error {
			if op == "land" {
				if landed++; d.s.ledger.TryLock() {
					d.s.ledger.Unlock()
					t.Error("a file that comes takes the name of a kept one while it may be linked")
				}
			}
			return nil
		}
		d.get(src, src.settle("a.pt", 1))
		if landed != 1 || d.read("a.pt") != src.read("a.pt") {
			t.Errorf("%d files landed", landed)
		}
	})
}

// recordsRead calls after once an answer of Held or Steps is read.
type recordsRead struct {
	contract.DataRecords
	after func(what string)
}

func (r recordsRead) Held() iter.Seq[contract.DataSet] {
	return func(yield func(contract.DataSet) bool) {
		for set := range r.DataRecords.Held() {
			if !yield(set) {
				return
			}
		}
		r.after("held")
	}
}

func (r recordsRead) Steps() ([]contract.DataStep, error) {
	defer r.after("steps")
	return r.DataRecords.Steps()
}

// A clean-up for a version that needs room does not wait for the one that is placed meanwhile, and leaves it its kept bytes and its
// manifest, wherever it is just then.
func TestACleanUpWhileAVersionIsPlaced(t *testing.T) {
	for _, when := range []string{"held", "steps"} {
		t.Run(when, func(t *testing.T) {
			src, d := newDevice(t, "lap-a", laptop, 0), newDevice(t, "mac-b", machine, byLink)
			src.write("a.pt", noise(1, 2*mib))
			set := src.settle("a.pt", 1)
			_, err := d.pull(src, set, -1)
			must(t, err)
			staged, begin, placed := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			d.s.before = func(op, what string) error {
				if op == "begin" {
					close(staged)
					<-begin
				}
				return nil
			}
			go func() { placed <- d.s.Place(ctx, set) }()
			<-staged
			looked := false
			d.s.o.Records = recordsRead{d.rec, func(what string) {
				if what == when && !looked {
					looked = true
					close(begin)
					must(t, <-placed)
				}
			}}
			d.s.ledger.Lock()
			err = d.s.clean(ctx, nil)
			d.s.ledger.Unlock()
			must(t, err)
			if !looked || len(d.kept()) != 1 || !exists(d.s.manifest(set.ManifestID)) {
				t.Errorf("the version that is here has %d kept files, its manifest: %v", len(d.kept()), exists(d.s.manifest(set.ManifestID)))
			}
		})
	}
}
