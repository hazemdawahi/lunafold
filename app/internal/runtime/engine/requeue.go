package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// alreadyRan is the CR-3 check (handoff.md §11 rule 7) for a prompt of the queue that was delivered in an earlier
// epoch: it ran when the conversation has it after the last reply that began before this lease. cut reports whether its
// reply did not end there (a continuation is needed). An error: the session leaves, and nothing is known.
func (s *session) alreadyRan(p contract.QueuedPrompt) (ran, cut bool, err error) {
	ts, err := s.ag.Adapter.TurnState(s.ctx, s.id)
	if err == nil && (ts == contract.TurnMidTurn || ts == contract.TurnAwaitingPermission) && !s.ag.simple() {
		// The queue waits for a cut reply, and its prompts are delivered only between turns: a cut turn in the
		// transcript is this prompt's, unless it is one from before the last reply that the router knows of. This
		// prompt waited for its project then (awaitReady), and its agent never had it. Not for a simple agent: nothing goes
		// on with its cut reply by itself, which stays without an end in the record.
		waited := false
		own, stays := s.look()
		err := s.e.askAgain(s.ctx, s.id, stays, func(error) bool { return true }, func() error {
			users, old, _, err := s.e.messages(s.ctx, s.ag, s.id, "", own)
			waited = old > 0 && old == len(users)
			return err
		})
		return !waited && err == nil, !waited && err == nil, err
	}
	return s.findMessage(p, "")
}

// look is what a search in the conversation goes by: the replies that began under this lease, and whether the session is
// still here.
func (s *session) look() (own []string, stays func() bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.began), func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.phase == phaseReady && s.leavesLocked() == nil && (s.turn == nil || !s.turn.cut.Load())
	}
}

// findMessage looks for the message p in the conversation that is here, after the start of the reply from, the one that
// first began with it ("": after the last start before this lease). cut: its reply did not end there. It never guesses
// (D-604): while it cannot know, it asks again for as long as the session stays here; the error says that it left.
func (s *session) findMessage(p contract.QueuedPrompt, from string) (found, cut bool, err error) {
	own, stays := s.look()
	return s.e.findMessage(s.ctx, s.id, p, from, own, stays)
}

// findMessage is session.findMessage for the session sid; own are the replies that began under this lease, and stays
// reports whether the session is still here.
func (e *Engine) findMessage(ctx context.Context, sid string, p contract.QueuedPrompt, from string, own []string, stays func() bool) (found, cut bool, err error) {
	err = e.askAgain(ctx, sid, stays, func(error) bool { return true }, func() error {
		found, cut, err = e.lookFor(ctx, sid, p, from, own)
		return err
	})
	return found, cut, err
}

// askAgain asks until an answer comes, or an error that no later try changes (again), with the reconnect* backoff and for
// as long as the session sid stays here; its error is then the last one.
func (e *Engine) askAgain(ctx context.Context, sid string, stays func() bool, again func(error) bool, ask func() error) error {
	wait := contract.ReconnectBaseMs * time.Millisecond
	for {
		err := ask()
		if err == nil || ctx.Err() != nil || !again(err) || !stays() {
			return err
		}
		e.log.Info("what a message needs could not be read; asking again", "sessionId", sid, "code", string(contract.CodeOf(err)))
		if e.sleep(ctx, wait) != nil || !stays() {
			return err
		}
		wait = min(wait*contract.ReconnectFactor, contract.ReconnectMaxMs*time.Millisecond)
	}
}

// lookFor is one search of findMessage; an error says that this one could not tell.
func (e *Engine) lookFor(ctx context.Context, sid string, p contract.QueuedPrompt, from string, own []string) (found, cut bool, err error) {
	ag := e.agentOf(sid)
	users, old, interrupted, err := e.messages(ctx, ag, sid, from, own)
	if err != nil {
		return false, false, err
	}
	for _, u := range slices.Backward(users[old:]) {
		if e.isMessage(ag, u, p.Content) {
			ts, err := ag.Adapter.TurnState(ctx, sid)
			return true, err != nil || ts != contract.TurnIdle || interrupted, nil
		}
	}
	return false, false, nil
}

