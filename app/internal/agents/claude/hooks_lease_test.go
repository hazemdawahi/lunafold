package claude

import (
	"context"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	deniedInLunafold  = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"Denied in Lunafold"}}}`
	allowedInLunafold = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`
)

// refusedJSON is the refusal of a permission with a guard's text.
func refusedJSON(guard string) string {
	g, _ := contract.Marshal(guard)
	return `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":` + string(g) + `}}}`
}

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

// What a PermissionRequest that waits for viewers answers when its lease ends (modes.md §5.5, D-685). Until that decision
// each of these ends, and a mere cut of the connection, was a denial in the owner's name (TestHookPermissionDeniedWhenTheLeaseEnds):
// the rule of the contract changed, so "lost", "fenced" and "released" have other answers here. It still refuses, and
// says who has the session, wherever another device has it.
func TestHookPermissionWhenTheLeaseEnds(t *testing.T) {
	bash := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "rm -rf build"}}
	held := func(holder string, kind contract.DeviceKind) error {
		return contract.NewError(contract.CodeLeaseHeld, "held").WithDetails(map[string]any{"holderDeviceId": holder, "holderKind": string(kind)})
	}
	ends := map[string]func(r *hookRig){
		"lost":     func(r *hookRig) { r.oracle.Lose(testSID) },
		"released": func(r *hookRig) { r.oracle.Release(testSID) },
	}
	for name, c := range map[string]struct {
		err    error
		epoch  int64
		want   string
		states []string
	}{
		"without a connection":          {err: contract.NewError(contract.CodeUnavailable, "offline"), states: []string{"running", "awaiting_permission"}},
		"the lease is back":             {epoch: 2, states: []string{"running", "awaiting_permission", "awaiting_permission/permission"}},
		"another computer has it":       {err: held("dev_x", contract.DeviceLaptop), want: refusedJSON(GuardElsewhere("work-mac", testSID)), states: []string{"running", "awaiting_permission"}},
		"a server has it":               {err: held("dev_m", contract.DeviceMachine), want: refusedJSON(GuardCloud(testSID)), states: []string{"running", "awaiting_permission"}},
		"another one had it since then": {epoch: 3, want: refusedJSON(GuardStale("another device", testSID)), states: []string{"running", "awaiting_permission"}},
	} {
		for how, end := range ends {
			t.Run(how+", "+name, func(t *testing.T) {
				r := askRig(t, bash)
				r.h.d.DeviceName = func(id string) string { return map[string]string{"dev_x": "work-mac"}[id] }
				done := make(chan string, 1)
				go func() { done <- stdout(r.call(t, "PermissionRequest", bash)) }()
				waitAsked(t, r.relay)
				r.waitStates(t, "running", "awaiting_permission")
				r.req.Err, r.req.Grant.Epoch = c.err, c.epoch
				r.events.SetEpoch(testSID, max(c.epoch, 1))
				end(r)
				select {
				case out := <-done:
					if out != c.want {
						t.Fatalf("reply %q, want %q", out, c.want)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the hook kept waiting after the lease ended")
				}
				r.waitStates(t, c.states...)
				if c.epoch == 2 { // the terminal takes the answer, and the session goes on
					r.transcriptGets(t, toolResult(t, "u2", "toolu_ask", "ok", 5))
					r.waitStates(t, append(c.states, "running")...)
				}
			})
		}
	}

	// Suspended, or "fenced" as the oracle calls it: the hook waits on. TestHookPermissionOverACut has the real self-fence.
	t.Run("fenced", func(t *testing.T) {
		r := askRig(t, bash)
		done := make(chan string, 1)
		go func() { done <- stdout(r.call(t, "PermissionRequest", bash)) }()
		waitAsked(t, r.relay)
		r.oracle.Fence(testSID)
		time.Sleep(12 * r.h.pollEvery)
		stillAsks(t, "only", done)
		r.relay.answers <- contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"reject"}`)
		if out := <-done; out != deniedInLunafold {
			t.Fatalf("reply %q", out)
		}
	})

	// The lease comes back later, with the next tool of a subagent while the terminal still waits: the session says so.
	t.Run("the lease comes back later", func(t *testing.T) {
		r := askRig(t, bash)
		done := make(chan string, 1)
		go func() { done <- stdout(r.call(t, "PermissionRequest", bash)) }()
		waitAsked(t, r.relay)
		r.waitStates(t, "running", "awaiting_permission")
		r.req.Err = contract.NewError(contract.CodeUnavailable, "offline")
		r.oracle.Lose(testSID)
		if out := <-done; out != "" {
			t.Fatalf("reply %q", out)
		}
		r.req.Err, r.req.Grant.Epoch = nil, 2
		r.events.SetEpoch(testSID, 2)
		r.call(t, "PreToolUse", map[string]any{"tool_name": "Read", "tool_use_id": "toolu_2", "tool_input": map[string]any{"file_path": "/x"}})
		r.waitStates(t, "running", "awaiting_permission", "awaiting_permission/permission")
		if last := r.events.States()[2]; last.Epoch != 2 || last.TurnID == nil {
			t.Fatalf("state %+v", last)
		}
	})

	for name, end := range map[string]func(r *hookRig){
		// It was given while the lease held, so it counts, whatever comes right after.
		"answer, then the lease was lost": func(r *hookRig) { r.oracle.Lose(testSID) },
		"another session's lease ended": func(r *hookRig) {
			r.oracle.Grant("1b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b", 4)
			r.oracle.Lose("1b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := askRig(t, bash)
			r.relay.outcome = contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"allow-once"}`)
			r.h.d.Permissions = &endingRelay{recordingRelay: r.relay, end: func() { end(r) }}
			if out := stdout(r.call(t, "PermissionRequest", bash)); out != allowedInLunafold {
				t.Fatalf("reply %q", out)
			}
		})
	}
}
