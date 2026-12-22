package basic

import (
	"encoding/json"
	"regexp"
)

// What only Gemini CLI does, as version 0.74.1 did it.

// It answers session/set_mode after a message of its own that names the mode, "[MODE_UPDATE] plan", and sends no
// current_mode_update (packages/cli/src/acp/acpSession.ts, handleApprovalModeChanged). A model can write the same words, so
// they count only while Lunafold itself sets that mode; at any other time they are a message like others.
const modeMessage = "[MODE_UPDATE] "

// echoesMode reports whether a message is the agent's word for the mode that is being set.
func (s *session) echoesMode(u map[string]json.RawMessage) bool {
	var b struct{ Text string }
	_ = json.Unmarshal(u["content"], &b)
	return s.asked != "" && b.Text == modeMessage+s.asked
}

// notTyped is how a message begins that Gemini CLI wrote itself in the user's place: its context at the start, what a hook
// adds, and one for the answer of each tool. A load replays them among the user's (streamHistory).
var notTyped = regexp.MustCompile(`^\s*(<session_context>|<hook_context>|\[Function Response: )`)

// wrongKey reports the answer to a key that Google does not take: an error 400, as for a request that is wrong.
func wrongKey(err *rpcError) bool {
	return err.Code == 400 && keyRefused.MatchString(err.Message)
}

var keyRefused = regexp.MustCompile(`(?i)API[ _]key[ _](not valid|invalid|expired)`)

// spoilt reports an error 400 for the conversation itself, such as one tool's answer that is too large for the model. The
// agent's own session holds it for good, so it would answer every later prompt the same way.
func spoilt(err *rpcError) bool { return err.Code == 400 && !wrongKey(err) }
