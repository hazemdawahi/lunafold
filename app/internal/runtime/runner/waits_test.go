//go:build !windows

package runner

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
)

// whole-folder.md §2: a server without the owner's yes says how it is, and nothing else. No file sync begins, no value is asked
// for, no command is taken, and what lies on its disk stays as it is. The welcome that says the yes starts all of it.
func TestAServerWaitsForTheYes(t *testing.T) {
	s := newStartRig(t)
	g, yes := s.g, atomic.Bool{}
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces, w.WholeFolder = []contract.Space{{SpaceID: "spc_1", Name: "dev", DavName: "dev"}}, yes.Load()
		w.Owner = ownertest.Proof(nil, s.h.owner.Public(t))
	})
	made := filepath.Join(s.shop, "made-here.txt")
	writeTestFile(t, made, "nobody has it yet\n")
	g.run(t)
	eventually(t, "a status", func() bool { return len(fakews.OfType[*contract.DeviceStatusMsg](g.router)) > 0 })
	a, err := s.r.commands.starts.Handle(context.Background(), s.msg())
	if err != nil || a.State != contract.JobStartRefused || a.Why != contract.JobStartOffHere {
		t.Fatalf("a command without the yes: %+v, %v", a, err)
	}
	time.Sleep(100 * time.Millisecond)
	s.h.mu.Lock()
	asks := s.h.asks
	s.h.mu.Unlock()
	if spaces := g.syncer.Started(); spaces != nil || asks != 0 {
		t.Fatalf("before the yes: file sync of %v, %d questions for values", spaces, asks)
	}
	if h := g.health(t); h.State != StateStarting || !h.RouterConnected {
		t.Fatalf("health before the yes: %+v", h)
	}
	if err := CheckHealth(filepath.Join(g.data, "state", "health.json"), time.Now()); err != nil {
		t.Errorf("a server that waits is well: %v", err)
	}
	if got, err := os.ReadFile(made); err != nil || string(got) != "nobody has it yet\n" {
		t.Fatalf("the file that was there: %q, %v", got, err)
	}

	yes.Store(true)
	g.router.Drop(websocket.StatusGoingAway) // as the hub does with the yes
	eventually(t, "the file sync", func() bool { return len(g.syncer.Started()) == 1 })
	eventually(t, "the values", fileIs(filepath.Join(s.shop, ".env"), "A=s3cret-1\n"))
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	s.ask(t, s.msg())
}
