package handover

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The marks at the start of each line that comes from the conversation. A line without one is Lunafold's own, so nothing
// that a person, an agent or a tool wrote can pass for a speaker's name or for the end of the record.
const (
	markSaid   = "> "
	markEvent  = "* "
	markOutput = "| "
)

var planMarks = map[string]string{"completed": "[x] ", "in_progress": "[now] "}

// taskReport begins what an agent writes in the user's place when a task of its own ended. What stands there comes from that
// task, which may have read a web page, so nothing from there on counts as the user's words.
const taskReport = "<task-notification>"

type entryKind int

const (
	userSaid   entryKind = iota // a message of the user
	agentSaid                   // a message of the agent
	toolCalled                  // a tool call
	noticed                     // a notice or an error
	summarized                  // what the agent kept of the conversation when it compacted it
	moved                       // a line of Lunafold's own
)

// entry is one thing that happened in a conversation.
type entry struct {
	kind entryKind
	name string // the agent's, of a message or a compaction
	id   string // of the message or the compaction
	text string
	done bool // of a compaction: it was completed
	call *toolCall
	turn int
}

type toolCall struct {
	kind, title, name, command, status string
	paths                              []string
	shown, output, raw                 string // the content the call began with, what came later, the raw output
}

// record is a conversation in the order it happened.
type record struct {
	entries []*entry
	turn    int  // goes up with the first answer to what the user said, so a message nobody answered is no turn
	asked   bool // the user said something since the last answer
	plan    []string
	planner string
}

// update is what a handover reads of an ACP session update.
type update struct {
	SessionUpdate string          `json:"sessionUpdate"`
	Content       json.RawMessage `json:"content"` // a content block, or a tool call's list
	ToolCallID    string          `json:"toolCallId"`
	Kind          string          `json:"kind"`
	Title         string          `json:"title"`
	Name          string          `json:"name"`
	Status        string          `json:"status"`
	Locations     []location      `json:"locations"`
	RawInput      json.RawMessage `json:"rawInput"`
	RawOutput     json.RawMessage `json:"rawOutput"`
	Severity      string          `json:"severity"`
	Description   string          `json:"description"`
	CompactionID  string          `json:"compactionId"`
	Summary       json.RawMessage `json:"summary"`
	Entries       []struct {
		Content string `json:"content"`
		Status  string `json:"status"`
	} `json:"entries"`
}

type location struct {
	Path string `json:"path"`
}

// read adds the events of one agent. Reasoning, modes, titles and usage say nothing to the next agent and are left out.
func (r *record) read(s Stint) error {
	name := oneLine(s.Agent)
	if name == "" || strings.EqualFold(name, "User") { // a person may name his own agent so
		name = "The agent"
	}
	calls := map[string]*toolCall{}
	for _, ev := range s.Events {
		if ev.Type != contract.EventACPUpdate {
			continue
		}
		var data struct {
			Update update `json:"update"`
		}
		if err := json.Unmarshal(ev.Data, &data); err != nil {
			// A field of another type than ACP's is as good as missing. The rest of the update counts.
			if _, odd := errors.AsType[*json.UnmarshalTypeError](err); !odd {
				return contract.Errorf(contract.CodeInternal, "event %s: %v", ev.EventKey, err)
			}
		}
		u := data.Update
		switch u.SessionUpdate {
		case "user_message_chunk":
			r.prompt(ev.EventKey, contentText(u.Content))
		case "agent_message_chunk":
			r.message(agentSaid, name, ev.EventKey, contentText(u.Content))
		case "tool_call", "tool_call_update":
			c := calls[u.ToolCallID]
			if c == nil {
				c = &toolCall{}
				calls[u.ToolCallID] = c
				r.add(&entry{kind: toolCalled, call: c})
			}
			c.merge(u)
		case "plan":
			r.planner, r.plan = name, nil
			for _, e := range u.Entries {
				r.plan = append(r.plan, cmp.Or(planMarks[e.Status], "[ ] ")+e.Content)
			}
		case "notice":
			text, more := oneLine(u.Title), oneLine(u.Description)
			if strings.HasPrefix(more, text) {
				text = more
			} else if more != "" {
				text += ": " + more
			}
			r.add(&entry{kind: noticed, text: oneLine(cmp.Or(u.Severity, "info")) + ": " + text})
		case "compaction_update", "compaction_summary_chunk":
			r.compaction(name, u)
		}
	}
	return nil
}

