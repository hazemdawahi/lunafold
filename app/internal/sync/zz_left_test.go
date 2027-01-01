//go:build !windows

package sync

import (
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// A server that was taken off had sent a text of a result that no computer has yet. The next server has a result of that name.
func TestZLeft(t *testing.T) {
	for _, tc := range []struct {
		name        string
		had, macHas bool
		writes      string
	}{
		{"had an older one, unchanged", true, false, ""},
		{"had an older one, and writes a new one", true, false, "third"},
		{"never had one, and writes one", false, false, "third"},
		{"the computer has the text", true, true, ""},
		{"the computer has the text, and a new one is written", true, true, "third"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			c.ownList()
			clk := fakes.NewClock(time.Now())
			mac, box, next := c.device("MacBook", contract.DeviceLaptop, withClock(clk)), c.device("gpu-box", contract.DeviceMachine, withClock(clk)), c.device("new-box", contract.DeviceMachine, withClock(clk))
			mac.write("p/.gitignore", ignoresResults)
			mac.write("p/train.py", "print()")
			mac.flush()
			box.land()
			next.land()
			if tc.had {
				next.write("p/outputs/a.bin", "first")
				next.sent("p/outputs")
				box.land()
				mac.land()
			}
			next.stop()
			if !tc.macHas {
				mac.stop()
			}
			box.write("p/outputs/a.bin", "second")
			if said := box.sent("p/outputs"); said.Files != 1 {
				t.Fatalf("%+v", said)
			}
			if tc.macHas {
				mac.land()
				mac.mustRead("p/outputs/a.bin", "second")
				mac.stop()
			}
			box.stop()
			c.signs.takeOff(mac.id, box.id)
			next.start()
			next.s.ListsChanged()
			next.apply()
			if tc.writes != "" {
				next.write("p/outputs/a.bin", tc.writes)
			}
			alone := next.sent("p/outputs")
			mac.start()
			mac.s.ListsChanged()
			said, ended := contract.SentResults{}, -1
			for i := range 12 {
				mac.rescan()
				mac.flush()
				mac.land()
				next.rescan()
				next.land()
				if said = next.sent("p/outputs"); !said.Waits && ended < 0 {
					ended = i
				}
				clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
				time.Sleep(50 * time.Millisecond)
			}
			en, _ := c.entry("p/outputs/a.bin")
			by := ""
			if en.Signed != nil {
				by = map[string]string{mac.id: "mac", box.id: "box", next.id: "next"}[en.Signed.By]
			}
			t.Logf("alone it says files %d, waits %v; with the computer: files %d, waits %v (over in round %d); the hub has %q of %s; mac %q and kept %v; server %q", alone.Files, alone.Waits,
				said.Files, said.Waits, ended, c.remoteContent("p/outputs/a.bin"), by, func() []string {
					if !mac.exists("p/outputs") {
						return nil
					}
					return textsBelow(mac, "p/outputs")
				}(), mac.keptTexts(), textsBelow(next, "p/outputs"))
			if said.Waits {
				t.Errorf("it waits without an end")
			}
			if c.remoteContent("p/outputs/a.bin") != "second" && mac.keptTexts()["second"] == 0 && !slices.Contains(textsBelow(next, "p/outputs"), "second") && !(mac.exists("p/outputs") && slices.Contains(textsBelow(mac, "p/outputs"), "second")) {
				t.Errorf("the second text is nowhere")
			}
		})
	}
}
