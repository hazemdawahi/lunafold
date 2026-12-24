package engine

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/events"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// heldSetup is an agent state whose Apply says that it began and waits for gate, whatever its ctx does.
type heldSetup struct {
	*fakes.AgentState
	began, gate chan struct{}
}

func (a *heldSetup) Apply(ctx context.Context) (int64, error) {
	a.began <- struct{}{}
	<-a.gate
	return a.AgentState.Apply(ctx)
}

func heldHarness(t *testing.T, role contract.DeviceKind) (*harness, *heldSetup) {
	held := &heldSetup{began: make(chan struct{}, 8), gate: make(chan struct{})}
	h := newHarness(t, func(d *Deps) {
		held.AgentState = d.Agent.(*fakes.AgentState)
		d.Role, d.Agent = role, held
	})
	return h, held
}

func (a *heldSetup) wait(t *testing.T) {
	t.Helper()
	select {
	case <-a.began:
	case <-time.After(waitMax):
		t.Fatal("the setup was not taken")
	}
}

// A machine takes the stored setup before its agent gets a prompt (state.md §14.6, D-908).
func TestAMachineTakesTheSetupBeforeAPrompt(t *testing.T) {
	h, held := heldHarness(t, contract.DeviceMachine)
	h.ready(sidA, 2)
	for i, id := range []string{"prm_1", "prm_2"} {
		d, err := h.prompt(sidA, 2, id, "fake:echo hello")
		if err != nil {
			t.Fatal(err)
		}
		held.wait(t)
		settle()
		if n := h.received(0, "session/prompt"); n != i {
			t.Fatalf("the agent got prompt %d before the setup was there", n)
		}
		held.gate <- struct{}{}
		ctx, cancel := context.WithTimeout(context.Background(), waitMax)
		if _, err := d.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		cancel()
		h.waitFor("the end of the turn", func([]contract.Message) bool { return len(h.eventsOf(sidA, contract.EventTurnEnded)) == i+1 })
		h.waitState(sidA, contract.HolderIdle)
	}
}

// A setup that does not come holds a prompt back for promptSetupWaitMs, and no longer.
func TestAPromptWaitsOnlySoLongForTheSetup(t *testing.T) {
	h, held := heldHarness(t, contract.DeviceMachine)
	t.Cleanup(func() { close(held.gate) })
	h.ready(sidA, 2)
	start := h.clk.Now()
	if _, err := h.prompt(sidA, 2, "prm_1", "fake:echo hello"); err != nil {
		t.Fatal(err)
	}
	held.wait(t)
	limit := contract.PromptSetupWaitMs * time.Millisecond
	h.advanceWithin("the prompt", start, 500*time.Millisecond, limit, limit, func() bool { return h.received(0, "session/prompt") == 1 })
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
}

// A prompt that is cut while it waits for the setup goes to the next holder: nothing here says that its reply began.
func TestAPromptThatIsCutWhileItWaitsForTheSetup(t *testing.T) {
	h, held := heldHarness(t, contract.DeviceMachine)
	h.ready(sidA, 2)
	d, err := h.prompt(sidA, 2, "prm_1", "fake:echo hello")
	if err != nil {
		t.Fatal(err)
	}
	held.wait(t)
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeModeChange, When: "now", DeadlineMs: &deadline})
	h.waitFor("the cut", func([]contract.Message) bool { return h.received(0, "session/cancel") == 1 })
	close(held.gate)
	ctx, cancel := context.WithTimeout(context.Background(), waitMax)
	defer cancel()
	if _, err := d.Wait(ctx); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("the prompt was answered with %v", err)
	}
	h.waitRelease(sidA)
	if n := len(h.eventsOf(sidA, contract.EventTurnStarted)); n != 0 || h.received(0, "session/prompt") != 0 {
		t.Fatalf("%d turn.started events, %d prompts to the agent", n, h.received(0, "session/prompt"))
	}
}

