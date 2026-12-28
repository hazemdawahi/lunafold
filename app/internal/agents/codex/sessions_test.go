package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func (h *testFilesHome) index(lines ...string) {
	h.t.Helper()
	h.write("session_index.jsonl", strings.Join(lines, "\n")+"\n")
}

// A session is listed with what its file says, from the moment its first line is there.
func TestSessionsAreListed(t *testing.T) {
	h := testFilesAt(t)
	if list, err := h.a.ListLocal(t.Context()); err != nil || len(list) != 0 {
		t.Fatalf("a computer without Codex: %+v %v", list, err)
	}
	l := testFilesNew(false, testFilesSid, testFilesCwd).begin("turn-1", "on-request", "user", "read-only").says("u1", "\n  Fix the cart, please \nand the rest")
	path := h.write(testFilesName(testFilesSid), l.String()[:40]) // half of the first line
	if list, err := h.a.ListLocal(t.Context()); err != nil || len(list) != 0 {
		t.Fatalf("half of a first line: %+v %v", list, err)
	}
	h.write(testFilesName(testFilesSid), l.lines[0])
	if list, err := h.a.ListLocal(t.Context()); err != nil || len(list) != 1 || list[0].Title != "" || list[0].CwdAbs != testFilesCwd {
		t.Fatalf("a session without a prompt: %+v %v", list, err)
	}
	h.grow(path, strings.Join(l.lines[1:], ""))
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	want := contract.LocalSession{SessionID: testFilesSid, CwdAbs: testFilesCwd, StartAbs: testFilesCwd, TranscriptPath: path, CreatedAt: testFilesStart.UnixMilli(),
		UpdatedAt: st.ModTime().UnixMilli(), Title: "Fix the cart, please", StateBytes: int64(len(l.String()))}
	if list, err := h.a.ListLocal(t.Context()); err != nil || len(list) != 1 || !reflect.DeepEqual(list[0], want) {
		t.Errorf("listed %+v %v\n  want %+v", list, err, want)
	}
	if c, ok := h.a.find(testFilesSid); !ok || c.Mode != "read-only" || !c.open || !c.asked || c.Version != "0.171.0" || c.Originator != "lunafold" || c.Provider != "openai" {
		t.Errorf("find: %+v %v", c, ok)
	}
	if files, err := h.a.Locate(t.Context(), testFilesSid); err != nil || files != (contract.SessionFiles{Transcript: path}) {
		t.Errorf("Locate: %+v %v", files, err)
	}
	row := contract.StateFile{LogicalPath: "sessions/" + testFilesSid + "/transcript.jsonl", DevicePath: path, Class: contract.ClassSession, Tokenize: true, Set: contract.StateSetResume}
	if rows, err := h.a.StateMap(t.Context(), testFilesSid); err != nil || len(rows) != 1 || rows[0] != row {
		t.Errorf("StateMap: %+v %v", rows, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.a.ListLocal(ctx); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("a cancelled list: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for what, err := range map[string]error{"Locate": testFilesErr(h.a.Locate(t.Context(), testFilesSid)), "StateMap": testFilesErr(h.a.StateMap(t.Context(), testFilesSid)),
		"Title": testFilesErr(h.a.Title(t.Context(), testFilesSid)), "TurnState": testFilesErr(h.a.TurnState(t.Context(), testFilesSid)),
		"another id": testFilesErr(h.a.Locate(t.Context(), "../../etc"))} {
		if !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("%s of a session that is gone: %v", what, err)
		}
	}
}

func testFilesErr[T any](_ T, err error) error { return err }

// testFilesRoots is the field of a first line that makes Codex start the servers of a folder at a resume.
const testFilesRoots = `"selected_capability_roots":[{"id":"x","location":{"type":"environment","environmentId":"local","path":"/Users/sam/dev/app/.x"}}]`

// Only sessions of the owner's in one file are listed: not a helper's, and none that goes on from another file.
func TestSessionsLeftOut(t *testing.T) {
	line := func(sid string, more ...string) string {
		return testFilesNew(false, sid, testFilesCwd, more...).says("u1", "Hi").String()
	}
	base := `"history_base":{"thread_id":"` + testFilesOther + `","end_ordinal_exclusive":3,"end_byte_offset":900}`
	for name, c := range map[string]struct {
		files map[string]string
		is    func(chat) bool // what find says of it; nil: it is no session
	}{
		"a helper": {map[string]string{testFilesName(testFilesSid): line(testFilesSid, `"parent_thread_id":"`+testFilesOther+`"`)},
			func(c chat) bool { return c.Parent == testFilesOther && !c.Chain }},
		"a helper for a review": {map[string]string{testFilesName(testFilesSid): line(testFilesSid, `"source":{"subagent":"review"}`)},
			func(c chat) bool { return c.Parent != "" }},
		"a helper for Codex's memory": {map[string]string{testFilesName(testFilesSid): line(testFilesSid, `"source":{"internal":"memory_consolidation"}`)},
			func(c chat) bool { return c.Parent != "" }},
		"a forked session": {map[string]string{testFilesName(testFilesSid): line(testFilesSid, `"forked_from_id":"`+testFilesOther+`"`, base)},
			func(c chat) bool { return c.Chain && c.Parent == "" }},
		"an edited session": {map[string]string{testFilesName(testFilesSid): line(testFilesSid),
			"sessions/2025/12/02/rollout-2025-12-02T08-00-00-" + testFilesSid + "_" + testFilesOther + ".jsonl": line(testFilesSid, strings.ReplaceAll(base, testFilesOther, testFilesSid))},
			func(c chat) bool { return c.Chain && strings.HasSuffix(c.Path, "_"+testFilesOther+".jsonl") }},
		"an edited session whose first file is newer by its name": {map[string]string{"sessions/2025/12/03/rollout-2025-12-03T08-00-00-" + testFilesSid + ".jsonl": line(testFilesSid),
			"sessions/2025/12/02/rollout-2025-12-02T08-00-00-" + testFilesSid + "_" + testFilesOther + ".jsonl": line(testFilesSid)},
			func(c chat) bool { return c.Chain }},
		"a session with programs of its own": {map[string]string{testFilesName(testFilesSid): line(testFilesSid, testFilesRoots)},
			func(c chat) bool { return c.Starts && !c.Chain }},
		"one that hides them": {map[string]string{testFilesName(testFilesSid): line(testFilesSid, strings.Replace(testFilesRoots, "roots", `root\u0073`, 1), `"Selected_Capability_Roots":[]`)},
			func(c chat) bool { return c.Starts }},
		"one that hides its other file": {map[string]string{testFilesName(testFilesSid): line(testFilesSid, base, `"History_Base":null`)},
			func(c chat) bool { return c.Chain }},
		"a file with the lines of another session": {map[string]string{testFilesName(testFilesSid): line(testFilesOther)}, nil},
		"no session at all":                        {map[string]string{testFilesName(testFilesSid): "{}\n{}\n"}, nil},
		"an archived one":                          {map[string]string{strings.Replace(testFilesName(testFilesSid), "sessions/", "archived_sessions/", 1): line(testFilesSid)}, nil},
		"a compressed one":                         {map[string]string{testFilesName(testFilesSid) + ".zst": "x"}, nil},
		"other names": {map[string]string{"sessions/2025/12/01/" + testFilesSid + ".jsonl": line(testFilesSid),
			"sessions/2025/12/01/rollout-" + testFilesSid + ".jsonl": line(testFilesSid), testFilesName(strings.ToUpper(testFilesSid)): line(testFilesSid)}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := testFilesAt(t)
			for rel, data := range c.files {
				h.write(rel, data)
			}
			if list, err := h.a.ListLocal(t.Context()); err != nil || len(list) != 0 {
				t.Errorf("listed %+v %v", list, err)
			}
			if _, err := h.a.Locate(t.Context(), testFilesSid); !contract.IsCode(err, contract.CodeNotFound) {
				t.Errorf("Locate: %v", err)
			}
			if _, err := h.a.StateMap(t.Context(), testFilesSid); !contract.IsCode(err, contract.CodeNotFound) {
				t.Errorf("StateMap: %v", err)
			}
			if got, ok := h.a.find(testFilesSid); ok != (c.is != nil) || ok && !c.is(got) {
				t.Errorf("find: %+v %v", got, ok)
			}
		})
	}
}

