package claude

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func keysOf(evs []contract.CanonicalEventInput) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.EventKey)
	}
	return out
}

func tail(t *testing.T, data string, cp contract.TailCheckpoint) contract.TailResult {
	t.Helper()
	r, err := TailTranscript(strings.NewReader(data), int64(len(data)), cp)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func update(t *testing.T, ev contract.CanonicalEventInput) map[string]any {
	t.Helper()
	var d contract.AcpUpdateData
	if err := json.Unmarshal(ev.Data, &d); err != nil {
		t.Fatal(err)
	}
	if d.Source != "transcript" {
		t.Fatalf("source %q", d.Source)
	}
	return mustJSON(t, d.Update)
}

func TestTailAppendKeepsKeysAndOrdinals(t *testing.T) {
	cwd := "/Users/sam/dev/app"
	l1 := userPrompt(t, "u1", cwd, "hello", 0)
	l2 := assistant(t, "a1", "msg_1", 1, nil, map[string]any{"type": "thinking", "thinking": "hmm"}, textBlk("hi"))
	l3 := assistant(t, "a2", "msg_1", 2, nil, toolUse("toolu_1", "Write", map[string]any{"file_path": cwd + "/a.go", "content": "package a"}))
	l4 := toolResult(t, "u2", "toolu_1", "ok", 3)
	l5 := assistant(t, "a3", "msg_1", 4, "end_turn", textBlk("done"))

	// a partial fourth line is not read
	first := tail(t, l1+l2+l3+l4[:10], contract.TailCheckpoint{})
	want := []string{"msg:u1:0", "msg:msg_1:0", "msg:msg_1:1", "tool:toolu_1"}
	if got := keysOf(first.Events); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("keys %v, want %v", got, want)
	}
	if first.Checkpoint.Offset != int64(len(l1+l2+l3)) || first.Rewritten {
		t.Fatalf("checkpoint %+v rewritten %v", first.Checkpoint, first.Rewritten)
	}
	u := update(t, first.Events[1])
	if u["sessionUpdate"] != "agent_thought_chunk" || u["messageId"] != "msg_1" {
		t.Fatalf("thought update %v", u)
	}
	tc := update(t, first.Events[3])
	if tc["sessionUpdate"] != "tool_call" || tc["kind"] != "edit" || tc["toolCallId"] != "toolu_1" {
		t.Fatalf("tool call %v", tc)
	}

	second := tail(t, l1+l2+l3+l4+l5, first.Checkpoint)
	want = []string{"tool:toolu_1:result", "msg:msg_1:2"}
	if got := keysOf(second.Events); strings.Join(got, ",") != strings.Join(want, ",") || second.Rewritten {
		t.Fatalf("keys %v rewritten %v, want %v", got, second.Rewritten, want)
	}
	// the whole file at once gives the same keys and payloads
	all := tail(t, l1+l2+l3+l4+l5, contract.TailCheckpoint{})
	joined := append(append([]contract.CanonicalEventInput(nil), first.Events...), second.Events...)
	if len(all.Events) != len(joined) {
		t.Fatalf("%d events, want %d", len(all.Events), len(joined))
	}
	for i := range joined {
		if all.Events[i].EventKey != joined[i].EventKey || all.Events[i].ContentHash != joined[i].ContentHash {
			t.Fatalf("event %d differs: %s vs %s", i, all.Events[i].EventKey, joined[i].EventKey)
		}
	}
}

func TestTailTruncatedAndRewritten(t *testing.T) {
	cwd := "/w"
	l1 := userPrompt(t, "u1", cwd, "one", 0)
	l2 := assistant(t, "a1", "msg_1", 1, "end_turn", textBlk("two"))
	l3 := userPrompt(t, "u3", cwd, "three", 2)
	full := tail(t, l1+l2+l3, contract.TailCheckpoint{})

	trunc := tail(t, l1, full.Checkpoint)
	if !trunc.Rewritten || strings.Join(keysOf(trunc.Events), ",") != "msg:u1:0" {
		t.Fatalf("truncated: rewritten %v keys %v", trunc.Rewritten, keysOf(trunc.Events))
	}
	// same length, different tail
	l3b := strings.Replace(l3, "three", "THREE", 1)
	rew := tail(t, l1+l2+l3b, full.Checkpoint)
	if !rew.Rewritten || len(rew.Events) != 3 {
		t.Fatalf("rewritten: %v %v", rew.Rewritten, keysOf(rew.Events))
	}
	if rew.Events[2].ContentHash == full.Events[2].ContentHash {
		t.Fatal("changed record kept its content hash")
	}
	// unchanged file: nothing new
	same := tail(t, l1+l2+l3, full.Checkpoint)
	if same.Rewritten || len(same.Events) != 0 || same.Checkpoint.Offset != full.Checkpoint.Offset {
		t.Fatalf("unchanged: %+v", same)
	}
	// corrupt state restarts from zero
	bad := full.Checkpoint
	bad.State = json.RawMessage(`{"o":`)
	if r := tail(t, l1+l2+l3, bad); len(r.Events) != 3 {
		t.Fatalf("bad state: %v", keysOf(r.Events))
	}
}