// A prompt that never reached its agent cut no reply: the owner sent it and picked another device at once, or the network went.
// It goes back to the queue, and nothing tells the next holder to go on with a reply that was stopped: its agent would first
// work on something that nobody asked for (handoff.md §11 rule 1). A reply that was cut before still goes along.
func TestAPromptThatWaitsForTheSetupIsNoReplyToGoOnWith(t *testing.T) {
	deadline := int64(30000)
	pick := func(h *harness) {
		h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
	}
	away := func(h *harness) {
		h.r.SetState(contract.ConnDisconnected)
		h.e.OnDisconnect()
	}
	fence := func(h *harness) {
		away(h)
		h.leases.Fence(sidA)
	}
	granted := contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn, PendingPaths: []string{"a.txt"}}
	for _, tc := range []struct {
		name    string
		cut     func(*harness)
		fenced  bool
		waits   bool // the setup comes while there is no connection, so its turn.started waits for one
		granted *contract.Continuation
		reason  contract.ContinuationReason
	}{
		{name: "a pick", cut: pick, reason: contract.ContinuationOwner},
		{name: "a lost connection", cut: fence, fenced: true, reason: contract.ContinuationSelfFence},
		{name: "a lost connection, and the setup came", cut: fence, fenced: true, waits: true, reason: contract.ContinuationSelfFence},
		{name: "a pick before a cut reply went on", cut: pick, granted: &granted, reason: contract.ContinuationSleep}, // as it came (§2.1)
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, held := heldHarness(t, contract.DeviceMachine)
			var refused func() error
			if tc.granted == nil {
				h.ready(sidA, 2)
				d, err := h.prompt(sidA, 2, "prm_1", "fake:echo hello")
				if err != nil {
					t.Fatal(err)
				}
				refused = func() error {
					ctx, cancel := context.WithTimeout(context.Background(), waitMax)
					defer cancel()
					_, err := d.Wait(ctx)
					return err
				}
			} else {
				h.grant(sidA, 2, withContinuation(*tc.granted))
				h.advanceUntil("the setup", 100*time.Millisecond, 30*time.Second, func() bool { return len(held.began) > 0 })
			}
			held.wait(t)
			if tc.waits {
				away(h)
				close(held.gate)
				h.waitFor("the start of the reply", func([]contract.Message) bool {
					s := h.e.session(sidA)
					s.mu.Lock()
					defer s.mu.Unlock()
					return s.state == contract.HolderRunning
				})
			}
			tc.cut(h)
			h.waitFor("the cut", func([]contract.Message) bool { return h.received(0, "session/cancel") == 1 })
			if !tc.waits {
				close(held.gate)
			}
			if refused != nil {
				if err := refused(); !contract.IsCode(err, contract.CodeInvalidState) {
					t.Fatalf("the prompt was answered with %v", err)
				}
			}
			if tc.fenced {
				h.r.SetState(contract.ConnReady)
				l := h.lease(sidA, 2, contract.RunnerACP)
				l.Status = contract.LeaseActive
				h.e.OnWelcome(context.Background(), contract.DeviceWelcomeMsg{ServerTime: h.clk.Now().UnixMilli(), Leases: []contract.Lease{l}})
			}
			c := h.waitRelease(sidA).Continuation
			if c.Needed != (tc.granted != nil) || c.Reason != tc.reason || c.Needed && !slices.Equal(c.PendingPaths, granted.PendingPaths) {
				t.Fatalf("the release says %+v", c)
			}
			if n := len(h.eventsOf(sidA, contract.EventTurnEnded)); n != 0 {
				t.Fatalf("%d turn.ended events of a reply that never began", n)
			}
		})
	}
}

// heldKeys answers what the router knows of a session's events only once gate is closed.
type heldKeys struct {
	fakeKeys
	asked, gate chan struct{}
	holds       atomic.Bool
}

func (k *heldKeys) EventKeys(ctx context.Context, sid, prefix string) (map[string]contract.EventKeyInfo, error) {
	if k.holds.Load() {
		k.asked <- struct{}{}
		<-k.gate
	}
	return k.fakeKeys.EventKeys(ctx, sid, prefix)
}

// The same for a prompt that an earlier holder may have run, picked away while this one looks for it in the transcript: it
// goes back to the queue unannounced, and the next holder looks for it again (handoff.md §11 rule 7).
func TestAPickWhileAPromptIsLookedForInTheTranscript(t *testing.T) {
	keys := &heldKeys{asked: make(chan struct{}, 8), gate: make(chan struct{})}
	h := newHarness(t, func(d *Deps) {
		d.Events = events.New(events.Config{Router: d.Router, Leases: d.Leases, Clock: d.Clock, Keys: keys})
	})
	h.adapter.setTurn(sidA, contract.TurnIdle)
	h.adapter.setTranscript(t, sidA, userEvent(t, "u1", "fix the bug"))
	h.ready(sidA, 3)
	keys.holds.Store(true)
	prev := int64(2)
	res, err := h.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: 3, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
		Content: []contract.PromptContentBlock{contract.TextBlock("fix the bug")}, DeliveredEpoch: &prev}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-keys.asked:
	case <-time.After(waitMax):
		t.Fatal("the router was not asked")
	}
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
	h.waitFor("the cut", func([]contract.Message) bool { return h.received(0, "session/cancel") == 1 })
	close(keys.gate)
	ctx, cancel := context.WithTimeout(context.Background(), waitMax)
	defer cancel()
	if _, err := res.(*wsclient.Deferred).Wait(ctx); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("the prompt was answered with %v", err)
	}
	if c := h.waitRelease(sidA).Continuation; c.Needed || c.Reason != contract.ContinuationOwner {
		t.Fatalf("the release says %+v", c)
	}
	if n := len(h.eventsOf(sidA, contract.EventTurnStarted)) + len(h.eventsOf(sidA, contract.EventTurnEnded)); n != 0 {
		t.Fatalf("%d events of a reply that never began here", n)
	}
}

