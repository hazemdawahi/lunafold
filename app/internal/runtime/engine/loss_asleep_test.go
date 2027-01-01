package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The hub of this version refuses GET /v1/sessions/{id} for good (launch.md §6). A loss that an earlier version left is settled
// all the same, and as kept: until then nothing in the session's folder syncs.
func TestALossOfAnEarlierVersionIsSettledWithoutSessions(t *testing.T) {
	var asked atomic.Int64
	h := newHarness(t, func(d *Deps) {
		d.Session = func(context.Context, string) (contract.SessionDetail, error) {
			asked.Add(1)
			return contract.SessionDetail{}, contract.Asleep(contract.FeatureAgentState)
		}
	})
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli()})
	settle()
	h.syncer.Leave(contract.LostLease{SessionID: sidA, Epoch: 7, SpaceID: spaceID, Cwd: "proj", LastAck: h.clk.Now()})
	h.e.SyncStarted()
	for end := time.Now().Add(5 * time.Second); len(h.syncer.OpenLosses()) > 0; {
		if time.Now().After(end) {
			t.Fatalf("the folder is still held after %d questions to the hub", asked.Load())
		}
		h.clk.Advance(time.Second)
		time.Sleep(10 * time.Millisecond)
	}
	if got := h.syncer.Settles(); len(got) != 1 || !got[0].Kept {
		t.Fatalf("settled %+v, want kept", got)
	}
}
