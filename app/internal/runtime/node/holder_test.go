package node

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The lease_lost banner names the other device that has the session now (D-454): the one that runs
// it, else the cloud machine when the session's place is there. It names none for a session that
// waits for this laptop or runs on it, for one the router does not list, and when the list cannot be read. A copied
// server (D-403) is not the cloud machine.
func TestHolderOfNamesOnlyADeviceThatHasTheSession(t *testing.T) {
	n, p := newNode(t, nil)
	me, m, seen := n.DeviceID(), "dev_m", int64(9)
	p.router.Handle("GET /v1/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{
			{DeviceID: "dev_never", Kind: contract.DeviceMachine, Name: "never connected", CreatedAt: 1},
			{DeviceID: "dev_old", Kind: contract.DeviceMachine, Name: "removed", CreatedAt: 1, LastSeenAt: &seen, RevokedAt: &seen},
			{DeviceID: "dev_copy", Kind: contract.DeviceMachine, Name: "copy of cloud", CreatedAt: 3, LastSeenAt: &seen},
			{DeviceID: m, Kind: contract.DeviceMachine, Name: "cloud", CreatedAt: 2, LastSeenAt: &seen}, {DeviceID: me, Kind: contract.DeviceLaptop, Name: "mac"}}})
	})
	var gone atomic.Bool
	p.router.Handle("GET /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		if gone.Load() {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(contract.SessionsPage{Sessions: []contract.SessionSummary{
			{SessionID: "waits here", Where: contract.WhereLaptop}, {SessionID: "runs here", Where: contract.WhereLaptop, RunnerDeviceID: &me},
			{SessionID: "runs there", Where: contract.WhereCloud, RunnerDeviceID: &m}, {SessionID: "waits there", Where: contract.WhereCloud}}})
	})
	check := func(sid, want string) {
		t.Helper()
		kind, name := n.holderOf(context.Background(), sid)
		if name != want || (kind == contract.DeviceMachine) != (want != "") {
			t.Fatalf("%q: holder %q %q, want %q", sid, kind, name, want)
		}
	}
	for sid, want := range map[string]string{"waits here": "", "runs here": "", "runs there": "cloud", "waits there": "cloud", "unknown": ""} {
		for range 20 { // the node's own list has no order
			check(sid, want)
		}
	}
	gone.Store(true)
	check("runs there", "")
}
