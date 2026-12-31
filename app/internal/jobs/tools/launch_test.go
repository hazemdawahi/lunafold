package tools

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The tools promise nothing that sleeps (contracts/launch.md): no packages, and no server that this computer turns on. Awake,
// not a word changes.
func TestTheToolsPromiseNothingThatSleeps(t *testing.T) {
	all := string(thereTools) + thereInstructions
	for _, w := range asleepWords {
		if !strings.Contains(all, w.says) {
			t.Errorf("no tool says this any more, so its other words are never used: %q", w.says)
		}
	}
	for _, text := range []string{string(thereTools), thereInstructions} {
		if inThisVersion(nil, text) != text {
			t.Error("the words change with everything awake")
		}
		now := inThisVersion(contract.SleepingIn(nil), text)
		for _, no := range []string{"waits for its packages", "first installs", "setup.sh", "not always installed", "when it starts: ask first", "lunafold start"} {
			if strings.Contains(now, no) {
				t.Errorf("an agent reads %q", no)
			}
		}
	}
	off := Machine{Name: "gpu-box", Kind: contract.DeviceMachine, State: "off"}
	if got := off.notThere(); !strings.Contains(got, "lunafold start") {
		t.Errorf("awake: %q", got)
	}
	if off.noStart = true; off.notThere() != "gpu-box is off." {
		t.Errorf("asleep: %q", off.notThere())
	}
}
