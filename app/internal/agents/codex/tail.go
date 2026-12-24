package codex

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Tail maps the complete lines after cp to canonical events (agents.md §8.6).
func (a *Adapter) Tail(r io.ReaderAt, size int64, cp contract.TailCheckpoint) (contract.TailResult, error) {
	return rolloutTail(r, size, cp)
}

// tailState is the adapter's part of a TailCheckpoint. The last two are for a session in the older form.
type tailState struct {
	TS    int64      `json:"ts,omitempty"`    // of the last line
	Parts []tailPart `json:"parts,omitempty"` // of the newest messages, how many parts there were
	Older bool       `json:"older,omitempty"`
	Asked string     `json:"asked,omitempty"` // the id of the owner's message, when the last line is the one the model got
	Calls []tailCall `json:"calls,omitempty"` // the model's calls without an output so far
}

type tailPart struct {
	ID string `json:"id"`
	N  int    `json:"n"`
}

// tailCall is where a call is in the file: with its output there, it is read again.
type tailCall struct {
	ID   string `json:"id"`
	At   int64  `json:"at"`
	Size int64  `json:"size"`
}

// What a checkpoint keeps at most. The parts of a message follow each other, and a call without an output was cut.
const (
	tailPartsKept = 16
	tailCallsKept = 64
)

// tailWait is a line of an older session with a text whose id is in the line behind it.
type tailWait struct {
	at      int64
	ts      int64
	thought bool
	raw     bool // of a thought: what is shown when there is no summary
	text    string
	hash    string
}

// tailer reads one session's lines.
type tailer struct {
	r      io.ReaderAt
	st     tailState
	wait   []tailWait
	events []contract.CanonicalEventInput
	err    error
}

func rolloutTail(r io.ReaderAt, size int64, cp contract.TailCheckpoint) (contract.TailResult, error) {
	fail := func(err error) (contract.TailResult, error) {
		return contract.TailResult{}, contract.Errorf(contract.CodeInternal, "read a session of Codex: %v", err)
	}
	t := &tailer{r: r}
	if len(cp.State) > 0 && json.Unmarshal(cp.State, &t.st) != nil {
		cp, t.st = contract.TailCheckpoint{}, tailState{}
	}
	rewritten := cp.Offset > size
	if cp.Offset > 0 && !rewritten {
		h, err := rolloutHash(r, cp.Offset)
		if err != nil {
			return fail(err)
		}
		rewritten = h != cp.TailHash
	}
	if rewritten {
		cp, t.st = contract.TailCheckpoint{}, tailState{}
	}
	end, err := rolloutLines(r, cp.Offset, size, t.line)
	if err = cmp.Or(t.err, err); err != nil {
		return fail(err)
	}
	if len(t.wait) > 0 {
		end = t.wait[0].at // read again when the next line is there
	}
	if end != cp.Offset {
		if cp.TailHash, err = rolloutHash(r, end); err != nil {
			return fail(err)
		}
	}
	state, _ := json.Marshal(t.st)
	return contract.TailResult{Events: t.events, Checkpoint: contract.TailCheckpoint{Offset: end, TailHash: cp.TailHash, State: state},
		Rewritten: rewritten}, nil
}

// line takes in the line at at.
func (t *tailer) line(line []byte, at int64) bool {
	if at == 0 {
		m := rolloutMetaOf(line)
		t.st.Older = m != nil && m.older()
		return true
	}
	var l rolloutLine
	if (rolloutHas(line, rolloutEventLine) || t.st.Older && rolloutHas(line, rolloutModelLine)) && !rolloutRead(line, &l) {
		l = rolloutLine{} // no JSON: a crash cut the line, and Codex put its end there later
	}
	p := &l.Payload
	if t.st.Older {
		if l.Type == rolloutEventLine && (p.Type == "agent_message" || p.Type == "agent_reasoning" || p.Type == "agent_reasoning_raw_content") {
			w := tailWait{at: at, ts: rolloutTime(l.Timestamp), thought: p.Type != "agent_message", raw: p.Type == "agent_reasoning_raw_content",
				text: cmp.Or(p.Message, p.Text), hash: tailHash(line)}
			if len(t.wait) > 0 && t.wait[0].thought != w.thought {
				t.settle("")
			}
			t.wait = append(t.wait, w)
			return t.err == nil
		}
		id := ""
		if l.Type == rolloutModelLine && len(t.wait) > 0 && (t.wait[0].thought && p.Type == "reasoning" || !t.wait[0].thought && p.Type == "message" && p.Role == "assistant") {
			id = p.ID
		}
		t.settle(id)
	}
	asked := t.st.Asked
	t.st.Asked = ""
	t.st.TS = cmp.Or(rolloutTime(l.Timestamp), t.st.TS)
	switch l.Type {
	case rolloutEventLine:
		t.event(p, asked, line)
	case rolloutModelLine:
		t.model(p, line, at)
	}
	return t.err == nil
}

