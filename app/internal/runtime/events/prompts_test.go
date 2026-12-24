package events

import (
	"context"
	"encoding/json"
	"slices"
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
	if id := New(Config{StateDir: dir}).promptOf("s", "do the thing", nil); id != "" {
		t.Fatalf("prompt %s filled in again by a third process", id)
	}
}

// A copy that did not reach the router, since the lease was lost before, is sent again under the next lease of the same
// device (D-450). It has its prompt's id then too, each of two prompts with the same words its own.
func TestACopyThatWasNotSentKeepsItsPromptID(t *testing.T) {
	dir := t.TempDir()
	r := testrouter.New()
	s := New(Config{Router: r, StateDir: dir})
	s.SetTurnPrompt("s", "prm_1", "go on")
	s.SetTurnPrompt("s", "prm_2", "go on")
	var evs []contract.CanonicalEventInput
	for _, key := range []string{"msg:u1", "msg:u2", "msg:u3"} {
		u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "go on"}})
		ev, _ := contract.NewEvent(key, 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
		evs = append(evs, ev)
	}
	r.SetRespond(func(contract.Message) (any, error) { return nil, contract.NewError(contract.CodeStaleEpoch, "lost") })
	if _, err := s.Canonical(context.Background(), "s", 1, evs); !contract.IsCode(err, contract.CodeStaleEpoch) {
		t.Fatalf("err %v", err)
	}
	r.SetRespond(seqResponder())
	if _, err := s.Canonical(context.Background(), "s", 2, evs); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range testrouter.OfType[*contract.SessionEventsMsg](r)[1].Events {
		var d contract.AcpUpdateData
		_ = json.Unmarshal(ev.Data, &d)
		if d.PromptID == nil {
			d.PromptID = new(string)
		}
		got = append(got, *d.PromptID)
	}
	if want := []string{"prm_1", "prm_2", ""}; !slices.Equal(got, want) {
		t.Fatalf("prompt ids %q, want %q", got, want)
	}
	if id := New(Config{StateDir: dir}).promptOf("s", "go on", nil); id != "" {
		t.Fatalf("prompt %s still waits for its copy", id)
	}
}

// A message of two texts, as one that is sent again is (handoff.md §11 rule 7), keeps its id on both copies.
func TestBothTextsOfAMessageGetItsPromptID(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	s := New(Config{Router: r})
	s.SetTurnPrompt("s", "prm_1", "go on")
	s.SetTurnPrompt("s", "prm_1", contract.SentAgainText)
	s.SetTurnPrompt("s", "prm_2", "go on")
	var evs []contract.CanonicalEventInput
	for i, text := range []string{"go on", contract.SentAgainText, "go on"} {
		u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": text}})
		ev, _ := contract.NewEvent("msg:u:"+string(rune('0'+i)), 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
		evs = append(evs, ev)
	}
	if _, err := s.Canonical(context.Background(), "s", 1, evs); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range testrouter.OfType[*contract.SessionEventsMsg](r)[0].Events {
		var d contract.AcpUpdateData
		_ = json.Unmarshal(ev.Data, &d)
		if d.PromptID == nil {
			d.PromptID = new(string)
		}
		got = append(got, *d.PromptID)
	}
	if want := []string{"prm_1", "prm_1", "prm_2"}; !slices.Equal(got, want) {
		t.Fatalf("prompt ids %q, want %q", got, want)
	}
}
