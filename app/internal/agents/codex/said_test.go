package codex

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// One own line in a piece of a file: Tail takes it for the file's first line and passes over it. A copy with one own prompt
// would then count as one that nobody wrote in, and be replaced (agentstate/gate.go, spoken).
func TestOneOwnLineSaysSomething(t *testing.T) {
	for _, older := range []bool{false, true} {
		l := testFilesNew(older, testFilesSid, testFilesCwd).begin("t1", "on-request", "user", "workspace-write").says("u1", "go on")
		line := l.lines[len(l.lines)-1]
		if got := testFilesTail(t, line, contract.TailCheckpoint{}); len(got.Events) != 0 {
			t.Error("Tail reads the first line it gets now: Said has lost its reason")
		}
		if !new(Adapter).Said([]byte(line)) {
			t.Errorf("older form %v: a prompt counts as nothing", older)
		}
	}
}

func TestWhatLinesSay(t *testing.T) {
	log := func(older bool) *testFilesLog { return &testFilesLog{older: older} }
	model := func(role, text string) *testFilesLog {
		return log(false).model(`{"type":"message","role":"` + role + `","content":[{"type":"input_text","text":` + testFilesJSON(text) + `}]}`)
	}
	for name, c := range map[string]struct {
		lines *testFilesLog
		said  bool
	}{
		"nothing":              {log(false), false},
		"the first line alone": {testFilesNew(false, testFilesSid, testFilesCwd), false},
		"a turn that began, its settings and its end": {log(false).begin("t1", "never", "user", "read-only").add("world_state", `{"full":true}`).
			event(`{"type":"thread_settings_applied","thread_id":"` + testFilesSid + `"}`).event(`{"type":"token_count","info":{}}`).end("t1"), false},
		"a stop":                             {log(false).event(`{"type":"turn_aborted","turn_id":"t1","reason":"interrupted"}`), false},
		"a compaction":                       {log(false).add("compacted", `{"message":"","replacement_history":[]}`).item(`{"type":"ContextCompaction","id":"c1"}`), false},
		"a compaction of an older session":   {log(true).event(`{"type":"context_compacted"}`), false},
		"what Codex tells the model":         {model("user", "<environment_context>\n  <cwd>/w</cwd>\n</environment_context>"), false},
		"the project's rules":                {model("user", "# AGENTS.md instructions for /w\n\n<INSTRUCTIONS>\nBe kind"), false},
		"rules of Codex":                     {model("developer", "Be brief"), false},
		"a prompt whose event is not there":  {model("user", "go on"), true},
		"an answer whose event is not there": {model("assistant", "ok"), true},
		"an answer":                          {log(false).item(`{"type":"AgentMessage","id":"m1","content":[{"type":"Text","text":"ok"}]}`), true},
		"an answer of an older session":      {log(true).event(`{"type":"agent_message","message":"ok"}`), true},
		"a thought":                          {log(false).item(`{"type":"Reasoning","id":"r1","summary_text":["hm"],"raw_content":[]}`), true},
		"a thought of an older session":      {log(true).event(`{"type":"agent_reasoning","text":"hm"}`), true},
		"a command":                          {log(false).item(`{"type":"CommandExecution","id":"c1","command":["ls"]}`), true},
		"a call without its result":          {log(true).model(`{"type":"function_call","name":"exec_command","arguments":"{}","call_id":"c1"}`), true},
		"a result":                           {log(true).model(`{"type":"function_call_output","call_id":"c1","output":"ok"}`), true},
		"a change of an older session":       {log(true).event(`{"type":"patch_apply_end","call_id":"c1","changes":{}}`), true},
		"a kind of item that is new":         {log(false).item(`{"type":"Song","id":"s1"}`), true},
	} {
		if got := new(Adapter).Said([]byte(c.lines.String())); got != c.said {
			t.Errorf("%s: said %v", name, got)
		}
	}
	cut := log(false).says("u1", "go on").lines[1]
	if new(Adapter).Said([]byte(cut[:strings.Index(cut, "UserMessage")])) {
		t.Error("half a line counts")
	}
}
