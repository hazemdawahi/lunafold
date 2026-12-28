package codex

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"
)

// The file of one of Codex's sessions (agents.md §8.5, §8.6), which Codex calls a rollout: a line of JSON for each thing
// that happened, {timestamp, type, payload}. It only grows. The first line holds the session's id and folder, and in which
// of two forms the others are written.

// The types of the lines that the adapter reads.
const (
	rolloutMetaLine  = "session_meta"
	rolloutTurnLine  = "turn_context"
	rolloutEventLine = "event_msg"
	rolloutModelLine = "response_item" // what the model said and got; only an older session is read from these too
)

// rolloutItemDone is the event that holds an item.
const rolloutItemDone = "item_completed"

// rolloutLine is a line, with the fields that the adapter reads of any kind of line.
type rolloutLine struct {
	Timestamp string         `json:"timestamp"`
	Type      string         `json:"type"`
	Payload   rolloutPayload `json:"payload"`
}

// rolloutPayload is an event or, in an older session, one of the model's own calls and messages. An event of an older
// session has the fields of an item at its top.
type rolloutPayload struct {
	rolloutItem
	Item     *rolloutItem `json:"item"`
	TurnID   string       `json:"turn_id"`
	Reason   string       `json:"reason"`    // of turn_aborted
	NumTurns int          `json:"num_turns"` // of thread_rolled_back

	// Of an older session's events.
	CallID      string   `json:"call_id"`
	EventID     string   `json:"event_id"`
	ItemID      string   `json:"item_id"`
	Message     string   `json:"message"`
	Images      []string `json:"images"`
	FileIDs     []string `json:"file_ids"`
	LocalImages []string `json:"local_images"`
	Invocation  struct {
		Server    string          `json:"server"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"invocation"`

	// Of the model's own calls and messages.
	Role   string          `json:"role"`
	Name   string          `json:"name"`
	Input  string          `json:"input"`
	Output json.RawMessage `json:"output"` // a text, or parts
}

// rolloutItem is an item: the fields of all its kinds. What has another shape from kind to kind stays raw.
type rolloutItem struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Kind   string `json:"kind"` // of an Extension and of a SubAgentActivity
	Status string `json:"status"`

	Content     []rolloutPart `json:"content"`      // UserMessage, AgentMessage
	Text        string        `json:"text"`         // Plan
	SummaryText []string      `json:"summary_text"` // Reasoning
	RawContent  []string      `json:"raw_content"`

	Command   []string        `json:"command"` // CommandExecution
	Cwd       string          `json:"cwd"`     // a file:// address
	ParsedCmd []rolloutAction `json:"parsed_cmd"`
	Printed   string          `json:"aggregated_output"`

	Changes map[string]rolloutChange `json:"changes"` // FileChange, by path
	Stdout  string                   `json:"stdout"`
	Stderr  string                   `json:"stderr"`

	Server       string          `json:"server"` // McpToolCall
	Tool         string          `json:"tool"`   // McpToolCall, DynamicToolCall, CollabAgentToolCall
	Arguments    json.RawMessage `json:"arguments"`
	Result       json.RawMessage `json:"result"` // McpToolCall: {content}; a picture: its base64
	Error        json.RawMessage `json:"error"`  // a text, or {message}
	ContentItems []rolloutPart   `json:"content_items"`
	Prompt       string          `json:"prompt"`
	AgentPath    string          `json:"agent_path"` // SubAgentActivity

	Query   string        `json:"query"` // a web search
	Action  rolloutAction `json:"action"`
	Results []struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Snippet string `json:"snippet"`
	} `json:"results"`

	Path    string `json:"path"` // ImageView: a file:// address
	Revised string `json:"revised_prompt"`
	Changed string `json:"revisedPrompt"` // the same, of an Extension
}

// rolloutPart is a part of a message or of a tool's result, in any of the forms that Codex, MCP and the model have for one.
type rolloutPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL string `json:"image_url"`
	Picture  string `json:"imageUrl"` // the same, of a DynamicToolCall
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

// rolloutAction is what a command, a web search or a local_shell_call does.
type rolloutAction struct {
	Type    string   `json:"type"`
	Path    string   `json:"path"`
	Query   string   `json:"query"`
	Queries []string `json:"queries"`
	URL     string   `json:"url"`
	Pattern string   `json:"pattern"`
	Command []string `json:"command"`
	Cwd     string   `json:"working_directory"`
}

// rolloutChange is what a FileChange did to one file.
type rolloutChange struct {
	Type    string `json:"type"` // add, delete, update
	Content string `json:"content"`
	Diff    string `json:"unified_diff"`
	MovedTo string `json:"move_path"`
}

