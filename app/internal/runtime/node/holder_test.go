package node

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The lease_lost banner names another device only (D-128): the one the router says runs the
// session; else the cloud machine, which takes sessions in auto mode; none in laptop mode, where no
// other device took the session (after a sleep) or this laptop runs it again.
func TestHolderOfNamesNoDeviceInLaptopMode(t *testing.T) {
	n, p := newNode(t, nil)
	me := n.DeviceID()
	p.router.Handle("GET /v1/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{
			{DeviceID: "dev_m", Kind: contract.DeviceMachine, Name: "cloud"}, {DeviceID: me, Kind: contract.DeviceLaptop, Name: "mac"}}})
	})
	p.router.Handle("GET /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		m := "dev_m"
		_ = json.NewEncoder(w).Encode(contract.SessionsPage{Sessions: []contract.SessionSummary{{SessionID: "ses_1"},
			{SessionID: "ses_2", RunnerDeviceID: &me}, {SessionID: "ses_3", RunnerDeviceID: &m}}})
	})
	type holder struct {
		kind contract.DeviceKind
		name string
	}
	machine, none, cloud := holder{contract.DeviceMachine, "the cloud machine"}, holder{}, holder{contract.DeviceMachine, "cloud"}
	for mode, want := range map[contract.Mode][]holder{contract.ModeLaptop: {none, none, cloud}, contract.ModeAuto: {machine, machine, cloud}} {
		n.mu.Lock()
		n.settings.Mode = mode
		n.mu.Unlock()
		for i, sid := range []string{"ses_1", "ses_2", "ses_3"} {
			if kind, name := n.holderOf(context.Background(), sid); (holder{kind, name}) != want[i] {
				t.Fatalf("%s %s: holder %s %q, want %+v", mode, sid, kind, name, want[i])
			}
		}
	}
}