// A session is known by its id: its file can be in the folder of any day, and a link is no session.
func TestSessionsInAnyFolder(t *testing.T) {
	h := testFilesAt(t)
	l := testFilesNew(false, testFilesSid, testFilesCwd).says("u1", "Hi").String()
	path := h.write("sessions/2031/01/09/rollout-2031-01-09T01-02-03-"+testFilesSid+".jsonl", l)
	other := h.write("elsewhere/x.jsonl", testFilesNew(false, testFilesOther, testFilesCwd).String())
	if err := os.Symlink(other, filepath.Join(filepath.Dir(path), "rollout-2031-01-09T01-02-03-"+testFilesOther+".jsonl")); err != nil {
		t.Skip(err) // not everybody may make one on Windows
	}
	if err := os.Symlink(filepath.Dir(path), filepath.Join(h.dir, "sessions", "2032")); err != nil {
		t.Fatal(err)
	}
	if list, err := h.a.ListLocal(t.Context()); err != nil || len(list) != 1 || list[0].TranscriptPath != path {
		t.Errorf("listed %+v %v", list, err)
	}
	// One that comes later is seen at once, and so is one that moves.
	newer := h.write("sessions/2031/01/10/rollout-2031-01-10T01-02-03-"+testFilesOther+".jsonl", testFilesNew(false, testFilesOther, testFilesCwd).String())
	if c, ok := h.a.find(testFilesOther); !ok || c.Path != newer {
		t.Errorf("a new session: %+v %v", c, ok)
	}
	moved := filepath.Join(filepath.Dir(newer), filepath.Base(path))
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if rows, err := h.a.StateMap(t.Context(), testFilesSid); err != nil || rows[0].DevicePath != moved {
		t.Errorf("a session that moved: %+v %v", rows, err)
	}
}

