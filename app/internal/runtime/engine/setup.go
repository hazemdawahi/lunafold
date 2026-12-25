package engine

import (
	"context"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// takeSetup makes a machine take the stored setup of ag before that agent gets a prompt or starts for a new session, so that
// a permission taken back on a laptop no longer counts (state.md §14.6, D-908). It holds the caller back for at most
// promptSetupWaitMs: Apply can sit behind the agent state's lock, which does not listen to ctx. What it could not take
// in that time, the next pass takes.
func (e *Engine) takeSetup(ctx context.Context, ag Agent) {
	if e.d.Role != contract.DeviceMachine || ag.State == nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := e.d.Clock.NewTimer(contract.PromptSetupWaitMs * time.Millisecond)
	defer timer.Stop()
	done := make(chan error, 1)
	go func() {
		_, err := ag.State.Apply(ctx)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil && ctx.Err() == nil {
			e.log.Warn("setup before a prompt", "err", err)
		}
	case <-timer.C():
		e.log.Warn("setup before a prompt: not taken in time")
	case <-ctx.Done():
	}
}
