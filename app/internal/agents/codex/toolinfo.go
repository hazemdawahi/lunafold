package codex

import (
	"cmp"
	"encoding/json"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// How an item of Codex's looks as an ACP update (agents.md §8.6). Kinds and titles are those that codex-acp 2.16.1 sends
// live. The order of the fields is fixed, so that every device gets the same bytes and the same hash.

type itemChunk struct {
	SessionUpdate string `json:"sessionUpdate"`
	Content       any    `json:"content"`
	MessageID     string `json:"messageId"`
}

type itemCall struct {
	SessionUpdate string         `json:"sessionUpdate"`
	ToolCallID    string         `json:"toolCallId"`
	Title         string         `json:"title"`
	Kind          string         `json:"kind"`
	Status        string         `json:"status"`
	RawInput      any            `json:"rawInput,omitempty"`
	Locations     []itemLocation `json:"locations"`
	Content       []any          `json:"content"`
}

// itemResult without Content leaves on the screen what the call shows.
type itemResult struct {
	SessionUpdate string `json:"sessionUpdate"`
	ToolCallID    string `json:"toolCallId"`
	Status        string `json:"status"`
	Content       []any  `json:"content,omitempty"`
}

type itemLocation struct {
	Path string `json:"path"`
}

type itemContent struct {
	Type    string `json:"type"` // content
	Content any    `json:"content"`
}

type itemDiff struct {
	Type    string  `json:"type"` // diff
	Path    string  `json:"path"`
	OldText *string `json:"oldText"`
	NewText string  `json:"newText"`
}

type itemImage struct {
	Type     string `json:"type"` // image
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

type itemNotice struct {
	SessionUpdate string `json:"sessionUpdate"`
	Severity      string `json:"severity"`
	Title         string `json:"title"`
	Description   string `json:"description,omitempty"`
}

type itemCompaction struct {
	SessionUpdate string `json:"sessionUpdate"`
	CompactionID  string `json:"compactionId"`
	Status        string `json:"status"`
}

// itemInput is the rawInput of a command, of an MCP call or of another tool.
type itemInput struct {
	Command   string          `json:"command,omitempty"`
	Cwd       string          `json:"cwd,omitempty"`
	Server    string          `json:"server,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Prompt    string          `json:"prompt,omitempty"`
}

const itemTitleMax = 200 // characters

func itemCut(s string, runes int) string {
	if utf8.RuneCountInString(s) <= runes {
		return s
	}
	return string([]rune(s)[:runes])
}

// itemTool is an item that is a tool call, with its result; ok is false for one that is none.
func itemTool(it *rolloutItem, id string) (call itemCall, result itemResult, ok bool) {
	call = itemCall{SessionUpdate: "tool_call", ToolCallID: id, Kind: "other", Status: "in_progress", Locations: []itemLocation{}, Content: []any{}}
	result = itemResult{SessionUpdate: "tool_call_update", ToolCallID: id, Status: "completed"}
	switch it.Status {
	case "failed", "declined", "interrupted":
		result.Status = "failed"
	}
	what := it.Type
	switch what + " " + it.Kind {
	case "Extension web.search":
		what = "WebSearch"
	case "Extension image_gen.generation":
		what = "ImageGeneration"
	}
	switch what {
	case "CommandExecution":
		itemCommand(it, &call)
		result.Content = itemTexts(it.Printed)
	case "FileChange":
		call.Kind, call.Title = "edit", "Editing files"
		for _, p := range slices.Sorted(maps.Keys(it.Changes)) {
			c := it.Changes[p]
			call.Locations = append(call.Locations, itemLocation{p})
			if c.MovedTo != "" {
				call.Locations = append(call.Locations, itemLocation{c.MovedTo})
			}
			call.Content = append(call.Content, itemDiffs(p, c)...)
		}
		if why := itemTexts(cmp.Or(it.Stderr, it.Stdout)); result.Status == "failed" && why != nil {
			result.Content = append(slices.Clone(call.Content), why...)
		}
	case "McpToolCall":
		var got struct {
			Content []rolloutPart `json:"content"`
		}
		rolloutRead(it.Result, &got)
		call.Kind, call.Title = "execute", it.Server+": "+it.Tool
		call.RawInput = itemInput{Server: it.Server, Tool: it.Tool, Arguments: it.Arguments}
		result.Content = append(itemParts(got.Content), itemTexts(itemMessage(it.Error))...)
	case "DynamicToolCall":
		call.Kind, call.Title = "execute", it.Tool
		if !contract.RawIsNull(it.Arguments) {
			call.RawInput = itemInput{Arguments: it.Arguments}
		}
		result.Content = append(itemParts(it.ContentItems), itemTexts(itemMessage(it.Error))...)
	case "WebSearch":
		call.Kind, call.Title = "search", itemSearchTitle(it)
		for _, r := range it.Results {
			said := slices.DeleteFunc([]string{r.Title, r.URL, r.Snippet}, func(s string) bool { return s == "" })
			result.Content = append(result.Content, itemTexts(strings.Join(said, "\n"))...)
		}
	case "ImageView":
		p := rolloutPath(it.Path)
		call.Kind, call.Title, call.Locations = "read", "View Image "+p, append(call.Locations, itemLocation{p})
	case "ImageGeneration":
		call.Title = "Image generation"
		if asked := cmp.Or(it.Revised, it.Changed); asked != "" {
			result.Content = itemTexts("Revised prompt: " + asked)
		}
		var data string
		_ = json.Unmarshal(it.Result, &data)
		result.Content = append(result.Content, itemParts([]rolloutPart{{Data: data, MimeType: "image/png"}})...)
	case "SubAgentActivity":
		does := map[string]string{"started": "Start ", "interacted": "Interact with ", "interrupted": "Interrupt ", "completed": "Complete "}
		call.Title = does[it.Kind] + "subagent " + it.AgentPath[strings.LastIndexByte(it.AgentPath, '/')+1:]
	case "CollabAgentToolCall": // the file says spawn_agent, codex-acp spawnAgent
		call.Title = itemWord.ReplaceAllStringFunc(it.Tool, func(s string) string { return strings.ToUpper(s[1:]) })
		if it.Prompt != "" {
			call.RawInput = itemInput{Prompt: it.Prompt}
		}
	default:
		return call, result, false
	}
	call.Title = itemCut(cmp.Or(strings.TrimSpace(call.Title), what), itemTitleMax)
	return call, result, true
}

var itemWord = regexp.MustCompile(`_[a-z]`)

// itemCommand fills in what a command is.
func itemCommand(it *rolloutItem, call *itemCall) {
	script, cwd := itemScript(it.Command), rolloutPath(it.Cwd)
	call.RawInput = itemInput{Command: script, Cwd: cwd}
	call.Kind, call.Title = "execute", itemUnwrapped(script)
	if len(it.ParsedCmd) != 1 {
		return
	}
	switch does := it.ParsedCmd[0]; does.Type {
	case "read":
		p := itemPath(cwd, does.Path)
		call.Kind, call.Title, call.Locations = "read", "Read file '"+p+"'", append(call.Locations, itemLocation{p})
	case "list_files":
		call.Kind, call.Title = "read", "List files"
		if does.Path != "" {
			call.Title += " in '" + does.Path + "'"
		}
	case "search":
		call.Kind, call.Title = "search", "Search"
		if does.Query != "" {
			call.Title += " for '" + does.Query + "'"
		}
		switch {
		case does.Path == "":
		case does.Query != "":
			call.Title += " in " + does.Path
		default:
			call.Title += " in '" + does.Path + "'"
		}
	}
}

// itemPath is a path that a command names, seen from the folder cwd. One that leaves the folder which a path token stands
// for stays as it was written: nobody can say from here where that is.
func itemPath(cwd, p string) string {
	token, _, _ := strings.Cut(cwd, "/")
	if in := path.Join(cwd, p); cwd != "" && !path.IsAbs(p) && !strings.HasPrefix(p, "@@LF_") && strings.HasPrefix(in, token) {
		return in
	}
	return p
}

var (
	itemShell = regexp.MustCompile(`(?i)(?:^|[/\\])(?:bash|zsh|sh|pwsh|powershell)(?:\.exe)?$`)
	itemFlag  = regexp.MustCompile(`(?i)^-(?:l?c|command)$`)
	// What codex-acp takes off a command to make a title of it: a shell in front, then the quotes around all of the rest.
	itemWrap   = regexp.MustCompile(`^(?:/(?:[^\s/]+/)*)?(?:bash|zsh|sh)\s+(?:-[lc]+\s+)?`)
	itemSingle = regexp.MustCompile(`^'[^']*'$`)
	itemDouble = regexp.MustCompile(`^"(?:[^"\\]|\\(?s:.))*"$`)
	itemEscape = regexp.MustCompile("\\\\[$`\"\\\\\n]")
)

// itemScript is a command without the shell that runs it: the text behind -c.
func itemScript(command []string) string {
	if n := len(command); n > 2 && itemShell.MatchString(command[0]) && itemFlag.MatchString(command[n-2]) {
		return command[n-1]
	}
	return strings.Join(command, " ")
}

// itemUnwrapped is a script as a title. One that only runs a shell itself loses that too.
func itemUnwrapped(script string) string {
	rest := script[len(itemWrap.FindString(script)):]
	switch {
	case rest == script || strings.HasPrefix(rest, "-"):
		return script
	case itemSingle.MatchString(rest):
		return rest[1 : len(rest)-1]
	case itemDouble.MatchString(rest):
		return itemEscape.ReplaceAllStringFunc(rest[1:len(rest)-1], func(s string) string { return strings.TrimPrefix(s[1:], "\n") })
	}
	return rest
}

// itemDiffs are the changes in one file: the whole of one that is new or gone, and of another one each hunk, as it was and
// as it is.
func itemDiffs(p string, c rolloutChange) (out []any) {
	switch c.Type {
	case "add":
		return []any{itemDiff{Type: "diff", Path: p, NewText: c.Content}}
	case "delete":
		return []any{itemDiff{Type: "diff", Path: p, OldText: &c.Content}}
	}
	hunks := strings.Split("\n"+c.Diff, "\n@@")[1:] // in front of the first are at most the names of the file
	for _, hunk := range hunks {
		var was, is strings.Builder
		lines := strings.Split(strings.TrimSuffix(hunk, "\n"), "\n")[1:]
		for i, line := range lines {
			sign, text := " ", line
			if line != "" {
				sign, text = line[:1], line[1:]
			}
			if sign == `\` { // "\ No newline at end of file" is about the line before
				continue
			}
			if i+1 == len(lines) || !strings.HasPrefix(lines[i+1], `\`) {
				text += "\n"
			}
			if sign != "+" {
				was.WriteString(text)
			}
			if sign != "-" {
				is.WriteString(text)
			}
		}
		old := was.String()
		out = append(out, itemDiff{Type: "diff", Path: cmp.Or(c.MovedTo, p), OldText: &old, NewText: is.String()})
	}
	if out == nil && c.MovedTo != "" {
		out = []any{itemDiff{Type: "diff", Path: c.MovedTo, OldText: new(string)}}
	}
	return out
}

// itemSearchTitle says what a web search did. An Extension and a WebSearch have two ways to write the same action.
func itemSearchTitle(it *rolloutItem) string {
	does, title := it.Action, "Web search"
	switch does.Type {
	case "openPage", "open_page":
		if title = "Open page"; does.URL != "" {
			title += ": " + does.URL
		}
	case "findInPage", "find_in_page":
		title = "Find in page"
		if does.Pattern != "" {
			title += " for '" + does.Pattern + "'"
		}
		if does.URL != "" {
			title += " in " + does.URL
		}
	case "other":
	default:
		several := strings.Join(slices.DeleteFunc(does.Queries, func(q string) bool { return q == "" }), ", ")
		if q := cmp.Or(does.Query, several, it.Query); q != "" {
			title += ": " + q
		}
	}
	return title
}

// itemBlock is a part of a message as ACP has it, nil for one with nothing to show, such as a skill, whose name is in the
// text beside it. An image that is not in the file is only named.
func itemBlock(p rolloutPart) any {
	mime, data := p.MimeType, p.Data
	if in, ok := strings.CutPrefix(cmp.Or(p.ImageURL, p.Picture), "data:"); ok {
		mime, data, _ = strings.Cut(in, ";base64,")
	}
	switch {
	case strings.HasPrefix(mime, "image/") && data != "":
		return itemImage{"image", data, mime}
	case strings.Contains(strings.ToLower(p.Type), "image"):
		return contract.TextBlock("[image]")
	case strings.TrimSpace(p.Text) != "":
		return contract.TextBlock(p.Text)
	}
	return nil
}

// itemParts are the parts of a tool's result.
func itemParts(parts []rolloutPart) (out []any) {
	for _, p := range parts {
		if b := itemBlock(p); b != nil {
			out = append(out, itemContent{"content", b})
		}
	}
	return out
}

// itemTexts is a text as the result of a tool, nothing for an empty one.
func itemTexts(text string) []any { return itemParts([]rolloutPart{{Text: text}}) }

// itemMessage is the text of an error, which some items have as {message}.
func itemMessage(raw json.RawMessage) string {
	var text string
	var in struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &text)
	rolloutRead(raw, &in)
	return cmp.Or(text, in.Message)
}

// itemProblem is the notice of an error: its first line, and all of it when there is more.
func itemProblem(text string) itemNotice {
	text = strings.TrimSpace(text)
	title, _, _ := strings.Cut(text, "\n")
	n := itemNotice{SessionUpdate: "notice", Severity: "error", Title: itemCut(strings.TrimSpace(title), itemTitleMax)}
	if n.Title != text {
		n.Description = text
	}
	return n
}

var (
	// itemHead are the lines that Codex puts in front of what a tool printed, in the text for the model.
	itemHead = regexp.MustCompile(`^(?:(?:Chunk ID|Wall time|Exit code|Process|Original token count|Total output lines|Script)\b[^\n]*\n)+(?:Output:(?:\n|$))?`)
	itemFail = regexp.MustCompile(`(?m)^(?:Process exited with code|Exit code:) -?0*[1-9]|^Script failed`)
)

// itemOlder is the item of one of the model's own calls and its output, which is all that an older session has of a
// command.
func itemOlder(call *rolloutPayload, output json.RawMessage) *rolloutItem {
	it := &rolloutItem{Type: "DynamicToolCall", ID: call.CallID, Tool: call.Name, Arguments: call.Arguments}
	var input string // a function_call has its arguments as JSON in a string
	if json.Unmarshal(call.Arguments, &input) == nil && json.Valid([]byte(input)) {
		it.Arguments = json.RawMessage(input)
	}
	if call.Input != "" { // a custom_tool_call has a text
		it.Arguments, _ = contract.Marshal(call.Input)
	}
	var args struct {
		Script  string          `json:"cmd"`
		Command json.RawMessage `json:"command"` // a text, or its words
		Cwd     string          `json:"workdir"`
	}
	rolloutRead(it.Arguments, &args)
	if json.Unmarshal(args.Command, &it.Command) != nil {
		_ = json.Unmarshal(args.Command, &args.Script)
	}
	if args.Script != "" {
		it.Command = []string{args.Script}
	}
	if len(call.Action.Command) > 0 { // a local_shell_call
		it.Command, args.Cwd = call.Action.Command, call.Action.Cwd
	}
	if len(it.Command) > 0 {
		it.Type, it.Cwd = "CommandExecution", args.Cwd
	}

	var text string
	var parts []rolloutPart
	if json.Unmarshal(output, &text) != nil {
		rolloutRead(output, &parts)
		for _, p := range parts {
			text += p.Text
		}
	}
	head := itemHead.FindString(text)
	it.Printed = text[len(head):]
	failed := itemFail.MatchString(head) || strings.HasPrefix(it.Printed, "aborted by user")
	var oldest struct { // the first versions wrote JSON
		Output *string `json:"output"`
		Meta   struct {
			Exit int `json:"exit_code"`
		} `json:"metadata"`
	}
	if strings.HasPrefix(text, "{") && rolloutRead([]byte(text), &oldest) && oldest.Output != nil {
		it.Printed, failed = *oldest.Output, oldest.Meta.Exit != 0
	}
	if failed {
		it.Status = "failed"
	}
	it.ContentItems = append([]rolloutPart{{Text: it.Printed}}, slices.DeleteFunc(parts, func(p rolloutPart) bool { return p.Text != "" })...)
	return it
}
