package runner

import (
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// machine.md §1.2: a root runner gives A1 and A2 the agent user as the owner of what they
// materialize; an unprivileged runner (LUNAFOLD_PROVIDER=local) leaves the process's own.
func TestRootRunnerGivesMaterializedFilesToLuna(t *testing.T) {
	for _, root := range []bool{true, false} {
		g := newRig(t, nil)
		chown := root
		g.opts.Chown = &chown
		g.opts.Lchown = func(string, int, int) error { return nil }
		var mu sync.Mutex
		var syncOwner, agentOwner *contract.FileOwner
		built := 0
		g.opts.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
			mu.Lock()
			defer mu.Unlock()
			syncOwner, built = d.Owner, built+1
			return g.syncer, nil
		}
		g.opts.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) {
			mu.Lock()
			defer mu.Unlock()
			agentOwner = d.Owner
			return g.agent, nil
		}
		cancel, done := g.run(t)
		eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
		cancel()
		<-done
		mu.Lock()
		if built == 0 {
			t.Fatal("no node was built")
		}
		luna := contract.FileOwner{UID: LunaUID, GID: LunaGID}
		switch {
		case root && (syncOwner == nil || *syncOwner != luna || agentOwner == nil || *agentOwner != luna):
			t.Errorf("root runner: owners sync %+v agent %+v, want %+v", syncOwner, agentOwner, luna)
		case !root && (syncOwner != nil || agentOwner != nil):
			t.Errorf("unprivileged runner: owners sync %+v agent %+v, want none", syncOwner, agentOwner)
		}
		mu.Unlock()
	}
}
