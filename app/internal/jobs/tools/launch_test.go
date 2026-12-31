package tools

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The tools promise nothing that sleeps (contracts/launch.md): no packages, and no server that this computer turns on. Awake,
// not a word changes.
func TestTheToolsPromiseNothingThatSleeps(t *testing.T) {
	was := contract.ServerProjectLists
	t.Cleanup(func() { contract.ServerProjectLists = was })
	all := string(thereTools) + thereInstructions
	if !strings.Contains(all, onlyUsed) {
		t.Errorf("no tool says this any more, so it is never left out: %q", onlyUsed)
	}
	for _, w := range asleepWords {
		if !strings.Contains(all, w.says) {
			t.Errorf("no tool says this any more, so its other words are never used: %q", w.says)
		}
	}
	for _, text := range []string{string(thereTools), thereInstructions} {
		contract.ServerProjectLists = true
		if inThisVersion(nil, text) != text {
			t.Error("the words change with everything awake")
		}
		contract.ServerProjectLists = false
		now := inThisVersion(contract.SleepingIn(nil), text)
		for _, no := range []string{"waits for its packages", "first installs", "setup.sh", "only the projects that ran", "not always installed", "when it starts: ask first", "lunafold start"} {
			if strings.Contains(now, no) {
				t.Errorf("an agent reads %q", no)
			}
		}
	}
	off := Machine{Name: "gpu-box", Kind: contract.DeviceMachine, State: "off"}
	if got := off.notThere(); !strings.Contains(got, "lunafold start") {
		t.Errorf("awake: %q", got)
	}
	if off.noStart = true; off.notThere() != "gpu-box is off. Turn it on where it stands or where you rent it, then ask again." {
		t.Errorf("asleep: %q", off.notThere())
	}
}