// heldBlobs says that a picture is asked for, and gives it once gate is closed.
type heldBlobs struct {
	contract.Storage
	asked, gate chan struct{}
}

func (b *heldBlobs) GetBlob(context.Context, string, *contract.ByteRange) (io.ReadCloser, error) {
	b.asked <- struct{}{}
	<-b.gate
	return io.NopCloser(strings.NewReader("\x89PNG")), nil
}

// The same for a prompt that waits for its picture: once its reply is announced the queue has it no more, so a pick then
// would lose his words.
func TestAPickWhileAPromptWaitsForItsPicture(t *testing.T) {
	blobs := &heldBlobs{asked: make(chan struct{}, 1), gate: make(chan struct{})}
	h := newHarness(t, func(d *Deps) { d.Storage = blobs })
	h.ready(sidA, 2)
	res, err := h.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: 2, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
		Content: []contract.PromptContentBlock{contract.TextBlock("look"), contract.ImageBlobBlock(contract.SHA256Hex(nil), "image/png")}}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-blobs.asked:
	case <-time.After(waitMax):
		t.Fatal("the picture was not asked for")
	}
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
	h.waitFor("the cut", func([]contract.Message) bool { return h.received(0, "session/cancel") == 1 })
	close(blobs.gate)
	ctx, cancel := context.WithTimeout(context.Background(), waitMax)
	defer cancel()
	if _, err := res.(*wsclient.Deferred).Wait(ctx); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("the prompt was answered with %v", err)
	}
	if c := h.waitRelease(sidA).Continuation; c.Needed {
		t.Fatalf("the release says %+v", c)
	}
	if n := len(h.eventsOf(sidA, contract.EventTurnStarted)); n != 0 || h.received(0, "session/prompt") != 0 {
		t.Fatalf("%d turn.started events, %d prompts to the agent", n, h.received(0, "session/prompt"))
	}
}

// The start of a reply can be on its way to the router as the pick comes. The router takes the prompt out of its queue with it,
// so the release says that a reply was cut: only the answer tells.
func TestAPickWhileTheStartOfAReplyIsOnItsWay(t *testing.T) {
	h := newHarness(t)
	h.ready(sidA, 2)
	sent, answer := make(chan struct{}), make(chan struct{})
	h.on(contract.TypeSessionEvents, func(m contract.Message) (any, error) {
		if m.(*contract.SessionEventsMsg).Events[0].Type == contract.EventTurnStarted {
			close(sent)
			<-answer
		}
		return nil, nil
	})
	if _, err := h.prompt(sidA, 2, "prm_1", "fake:echo hello"); err != nil {
		t.Fatal(err)
	}
	<-sent
	deadline := int64(30000)
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
	h.waitFor("the cut", func([]contract.Message) bool { return h.received(0, "session/cancel") == 1 })
	close(answer)
	c := h.waitRelease(sidA).Continuation
	if ended := lastOf[*contract.TurnEndedData](t, h, sidA, contract.EventTurnEnded); !c.Needed || c.TurnID == nil || *c.TurnID != ended.TurnID || ended.StopReason != contract.TurnEndHandoff {
		t.Fatalf("the release says %+v after %+v", c, ended)
	}
}

func TestALaptopTakesNoSetupBeforeAPrompt(t *testing.T) {
	h, held := heldHarness(t, contract.DeviceLaptop)
	h.ready(sidA, 2)
	h.mustPrompt(sidA, 2, "prm_1", "fake:echo hello")
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	if len(held.began) != 0 {
		t.Fatal("a laptop took the setup before a prompt")
	}
}

// The agent of a new session starts with the setup that is stored.
func TestAMachineTakesTheSetupBeforeANewSession(t *testing.T) {
	h, held := heldHarness(t, contract.DeviceMachine)
	modeAgents(h, nil)
	h.mustAck(h.createMsg("req_2", "", ""))
	held.wait(t)
	settle()
	if n := h.spawns(); n != 0 {
		t.Fatalf("%d agents started before the setup was there", n)
	}
	held.gate <- struct{}{}
	h.waitState(sidB, contract.HolderIdle)
}