// add gives an event.
func (t *tailer) add(key string, update any) {
	raw, err := contract.Marshal(update)
	if err == nil {
		var ev contract.CanonicalEventInput
		if ev, err = contract.NewEvent(key, t.st.TS, contract.AcpUpdateData{Update: raw, Source: "transcript"}); err == nil {
			t.events = append(t.events, ev)
		}
	}
	t.err = cmp.Or(t.err, err)
}

// tailHash is the id of a line without one.
func tailHash(line []byte) string { return contract.SHA256Hex(line)[:16] }

// tailUsable are the ids that fit into an event key: the router takes no space there and no more than 250 characters.
var tailUsable = regexp.MustCompile(`^[!-~]{1,200}$`)

// tailID is id, or that of the line when there is none.
func tailID(id string, line []byte) string {
	if tailUsable.MatchString(id) {
		return id
	}
	return tailHash(line)
}

// chunk gives the next part of the message id.
func (t *tailer) chunk(kind, id string, content any) {
	i := slices.IndexFunc(t.st.Parts, func(p tailPart) bool { return p.ID == id })
	if i < 0 {
		t.st.Parts = append(t.st.Parts, tailPart{ID: id})
		t.st.Parts = t.st.Parts[max(0, len(t.st.Parts)-tailPartsKept):]
		i = len(t.st.Parts) - 1
	}
	t.add(contract.MsgEventKey(id, t.st.Parts[i].N), itemChunk{kind, content, id})
	t.st.Parts[i].N++
}

// settle gives the texts that waited for the id in the line behind them, "" when that has none.
func (t *tailer) settle(id string) {
	summary := slices.ContainsFunc(t.wait, func(w tailWait) bool { return w.thought && !w.raw })
	for _, w := range t.wait {
		t.st.TS = cmp.Or(w.ts, t.st.TS)
		if w.raw && summary || strings.TrimSpace(w.text) == "" {
			continue
		}
		kind := "agent_message_chunk"
		if w.thought {
			kind = "agent_thought_chunk"
		}
		of := w.hash
		if tailUsable.MatchString(id) {
			of = id
		}
		t.chunk(kind, of, contract.TextBlock(w.text))
	}
	t.wait = nil
}

// event maps an event. asked is the id of the owner's message in the line before, in an older session.
func (t *tailer) event(p *rolloutPayload, asked string, line []byte) {
	switch p.Type {
	case rolloutItemDone:
		if p.Item != nil {
			t.item(p.Item, line)
		}
	case "turn_aborted":
		if p.Reason == "interrupted" {
			t.add(contract.SysEventKey(tailID(p.TurnID, line)+":aborted"), itemNotice{SessionUpdate: "notice", Severity: "info", Title: "Interrupted"})
		}
	case "task_complete", "turn_complete":
		if why := itemMessage(p.Error); strings.TrimSpace(why) != "" {
			t.add(contract.SysEventKey(tailID(p.TurnID, line)+":error"), itemProblem(why))
		}
	case "thread_rolled_back":
		title := "The last turn was taken back"
		if p.NumTurns > 1 {
			title = fmt.Sprintf("The last %d turns were taken back", p.NumTurns)
		}
		if p.NumTurns > 0 {
			t.add(contract.SysEventKey(tailHash(line)), itemNotice{SessionUpdate: "notice", Severity: "info", Title: title})
		}
	default:
		if t.st.Older {
			t.older(p, asked, line)
		}
	}
}

