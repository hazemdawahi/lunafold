package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// toolResults are the texts of the completed or failed tool_call_update of each tool call, by title.
func toolResults(c *client) map[string]string {
	titles := map[string]string{}
	out := map[string]string{}
	for _, u := range c.allUpdates() {
		id, _ := u["toolCallId"].(string)
		switch u["sessionUpdate"] {
		case "tool_call":
			titles[id], _ = u["title"].(string)
		case "tool_call_update":
			items, _ := u["content"].([]any)
			for _, it := range items {
				inner, _ := it.(map[string]any)["content"].(map[string]any)
				text, _ := inner["text"].(string)
				out[titles[id]] = u["status"].(string) + ":" + text
			}
		}
	}
	return out
}

// lastContext parses the "context {...}" message the agent said last.
func lastContext(t *testing.T, path string) []contextRecord {
	t.Helper()
	var text string
	for _, r := range records(t, path) {
		msg, _ := r["message"].(map[string]any)
		if r["type"] != "assistant" || msg == nil {
			continue
		}
		for _, b := range msg["content"].([]any) {
			if s, _ := b.(map[string]any)["text"].(string); strings.HasPrefix(s, "context ") {
				text = s
			}
		}
	}
	var out struct{ Chain []contextRecord }
	if err := json.Unmarshal([]byte(strings.TrimPrefix(text, "context ")), &out); err != nil {
		t.Fatalf("no context message (%q): %v", text, err)
	}
	return out.Chain
}

func chainTexts(chain []contextRecord) []string {
	out := make([]string, 0, len(chain))
	for _, r := range chain {
		switch {
		case r.Boundary:
			out = append(out, "boundary")
		case r.CompactSummary:
			out = append(out, "summary")
		default:
			out = append(out, r.Type+":"+r.Text)
		}
	}
	return out
}

func TestReadAndList(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	sid := c.newSession(e.cwd)
	if stop := c.prompt(sid, "fake:write notes/a.md hello there", "fake:read notes/a.md", "fake:read notes/none.md",
		"fake:ls notes", "fake:read ../outside.md"); stop != "end_turn" {
		t.Fatalf("stop = %s", stop)
	}
	got := toolResults(c)
	want := map[string]string{
		"Read " + filepath.Join(e.cwd, "notes", "a.md"):    "completed:hello there",
		"Read " + filepath.Join(e.cwd, "notes", "none.md"): "failed:File does not exist.",
		"ls -1A notes": "completed:a.md",
		"Read " + filepath.Join(e.cwd, "..", "outside.md"): "failed:path is outside the working directory",
	}
	for title, w := range want {
		if got[title] != w {
			t.Fatalf("%s = %q, want %q (all: %v)", title, got[title], w, got)
		}
	}
}

func TestContextStartsAtTheLastCompaction(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	sid := c.newSession(e.cwd)
	c.prompt(sid, "fake:echo before")
	c.prompt(sid, "fake:compact")
	c.prompt(sid, "fake:echo after")
	c.prompt(sid, "fake:context")
	want := []string{"boundary", "summary", "assistant:Done.", "user:fake:echo after", "assistant:after", "user:fake:context"}
	if got := chainTexts(lastContext(t, e.transcript(sid))); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("context = %v, want %v", got, want)
	}

	// Without a compaction the context is the whole conversation.
	sid2 := c.newSession(e.cwd)
	c.prompt(sid2, "fake:echo one")
	c.prompt(sid2, "fake:context")
	want2 := []string{"user:fake:echo one", "assistant:one", "user:fake:context"}
	if got := chainTexts(lastContext(t, e.transcript(sid2))); strings.Join(got, "|") != strings.Join(want2, "|") {
		t.Fatalf("context = %v, want %v", got, want2)
	}

	// A resumed session (another process) has the same context plus the new prompt.
	c2 := e.start(t)
	c2.mustCall("initialize", map[string]any{"protocolVersion": 1})
	c2.mustCall("session/resume", map[string]any{"sessionId": sid, "cwd": e.cwd, "mcpServers": []any{}})
	c2.prompt(sid, "fake:context")
	resumed := chainTexts(lastContext(t, e.transcript(sid)))
	want3 := append(append([]string{}, want...), "assistant:context", "user:fake:context")
	for i := range resumed {
		if i < len(want3) && strings.HasPrefix(resumed[i], "assistant:context ") {
			resumed[i] = "assistant:context"
		}
	}
	if strings.Join(resumed, "|") != strings.Join(want3, "|") {
		t.Fatalf("resumed context = %v, want %v", resumed, want3)
	}
}

func TestCompactionCutBeforeItsSummary(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	sid := c.newSession(e.cwd)
	ch := c.request("session/prompt", map[string]any{"sessionId": sid,
		"prompt": []map[string]any{{"type": "text", "text": "fake:echo started\nfake:compact 20000\nfake:echo never"}}})
	c.waitUpdate(t, func(u map[string]any) bool {
		return u["sessionUpdate"] == "compaction_update" && u["status"] == "in_progress"
	})
	path := e.transcript(sid)
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(readString(t, path), `"compact_boundary"`) {
		if time.Now().After(deadline) {
			t.Fatal("no compact_boundary record")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if strings.Contains(readString(t, path), `"isCompactSummary":true`) {
		t.Fatal("the summary was written before the delay")
	}
	c.send(rpcOut{JSONRPC: "2.0", Method: "session/cancel", Params: map[string]any{"sessionId": sid}})
	var res struct{ StopReason string }
	if err := json.Unmarshal(c.wait(ch).Result, &res); err != nil || res.StopReason != "cancelled" {
		t.Fatalf("cancel = %+v %v", res, err)
	}
	text := readString(t, path)
	if strings.Contains(text, `"isCompactSummary":true`) || strings.Contains(text, `"text":"never"`) {
		t.Fatalf("an abandoned compaction wrote its summary or went on:\n%s", text)
	}
	for _, u := range c.allUpdates() {
		if u["sessionUpdate"] == "compaction_update" && u["status"] == "completed" {
			t.Fatal("an abandoned compaction reported completed")
		}
	}

	// A short delay completes the compaction.
	c.prompt(sid, "fake:compact 50")
	if !strings.Contains(readString(t, path), `"isCompactSummary":true`) {
		t.Fatal("fake:compact 50 wrote no summary")
	}
}

func readString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
