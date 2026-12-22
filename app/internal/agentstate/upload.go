package agentstate

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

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

// commitTries is how often one batch is checked, uploaded and committed while the router answers
// blob_missing.
const commitTries = 3

// commit uploads the missing chunks and commits puts in batches of at most CommitMaxChanges and
// below CommitBodyMaxBytes. epochs and opts apply to every batch. Each batch has a check of its own:
// an upload covers a chunk only until a commit names it (state.md §2.2).
func (s *Sync) commit(ctx context.Context, puts []put, epochs map[string]int64, opts *contract.CommitOptions,
	message string) error {
	return s.commitStored(ctx, puts, epochs, opts, message, false)
}

// commitStored is commit; with stored the caller has just checked and uploaded the chunks of puts, so only
// those that an earlier batch named since are checked again (D-398). A check touches every chunk it meets: a
// second one would write a row for each file of the setup, and keep the chunk gcGraceDays after history let it
// go. One that the router's cleanup took since is refused, and then checked and uploaded.
func (s *Sync) commitStored(ctx context.Context, puts []put, epochs map[string]int64, opts *contract.CommitOptions,
	message string, stored bool) error {
	var batch []put
	size, named := 0, map[string]bool{}
	again := func(c contract.Chunk) bool { return named[c.SHA256] }
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		var res contract.CommitResult
		for try := 1; ; try++ {
			check := batch
			if stored && try == 1 {
				check = slices.DeleteFunc(slices.Clone(batch), func(p put) bool {
					return p.content == nil || !slices.ContainsFunc(p.content.chunks, again)
				})
			}
			if err := s.uploadBlobs(ctx, check); err != nil {
				return err
			}
			req := contract.CommitRequest{IdempotencyKey: contract.NewULID(s.clock.Now()), Epochs: epochs, Options: opts}
			if message != "" {
				m := message
				req.Message = &m
			}
			for _, p := range batch {
				req.Changes = append(req.Changes, p.change)
			}
			var err error
			if res, err = s.deps.Storage.Commit(ctx, s.ns, req); err == nil {
				break
			}
			// The router's cleanup took a chunk after the check (state.md §2.2): check, upload and commit again
			// at once. The flush that hands a session over has no next pass to repair it.
			if try == commitTries || !contract.IsCode(err, contract.CodeBlobMissing) {
				return err
			}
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
		for _, p := range batch {
			if p.content != nil {
				for _, c := range p.content.chunks {
					named[c.SHA256] = true
				}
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
	var blobs []contract.BlobSource
	for _, p := range puts {
		if p.content != nil {
			blobs = append(blobs, p.content.blobs()...)
		}
	}
	return s.putMissing(ctx, blobs)
}

// putMissing stores the blobs that the router lacks before a commit or an event names them
// (state.md §2.2): the missing check, then the puts. When both together took longer than
// blobRecheckAfterMs by the wall clock (the device slept in the middle of them), the check runs
// again: the router's cleanup may have removed chunks that nothing names yet.
func (s *Sync) putMissing(ctx context.Context, blobs []contract.BlobSource) error {
	srcs := map[string]contract.BlobSource{}
	var hashes []string
	for _, b := range blobs {
		if _, ok := srcs[b.SHA256]; !ok {
			srcs[b.SHA256] = b
			hashes = append(hashes, b.SHA256)
		}
	}
	for len(hashes) > 0 {
		checked := s.clock.Now().Round(0) // wall time: Round drops the reading that stands still in a suspend
		missing, err := s.deps.Storage.MissingBlobs(ctx, hashes)
		if err == nil && len(missing) > 0 {
			list := make([]contract.BlobSource, 0, len(missing))
			for _, h := range missing {
				list = append(list, srcs[h])
			}
			err = s.deps.Storage.PutBlobs(ctx, list)
		}
		if err != nil || s.clock.Now().Round(0).Sub(checked) < contract.BlobRecheckAfterMs*time.Millisecond {
			return err
		}
		s.logf().Info("the check is older than blobRecheckAfterMs; checking the chunks again", "chunks", len(hashes))
	}
	return nil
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
