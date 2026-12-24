package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// TestRequeuedPromptAlreadyRan counts the prompts; this one reads what the agent got: a prompt of the queue whose reply was
// cut goes on, and is not sent to the agent a second time (handoff.md §11 rule 7).
func TestCutPromptIsContinuedNotSentAgain(t *testing.T) {
	got := make(chan json.RawMessage, 4)
	h := newHarness(t)
	h.script = func(p *fakes.Process) {
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			got <- m.Params
			s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
		}))
	}
	h.ready(sidA, 3)
	h.adapter.setTurn(sidA, contract.TurnMidTurn) // the transcript holds the prompt and half of its reply
	prev := int64(2)
	res, err := h.deliver(&contract.SessionPromptMsg{SessionID: sidA, Epoch: 3, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
		Content: []contract.PromptContentBlock{contract.TextBlock("deploy to staging")}, DeliveredEpoch: &prev}})
	if err != nil || res == nil {
		t.Fatalf("prompt: %v %v", res, err)
	}
	h.waitEvent(sidA, contract.EventTurnEnded, nil)
	sent := string(<-got)
	if strings.Contains(sent, "deploy to staging") {
		t.Fatalf("a prompt that already ran was sent to the agent again: %s", sent)
	}
	if !strings.Contains(sent, "Continue.") {
		t.Fatalf("the agent got no continuation: %s", sent)
	}
	select {
	case more := <-got:
		t.Fatalf("the agent got a second prompt: %s", more)
	default:
	}
}
