package engine

import (
	"context"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// The end of the sessions for a stop of the server cuts a reply at once, with a continuation, and lets nothing new begin
// until the stop is taken back.
func TestEndSessionsForAStop(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Role = contract.DeviceMachine })
	h.ready(sidA, 3)
	h.mustPrompt(sidA, 3, "prm_1", "fake:sleep 600000")
	h.waitState(sidA, contract.HolderRunning)
	if got := h.e.Replies(); len(got) != 1 {
		t.Fatalf("replies %v, want the one that runs", got)
	}
	if got := h.e.Working(); len(got) != 1 || got[0] != (contract.DataProject{SpaceID: spaceID, Root: "proj"}) {
		t.Fatalf("something works in %v", got)
	}
	h.e.EndSessions(t.Context(), contract.ContinuationShutdown, 30*time.Second)
	rel := h.waitRelease(sidA)
	if !rel.Continuation.Needed || rel.Continuation.Reason != contract.ContinuationShutdown {
		t.Fatalf("the cut reply went back with %+v", rel.Continuation)
	}
	if !h.e.Resting() || !h.e.Busy() || len(h.e.Sessions()) != 0 {
		t.Fatalf("resting %v, busy %v, sessions %v", h.e.Resting(), h.e.Busy(), h.e.Sessions())
	}
	before := h.spawns()
	h.grant(sidA, 4, withContinuation(rel.Continuation))
	h.waitFor("the grant back as it came", func([]contract.Message) bool {
		all := h.releases(sidA)
		last := all[len(all)-1]
		return last.Epoch == 4 && last.Continuation.Needed
	})
	if h.spawns() != before {
		t.Fatal("an agent began on a server that is being stopped")
	}
	h.e.TakeWork()
	h.ready(sidA, 5)

	// Taken back before it began: nothing ends.
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	h.e.EndSessions(ended, contract.ContinuationShutdown, 30*time.Second)
	if h.e.Resting() || len(h.e.Sessions()) != 1 {
		t.Fatal("a stop that was taken back ended a session")
	}
}

// Before a server goes off the router hears which sessions have something that only this server has. A pass over the
// sessions that runs by then ends first, or its older word would be the last one.
func TestTellRest(t *testing.T) {
	sy := &roomSyncer{}
	h := newHarness(t, func(d *Deps) {
		d.Role = contract.DeviceMachine
		sy.Syncer = d.Syncer.(*fakes.Syncer)
		d.Syncer = sy
		d.Agent.(*fakes.AgentState).Regs = []contract.SessionRegistration{
			{SessionID: sidA, SpaceID: spaceID, Cwd: "proj", StateSync: contract.StateSyncFull},
			{SessionID: sidB, SpaceID: spaceID, Cwd: "proj", StateSync: contract.StateSyncFull},
		}
	})
	says := func(behind bool) {
		t.Helper()
		for _, sid := range []string{sidA, sidB} {
			if r := h.registrationsOf(sid); len(r) == 0 || r[len(r)-1].Behind != behind {
				t.Fatalf("the last registrations of %s: %+v; want behind %v", sid, r, behind)
			}
		}
	}
	h.e.TellRest(t.Context())
	says(false)
	proj := "proj"
	sy.behind.Store(&proj)
	h.e.TellRest(t.Context())
	says(true)

	// The rest goes up, and more comes, while the loop tells of the first one.
	sy.behind.Store(nil)
	asked, answer := make(chan struct{}, 8), make(chan struct{})
	h.on(contract.TypeSessionRegister, func(m contract.Message) (any, error) {
		if r := m.(*contract.SessionRegisterMsg).Session; !r.Behind {
			asked <- struct{}{}
			<-answer
		}
		return contract.SessionRegisterResult{}, nil
	})
	h.e.kickRegistrations()
	<-asked
	sy.behind.Store(&proj)
	told := make(chan struct{})
	go func() {
		defer close(told)
		h.e.TellRest(t.Context())
	}()
	settle()
	close(answer)
	<-told
	says(true)

	// What waits for room is told too, and that it waits no more. Without news no status holds up the stop.
	for _, w := range []*contract.SyncWaiting{{Bytes: 5, Files: 1, For: contract.WaitForRoom}, nil} {
		sy.status.Store(&contract.NamespaceSyncStatus{Namespace: spaceID, Waiting: w})
		// Longer than two statuses keep apart, and less than the minute after which the loop sends one of its own: TellRest
		// would wait for the next time then, and nobody moves the clock any more.
		h.clk.Advance(10 * time.Second)
		h.e.TellRest(t.Context())
		st := testrouter.OfType[*contract.DeviceStatusMsg](h.r)
		if ns := st[len(st)-1].Status.Sync.Namespaces; len(ns) == 0 || ns[0].Waiting != w {
			t.Fatalf("%+v waits, and the last status says %+v", w, ns)
		}
		h.e.TellRest(t.Context())
		if n := countType[*contract.DeviceStatusMsg](h); n != len(st) {
			t.Fatalf("%d more statuses without news", n-len(st))
		}
	}
}

// A container is made again only while this says yes: an agent that waits for its next message loses nothing.
func TestQuietWhileNothingRuns(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Role = contract.DeviceMachine })
	if !h.e.Quiet() {
		t.Fatal("not quiet without a session")
	}
	h.ready(sidA, 3)
	h.waitFor("quiet with a session that waits", func([]contract.Message) bool { return h.e.Quiet() })
	h.mustPrompt(sidA, 3, "prm_1", "fake:permission")
	h.waitState(sidA, contract.HolderAwaitingPermission)
	if h.e.Quiet() {
		t.Fatal("quiet while a reply waits for the owner's answer")
	}
	h.e.EndSessions(t.Context(), contract.ContinuationShutdown, 30*time.Second)
	if h.e.Quiet() {
		t.Fatal("quiet on a server that is being stopped")
	}
	h.e.TakeWork()
	h.waitFor("quiet again", func([]contract.Message) bool { return h.e.Quiet() })

	h.e.mu.Lock()
	h.e.starting = map[string]*createStart{"req_1": {}}
	h.e.mu.Unlock()
	if h.e.Quiet() {
		t.Fatal("quiet while a session starts")
	}
}