// rolloutMeta is the first line.
type rolloutMeta struct {
	ID         string          `json:"id"`
	Root       string          `json:"session_id"` // a helper's: the session at the top
	Timestamp  string          `json:"timestamp"`
	Cwd        string          `json:"cwd"`
	Originator string          `json:"originator"`
	Version    string          `json:"cli_version"`
	Source     json.RawMessage `json:"source"`
	Provider   string          `json:"model_provider"`
	Form       string          `json:"history_mode"`
	Base       json.RawMessage `json:"history_base"`
	Parent     string          `json:"parent_thread_id"`
	Starts     bool            `json:"-"` // it has selected_capability_roots: folders whose servers Codex starts at a resume
}

// rolloutRead decodes one line. A field of another shape than the adapter knows stays empty and hides no other one.
func rolloutRead(raw []byte, v any) bool {
	var shape *json.UnmarshalTypeError
	err := json.Unmarshal(raw, v)
	return err == nil || errors.As(err, &shape)
}

// rolloutHas reports whether word can be the type of a line or of its event. It spares the decoding of the megabytes that a
// picture has. A text with the same word has the quotes around it escaped.
func rolloutHas(line []byte, word string) bool { return bytes.Contains(line, []byte(`"`+word+`"`)) }

// rolloutMetaOf is what line says when it is a session's first one, else nil.
func rolloutMetaOf(line []byte) *rolloutMeta {
	var l struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	m := &rolloutMeta{}
	if !rolloutHas(line, rolloutMetaLine) || !rolloutRead(line, &l) || l.Type != rolloutMetaLine || !rolloutRead(l.Payload, m) {
		return nil
	}
	exact := rolloutFields(l.Payload)
	m.Base, m.Starts = exact["history_base"], exact["selected_capability_roots"] != nil
	return m
}

// rolloutFields are the fields of a JSON object under their exact names, as Codex reads them. A struct would take
// Selected_Capability_Roots for selected_capability_roots, so a file could hide one behind the other.
func rolloutFields(raw json.RawMessage) (o map[string]json.RawMessage) {
	_ = json.Unmarshal(raw, &o)
	return o
}

// older reports whether the session holds events in place of items.
func (m *rolloutMeta) older() bool { return m.Form != "paginated" }

// helperOf is the session whose helper this one is, "" for a session of the owner's. Codex starts some helpers for its own
// work, such as a review. Those name no parent.
func (m *rolloutMeta) helperOf() string {
	var made struct {
		Helper   json.RawMessage `json:"subagent"`
		Internal json.RawMessage `json:"internal"`
	}
	_ = json.Unmarshal(m.Source, &made)
	if m.Parent == "" && (made.Helper != nil || made.Internal != nil) {
		return cmp.Or(m.Root, m.ID)
	}
	return m.Parent
}

// rolloutLines calls each with every line of r from off on that has its end, without that end and with the place where it
// begins, until each says no. It returns where the last of them ends. A line has no limit. Its bytes are only good during
// the call.
func rolloutLines(r io.ReaderAt, off, size int64, each func(line []byte, at int64) bool) (int64, error) {
	br := bufio.NewReaderSize(io.NewSectionReader(r, off, size-off), int(min(size-off, 128<<10)))
	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			long := slices.Clone(line)
			for errors.Is(err, bufio.ErrBufferFull) {
				line, err = br.ReadSlice('\n')
				long = append(long, line...)
			}
			line = long
		}
		if errors.Is(err, io.EOF) {
			return off, nil // what is left is a line still being written, or one that a crash cut
		}
		if err != nil {
			return off, err
		}
		at := off
		off += int64(len(line))
		if !each(line[:len(line)-1], at) {
			return off, nil
		}
	}
}

// rolloutHash is the SHA-256 of the last min(65536, end) bytes before end (state.md §15.4).
func rolloutHash(r io.ReaderAt, end int64) (string, error) {
	n := min(end, 65536)
	h := sha256.New()
	k, err := io.Copy(h, io.NewSectionReader(r, end-n, n))
	if err == nil && k < n {
		err = io.ErrUnexpectedEOF
	}
	return hex.EncodeToString(h.Sum(nil)), err
}

// rolloutTime is a line's timestamp in milliseconds, 0 for none.
func rolloutTime(s string) int64 {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// rolloutAt is when a line was written, 0 when it does not say. It spares the decoding of the line: a text has its quotes
// escaped, and Codex writes the time first.
func rolloutAt(line []byte) int64 {
	_, rest, _ := bytes.Cut(line, []byte(`"timestamp":"`))
	at, _, ok := bytes.Cut(rest[:min(len(rest), 64)], []byte(`"`))
	if !ok {
		return 0
	}
	return rolloutTime(string(at))
}

// rolloutPath is the path of a file:// address, as Codex writes the folder of a command. Anything else is a path already.
func rolloutPath(s string) string {
	rest, ok := strings.CutPrefix(s, "file://")
	if !ok {
		return s
	}
	if p, err := url.PathUnescape(rest); err == nil {
		return p
	}
	return rest
}
