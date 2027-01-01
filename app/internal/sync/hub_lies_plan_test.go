package sync

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The plan alone: a lost machine cannot have seen what is here, whatever it signs. What comes on top of it by itself later has not seen it either.
func TestHubAStepOfALostMachineIsNoWay(t *testing.T) {
	const p = "work/a.txt"
	rules := signedRules{}
	en := func(text string) *contract.Entry {
		return &contract.Entry{Path: p, Kind: contract.EntryFile, ContentID: digestBytes([]byte(text)).ContentID}
	}
	change := func(text string, before, stamp int64) checked {
		s := &contract.ChangeSigned{By: "m", Before: before, Stamp: stamp}
		return checked{incoming: incoming{Path: p, Entry: en(text), Signed: s}, By: contract.Machine{ID: "m", Kind: contract.KindComputer},
			K: known{Stamp: stamp, By: "m", Sum: text, Saw: before}, Saw: before}
	}
	h := here{Is: standsTaken, K: known{Stamp: 100, By: "a", Sum: "here"}, Content: contentOf(*en("here"))}
	thief, later := change("of the thief", 100, 200).ofLost(50), change("later", 200, 300)
	both := rules.plan(h, []checked{thief, later}, false)
	if n := len(both.Steps); n == 0 || both.Steps[n-1].Do != deedBoth {
		t.Fatalf("in one pull: %+v", both.Steps)
	}
	first := rules.plan(h, []checked{thief}, false)
	later.From = first.Steps[0].In.From // as the work "ahead" keeps it (countAhead, shownFrom)
	alone := rules.plan(h, []checked{later}, true)
	if s := alone.Steps[len(alone.Steps)-1]; s.Do != deedBoth && !s.Keep {
		t.Errorf("by its name alone: %v, and nothing is kept: the way begins at %d", s.Do, later.From)
	}
}
