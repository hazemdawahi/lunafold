package engine

import (
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The owner's yes comes while the refusal still waits for its answer: the request starts with that yes.
func TestAYesThatComesWhileTheRefusalIsOnItsWay(t *testing.T) {
	h := newHarness(t, onMachine)
	trusting(h, listing(hookPre))
	var once atomic.Bool
	h.r.SetRespond(func(msg contract.Message) (any, error) {
		if m, ok := msg.(*contract.SessionCreateFailedMsg); ok && once.CompareAndSwap(false, true) {
			again := h.createWith(m.RequestID, grantOf(hookPre))
			again.Lease = h.lease(m.RequestID, 2, contract.RunnerACP)
			h.mustAck(again)
		}
		return h.respond(msg)
	})
	h.mustAck(h.createWith("req_y", nil))
	h.waitFor("an answer", func([]contract.Message) bool { return len(h.registrations()) == 1 || len(h.createFailures()) == 2 })
	if n := len(h.createFailures()); n != 1 {
		t.Fatalf("asked %d times", n)
	}
	h.created()
}