func (r *record) add(e *entry) {
	if e.kind == userSaid {
		r.asked = true
	} else if r.asked && (e.kind == agentSaid || e.kind == toolCalled) {
		r.turn, r.asked = r.turn+1, false
	}
	e.turn = r.turn
	r.entries = append(r.entries, e)
}

// message adds a message, or a block of the message that came last. A key is msg:<message id>:<n> (stream.md §8.4).
func (r *record) message(kind entryKind, name, key, text string) {
	text = strings.Trim(Clean(text), "\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	id := key[:max(strings.LastIndexByte(key, ':'), 0)]
	if n := len(r.entries); n > 0 && r.entries[n-1].kind == kind && r.entries[n-1].id == id && id != "" {
		r.entries[n-1].text += "\n" + text
		return
	}
	r.add(&entry{kind: kind, name: name, id: id, text: text})
}

// prompt adds a message of the user. A prompt that Lunafold wrote is one line of Lunafold's own instead.
func (r *record) prompt(key, text string) {
	switch {
	case strings.HasPrefix(text, continuationStart):
		r.add(&entry{kind: moved, text: "(Here Lunafold stopped the agent, in the middle of a reply.)"})
		return
	case strings.HasPrefix(text, movedStart):
		r.add(&entry{kind: moved, text: "(Here Lunafold moved the session to another device, in the middle of a reply.)"})
		return
	case strings.HasPrefix(text, restartStart):
		r.add(&entry{kind: moved, text: "(Here Lunafold restarted the agent, in the middle of a reply.)"})
		return
	}
	if strings.HasPrefix(text, handoverStart) {
		r.add(&entry{kind: moved, text: "(Here Lunafold handed the conversation over.)"})
		_, text, _ = strings.Cut(text, "\n"+handoverEnd) // an agent can keep a prompt's blocks as one text
	}
	text, report, ok := strings.Cut(text, taskReport)
	r.message(userSaid, "", key, text)
	if ok {
		r.add(&entry{kind: toolCalled, call: &toolCall{title: "a task in the background reported", status: "completed", output: report}})
	}
}

// compaction adds what an agent kept of the conversation: in one update, or chunk by chunk around the update that says that
// it was completed.
func (r *record) compaction(name string, u update) {
	i := slices.IndexFunc(r.entries, func(e *entry) bool { return e.kind == summarized && e.id == u.CompactionID })
	if i < 0 {
		i = len(r.entries)
		r.add(&entry{kind: summarized, name: name, id: u.CompactionID})
	}
	e := r.entries[i]
	if u.SessionUpdate == "compaction_summary_chunk" {
		e.text += Clean(contentText(u.Content))
		return
	}
	e.done = u.Status == "completed"
	if text := Clean(contentText(u.Summary)); text != "" {
		e.text = text
	}
}

func (e *entry) isSummary() bool {
	return e.kind == summarized && e.done && strings.TrimSpace(e.text) != ""
}

// merge takes over what an update of the call says. A field it lacks stays as it was.
func (c *toolCall) merge(u update) {
	c.kind, c.title = cmp.Or(u.Kind, c.kind), cmp.Or(u.Title, c.title)
	c.name, c.status = cmp.Or(u.Name, c.name), cmp.Or(u.Status, c.status)
	c.command = cmp.Or(commandOf(u.RawInput), c.command)
	c.raw = cmp.Or(rawText(u.RawOutput), c.raw)
	if text := contentText(u.Content); text != "" && u.SessionUpdate == "tool_call" {
		c.shown = text
	} else if text != "" {
		c.output = text
	}
	var diffs []location
	_ = json.Unmarshal(u.Content, &diffs) // only a diff has a path
	for _, l := range slices.Concat(u.Locations, diffs) {
		if l.Path != "" && !slices.Contains(c.paths, l.Path) {
			c.paths = append(c.paths, l.Path)
		}
	}
}

func (c *toolCall) edits() bool { return c.kind == "edit" || c.kind == "delete" || c.kind == "move" }

// line is the call in one line: its kind, its title with the command or the files that the title leaves out, and how it
// ended.
func (c *toolCall) line() string {
	kind, what := c.kind, oneLine(cmp.Or(c.title, c.name))
	if kind == "" || kind == "other" {
		kind = "tool"
	}
	if cmd := oneLine(c.command); strings.HasPrefix(cmd, what) {
		what = cmd
	} else if !strings.Contains(what, cmd) {
		what += ": " + cmd
	}
	if c.edits() || c.kind == "read" {
		for _, p := range c.paths {
			if p = oneLine(p); !strings.Contains(what, path.Base(p)) {
				what += " " + p
			}
		}
	}
	end := " (not finished)"
	if c.status == "completed" || c.status == "failed" {
		end = " (" + c.status + ")"
	}
	kind = markEvent + cutLine(oneLine(kind), contract.HandoverLineMaxBytes/4) + ": "
	return kind + cutLine(what, contract.HandoverLineMaxBytes-len(kind)-len(end)) + end + "\n"
}

// result is what the call printed or changed.
func (c *toolCall) result() string {
	text := c.output
	if !strings.Contains(text, c.shown) {
		text = c.shown + "\n" + text
	}
	text = redrawn.ReplaceAllString(strings.ReplaceAll(cmp.Or(text, c.raw), "\r\n", "\n"), "$1")
	return strings.Trim(Clean(text), "\n")
}

// render writes the entry as it stands in a record. A message or a summary over limit bytes (0: none) is cut. A tool's result
// is always cut, and there only with results.
func (e *entry) render(limit int, results bool) string {
	switch e.kind {
	case userSaid:
		return "\nUser:\n" + quote(markSaid, e.text, limit)
	case agentSaid:
		return "\n" + e.name + ":\n" + quote(markSaid, e.text, limit)
	case toolCalled:
		text := e.call.line()
		if results {
			if out := e.call.result(); out != "" {
				text += quote(markOutput, out, contract.HandoverResultMaxBytes)
			}
		}
		return text
	case noticed:
		return markEvent + cutLine(e.text, contract.HandoverLineMaxBytes) + "\n"
	case summarized:
		if !e.isSummary() {
			return ""
		}
		return "\nSummary that " + e.name + " wrote when it compacted the conversation:\n" + quote(markSaid, strings.Trim(e.text, "\n"), limit)
	}
	return e.text + "\n"
}

// changed are the files that the edits named, the latest first.
func (r *record) changed() []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range slices.Backward(r.entries) {
		if e.kind != toolCalled || e.call.status == "failed" || !e.call.edits() {
			continue
		}
		for _, p := range e.call.paths {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// contentText is the text of a content block, of a tool call's content or of a list of them. Images and files are there by
// name only.
func contentText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text // what the redaction puts in the place of a never-synced file
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var texts []string
		for _, item := range list {
			if text := contentText(item); text != "" {
				texts = append(texts, text)
			}
		}
		return strings.Join(texts, "\n")
	}
	var b struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Name     string          `json:"name"`
		URI      string          `json:"uri"`
		Content  json.RawMessage `json:"content"`
		Resource struct {
			URI string `json:"uri"`
		} `json:"resource"`
		Path    string `json:"path"`
		OldText string `json:"oldText"`
		NewText string `json:"newText"`
	}
	_ = json.Unmarshal(raw, &b)
	switch b.Type {
	case "text":
		return b.Text
	case "content":
		return contentText(b.Content)
	case "diff":
		return diffText(b.Path, b.OldText, b.NewText)
	case "image", "audio":
		if strings.HasPrefix(b.URI, "file:") || strings.HasPrefix(b.URI, "http") {
			return "[" + b.Type + ": " + b.URI + "]"
		}
		return "[" + b.Type + "]"
	case "resource_link", "resource":
		return "[file: " + cmp.Or(b.URI, b.Resource.URI, b.Name) + "]"
	}
	return ""
}

