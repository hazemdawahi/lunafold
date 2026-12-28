package codex

import (
	"bytes"
	"strings"
)

// saidNothing are the items that Codex notes about the conversation itself.
var saidNothing = map[string]bool{"": true, "ContextCompaction": true, "EnteredReviewMode": true, "ExitedReviewMode": true}

// Said reports whether somebody said something in lines of a session's file: a prompt, text or a thought of the agent, or a
// tool call, in either form (agentstate.SaidChecker). Any piece of a file will do, also one without the file's first line.
// An item of a kind that is new counts too: better a second session than a lost word.
func (a *Adapter) Said(lines []byte) bool {
	for line := range bytes.Lines(lines) {
		var l rolloutLine
		if !rolloutHas(line, rolloutEventLine) && !rolloutHas(line, rolloutModelLine) || !rolloutRead(line, &l) {
			continue
		}
		p := &l.Payload
		switch {
		case l.Type == rolloutEventLine && p.Type == rolloutItemDone:
			if p.Item != nil && !saidNothing[p.Item.Type] {
				return true
			}
		case l.Type == rolloutEventLine: // of an older session
			if strings.HasPrefix(p.Type, "agent_message") || strings.HasPrefix(p.Type, "agent_reasoning") || !saidNothing[tailOlder[p.Type]] {
				return true
			}
		case l.Type == rolloutModelLine && saidToModel(p):
			return true
		}
	}
	return false
}

// saidToModel reports it for a line of the model's own history. Such a line can come before the event with the same words.
func saidToModel(p *rolloutPayload) bool {
	switch {
	case p.Type != "message":
		return p.Type == "reasoning" || strings.HasSuffix(p.Type, "_call") || strings.HasSuffix(p.Type, "_call_output")
	case p.Role == "user": // Codex too speaks as the user: about the folder, the project's rules, a turn that was cut
		for _, part := range p.Content {
			if !strings.HasPrefix(strings.TrimSpace(part.Text), "<") && !strings.HasPrefix(part.Text, "# AGENTS.md instructions") {
				return true
			}
		}
		return false
	}
	return p.Role == "assistant"
}