// messages are the messages of the conversation of ag that is here, none when there is none or when the router does not say
// what it knows of the session. The first old of them were there before the start of the reply from ("": before the last start
// before this lease); own are the replies that began under it. interrupted: transcriptUsers, and what a simple agent's record
// says in its place.
func (e *Engine) messages(ctx context.Context, ag Agent, sid, from string, own []string) (users []userRecord, old int, interrupted bool, err error) {
	users, interrupted, err = transcriptUsers(ctx, ag.Adapter, sid)
	interrupted = interrupted || ag.interrupted(ctx, sid)
	if errors.Is(err, fs.ErrNotExist) || contract.IsCode(err, contract.CodeNotFound) || contract.IsCode(err, contract.CodeSessionNotFound) {
		return nil, 0, false, nil
	}
	if err != nil || len(users) == 0 {
		return nil, 0, false, err
	}
	known, err := e.d.Events.KnownKeys(ctx, sid)
	if refused := new(contract.Error); errors.As(err, &refused) && !sendAgain(err) {
		return nil, 0, false, nil // the router says no, and would again: the message goes, with a look first
	}
	if err != nil {
		return nil, 0, false, err
	}
	start := int64(-1)
	if first, ok := known[contract.TurnStartEventKey(from)]; ok && from != "" && !first.Retracted {
		start = first.Seq
	} else {
		for k, info := range known {
			id, isStart := strings.CutSuffix(k, ":start")
			id, isTurn := strings.CutPrefix(id, "turn:")
			if isStart && isTurn && !info.Retracted && info.Seq > start && !slices.Contains(own, id) {
				start = info.Seq
			}
		}
	}
	for i, u := range slices.Backward(users) {
		if !u.follows(known, start) {
			return users, i + 1, interrupted, nil // this record and the earlier ones were there before that start
		}
	}
	return users, 0, interrupted, nil
}

// isMessage reports whether u, of a session of ag, is the message content (holds), for a simple agent also as its record
// has it.
func (e *Engine) isMessage(ag Agent, u userRecord, content []contract.PromptContentBlock) bool {
	recorded := e.recorded(ag, content)
	return u.holds(content) || recorded != nil && u.holds(recorded)
}

// recordedImage stands for a picture in the record of a simple agent (agent-profiles.md §6.2).
const recordedImage = "[image]"

// recorded is a message as the record that Lunafold keeps for a simple agent has it: without its secrets, and with a word
// in the place of each picture. nil for an agent with a transcript of its own, which has the message as it was sent.
func (e *Engine) recorded(ag Agent, content []contract.PromptContentBlock) []contract.PromptContentBlock {
	if !ag.simple() {
		return nil
	}
	out := make([]contract.PromptContentBlock, 0, len(content))
	for _, b := range content {
		text := promptText([]contract.PromptContentBlock{b})
		if text == "" {
			var block struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(b, &block) != nil || block.Type != "image" {
				continue
			}
			text = recordedImage
		} else if e.d.RedactText != nil {
			text = e.d.RedactText(text)
		}
		out = append(out, contract.TextBlock(text))
	}
	return out
}

// sentAgain is the message content as an agent gets it a second time: with the sentence that asks for a look first, which
// names the paths that may be old, in a block of its own. Behind a command it is part of the command's text: agents run
// one only from a message that begins and ends with it (handoff.md §11 rule 7).
func sentAgain(content []contract.PromptContentBlock, old []string) []contract.PromptContentBlock {
	if n := len(content); n > 0 && isCommand(promptText(content[n-1:])) {
		return append(slices.Clone(content[:n-1]), contract.TextBlock(terminalText(content[n-1:], old)))
	}
	return append(slices.Clone(content), contract.TextBlock(contract.SentAgainText+contract.OldFilesText(old)))
}

