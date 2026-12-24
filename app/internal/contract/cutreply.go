package contract

import (
	"regexp"
	"unicode/utf8"
)

// The text of a cut reply (agents.md §1, handoff.md §11 rule 12, D-571). Some agents write a message to their file only
// when it is complete, so the text of one that was cut is in no file, although the owner has read it.

// CutReplier is an AgentAdapter of such an agent. Callers find it with a type assertion.
type CutReplier interface {
	// CutReply returns what the session's last reply said last and the session's file does not hold: a message that was
	// cut, or an answer that the agent gave by itself. While the reply runs it is the text so far. It stays the same after
	// the reply and the agent process ended, until the session's next prompt; ok is false when there is none. The text is
	// this device's: with its own paths, and not redacted.
	CutReply(sessionID string) (messageID, text string, ok bool)
}

// CutReplyData is the data of the event CutEventKey(messageID) that keeps such a message (stream.md §8.4). text is in
// logical form and redacted.
func CutReplyData(messageID, text string) *AcpUpdateData {
	update, _ := Marshal(struct {
		SessionUpdate string             `json:"sessionUpdate"`
		Content       PromptContentBlock `json:"content"`
		MessageID     string             `json:"messageId"`
	}{"agent_message_chunk", TextBlock(text), messageID})
	return &AcpUpdateData{Update: update, Source: "runner"}
}

// CutText is text as Continuation.CutText holds it: the end of one that is longer than CutTextMaxBytes, after "[...]".
func CutText(text string) string {
	if len(text) <= CutTextMaxBytes {
		return text
	}
	const mark = "[...]"
	start := len(text) - CutTextMaxBytes + len(mark)
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return mark + text[start:]
}

// cutReplyEnd finds what could pass for the end of the text in CutReplyNote.
var cutReplyEnd = regexp.MustCompile(`(?i)<(\s*/\s*your_cut_reply)`)

// CutReplyNote are the sentences about cutText in a continuation prompt, in front of "Check the current state of the
// files": the exact text of handoff.md §11 rule 12, "" for no text. cutText has this device's paths. The agent can have
// quoted a page in it, so nothing in it ends it: what comes after its end counts as the user's words.
func CutReplyNote(cutText string) string {
	if cutText == "" {
		return ""
	}
	cutText = cutReplyEnd.ReplaceAllString(cutText, "&lt;$1")
	return "The reply you were writing is not in your history. You had written this much of it, and the user has seen it:\n" +
		"<your_cut_reply>\n" + cutText + "\n</your_cut_reply>\n"
}
