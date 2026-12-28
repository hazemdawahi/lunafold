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

// The rules of a project came from another computer of the owner, and nobody has looked at them here (`lunafold review`): the file
// sync leaves out what they ignore, so what they ignore in a data folder is data here too, also a small file. Else nobody would take
// it, and nobody would say so.
func TestHandTheRulesOfAnotherComputer(t *testing.T) {
	w := newTown(t)
	mac, pc := w.device("dev_mac", contract.DeviceLaptop), w.device("dev_pc", contract.DeviceLaptop)
	w.repo(mac)
	mac.write("p/.gitignore", "results/\n")
	w.settle()
	if _, waits := pc.s.OwnRule(handNS, "p/.gitignore"); !waits {
		t.Fatal("the rules do not wait for the owner's look on this computer, so this test shows nothing")
	}
	pc.write("p/results/same.txt", "the end")
	w.settle()
	mac.has("p/results/same.txt", "the end")
	if en, has := w.st.Entry(handNS, "p/results/same.txt"); has {
		t.Errorf("it is an ordinary file: %+v", en)
	}

	// Each version ignores what the other one does not: a file that one of them keeps out of the file sync is data.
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

// A big file is an ordinary one again, by rules that wait for the owner's look on another computer. Its own rules leave the file out
// there, so it only notes the file, and has it as soon as the owner takes the rules: also when the data layer never brought it there,
// and when its records are not open yet.
func TestHandTheRulesOfAnotherComputerGiveAFileBack(t *testing.T) {
	const p = "p/data/notes.txt"
	for _, had := range []bool{false, true} {
		t.Run(fmt.Sprintf("it had the big file %v", had), func(t *testing.T) {
			w := newTown(t)
			mac := w.device("dev_mac", contract.DeviceLaptop)
			w.repo(mac)
			mac.write(p, "a note")
			w.settle()
			mac.write("p/.gitignore", "data/\n")
			w.settle()
			w.isData(p)
			pc := w.device("dev_pc", contract.DeviceLaptop)
			if had {
				pc.takes()
				pc.has(p, "a note")
			}
			pc.stop()
			mac.write("p/.gitignore", "")
			w.gives(mac, p)
			mac.write(p, "another note")
			mac.scan()
			w.late = true
			pc.start()
			if err := pc.s.AcceptReview(handCtx, handNS, "p/.gitignore"); err != nil {
				t.Fatal(err)
			}
			pc.scan()
			w.rests()
			w.same()
			pc.has(p, "another note")
			pc.noCopies()
		})
	}
}
