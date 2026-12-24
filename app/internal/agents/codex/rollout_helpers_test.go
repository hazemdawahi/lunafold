package codex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Session files for these tests, written line by line as Codex does.

const (
	testFilesSid   = "019ad95a-d500-7a31-8f02-5d6e7f8091a2" // of 2025-12-01T10:00:00Z
	testFilesOther = "019ad962-2800-7c44-9e15-0a1b2c3d4e5f"
	testFilesCwd   = "/Users/sam/dev/app"
)

var testFilesStart = time.Date(2025, 12, 1, 10, 0, 0, 0, time.UTC)

// testFilesLog is a session file that is being written. In the older form its lines have no numbers.
type testFilesLog struct {
	older bool
	lines []string
}

// testFilesNew begins a session with its first line; more are further fields of it.
func testFilesNew(older bool, sid, cwd string, more ...string) *testFilesLog {
	l := &testFilesLog{older: older}
	form := "paginated"
	if older {
		form = "legacy"
	}
	fields := append([]string{`"history_mode":"` + form + `"`}, more...)
	return l.add("session_meta", fmt.Sprintf(`{"session_id":%q,"id":%q,"timestamp":"2025-12-01T10:00:00.000Z","cwd":%s,"originator":"lunafold",`+
		`"cli_version":"0.171.0","source":"vscode","model_provider":"openai","base_instructions":{"text":"Be kind."},%s}`,
		sid, sid, testFilesJSON(cwd), strings.Join(fields, ",")))
}

func testFilesJSON(v any) string {
	raw, err := contract.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// add writes a line. Each is a second later than the one before.
func (l *testFilesLog) add(kind, payload string) *testFilesLog {
	n := ""
	if !l.older {
		n = fmt.Sprintf(`"ordinal":%d,`, len(l.lines))
	}
	at := testFilesStart.Add(time.Duration(len(l.lines)) * time.Second).Format("2006-01-02T15:04:05.000Z")
	l.lines = append(l.lines, fmt.Sprintf(`{"timestamp":%q,%s"type":%q,"payload":%s}`+"\n", at, n, kind, payload))
	return l
}

func (l *testFilesLog) event(payload string) *testFilesLog { return l.add("event_msg", payload) }
func (l *testFilesLog) model(payload string) *testFilesLog { return l.add("response_item", payload) }
func (l *testFilesLog) item(item string) *testFilesLog {
	return l.event(`{"type":"item_completed","thread_id":"` + testFilesSid + `","turn_id":"turn-1","item":` + item + `,"completed_at_ms":1}`)
}

// begin and end are those of a turn.
func (l *testFilesLog) begin(turn, asks, whom, sandbox string) *testFilesLog {
	return l.event(`{"type":"task_started","turn_id":"`+turn+`","started_at":1}`).
		add("turn_context", `{"turn_id":"`+turn+`","cwd":"`+testFilesCwd+`","approval_policy":"`+asks+`","approvals_reviewer":"`+whom+
			`","sandbox_policy":{"type":"`+sandbox+`"},"model":"gpt-6"}`)
}

func (l *testFilesLog) end(turn string) *testFilesLog {
	return l.event(`{"type":"task_complete","turn_id":"` + turn + `","last_agent_message":null}`)
}

// says is a prompt, and answers a message of the agent's, in either form.
func (l *testFilesLog) says(id, text string) *testFilesLog {
	if l.older {
		return l.model(`{"type":"message","id":"` + id + `","role":"user","content":[{"type":"input_text","text":` + testFilesJSON(text) + `}]}`).
			event(`{"type":"user_message","message":` + testFilesJSON(text) + `,"images":[],"local_images":[]}`)
	}
	return l.model(`{"type":"message","id":"other","role":"user","content":[{"type":"input_text","text":` + testFilesJSON(text) + `}]}`).
		item(`{"type":"UserMessage","id":"` + id + `","content":[{"type":"text","text":` + testFilesJSON(text) + `,"text_elements":[]}]}`)
}

func (l *testFilesLog) answers(id, text string) *testFilesLog {
	if l.older {
		return l.event(`{"type":"agent_message","message":` + testFilesJSON(text) + `,"phase":null}`).
			model(`{"type":"message","id":"` + id + `","role":"assistant","content":[{"type":"output_text","text":` + testFilesJSON(text) + `}]}`)
	}
	return l.item(`{"type":"AgentMessage","id":"` + id + `","content":[{"type":"Text","text":` + testFilesJSON(text) + `}],"phase":"final_answer"}`).
		model(`{"type":"message","id":"` + id + `","role":"assistant","content":[{"type":"output_text","text":` + testFilesJSON(text) + `}]}`)
}

func (l *testFilesLog) String() string { return strings.Join(l.lines, "") }

// testFilesTail reads data from cp on.
func testFilesTail(t *testing.T, data string, cp contract.TailCheckpoint) contract.TailResult {
	t.Helper()
	r, err := rolloutTail(strings.NewReader(data), int64(len(data)), cp)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// testFilesSeen is each event as "key update".
func testFilesSeen(t *testing.T, evs []contract.CanonicalEventInput) (out []string) {
	t.Helper()
	for _, ev := range evs {
		var d contract.AcpUpdateData
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			t.Fatal(err)
		}
		if d.Source != "transcript" || d.PromptID != nil || d.RecordUUID != nil || d.Truncated != nil || ev.ContentHash != contract.SHA256Hex(ev.Data) || ev.TS == 0 {
			t.Errorf("event %s: %+v, %s", ev.EventKey, ev, ev.Data)
		}
		out = append(out, ev.EventKey+" "+string(d.Update))
	}
	return out
}

// testFilesSame compares two lists and says where they part.
func testFilesSame(t *testing.T, what string, got, want []string) {
	t.Helper()
	for i := range max(len(got), len(want)) {
		g, w := "nothing", "nothing"
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			t.Errorf("%s, %d:\n got %s\nwant %s", what, i, g, w)
			return
		}
	}
}

// testFilesHome is an adapter with a Codex home of its own.
type testFilesHome struct {
	t   *testing.T
	dir string
	a   *Adapter
}

func testFilesAt(t *testing.T) *testFilesHome {
	t.Helper()
	dir := t.TempDir()
	a, err := New(Options{Role: contract.DeviceLaptop, Home: dir, CodexHome: filepath.Join(dir, "codex"), Executable: filepath.Join(dir, "none"),
		LunafoldDir: filepath.Join(dir, ".lunafold"), Environ: func() []string { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	return &testFilesHome{t: t, dir: filepath.Join(dir, "codex"), a: a}
}

// write puts a file below the Codex home and returns its path.
func (h *testFilesHome) write(rel, data string) string {
	h.t.Helper()
	path := filepath.Join(h.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		h.t.Fatal(err)
	}
	return path
}

// grow adds to the end of a file.
func (h *testFilesHome) grow(path, data string) {
	h.t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(data); err != nil {
		h.t.Fatal(err)
	}
}

func (h *testFilesHome) read(path string) []byte {
	h.t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		h.t.Fatal(err)
	}
	return raw
}

// testFilesName is the file of the session sid as a computer named it at 11 o'clock.
func testFilesName(sid string) string {
	return "sessions/2025/12/01/rollout-2025-12-01T11-00-00-" + sid + ".jsonl"
}
