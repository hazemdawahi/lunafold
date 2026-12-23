package claude

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Continuation prompt (handoff.md §11.4, §11.8, §11.9).

const (
	whereLaptop  = "your laptop"
	whereMachine = "the cloud machine"
)

// ContinuationPrompt is the exact Lunafold continuation prompt (<to> is this device's kind) with the
// §11.9 sentence naming the subagents (Agent/Task tool calls without a result in the cut turn) found
// in the session's transcript tail; without a readable transcript that sentence is left out.
func (a *Adapter) ContinuationPrompt(ctx context.Context, sessionID string, c contract.Continuation) string {
	return a.continuationPrompt(c, a.stoppedSubagents(ctx, sessionID))
}

func (a *Adapter) continuationPrompt(c contract.Continuation, subagents []string) string {
	from, to := whereMachine, whereLaptop
	if a.opts.Role == contract.DeviceMachine {
		from, to = whereLaptop, whereMachine
	}
	var b strings.Builder
	if c.Reason == contract.ContinuationAgentRestarted { // for the owner's pick above all: nothing moved (modes.md §6.1)
		b.WriteString("Lunafold restarted this session")
	} else {
		b.WriteString("Lunafold moved this session from " + from + " to " + to)
	}
	b.WriteString(" while you were working, and your last turn was interrupted.")
	if c.TurnState == contract.TurnAwaitingPermission {
		b.WriteString(" A permission request you made was cancelled; ask again if you still need it.")
	}
	if c.SpaceComplete != nil && !*c.SpaceComplete && len(c.PendingPaths) > 0 {
		b.WriteString(" These files may not have their latest changes from " + from + ": " +
			strings.Join(c.PendingPaths, ", ") + ".")
	}
	if len(subagents) > 0 {
		b.WriteString(" Subagents that were stopped: " + strings.Join(subagents, ", ") + ".")
	}
	b.WriteString(" Check the current state of the files, then continue the task from where you left off." +
		" If it was already finished, say so briefly.")
	return b.String()
}

// stoppedSubagents returns the descriptions of Agent/Task tool calls of the last turn without a
// tool_result (the turn starts at the last user prompt).
func (a *Adapter) stoppedSubagents(ctx context.Context, sessionID string) []string {
	files, err := a.Locate(ctx, sessionID)
	if err != nil {
		return nil
	}
	f, err := os.Open(files.Transcript)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	answered := map[string]bool{}
	var found []string
	_ = eachLineBackward(f, st.Size(), func(line []byte) bool {
		var rec record
		if json.Unmarshal(line, &rec) != nil || rec.IsSidechain {
			return true
		}
		msg, ok := decodeMessage(rec.Message)
		if !ok {
			return true
		}
		bs := blocks(msg.Content)
		switch rec.Type {
		case "user":
			prompt := false
			for _, b := range bs {
				switch b.Type {
				case "tool_result":
					answered[b.ToolUseID] = true
				case "text", "image":
					prompt = !rec.IsMeta && !rec.IsCompactSummary
				}
			}
			return !prompt
		case "assistant":
			for i := len(bs) - 1; i >= 0; i-- {
				b := bs[i]
				if b.Type == "tool_use" && (b.Name == "Agent" || b.Name == "Task") && !answered[b.ID] {
					if d := parseToolInput(b.Input).Description; d != "" {
						found = append(found, d)
					} else {
						found = append(found, b.Name)
					}
				}
			}
		}
		return true
	})
	for i, j := 0, len(found)-1; i < j; i, j = i+1, j-1 {
		found[i], found[j] = found[j], found[i]
	}
	return found
}