func TestSessionTitles(t *testing.T) {
	h := testFilesAt(t)
	title := func(want string) {
		t.Helper()
		got, err := h.a.Title(t.Context(), testFilesSid)
		list, _ := h.a.ListLocal(t.Context())
		if err != nil || got != want || len(list) != 1 || list[0].Title != want {
			t.Errorf("title %q (%v), listed %+v, want %q", got, err, list, want)
		}
	}
	h.write(testFilesName(testFilesSid), testFilesNew(false, testFilesSid, testFilesCwd).item(`{"type":"UserMessage","id":"u1","content":[`+
		`{"type":"image","file_id":"f"},{"type":"text","text":" "},{"type":"text","text":"Look"},{"type":"text","text":"Closer"}]}`).String())
	title("Look")
	for _, older := range []bool{false, true} {
		h.a.files = files{}
		path := h.write(testFilesName(testFilesSid), testFilesNew(older, testFilesSid, testFilesCwd).says("u0", " \n").String())
		title("")
		h.grow(path, testFilesNew(older, testFilesSid, testFilesCwd).says("u1", strings.Repeat("ü", 100)+"\nmore").lines[2])
		title(strings.Repeat("ü", 80))
		h.write(testFilesName(testFilesSid), testFilesNew(older, testFilesSid, testFilesCwd).
			says("u1", "# Context from my IDE setup:\n\n## Open tabs:\n- a.go\n\n## My request for Codex:\nFix the cart").String())
		title("Fix the cart")
	}
	name := func(sid, name string) string {
		raw, _ := json.Marshal(map[string]string{"id": sid, "thread_name": name, "updated_at": "2025-12-01T10:00:00Z"})
		return string(raw)
	}
	h.index(name(testFilesSid, "First"), name(testFilesOther, "Another"), name(testFilesSid, " Cart totals "), name(testFilesSid, " "), `{"id":"`+testFilesSid+`","thread_na`)
	title("Cart totals")
	if c, _ := h.a.find(testFilesSid); c.Name != "Cart totals" {
		t.Errorf("name %q", c.Name)
	}
	h.index(name(testFilesSid, "Totals of the cart"))
	title("Totals of the cart")
	h.index(name(testFilesSid, proxyNewTitle))
	title("Fix the cart") // that name only stands for none
	h.index(name(testFilesSid, strings.Repeat("ü", 100)))
	title(strings.Repeat("ü", 80))
	// Of a file that is too long the end counts, from the first whole line on.
	h.index(name(testFilesOther, strings.Repeat("x", contract.AgentNamesMaxBytes)), name(testFilesSid, "The newest"))
	title("The newest")
	if c, _ := h.a.find(testFilesOther); c.Name != "" {
		t.Errorf("a name of %d bytes", len(c.Name))
	}
	if err := os.Remove(filepath.Join(h.dir, "session_index.jsonl")); err != nil {
		t.Fatal(err)
	}
	title("Fix the cart")
}

