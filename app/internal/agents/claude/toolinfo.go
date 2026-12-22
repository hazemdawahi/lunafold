package claude

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// ACP session update shapes the tailer emits (vendored ACP schema 1.39.0). Struct field order keeps
// the serialized data deterministic, so contentHash is stable across devices.

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type imageBlock struct {
	Type     string `json:"type"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
	URI      string `json:"uri,omitempty"`
}

type contentItem struct {
	Type    string `json:"type"` // "content"
	Content any    `json:"content"`
}

type diffItem struct {
	Type    string  `json:"type"` // "diff"
	Path    string  `json:"path"`
	OldText *string `json:"oldText"`
	NewText string  `json:"newText"`
}

type location struct {
	Path string `json:"path"`
}

type chunkUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	Content       any    `json:"content"`
	MessageID     string `json:"messageId"`
}

type toolCallUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	ToolCallID    string          `json:"toolCallId"`
	Title         string          `json:"title"`
	Kind          string          `json:"kind"`
	Status        string          `json:"status"`
	RawInput      json.RawMessage `json:"rawInput,omitempty"`
	Locations     []location      `json:"locations"`
	Content       []any           `json:"content"`
}

type toolResultUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	ToolCallID    string `json:"toolCallId"`
	Status        string `json:"status"`
	Content       []any  `json:"content"`
}

type planEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

type planUpdate struct {
	SessionUpdate string      `json:"sessionUpdate"`
	Entries       []planEntry `json:"entries"`
}

type compactionUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	CompactionID  string `json:"compactionId"`
	Status        string `json:"status"`
}

type compactionSummary struct {
	SessionUpdate string    `json:"sessionUpdate"`
	CompactionID  string    `json:"compactionId"`
	Content       textBlock `json:"content"`
}

type noticeUpdate struct {
	SessionUpdate string  `json:"sessionUpdate"`
	Severity      string  `json:"severity"`
	Title         string  `json:"title"`
	Description   *string `json:"description,omitempty"`
}

type sessionInfoUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	Title         string `json:"title"`
}

type modeUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	CurrentModeID string `json:"currentModeId"`
}

// toolTitleMax is the tool title cap of agents.md §3.3.
const toolTitleMax = 200

// ToolKind maps a Claude tool name to the ACP tool kind claude-agent-acp 0.118.1 reports.
func ToolKind(name string) string {
	switch name {
	case "Agent", "Task", "TodoWrite":
		return "think"
	case "Bash", "PowerShell":
		return "execute"
	case "Read":
		return "read"
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		return "edit"
	case "Glob", "Grep":
		return "search"
	case "WebFetch", "WebSearch":
		return "fetch"
	}
	if strings.HasPrefix(name, "Task") {
		return "think"
	}
	return "other"
}

type toolInput struct {
	Command      string  `json:"command"`
	FilePath     string  `json:"file_path"`
	NotebookPath string  `json:"notebook_path"`
	Pattern      string  `json:"pattern"`
	URL          string  `json:"url"`
	Query        string  `json:"query"`
	Description  string  `json:"description"`
	Content      string  `json:"content"`
	OldString    *string `json:"old_string"`
	NewString    *string `json:"new_string"`
	Edits        []struct {
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
	} `json:"edits"`
	Todos []struct {
		Content    string `json:"content"`
		Status     string `json:"status"`
		ActiveForm string `json:"activeForm"`
	} `json:"todos"`
	Questions []struct {
		Question string `json:"question"`
	} `json:"questions"`
	Plan       string `json:"plan"`
	hasContent bool
}

func parseToolInput(raw json.RawMessage) toolInput {
	var in toolInput
	if len(raw) == 0 {
		return in
	}
	_ = json.Unmarshal(raw, &in)
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) == nil {
		_, in.hasContent = keys["content"]
	}
	return in
}

// ToolTitle is the agents.md §3.3 title, at most 200 characters.
func ToolTitle(name string, raw json.RawMessage) string {
	in := parseToolInput(raw)
	title := ""
	switch name {
	case "Bash":
		title, _, _ = strings.Cut(in.Command, "\n")
	case "Read", "Write", "Edit":
		if in.FilePath != "" {
			title = name + " " + in.FilePath
		}
	case "Glob", "Grep":
		title = in.Pattern
	case "WebFetch":
		title = in.URL
	case "WebSearch":
		title = in.Query
	case "Agent", "Task":
		title = in.Description
	case "TodoWrite":
		title = "Update plan"
	case "AskUserQuestion": // answered in the terminal only: a phone that rang for it shows what is asked
		if len(in.Questions) > 0 {
			title = in.Questions[0].Question
		}
	}
	if strings.TrimSpace(title) == "" {
		title = name
	}
	return cutTitle(title)
}

func cutTitle(s string) string {
	if utf8.RuneCountInString(s) <= toolTitleMax {
		return s
	}
	return string([]rune(s)[:toolTitleMax])
}

// toolCall builds the tool_call update of a tool_use block.
func toolCall(b block) toolCallUpdate {
	in := parseToolInput(b.Input)
	u := toolCallUpdate{SessionUpdate: "tool_call", ToolCallID: b.ID, Title: ToolTitle(b.Name, b.Input),
		Kind: ToolKind(b.Name), Status: "in_progress", Locations: []location{}, Content: []any{}}
	if len(b.Input) > 0 && string(b.Input) != "null" {
		u.RawInput = b.Input
	}
	switch {
	case in.FilePath != "":
		u.Locations = append(u.Locations, location{Path: in.FilePath})
	case in.NotebookPath != "":
		u.Locations = append(u.Locations, location{Path: in.NotebookPath})
	}
	switch b.Name {
	case "Write":
		if in.FilePath != "" && in.hasContent {
			u.Content = append(u.Content, diffItem{Type: "diff", Path: in.FilePath, NewText: in.Content})
		}
	case "Edit":
		if in.FilePath != "" && (in.OldString != nil || in.NewString != nil) {
			d := diffItem{Type: "diff", Path: in.FilePath, OldText: in.OldString}
			if in.NewString != nil {
				d.NewText = *in.NewString
			}
			u.Content = append(u.Content, d)
		}
	case "MultiEdit":
		for _, e := range in.Edits {
			old := e.OldString
			u.Content = append(u.Content, diffItem{Type: "diff", Path: in.FilePath, OldText: &old, NewText: e.NewString})
		}
	case "ExitPlanMode":
		if in.Plan != "" {
			u.Content = append(u.Content, contentItem{Type: "content", Content: textBlock{Type: "text", Text: in.Plan}})
		}
	}
	return u
}

// todoPlan builds the plan update of a TodoWrite tool_use (agents.md §3.3).
func todoPlan(raw json.RawMessage) planUpdate {
	in := parseToolInput(raw)
	p := planUpdate{SessionUpdate: "plan", Entries: []planEntry{}}
	for _, t := range in.Todos {
		content := t.Content
		if t.Status == "in_progress" && t.ActiveForm != "" {
			content = t.ActiveForm
		}
		p.Entries = append(p.Entries, planEntry{Content: content, Priority: "medium", Status: t.Status})
	}
	return p
}

// toolResultContent turns tool_result content (a string or blocks) into ACP tool call content.
func toolResultContent(raw json.RawMessage) []any {
	var texts []string
	var images []any
	for _, b := range blocks(raw) {
		switch b.Type {
		case "text":
			texts = append(texts, b.Text)
		case "image":
			if img, ok := imageOf(b); ok {
				images = append(images, contentItem{Type: "content", Content: img})
			}
		}
	}
	out := []any{contentItem{Type: "content", Content: textBlock{Type: "text", Text: strings.Join(texts, "\n")}}}
	return append(out, images...)
}

func imageOf(b block) (imageBlock, bool) {
	if b.Source == nil || b.Source.Type != "base64" || b.Source.MediaType == "" {
		return imageBlock{}, false
	}
	return imageBlock{Type: "image", Data: b.Source.Data, MimeType: b.Source.MediaType}, true
}
