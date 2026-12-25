package engine

import (
	"context"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Values are what the start and the end of a session have to do with the environment values of its project (values.md). A
// field is nil where this device has no such step; cwd is the session's folder in the space.
type Values struct {
	// Ready brings them in line before an agent starts (§6.5). It fails no start.
	Ready func(ctx context.Context, spaceID, cwd string)
	// Missing says why the agent starts without all that the owner allowed here, and what helps; "": nothing is missing.
	Missing func(spaceID, cwd string) string
	// Send sends what changed on this computer before a session leaves it (§4.5).
	Send func(ctx context.Context)
}

// prepare is step A4 (handoff.md §2.2) for a session of ag: the agent's software, then the values of the session's project.
func (e *Engine) prepare(ctx context.Context, ag Agent, spaceID, cwd string) error {
	if e.d.Prepare != nil && ag.Kind() == e.first().Kind() {
		if err := e.d.Prepare(ctx); err != nil {
			return err
		}
	}
	if e.d.Values.Ready != nil {
		e.d.Values.Ready(ctx, spaceID, cwd)
	}
	return nil
}

// sendValues sends this computer's changed environment files beside the rest of a release (handoff.md §2.1, R4), until at
// (zero: no end but its own). The channel closes when that is over.
func (e *Engine) sendValues(at time.Time) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if e.d.Values.Send != nil {
			ctx, cancel := e.withDeadline(context.WithoutCancel(e.runCtx()), at)
			defer cancel()
			e.d.Values.Send(ctx)
		}
	}()
	return done
}

// noteMissing shows one canonical notice when the agent of this session started without values that the owner allowed here.
func (s *session) noteMissing(ctx context.Context) {
	if f := s.e.d.Values.Missing; f != nil {
		s.noteValues(ctx, f(s.spaceID, s.cwdRel))
	}
}

// noteValues shows why an agent runs without its project's values, and what helps (values.md §6.5); "" shows nothing. The key
// is the news itself, so a session says the same thing once.
func (s *session) noteValues(ctx context.Context, why string) {
	if why == "" {
		return
	}
	notice, _ := contract.Marshal(map[string]string{"sessionUpdate": "notice", "severity": "info", "title": "This session is missing .env values", "description": why})
	_ = s.e.emit(ctx, s.id, s.currentEpoch(), s.e.event("notice:values:"+contract.SHA256Hex([]byte(why))[:16], &contract.AcpUpdateData{Update: notice, Source: "runner"}))
}

// asksNext makes the next prompt ask the owner about the project's values (values.md §6.5): the cut reply that goes on here
// runs without them, and once it has ended the session goes back, so that its next start lists the folder for him.
func (s *session) asksNext() {
	s.mu.Lock()
	s.asks = true
	ended := (s.grantCont == nil || !s.grantCont.Needed || s.cutDone) && s.restsLocked() // else its end does it (rests)
	s.mu.Unlock()
	if ended {
		s.sendState() // the word that nothing is left of the cut reply can still be on its way
		s.release(contract.ContinuationNone, 0, false)
	}
}
