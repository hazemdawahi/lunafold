package engine

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// alreadyRan is the CR-3 check (handoff.md §11 rule 7) for a prompt delivered in an earlier
// epoch: it ran when a user record with its text follows the last turn.started the router knows.
// cut reports whether that turn did not end in the transcript (a continuation is needed).
func (s *session) alreadyRan(p contract.QueuedPrompt) (ran, cut bool) {
	ts, tsErr := s.e.d.Adapter.TurnState(s.ctx, s.id)
	if tsErr == nil && (ts == contract.TurnMidTurn || ts == contract.TurnAwaitingPermission) {
		// Prompts are delivered only between turns: a cut turn in the transcript is this prompt's.
		return true, true
	}
	users, err := s.transcriptUsers(s.ctx)
	if err != nil || len(users) == 0 {
		return false, false
	}
	known, err := s.e.d.Events.KnownKeys(s.ctx, s.id)
	if err != nil {
		s.e.log.Info("event keys unavailable; the re-queued prompt runs", "sessionId", s.id, "code", string(contract.CodeOf(err)))
		return false, false
	}
	lastStart := int64(-1)
	for k, info := range known {
		if strings.HasPrefix(k, "turn:") && strings.HasSuffix(k, ":start") && !info.Retracted && info.Seq > lastStart {
			lastStart = info.Seq
		}
	}
	text := promptText(p.Content)
	for i := len(users) - 1; i >= 0; i-- {
		if !users[i].follows(known, lastStart) {
			break // this record and the earlier ones precede the router's last turn.started
		}
		if users[i].text == text {
			return true, tsErr != nil || ts != contract.TurnIdle
		}
	}
	return false, false
}

// userRecord is one user prompt record of the transcript (agents.md §3.3: one
// user_message_chunk per text or image block, keys msg:<uuid>:<n>).
type userRecord struct {
	keys  []string
	texts []string
	text  string
}

// follows reports whether the record comes after the router's last turn.started: the router does
// not have it yet, or has it with a higher seq.
func (u userRecord) follows(known map[string]contract.EventKeyInfo, lastStart int64) bool {
	for _, k := range u.keys {
		info, ok := known[k]
		if !ok || info.Retracted || info.Seq > lastStart {
			return true
		}
	}
	return false
}

// transcriptUsers maps the session's local transcript through the adapter and returns its user
// prompt records in file order.
func (s *session) transcriptUsers(ctx context.Context) ([]userRecord, error) {
	files, err := s.e.d.Adapter.Locate(ctx, s.id)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(files.Transcript)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	res, err := s.e.d.Adapter.Tail(f, st.Size(), contract.TailCheckpoint{})
	if err != nil {
		return nil, err
	}
	var out []userRecord
	at := map[string]int{}
	for _, ev := range res.Events {
		if ev.Type != contract.EventACPUpdate {
			continue
		}
		var d struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				MessageID     string `json:"messageId"`
				Content       struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"update"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || d.Update.SessionUpdate != "user_message_chunk" {
			continue
		}
		i, ok := at[d.Update.MessageID]
		if !ok {
			i = len(out)
			at[d.Update.MessageID] = i
			out = append(out, userRecord{})
		}
		out[i].keys = append(out[i].keys, ev.EventKey)
		if d.Update.Content.Type == "text" {
			out[i].texts = append(out[i].texts, d.Update.Content.Text)
			out[i].text = strings.Join(out[i].texts, "\n")
		}
	}
	return out, nil
}
