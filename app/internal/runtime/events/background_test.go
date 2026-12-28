package events

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// Without sessions of our own (config.md §3) no page reads a session: whoever makes an event of one, only its state goes out.
func TestOnlyStatesGoOutWithoutSessions(t *testing.T) {
	for _, off := range []bool{false, true} {
		r := testrouter.New()
		r.SetRespond(seqResponder())
		s := New(Config{Router: r, BackgroundOnly: off})
		seqs, err := s.Canonical(t.Context(), "s1", 1, []contract.CanonicalEventInput{msgEvent(t, "msg:a", "hi")})
		if err != nil || len(seqs) != 0 && off {
			t.Errorf("off %v: %v, %v", off, seqs, err)
		}
		s.Ephemeral("s1", 1, []contract.EphemeralEvent{{Update: contract.AcpSessionUpdate(
			`{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"live"}}`)}})
		s.Flush()
		if err := s.State(t.Context(), contract.SessionStateMsg{SessionID: "s1", Epoch: 1, State: contract.HolderRunning}); err != nil {
			t.Error(err)
		}
		n := 1
		if off {
			n = 0
		}
		if a, b := len(testrouter.OfType[*contract.SessionEventsMsg](r)), len(testrouter.OfType[*contract.SessionEphemeralMsg](r)); a != n || b != n {
			t.Errorf("off %v: %d messages with events and %d with live text", off, a, b)
		}
		if got := testrouter.OfType[*contract.SessionStateMsg](r); len(got) != 1 || got[0].State != contract.HolderRunning {
			t.Errorf("off %v: states %+v", off, got)
		}
	}
}
