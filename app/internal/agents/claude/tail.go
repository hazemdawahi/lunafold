package claude

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
)

// The transcript tailer (agents.md §3.3): complete lines of the logical transcript → canonical events.

// ordinalsKept bounds the per-message-id ordinal memory; the records of one API message are written
// together, so only recent ids can still receive blocks.
const ordinalsKept = 4096

// tailState is the adapter-owned part of a TailCheckpoint.
type tailState struct {
	Ordinals map[string]int `json:"o,omitempty"`
	Order    []string       `json:"q,omitempty"`
	Boundary string         `json:"b,omitempty"`
	LastTS   int64          `json:"t,omitempty"`
	Handed   bool           `json:"h,omitempty"` // it began with a handover, of which the agent makes its title
}

func (s *tailState) next(id string) int {
	if s.Ordinals == nil {
		s.Ordinals = map[string]int{}
	}
	n, ok := s.Ordinals[id]
	if !ok {
		s.Order = append(s.Order, id)
		if len(s.Order) > ordinalsKept {
			delete(s.Ordinals, s.Order[0])
			s.Order = s.Order[1:]
		}
	}
	s.Ordinals[id] = n + 1
	return n
}

// TailHash is the SHA-256 of the last min(65536, size) bytes before size (state.md §15.4).
func TailHash(r io.ReaderAt, size int64) (string, error) {
	n := max(min(size, 65536), 0)
	buf := make([]byte, n)
	if n > 0 {
		if k, err := r.ReadAt(buf, size-n); int64(k) < n {
			if err == nil || errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return "", err
		}
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:]), nil
}

// Tail reads the complete lines after cp and maps them to events. A shrunk file or a changed tail
// hash restarts from the beginning with Rewritten set.
func (a *Adapter) Tail(r io.ReaderAt, size int64, cp contract.TailCheckpoint) (contract.TailResult, error) {
	return TailTranscript(r, size, cp)
}

// TailTranscript is Tail without an Adapter (pure).
func TailTranscript(r io.ReaderAt, size int64, cp contract.TailCheckpoint) (contract.TailResult, error) {
	var st tailState
	if len(cp.State) > 0 && string(cp.State) != "null" {
		if err := json.Unmarshal(cp.State, &st); err != nil {
			st = tailState{}
			cp.Offset = 0
		}
	}
	start, rewritten := cp.Offset, false
	switch {
	case start > size:
		rewritten = true
	case start > 0:
		h, err := TailHash(r, start)
		if err != nil {
			return contract.TailResult{}, contract.Errorf(contract.CodeInternal, "tail hash: %v", err)
		}
		rewritten = h != cp.TailHash
	}
	if rewritten {
		start, st = 0, tailState{}
	}
	var events []contract.CanonicalEventInput
	end := start
	br := bufio.NewReaderSize(io.NewSectionReader(r, start, size-start), 256*1024)
	for {
		line, err := readLine(br)
		if len(line) > 0 && line[len(line)-1] == '\n' {
			evs, e := lineEvents(line[:len(line)-1], &st)
			if e != nil {
				return contract.TailResult{}, e
			}
			events = append(events, evs...)
			end += int64(len(line))
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return contract.TailResult{}, contract.Errorf(contract.CodeInternal, "read transcript: %v", err)
			}
			break
		}
	}
	h, err := TailHash(r, end)
	if err != nil {
		return contract.TailResult{}, contract.Errorf(contract.CodeInternal, "tail hash: %v", err)
	}
	state, _ := json.Marshal(st)
	return contract.TailResult{Events: events, Checkpoint: contract.TailCheckpoint{Offset: end, TailHash: h, State: state},
		Rewritten: rewritten}, nil
}

