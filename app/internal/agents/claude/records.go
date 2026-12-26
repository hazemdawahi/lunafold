package claude

import (
	"encoding/json"
	"strings"
)

// record is the subset of a transcript record the adapter reads (claude-state.md §3). Fields whose
// shape varies stay raw so one odd field never hides the rest of the record.
type record struct {
	Type                string          `json:"type"`
	Subtype             string          `json:"subtype"`
	Operation           string          `json:"operation"`
	UUID                string          `json:"uuid"`
	SessionID           string          `json:"sessionId"`
	Timestamp           string          `json:"timestamp"`
	Cwd                 string          `json:"cwd"`
	Entrypoint          string          `json:"entrypoint"`
	IsSidechain         bool            `json:"isSidechain"`
	IsMeta              bool            `json:"isMeta"`
	IsCompactSummary    bool            `json:"isCompactSummary"`
	InterruptedByCancel bool            `json:"interruptedByCancel"`
	IsAPIErrorMessage   bool            `json:"isApiErrorMessage"`
	Message             json.RawMessage `json:"message"`
	Content             json.RawMessage `json:"content"`
	Error               json.RawMessage `json:"error"`
	AITitle             string          `json:"aiTitle"`
	CustomTitle         string          `json:"customTitle"`
	PermissionMode      json.RawMessage `json:"permissionMode"`
	Mode                json.RawMessage `json:"mode"`
	LeafUUID            string          `json:"leafUuid"`
	TrackingPath        string          `json:"trackingPath"`
	Backup              json.RawMessage `json:"backup"`
	Snapshot            struct {
		TrackedFileBackups map[string]json.RawMessage `json:"trackedFileBackups"`
	} `json:"snapshot"`
}

// apiMessage is record.message.
type apiMessage struct {
	ID         string          `json:"id"`
	Role       string          `json:"role"`
	Model      string          `json:"model"`
	Content    json.RawMessage `json:"content"`
	StopReason *string         `json:"stop_reason"`
}

// block is one message content block.
type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
	Source    *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	} `json:"source"`
}

func decodeMessage(raw json.RawMessage) (apiMessage, bool) {
	var m apiMessage
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
		return m, false
	}
	return m, true
}

// blocks returns message content as blocks; a plain string is one text block.
func blocks(content json.RawMessage) []block {
	if len(content) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(content, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	var out []block
	if json.Unmarshal(content, &out) != nil {
		var loose []json.RawMessage
		if json.Unmarshal(content, &loose) != nil {
			return nil
		}
		for _, r := range loose {
			var b block
			if json.Unmarshal(r, &b) == nil {
				out = append(out, b)
			}
		}
	}
	return out
}

// promptText is the first text block of a user message.
func promptText(message json.RawMessage) string {
	m, ok := decodeMessage(message)
	if !ok {
		return ""
	}
	for _, b := range blocks(m.Content) {
		if b.Type == "tool_result" {
			return ""
		}
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			return b.Text
		}
	}
	return ""
}

func isInterruptText(text string) bool {
	return strings.HasPrefix(text, "[Request interrupted by user")
}

// rawString returns raw as a string when it is a JSON string.
func rawString(raw json.RawMessage) string {
	var s string
	if len(raw) > 0 && json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

// isInterruptRecord: interruptedByCancel or the interrupt marker text (claude-state.md §4).
func isInterruptRecord(rec *record) bool {
	if rec.Type != "user" {
		return false
	}
	if rec.InterruptedByCancel {
		return true
	}
	m, ok := decodeMessage(rec.Message)
	if !ok {
		return false
	}
	for _, b := range blocks(m.Content) {
		if b.Type == "text" && isInterruptText(b.Text) {
			return true
		}
	}
	return false
}
