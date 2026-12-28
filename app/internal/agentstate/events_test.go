package agentstate_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What another agent gets of a conversation has no secrets and nothing of files that are never synced, but all the rest,
// however long (agent-profiles.md §7).
func TestRedactEventsKeepsTheWhole(t *testing.T) {
	event := func(u map[string]any) contract.CanonicalEventInput {
		raw, err := contract.Marshal(map[string]any{"update": u, "source": "transcript"})
		if err != nil {
			t.Fatal(err)
		}
		return contract.CanonicalEventInput{EventKey: "k", Type: contract.EventACPUpdate, Data: raw}
	}
	fakeKey, long := "sk-ant-api03-"+strings.Repeat("FAKE", 10), strings.Repeat("words ", contract.EventPayloadMaxBytes/3)
	evs, err := agentstate.RedactEvents([]contract.CanonicalEventInput{
		event(map[string]any{"sessionUpdate": "agent_message_chunk", "content": text(long + fakeKey + " end")}),
		event(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Read .env", "kind": "read", "rawInput": map[string]any{"file_path": "/w/.env"}}),
		event(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed", "content": []any{map[string]any{"type": "content", "content": text("API_TOKEN=abc123")}}}),
	})
	if err != nil || len(evs) != 3 {
		t.Fatalf("%d events, %v", len(evs), err)
	}
	if got := string(evs[0].Data); !strings.Contains(got, long) || !strings.Contains(got, " end") || strings.Contains(got, fakeKey) {
		t.Errorf("a long message has %d bytes, with the key: %v", len(got), strings.Contains(got, fakeKey))
	}
	if strings.Contains(string(evs[2].Data), "abc123") {
		t.Errorf("a file that is never synced: %s", evs[2].Data)
	}
}

func TestEventsAreRedactedAndOffloaded(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	png := []byte("\x89PNG fake image bytes")
	img := map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png",
		"data": base64.StdEncoding.EncodeToString(png)}}
	fakeKey := "sk-ant-api03-" + strings.Repeat("FAKE", 10)
	huge := strings.Repeat("é", 200000) // 400000 bytes of text
	lines := []string{
		prompt(t, "u1", lap.space, 1, []map[string]any{text("look at this"), img}),
		reply(t, "a1", "msg_1", lap.space, 2, text("Reading the env file"),
			toolUse("toolu_env", "Read", map[string]any{"file_path": lap.space + "/.env"})),
		toolResult(t, "u2", "toolu_env", lap.space, "API_TOKEN=abc123", 3),
		reply(t, "a2", "msg_2", lap.space, 4, text("the key is "+fakeKey+" and the secret is "+ownSecret)),
		reply(t, "a3", "msg_3", lap.space, 5, text(huge)),
		reply(t, "a4", "msg_4", lap.space, 6, toolUse("toolu_ok", "Read", map[string]any{"file_path": lap.space + "/.env.example"})),
		reply(t, "a5", "msg_5", lap.space, 7, toolUse("toolu_show", "Bash", map[string]any{"command": "git show HEAD:.env"})),
		toolResult(t, "u3", "toolu_show", lap.space, "API_TOKEN=abc123", 8),
	}
	lap.writeTranscript(t, lines...)
	if _, err := lap.s.FlushSession(ctx, sid, 1); err != nil {
		t.Fatal(err)
	}
	evs := w.events.Stored(sid)
	for _, e := range evs {
		if e.ContentHash != contract.SHA256Hex(e.Data) {
			t.Fatalf("%s: contentHash does not cover data", e.EventKey)
		}
		if len(e.Data) > contract.EventPayloadMaxBytes {
			t.Fatalf("%s: %d bytes of data", e.EventKey, len(e.Data))
		}
		if strings.Contains(string(e.Data), "abc123") || strings.Contains(string(e.Data), fakeKey) ||
			strings.Contains(string(e.Data), ownSecret) {
			t.Fatalf("%s leaks a secret: %s", e.EventKey, e.Data)
		}
	}
	get := func(key string) contract.CanonicalEvent {
		e, ok := findEvent(evs, key)
		if !ok {
			t.Fatalf("no event %s in %v", key, eventKeys(evs))
		}
		return e
	}

	// image: data offloaded to a blob, lunafold-blob: URI
	sum := sha256.Sum256(png)
	h := hex.EncodeToString(sum[:])
	content := update(t, get("msg:u1:1"))["content"].(map[string]any)
	if content["data"] != "" || content["uri"] != contract.BlobURIScheme+h || content["mimeType"] != "image/png" {
		t.Fatalf("image block = %v", content)
	}
	if b, ok := w.storage.Blob(h); !ok || string(b) != string(png) {
		t.Fatal("image blob not uploaded")
	}

	// never-synced file: input, content and the result are replaced
	call := update(t, get("tool:toolu_env"))
	if call["rawInput"] != "[never-synced file]" {
		t.Fatalf("tool call = %v", call)
	}
	result := update(t, get("tool:toolu_env:result"))
	raw, _ := json.Marshal(result["content"])
	if !strings.Contains(string(raw), "[never-synced file]") {
		t.Fatalf("tool result = %s", raw)
	}
	if ok := update(t, get("tool:toolu_ok")); ok["rawInput"] == "[never-synced file]" {
		t.Fatal(".env.example is not on the never-synced list")
	}

	// detector matches and the device's own secrets
	msg := update(t, get("msg:msg_2:0"))["content"].(map[string]any)["text"].(string)
	if !strings.Contains(msg, "[redacted:") || !strings.Contains(msg, agentstate.SecretToken(ownSecret)) {
		t.Fatalf("message = %q", msg)
	}

	// oversized data: preview cut on a UTF-8 boundary, full data in a blob
	big := get("msg:msg_3:0")
	var d struct {
		Update struct {
			Content struct{ Text string } `json:"content"`
		} `json:"update"`
		Truncated *contract.Truncation `json:"truncated"`
	}
	if err := json.Unmarshal(big.Data, &d); err != nil {
		t.Fatal(err)
	}
	if d.Truncated == nil || d.Truncated.Ref.ContentType != "application/json" || len(d.Update.Content.Text) > contract.EventTextPreviewBytes ||
		!strings.HasPrefix(huge, d.Update.Content.Text) || len(d.Update.Content.Text) < contract.EventTextPreviewBytes-1 {
		t.Fatalf("truncated event: %d text bytes, %+v", len(d.Update.Content.Text), d.Truncated)
	}
	full, ok := w.storage.Blob(d.Truncated.Ref.SHA256)
	if !ok || int64(len(full)) != d.Truncated.OriginalBytes || !strings.Contains(string(full), huge) {
		t.Fatal("full data blob missing or wrong")
	}
}

