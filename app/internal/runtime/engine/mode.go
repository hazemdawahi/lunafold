package engine

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// setModeWait bounds the agent's own session/set_mode: the router holds the next prompt until the
// mode change is answered.
const setModeWait = 30 * time.Second

// onSetMode applies the owner's mode change to a running session (stream.md §5, D-143). The ack
// goes out once the agent's own session/set_mode returned. A session that is not running here
// under that lease answers invalid_state: the router then keeps the wish for the next holder. Any
// other error refuses the mode, and a canonical notice says why.
func (e *Engine) onSetMode(_ context.Context, m *contract.SessionSetModeMsg) (any, error) {
	s := e.session(m.SessionID)
	if s == nil || s.currentEpoch() != m.Epoch {
		if l, ok := e.d.Leases.Lease(m.SessionID); ok && l.Epoch == m.Epoch && l.Kind == contract.RunnerTUI {
			return nil, contract.NewError(contract.CodeOpenInTerminal, "the session is open in a terminal, which keeps its own mode")
		}
		return nil, contract.NewError(contract.CodeInvalidState, "the session does not run here under that lease")
	}
	d := wsclient.NewDeferred()
	before, done := s.modeTurn()
	go func() {
		<-before
		defer done()
		d.Resolve(nil, s.setMode(m.ID, m.AgentModeID))
	}()
	return d, nil
}

// modeTurn queues a mode change behind the ones that arrived before it: before closes once those
// ended, done ends this one. So two changes in flight (two taps, two viewers) take effect in the
// order the router sent them, and their records reach it in that order; side by side the agent
// could end in the first mode while the router shows the second.
func (s *session) modeTurn() (before <-chan struct{}, done func()) {
	next := make(chan struct{})
	s.mu.Lock()
	prev := s.modeTail
	s.modeTail = next
	s.mu.Unlock()
	if prev == nil {
		prev = make(chan struct{})
		close(prev)
	}
	return prev, func() { close(next) }
}

// setMode changes the agent's mode and reports it; reqID is the id of the session.set_mode message,
// which keys the events of this change (a repeated message repeats them, the router keeps one).
func (s *session) setMode(reqID, mode string) error {
	s.mu.Lock()
	epoch, ready := s.epoch, s.phase == phaseReady
	s.mu.Unlock()
	if !ready || s.ctx.Err() != nil {
		return contract.NewError(contract.CodeInvalidState, "the session is leaving this device")
	}
	err := s.applyMode(reqID, mode)
	if err == nil || s.ctx.Err() != nil {
		return err
	}
	s.mu.Lock()
	ready = s.phase == phaseReady
	s.mu.Unlock()
	if !ready {
		return contract.NewError(contract.CodeInvalidState, "the session is leaving this device")
	}
	// Refused: the owner reads why in the session (modes.md §6).
	body := asContractError(err).Body()
	notice, _ := contract.Marshal(map[string]string{"sessionUpdate": "notice", "severity": "warning",
		"title": contract.ModeNotChangedTitle, "description": body.Message})
	_ = s.e.emit(s.ctx, s.id, epoch, s.e.event("notice:"+reqID, &contract.AcpUpdateData{Update: notice, Source: "runner"}))
	return err
}

func (s *session) applyMode(reqID, mode string) error {
	e := s.e
	if !e.modeAllowed(&mode) {
		return contract.Errorf(contract.CodeModeNotAllowed,
			"This laptop does not take the mode %q from the web. Its remoteSessionModes setting lists the modes it takes.", mode)
	}
	ap, err := s.ensureAgent(s.ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	seen := s.modeUpdates
	s.mu.Unlock()
	ctx, cancel := e.withTimeout(s.ctx, setModeWait)
	err = ap.acp.SetMode(ctx, s.id, mode)
	timedOut := ctx.Err() != nil && s.ctx.Err() == nil
	cancel()
	var refused *contract.ACPError
	switch {
	case err == nil:
	case errors.As(err, &refused):
		return contract.Errorf(contract.CodeInvalidRequest, "The agent does not offer the mode %q.", mode)
	case timedOut:
		return contract.Errorf(contract.CodeUnavailable, "The agent did not answer the change to the mode %q.", mode)
	default:
		return err
	}
	s.mu.Lock()
	reported := s.modeUpdates != seen
	inEffect := mode
	if reported {
		inEffect = s.modeNow // the agent named the mode it is in during the call
	}
	s.modeWanted = inEffect
	s.mu.Unlock()
	if inEffect != mode {
		// The adapter reports a mode only when it is not the one asked for (claude-agent-acp 0.118.1
		// setSessionMode: a fallback, or the mode Claude Code names in its answer). The agent's own
		// update is the record of the mode in effect; the change the owner asked for did not happen.
		return contract.Errorf(contract.CodeInvalidRequest, "The agent went to the mode %q, not %q.", inEffect, mode)
	}
	if !reported {
		// The adapter said nothing, so the device records the change itself.
		u, _ := contract.Marshal(map[string]string{"sessionUpdate": "current_mode_update", "currentModeId": mode})
		s.update(u, contract.ModeEventKey([]byte(reqID+":"+mode)))
	}
	return nil
}

// reapplyMode puts a newly started agent of this lease back into the mode the owner picked: an
// adapter resumes with the mode of the last reply, not with one set after it (adapter issue #1842).
func (s *session) reapplyMode(ctx context.Context, ap *agentProc) {
	s.mu.Lock()
	mode := s.modeWanted
	s.mu.Unlock()
	if mode == "" {
		return
	}
	cctx, cancel := s.e.withTimeout(ctx, setModeWait)
	defer cancel()
	if err := ap.acp.SetMode(cctx, s.id, mode); err != nil {
		s.e.log.Warn("the picked mode was not set again after the agent restarted", "sessionId", s.id, "code", string(contract.CodeOf(err)))
		return
	}
	s.mu.Lock()
	s.snapshot.AgentModes = contract.Some(withCurrentMode(s.snapshot.AgentModes, mode))
	s.mu.Unlock()
}

// noteModes records the modes of a session/new or session/resume result ({currentModeId,
// availableModes}) in the snapshot, so viewers and the router know what the agent offers.
func (s *session) noteModes(result json.RawMessage) {
	var r struct {
		Modes json.RawMessage `json:"modes"`
	}
	var st struct {
		CurrentModeID string `json:"currentModeId"`
	}
	if json.Unmarshal(result, &r) != nil || json.Unmarshal(r.Modes, &st) != nil || st.CurrentModeID == "" {
		return
	}
	s.mu.Lock()
	s.snapshot.AgentModes = contract.Some(contract.AcpSessionModeState(r.Modes))
	s.mu.Unlock()
}
