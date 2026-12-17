package agentstate_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The conflict branch root uses the device name reduced like conflict-copy names (state.md §8,
// §13.4), so an unusual name never makes an invalid path.
func TestConflictBranchUsesTheReducedDeviceName(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "Sam's Mac/Book Pro (2026) with a long name", "dev/app")
	base := prompt(t, "u1", lap.space, 1, "start")
	w.storage.SetSessionLease(sid, 2, machineID, "", "")
	w.commitAs(t, machineID, "cloud", 2, lap.logical(t, base+reply(t, "a1", "msg_1", lap.space, 2, text("remote"))))
	lap.writeTranscript(t, base+reply(t, "a2", "msg_2", lap.space, 3, text("local")))
	if err := lap.s.OnStaleEpoch(context.Background(), sid, 2); err != nil {
		t.Fatal(err)
	}
	want := []string{"conflicts/sessions/" + sid + "/Sams MacBook Pro 2026 with a lon-20261201T100000Z/transcript.jsonl"}
	if got := w.storedUnder(t, "conflicts/sessions/"+sid+"/"); !slices.Equal(got, want) {
		t.Fatalf("conflict branch = %v", got)
	}
}
