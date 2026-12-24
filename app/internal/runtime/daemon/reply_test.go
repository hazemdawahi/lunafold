package daemon

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
)

// reply is a daemon in the middle of an agent's reply that would go on for minutes.
type reply struct {
	e     *env
	c     *control.Client
	hub   *power.Hub
	proc  atomic.Pointer[fakes.Process]
	agent atomic.Pointer[fakes.ACPAgent]
}

func startReply(t *testing.T, start func(*power.Hub, time.Duration, *slog.Logger) (power.Source, error)) *reply {
	t.Helper()
	r := newReply(t, start)
	r.c, _ = r.e.start(t)
	if err := r.e.router.Push(replyRequest(r.e.spaceID)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return r.replying() && len(fakews.OfType[*contract.SessionRegisterMsg](r.e.router)) > 0 })
	return r
}

// newReply is that daemon before it runs.
func newReply(t *testing.T, start func(*power.Hub, time.Duration, *slog.Logger) (power.Source, error)) *reply {
	t.Helper()
	r := &reply{e: newEnv(t)}
	if err := os.MkdirAll(filepath.Join(r.e.opts.Home, "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.e.opts.TestHooks = false
	r.e.opts.StartPower = func(h *power.Hub, limit time.Duration, log *slog.Logger) (power.Source, error) {
		r.hub = h
		return start(h, limit, log)
	}
	r.e.adapter.SpawnFunc = func(context.Context, contract.SpawnOptions) (contract.AgentProcess, error) {
		p := fakes.NewProcess(4000)
		r.proc.Store(p)
		r.agent.Store(fakes.NewACPAgent(p))
		return p, nil
	}
	return r
}

// replyRequest is the hub's request for a session in the space whose first prompt is answered for minutes.
func replyRequest(spaceID string) *contract.SessionCreateMsg {
	return &contract.SessionCreateMsg{RequestID: "req_1", Agent: "claude", SpaceID: spaceID, Cwd: "app",
		Prompt: &contract.QueuedPrompt{PromptID: "prm_1", Content: []contract.PromptContentBlock{contract.TextBlock("fake:stream 100000 20")}},
		Lease: contract.Lease{SessionID: "req_1", HolderDeviceID: "dev_01test", Epoch: 1, Kind: contract.RunnerACP, Status: contract.LeaseGranted,
			ExpiresAt: time.Now().Add(contract.LeaseTtlMs * time.Millisecond).UnixMilli()}}
}

// replying reports whether the agent has a prompt that nobody stopped.
func (r *reply) replying() bool {
	a := r.agent.Load()
	if a == nil || r.proc.Load().Exited() {
		return false
	}
	got := a.Received()
	return slices.Contains(got, "session/prompt") && !slices.Contains(got, "session/cancel")
}

func (r *reply) sleepings() []*contract.PresenceSleepingMsg {
	return fakews.OfType[*contract.PresenceSleepingMsg](r.e.router)
}

func (r *reply) released() int { return len(fakews.OfType[*contract.LeaseReleaseMsg](r.e.router)) }

// A computer that shuts down in the middle of a reply tells the hub why, stops the agent and gives the session back, all
// before the shutdown may go on, also with the short budget of a PC (handoff.md §3, D-429).
func TestShutdownInTheMiddleOfAReply(t *testing.T) {
	for _, budget := range []time.Duration{4 * time.Second, 1500 * time.Millisecond} {
		r := startReply(t, func(*power.Hub, time.Duration, *slog.Logger) (power.Source, error) {
			return power.Source{Name: "test", Announces: true, Budget: budget}, nil
		})
		<-r.hub.Dispatch(contract.PowerWillShutdown, 10*time.Second)
		r.saved(t)
	}
}

// saved fails unless the daemon announced a shutdown, stopped its agent and gave the session back.
func (r *reply) saved(t *testing.T) {
	t.Helper()
	if sl := r.sleepings(); len(sl) != 1 || sl[0].Reason != "shutdown" {
		t.Fatalf("presence.sleeping %+v", sl)
	}
	if r.replying() || r.released() != 1 {
		t.Fatalf("the agent replies: %v; %d releases", r.replying(), r.released())
	}
}
