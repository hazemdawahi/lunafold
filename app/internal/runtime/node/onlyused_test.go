package node

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Only a server without sessions of Lunafold's own holds only the projects that are used on it (server-projects.md).
func TestOnlyAServerWithoutSessionsKeepsAList(t *testing.T) {
	for _, c := range []struct {
		role       contract.DeviceKind
		background bool
		want       bool
	}{
		{contract.DeviceMachine, true, true},
		{contract.DeviceMachine, false, false},
		{contract.DeviceLaptop, true, false},
		{contract.DeviceLaptop, false, false},
	} {
		var got contract.SyncDeps
		newNode(t, func(cfg *Config) {
			cfg.Role, cfg.BackgroundOnly = c.role, c.background
			syncer := cfg.Components.Syncer
			cfg.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) { got = d; return syncer(d) }
		})
		if got.Role != c.role || got.OnlyUsed != c.want {
			t.Errorf("%s, sessions off %v: role %s, OnlyUsed %v, want %v", c.role, c.background, got.Role, got.OnlyUsed, c.want)
		}
	}
}
