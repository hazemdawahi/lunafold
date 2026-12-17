package events

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// A prompt delivered before the process died (power loss mid-turn) whose transcript copy was not
// sent yet keeps its id: the next process on the same state directory fills it into the copy
// (IM-20), so the viewer shows the prompt once. The id is filled in once.
func TestPromptIDSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	New(Config{StateDir: dir}).SetTurnPrompt("s", "prm_1", "do the thing")
	r := testrouter.New()
	r.SetRespond(seqResponder())
	s := New(Config{Router: r, StateDir: dir})
	u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "do the thing"}})
	ev, _ := contract.NewEvent("msg:u1", 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
	if _, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{ev}); err != nil {
		t.Fatal(err)
	}
	var d contract.AcpUpdateData
	_ = json.Unmarshal(testrouter.OfType[*contract.SessionEventsMsg](r)[0].Events[0].Data, &d)
	if d.PromptID == nil || *d.PromptID != "prm_1" {
		t.Fatalf("prompt id %v after a restart; want prm_1", d.PromptID)
	}
	if id, ok := New(Config{StateDir: dir}).takePrompt("s", "do the thing"); ok {
		t.Fatalf("prompt %s filled in again by a third process", id)
	}
}
