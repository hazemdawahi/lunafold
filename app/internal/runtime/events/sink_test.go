package events

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"runtime"
	"slices"
	"strconv"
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

// The lease ends while the event waits for the connection: it does not go out once the connection is back.
func TestNothingGoesOutAfterAFence(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	r.SetState(contract.ConnDisconnected)
	lm := leases.New(leases.Config{Router: r})
	lm.Grant(contract.Lease{SessionID: "s1", Epoch: 1})
	s := New(Config{Router: r, Leases: lm})
	done := make(chan error, 1)
	go func() {
		_, err := s.Canonical(context.Background(), "s1", 1, []contract.CanonicalEventInput{msgEvent(t, "a", "x")})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	lm.Fence("s1")
	r.SetState(contract.ConnReady)
	if err := <-done; !contract.IsCode(err, contract.CodeNotLeaseHolder) || len(testrouter.OfType[*contract.SessionEventsMsg](r)) != 0 {
		t.Fatalf("%v, sent %d", err, len(r.Sent()))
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
	for _, sum := range []string{d.Truncated.Ref.SHA256, contract.SHA256Hex([]byte("PNGDATA"))} {
		if now, _ := st.UploadedNow(sum); !now {
			t.Fatal("a part of a conversation went as something that can wait (state.md §2.5)")
		}
	}
	noStore := New(Config{Router: r})
	if _, err := noStore.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{ev}); !contract.IsCode(err, contract.CodeTooLarge) {
		t.Fatalf("no storage: %v", err)
	}
}

// A router without room takes neither a picture nor a full text. The event goes out all the same: it may be
// the agent's question. Any other refusal still fails it.
func TestAnEventNeedsNoRoom(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	st := fakes.NewStorage("dev_1", "mac", time.Now)
	s := New(Config{Router: r, Storage: st})
	evs := []contract.CanonicalEventInput{msgEvent(t, "msg:big", strings.Repeat("x", 400_000))}
	for i, code := range []contract.ErrorCode{contract.CodeInsufficientStorage, contract.CodePlatformQuotaExceeded} {
		st.FailNext("PutBlobs", contract.NewError(code, "no room"))
		if _, err := s.Canonical(context.Background(), "s", 1, evs); err != nil {
			t.Fatalf("%s: %v", code, err)
		}
		if sent := testrouter.OfType[*contract.SessionEventsMsg](r)[i].Events[0]; !strings.Contains(string(sent.Data), `"truncated"`) {
			t.Fatalf("%s: %d bytes sent", code, len(sent.Data))
		}
	}
	st.FailNext("PutBlobs", contract.NewError(contract.CodeUnavailable, "away"))
	if _, err := s.Canonical(context.Background(), "s", 1, evs); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("a router that is away: %v", err)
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

// Every agent names a file in its own key of a tool's input, and a call without a location is known by it.
func TestNeverSyncedKeysOfEveryAgent(t *testing.T) {
	red := NewRedactor("/Users/me", []contract.LocalSpace{{SpaceID: "spc_1", Path: "/Users/me/work"}})
	keys := []string{"filePath"}
	for _, p := range contract.AgentProfiles() {
		keys = append(keys, p.ToolPathKeys...)
	}
	for _, k := range keys {
		for p, want := range map[string]bool{"/Users/me/work/.env": true, "/Users/me/work/main.go": false} {
			raw, _ := json.Marshal(map[string]any{k: p})
			if got := red.namesNeverSynced(map[string]json.RawMessage{"rawInput": raw}); got != want {
				t.Errorf("%s %s: %v", k, p, got)
			}
		}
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

// stream.md §8.6 (D-144): a live update dropped on the device is counted by reason, and the debug
// log names the reason and the count at the 1st, 10th, 100th... drop: never the update's content.
func TestEphemeralDropsAreCountedWithoutContent(t *testing.T) {
	r := testrouter.New()
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	lm := leases.New(leases.Config{Router: r, Clock: clock})
	lm.Grant(contract.Lease{SessionID: "s", Epoch: 1})
	var logged strings.Builder
	s := New(Config{Router: r, Leases: lm, Clock: clock, Logger: slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	chunk := func(text string) contract.EphemeralEvent {
		u, _ := json.Marshal(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "m1", "content": map[string]any{"type": "text", "text": text}})
		return contract.EphemeralEvent{TS: 1, Update: u}
	}
	if len(s.EphemeralDrops()) != 0 {
		t.Fatalf("drops before any: %v", s.EphemeralDrops())
	}
	r.SetState(contract.ConnDisconnected)
	for i := 0; i < 12; i++ {
		s.Ephemeral("s", 1, []contract.EphemeralEvent{chunk("secret words of the reply")})
	}
	r.SetState(contract.ConnReady)
	lm.SuspendAll()
	s.Ephemeral("s", 1, []contract.EphemeralEvent{chunk("secret words of the reply"), chunk("more")})
	got := s.EphemeralDrops()
	if got[DropRouterNotReady] != 12 || got[DropLeaseSuspended] != 2 || len(got) != 2 {
		t.Fatalf("drops %v", got)
	}
	out := logged.String()
	if n := strings.Count(out, "live updates dropped"); n != 3 {
		t.Fatalf("%d log lines, want 3 (router_not_ready at 1 and 10, lease_suspended at 2): %s", n, out)
	}
	for _, want := range []string{"reason=router_not_ready count=1 ", "reason=router_not_ready count=10 ", "reason=lease_suspended count=2 ", "sessionId=s"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log misses %q: %s", want, out)
		}
	}
	if strings.Contains(out, "secret") {
		t.Fatalf("the log carries the update's text: %s", out)
	}
}

// stream.md §8.6 (D-145): live text of a terminal's Claude carries the hook's message id, which a
// viewer cannot match with the transcript. When the canonical agent_message_chunk with that text
// goes out, the sink first sends terminal_message_end naming the canonical message, and it sends
// no later chunk of that live message.
func TestTerminalLiveTextEndsWithItsCanonicalMessage(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	lm := leases.New(leases.Config{Router: r, Clock: clock})
	lm.Grant(contract.Lease{SessionID: "s", Epoch: 1})
	s := New(Config{Router: r, Leases: lm, Clock: clock})
	chunk := func(id, text string) contract.EphemeralEvent {
		u, _ := json.Marshal(contract.TerminalLiveUpdate{SessionUpdate: contract.TerminalMessageChunk, MessageID: id, Content: &contract.TerminalText{Type: "text", Text: text}})
		return contract.EphemeralEvent{TS: 1, Update: u}
	}
	canonical := func(key, messageID, text string) contract.CanonicalEventInput {
		u, _ := json.Marshal(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": messageID, "content": map[string]any{"type": "text", "text": text}})
		ev, err := contract.NewEvent(key, 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	s.Ephemeral("s", 1, []contract.EphemeralEvent{chunk("d1", "Here is the plan:\n"), chunk("d1", "1. read the code\n")})
	s.Ephemeral("s", 1, []contract.EphemeralEvent{chunk("d2", "Done")})
	// A canonical message with other text ends no live message.
	if _, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{canonical("msg:msg_0:0", "msg_0", "An older message")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Canonical(context.Background(), "s", 1, []contract.CanonicalEventInput{canonical("msg:msg_1:0", "msg_1", "Here is the plan:\n1. read the code\n2. fix it")}); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	var ends []contract.TerminalLiveUpdate
	for _, m := range r.Sent() {
		switch m := m.(type) {
		case *contract.SessionEventsMsg:
			kinds = append(kinds, "canonical "+m.Events[0].EventKey)
		case *contract.SessionEphemeralMsg:
			for _, ev := range m.Events {
				var u contract.TerminalLiveUpdate
				_ = json.Unmarshal(ev.Update, &u)
				kinds = append(kinds, u.SessionUpdate+" "+u.MessageID)
				if u.SessionUpdate == contract.TerminalMessageEnd {
					ends = append(ends, u)
				}
			}
		}
	}
	want := []string{"canonical msg:msg_0:0", "terminal_message_chunk d1", "terminal_message_chunk d2", "terminal_message_end d1", "canonical msg:msg_1:0"}
	if !slices.Equal(kinds, want) {
		t.Fatalf("sent %v, want %v (the end goes out ahead of its canonical message)", kinds, want)
	}
	if len(ends) != 1 || ends[0].CanonicalMessageID != "msg_1" {
		t.Fatalf("ends %+v", ends)
	}
	// The terminal lags behind the transcript: lines of the ended message that are shown later are not sent.
	before := len(r.Sent())
	s.Ephemeral("s", 1, []contract.EphemeralEvent{chunk("d1", "2. fix it"), chunk("d2", ".")})
	s.Flush()
	sent := r.Sent()[before:]
	if len(sent) != 1 {
		t.Fatalf("%d frames, want one", len(sent))
	}
	late := sent[0].(*contract.SessionEphemeralMsg)
	if len(late.Events) != 1 || !strings.Contains(string(late.Events[0].Update), `"messageId":"d2"`) {
		t.Fatalf("late events %s", late.Events[0].Update)
	}
}

// The live terminal text is kept for the sessions that showed text last, termSessionsMax of them:
// nothing tells the sink that a terminal session is over, so without a bound the text of messages
// no canonical event ended would pile up for as long as the daemon runs.
func TestTerminalLiveTextIsKeptForTheLatestSessionsOnly(t *testing.T) {
	r := testrouter.New()
	r.SetRespond(seqResponder())
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	s := New(Config{Router: r, Clock: clock})
	chunk := func(text string) contract.EphemeralEvent {
		u, _ := json.Marshal(contract.TerminalLiveUpdate{SessionUpdate: contract.TerminalMessageChunk, MessageID: "d1", Content: &contract.TerminalText{Type: "text", Text: text}})
		return contract.EphemeralEvent{TS: 1, Update: u}
	}
	ends := func(sid string) int {
		u, _ := json.Marshal(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "msg_1", "content": map[string]any{"type": "text", "text": "Only line"}})
		ev, err := contract.NewEvent("msg:msg_1:0", 1, &contract.AcpUpdateData{Update: u, Source: "transcript"})
		if err != nil {
			t.Fatal(err)
		}
		before := len(r.Sent())
		if _, err := s.Canonical(context.Background(), sid, 1, []contract.CanonicalEventInput{ev}); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range r.Sent()[before:] {
			if eph, ok := m.(*contract.SessionEphemeralMsg); ok && eph.SessionID == sid {
				for _, e := range eph.Events {
					if strings.Contains(string(e.Update), contract.TerminalMessageEnd) {
						n++
					}
				}
			}
		}
		return n
	}
	sid := func(i int) string { return "s" + strconv.Itoa(i) }
	for i := 0; i <= termSessionsMax; i++ {
		s.Ephemeral(sid(i), 1, []contract.EphemeralEvent{chunk("Only line\n")})
	}
	// s1 shows more text: it is not the one that goes when another session comes.
	s.Ephemeral(sid(1), 1, []contract.EphemeralEvent{chunk("and more\n")})
	s.Ephemeral(sid(termSessionsMax+1), 1, []contract.EphemeralEvent{chunk("Only line\n")})
	if n := ends(sid(0)); n != 0 {
		t.Fatalf("the oldest session's live text was kept: %d ends", n)
	}
	if n := ends(sid(2)); n != 0 {
		t.Fatalf("the session that showed text longest ago was kept: %d ends", n)
	}
	for _, i := range []int{1, 3, termSessionsMax + 1} {
		if n := ends(sid(i)); n != 1 {
			t.Fatalf("session %d: %d ends, want 1", i, n)
		}
	}
}
