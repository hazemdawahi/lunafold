package codex

import (
	"context"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ContinuationPrompt is the prompt of handoff.md §11 rules 4, 8 and 12. c.CutText has this device's paths.
func (a *Adapter) ContinuationPrompt(_ context.Context, _ string, c contract.Continuation) string {
	here := "your laptop"
	if a.o.Role == contract.DeviceMachine {
		here = "the cloud machine"
	}
	text := "Lunafold stopped your last turn before it ended, and now continues this session on " + here + "."
	if c.Reason == contract.ContinuationAgentRestarted {
		text = "Lunafold restarted this session while you were working, and your last turn was interrupted."
	}
	if c.TurnState == contract.TurnAwaitingPermission {
		text += " A permission request you made was cancelled; ask again if you still need it."
	}
	if c.SpaceComplete != nil && !*c.SpaceComplete && len(c.PendingPaths) > 0 {
		text += " These files may not have their latest changes: " + strings.Join(c.PendingPaths, ", ") + "."
	}
	text += " " + contract.CutReplyNote(c.CutText) + "Check the current state of the files, then continue the task from where you left off."
	if c.CutText != "" {
		text += " Do not repeat what you had already written."
	}
	return text + " If it was already finished, say so briefly."
}
