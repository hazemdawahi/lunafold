package datalink

import (
	"context"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestOwnNetworkTry(t *testing.T) {
	tried := make(chan Options, 9)
	o := &OwnNetworkTry{Dir: "keys", LaptopID: "laptop", try: func(_ context.Context, o Options) bool { tried <- o; return false }}
	next := func() string {
		t.Helper()
		select {
		case got := <-tried:
			if got.Dir != "keys" || got.LaptopID != "laptop" {
				t.Errorf("tried with %+v", got)
			}
			return got.MachineID
		case <-time.After(10 * time.Second):
			t.Fatal("no try")
			return ""
		}
	}
	far, near, later := contract.DataReach{DeviceID: "far"}, contract.DataReach{DeviceID: "near", OwnNetwork: true}, contract.DataReach{DeviceID: "later", OwnNetwork: true}
	o.See([]contract.DataReach{far, near})
	if got := next(); got != "near" {
		t.Errorf("tried %s, want the one in the own network", got)
	}
	// Also after a try that failed: the owner has had the question.
	o.See([]contract.DataReach{far, near, later})
	if got := next(); got != "later" {
		t.Errorf("tried %s, want only the new one", got)
	}
	if len(tried) > 0 {
		t.Errorf("tried %s as well", next())
	}
}
