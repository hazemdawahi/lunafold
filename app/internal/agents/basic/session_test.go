//go:build !windows

package basic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
)

// newAdapter is an adapter of p that never starts its agent.
func newAdapter(t *testing.T, p contract.AgentProfile) *Adapter {
	t.Helper()
	home := t.TempDir()
	a, err := New(Options{Profile: p, Role: contract.DeviceLaptop, Argv: []string{"/nowhere"}, Home: home, StateDir: filepath.Join(home, "state"),
		SignedIn: func(context.Context, contract.AgentProfile, []string, []string) (contract.AgentAuthStatus, error) {
			return contract.AgentAuthStatus{}, nil
		},
		Text:     func(s string) string { s, _ = agentstate.RedactText(s); return s },
		Handover: func(contract.HandoverInput) (contract.Handover, error) { return contract.Handover{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

const testSession = "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"

// inReply is a session of p whose prompt "p" is being answered.
func inReply(t *testing.T, p contract.AgentProfile) *session {
	t.Helper()
	s := &session{a: newAdapter(t, p), id: testSession, ready: true, running: true, prompt: "p", mode: "build",
		used: map[string]bool{}, calls: map[string]*call{}, compactions: map[string]*words{}}
	if err := s.begin(); err != nil {
		t.Fatal(err)
	}
	return s
}

func fields(t *testing.T, raw string) map[string]json.RawMessage {
	t.Helper()
	var u map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return u
}

// recorded are the updates in the session's record, short: kind, id, and the title, the status or the text.
func recorded(t *testing.T, s *session) []string {
	t.Helper()
	raw, err := os.ReadFile(s.a.recordPath(s.id))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for line := range bytes.Lines(raw) {
		var l contract.AgentRecordLine
		if err := json.Unmarshal(line, &l); err != nil {
			t.Fatal(err)
		}
		if l.Type != contract.RecordUpdate {
			continue
		}
		var u struct {
			SessionUpdate, Title, Description, Status, MessageID, ToolCallID, CompactionID string
			Content, RawInput, RawOutput                                                   json.RawMessage
		}
		if err := json.Unmarshal(l.Update, &u); err != nil {
			t.Fatal(err)
		}
		if own := u.MessageID + u.ToolCallID + u.CompactionID; own != "" && own != l.ID {
			t.Errorf("line %s holds an update of %s", l.ID, own)
		}
		says := []string{u.SessionUpdate, l.ID}
		switch u.SessionUpdate {
		case "tool_call":
			says = append(says, u.Title, string(u.RawInput))
		case "notice":
			says = append(says, u.Title, u.Description)
		default:
			says = append(says, u.Status, string(u.RawOutput))
		}
		var items []struct {
			Type, Path string
			Content    struct{ Text string }
		}
		var block struct{ Text string }
		_ = json.Unmarshal(u.Content, &block)
		_ = json.Unmarshal(u.Content, &items)
		for _, i := range items {
			block.Text += i.Path + i.Content.Text
		}
		out = append(out, strings.Join(strings.Fields(strings.Join(append(says, block.Text), " ")), " "))
	}
	return out
}

const (
	chunk   = `{"sessionUpdate":"agent_message_chunk","messageId":%q,"content":{"type":"text","text":%q}}`
	thought = `{"sessionUpdate":"agent_thought_chunk","messageId":%q,"content":{"type":"text","text":%q}}`
	output  = `"content":[{"type":"content","content":{"type":"text","text":%q}}]`
	retry   = `{"sessionUpdate":"session_info_update","_meta":{"opencode/retry":%s}}`
)

// agent-profiles.md §6.2: what of an agent's updates is in the record, and under which ids.
func TestRecordedUpdates(t *testing.T) {
	long := strings.Repeat("x", 300)
	hash := func(s string) string { return contract.SHA256Hex([]byte(s))[:32] }
	for _, c := range []struct {
		name    string
		updates []string
		want    []string
	}{
		{"the chunks of a message are one", []string{fmt.Sprintf(chunk, "m", "Hel"), fmt.Sprintf(chunk, "m", "lo")}, []string{"agent_message_chunk m Hello"}},
		{"a message that goes on after a tool call is another one",
			[]string{fmt.Sprintf(chunk, "m", "a"), `{"sessionUpdate":"tool_call","toolCallId":"c","title":"ls"}`, fmt.Sprintf(chunk, "m", "b")},
			[]string{"agent_message_chunk m a", "tool_call c ls", "agent_message_chunk 2-m b"}},
		{"a thought and its answer keep one id", []string{fmt.Sprintf(thought, "m", "hm"), fmt.Sprintf(chunk, "m", "yes")},
			[]string{"agent_thought_chunk m hm", "agent_message_chunk m yes"}},
		{"without ids they get the prompt's",
			[]string{fmt.Sprintf(thought, "", "hm"), fmt.Sprintf(chunk, "", "yes"), `{"sessionUpdate":"plan","entries":[]}`, fmt.Sprintf(chunk, "", "no")},
			[]string{"agent_thought_chunk p-1 hm", "agent_message_chunk p-1 yes", "plan p-2", "agent_message_chunk p-3 no"}},
		{"an id that no event key takes", []string{fmt.Sprintf(chunk, "with space", "a"), fmt.Sprintf(chunk, long, "b")},
			[]string{"agent_message_chunk " + hash("with space") + " a", "agent_message_chunk " + hash(long) + " b"}},
		{"calls side by side, whose output grows",
			[]string{`{"sessionUpdate":"tool_call","toolCallId":"a","title":"shell","status":"pending","rawInput":{}}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"a","title":"make","status":"in_progress","rawInput":{"command":"make"}}`,
				`{"sessionUpdate":"tool_call","toolCallId":"b","title":"npm test"}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"a",` + fmt.Sprintf(output, "1") + `}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"b",` + fmt.Sprintf(output, "x") + `}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"a",` + fmt.Sprintf(output, "1 2") + `}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"b","status":"failed",` + fmt.Sprintf(output, "x y") + `}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"completed"}`},
			[]string{`tool_call a make {"command":"make"}`, "tool_call b npm test", "tool_call_update b failed x y", "tool_call_update a completed 1 2"}},
		{"a call that is over at once, one that was never announced, and one with no text",
			[]string{`{"sessionUpdate":"tool_call","toolCallId":"a","title":"ls","status":"completed",` + fmt.Sprintf(output, "a.txt") + `}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"b","status":"completed","title":"pwd","rawOutput":"/"}`,
				`{"sessionUpdate":"tool_call","toolCallId":"a","title":"ls again"}`},
			[]string{"tool_call a ls", "tool_call_update a completed a.txt", "tool_call b pwd", `tool_call_update b completed "/"`, "tool_call 2-a ls again"}},
		{"an edit has its files once, at its end",
			[]string{`{"sessionUpdate":"tool_call","toolCallId":"a","title":"write","rawInput":{},"locations":[]}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"completed","rawInput":{"path":"a.txt"},"content":[{"type":"diff","path":"a.txt","newText":"x"}]}`},
			[]string{`tool_call a write {"path":"a.txt"}`, "tool_call_update a completed a.txt"}},
		{"a compaction, and one that failed",
			[]string{`{"sessionUpdate":"compaction_update","compactionId":"k","status":"in_progress"}`,
				`{"sessionUpdate":"compaction_summary_chunk","compactionId":"k","content":{"type":"text","text":"half"}}`,
				`{"sessionUpdate":"compaction_update","compactionId":"k","status":"completed","summary":[{"type":"text","text":"All of it."}]}`,
				`{"sessionUpdate":"compaction_update","compactionId":"l","status":"failed","error":"x"}`,
				`{"sessionUpdate":"compaction_summary_chunk","compactionId":"m","content":{"type":"text","text":"in "}}`,
				`{"sessionUpdate":"compaction_summary_chunk","compactionId":"m","content":{"type":"text","text":"parts"}}`,
				`{"sessionUpdate":"compaction_update","compactionId":"m","status":"completed"}`},
			[]string{"compaction_update k completed", "compaction_summary_chunk k All of it.", "compaction_update m completed", "compaction_summary_chunk m in parts"}},
		{"secrets and pictures",
			[]string{fmt.Sprintf(chunk, "m", "the key is sk-ant-api03-"+strings.Repeat("a", 40)+" ok"),
				`{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"image","data":"aGk=","mimeType":"image/png"}}`},
			[]string{"agent_message_chunk m the key is [redacted:anthropic_key] ok", "agent_message_chunk m [image]"}},
		{"a key with a search's color codes, or a character that nobody sees, in it",
			[]string{strings.Replace(fmt.Sprintf(chunk, "m", "KEY=<a><b>sk-ant<c>-api03-"+strings.Repeat("a", 40)), "<a><b>sk-ant<c>", `\u001b[01;31m\u001b[Ksk-ant\u001b[m\u001b[K`, 1),
				strings.Replace(fmt.Sprintf(chunk, "n", "sk-<a>ant-api03-"+strings.Repeat("a", 40)), "<a>", `\u200b`, 1), strings.Replace(fmt.Sprintf(chunk, "o", "<a>"), "<a>", `\u001b[32mok\u001b[m`, 1)},
			[]string{"agent_message_chunk m KEY=[redacted:anthropic_key]", "agent_message_chunk n [redacted:anthropic_key]", "agent_message_chunk o \x1b[32mok\x1b[m"}},
		{"a notice has the agent's name, and a request that fails gives one for each cause",
			[]string{`{"sessionUpdate":"notice","severity":"info","title":"A new version"}`, fmt.Sprintf(retry, `{"attempt":1,"error":{"message":"Rate limited"}}`), fmt.Sprintf(retry, "null"),
				fmt.Sprintf(retry, `{"attempt":2,"error":{"message":"Rate limited"}}`), fmt.Sprintf(retry, `{"attempt":3,"error":{"message":"No network"}}`), fmt.Sprintf(chunk, "m", "ok"), fmt.Sprintf(retry, `{"attempt":1,"error":{"message":"No network"}}`)},
			[]string{"notice p-1 OpenCode: A new version", "notice p-2 OpenCode waits: Rate limited It tries again by itself.", "notice p-3 OpenCode waits: No network It tries again by itself.",
				"agent_message_chunk m ok", "notice p-4 OpenCode waits: No network It tries again by itself."}},
		{"a model that writes what Gemini CLI says of its mode", []string{fmt.Sprintf(chunk, "m", "[MODE_UPDATE] yolo")}, []string{"agent_message_chunk m [MODE_UPDATE] yolo"}},
		{"what is not of the conversation",
			[]string{`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"an echo"}}`, `{"sessionUpdate":"usage_update","used":1,"size":2}`,
				`{"sessionUpdate":"available_commands_update","availableCommands":[]}`, `{"sessionUpdate":"current_mode_update","currentModeId":"plan"}`,
				`{"sessionUpdate":"session_info_update","_meta":{"retry":1}}`, `{"sessionUpdate":"something_new"}`}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, _ := contract.AgentProfileOf("opencode")
			s := inReply(t, p)
			for _, raw := range c.updates {
				u := fields(t, raw)
				own := str(u["messageId"]) + str(u["toolCallId"])
				if out := s.take(u); out != nil && own != "" && !s.used[str(out["messageId"])+str(out["toolCallId"])] {
					t.Errorf("an update left with the id %s%s, which the record does not have", out["messageId"], out["toolCallId"])
				}
			}
			s.flush()
			got := recorded(t, s)
			if !slices.Equal(got, c.want) {
				t.Errorf("recorded\n%s\nnot\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// §6.2 with stream.md §8.7: neither the record nor the live updates have the contents of a never-synced file, however the
// call names it, and also when only an earlier update did.
func TestNeverSyncedContents(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	const diff = `"content":[{"type":"diff","path":"/w/.env.local","oldText":"PLANTED","newText":"PLANTED"}]`
	result := `"rawOutput":"PLANTED",` + fmt.Sprintf(output, "PLANTED")
	for name, c := range map[string]struct{ about, result string }{
		"location":        {`"locations":[{"path":"/w/app/.env"}]`, result},
		"command":         {`"rawInput":{"command":"cat .env | head"}`, result},
		"any input":       {`"rawInput":{"target":"/w/id_rsa"}`, result},
		"diff":            {diff, result},
		"diff at the end": {`"kind":"edit"`, diff},
		"title alone":     {`"title":"cat .env"`, result},
		"of a commit":     {`"rawInput":{"command":"git show HEAD:.env"}`, result},
	} {
		t.Run(name, func(t *testing.T) {
			s := inReply(t, p)
			var live []byte
			for _, raw := range []string{`{"sessionUpdate":"tool_call","toolCallId":"c","title":"look",` + c.about + `}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"c","status":"completed",` + c.result + `}`} {
				out, _ := json.Marshal(s.take(fields(t, raw)))
				live = append(live, out...)
			}
			params := fields(t, `{"sessionId":"x","toolCall":{"toolCallId":"c","rawInput":{"content":"PLANTED"}}}`)
			s.asks(params)
			asked, _ := json.Marshal(params)
			raw, _ := os.ReadFile(s.a.recordPath(s.id))
			for where, text := range map[string][]byte{"record": raw, "live updates": live, "question": asked} {
				if bytes.Contains(text, []byte("PLANTED")) || !bytes.Contains(text, []byte(hidden)) {
					t.Errorf("the %s: %s", where, text)
				}
			}
		})
	}
}

// §6.2: which files' contents stay on the device: also those behind a link of the project, every agent's sign-in, and what
// Lunafold keeps itself.
func TestPrivateFiles(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	s := inReply(t, p)
	home := s.a.o.Home
	s.cwd = filepath.Join(home, "dev/app")
	put(t, home, map[string]string{".codex/auth.json": "{}", ".codex/AGENTS.md": "x", ".claude/skills/x/SKILL.md": "x", "dev/app/.env": "A=1", "dev/app/notes.txt": "x", "dev/app/.claude/x": "x"})
	for link, to := range map[string]string{"config.txt": ".env", "docs": "../../.codex", "text.txt": "notes.txt"} {
		if err := os.Symlink(to, filepath.Join(s.cwd, link)); err != nil {
			t.Fatal(err)
		}
	}
	for about, want := range map[string]bool{
		`"title":"cat config.txt"`:                                    true,
		`"rawInput":{"path":"docs/auth.json"}`:                        true,
		`"rawInput":{"pattern":"token","path":"docs"}`:                true,
		`"locations":[{"path":"` + s.cwd + `/docs/auth.json"}]`:       true,
		`"rawInput":{"command":"cat ~/.codex/auth.json"}`:             true,
		`"rawInput":{"command":"ls $HOME/.codex"}`:                    true,
		`"title":"cat ../../.gemini/oauth_creds.json"`:                true,
		`"title":"cat /home/other/.claude/.credentials.json"`:         true,
		`"title":"sqlite3 ~/.local/share/opencode/opencode.db-wal"`:   true,
		`"locations":[{"path":"` + s.a.recordPath(s.id) + `"}]`:       true,
		`"title":"cat text.txt notes.txt"`:                            false,
		`"title":"ls . .claude docs/AGENTS.md ~/.claude/skills"`:      false,
		`"rawInput":{"command":"npm test","description":"not .env"}`:  false,
		`"rawInput":{"path":"notes.txt","content":"see config.txt"}`:  false,
		`"content":[{"type":"diff","path":"a","newText":"a .env b"}]`: false,
	} {
		c := &call{about: fields(t, "{"+about+"}")}
		c.result = c.about["content"]
		if got := s.namesSecret(c); got != want {
			t.Errorf("%s: %v", about, got)
		}
	}
}

// A question goes out after what came before it is in the record: an answer can take hours.
func TestQuestionComesAfterItsCall(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	s := inReply(t, p)
	s.take(fields(t, fmt.Sprintf(chunk, "m", "I will write it")))
	s.take(fields(t, `{"sessionUpdate":"tool_call","toolCallId":"c","title":"write","status":"pending"}`))
	params := fields(t, `{"sessionId":"ses_1","toolCall":{"toolCallId":"c","title":"src/cart.ts","content":[{"type":"diff","path":"src/cart.ts","newText":"x"}]}}`)
	s.asks(params)
	want := []string{"agent_message_chunk m I will write it", "tool_call c src/cart.ts src/cart.ts"}
	if got := recorded(t, s); !slices.Equal(got, want) {
		t.Errorf("recorded %q", got)
	}
	if str(params["sessionId"]) != testSession {
		t.Errorf("the question is of session %s", params["sessionId"])
	}
	// how OpenCode ends a call that the owner refused: it keeps the name that the owner saw
	s.take(fields(t, `{"sessionUpdate":"tool_call_update","toolCallId":"c","status":"failed","title":"write",`+fmt.Sprintf(output, "refused")+`}`))
	if got := recorded(t, s); !slices.Equal(got, append(want, "tool_call_update c failed refused")) {
		t.Errorf("after the answer: %q", got)
	}
}

// An agent can ask before it says anything else of a call, and say nothing more of one that the owner refused.
func TestQuestionBeforeItsCall(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	s := inReply(t, p)
	s.used["c"] = true // of an earlier process, which counted its calls the same way
	params := fields(t, `{"toolCall":{"toolCallId":"c","title":"cat .env","status":"pending","rawInput":{"command":"cat .env","why":"PLANTED"}}}`)
	s.asks(params)
	want := []string{`tool_call 2-c cat .env "` + hidden + `" ` + hidden}
	if got, asked := recorded(t, s), fields(t, string(params["toolCall"])); !slices.Equal(got, want) || str(asked["toolCallId"]) != "2-c" || str(asked["rawInput"]) != hidden {
		t.Errorf("recorded %q, asked %s", got, params["toolCall"])
	}
	s.take(fields(t, `{"sessionUpdate":"tool_call_update","toolCallId":"c","status":"failed",`+fmt.Sprintf(output, "PLANTED")+`}`))
	if got := recorded(t, s); !slices.Equal(got, append(want, "tool_call_update 2-c failed "+hidden)) {
		t.Errorf("after the answer: %q", got)
	}
}

// §6.1: which reply that ended by itself had no answer in it.
func TestSilentReply(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	const asks = `{"toolCall":{"toolCallId":"c","title":"ls","rawInput":{"command":"ls"}}}`
	for what, c := range map[string]struct {
		update string
		silent bool
	}{
		"nothing":                     {"", true},
		"only that something changed": {`{"sessionUpdate":"session_info_update","updatedAt":"2026-12-25T00:38:09.754Z"}`, true}, // Cline, whose model refused
		"only numbers":                {`{"sessionUpdate":"usage_update","used":1,"size":2}`, true},
		"only options":                {`{"sessionUpdate":"config_option_update","configOptions":[]}`, true},
		"a word":                      {fmt.Sprintf(chunk, "m", "Done."), false},
		"a thought":                   {fmt.Sprintf(thought, "m", "Hm."), false},
		"a step":                      {`{"sessionUpdate":"tool_call","toolCallId":"c","title":"ls","status":"pending"}`, false},
		"a title":                     {`{"sessionUpdate":"session_info_update","title":"Cart totals"}`, false},
		"another mode":                {`{"sessionUpdate":"current_mode_update","currentModeId":"plan"}`, false},
		"a question that he refused":  {asks, false},
	} {
		s := inReply(t, p)
		switch {
		case c.update == asks:
			s.asks(fields(t, asks))
		case c.update != "":
			s.take(fields(t, c.update))
		}
		if got := s.end("end_turn"); got != c.silent {
			t.Errorf("%s: silent %v", what, got)
		}
	}
	if inReply(t, p).end(stopCancelled) {
		t.Error("a reply that he stopped is a silent one")
	}
}

// agents.md §2.4: the client records a mode that it set itself, so only another one is news to it, and one that the agent
// went to although it then refused the change.
func TestReportOfASetMode(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	const (
		mode    = `{"sessionUpdate":"current_mode_update","currentModeId":"%s"}`
		options = `{"sessionUpdate":"config_option_update","configOptions":[{"id":"mode","category":"mode","currentValue":"%s"}]}`
	)
	for what, c := range map[string]struct {
		says    string
		refuses bool
		told    []string
	}{
		"nothing":                       {"", false, nil},
		"the mode":                      {fmt.Sprintf(mode, "plan"), false, nil},
		"the mode, by its options":      {fmt.Sprintf(options, "plan"), false, nil},
		"another mode":                  {fmt.Sprintf(mode, "auto"), false, []string{"auto"}},
		"nothing, and refuses":          {"", true, nil},
		"the mode, and refuses":         {fmt.Sprintf(mode, "plan"), true, []string{"plan"}},
		"the mode by options, and that": {fmt.Sprintf(options, "plan"), true, []string{"plan"}},
	} {
		out, client := io.Pipe()
		x := &proxy{stdin: nopCloser{io.Discard}, outW: client, waiting: map[int64]func(json.RawMessage, *rpcError){}, s: inReply(t, p)}
		x.s.agent = "ses_1"
		told := make(chan []string)
		go func() {
			var modes []string
			for d := json.NewDecoder(out); ; {
				var m struct {
					Params struct {
						Update struct{ CurrentModeID string }
					}
				}
				if d.Decode(&m) != nil {
					told <- modes
					return
				}
				modes = append(modes, m.Params.Update.CurrentModeID)
			}
		}()
		var failed *rpcError
		x.change(x.s, "plan", func(err *rpcError) { failed = err })
		if c.says != "" {
			x.fromAgent(message{Method: "session/update", Params: json.RawMessage(`{"sessionId":"ses_1","update":` + c.says + `}`)})
		}
		answer := message{ID: json.RawMessage("1"), Result: json.RawMessage(`{}`)}
		if c.refuses {
			answer = message{ID: answer.ID, Error: failure(contract.ACPInternalError, "no")}
		}
		x.fromAgent(answer)
		_ = client.Close()
		if got := <-told; !slices.Equal(got, c.told) || (failed != nil) != c.refuses {
			t.Errorf("%s: told %q, error %v", what, got, failed)
		}
	}
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// An agent that speaks before the first prompt: the record still begins with its start.
func TestAgentSpeaksFirst(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	s := &session{a: newAdapter(t, p), id: testSession, cwd: "/w/app", unsaved: true, ready: true, used: map[string]bool{}, calls: map[string]*call{}}
	s.take(fields(t, fmt.Sprintf(chunk, "m", "Welcome")))
	s.flush()
	s.inMode("build")
	list, _ := s.a.ListLocal(t.Context())
	raw, _ := os.ReadFile(s.a.recordPath(s.id))
	const start = `{"type":"session"`
	if len(list) != 1 || list[0].CwdAbs != "/w/app" || !bytes.HasPrefix(raw, []byte(start)) || bytes.Count(raw, []byte(start)) != 1 || !slices.Equal(recorded(t, s), []string{"agent_message_chunk m Welcome"}) {
		t.Errorf("listed %+v, recorded %s", list, raw)
	}
}

// A message in many parts is as long as one line may be at most: the part that is too much is left out, and the agent ends.
func TestAMessageThatNeverEnds(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	s := inReply(t, p)
	part := strings.Repeat("x", contract.AgentLineMaxBytes/4)
	for i := range 5 {
		if s.take(fields(t, fmt.Sprintf(chunk, "m", part))); s.tooMuch != (i == 4) {
			t.Fatalf("after part %d: %v", i+1, s.tooMuch)
		}
	}
	if got := s.talk.text.Len(); got != contract.AgentLineMaxBytes {
		t.Errorf("it holds %d bytes", got)
	}
}

// agent-profiles.md §6.3, §7: what an agent gets when a conversation comes before a prompt that it could take for a command.
func TestPromptBehindAHandover(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	s := inReply(t, p)
	if _, err := s.compose([]json.RawMessage{textBlock("and this")}); err == nil {
		t.Error("a prompt went out while a reply runs")
	}
	s.running, s.missing = false, make([]contract.CanonicalEventInput, 1)
	s.a.o.Handover = func(in contract.HandoverInput) (contract.Handover, error) { // a key that only the finished text has in one piece
		return contract.Handover{Form: contract.HandoverWhole, Text: in.SessionID + " so far: sk-ant-api03-" + strings.Repeat("a", 40)}, nil
	}
	got, _ := s.compose([]json.RawMessage{textBlock("/go")})
	want := []json.RawMessage{json.RawMessage(`{"annotations":{"audience":["assistant"]},"text":"` + testSession + ` so far: [redacted:anthropic_key]","type":"text"}`), textBlock(contract.BasicPromptLine), textBlock("/go")}
	if !slices.EqualFunc(got, want, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) {
		t.Errorf("the agent got %s", got)
	}
}

// agent-profiles.md §7: a first prompt that the engine sent with a handover shows a notice and the user's words, and these
// words alone name the session.
func TestRecordAfterAHandover(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	h, err := handover.Build(contract.HandoverInput{Agent: "Claude", Events: []contract.CanonicalEventInput{
		{EventKey: "msg:p0:0", Type: contract.EventACPUpdate, Data: json.RawMessage(`{"update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"the old words"},"messageId":"p0"},"source":"transcript"}`)}}})
	if err != nil || h.Text == "" {
		t.Fatal(err)
	}
	a := newAdapter(t, p)
	for want, blocks := range map[string][]json.RawMessage{
		"sys:p msg:p:1": {textBlock(h.Text), textBlock("my prompt")},
		"sys:p msg:p:0": {textBlock(h.Text + "my prompt")},
	} {
		line := contract.AgentRecordLine{Type: contract.RecordPrompt, ID: "p", Content: blocks}
		raw, err := json.Marshal(line)
		if err != nil {
			t.Fatal(err)
		}
		events, err := a.events(&line, raw, &place{})
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, ev := range events {
			keys = append(keys, ev.EventKey)
			if strings.Contains(string(ev.Data), "the old words") {
				t.Errorf("the user said %s", ev.Data)
			}
		}
		if strings.Join(keys, " ") != want || !strings.Contains(string(events[0].Data), handover.Notice) || !strings.Contains(string(events[1].Data), `"my prompt"`) {
			t.Errorf("want %s, got %v", want, keys)
		}
		f := facts{}
		f.add(&contract.AgentRecordLine{Type: contract.RecordPrompt, ID: "o", Content: []json.RawMessage{textBlock(h.Text), textBlock(handover.GoOn)}})
		f.add(&line)
		if f.first != "my prompt" {
			t.Errorf("the session is called %q", f.first)
		}
	}
}

// agent-profiles.md §2, §2.1: the variables of one start bring no credential, and none that the profile never sets.
func TestVariablesOfAStart(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	p.ACP.NeverSet = []string{"NEVER"}
	a := newAdapter(t, p)
	a.o.Environ = func() []string { return []string{"ANTHROPIC_API_KEY=sk-ant-api03-mine"} }
	env, err := a.env(t.Context(), contract.SpawnOptions{ExtraEnv: []string{"GIVEN=1", "NEVER=1", "ANTHROPIC_API_KEY=sk-ant-api03-other", "LUNAFOLD_X=1"}})
	if err != nil {
		t.Fatal(err)
	}
	for kv, want := range map[string]bool{"GIVEN=1": true, "NEVER=1": false, "ANTHROPIC_API_KEY=sk-ant-api03-mine": true, "LUNAFOLD_X=1": false} {
		if slices.Contains(env, kv) != want {
			t.Errorf("%s: %v", kv, !want)
		}
	}
}

// A project's tools stand first on the PATH of an agent on a machine (environment.md §10.5).
func TestProjectPathOfAStart(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	a := newAdapter(t, p)
	a.o.Role = contract.DeviceMachine
	a.o.Environ = func() []string { return []string{"PATH=/usr/bin", "HOME=/home/luna"} }
	const path = "PATH=/run/lunafold/path/0123456789abcdef/node/bin:/usr/bin"
	env, err := a.env(t.Context(), contract.SpawnOptions{ExtraEnv: []string{path}})
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.DeleteFunc(env, func(kv string) bool { return !strings.HasPrefix(kv, "PATH=") }); !slices.Equal(got, []string{path}) {
		t.Fatalf("%q", got)
	}
}

// A machine's runner is root, and its agent never is.
func TestNeverRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root could start an agent as root")
	}
	p, _ := contract.AgentProfileOf("opencode")
	o := newAdapter(t, p).o
	o.Role = contract.DeviceMachine
	for _, owner := range []*contract.FileOwner{nil, {}} {
		if o.Owner = owner; !contract.IsCode(func() error { _, err := New(o); return err }(), contract.CodeInvalidRequest) {
			t.Errorf("an adapter for the user %+v", owner)
		}
	}
}

// A record that lost its last line's end, and one that cannot be written.
func TestDamagedRecord(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	s := inReply(t, p)
	path := s.a.recordPath(s.id)
	whole, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(slices.Clone(whole), `{"type":"end","at":1,"id":"p","stopR`...), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.load(); !ok || err != nil {
		t.Fatalf("load: %v %v", ok, err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, whole) {
		t.Errorf("the half line is still there: %s", got)
	}
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	s.running = false
	if _, err := s.compose([]json.RawMessage{textBlock("hello")}); err == nil || strings.Contains(err.Message, path) || s.running {
		t.Errorf("a prompt that cannot be recorded: %+v", err)
	}
}

// opencode debug agents, as 2.6.6 prints it: Lunafold's rules must be the last that matter.
func TestOtherRules(t *testing.T) {
	p, _ := contract.AgentProfileOf("opencode")
	_, settings, _ := p.SettingsFor(contract.DeviceLaptop)
	var ours struct {
		Agents map[string]struct{ Permissions []rule }
	}
	if err := json.Unmarshal(settings, &ours); err != nil {
		t.Fatal(err)
	}
	printed := func(change func(id string, rules []rule) []rule) []byte {
		var out []map[string]any
		for id, a := range ours.Agents {
			rules := append([]rule{{"*", "*", "allow"}}, a.Permissions...)
			out = append(out, map[string]any{"id": id, "permissions": change(id, rules)})
		}
		raw, _ := json.Marshal(out)
		return raw
	}
	const all = "build, plan"
	for name, c := range map[string]struct {
		change func(id string, rules []rule) []rule
		want   string
	}{
		"in force":          {func(_ string, r []rule) []rule { return r }, ""},
		"refusals after it": {func(_ string, r []rule) []rule { return append(r, rule{"shell", "rm *", "deny"}) }, ""},
		"an allow after it": {func(_ string, r []rule) []rule {
			return append(r, rule{"shell", "*", "allow"}, rule{"x", "*", "deny"})
		}, all},
		"one of ours is missing": {func(id string, r []rule) []rule {
			if id == "plan" {
				return slices.Delete(r, 1, 2)
			}
			return r
		}, "plan"},
		"none of ours": {func(_ string, r []rule) []rule { return r[:1] }, all},
	} {
		if got := otherRules(settings, printed(c.change)); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := otherRules(settings, []byte("not JSON")); got != "every agent" {
		t.Errorf("no JSON: %q", got)
	}
}

// environment.md §10.6: an agent of the list can make its title of the server's words in front of the first message, so its
// title is not the session's there. OpenCode keeps such a block out of it.
func TestATitleOfTheServersWords(t *testing.T) {
	for kind, shown := range map[string]bool{"opencode": true, "goose": false} {
		p, _ := contract.AgentProfileOf("opencode")
		if kind != p.Kind {
			p.Kind, p.Listed = kind, &contract.ListedAgent{}
		}
		s := inReply(t, p)
		s.a.o.Note = func() string { return "This machine is a server." }
		s.running = false
		if got, err := s.compose([]json.RawMessage{textBlock("go")}); err != nil || len(got) != 2 {
			t.Fatalf("%s got %s: %v", kind, got, err)
		}
		s.take(fields(t, `{"sessionUpdate":"session_info_update","title":"A server"}`))
		if got := recorded(t, s); slices.ContainsFunc(got, func(u string) bool { return strings.HasPrefix(u, "session_info_update") }) != shown {
			t.Errorf("%s: the record has %q", kind, got)
		}
	}
}

// Goose's answer to session/new before anybody set a provider up, as version 1.64.0 gave it, is a sign-in error (§6.1).
func TestGooseWithoutProvider(t *testing.T) {
	err := &rpcError{Code: -32603, Message: "Internal error", Data: json.RawMessage(`"Configuration value not found: GOOSE_PROVIDER"`)}
	if got := signIn(err); got.Code != acpAuthRequired {
		t.Errorf("%+v", got)
	}
	if err.Data = json.RawMessage(`"Configuration value not found: OTHER"`); signIn(err) != err {
		t.Error("another error counts as a missing sign-in")
	}
}
