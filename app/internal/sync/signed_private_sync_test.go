package sync

import (
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Projects that stay on one computer (contracts/keep-here.md), and what is signed about them.

// signsNow has d sign again what the machines that left wrote, as after its ten minutes.
func (d *device) signsNow(t *testing.T) {
	t.Helper()
	work := func(change func(w *againWork)) (w againWork) {
		d.inEngine(func(e *engine) {
			if _, err := e.stamps.getWork(keyAgain, &w); err != nil {
				t.Fatal(err)
			}
			if change != nil && !w.Done {
				change(&w)
				if err := e.stamps.setWork(keyAgain, w); err != nil {
					t.Fatal(err)
				}
			}
			e.keeps.at = time.Time{}
		})
		return w
	}
	d.s.ListsChanged()
	eventually(t, 30*time.Second, d.name+" knows of the machine that left", func() bool { d.apply(); return len(work(nil).Left) > 0 })
	work(func(w *againWork) { w.From = 1 })
	eventually(t, 30*time.Second, d.name+" signed what it wrote", func() bool { d.flush(); return work(nil).Done })
}

// A server wrote into a project that stays on Alpha since, and it is removed, in both orders. Neither computer sends a word about the project,
// what Alpha wrote there is untouched, and nobody is accused. Once the project syncs again, a computer signs what the server wrote: a new
// computer gets it, and nobody has a copy.
func TestAServerLeavesAndAProjectIsPrivate(t *testing.T) {
	for what, tc := range map[string]struct{ edited, first bool }{
		"private, then removed": {}, "private and changed, then removed": {edited: true}, "removed, then private": {first: true},
		"removed, then private and changed": {edited: true, first: true},
	} {
		t.Run(what, func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			a, b := c.device("Alpha", contract.DeviceLaptop, withKeeping()), c.device("Beta", contract.DeviceLaptop, withKeeping())
			box := c.device("gpu-box", contract.DeviceMachine)
			a.puts("paper/a.txt", "one")
			box.apply()
			box.puts("paper/made.txt", "made")
			rounds(2, a, b)
			box.stop()
			leaves := func() {
				c.signs.takeOff(a.id, box.id)
				a.signsNow(t)
				b.signsNow(t)
			}
			if tc.first {
				leaves()
			}
			signed, text := *c.mustEntry("paper/made.txt").Signed, "made"
			ofA, ofB := a.keep("paper"), b.closed("paper")
			if tc.edited {
				text = "changed here"
				a.write("paper/made.txt", text)
				a.rescan()
			}
			for _, d := range []*device{a, b} {
				d.st.mu.Lock()
				d.st.commits = nil // named: from here on
				d.st.mu.Unlock()
			}
			if !tc.first {
				leaves()
			}
			rounds(2, a, b)
			for _, d := range []*device{a, b} {
				d.neverNamed("paper")
				if line := d.signedLine(reasonNotAllowed); line != "" {
					t.Errorf("%s says %q", d.name, line)
				}
				d.inEngine(func(e *engine) {
					if !e.recs["paper/made.txt"].remote() {
						t.Errorf("%s does not know any more what the hub has of the project", d.name)
					}
				})
			}
			if got := *c.mustEntry("paper/made.txt").Signed; got != signed {
				t.Errorf("it is signed again by %s while the project is private", got.By)
			}
			a.mustRead("paper/made.txt", text)

			a.mustLift(ofA)
			b.mustLift(ofB)
			for range 2 {
				a.signsNow(t)
				b.signsNow(t)
				rounds(1, a, b)
			}
			n := c.device("Neu", contract.DeviceLaptop)
			rounds(3, n, a, b)
			for _, d := range []*device{a, b, n} {
				d.mustRead("paper/made.txt", text)
				d.mustRead("paper/a.txt", "one")
				if copies := d.conflictCopies("paper", "made.txt"); len(copies) != 0 {
					t.Errorf("%s has copies: %q", d.name, copies)
				}
				if line := d.signedLine(reasonNotAllowed) + d.signedLine(reasonUnknownWriter); line != "" {
					t.Errorf("%s says %q", d.name, line)
				}
			}
		})
	}
}

// Alpha says "Sync again" and goes on, and Beta reads that before it knows that the project syncs again, or after it. Beta does not accuse
// Alpha, and has the text in the end. What a server changes there is still named until then.
func TestAProjectSyncsAgainAndTheOtherHearsItLate(t *testing.T) {
	for what, late := range map[string]bool{"the changes first": true, "the list of folders first": false} {
		t.Run(what, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.keepPair(map[string]string{"p/a.txt": "one"})
			box := c.device("gpu-box", contract.DeviceMachine)
			box.apply()
			ofA, ofB := a.keep("p"), b.closed("p")
			a.write("p/a.txt", "written meanwhile")
			a.mustLift(ofA)
			a.flush()
			if !late {
				b.mustLift(ofB)
			}
			rounds(2, b)
			if line := b.signedLine(reasonNotAllowed); line != "" {
				t.Errorf("Beta says %q", line)
			}
			if late {
				b.mustRead("p/a.txt", "one")
				box.puts("p/box.txt", "of the server")
				b.apply()
				eventually(t, 10*time.Second, "the line about the server", func() bool { return b.signedLine(reasonNotAllowed) != "" })
				b.mustLift(ofB)
			}
			rounds(3, b, a)
			for _, d := range []*device{a, b} {
				d.mustRead("p/a.txt", "written meanwhile")
				if copies := d.conflictCopies("p", "a.txt"); len(copies) != 0 {
					t.Errorf("%s has copies: %q", d.name, copies)
				}
			}
			eventually(t, 10*time.Second, "no line any more", func() bool { b.rescan(); return b.signedLine(reasonNotAllowed) == "" })
		})
	}
}
