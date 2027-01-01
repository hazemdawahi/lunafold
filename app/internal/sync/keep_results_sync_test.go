package sync

import (
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A server's result is in the hub and waits here for a command of this computer. The click "Keep on this computer only" waits for it.
func TestAPrivateFolderWaitsForItsResults(t *testing.T) {
	var runs atomic.Bool
	_, box, mac := resultHome(t, withKeeping(), withRuns(func(ns, p string) bool { return ns == testNS && runs.Load() && isUnder(p, "p") }))
	runs.Store(true)
	box.write("p/outputs/last.bin", "of the server")
	box.results("p/outputs")
	mac.land()
	if m := mac.s.ResultsIn(testNS, []string{"p/outputs"}, false); m.Count != 1 || m.Rule != contract.ResultBusy {
		t.Fatalf("the result does not wait here: %+v", m)
	}
	f := mac.stopping("p")
	mac.land()
	if _, err := mac.s.Settle(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	if !mac.s.Coming(testNS, "p") {
		t.Error("nothing is said to come, so the folder is closed without its result")
		f.State = contract.KeepKept // as the keeper goes on now
		mac.entry(f)
		mac.take("p", contract.KeepKept)
	}
	runs.Store(false)
	mac.land()
	if text, _ := mac.read("p/outputs/last.bin"); text != "of the server" {
		t.Errorf("the command ended, and the result here is %q; said is %+v", text, mac.s.ResultsIn(testNS, []string{"p/outputs"}, false))
	}
	if _, err := mac.s.Settle(testCtx(t), testNS); err != nil || mac.s.Coming(testNS, "p") {
		t.Errorf("it still waits with all of it here: %v", err)
	}
}
