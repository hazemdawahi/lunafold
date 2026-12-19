package engine

import (
	"context"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// offerWait bounds the session list OfferSwitches reads.
const offerWait = 30 * time.Second

// OfferSwitches asks the `lunafold claude` terminals whose session stays on the cloud machine whether
// to switch it to this laptop (modes.md §4.1, agents.md §4.5, D-129). In auto mode, a terminal whose
// claude runs a session this laptop has no lease of, and that the router would move to this laptop
// now on a switch (canSwitchToLaptop), gets stop {reason: in_cloud, busy}: its out-of-date claude
// ends and the terminal asks, keeping the session open meanwhile. busy: the cloud machine is working
// on a reply. It runs after each welcome, when the mode becomes auto, and when a terminal's claude
// starts (or is matched to its session) for a session not held here, which covers a daemon restart.
func (e *Engine) OfferSwitches(ctx context.Context) {
	if e.d.Role != contract.DeviceLaptop || e.d.Sessions == nil || e.d.Settings().Mode != contract.ModeAuto {
		return
	}
	open := e.wrappers.runningSessions()
	for sid := range open {
		if e.heldHere(sid) {
			delete(open, sid)
		}
	}
	if len(open) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, offerWait)
	defer cancel()
	list, err := e.d.Sessions(ctx)
	if err != nil {
		e.log.Info("session list unavailable: no switch offered", "code", string(contract.CodeOf(err)))
		return
	}
	for _, s := range list {
		if !open[s.SessionID] || !s.Switchable() || e.heldHere(s.SessionID) || e.d.Settings().Mode != contract.ModeAuto {
			continue
		}
		if n := e.wrappers.offerTo(s.SessionID, s.Replying()); n > 0 {
			e.log.Info("asking to switch a session on the cloud machine to this laptop", "sessionId", s.SessionID, "busy", s.Replying())
		}
	}
}

// offerSwitchesLater runs OfferSwitches in the background (it waits for the router's session list).
func (e *Engine) offerSwitchesLater() {
	if e.d.Sessions == nil {
		return
	}
	go e.OfferSwitches(e.runCtx())
}

// heldHere reports whether this laptop has a lease record of sid (held, suspended, revoking or fenced).
func (e *Engine) heldHere(sid string) bool {
	_, ok := e.d.Leases.Lease(sid)
	return ok
}

// OnSettings runs after settings.changed: once the mode is auto, sessions that stay on the cloud
// machine may switch to this laptop (OfferSwitches).
func (e *Engine) OnSettings(s contract.Settings) {
	if s.Mode == contract.ModeAuto {
		e.offerSwitchesLater()
	}
}
