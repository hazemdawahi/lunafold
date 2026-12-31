package starts

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// signer is who signed a start: the machine, the list that it knew, and from when until when the start may be taken by its clock.
type signer struct {
	id        string
	list      int64
	at, until int64
}

// inTime compares the times of a start with this device's own clock (jobs.md §15.2, row 7).
func (b signer) inTime(now time.Time) bool {
	const slack = contract.TrustClockSlackMs
	return b.at <= now.UnixMilli()+slack && b.until >= now.UnixMilli()-slack
}

// Handle answers job.start (jobs.md §15.2). What no computer of the list signed gets a plain error and leaves nothing here. From
// then on the id is noted, and the answer is signed.
func (s *Starts) Handle(ctx context.Context, m *contract.JobStartMsg) (contract.SignedAnswer, error) {
	by, t, err := signed.Start(ctx, s.o.Book, m.Signed, m.JobID)
	if err == nil && !signed.IsAsk(m.Ask) {
		err = signed.Unsigned
	}
	if err != nil {
		return contract.SignedAnswer{}, s.o.Refusals.Note(err, s.now())
	}
	start := &contract.JobStartMsg{JobID: t.Job, SpaceID: t.SpaceID, Cwd: t.Cwd, Command: t.Command, Seq: t.Seq, WithoutEnv: t.WithoutEnv, Live: t.Live,
		OlderFiles: t.OlderFiles, Results: t.Results, Stays: staysThere(t.Stays), Git: t.Git,
		From: contract.JobFrom{DeviceID: by.ID, Agent: t.Agent}}
	r, err := s.take(ctx, start, signer{by.ID, m.Signed.List, t.At, t.Until})
	return signed.Answer(s.o.Book, contract.AnswerText{Ask: m.Ask, Of: contract.OfStart, Job: t.Job, At: s.now().UnixMilli()}, r, err)
}

// staysThere are the entries that this device can say of what never leaves the caller. One that breaks the rules is left out.
func staysThere(said []contract.HomeFiles) (good []contract.HomeFiles) {
	for _, h := range said[:min(len(said), len(contract.HomeWhys))] {
		h.Files = slices.DeleteFunc(slices.Clone(h.Files), func(p string) bool { return !lfsync.ValidPath(strings.TrimSuffix(p, "/")) })
		h.Files = h.Files[:min(len(h.Files), contract.FlushPendingMax)]
		if h.Count = max(h.Count, int64(len(h.Files))); len(h.Files) > 0 && slices.Contains(contract.HomeWhys, h.Why) {
			good = append(good, h)
		}
	}
	return good
}

// refuse notes a refusal before it is said: without the note a hub could keep the start, and deliver it once its reason is gone,
// while the caller has started it elsewhere. The caller holds gate.
func (s *Starts) refuse(m *contract.JobStartMsg, by signer, r contract.JobStartResult) (contract.JobStartResult, error) {
	n := note{V: 1, JobID: m.JobID, By: by.id, List: by.list, ValidUntil: by.until, BootID: s.o.BootID, State: refused, Why: string(r.Why)}
	if r.JobID != m.JobID {
		n.Same = r.JobID
	}
	if err := s.close(n); err != nil {
		s.o.Logger.Warn("a refusal cannot be noted", "job", m.JobID, "err", err)
		if _, there := os.Lstat(s.path(m.JobID)); there == nil && !s.empty(m.JobID) { // the note of a start that was told to stop
			_ = os.Remove(s.path(m.JobID))
		}
		return contract.JobStartResult{}, contract.NewError(contract.CodeUnavailable, "the refusal cannot be noted")
	}
	return r, nil
}

// close writes the note of an id that starts nothing any more. The caller holds gate.
func (s *Starts) close(n note) error {
	n.EndedAt = s.now().UnixMilli()
	if err := s.write(n); err != nil {
		return err
	}
	s.at(n.JobID, "noted")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all[n.JobID] = &one{note: n, says: map[string]said{}, disk: refused, over: closed}
	return nil
}

// Close has an id that this device does not know start nothing, whatever still comes: somebody stopped it (jobs.md §15.5). known:
// a start with it came meanwhile, so there is something to stop.
func (s *Starts) Close(id, by string) (known bool, err error) {
	s.gate.Lock()
	defer s.gate.Unlock()
	s.mu.Lock()
	j := s.all[id]
	known = j != nil && j.State != refused
	s.mu.Unlock()
	if j != nil {
		return known, nil
	}
	if _, err := os.Lstat(s.path(id)); !errors.Is(err, fs.ErrNotExist) { // it cannot be read, and so the id is refused
		return false, err
	}
	return false, s.close(note{V: 1, JobID: id, By: by, BootID: s.o.BootID, State: refused, Why: string(contract.JobStartOver)})
}
