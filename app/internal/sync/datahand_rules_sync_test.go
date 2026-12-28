//go:build darwin || linux

package sync_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Devices lists the town's devices as the router does: only of those whose id begins with dev_ a syncer asks what they are.
func (s *cutStorage) Devices(context.Context) (list []contract.Device, err error) {
	for _, d := range s.d.w.devs {
		list = append(list, contract.Device{DeviceID: d.id, Name: d.id, Kind: d.kind})
	}
	return list, nil
}

// The rules of a project came from another computer of the owner. They count here at once, so what they ignore in a data folder is
// data here too, also a small file. Else nobody would take it, and nobody would say so.
func TestHandTheRulesOfAnotherComputer(t *testing.T) {
	w := newTown(t)
	mac, pc := w.device("dev_mac", contract.DeviceLaptop), w.device("dev_pc", contract.DeviceLaptop)
	w.repo(mac)
	mac.write("p/.gitignore", "results/\n")
	w.settle()
	if _, waits := pc.s.OwnRule(handNS, "p/.gitignore"); waits {
		t.Fatal("the rules of the owner's other computer wait for a look on this one")
	}
	pc.write("p/results/same.txt", "the end")
	w.settle()
	mac.has("p/results/same.txt", "the end")
	if en, has := w.st.Entry(handNS, "p/results/same.txt"); has {
		t.Errorf("it is an ordinary file: %+v", en)
	}

	// The newer version lets one file in that the older one ignores, and ignores another folder: every computer has both.
	mac.write("q/.gitignore", "")
	pc.git("p", "init", "-q", "../q")
	w.settle()
	pc.write("q/.gitignore", "outputs/*\n")
	w.settle()
	mac.write("q/.gitignore", "outputs/*\n!outputs/notes.txt\nresults/*\n")
	w.settle()
	pc.write("q/outputs/notes.txt", "a note")
	pc.write("q/results/last.txt", "the last one")
	w.settle()
	mac.has("q/outputs/notes.txt", "a note")
	mac.has("q/results/last.txt", "the last one")
	mac.noCopies()
	pc.noCopies()
}

// A big file is an ordinary one again, by new rules, while a computer is away. The rules of the owner's other computer count there at
// once (D-708). A server's wait for the owner's look: until then the computer's own rules leave the file out, so it only notes the file.
// It has the file as soon as the rules count, also when the data layer never brought it there, and when its records are not open yet.
func TestHandTheRulesOfAnotherComputerGiveAFileBack(t *testing.T) {
	const p = "p/data/notes.txt"
	for _, by := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, had := range []bool{false, true} {
			t.Run(fmt.Sprintf("the rules of a %s, it had the big file %v", by, had), func(t *testing.T) {
				w := newTown(t)
				other := w.device("dev_other", by)
				w.repo(other)
				other.write(p, "a note")
				w.settle()
				other.write("p/.gitignore", "data/\n")
				w.settle()
				w.isData(p)
				pc := w.device("dev_pc", contract.DeviceLaptop)
				if had {
					pc.takes()
					pc.has(p, "a note")
				}
				pc.stop()
				other.write("p/.gitignore", "")
				w.gives(other, p)
				other.write(p, "another note")
				other.scan()
				w.late = true
				pc.start()
				waits := false
				for _, r := range pc.s.Reviews(handNS) {
					waits = waits || r.Path == "p/.gitignore"
				}
				if waits != (by == contract.DeviceMachine) {
					t.Fatalf("reviews %+v", pc.s.Reviews(handNS))
				}
				if waits {
					ok(t, pc.s.AcceptReview(handCtx, handNS, "p/.gitignore"))
				}
				pc.scan()
				w.rests()
				w.same()
				pc.has(p, "another note")
				pc.noCopies()
			})
		}
	}
}