// diffText shows a change as the lines that went and the lines that came, between the first and the last that differ.
func diffText(p, old, new string) string {
	a, b := splitLines(old), splitLines(new)
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	out := []string{p}
	for _, l := range a {
		out = append(out, "- "+l)
	}
	for _, l := range b {
		out = append(out, "+ "+l)
	}
	return strings.Join(out, "\n")
}

// splitLines are the lines of a text, none for an empty one.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// commandOf is the command line in a tool call's raw input: a string, or a list of arguments.
func commandOf(raw json.RawMessage) string {
	var in struct {
		Command json.RawMessage `json:"command"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return ""
	}
	var argv []string
	if json.Unmarshal(in.Command, &argv) == nil {
		return strings.Join(argv, " ")
	}
	return rawText(in.Command)
}

// rawText is a JSON string's text, or any other value as it is.
func rawText(raw json.RawMessage) string {
	var text string
	if len(raw) == 0 || json.Unmarshal(raw, &text) == nil {
		return text
	}
	return string(raw)
}

var (
	// secretToken stands in synced text for a secret of the device that uploaded it (state.md §15.1).
	secretToken = regexp.MustCompile(`@@LF_(?:ESC@@)?SECRET:[0-9a-f]+@@`)
	// terminalCode is an escape sequence: colors, the cursor, a window's title.
	terminalCode = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b\n]*(?:\x07|\x1b\\)?|[ -/]*[0-~])`)
	// redrawn is a line that a program wrote over again, such as a progress bar: only its last state is kept.
	redrawn = regexp.MustCompile(`[^\n]*\r([^\r\n])`)
)

