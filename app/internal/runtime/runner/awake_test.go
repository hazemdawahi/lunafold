package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
)

// slowAgent is an agent state whose first config sync lasts until release is closed or its context ends.
type slowAgent struct {
	*fakes.AgentState
	release   chan struct{}
	cancelled atomic.Bool
}

func (a *slowAgent) SyncConfig(ctx context.Context) error {
	_ = a.AgentState.SyncConfig(ctx)
	select {
	case <-a.release:
		return nil
	case <-ctx.Done():
		a.cancelled.Store(true)
		return ctx.Err()
	}
}

func slowRig(t *testing.T) (*rig, *slowAgent) {
	t.Helper()
	g := newRig(t, nil)
	a := &slowAgent{AgentState: g.agent, release: make(chan struct{})}
	g.opts.Components.AgentSync = func(contract.AgentDeps) (contract.AgentStateSync, error) { return a, nil }
	return g, a
}

func awakes(g *rig) int { return len(fakews.OfType[*contract.PresenceAwakeMsg](g.router)) }

// machine.md §1.5 step 2, stream.md §5 (D-133): hello says setup running until the start-up sync has ended; then the
// runner is ready, sends one presence.awake, and a later hello says done.
func TestHelloSaysSetupRunningThenAwake(t *testing.T) {
	g, a := slowRig(t)
	g.run(t)
	eventually(t, "the start-up sync", func() bool { return hasCall(g.agent.Calls(), "SyncConfig") })
	time.Sleep(200 * time.Millisecond)
	if hs := g.router.Hellos(); len(hs) != 1 || hs[0].Setup != contract.SetupRunning {
		t.Fatalf("%d hellos during the set-up, want one that says setup running", len(hs))
	}
	if st, n := g.health(t).State, awakes(g); st != StateStarting || n != 0 {
		t.Fatalf("during the set-up: health %q, %d presence.awake", st, n)
	}
	close(a.release)
	eventually(t, "presence.awake and health ready", func() bool { return awakes(g) == 1 && g.health(t).State == StateReady })
	time.Sleep(2 * time.Second) // the answer has to reach the runner: without it, it rightly says it again
	g.router.Drop(websocket.StatusGoingAway)
	eventually(t, "reconnect", func() bool { return len(g.router.Hellos()) == 2 })
	if got := g.router.Hellos()[1].Setup; got != contract.SetupDone {
		t.Fatalf("hello after the set-up says setup %q, want done", got)
	}
	time.Sleep(200 * time.Millisecond)
	if n := awakes(g); n != 1 {
		t.Fatalf("%d presence.awake, want the acked one only", n)
	}
}

// stream.md §5 (D-133): a presence.awake the router did not ack is sent again, and an acked one is the last.
func TestPresenceAwakeIsRetried(t *testing.T) {
	g := newRig(t, nil)
	var calls atomic.Int32
	g.router.On(contract.TypePresenceAwake, func(contract.Message) (any, error) {
		if calls.Add(1) == 1 {
			return nil, contract.NewError(contract.CodeUnavailable, "try again")
		}
		return nil, nil
	})
	g.run(t)
	eventually(t, "a second presence.awake", func() bool { return calls.Load() == 2 })
	time.Sleep(time.Duration(contract.ReconnectBaseMs)*time.Millisecond + 300*time.Millisecond)
	if n := calls.Load(); n != 2 {
		t.Fatalf("%d presence.awake after the acked one", n)
	}
}

// machine.md §1.5 step 4 (D-135): SIGTERM ends a start-up sync that is still running. The runner stops within its
// budget, does not rotate its token and never says that its set-up ended.
func TestStopDuringSetupEndsTheSync(t *testing.T) {
	g, a := slowRig(t)
	var rotations atomic.Int32
	g.router.Handle("POST /v1/devices/dev_01test/rotate-token", func(w http.ResponseWriter, _ *http.Request) {
		rotations.Add(1)
		_ = json.NewEncoder(w).Encode(contract.TokenResponse{Token: "lfd_FAKE-rotated"})
	})
	cancel, done := g.run(t)
	eventually(t, "the start-up sync", func() bool { return hasCall(g.agent.Calls(), "SyncConfig") })
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		close(a.release)
		t.Fatal("the runner did not stop within 5 s of SIGTERM while its start-up sync ran")
	}
	if !a.cancelled.Load() || rotations.Load() != 0 || awakes(g) != 0 {
		t.Fatalf("sync context ended %v, %d token rotations, %d presence.awake; want true, 0, 0", a.cancelled.Load(), rotations.Load(), awakes(g))
	}
	if sl := fakews.OfType[*contract.PresenceSleepingMsg](g.router); len(sl) != 1 || g.health(t).State != StateDraining {
		t.Fatalf("%d presence.sleeping, health %q; want the clean stop", len(sl), g.health(t).State)
	}
}

// machine.md §1.5 step 4 (D-135): a tool setup that still waits for the start's first install attempt when SIGTERM
// ends that attempt does not start while the runner stops.
func TestStopStartsNoToolSetup(t *testing.T) {
	g := newRig(t, nil)
	ad := &toolAdapter{Adapter: fakes.NewAdapter()}
	g.opts.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) { return ad, nil }
	var installs atomic.Int32
	g.opts.InstallLocked = func(ctx context.Context, pkg, prefix string) error {
		if pkg != "claude-code" {
			return fakeLockedInstall(pkg, prefix)
		}
		installs.Add(1)
		<-ctx.Done() // npm downloading until the runner stops it
		return &stepError{step: "npm ci", err: context.Canceled}
	}
	// The router answers presence.sleeping late: the runner is still stopping when the install attempt has ended.
	g.router.On(contract.TypePresenceSleeping, func(contract.Message) (any, error) {
		time.Sleep(300 * time.Millisecond)
		return nil, nil
	})
	cancel, done := g.run(t)
	eventually(t, "the install running and the tool setup waiting for it", func() bool {
		return installs.Load() == 1 && hasCall(g.agent.Calls(), "SyncConfig")
	})
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("no exit after SIGTERM")
	}
	if n := ad.calls.Load(); n != 0 {
		t.Fatalf("the tool setup started %d times while the runner stopped", n)
	}
}
