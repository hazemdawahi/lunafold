package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Turn-state detection from the transcript alone (agents.md §3.4, claude-state.md §4).

// endedStops are the assistant stop reasons that end a turn.
var endedStops = map[string]bool{"end_turn": true, "stop_sequence": true, "max_tokens": true, "refusal": true}

// TurnState classifies the transcript tail: idle (the turn ended) or mid_turn. The transcript cannot
// show a pending permission prompt, so awaiting_permission comes only from hooks.
func (a *Adapter) TurnState(ctx context.Context, sessionID string) (contract.TurnState, error) {
	files, err := a.Locate(ctx, sessionID)
	if err != nil {
		return contract.TurnUnknown, err
	}
	f, err := os.Open(files.Transcript)
	if err != nil {
		return contract.TurnUnknown, contract.Errorf(contract.CodeNotFound, "transcript: %v", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return contract.TurnUnknown, contract.Errorf(contract.CodeInternal, "transcript: %v", err)
	}
	return TranscriptTurnState(f, st.Size())
}

// leafKind is what a record says about the turn.
type leafKind int

const (
	leafSkip leafKind = iota
	leafEnded
	leafMid
)

// classify decides a leaf candidate; results maps tool_use ids answered later in the file.
func classify(rec *record, answered map[string]bool) leafKind {
	if rec.IsSidechain {
		return leafSkip
	}
	switch rec.Type {
	case "user":
		if rec.IsMeta || rec.IsCompactSummary {
			return leafSkip
		}
		if isInterruptRecord(rec) {
			return leafEnded
		}
		return leafMid
	case "assistant":
		if rec.IsAPIErrorMessage {
			return leafEnded
		}
		msg, ok := decodeMessage(rec.Message)
		if !ok {
			return leafSkip
		}
		for _, b := range blocks(msg.Content) {
			if b.Type == "tool_use" && !answered[b.ID] {
				return leafMid
			}
		}
		if msg.StopReason != nil && endedStops[*msg.StopReason] {
			return leafEnded
		}
		return leafMid
	case "system":
		if rec.Subtype == "api_error" {
			return leafEnded
		}
	}
	return leafSkip
}

// TranscriptTurnState reads backwards from size until a record decides the turn state.
func TranscriptTurnState(r io.ReaderAt, size int64) (contract.TurnState, error) {
	answered := map[string]bool{}
	var leafState contract.TurnState
	found := false
	err := eachLineBackward(r, size, func(line []byte) bool {
		var rec record
		if json.Unmarshal(line, &rec) != nil {
			return true
		}
		if rec.Type == "user" && !rec.IsSidechain {
			if msg, ok := decodeMessage(rec.Message); ok {
				for _, b := range blocks(msg.Content) {
					if b.Type == "tool_result" {
						answered[b.ToolUseID] = true
					}
				}
			}
		}
		switch classify(&rec, answered) {
		case leafEnded:
			leafState, found = contract.TurnIdle, true
			return false
		case leafMid:
			leafState, found = contract.TurnMidTurn, true
			return false
		}
		return true
	})
	if err != nil {
		return contract.TurnUnknown, contract.Errorf(contract.CodeInternal, "read transcript: %v", err)
	}
	if !found {
		return contract.TurnIdle, nil
	}
	return leafState, nil
}

// eachLineBackward calls fn with complete lines from the end (a trailing partial line is skipped)
// until fn returns false.
func eachLineBackward(r io.ReaderAt, size int64, fn func([]byte) bool) error {
	const block = 64 * 1024
	var pending [][]byte // later pieces of the current line, in file order
	first := true        // bytes after the final newline are an incomplete line
	emit := func(head []byte) bool {
		line := head
		if len(pending) > 0 {
			line = append([]byte(nil), head...)
			for _, p := range pending {
				line = append(line, p...)
			}
			pending = nil
		}
		if first {
			first = false
			return true
		}
		return len(line) == 0 || fn(line)
	}
	for pos := size; pos > 0; {
		n := min(int64(block), pos)
		pos -= n
		buf := make([]byte, n)
		if k, err := r.ReadAt(buf, pos); int64(k) < n {
			if err == nil || err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return err
		}
		for {
			i := bytes.LastIndexByte(buf, '\n')
			if i < 0 {
				break
			}
			if !emit(buf[i+1:]) {
				return nil
			}
			buf = buf[:i]
		}
		if len(buf) > 0 {
			pending = append([][]byte{buf}, pending...)
		}
	}
	if !first {
		emit(nil)
	}
	return nil
}
