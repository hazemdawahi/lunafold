package events

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/leases"
)

func seqResponder() func(msg contract.Message) (any, error) {
	var mu sync.Mutex
	next := int64(0)
	return func(msg contract.Message) (any, error) {
		m, ok := msg.(*contract.SessionEventsMsg)
		if !ok {
			return nil, nil
		}
		mu.Lock()
		defer mu.Unlock()
		var out contract.SessionEventsResult
		for range m.Events {
			next++
			out.Seqs = append(out.Seqs, next)
		}
		out.LastSeq = next
		return out, nil
	}
}

func msgEvent(t *testing.T, key, text string) contract.CanonicalEventInput {
	t.Helper()
	u, _ := json.Marshal(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}})
	ev, err := contract.NewEvent(key, 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestCanonicalPagesOf200InOrder(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	s := New(Config{Router: r})
	var evs []contract.CanonicalEventInput
	for i := 0; i < 450; i++ {
		evs = append(evs, msgEvent(t, "msg:"+string(rune('a'+i%26))+strings.Repeat("x", i%7), "hi"))
	}
	seqs, err := s.Canonical(context.Background(), "s1", 2, evs)
	if err != nil || len(seqs) != 450 || seqs[449] != 450 {
		t.Fatalf("%d seqs, err %v", len(seqs), err)
	}
	pages := testrouter.OfType[*contract.SessionEventsMsg](r)
	if len(pages) != 3 || len(pages[0].Events) != 200 || len(pages[2].Events) != 50 || pages[0].Epoch != 2 {
		t.Fatalf("pages %d", len(pages))
	}
	if pages[0].Events[0].ContentHash != evs[0].ContentHash {
		t.Fatal("unchanged events must keep their hash")
	}
}

func TestCanonicalFrameSizeSplit(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	s := New(Config{Router: r})
	var evs []contract.CanonicalEventInput
	for i := 0; i < 10; i++ {
		evs = append(evs, msgEvent(t, "k"+string(rune('0'+i)), strings.Repeat("y", 200_000)))
	}
	if _, err := s.Canonical(context.Background(), "s", 1, evs); err != nil {
		t.Fatal(err)
	}
	for _, p := range testrouter.OfType[*contract.SessionEventsMsg](r) {
		data, _ := contract.EncodeMessage(p, "x", 1)
		if len(data) > contract.WsMessageMaxBytes {
			t.Fatalf("frame %d bytes", len(data))
		}
	}
}

func TestCanonicalWaitsWhileSuspendedAndResendsAfterReconnect(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	lm := leases.New(leases.Config{Router: r})
	lm.Grant(contract.Lease{SessionID: "s1", Epoch: 1})
	lm.SuspendAll()
	s := New(Config{Router: r, Leases: lm})
	done := make(chan error, 1)
	go func() {
		_, err := s.Canonical(context.Background(), "s1", 1, []contract.CanonicalEventInput{msgEvent(t, "a", "x")})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if len(r.Sent()) != 0 {
		t.Fatal("sent while suspended")
	}
	r.SetState(contract.ConnDisconnected)
	lm.Reconcile([]contract.Lease{{SessionID: "s1", Epoch: 1}}, 0)
	time.Sleep(50 * time.Millisecond)
	if len(r.Sent()) != 0 {
		t.Fatal("sent while offline")
	}
	r.SetState(contract.ConnReady)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Lost while suspended: the buffered events are dropped with an error.
	lm.Grant(contract.Lease{SessionID: "s2", Epoch: 1})
	lm.SuspendAll()
	go func() {
		_, err := s.Canonical(context.Background(), "s2", 1, []contract.CanonicalEventInput{msgEvent(t, "a", "x")})
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	lm.Reconcile(nil, 0)
	if err := <-done; !contract.IsCode(err, contract.CodeNotLeaseHolder) {
		t.Fatalf("lost: %v", err)
	}
	lm.Grant(contract.Lease{SessionID: "s3", Epoch: 1})
	lm.Fence("s3")
	if _, err := s.Canonical(context.Background(), "s3", 1, []contract.CanonicalEventInput{msgEvent(t, "a", "x")}); !contract.IsCode(err, contract.CodeNotLeaseHolder) {
		t.Fatalf("fenced: %v", err)
	}
}

func TestStaleEpochReturned(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(func(msg contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeStaleEpoch, "old").WithDetails(map[string]any{"sessionId": "s", "currentEpoch": 5})
	})
	s := New(Config{Router: r})
	_, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{msgEvent(t, "a", "x")})
	if !contract.IsCode(err, contract.CodeStaleEpoch) {
		t.Fatalf("err %v", err)
	}
	if err := s.State(context.Background(), contract.SessionStateMsg{SessionID: "s", Epoch: 1, State: "idle"}); !contract.IsCode(err, contract.CodeStaleEpoch) {
		t.Fatalf("state err %v", err)
	}
}

func TestPromptIDFillIn(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	s := New(Config{Router: r})
	s.SetTurnPrompt("s", "prm_1", "do the thing")
	u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "do the thing"}})
	ev, _ := contract.NewEvent("msg:u1", 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
	other := msgEvent(t, "msg:a1", "do the thing")
	if _, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{ev, other}); err != nil {
		t.Fatal(err)
	}
	sent := testrouter.OfType[*contract.SessionEventsMsg](r)[0].Events
	var d contract.AcpUpdateData
	_ = json.Unmarshal(sent[0].Data, &d)
	if d.PromptID == nil || *d.PromptID != "prm_1" || sent[0].ContentHash != contract.SHA256Hex(sent[0].Data) || sent[0].ContentHash == ev.ContentHash {
		t.Fatalf("prompt id %v hash", d.PromptID)
	}
	if sent[1].ContentHash != other.ContentHash {
		t.Fatal("agent message changed")
	}
}