// Said reports whether somebody said something in lines of a transcript: a prompt, also one that was typed while the agent
// worked and still waits, text or a thought of the agent, or a tool call. The agent notes other things by itself, also an
// answer that no model gave, for an error or for a stopped reply that somebody only looks at. A command that only the
// terminal ran, such as /exit, has its output behind it.
func (a *Adapter) Said(lines []byte) bool {
	var waits []string
	command := false
	for line := range bytes.Lines(lines) {
		var rec record
		if json.Unmarshal(line, &rec) != nil || rec.IsSidechain {
			continue
		}
		switch {
		case rec.Type == "queue-operation" && rec.Operation == "enqueue":
			waits = append(waits, rawString(rec.Content))
		case rec.Type == "queue-operation" && len(waits) > 0:
			waits = waits[1:]
		case rec.Type == "assistant":
			if m, _ := decodeMessage(rec.Message); m.Model != "<synthetic>" {
				return true
			}
		case rec.Type == "user" && !rec.IsMeta && !rec.IsCompactSummary && !isInterruptRecord(&rec):
			text := promptText(rec.Message)
			if command = strings.HasPrefix(text, "<command-"); !command && !strings.HasPrefix(text, "<local-command-") {
				return true
			}
		}
	}
	// What begins with a tag is a notice that the agent queued for itself.
	return command || slices.ContainsFunc(waits, func(s string) bool { return !strings.HasPrefix(s, "<") })
}

// readLine returns one line including its "\n" (no length limit); a final partial line has none.
func readLine(br *bufio.Reader) ([]byte, error) {
	line, err := br.ReadSlice('\n')
	if !errors.Is(err, bufio.ErrBufferFull) {
		return line, err
	}
	full := append([]byte(nil), line...)
	for errors.Is(err, bufio.ErrBufferFull) {
		line, err = br.ReadSlice('\n')
		full = append(full, line...)
	}
	return full, err
}

type emitter struct {
	st     *tailState
	ts     int64
	uuid   *string
	events []contract.CanonicalEventInput
	err    error
}

func (e *emitter) add(key string, update any) {
	if e.err != nil {
		return
	}
	raw, err := contract.Marshal(update)
	if err != nil {
		e.err = contract.Errorf(contract.CodeInternal, "encode update: %v", err)
		return
	}
	ev, err := contract.NewEvent(key, e.ts, contract.AcpUpdateData{Update: raw, Source: "transcript", RecordUUID: e.uuid})
	if err != nil {
		e.err = contract.Errorf(contract.CodeInternal, "encode event: %v", err)
		return
	}
	e.events = append(e.events, ev)
}

// LineEvents maps one logical transcript line (without "\n") to events; state carries ordinals
// between lines. Exposed for continuation and retraction checks.
func lineEvents(line []byte, st *tailState) ([]contract.CanonicalEventInput, error) {
	var rec record
	if json.Unmarshal(line, &rec) != nil || rec.IsSidechain {
		return nil, nil
	}
	e := &emitter{st: st, ts: parseTS(rec.Timestamp)}
	if e.ts > 0 {
		st.LastTS = e.ts
	} else {
		e.ts = st.LastTS
	}
	if rec.UUID != "" {
		u := rec.UUID
		e.uuid = &u
	}
	switch rec.Type {
	case "user":
		userEvents(e, &rec)
	case "assistant":
		assistantEvents(e, &rec)
	case "system":
		systemEvents(e, &rec)
	case "ai-title", "custom-title":
		title := rec.AITitle
		if rec.Type == "custom-title" {
			title = rec.CustomTitle
		}
		if title != "" && !(st.Handed && rec.Type == "ai-title") {
			e.add(contract.TitleEventKey(line), sessionInfoUpdate{SessionUpdate: "session_info_update", Title: title})
		}
	case "permission-mode": // not "mode": that record says normal or coordinator, which is no permission mode
		mode := rawString(rec.PermissionMode)
		if mode == "" {
			mode = rawString(rec.Mode)
		}
		if mode != "" {
			e.add(contract.ModeEventKey(line), modeUpdate{SessionUpdate: "current_mode_update", CurrentModeID: mode})
		}
	}
	return e.events, e.err
}

