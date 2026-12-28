package agentstate

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the hook of a typed session asks: whether the copy here is an old one, before a prompt, and that the conversation is
// stored, after the reply (agents.md §4.1, modes.md §5.7).

var (
	_ contract.StoredAhead    = (*Sync)(nil)
	_ contract.SessionResting = (*Sync)(nil)
	_ contract.SessionPlaced  = (*Sync)(nil)
)

// StoredAhead implements contract.StoredAhead.
func (s *Sync) StoredAhead(ctx context.Context, sessionID string, stored *contract.TranscriptRef) (bool, string, error) {
	s.mu.Lock()
	from, known := s.bases[sessionID].cid, s.stored[sessionID]
	s.mu.Unlock()
	if stored != nil {
		known = storedText{stored.ContentID, stored.DeviceID}
	}
	writer := known.by
	if known.cid == "" || known.cid == from {
		return false, writer, nil
	}
	unavailable := func(err error) (bool, string, error) {
		return false, writer, contract.Errorf(contract.CodeUnavailable, "agent state: the stored conversation was not compared: %v", err)
	}
	if err := s.lockNow(ctx); err != nil {
		return unavailable(err)
	}
	defer s.work.Unlock()
	if err := s.ready(); err != nil {
		return false, writer, err
	}
	if !validSessionID(sessionID) {
		return false, writer, contract.Errorf(contract.CodeInvalidRequest, "bad session id %q", sessionID)
	}
	e, has := s.remote[transcriptLP(sessionID)]
	if stored != nil && (!has || e.Version < stored.Version) {
		if err := s.pull(ctx, true); err != nil {
			return unavailable(err)
		}
		e, has = s.remote[transcriptLP(sessionID)]
	}
	if !has {
		return false, writer, nil
	}
	writer = cmp.Or(e.DeviceID, writer)
	local := s.localTranscript(ctx, sessionID)
	if local == "" {
		return true, writer, nil // nothing of it is here
	}
	if _, err := s.updateMirror(sessionID, local); err != nil {
		return unavailable(err)
	}
	l, err := s.compare(ctx, sessionID, e)
	if err != nil {
		return unavailable(err)
	}
	return l.lacks, writer, nil
}

// FlushConversation implements contract.SessionResting.
func (s *Sync) FlushConversation(ctx context.Context, sessionID string, epoch int64) (contract.FlushResult, error) {
	return s.flush(ctx, sessionID, epoch, scopeResume)
}

// PlacedAt implements contract.SessionPlaced.
func (s *Sync) PlacedAt(sessionID string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.placed[sessionID]
}

// GoesOwnWay implements contract.SessionPlaced. It does not wait for the lock: the pass that it wakes writes it to the disk.
func (s *Sync) GoesOwnWay(sessionID string) {
	s.mu.Lock()
	note(&s.strays, sessionID, true)
	delete(s.bases, sessionID) // another window here hears that it lacks words (StoredAhead)
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// astray reports whether a window goes on with the copy of sid that has not read what was put in place (GoesOwnWay).
func (s *Sync) astray(sid string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.strays[sid] || s.session(sid).Astray
}

// backOnTrack ends that: the copy is one that every window here read, or will read.
func (s *Sync) backOnTrack(sid string) {
	s.session(sid).Astray = false
	s.mu.Lock()
	delete(s.strays, sid)
	s.mu.Unlock()
}

// newStrays are those that no record on the disk names yet.
func (s *Sync) newStrays() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Collect(maps.Keys(s.strays))
}