// Clean leaves of a text what a person would see of it, with "\n" as its only line end. So no part of it can begin a line
// that is not marked, or say to a model what its reader cannot see. A secret's token goes: its value never comes back.
func Clean(s string) string {
	s = secretToken.ReplaceAllString(strings.ReplaceAll(s, "\r\n", "\n"), "[secret removed]")
	var before rune
	return strings.Map(func(r rune) rune {
		last := before
		before = r
		switch {
		case r == '\n', r == '\t':
			return r
		case r == '\r', r == '\v', r == '\f', r == '\u0085', r == '\u2028', r == '\u2029':
			return '\n'
		case joins(r) && !joins(last), looks(r) && !looks(last): // a row of them can hide a text
			return r
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Variation_Selector, r), unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r):
			return -1
		}
		return r
	}, terminalCode.ReplaceAllString(s, ""))
}

// joins reports a character that joins two letters or two emoji, and looks one that says whether an emoji is a picture.
func joins(r rune) bool { return r == '\u200c' || r == '\u200d' }
func looks(r rune) bool { return r == '\ufe0e' || r == '\ufe0f' }

// oneLine is a clean text without a line end.
func oneLine(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\n", " ", "\t", " ").Replace(Clean(s)))
}

// cutLine cuts a line to limit bytes.
func cutLine(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	n := limit - len("...")
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// quote sets mark in front of every line of s. Of a text over limit bytes (0: none) it keeps the first and the last half of
// that, with a line of Lunafold's between them.
func quote(mark, s string, limit int) string {
	var b strings.Builder
	for line := range strings.SplitSeq(s, "\n") {
		b.WriteString(strings.TrimSuffix(mark+line, " ") + "\n")
	}
	if s = b.String(); limit == 0 || len(s) <= limit {
		return s
	}
	head, tail := limit/2, len(s)-limit/2
	// Between two lines when one ends near, else between two characters.
	if i := strings.LastIndexByte(s[:head], '\n') + 1; head-i < contract.HandoverLineMaxBytes {
		head = i
	}
	for !utf8.RuneStart(s[head]) {
		head--
	}
	if i := strings.IndexByte(s[tail:], '\n') + 1; i < contract.HandoverLineMaxBytes && tail+i < len(s) {
		tail += i
	}
	for !utf8.RuneStart(s[tail]) { // the last byte is a line end
		tail++
	}
	last := s[tail:]
	if s[tail-1] != '\n' {
		last = mark + last
	}
	return fmt.Sprintf("%s\n(%d bytes are left out here)\n%s", strings.TrimSuffix(s[:head], "\n"), tail-head, last)
}

// list is one marked line per item, as many as fit into limit bytes (0: all of them).
func list(mark string, items []string, limit int) string {
	var b strings.Builder
	for i, item := range items {
		line := mark + cutLine(oneLine(item), contract.HandoverLineMaxBytes) + "\n"
		if limit > 0 && b.Len()+len(line) > limit {
			fmt.Fprintf(&b, "(%d more)\n", len(items)-i)
			break
		}
		b.WriteString(line)
	}
	return b.String()
}
