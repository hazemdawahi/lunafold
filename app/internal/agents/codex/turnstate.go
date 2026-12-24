package codex

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// TurnState is mid_turn when the last turn of the session's file has the owner's words and no end, else idle (agents.md
// §8.5): a turn that was cut before its words were written never told the next Codex what to do. One that was cut without an
// end, by a crash, does not count once a later one has begun.
func (a *Adapter) TurnState(_ context.Context, sessionID string) (contract.TurnState, error) {
	c, ok := a.look(sessionID, false, true)
	switch {
	case !ok:
		return contract.TurnUnknown, rolloutMissing(sessionID)
	case c.open && c.asked:
		return contract.TurnMidTurn, nil
	}
	return contract.TurnIdle, nil
}