func TestTailRecordMapping(t *testing.T) {
	cwd := "/w"
	lines := []string{
		line(t, map[string]any{"type": "user", "uuid": "side", "isSidechain": true, "timestamp": ts(0),
			"message": map[string]any{"role": "user", "content": "sub"}}),
		line(t, map[string]any{"type": "user", "uuid": "meta", "isMeta": true, "timestamp": ts(0),
			"message": map[string]any{"role": "user", "content": "caveat"}}),
		userPrompt(t, "u1", cwd, "plan it", 1),
		assistant(t, "a1", "msg_1", 2, nil, toolUse("toolu_t", "TodoWrite", map[string]any{"todos": []map[string]any{
			{"content": "step", "status": "pending", "activeForm": "Doing step"}}})),
		line(t, map[string]any{"type": "user", "uuid": "int", "timestamp": ts(3),
			"message": map[string]any{"role": "user", "content": []map[string]any{textBlk("[Request interrupted by user]")}}}),
		line(t, map[string]any{"type": "system", "subtype": "compact_boundary", "uuid": "cb1", "timestamp": ts(4)}),
		line(t, map[string]any{"type": "user", "uuid": "sum", "isCompactSummary": true, "timestamp": ts(5),
			"message": map[string]any{"role": "user", "content": "summary text"}}),
		line(t, map[string]any{"type": "system", "subtype": "api_error", "uuid": "e1", "timestamp": ts(6),
			"error": map[string]any{"message": "overloaded"}}),
		line(t, map[string]any{"type": "ai-title", "aiTitle": "Fix the build", "sessionId": testSID}),
		line(t, map[string]any{"type": "custom-title", "customTitle": "Mine", "sessionId": testSID}),
		// A terminal's "mode" record says how it runs (normal, coordinator): no permission mode, so no event.
		line(t, map[string]any{"type": "mode", "mode": "normal", "sessionId": testSID}),
		line(t, map[string]any{"type": "permission-mode", "permissionMode": "plan", "sessionId": testSID}),
		"not json\n",
	}
	data := strings.Join(lines, "")
	r := tail(t, data, contract.TailCheckpoint{})
	titleKey := contract.TitleEventKey([]byte(strings.TrimSuffix(lines[8], "\n")))
	want := []string{"msg:u1:0", "tool:toolu_t", "plan:toolu_t", "sys:int", "compact:cb1",
		contract.CompactSummaryEventKey("cb1"), "sys:e1", titleKey,
		contract.TitleEventKey([]byte(strings.TrimSuffix(lines[9], "\n"))),
		contract.ModeEventKey([]byte(strings.TrimSuffix(lines[11], "\n")))}
	if got := keysOf(r.Events); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("keys\n got %v\nwant %v", got, want)
	}
	if m := update(t, r.Events[9]); m["sessionUpdate"] != "current_mode_update" || m["currentModeId"] != "plan" {
		t.Fatalf("mode %v", m)
	}
	plan := update(t, r.Events[2])
	if plan["sessionUpdate"] != "plan" {
		t.Fatalf("plan %v", plan)
	}
	if n := update(t, r.Events[3]); n["title"] != "Interrupted" {
		t.Fatalf("interrupt notice %v", n)
	}
	if n := update(t, r.Events[6]); n["severity"] != "error" || n["description"] != "overloaded" {
		t.Fatalf("api error notice %v", n)
	}
	if ti := update(t, r.Events[7]); ti["title"] != "Fix the build" {
		t.Fatalf("title %v", ti)
	}
	// records without a timestamp take the last one seen
	if r.Events[7].TS != r.Events[6].TS {
		t.Fatalf("title ts %d, want %d", r.Events[7].TS, r.Events[6].TS)
	}
}

