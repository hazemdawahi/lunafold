package engine

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
)

type onlineLog struct {
	mu  sync.Mutex
	got []bool
}

func (o *onlineLog) set(v bool) {
	o.mu.Lock()
	o.got = append(o.got, v)
	o.mu.Unlock()
}

func (o *onlineLog) list() []bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]bool(nil), o.got...)
}

func countType[T contract.Message](h *harness) int { return len(testrouter.OfType[T](h.r)) }

// Commits that land while a device is away (crashed mid-download, socket down) send it no sync.head
// of their own; welcome.heads is that hint, so the syncer and the agent state pull them now instead
// of at the next commit someone happens to make (stream.md §5 welcome, state.md §6).
func TestWelcomeHeadsHintEveryNamespace(t *testing.T) {
	h := newHarness(t)
	agt := contract.AgentNamespace("claude")
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{},
		Heads: contract.SeqMap{"spc_one": 34, agt: 12}})
	if got := h.syncer.Heads(); got["spc_one"] != 34 || got[agt] != 0 {
		t.Fatalf("syncer heads %v after the welcome; want spc_one 34 and no agent namespace", got)
	}
	if seq, _ := h.agent.Apply(context.Background()); seq != 12 {
		t.Fatalf("agent state head %d after the welcome; want 12", seq)
	}
}

// will-sleep releases every lease within the budget before allowing sleep; a dark wake keeps the
// laptop asleep for the router; a full wake reclaims presence (handoff.md §3, CR-36).
// What this device knows of its sessions and of itself reaches the router once a new connection takes messages. The welcome
// comes a moment before that, and a loop that woke for it found no connection: the news came with the next tick, up to
// RegistrationEvery later.
func TestANewConnectionHearsTheNewsAtOnce(t *testing.T) {
	h := newHarness(t)
	h.agent.Regs = []contract.SessionRegistration{{SessionID: sidA, Agent: "claude", SpaceID: spaceID, Kind: contract.RunnerACP, StateSync: contract.StateSyncMetadata, UpdatedAt: 1}}
	h.r.SetState(contract.ConnDisconnected)
	h.e.OnDisconnect()
	registered := func() int { return len(testrouter.OfType[*contract.SessionRegisterMsg](h.r)) }
	statuses := func() int { return len(testrouter.OfType[*contract.DeviceStatusMsg](h.r)) }
	before := statuses()
	h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli()})
	settle()
	if registered() != 0 || statuses() != before {
		t.Fatalf("sent without a connection: %s", h.summary())
	}
	h.r.SetState(contract.ConnReady)
	h.e.OnReady()                                                            // node.go calls it for the connection's own word
	h.clk.Advance(contract.DeviceStatusMinIntervalMs * 2 * time.Millisecond) // the least time between two device.status
	h.waitFor("the session's registration and the device's status", func([]contract.Message) bool { return registered() == 1 && statuses() > before })
}

func TestPowerSleepDarkWakeFullWake(t *testing.T) {
	online := &onlineLog{}
	h := newHarness(t, func(d *Deps) { d.SetOnline = online.set })
	hub := power.NewHub(h.clk)
	cancel := h.e.AttachPower(hub)
	defer cancel()
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	allowed := hub.Dispatch(contract.PowerWillSleep, 20*time.Second)
	select {
	case <-allowed:
	case <-time.After(waitMax):
		t.Fatalf("sleep not allowed; sent: %s", h.summary())
	}
	rel := h.waitRelease(sidA)
	if !rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationSleep || rel.Continuation.TurnState != contract.TurnMidTurn {
		t.Fatalf("continuation %+v", rel.Continuation)
	}
	if countType[*contract.PresenceSleepingMsg](h) != 1 {
		t.Fatal("no presence.sleeping")
	}
	if got := online.list(); !slices.Equal(got, []bool{false}) {
		t.Fatalf("SetOnline calls %v", got)
	}
	if h.e.Awake() {
		t.Fatal("awake after will-sleep")
	}
	hub.Dispatch(contract.PowerDarkWake, 0)
	settle()
	if h.e.Awake() || countType[*contract.PresenceAwakeMsg](h) != 0 || len(online.list()) != 1 {
		t.Fatal("dark wake claimed presence")
	}
	hub.Dispatch(contract.PowerDidWake, 0)
	h.waitFor("presence.awake", func([]contract.Message) bool { return countType[*contract.PresenceAwakeMsg](h) == 1 })
	if !h.e.Awake() || !slices.Equal(online.list(), []bool{false, true}) {
		t.Fatalf("full wake: awake %v online %v", h.e.Awake(), online.list())
	}
}

