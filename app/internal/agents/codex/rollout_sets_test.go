package codex

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// testFilesSets are the recorded sessions of the published Codex, a folder for each set: the session files, what codex-acp
// sent live (live.jsonl) and what the adapter must make of them (events.jsonl). LUNAFOLD_CODEX_SETS names their folder when
// they are not in testdata.
func testFilesSets(t *testing.T) []string {
	t.Helper()
	dir := cmp.Or(os.Getenv("LUNAFOLD_CODEX_SETS"), filepath.Join("testdata", "files", "sets"))
	sets, _ := filepath.Glob(filepath.Join(dir, "*", "events.jsonl"))
	if len(sets) == 0 {
		t.Skip("no recorded sessions in " + dir)
	}
	for i := range sets {
		sets[i] = filepath.Dir(sets[i])
	}
	return sets
}

// testFilesSession is what the adapter says of one session file: one line of events.jsonl, in front of its events.
type testFilesSession struct {
	File   string `json:"file"`
	Listed bool   `json:"listed"`
	Chain  bool   `json:"chain,omitempty"`
	Helper string `json:"helper,omitempty"`
	Title  string `json:"title"`
	Mode   string `json:"mode"`
	Turn   string `json:"turn"`
	Kind   string `json:"kind"`
	// Live are the ids of what was live and is not in the file: a message or a command that was cut.
	Live []string `json:"onlyLive,omitempty"`
}

// TestRecordedSessions reads each recorded session as the agent state sync does. LUNAFOLD_UPDATE=1 writes what it finds.
func TestRecordedSessions(t *testing.T) {
	for _, set := range testFilesSets(t) {
		t.Run(filepath.Base(set), func(t *testing.T) {
			h := testFilesAt(t)
			paths, _ := filepath.Glob(filepath.Join(set, "rollout-*.jsonl"))
			for _, path := range paths {
				name := filepath.Base(path)
				h.write("sessions/"+strings.ReplaceAll(name[len("rollout-"):len("rollout-2025-12-01")], "-", "/")+"/"+name, string(h.read(path)))
			}
			listed, err := h.a.ListLocal(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var got bytes.Buffer
			for _, path := range paths {
				data := string(h.read(path))
				whole := testFilesTail(t, data, contract.TailCheckpoint{})
				seen := testFilesSeen(t, whole.Events)
				testFilesSame(t, "line by line", testFilesLineByLine(t, data), seen)

				sid := rolloutName.FindStringSubmatch(filepath.Base(path))[2]
				c, ok := h.a.find(sid)
				turn, err := h.a.TurnState(t.Context(), sid)
				if !ok || err != nil {
					t.Fatalf("%s: found %v, %v", sid, ok, err)
				}
				s := testFilesSession{File: filepath.Base(path), Listed: slices.ContainsFunc(listed, func(l contract.LocalSession) bool { return l.SessionID == sid }),
					Chain: c.Chain, Helper: c.Parent, Title: c.Title, Mode: c.Mode, Turn: string(turn), Kind: string(h.a.SessionKind(t.Context(), sid))}
				// every session of an honest server comes home
				if err := h.a.CheckTranscript(sid, []byte(data), true); err != nil && c.moves() {
					t.Errorf("%s from a server: %v", s.File, err)
				}
				if len(paths) == 1 {
					s.Live = testFilesLive(t, filepath.Join(set, "live.jsonl"), whole.Events)
				}
				got.WriteString(testFilesJSON(s) + "\n" + strings.Join(seen, "\n") + "\n")
			}
			golden := filepath.Join(set, "events.jsonl")
			if os.Getenv("LUNAFOLD_UPDATE") != "" {
				if err := os.WriteFile(golden, got.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			testFilesSame(t, golden, strings.Split(got.String(), "\n"), strings.Split(string(h.read(golden)), "\n"))
		})
	}
}

// testFilesLineByLine reads data in the middle and at the end of each line.
func testFilesLineByLine(t *testing.T, data string) []string {
	t.Helper()
	var cp contract.TailCheckpoint
	var evs []contract.CanonicalEventInput
	at := 0
	for line := range strings.Lines(data) {
		for _, size := range []int{at + len(line)/2, at + len(line)} {
			r := testFilesTail(t, data[:size], cp)
			evs, cp = append(evs, r.Events...), r.Checkpoint
		}
		at += len(line)
	}
	return testFilesSeen(t, evs)
}

// testFilesLive compares what was live with the events of the file: under the same id each has the same text, kind, title
// and end. It returns the ids that only were live.
func testFilesLive(t *testing.T, path string, evs []contract.CanonicalEventInput) (only []string) {
	t.Helper()
	type part struct{ text, kind, title, status string }
	type update struct {
		SessionUpdate, MessageID, ToolCallID, Kind, Title, Status string
		Content                                                   json.RawMessage
	}
	add := func(parts map[string]*part, order *[]string, raw []byte) {
		var u update
		if err := json.Unmarshal(raw, &u); err != nil {
			t.Fatal(err)
		}
		id := cmp.Or(u.MessageID, u.ToolCallID)
		if id == "" || u.SessionUpdate == "user_message_chunk" {
			return
		}
		p := parts[id]
		if p == nil {
			p = &part{}
			parts[id] = p
			*order = append(*order, id)
		}
		if u.MessageID != "" {
			var c struct{ Text string }
			if err := json.Unmarshal(u.Content, &c); err != nil {
				t.Fatal(err)
			}
			if u.SessionUpdate == "agent_thought_chunk" { // live there is an empty line in front of each part
				c.Text = strings.Join(strings.Fields(c.Text), "")
			}
			p.text += c.Text
			return
		}
		p.kind, p.title, p.status = cmp.Or(u.Kind, p.kind), cmp.Or(u.Title, p.title), cmp.Or(u.Status, p.status)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil // a session of the terminal
	}
	live, file := map[string]*part{}, map[string]*part{}
	var order, inFile []string
	for line := range bytes.Lines(raw) {
		var m struct {
			Method string
			Params struct{ Update json.RawMessage }
		}
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatal(err)
		}
		if m.Method == "session/update" {
			add(live, &order, m.Params.Update)
		}
	}
	for _, ev := range evs {
		var d contract.AcpUpdateData
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			t.Fatal(err)
		}
		add(file, &inFile, d.Update)
	}
	for _, id := range order {
		f, was := file[id], *live[id]
		if f == nil {
			only = append(only, id)
			continue
		}
		if was.status == "in_progress" { // a Stop cut the command: its end is in the file, and came too late to be live
			was.status = f.status
		}
		if *f != was {
			t.Errorf("%s was live as %+v, and is %+v in the file", id, was, *f)
		}
	}
	return only
}