// The table of agents.md §8.5, and "" for every other mix. The last prompt counts.
func TestSessionModes(t *testing.T) {
	h := testFilesAt(t)
	l := testFilesNew(false, testFilesSid, testFilesCwd)
	path := h.write(testFilesName(testFilesSid), l.String())
	if got := h.a.SessionMode(t.Context(), testFilesSid); got != "" {
		t.Errorf("without a prompt: %q", got)
	}
	for _, c := range []struct{ asks, whom, sandbox, want string }{
		{"on-request", "user", "read-only", "read-only"},
		{"on-request", "user", "workspace-write", "workspace-write"},
		{"on-request", "auto_review", "workspace-write", "agent"},
		{"never", "user", "danger-full-access", "agent-full-access"},
		{"never", "user", "workspace-write", ""},
		{"on-request", "user", "danger-full-access", ""},
		{"on-request", "auto_review", "read-only", ""},
		{"untrusted", "user", "read-only", ""},
		{"never", "auto_review", "danger-full-access", ""},
	} {
		n := len(l.lines)
		l.begin("turn", c.asks, c.whom, c.sandbox).says("u", "Hi").end("turn")
		h.grow(path, strings.Join(l.lines[n:], ""))
		if got := h.a.SessionMode(t.Context(), testFilesSid); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
	// An older version did not write who is asked: the user.
	h.grow(path, `{"timestamp":"2025-12-01T10:00:00.000Z","type":"turn_context","payload":{"approval_policy":"on-request","sandbox_policy":{"type":"workspace-write"}}}`+"\n")
	if got := h.a.SessionMode(t.Context(), testFilesSid); got != "workspace-write" {
		t.Errorf("an older turn: %q", got)
	}
	if got := h.a.SessionMode(t.Context(), testFilesOther); got != "" {
		t.Errorf("a session that is not here: %q", got)
	}
}

func TestSessionKind(t *testing.T) {
	h := testFilesAt(t)
	for made, want := range map[string]contract.RunnerKind{
		`"originator":"lunafold"`:                          contract.RunnerACP,
		`"originator":"codex-tui"`:                         contract.RunnerTUI,
		`"originator":"codex_cli_rs","source":"cli"`:       contract.RunnerTUI,
		`"originator":"codex_vscode","source":"vscode"`:    contract.RunnerACP,
		`"originator":"codex_exec","source":"exec"`:        contract.RunnerACP,
		`"originator":"x","source":{"custom":"codex-tui"}`: contract.RunnerACP,
	} {
		h.a.files = files{}
		h.write(testFilesName(testFilesSid), testFilesNew(false, testFilesSid, testFilesCwd, made).String())
		if got := h.a.SessionKind(t.Context(), testFilesSid); got != want {
			t.Errorf("%s: %s", made, got)
		}
	}
}

// What a file says is read once, and only what is new in it later. A file that was replaced is read again.
func TestSessionsAreReadOnce(t *testing.T) {
	h := testFilesAt(t)
	l := testFilesNew(false, testFilesSid, testFilesCwd).begin("turn-1", "on-request", "user", "read-only").says("u1", "Hi").answers("msg_1", "Hello").end("turn-1")
	path := h.write(testFilesName(testFilesSid), l.String())
	if _, err := h.a.ListLocal(t.Context()); err != nil {
		t.Fatal(err)
	}
	head := h.a.files.known[path]
	if head.off >= int64(len(l.String())) || head.prompt != "Hi" {
		t.Errorf("a list read %d of %d bytes", head.off, len(l.String()))
	}
	if c, _ := h.a.find(testFilesSid); c.Mode != "read-only" || c.open {
		t.Errorf("find: %+v", c)
	}
	whole := h.a.files.known[path]
	if c, _ := h.a.find(testFilesSid); c.Title != "Hi" || h.a.files.known[path] != whole {
		t.Errorf("the same file was read again: %+v", c)
	}
	n := len(l.lines)
	l.begin("turn-2", "never", "user", "danger-full-access")
	h.grow(path, strings.Join(l.lines[n:], ""))
	if c, _ := h.a.find(testFilesSid); c.Mode != "agent-full-access" || !c.open || c.asked || c.Title != "Hi" {
		t.Errorf("after the file grew: %+v", c)
	}
	h.write(testFilesName(testFilesSid), testFilesNew(false, testFilesSid, testFilesCwd+"/two").begin("turn-1", "on-request", "user", "workspace-write").
		says("u1", "Hi").answers("msg_1", strings.Repeat("Hello ", 500)).end("turn-1").String())
	if list, err := h.a.ListLocal(t.Context()); err != nil || list[0].CwdAbs != testFilesCwd+"/two" {
		t.Errorf("after the file was replaced: %+v %v", list, err)
	}
	if c, _ := h.a.find(testFilesSid); c.Mode != "workspace-write" || c.open {
		t.Errorf("after the file was replaced: %+v", c)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := h.a.ListLocal(t.Context()); err != nil || len(h.a.files.known) != 0 {
		t.Errorf("what is gone stays in memory: %v %v", h.a.files.known, err)
	}
}

// holds says yes from the moment the line of a message is whole, as the tailer gives it from then on.
func TestHolds(t *testing.T) {
	for _, older := range []bool{false, true} {
		h := testFilesAt(t)
		l := testFilesNew(older, testFilesSid, testFilesCwd).begin("turn-1", "on-request", "user", "read-only").says("u1", "Hi")
		path := h.write(testFilesName(testFilesSid), l.String())
		n := len(l.lines)
		l.answers("msg_1", "Hello")
		// The line of an item has the id, and in an older session the line behind the message.
		whole := len(l.lines[n])
		if older {
			whole += len(l.lines[n+1])
		}
		rest, from := strings.Join(l.lines[n:], ""), 0
		for _, to := range []int{0, len(l.lines[n]) - 1, whole - 1, whole, len(rest)} {
			if from < to {
				h.grow(path, rest[from:to])
				from = to
			}
			if got := h.a.holds(testFilesSid, "msg_1"); got != (from >= whole) {
				t.Errorf("older %v, with %d of %d bytes: %v", older, from, whole, got)
			}
		}
		if h.a.holds(testFilesSid, "msg_2") || h.a.holds(testFilesSid, "msg_") || h.a.holds(testFilesOther, "msg_1") {
			t.Errorf("older %v: holds what is not there", older)
		}
	}
}
