package engine

import (
	"context"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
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