// item maps an item.
func (t *tailer) item(it *rolloutItem, line []byte) {
	id := tailID(it.ID, line)
	switch it.Type {
	case "UserMessage", "AgentMessage":
		kind := "user_message_chunk"
		if it.Type == "AgentMessage" {
			kind = "agent_message_chunk"
		}
		for _, part := range it.Content {
			if b := itemBlock(part); b != nil {
				t.chunk(kind, id, b)
			}
		}
	case "Plan":
		if b := itemBlock(rolloutPart{Text: it.Text}); b != nil {
			t.chunk("agent_message_chunk", id, b)
		}
	case "Reasoning":
		texts := it.SummaryText
		if len(texts) == 0 {
			texts = it.RawContent
		}
		for _, text := range texts {
			if b := itemBlock(rolloutPart{Text: text}); b != nil {
				t.chunk("agent_thought_chunk", id, b)
			}
		}
	case "ContextCompaction":
		t.add(contract.CompactEventKey(id), itemCompaction{"compaction_update", id, "completed"})
	case "EnteredReviewMode", "ExitedReviewMode":
		title := "Review started"
		if it.Type == "ExitedReviewMode" {
			title = "Review ended"
		}
		t.add(contract.SysEventKey(id), itemNotice{SessionUpdate: "notice", Severity: "info", Title: title})
	default:
		if call, result, ok := itemTool(it, id); ok {
			t.add(contract.ToolEventKey(id), call)
			t.add(contract.ToolResultEventKey(id), result)
		}
	}
}

// tailOlder are the events of an older session that a newer one writes as an item, and which item.
var tailOlder = map[string]string{"user_message": "UserMessage", "patch_apply_end": "FileChange", "mcp_tool_call_end": "McpToolCall",
	"web_search_end": "WebSearch", "image_generation_end": "ImageGeneration", "sub_agent_activity": "SubAgentActivity",
	"context_compacted": "ContextCompaction", "entered_review_mode": "EnteredReviewMode", "exited_review_mode": "ExitedReviewMode"}

// older maps an event of an older session. It has the fields of the item one level up.
func (t *tailer) older(p *rolloutPayload, asked string, line []byte) {
	it := p.rolloutItem
	it.Type, it.ID = tailOlder[p.Type], cmp.Or(p.CallID, p.EventID, p.ItemID)
	switch it.Type {
	case "":
		return
	case "UserMessage":
		it.ID, it.Content = asked, []rolloutPart{{Text: p.Message}}
		for _, at := range p.Images {
			it.Content = append(it.Content, rolloutPart{Type: "image", ImageURL: at})
		}
		for range len(p.FileIDs) + len(p.LocalImages) {
			it.Content = append(it.Content, rolloutPart{Type: "image"})
		}
	case "McpToolCall":
		var got struct {
			Ok  json.RawMessage
			Err json.RawMessage
		}
		var said struct {
			IsError bool `json:"isError"`
		}
		rolloutRead(p.Result, &got)
		rolloutRead(got.Ok, &said)
		it.Server, it.Tool, it.Arguments = p.Invocation.Server, p.Invocation.Tool, p.Invocation.Arguments
		if it.Result, it.Error = got.Ok, got.Err; got.Err != nil || said.IsError {
			it.Status = "failed"
		}
	}
	t.st.Calls = slices.DeleteFunc(t.st.Calls, func(c tailCall) bool { return c.ID == it.ID }) // the call itself says less
	t.item(&it, line)
}

// model reads the model's own messages and calls, which hold what the events of an older session leave out: the id of a
// message, and each command.
func (t *tailer) model(p *rolloutPayload, line []byte, at int64) {
	switch p.Type {
	case "message":
		if p.Role == "user" {
			t.st.Asked = p.ID
		}
	case "function_call", "custom_tool_call", "local_shell_call":
		t.st.Calls = append(t.st.Calls, tailCall{p.CallID, at, int64(len(line))})
		t.st.Calls = t.st.Calls[max(0, len(t.st.Calls)-tailCallsKept):]
	case "function_call_output", "custom_tool_call_output":
		i := slices.IndexFunc(t.st.Calls, func(c tailCall) bool { return c.ID == p.CallID })
		if i < 0 {
			return
		}
		raw := make([]byte, t.st.Calls[i].Size)
		var call rolloutLine
		if n, err := t.r.ReadAt(raw, t.st.Calls[i].At); n < len(raw) {
			t.err = cmp.Or(t.err, err)
			return
		}
		rolloutRead(raw, &call)
		t.st.Calls = slices.Delete(t.st.Calls, i, i+1)
		t.item(itemOlder(&call.Payload, p.Output), line)
	}
}
