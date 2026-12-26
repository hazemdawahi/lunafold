package engine

import (
	"context"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// part is what one file of this package adds at the moments of a session (handoff.md §2.4, D-992). A nil field adds
// nothing. No function is called while session.mu or Engine.mu is held, and none may wait without an end: what comes next
// at that moment waits for it.
type part struct {
	// welcomed: a welcome came, and its leases and heads do not count yet.
	welcomed func(e *Engine, w *contract.DeviceWelcomeMsg)
	// arrives: the session's files are here, its agent does not start yet. c is what the lease came with, to read. An error
	// ends the acquire: no further part is asked, and gone and leaves come for this one too. So does a release, which ends
	// ctx and calls gone once arrives is over.
	arrives func(ctx context.Context, s *session, c *contract.Continuation) error
	// options are complete for a start of the agent of id: the session s, or with a nil s the request of a session.create.
	// The start is under way, so it must not ask for the agent (ensureAgent).
	options func(e *Engine, s *session, id string, o *contract.SpawnOptions)
	// first: t is about to go to the agent, with cont when a prompt of ours goes on with a cut reply (nil for a message, also
	// one that is sent again). blocks go before it, and had is called once they were written (nil: nobody asks). It is not
	// when the write fails, or when a cut or a Stop comes before it.
	first func(ctx context.Context, s *session, t *turn, cont *contract.Continuation) (blocks []contract.PromptContentBlock, had func())
	// update: the agent said u, and viewers have it. The agent's next word waits for this one. Its last ones can come after
	// gone.
	update func(s *session, u contract.AcpSessionUpdate)
	// ended: turn.ended of t is out. The idle that follows waits for this one, a release and the next message do not: it can
	// come after gone, so what the next holder needs goes out in gone or leaves. Not for a reply that was cut, whose agent
	// crashed or could not sign in.
	ended func(ctx context.Context, s *session, t *turn, how contract.TurnEndReason)
	// asked: the router wants the session at the reply's end (leaves), or no longer. It can ask for the same twice.
	asked func(s *session, leaves bool)
	// gone: no agent of the session runs here any more, or none ever did. ctx ends with the time for the flushes, and the
	// folder's last one waits for this one. With a short budget leaves can come before it, lease.release never does. A lease
	// that this device lost or fenced itself has neither.
	gone func(ctx context.Context, s *session)
	// leaves: the conversation is flushed. cut: c is the reply that this release cut. It may add to c.
	leaves func(ctx context.Context, s *session, cut bool, c *contract.Continuation)
	// registers comes with every look at the registrations, twice a minute for each session: no disk, no router, and the
	// same answer while nothing changed. Not with the one that answers a session.create, nor with that of a terminal's hook:
	// the next look has it.
	registers func(e *Engine, r *contract.SessionRegistration)
	// status: a device.status is about to go out. Who has news asks for one (kickStatus).
	status func(e *Engine, st *contract.DeviceRuntimeStatus)
}

// allParts are the parts in the order in which they are called.
func allParts() []part {
	return []part{cutPart(), refusalPart(), jobsPart(), copiesPart(), latePart()}
}

func (e *Engine) partsWelcomed(w *contract.DeviceWelcomeMsg) {
	for _, p := range e.parts {
		if p.welcomed != nil {
			p.welcomed(e, w)
		}
	}
}

func (s *session) partsArrive(ctx context.Context, c *contract.Continuation) error {
	for _, p := range s.e.parts {
		if p.arrives != nil {
			if err := s.partArrives(ctx, p, c); err != nil {
				return err
			}
		}
	}
	return nil
}

// partArrives calls p.arrives unless the session leaves already. A release that comes meanwhile ends it, and waits for that
// before gone (partsGone): what arrives made is there for gone to take away.
func (s *session) partArrives(ctx context.Context, p part, c *contract.Continuation) error {
	ctx, cancel := context.WithCancel(ctx)
	over := make(chan struct{})
	defer close(over)
	defer cancel()
	s.mu.Lock()
	leaves := s.phase != phaseAcquiring
	s.arriving = func() { cancel(); <-over }
	s.mu.Unlock()
	if leaves {
		return errLeaving
	}
	return p.arrives(ctx, s, c)
}

func (e *Engine) partsOptions(s *session, id string, o *contract.SpawnOptions) {
	for _, p := range e.parts {
		if p.options != nil {
			p.options(e, s, id, o)
		}
	}
}

// partsFirst is given with the blocks of all parts before it, and what to call once that was written.
func (s *session) partsFirst(ctx context.Context, t *turn, cont *contract.Continuation, given []contract.PromptContentBlock) (_ []contract.PromptContentBlock, had func()) {
	var before []contract.PromptContentBlock
	var all []func()
	for _, p := range s.e.parts {
		if p.first == nil {
			continue
		}
		blocks, had := p.first(ctx, s, t, cont)
		before = append(before, blocks...)
		if had != nil {
			all = append(all, had)
		}
	}
	if len(before) > 0 {
		given = append(before, given...)
	}
	return given, func() {
		for _, had := range all {
			had()
		}
	}
}

func (s *session) partsUpdate(u contract.AcpSessionUpdate) {
	for _, p := range s.e.parts {
		if p.update != nil {
			p.update(s, u)
		}
	}
}

func (s *session) partsEnded(ctx context.Context, t *turn, how contract.TurnEndReason) {
	for _, p := range s.e.parts {
		if p.ended != nil {
			p.ended(ctx, s, t, how)
		}
	}
}

func (s *session) partsAsked(leaves bool) {
	for _, p := range s.e.parts {
		if p.asked != nil {
			p.asked(s, leaves)
		}
	}
}

// partsGone and partsLeave run in a release, whose flushes end at end (zero: no end).
func (s *session) partsGone(end time.Time) {
	s.mu.Lock()
	arriving := s.arriving
	s.mu.Unlock()
	if arriving != nil {
		arriving()
	}
	for _, p := range s.e.parts {
		if p.gone != nil {
			ctx, cancel := s.e.withDeadline(context.WithoutCancel(s.ctx), end)
			p.gone(ctx, s)
			cancel()
		}
	}
}

func (s *session) partsLeave(end time.Time, cut bool, c *contract.Continuation) {
	for _, p := range s.e.parts {
		if p.leaves != nil {
			ctx, cancel := s.e.withDeadline(context.WithoutCancel(s.ctx), end)
			p.leaves(ctx, s, cut, c)
			cancel()
		}
	}
}

func (e *Engine) partsRegister(r *contract.SessionRegistration) {
	for _, p := range e.parts {
		if p.registers != nil {
			p.registers(e, r)
		}
	}
}

func (e *Engine) partsStatus(st *contract.DeviceRuntimeStatus) {
	for _, p := range e.parts {
		if p.status != nil {
			p.status(e, st)
		}
	}
}
