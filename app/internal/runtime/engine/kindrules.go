package engine

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the kind of an agent decides in a session. It comes from what the adapter says of its agent (Capabilities,
// PhoneModes), never from the agent's name.

func (a Agent) caps() contract.AgentCaps {
	if a.Adapter == nil {
		return contract.AgentCaps{}
	}
	return a.Adapter.Capabilities()
}

// simple reports whether no other device can load the agent's own session, so that a conversation moves as text, between
// replies: a reply that is cut has ended then, as when the owner stops it (handoff.md §13).
func (a Agent) simple() bool { return a.Adapter != nil && !a.caps().ACPLoad }

// interrupted reports whether the record that Lunafold keeps for a simple agent ends with a reply that was stopped, which
// its turn state counts as an end: whether that reply goes on is the router's to say, which knows who stopped it. false for
// an agent whose own transcript says it (transcriptUsers).
func (a Agent) interrupted(ctx context.Context, sid string) bool {
	r, ok := a.itself().(interface {
		Interrupted(ctx context.Context, sid string) bool
	})
	return ok && r.Interrupted(ctx, sid)
}

// ownModes are the modes in which a web page may use an agent whose modes are not Claude's, the first one first. nil: the
// agent has no modes, and its sessions start without one; none in a list that is not nil: it starts from no page. own is
// false for an agent that keeps to the lists of modes.md §6.
func (a Agent) ownModes() (list []contract.AgentModeName, own bool) {
	if p, ok := a.itself().(contract.PhoneModes); ok {
		return p.PhoneModes(), true
	}
	return nil, false
}

// itself is the agent's own adapter, which one that adds something to it can hide.
func (a Agent) itself() contract.AgentAdapter {
	if w, ok := a.Adapter.(interface{ Unwrap() contract.AgentAdapter }); ok {
		return w.Unwrap()
	}
	return a.Adapter
}

// name is the agent's name for people.
func (a Agent) name() string {
	if n, ok := a.itself().(interface{ Name() string }); ok {
		return n.Name()
	}
	return contract.AgentName(a.Kind())
}

// modeName is the name of a mode of the agent for people.
func (a Agent) modeName(mode string) string {
	list, own := a.ownModes()
	if i := slices.IndexFunc(list, func(m contract.AgentModeName) bool { return m.ID == mode }); i >= 0 {
		return list[i].Name
	}
	if own { // SessionModeName knows Claude's: another agent's mode of the same id can be another thing
		return `"` + mode + `"`
	}
	return contract.SessionModeName(mode)
}

// allowedMode is the mode a web request names for a session of ag, and whether this device takes it from the web. A request
// without one, or with DefaultSessionMode where the agent has no such mode, means the agent's first mode (agents.md §3.12).
func (e *Engine) allowedMode(ag Agent, mode *string) (string, bool) {
	m := contract.DefaultSessionMode
	if mode != nil {
		m = *mode
	}
	if list, own := ag.ownModes(); own && (m == "" || m == contract.DefaultSessionMode && !e.modeAllowed(ag, m)) {
		m = ""
		if len(list) > 0 {
			m = list[0].ID
		}
	}
	return m, e.modeAllowed(ag, m) || e.covers(ag, m)
}

// covers reports whether this device takes mode, one of OwnerYesModes, for a session of ag that the owner picked it for: his
// yes stands here (Deps.Covers; modes.md §6.1).
func (e *Engine) covers(ag Agent, mode string) bool {
	if _, own := ag.ownModes(); own {
		return false
	}
	return slices.Contains(contract.OwnerYesModes, mode) && e.d.Covers != nil && e.d.Covers(mode)
}

// modeAllowed checks a mode from the web against this device's list, on a machine too (SEC-6, D-342): the agent's own one,
// else RemoteModes, nil meaning DefaultRemoteSessionModes. DefaultSessionMode is always taken there and a mode of
// NeverRemoteSessionModes never: a session gets one of those only as the owner's pick (session.takes).
func (e *Engine) modeAllowed(ag Agent, mode string) bool {
	if own, ok := ag.ownModes(); ok {
		return own == nil && mode == "" || slices.ContainsFunc(own, func(m contract.AgentModeName) bool { return m.ID == mode })
	}
	if slices.Contains(contract.NeverRemoteSessionModes, mode) {
		return false
	}
	if mode == contract.DefaultSessionMode {
		return true
	}
	var list []string
	if e.d.RemoteModes != nil {
		list = e.d.RemoteModes()
	}
	if list == nil {
		list = contract.DefaultRemoteSessionModes
	}
	return slices.Contains(list, mode)
}

// ownMode is the mode of a session of an agent with its own modes that has none of this lease yet: the one the router
// knows, else that of its last prompt, else the one that the agent is in, else the first. known: the router has it.
func (s *session) ownMode(ctx context.Context, reported string) (mode string, known bool) {
	if s.grantMode != "" && s.takes(s.grantMode) {
		return s.grantMode, true
	}
	for _, m := range []string{s.ag.Adapter.SessionMode(ctx, s.id), reported} {
		if m != "" && s.takes(m) {
			return m, false
		}
	}
	mode, _ = s.e.allowedMode(s.ag, nil)
	return mode, false
}

// startLimit bounds one step of the start of an agent that the owner added: an answer to initialize, and one to the start of
// its session (agentStartTimeoutMs, agents.md §3.12). late says whether that time is what ended ctx.
func (e *Engine) startLimit(parent context.Context, ag Agent) (ctx context.Context, cancel context.CancelFunc, late func() bool) {
	if ag.Kind() == e.first().Kind() {
		return parent, func() {}, func() bool { return false }
	}
	ctx, cancel = e.withTimeout(parent, e.d.Timing.AgentStart)
	return ctx, cancel, func() bool { return ctx.Err() != nil && parent.Err() == nil }
}

// notAnswering is the error of an agent that did not answer in time and was stopped; twice: a second start did not help.
func (e *Engine) notAnswering(ag Agent, twice bool) error {
	how := "started but"
	if twice {
		how = "was started twice and"
	}
	return contract.Errorf(contract.CodeAgentCrashed, "%s %s did not answer within %d seconds, so Lunafold stopped it.", ag.name(), how, int64(e.d.Timing.AgentStart/time.Second))
}

// startError is the error of an agent that refused method while its session started. An agent that the owner added and that
// is signed out says so in the device's status too, until a start works or its credential changes (agents.md §3.12);
// started is when it started.
func (e *Engine) startError(ag Agent, code contract.ErrorCode, method string, started time.Time, err error) error {
	if ag.Kind() == e.first().Kind() {
		return contract.Errorf(code, "%s: %v", method, err)
	}
	if ae := new(contract.ACPError); errors.As(err, &ae) && ae.Code == acpAuthRequired {
		if e.markAuthFailed(ag.Kind(), started) {
			e.mu.Lock()
			e.outAtStart[ag.Kind()] = true
			e.mu.Unlock()
		}
		return contract.Errorf(contract.CodeAgentNotSignedIn, "%s is not signed in on this %s.", ag.name(), e.deviceWord())
	}
	text := asContractError(err).Message // Lunafold's own sentence, or words of the agent
	if e.d.RedactText != nil {
		text = e.d.RedactText(text)
	}
	line := contract.OneLine(text, math.MaxInt)
	if text = contract.OneLine(line, contract.AgentErrorMaxChars); text != line {
		text += "..."
	}
	return contract.NewError(code, text)
}

// startFailed tells the router why the agent of sid did not start. One that is signed out ends no message: the router takes
// it as a reply that failed so, keeps the queue, and lets the session go on once the agent's status is ok again
// (modes.md §7, CR-18).
func (e *Engine) startFailed(ctx context.Context, sid string, epoch int64, err error) {
	if !contract.IsCode(err, contract.CodeAgentNotSignedIn) {
		e.sessionError(ctx, sid, epoch, err)
		return
	}
	id := contract.NewID(contract.IDPrefixTurn, e.now())
	b := contract.NewError(contract.CodeAgentAuthFailed, asContractError(err).Message).Body()
	_ = e.emit(ctx, sid, epoch, e.event(contract.TurnEndEventKey(id), &contract.TurnEndedData{TurnID: id, StopReason: contract.TurnEndError, Error: &b}))
}

// startWorked ends the state of a sign-in that a start missed, once a later start of the agent of kind had its session.
// One that a reply missed stays until a reply works: an agent can load a session without a sign-in.
func (e *Engine) startWorked(kind string) {
	e.mu.Lock()
	over := e.outAtStart[kind]
	if over {
		delete(e.outAtStart, kind)
		delete(e.authFail, kind)
	}
	e.mu.Unlock()
	if over {
		e.kickStatus()
	}
}
