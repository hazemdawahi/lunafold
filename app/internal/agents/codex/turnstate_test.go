package codex

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The last turn of the file decides, from the owner's words on. Each file grows line by line under one adapter, as Codex
// writes it.
func TestTurnState(t *testing.T) {
	const idle, mid = contract.TurnIdle, contract.TurnMidTurn
	type step struct {
		event string
		want  contract.TurnState
	}
	start := func(turn string) string { return `{"type":"task_started","turn_id":"` + turn + `"}` }
	const words = `{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"Hi"}]}}`
	command := `{"type":"item_completed","turn_id":"a","item":{"type":"CommandExecution","id":"c1","command":["ls"],"status":"failed","exit_code":-1}}`
	for name, steps := range map[string][]step{
		"ended":                        {{start("a"), idle}, {words, mid}, {command, mid}, {`{"type":"task_complete","turn_id":"a","last_agent_message":"Hi"}`, idle}, {start("b"), idle}, {words, mid}},
		"stopped":                      {{start("a"), idle}, {words, mid}, {`{"type":"turn_aborted","turn_id":"a","reason":"interrupted"}`, idle}, {command, idle}},
		"ended with an error":          {{start("a"), idle}, {words, mid}, {`{"type":"task_complete","turn_id":"a","error":{"message":"no"}}`, idle}},
		"killed, then gone on with":    {{start("a"), idle}, {words, mid}, {start("b"), idle}, {words, mid}, {`{"type":"task_complete","turn_id":"b"}`, idle}},
		"killed before the words":      {{start("a"), idle}, {`{"type":"token_count","info":null}`, idle}},
		"the end of an earlier turn":   {{start("a"), idle}, {start("b"), idle}, {words, mid}, {`{"type":"turn_aborted","turn_id":"a","reason":"replaced"}`, mid}},
		"the newer names":              {{`{"type":"turn_started","turn_id":"a"}`, idle}, {words, mid}, {`{"type":"turn_complete","turn_id":"a"}`, idle}},
		"the first versions":           {{`{"type":"task_started","model_context_window":1}`, idle}, {`{"type":"user_message","message":"Hi"}`, mid}, {`{"type":"task_complete","last_agent_message":null}`, idle}},
		"an end without the turn's id": {{start("a"), idle}, {words, mid}, {`{"type":"turn_aborted","turn_id":null,"reason":"interrupted"}`, idle}},
		"a text about turns":           {{`{"type":"agent_message","message":"\"task_started\""}`, idle}, {`{"type":"note","about":"task_started"}`, idle}},
	} {
		t.Run(name, func(t *testing.T) {
			h := testFilesAt(t)
			l := testFilesNew(false, testFilesSid, testFilesCwd)
			path := h.write(testFilesName(testFilesSid), l.String())
			check := func(what string, want contract.TurnState) {
				t.Helper()
				if got, err := h.a.TurnState(t.Context(), testFilesSid); err != nil || got != want {
					t.Errorf("%s: %s %v, want %s", what, got, err, want)
				}
			}
			before := contract.TurnIdle
			check("before the first turn", before)
			for i, s := range steps {
				line := l.event(s.event).lines[i+1]
				h.grow(path, line[:len(line)-1])
				check("half of "+s.event, before)
				h.grow(path, "\n")
				check(s.event, s.want)
				before = s.want
			}
			h.a.files = files{}
			check("read at once", before)
		})
	}
	if got, err := testFilesAt(t).a.TurnState(t.Context(), testFilesSid); got != contract.TurnUnknown || !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("a session that is not here: %s %v", got, err)
	}
}