// What only the terminal can answer still reads on a phone that rang for it: the question is the tool's title, the plan
// its content (agents.md §3.3).
func TestTailShowsWhatTheTerminalAsks(t *testing.T) {
	two := map[string]any{"questions": []map[string]any{
		{"question": "Which database?", "header": "Database", "options": []map[string]any{{"label": "SQLite"}}},
		{"question": "And which port?"}}}
	r := tail(t, strings.Join([]string{
		assistant(t, "a1", "msg_1", 1, nil, toolUse("toolu_q", "AskUserQuestion", two)),
		assistant(t, "a2", "msg_2", 2, nil, toolUse("toolu_p", "ExitPlanMode", map[string]any{"plan": "1. fix it"})),
		assistant(t, "a3", "msg_3", 3, nil, toolUse("toolu_n", "AskUserQuestion", map[string]any{"questions": []any{}})),
		assistant(t, "a4", "msg_4", 4, nil, toolUse("toolu_e", "ExitPlanMode", map[string]any{})),
	}, ""), contract.TailCheckpoint{})
	var got []string
	for _, ev := range r.Events {
		u := update(t, ev)
		content, _ := json.Marshal(u["content"])
		got = append(got, u["title"].(string)+" "+string(content))
	}
	want := []string{
		"Which database? []",
		`ExitPlanMode [{"content":{"text":"1. fix it","type":"text"},"type":"content"}]`,
		"AskUserQuestion []",
		"ExitPlanMode []",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestTailHashShortRead(t *testing.T) {
	if _, err := TailHash(bytes.NewReader([]byte("abc")), 10); err == nil {
		t.Fatal("short read accepted")
	}
	h1, _ := TailHash(bytes.NewReader([]byte("abc")), 3)
	h2, _ := TailHash(bytes.NewReader([]byte("abd")), 3)
	if h1 == h2 {
		t.Fatal("tail hash ignores content")
	}
}

func TestTurnStateFromTranscript(t *testing.T) {
	cwd := "/w"
	prompt := userPrompt(t, "u1", cwd, "go", 0)
	done := assistant(t, "a1", "msg_1", 1, "end_turn", textBlk("ok"))
	call := assistant(t, "a2", "msg_2", 1, "tool_use", toolUse("toolu_1", "Bash", map[string]any{"command": "ls"}))
	result := toolResult(t, "u2", "toolu_1", "files", 2)
	final := assistant(t, "a3", "msg_3", 3, "end_turn", textBlk("listed"))
	streaming := assistant(t, "a4", "msg_4", 3, nil, textBlk("partial"))
	interrupt := line(t, map[string]any{"type": "user", "uuid": "i1", "timestamp": ts(4),
		"message": map[string]any{"role": "user", "content": []map[string]any{textBlk("[Request interrupted by user for tool use]")}}})
	apiErr := line(t, map[string]any{"type": "system", "subtype": "api_error", "uuid": "e1", "timestamp": ts(4)})
	side := line(t, map[string]any{"type": "user", "uuid": "s1", "isSidechain": true, "timestamp": ts(5),
		"message": map[string]any{"role": "user", "content": "sub"}})
	cases := []struct {
		name string
		data string
		want contract.TurnState
	}{
		{"empty", "", contract.TurnIdle},
		{"ended", prompt + done, contract.TurnIdle},
		{"prompt pending", prompt + done + prompt, contract.TurnMidTurn},
		{"tool unanswered", prompt + call, contract.TurnMidTurn},
		{"tool answered, waiting for model", prompt + call + result, contract.TurnMidTurn},
		{"tool answered and final", prompt + call + result + final, contract.TurnIdle},
		{"streaming", prompt + streaming, contract.TurnMidTurn},
		{"interrupt marker", prompt + call + interrupt, contract.TurnIdle},
		{"api error", prompt + apiErr, contract.TurnIdle},
		{"sidechain after end", prompt + done + side, contract.TurnIdle},
		{"partial last line ignored", prompt + done + prompt[:20], contract.TurnIdle},
	}
	for _, c := range cases {
		got, err := TranscriptTurnState(strings.NewReader(c.data), int64(len(c.data)))
		if err != nil || got != c.want {
			t.Errorf("%s: %v %v, want %v", c.name, got, err, c.want)
		}
	}
	// long lines across read blocks
	long := userPrompt(t, "u9", cwd, strings.Repeat("x", 200000), 0)
	data := long + done
	if got, _ := TranscriptTurnState(strings.NewReader(data), int64(len(data))); got != contract.TurnIdle {
		t.Fatalf("long line: %v", got)
	}
	data = done + long
	if got, _ := TranscriptTurnState(strings.NewReader(data), int64(len(data))); got != contract.TurnMidTurn {
		t.Fatalf("long last line: %v", got)
	}
}