// Without sessions of our own (config.md §3) the conversation is kept as ever, and nothing is made of it for a page: no
// event, no picture and no long text of one, and no question for what the hub has.
func TestNoEventsWithoutSessions(t *testing.T) {
	w := newWorld()
	asked := &askedKeys{EventSink: w.events}
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.BackgroundOnly, d.Events = true, asked })
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	picture := []byte("\x89PNG fake image bytes")
	want, err := os.ReadFile(lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, []map[string]any{text("look at this"),
		{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": base64.StdEncoding.EncodeToString(picture)}}}),
		reply(t, "a1", "msg_1", lap.space, 2, text(strings.Repeat("a long answer ", 40000)))))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lap.s.FlushSession(t.Context(), sid, 1); err != nil {
		t.Fatal(err)
	}
	if evs := w.events.Stored(sid); len(evs) != 0 || asked.n.Load() != 0 {
		t.Errorf("%d events, and the hub was asked %d times for its keys", len(evs), asked.n.Load())
	}
	sum := sha256.Sum256(picture)
	if _, ok := w.storage.Blob(hex.EncodeToString(sum[:])); ok {
		t.Error("the picture was uploaded by itself")
	}

	// The conversation is there: a second computer gets it whole.
	other := w.device(t, contract.DeviceLaptop, machineID, "Mac mini", "dev/app", func(d *contract.AgentDeps) { d.BackgroundOnly = true })
	other.run(t)
	got, err := os.ReadFile(other.transcriptPath())
	if err != nil || strings.ReplaceAll(string(got), inJSON(other.home), inJSON(lap.home)) != string(want) {
		t.Errorf("the second computer has %d bytes of %d, %v", len(got), len(want), err)
	}
}

// askedKeys counts the questions for the keys of the events that the hub has.
type askedKeys struct {
	contract.EventSink
	n atomic.Int32
}

func (a *askedKeys) KnownKeys(ctx context.Context, sid string) (map[string]contract.EventKeyInfo, error) {
	a.n.Add(1)
	return a.EventSink.KnownKeys(ctx, sid)
}