func userEvents(e *emitter, rec *record) {
	if rec.IsMeta || rec.UUID == "" {
		return
	}
	msg, ok := decodeMessage(rec.Message)
	if !ok {
		return
	}
	bs := blocks(msg.Content)
	if rec.IsCompactSummary {
		var texts []string
		for _, b := range bs {
			if b.Type == "text" {
				texts = append(texts, b.Text)
			}
		}
		boundary := e.st.Boundary
		if boundary == "" {
			boundary = rec.UUID
		}
		e.add(contract.CompactSummaryEventKey(boundary), compactionSummary{SessionUpdate: "compaction_summary_chunk",
			CompactionID: boundary, Content: textBlock{Type: "text", Text: strings.Join(texts, "\n")}})
		return
	}
	if isInterruptRecord(rec) {
		desc := ""
		for _, b := range bs {
			if b.Type == "text" {
				desc = b.Text
				break
			}
		}
		n := noticeUpdate{SessionUpdate: "notice", Severity: "info", Title: "Interrupted"}
		if desc != "" {
			n.Description = &desc
		}
		e.add(contract.SysEventKey(rec.UUID), n)
		return
	}
	n := 0
	for _, b := range bs {
		switch b.Type {
		case "text":
			if n == 0 && handover.Starts(b.Text) { // another agent had the conversation before (agent-profiles.md §7)
				e.st.Handed = true
				e.add(contract.SysEventKey(rec.UUID), noticeUpdate{SessionUpdate: "notice", Severity: "info", Title: handover.Notice})
				b.Text = handover.Behind(b.Text)
			}
			if n > 0 || b.Text != "" {
				e.add(contract.MsgEventKey(rec.UUID, n), chunkUpdate{SessionUpdate: "user_message_chunk",
					Content: textBlock{Type: "text", Text: b.Text}, MessageID: rec.UUID})
			}
			n++ // a handover counts too, as in the prompt that the engine sent
		case "image":
			img, ok := imageOf(b)
			if ok {
				e.add(contract.MsgEventKey(rec.UUID, n), chunkUpdate{SessionUpdate: "user_message_chunk", Content: img,
					MessageID: rec.UUID})
			}
			n++
		case "tool_result":
			if b.ToolUseID == "" {
				continue
			}
			status := "completed"
			if b.IsError {
				status = "failed"
			}
			e.add(contract.ToolResultEventKey(b.ToolUseID), toolResultUpdate{SessionUpdate: "tool_call_update",
				ToolCallID: b.ToolUseID, Status: status, Content: toolResultContent(b.Content)})
		}
	}
}

func assistantEvents(e *emitter, rec *record) {
	msg, ok := decodeMessage(rec.Message)
	if !ok {
		return
	}
	id := msg.ID
	if id == "" {
		id = rec.UUID
	}
	if id == "" {
		return
	}
	for _, b := range blocks(msg.Content) {
		switch b.Type {
		case "text":
			e.add(contract.MsgEventKey(id, e.st.next(id)), chunkUpdate{SessionUpdate: "agent_message_chunk",
				Content: textBlock{Type: "text", Text: b.Text}, MessageID: id})
		case "thinking":
			e.add(contract.MsgEventKey(id, e.st.next(id)), chunkUpdate{SessionUpdate: "agent_thought_chunk",
				Content: textBlock{Type: "text", Text: b.Thinking}, MessageID: id})
		case "tool_use":
			if b.ID == "" {
				continue
			}
			e.add(contract.ToolEventKey(b.ID), toolCall(b))
			if b.Name == "TodoWrite" {
				e.add(contract.PlanEventKey(b.ID), todoPlan(b.Input))
			}
		}
	}
}

func systemEvents(e *emitter, rec *record) {
	if rec.UUID == "" {
		return
	}
	switch rec.Subtype {
	case "compact_boundary":
		e.st.Boundary = rec.UUID
		e.add(contract.CompactEventKey(rec.UUID), compactionUpdate{SessionUpdate: "compaction_update",
			CompactionID: rec.UUID, Status: "completed"})
	case "informational", "local_command":
		e.add(contract.SysEventKey(rec.UUID), notice("info", rawString(rec.Content), rec.Subtype))
	case "api_error":
		desc := rawString(rec.Content)
		var apiErr struct {
			Message   string `json:"message"`
			Formatted string `json:"formatted"`
		}
		if json.Unmarshal(rec.Error, &apiErr) == nil {
			switch {
			case apiErr.Formatted != "":
				desc = apiErr.Formatted
			case apiErr.Message != "":
				desc = apiErr.Message
			}
		}
		n := noticeUpdate{SessionUpdate: "notice", Severity: "error", Title: "API error"}
		if desc != "" {
			n.Description = &desc
		}
		e.add(contract.SysEventKey(rec.UUID), n)
	}
}

// notice uses the first line of text as the title (at most 200 characters) and the whole text as
// the description when it says more.
func notice(severity, text, fallback string) noticeUpdate {
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	title := cutTitle(strings.TrimSpace(first))
	if title == "" {
		title = fallback
	}
	n := noticeUpdate{SessionUpdate: "notice", Severity: severity, Title: title}
	if t := strings.TrimSpace(text); t != "" && t != title {
		n.Description = &t
	}
	return n
}