// withComing is the message content with the sentence about big files that are on their way, where sentAgain has its own.
func withComing(content []contract.PromptContentBlock, coming string) []contract.PromptContentBlock {
	n := len(content)
	switch {
	case coming == "":
		return content
	case n > 0 && isCommand(promptText(content[n-1:])):
		return append(slices.Clone(content[:n-1]), contract.TextBlock(promptText(content[n-1:])+coming))
	}
	return append(slices.Clone(content), contract.TextBlock(strings.TrimSpace(coming)))
}

// comingStart is how the sentence of withComing begins, whatever files it names.
var comingStart, _, _ = strings.Cut(strings.TrimSpace(contract.ComingFilesText([]contract.ComingFile{{}})), ":")

// terminalText is sentAgain for a terminal, whose claude takes one text.
func terminalText(content []contract.PromptContentBlock, old []string) string {
	text, gap := promptText(content), "\n\n"
	if isCommand(text) {
		gap = " " // its name ends at the first space
	}
	return text + gap + contract.SentAgainText + contract.OldFilesText(old)
}

// isCommand reports whether an agent takes text for a command, such as "/review 12".
func isCommand(text string) bool { return strings.HasPrefix(text, "/") }

// userRecord is one user prompt record of the transcript (agents.md §3.3: one
// user_message_chunk per text or image block, keys msg:<uuid>:<n>).
type userRecord struct {
	keys  []string
	texts []string
	text  string
}

// holds reports whether the record is the message content: as the owner sent it, with the sentence of a message that is
// sent again or that comes after a move, whatever files that one named, or as an agent notes a command ("/review ..."), in a form of its own that
// names it.
func (u userRecord) holds(content []contract.PromptContentBlock) bool {
	text, got := strings.TrimSpace(promptText(content)), strings.TrimSpace(u.text)
	if got == text || strings.HasPrefix(got, strings.TrimSpace(promptText(sentAgain(content, nil)))) ||
		strings.HasPrefix(got, strings.TrimSpace(terminalText(content, nil))) {
		return true
	}
	if rest, ok := strings.CutPrefix(got, text); ok && strings.HasPrefix(strings.TrimSpace(rest), comingStart) {
		return true
	}
	return isCommand(text) && strings.Contains(got, strings.Fields(text)[0])
}

// follows reports whether the record comes after the start of a reply, whose seq is start: the router does
// not have it yet, or has it with a higher seq.
func (u userRecord) follows(known map[string]contract.EventKeyInfo, start int64) bool {
	for _, k := range u.keys {
		info, ok := known[k]
		if !ok || info.Retracted || info.Seq > start {
			return true
		}
	}
	return false
}

// transcriptUsers maps the local transcript of sid through its adapter and returns its user prompt records in file
// order. interrupted: its last words are the agent's note that its reply was stopped, which the turn state counts as an
// end, and which is there after every cut (agents.md §3.3).
func transcriptUsers(ctx context.Context, ad contract.AgentAdapter, sid string) (out []userRecord, interrupted bool, err error) {
	files, err := ad.Locate(ctx, sid)
	if err != nil {
		return nil, false, err
	}
	f, err := os.Open(files.Transcript)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	res, err := ad.Tail(f, st.Size(), contract.TailCheckpoint{})
	if err != nil {
		return nil, false, err
	}
	at := map[string]int{}
	for _, ev := range res.Events {
		if ev.Type != contract.EventACPUpdate {
			continue
		}
		var d struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				Title         string `json:"title"`
				MessageID     string `json:"messageId"`
				Content       struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"update"`
		}
		if json.Unmarshal(ev.Data, &d) != nil {
			// A tool's content is a list, not one block: it is an update of the agent all the same.
			interrupted = false
			continue
		}
		switch d.Update.SessionUpdate {
		case "notice":
			interrupted = interrupted || d.Update.Title == interruptedTitle
			continue
		case "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update":
			interrupted = false
			continue
		case "user_message_chunk":
			interrupted = false
		default:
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
	return out, interrupted, nil
}

// interruptedTitle is the title of the notice that an interrupt record becomes, by which viewers know it too
// (agents.md §3.3).
const interruptedTitle = "Interrupted"
