package engine

import (
	"context"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// terminalLister is implemented by adapters that know which terminals have a session open here.
type terminalLister interface {
	// Terminals are the pids of the processes that have a session in one of spaces open in a terminal here.
	Terminals(spaces []contract.LocalSpace) []int64
}

// ownerLoop tells the router whether somebody uses this laptop while a session is open in a terminal here, so that a
// push about that session waits as long as somebody does (push.md §2, §4). It looks every OwnerCheck and when
// LookForOwner says so.
func (e *Engine) ownerLoop(ctx context.Context) {
	t := e.d.Clock.NewTicker(e.d.Timing.OwnerCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		case <-e.kickOwn:
			e.waitReady(ctx, readyWait) // a welcome is handled before its socket is ready
		}
		e.checkOwner(ctx)
	}
}

// LookForOwner looks at once: after a welcome, when a terminal asks for a lease, and when a push can follow in seconds.
func (e *Engine) LookForOwner() {
	select {
	case e.kickOwn <- struct{}{}:
	default:
	}
}

// checkOwner sends presence.owner when it differs from what the router has. A computer that cannot tell counts as unused.
func (e *Engine) checkOwner(ctx context.Context) {
	l, ok := e.d.Adapter.(terminalLister)
	if !ok || e.d.Router.State() != contract.ConnReady {
		return
	}
	pids := l.Terminals(e.spaces())
	if len(pids) == 0 {
		return
	}
	idle, known := e.d.OwnerIdle(pids)
	here := known && idle < time.Duration(contract.NotifyTouchedMs)*time.Millisecond
	e.mu.Lock()
	send := e.awake && here != e.ownerHere
	if send {
		e.ownerHere = here
	}
	e.mu.Unlock()
	if !send {
		return
	}
	if _, err := e.d.Router.Call(ctx, &contract.PresenceOwnerMsg{Active: here}); err != nil {
		e.log.Info("presence.owner not acked", "code", string(contract.CodeOf(err)))
		e.ownerForgotten() // a call without an ack closes the socket, and the router takes nobody after the next hello
	}
}

// ownerForgotten notes that the router takes nobody to be here: after a hello and presence.sleeping (push.md §4).
func (e *Engine) ownerForgotten() {
	e.mu.Lock()
	e.ownerHere = false
	e.mu.Unlock()
}
