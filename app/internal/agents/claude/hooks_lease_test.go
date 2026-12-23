package claude

import (
	"context"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const deniedInLunafold = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"Denied in Lunafold"}}}`

// endingRelay runs end (a lease change) before the viewers' answer comes back.
type endingRelay struct {
	*recordingRelay
	end func()
}

func (e *endingRelay) Ask(ctx context.Context, sid string, epoch int64, tc contract.AcpToolCallUpdate, opts []contract.AcpPermissionOption) (contract.AcpRequestPermissionOutcome, error) {
	e.end()
	return e.recordingRelay.Ask(ctx, sid, epoch, tc, opts)
}

// waitAsked waits until the relay got a question.
func waitAsked(t *testing.T, relay *recordingRelay) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		relay.mu.Lock()
		n := len(relay.toolCall)
		relay.mu.Unlock()
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("PermissionRequest was not relayed")
		}
	}
}

// A PermissionRequest waiting for viewers is denied when the lease it was asked under is lost,
// suspended or released (modes.md §5.5 CR-30).
func TestHookPermissionDeniedWhenTheLeaseEnds(t *testing.T) {
	bash := map[string]any{"command": "rm -rf build"}
	ends := map[string]func(r *hookRig){
		"lost":     func(r *hookRig) { r.oracle.Lose(testSID) },
		"fenced":   func(r *hookRig) { r.oracle.Fence(testSID) },
		"released": func(r *hookRig) { r.oracle.Release(testSID) },
	}
	for name, end := range ends {
		t.Run("waiting "+name, func(t *testing.T) {
			r := newHookRig(t)
			r.call(t, "SessionStart", map[string]any{"source": "startup"})
			if _, held := r.oracle.Held(testSID); !held {
				t.Fatal("no lease after SessionStart")
			}
			done := make(chan string, 1)
			go func() {
				done <- stdout(r.call(t, "PermissionRequest", map[string]any{"tool_name": "Bash", "tool_input": bash}))
			}()
			waitAsked(t, r.relay)
			end(r)
			select {
			case out := <-done:
				if out != deniedInLunafold {
					t.Fatalf("reply %q", out)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the hook kept waiting after the lease ended")
			}
		})
	}

	allowed := `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`
	for name, c := range map[string]struct {
		end    func(r *hookRig)
		want   string
		states []string
	}{
		"answer after the lease was lost": {func(r *hookRig) { r.oracle.Lose(testSID) }, deniedInLunafold, []string{"awaiting_permission"}},
		// The next lease can be another runner's: what the session does under it is not for this hook to say.
		"answer after a new epoch": {func(r *hookRig) { r.oracle.Lose(testSID); r.oracle.Grant(testSID, 2) }, deniedInLunafold, []string{"awaiting_permission"}},
		"another session's lease ended": {func(r *hookRig) {
			r.oracle.Grant("1b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b", 4)
			r.oracle.Lose("1b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b")
		}, allowed, []string{"awaiting_permission", "running"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHookRig(t)
			r.relay.outcome = contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"allow-once"}`)
			r.h.d.Permissions = &endingRelay{recordingRelay: r.relay, end: func() { c.end(r) }}
			r.call(t, "SessionStart", map[string]any{"source": "startup"})
			if out := stdout(r.call(t, "PermissionRequest", map[string]any{"tool_name": "Bash", "tool_input": bash})); out != c.want {
				t.Fatalf("reply %q", out)
			}
			r.waitStates(t, c.states...)
		})
	}
}
