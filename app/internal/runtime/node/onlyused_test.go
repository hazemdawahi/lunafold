package node

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A server has the whole folder (whole-folder.md §1): nobody keeps a list while the lists sleep. Awake (server-projects.md), only a server without
// sessions of Lunafold's own holds only the projects that are used on it.
func TestOnlyAServerWithoutSessionsKeepsAList(t *testing.T) {
	if contract.ServerProjectLists {
		t.Fatal("the lists of a server's projects are awake in this build")
	}
	t.Cleanup(func() { contract.ServerProjectLists = false })
	for _, c := range []struct {
		lists      bool
		role       contract.DeviceKind
		background bool
		want       bool
	}{
		{false, contract.DeviceMachine, true, false},
		{false, contract.DeviceMachine, false, false},
		{true, contract.DeviceMachine, true, true},
		{true, contract.DeviceMachine, false, false},
		{true, contract.DeviceLaptop, true, false},
		{true, contract.DeviceLaptop, false, false},
	} {
		contract.ServerProjectLists = c.lists
		var got contract.SyncDeps
		newNode(t, func(cfg *Config) {
			cfg.Role, cfg.BackgroundOnly = c.role, c.background
			syncer := cfg.Components.Syncer
			cfg.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) { got = d; return syncer(d) }
		})
		if got.Role != c.role || got.OnlyUsed != c.want {
			t.Errorf("%s, lists %v, sessions off %v: role %s, OnlyUsed %v, want %v", c.role, c.lists, c.background, got.Role, got.OnlyUsed, c.want)
		}
	}
}
