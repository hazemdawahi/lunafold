//go:build !windows

package agentstate_test

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// fileOwnerOf is the uid and gid of p (not followed).
func fileOwnerOf(t *testing.T, p string) contract.FileOwner {
	t.Helper()
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	return contract.FileOwner{UID: int(st.Uid), GID: int(st.Gid)}
}

// machine.md §1.2: a root runner gives what agent state materializes to the agent user
// (AgentDeps.Owner). As root the owner is uid/gid 1000; otherwise this process's uid with one of its
// supplementary groups, which new entries would not get on their own.
func TestMachineMaterializesAgentStateForTheOwner(t *testing.T) {
	ctx := context.Background()
	var o contract.FileOwner
	if os.Geteuid() == 0 {
		o = contract.FileOwner{UID: 1000, GID: 1000}
	} else {
		groups, err := os.Getgroups()
		if err != nil {
			t.Fatal(err)
		}
		probe := fileOwnerOf(t, t.TempDir())
		found := false
		for _, g := range groups {
			if g != probe.GID && g != os.Getegid() {
				o, found = contract.FileOwner{UID: os.Geteuid(), GID: g}, true
				break
			}
		}
		if !found {
			t.Skip("needs root or a supplementary group")
		}
	}
	w := newWorld()
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app", func(d *contract.AgentDeps) { d.Owner = &o })
	note := []byte("remember this\n")
	commitShared(t, w, laptopID, "MacBook", []contract.Change{putShared("agent-memory/team/notes.md", note)}, note)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"agent-memory", "agent-memory/team", "agent-memory/team/notes.md"} {
		if got := fileOwnerOf(t, filepath.Join(mac.cfg, p)); got != o {
			t.Errorf("%s: owner %+v, want %+v", p, got, o)
		}
	}
}