// Leases held across a wake are suspended until welcome or an ok renew.
func TestWakeSuspendsUntilRenew(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	h.e.Wake(true)
	if !h.leases.Suspended(sidA) {
		t.Fatal("lease not suspended after wake")
	}
	h.waitFor("renew", func([]contract.Message) bool { return countType[*contract.LeaseRenewMsg](h) > 0 })
	h.waitFor("resumed", func([]contract.Message) bool { return !h.leases.Suspended(sidA) })
}

// device.drain: turns get half the deadline to finish, then every lease is released.
func TestDrainFinishesTurnsThenReleases(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Role = contract.DeviceMachine })
	h.ready(sidA, 2)
	h.ready(sidB, 3)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 600000")
	h.mustAck(&contract.DeviceDrainMsg{Reason: "resize", DeadlineMs: 30000})
	h.mustAck(&contract.DeviceDrainMsg{Reason: "resize", DeadlineMs: 30000}) // repeated: one drain
	settle()
	h.clk.Advance(10 * time.Second)
	settle()
	if len(h.releases(sidA))+len(h.releases(sidB)) != 0 {
		t.Fatal("released before the turn deadline")
	}
	if !h.e.Busy() {
		t.Fatal("not busy while draining")
	}
	// The releases wait for the agents (D-402), which end in real time: the clock stands still meanwhile.
	h.advanceUntil("the cut", 500*time.Millisecond, 10*time.Second, func() bool { return h.received(0, "session/cancel") == 1 })
	for i := range 2 {
		select {
		case <-waitDone(h.proc(i)):
		case <-time.After(waitMax):
			t.Fatal("an agent runs on after the turn deadline")
		}
	}
	h.advanceUntil("releases", 500*time.Millisecond, 30*time.Second, func() bool {
		return len(h.releases(sidA)) == 1 && len(h.releases(sidB)) == 1
	})
	a, b := h.releases(sidA)[0].Continuation, h.releases(sidB)[0].Continuation
	if !a.Needed || a.Reason != contract.ContinuationResize || a.TurnState != contract.TurnMidTurn {
		t.Fatalf("running session continuation %+v", a)
	}
	if b.Needed || b.Reason != contract.ContinuationResize || b.TurnState != contract.TurnIdle {
		t.Fatalf("idle session continuation %+v", b)
	}
	h.waitGone(sidA)
	h.waitGone(sidB)
	h.waitFor("idle", func([]contract.Message) bool { return !h.e.Busy() })
}

// A turn that ends within the drain window is not cut.
func TestDrainWaitsForShortTurn(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Role = contract.DeviceMachine })
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:sleep 200\nfake:echo done")
	h.mustAck(&contract.DeviceDrainMsg{Reason: "stop", DeadlineMs: 30000})
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	h.advanceUntil("release", 250*time.Millisecond, 5*time.Second, func() bool { return len(h.releases(sidA)) == 1 })
	c := h.releases(sidA)[0].Continuation
	if c.Needed || c.Reason != contract.ContinuationShutdown {
		t.Fatalf("continuation %+v", c)
	}
	if te := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); te.StopReason != contract.TurnEndEndTurn {
		t.Fatalf("turn.ended %+v", te)
	}
}
