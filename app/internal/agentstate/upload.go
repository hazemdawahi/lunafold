package agentstate

import (
	"context"
	"path"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// put is one change to commit with the content behind it (nil for deletes) and what to record
// once committed.
type put struct {
	change  contract.Change
	content *content
	done    func(e *contract.Entry)
}

// writerEpoch is the epoch this device may commit a session's state under (modes.md §5.3):
// the held epoch, else the epoch it last held, else 0 while it registered the never-leased session.
func (s *Sync) writerEpoch(sessionID string) (int64, bool) {
	if e, ok := s.leases.Held(sessionID); ok {
		return e, true
	}
	if e, ok := s.leases.LastHolder(sessionID); ok {
		return e, true
	}
	if s.leases.Registrar(sessionID) {
		return 0, true
	}
	return 0, false
}

// suspender is implemented by the lease manager: a suspended lease (after a wake or reconnect,
// until welcome.leases or an ok renew confirms it) is not Held, yet still this device's.
type suspender interface {
	Suspended(sessionID string) bool
}

// suspended reports whether this device's lease of sessionID waits for confirmation (modes.md §5.5).
func (s *Sync) suspended(sessionID string) bool {
	sp, ok := s.leases.(suspender)
	return ok && sp.Suspended(sessionID)
}

// commit uploads the missing chunks and commits puts in batches of at most CommitMaxChanges and
// below CommitBodyMaxBytes. epochs and opts apply to every batch.
func (s *Sync) commit(ctx context.Context, puts []put, epochs map[string]int64, opts *contract.CommitOptions,
	message string) error {
	if len(puts) == 0 {
		return nil
	}
	if err := s.uploadBlobs(ctx, puts); err != nil {
		return err
	}
	var batch []put
	size := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		req := contract.CommitRequest{IdempotencyKey: contract.NewULID(s.clock.Now()), Epochs: epochs, Options: opts}
		if message != "" {
			m := message
			req.Message = &m
		}
		for _, p := range batch {
			req.Changes = append(req.Changes, p.change)
		}
		res, err := s.deps.Storage.Commit(ctx, s.ns, req)
		if err != nil {
			return err
		}
		if res.Seq > s.st.LastSeq {
			s.st.LastSeq = res.Seq
		}
		s.mu.Lock()
		if res.Seq > s.head {
			s.head = res.Seq // the feed applies this commit (and any before it) on the next pull
		}
		s.mu.Unlock()
		for i, r := range res.Results {
			if i < len(batch) && batch[i].done != nil {
				batch[i].done(r.Entry)
			}
			if r.Entry != nil {
				s.remote[r.Path] = *r.Entry
			}
		}
		batch, size = nil, 0
		return nil
	}
	for _, p := range puts {
		raw, _ := contract.Marshal(p.change)
		if len(batch) == contract.CommitMaxChanges || (len(batch) > 0 && size+len(raw)+1024 >= contract.CommitBodyMaxBytes) {
			if err := flush(); err != nil {
				return err
			}
		}
		batch = append(batch, p)
		size += len(raw) + 1
	}
	return flush()
}

func (s *Sync) uploadBlobs(ctx context.Context, puts []put) error {
	var hashes []string
	seen := map[string]bool{}
	for _, p := range puts {
		if p.content == nil {
			continue
		}
		for _, c := range p.content.chunks {
			if !seen[c.SHA256] {
				seen[c.SHA256] = true
				hashes = append(hashes, c.SHA256)
			}
		}
	}
	if len(hashes) == 0 {
		return nil
	}
	missing, err := s.deps.Storage.MissingBlobs(ctx, hashes)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, h := range missing {
		want[h] = true
	}
	var blobs []contract.BlobSource
	for _, p := range puts {
		if p.content == nil {
			continue
		}
		for _, b := range p.content.blobs(want) {
			blobs = append(blobs, b)
			delete(want, b.SHA256)
		}
	}
	if len(blobs) == 0 {
		return nil
	}
	return s.deps.Storage.PutBlobs(ctx, blobs)
}

// putContent is a put of content at logical path lp.
func putContent(lp string, base *contract.Base, c *content, mtimeMs int64) contract.Change {
	return contract.PutFile(lp, base, c.chunks, contract.CRC32Hex(c.crc), mtimeMs, false)
}

// conflictRoot is conflicts/sessions/<sid>/<deviceName>-<UTC YYYYMMDDTHHMMSSZ> (state.md §13.4).
func (s *Sync) conflictRoot(sessionID string) string {
	return "conflicts/sessions/" + sessionID + "/" + s.safeDeviceName() + "-" + s.clock.Now().UTC().Format("20060102T150405Z")
}

// branch commits divergent session files to a conflict branch (no epoch needed) and reports
// warning conflict_branch.
func (s *Sync) branch(ctx context.Context, sessionID string, files map[string]*content) error {
	if len(files) == 0 {
		return nil
	}
	root := s.conflictRoot(sessionID)
	prefix := "sessions/" + sessionID + "/"
	now := s.clock.Now().UnixMilli()
	var puts []put
	for lp, c := range files {
		rest := strings.TrimPrefix(lp, prefix)
		puts = append(puts, put{change: putContent(path.Join(root, rest), contract.BaseAny(), c, now), content: c})
	}
	auto := true
	if err := s.commit(ctx, puts, nil, &contract.CommitOptions{AutoParents: &auto}, "conflict branch"); err != nil {
		return err
	}
	devID := ""
	if s.deps.Router != nil {
		if w, ok := s.deps.Router.Welcome(); ok {
			devID = w.DeviceID
		}
	}
	w := contract.Warning{Code: contract.WarnConflictBranch,
		Message: "This device's copy of a session diverged; it was saved as a conflict branch.",
		Details: map[string]any{"sessionId": sessionID, "path": root}}
	if devID != "" {
		w.DeviceID = &devID
	}
	s.warn(w)
	return nil
}

// isStale reports a stale_epoch or not_lease_holder refusal.
func isStale(err error) bool {
	return contract.IsCode(err, contract.CodeStaleEpoch) || contract.IsCode(err, contract.CodeNotLeaseHolder)
}
