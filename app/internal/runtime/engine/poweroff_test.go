package engine

import (
	"context"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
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
