package events

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// values.md §6.7: an agent writes its text in small pieces, so a value of this device is in no single one. However the pieces
// and the frames are cut, and whatever a command in the background reports in between, none carries a part of it, and no
// other text is lost: an end that could begin one goes out with the next text of its message.
func TestAValueThatStreamsInPieces(t *testing.T) {
	const value = "s3cret-välue-1"
	tok, err := agentstate.NewTokenizer(contract.PathProfile{Home: "/home/luna"}, value, "s3cret-other")
	if err != nil {
		t.Fatal(err)
	}
	said := "The key is s3cret; it says " + value + ", and " + value + value + " ends with s3cret"
	want := strings.ReplaceAll(said, value, agentstate.SecretToken(value))
	event := func(update map[string]any) []contract.EphemeralEvent {
		u, err := json.Marshal(update)
		if err != nil {
			t.Fatal(err)
		}
		return []contract.EphemeralEvent{{TS: 1, Update: u}}
	}
	for size := 1; size <= 9; size++ {
		for every := 1; every <= 5; every++ {
			r := testrouter.New()
			s := New(Config{Router: r, Redact: &Redactor{Text: tok.RedactOwnSecrets, Open: tok.OpenSecret}})
			writes := func(id, text string) {
				s.Ephemeral("s", 1, event(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": id, "content": map[string]any{"type": "text", "text": text}}))
			}
			// sent is the text of each message that went out, and the kind of the last update.
			sent := func() (texts map[string]string, last string) {
				texts = map[string]string{}
				for _, m := range testrouter.OfType[*contract.SessionEphemeralMsg](r) {
					for _, ev := range m.Events {
						var c chunk
						if err := json.Unmarshal(ev.Update, &c); err != nil {
							t.Fatal(err)
						}
						if c.Content.Text == "" && c.SessionUpdate == "agent_message_chunk" {
							t.Error("an update without text went out")
						}
						texts[c.MessageID], last = texts[c.MessageID]+c.Content.Text, c.SessionUpdate
					}
				}
				return texts, last
			}
			runes := []rune(said)
			for i := 0; i < len(runes); i += size {
				writes("m1", string(runes[i:min(i+size, len(runes))]))
				switch i / size % 3 {
				case 1:
					s.Ephemeral("s", 1, event(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t0", "status": "in_progress"}))
				case 2:
					writes("m0", "s")
				}
				if i/size%every == 0 {
					s.Flush()
				}
			}
			s.Flush()
			s.Ephemeral("s", 1, event(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Read"}))
			s.Flush()
			if got, last := sent(); got["m1"] != strings.TrimSuffix(want, "s3cret") || last != "tool_call" {
				t.Fatalf("pieces of %d, a frame after every %d: the last is a %s, the text\n%s\nwant\n%s", size, every, last, got["m1"], want)
			}
			writes("m1", ".")
			s.Flush()
			if got, _ := sent(); got["m1"] != want+"." {
				t.Fatalf("pieces of %d, a frame after every %d: the whole text is\n%s\nwant\n%s", size, every, got["m1"], want)
			}
		}
	}
}