// The tailer reads a prompt's record after its turn ended and after the next prompt was delivered;
// each copy still gets its own prompt's id, once.
func TestPromptIDFillAfterTheTurn(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	s := New(Config{Router: r})
	s.SetTurnPrompt("s", "prm_1", "first")
	s.SetTurnPrompt("s", "prm_2", "second")
	user := func(key, text string) contract.CanonicalEventInput {
		u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": text}})
		ev, _ := contract.NewEvent(key, 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
		return ev
	}
	if _, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{user("msg:u1:0", "first"), user("msg:u2:0", "second"), user("msg:u3:0", "first")}); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range testrouter.OfType[*contract.SessionEventsMsg](r)[0].Events {
		var d contract.AcpUpdateData
		_ = json.Unmarshal(ev.Data, &d)
		id := "<nil>"
		if d.PromptID != nil {
			id = *d.PromptID
		}
		got = append(got, id)
	}
	if want := []string{"prm_1", "prm_2", "<nil>"}; !slices.Equal(got, want) {
		t.Fatalf("prompt ids %v, want %v", got, want)
	}
}

func TestOffloadOverCapAndImages(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	st := fakes.NewStorage("dev_1", "mac", time.Now)
	s := New(Config{Router: r, Storage: st})
	big := strings.Repeat("é", 200_000) // 400 KB of 2-byte runes
	ev := msgEvent(t, "msg:big", big)
	if _, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{ev}); err != nil {
		t.Fatal(err)
	}
	sent := testrouter.OfType[*contract.SessionEventsMsg](r)[0].Events[0]
	if len(sent.Data) > contract.EventPayloadMaxBytes || sent.ContentHash != contract.SHA256Hex(sent.Data) {
		t.Fatalf("data %d bytes", len(sent.Data))
	}
	var d struct {
		Update struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"update"`
		Truncated *contract.Truncation `json:"truncated"`
	}
	if err := json.Unmarshal(sent.Data, &d); err != nil || d.Truncated == nil {
		t.Fatalf("truncated missing: %v", err)
	}
	if len(d.Update.Content.Text) > contract.EventTextPreviewBytes || !strings.HasPrefix(big, d.Update.Content.Text) {
		t.Fatal("cut not on a rune boundary or too long")
	}
	full, ok := st.Blob(d.Truncated.Ref.SHA256)
	if !ok || string(full) != string(ev.Data) || d.Truncated.OriginalBytes != int64(len(ev.Data)) {
		t.Fatal("blob does not hold the original data")
	}

	img := base64.StdEncoding.EncodeToString([]byte("PNGDATA"))
	u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "image", "mimeType": "image/png", "data": img}})
	iev, _ := contract.NewEvent("msg:img", 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
	if _, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{iev}); err != nil {
		t.Fatal(err)
	}
	isent := testrouter.OfType[*contract.SessionEventsMsg](r)[1].Events[0]
	if !strings.Contains(string(isent.Data), `"uri":"lunafold-blob:`+contract.SHA256Hex([]byte("PNGDATA"))+`"`) || strings.Contains(string(isent.Data), img) {
		t.Fatalf("image not offloaded: %s", isent.Data)
	}
	if b, ok := st.Blob(contract.SHA256Hex([]byte("PNGDATA"))); !ok || string(b) != "PNGDATA" {
		t.Fatal("image blob missing")
	}
	noStore := New(Config{Router: r})
	if _, err := noStore.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{ev}); !contract.IsCode(err, contract.CodeTooLarge) {
		t.Fatalf("no storage: %v", err)
	}
}

// S4: a Mac's disk opens ".ENV" and "credentialſ.json" as ".env" and "credentials.json", so tool
// calls naming them are redacted there; on other systems they are other files.
func TestNeverSyncedRedactionFoldsOnMac(t *testing.T) {
	red := NewRedactor("/Users/me", []contract.LocalSpace{{SpaceID: "spc_1", Path: "/Users/me/work"}})
	for _, p := range []string{"/Users/me/work/.ENV", "/Users/me/work/credential\U0000017f.json", "/Users/me/.SSH/config"} {
		if got := red.NeverSynced(p); got != (runtime.GOOS == "darwin") {
			t.Errorf("NeverSynced(%+q) = %v on %s", p, got, runtime.GOOS)
		}
	}
}

func TestNeverSyncedToolCallRedaction(t *testing.T) {
	red := NewRedactor("/Users/me", []contract.LocalSpace{{SpaceID: "spc_1", Path: "/Users/me/work", NeverSyncOverrides: []string{"config/.env.example"}}})
	if !red.NeverSynced("/Users/me/work/.env") || red.NeverSynced("/Users/me/work/main.go") {
		t.Fatal("space rules")
	}
	if !red.NeverSynced("/Users/me/.ssh/id_ed25519") {
		t.Fatal("home rules")
	}
	r := testrouter.New()
	r.SetRespond(seqResponder())
	s := New(Config{Router: r, Redact: red})
	tc := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Read .env", "kind": "read",
		"rawInput": map[string]any{"file_path": "/Users/me/work/.env"}, "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "SECRET=1"}}},
		"locations": []any{map[string]any{"path": "/Users/me/work/.env"}}}
	u, _ := json.Marshal(tc)
	ev, _ := contract.NewEvent("tool:t1", 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
	if _, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{ev}); err != nil {
		t.Fatal(err)
	}
	sent := testrouter.OfType[*contract.SessionEventsMsg](r)[0].Events[0]
	if strings.Contains(string(sent.Data), "SECRET") || !strings.Contains(string(sent.Data), NeverSyncedText) || sent.ContentHash != contract.SHA256Hex(sent.Data) {
		t.Fatalf("not redacted: %s", sent.Data)
	}
	perm, _ := contract.NewEvent("perm:per_1", 1, &contract.PermissionRequestedData{RequestID: "per_1", ToolCall: u, Source: "acp"})
	if _, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{perm}); err != nil {
		t.Fatal(err)
	}
	if p := testrouter.OfType[*contract.SessionEventsMsg](r)[1].Events[0]; strings.Contains(string(p.Data), "SECRET") {
		t.Fatal("permission tool call not redacted")
	}
	// Ephemeral copies are redacted too.
	s.Ephemeral("s", 1, []contract.EphemeralEvent{{TS: 1, Update: u}})
	s.Flush()
	eph := testrouter.OfType[*contract.SessionEphemeralMsg](r)
	if len(eph) != 1 || strings.Contains(string(eph[0].Events[0].Update), "SECRET") {
		t.Fatal("ephemeral not redacted")
	}
	s2 := New(Config{Router: r, Redact: &Redactor{Text: func(s string) string { return strings.ReplaceAll(s, "lfd_FAKE", "[redacted:device_token]") }}})
	if _, err := s2.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{msgEvent(t, "m", "token lfd_FAKE here")}); err != nil {
		t.Fatal(err)
	}
	if p := testrouter.OfType[*contract.SessionEventsMsg](r)[2].Events[0]; strings.Contains(string(p.Data), "lfd_FAKE") {
		t.Fatal("text redaction missing")
	}
}

// Ephemeral frames stay within wsMessageMaxBytes: a batch is cut by size (the rest goes next
// tick, n without gaps) and an update too large for any frame is dropped. Text redaction (SEC-2)
// applies to ephemeral copies too.
func TestEphemeralFrameBoundAndTextRedaction(t *testing.T) {
	r := testrouter.New()
	s := New(Config{Router: r, Redact: &Redactor{Text: func(v string) string { return strings.ReplaceAll(v, "ghp_FAKE", "[redacted:github_token]") }}})
	tool := func(id string, size int) contract.EphemeralEvent {
		u, _ := json.Marshal(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": "Write", "rawInput": map[string]any{"content": strings.Repeat("z", size)}})
		return contract.EphemeralEvent{TS: 1, Update: u}
	}
	s.Ephemeral("s", 1, []contract.EphemeralEvent{tool("t1", 400_000), tool("huge", 2*contract.WsMessageMaxBytes), tool("t2", 400_000), tool("t3", 400_000)})
	for i := 0; i < 3; i++ {
		s.Flush()
	}
	msgs := testrouter.OfType[*contract.SessionEphemeralMsg](r)
	var ids []string
	var ns []int64
	for _, m := range msgs {
		data, _ := contract.EncodeMessage(m, "", 1)
		if len(data) > contract.WsMessageMaxBytes {
			t.Fatalf("frame of %d bytes", len(data))
		}
		for _, ev := range m.Events {
			var u struct {
				ToolCallID string `json:"toolCallId"`
			}
			_ = json.Unmarshal(ev.Update, &u)
			ids = append(ids, u.ToolCallID)
			ns = append(ns, ev.N)
		}
	}
	if len(msgs) != 2 || strings.Join(ids, ",") != "t1,t2,t3" || len(ns) != 3 || ns[0] != 1 || ns[1] != 2 || ns[2] != 3 {
		t.Fatalf("%d frames, ids %v, n %v", len(msgs), ids, ns)
	}
	chunk, _ := json.Marshal(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "m1", "content": map[string]any{"type": "text", "text": "token ghp_FAKE"}})
	s.Ephemeral("s", 1, []contract.EphemeralEvent{{TS: 2, Update: chunk}})
	s.Flush()
	msgs = testrouter.OfType[*contract.SessionEphemeralMsg](r)
	if u := string(msgs[len(msgs)-1].Events[0].Update); strings.Contains(u, "ghp_FAKE") || !strings.Contains(u, "[redacted:github_token]") {
		t.Fatalf("ephemeral text not redacted: %s", u)
	}
	// The prompt id still fills in when the prompt text itself was redacted.
	r.SetRespond(seqResponder())
	s.SetTurnPrompt("s", "prm_1", "use ghp_FAKE")
	u, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "use [redacted:github_token]"}})
	ev, _ := contract.NewEvent("msg:u1", 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
	if _, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{ev}); err != nil {
		t.Fatal(err)
	}
	var d contract.AcpUpdateData
	_ = json.Unmarshal(testrouter.OfType[*contract.SessionEventsMsg](r)[0].Events[0].Data, &d)
	if d.PromptID == nil || *d.PromptID != "prm_1" {
		t.Fatal("prompt id not filled for a redacted prompt")
	}
}

func TestEphemeralCoalescingCountersAndDrops(t *testing.T) {
	r := testrouter.New()
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	lm := leases.New(leases.Config{Router: r, Clock: clock})
	lm.Grant(contract.Lease{SessionID: "s", Epoch: 1})
	s := New(Config{Router: r, Leases: lm, Clock: clock})
	chunk := func(id, text string) contract.EphemeralEvent {
		u, _ := json.Marshal(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": id, "content": map[string]any{"type": "text", "text": text}})
		return contract.EphemeralEvent{TS: 1, Update: u}
	}
	user, _ := json.Marshal(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "x"}})
	s.Ephemeral("s", 1, []contract.EphemeralEvent{chunk("m1", "a"), chunk("m1", "b"), {TS: 1, Update: user}, chunk("m2", "c")})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	time.Sleep(10 * time.Millisecond)
	clock.Advance(100 * time.Millisecond)
	if !r.WaitFor(2*time.Second, func(ms []contract.Message) bool { return len(ms) == 1 }) {
		t.Fatal("no flush")
	}
	m := testrouter.OfType[*contract.SessionEphemeralMsg](r)[0]
	if len(m.Events) != 2 || m.Events[0].N != 1 || m.Events[1].N != 2 || !strings.Contains(string(m.Events[0].Update), `"text":"ab"`) {
		t.Fatalf("coalesced %+v", m.Events)
	}
	s.Ephemeral("s", 1, []contract.EphemeralEvent{chunk("m3", "d")})
	s.Flush()
	if m := testrouter.OfType[*contract.SessionEphemeralMsg](r)[1]; m.Events[0].N != 3 {
		t.Fatalf("n %d", m.Events[0].N)
	}
	r.SetState(contract.ConnDisconnected)
	s.Ephemeral("s", 1, []contract.EphemeralEvent{chunk("m4", "e")})
	r.SetState(contract.ConnReady)
	s.Flush()
	if len(testrouter.OfType[*contract.SessionEphemeralMsg](r)) != 2 {
		t.Fatal("offline events must be dropped")
	}
	s.Ephemeral("s", 1, []contract.EphemeralEvent{chunk("m5", "f")})
	s.Flush()
	if m := testrouter.OfType[*contract.SessionEphemeralMsg](r)[2]; m.Events[0].N != 1 {
		t.Fatalf("n after reconnect %d", m.Events[0].N)
	}
	lm.SuspendAll()
	s.Ephemeral("s", 1, []contract.EphemeralEvent{chunk("m6", "g")})
	s.Flush()
	if len(testrouter.OfType[*contract.SessionEphemeralMsg](r)) != 3 {
		t.Fatal("suspended events must be dropped")
	}
}
