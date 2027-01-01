package agentstate

import (
	"context"
	"errors"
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
	// based are the chunks of the version that change replaces: the router has them as long as it can take change
	// (state.md §2.2), so the first try does not ask for them.
	based []contract.Chunk
	done  func(e *contract.Entry)
}

// typed reports that people type their sessions in their own tools and Lunafold runs none (config.md §3): on this computer
// the text says then who may write a conversation, not a lease (state.md §13.4, D-1095).
func (s *Sync) typed() bool { return s.deps.BackgroundOnly && s.deps.Role == contract.DeviceLaptop }

// writerEpoch is the epoch this device may commit a session's state under (modes.md §5.3):
// the held epoch, else the epoch it last held, else 0 while it registered the never-leased session. A typed session that
// nobody holds needs none (seen).
func (s *Sync) writerEpoch(sessionID string) (int64, bool) {
	if e, ok := s.leases.Held(sessionID); ok {
		return e, true
	}
	if s.typed() {
		return 0, !s.suspended(sessionID)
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
	if len(puts) > 0 {
		s.goFirst(ctx)
	}
	s.owe(ctx, puts)
	var batch []put
	size, named := 0, map[string]bool{}
	again := func(c contract.Chunk) bool { return named[c.SHA256] }
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		var res contract.CommitResult
		var paths []string
		for _, p := range batch {
			paths = append(paths, p.change.Path)
		}
		for try := 1; ; try++ {
			if err := s.maySend(ctx, paths...); err != nil {
				return err // asked here, after the lines were read: over all of what goes now
			}
			check := batch
			if stored && try == 1 {
				check = slices.DeleteFunc(slices.Clone(batch), func(p put) bool {
					return p.content == nil || !slices.ContainsFunc(p.content.chunks, again)
				})
			}
			if err := s.uploadBlobs(ctx, check, try == 1); err != nil {
				return err
			}
			if err := s.held(); contract.IsCode(err, contract.CodePlatformQuotaExceeded) {
				return err // a day that is used up takes no commit either; a full storage takes one that deletes
			}
			req := contract.CommitRequest{IdempotencyKey: contract.NewULID(s.routerNow()), Options: opts}
			req.Epochs, req.Seen = s.mayWrite(epochs)
			if message != "" {
				m := message
				req.Message = &m
			}
			for _, p := range batch {
				req.Changes = append(req.Changes, p.change)
			}
			var err error
			res, err = s.deps.Storage.Commit(ctx, s.ns, req)
			s.noteRoom(ctx, err)
			if err == nil {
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
		if res.Seq == max(s.known, s.applied)+1 {
			s.known = res.Seq
		}
		s.mu.Unlock()
		for i, r := range res.Results {
			if r.Entry != nil && i < len(batch) && batch[i].change.Path == r.Path {
				r.Entry.Chunks = batch[i].change.Chunks // the answer leaves them out, and the next merge starts from this text
			}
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
		s.settled(batch)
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

// mayWrite is what a commit for the sessions of epochs says about them. While sessions are typed, one that this computer
// does not hold goes up as seen: its copy goes on from that stored version (state.md §4.1).
func (s *Sync) mayWrite(epochs map[string]int64) (_, seen map[string]int64) {
	if !s.typed() {
		return epochs, nil
	}
	var held map[string]int64
	for sid := range epochs {
		if e, ok := s.leases.Held(sid); ok {
			note(&held, sid, e)
		} else if _, stored := s.remote[transcriptLP(sid)]; stored {
			note(&seen, sid, s.session(sid).Transcript.RemoteVersion)
		} else {
			note(&seen, sid, 0)
		}
	}
	return held, seen
}

// uploadBlobs stores the chunks of puts that the router lacks; with trust it does not ask for those in put.based.
func (s *Sync) uploadBlobs(ctx context.Context, puts []put, trust bool) error {
	var blobs []contract.BlobSource
	for _, p := range puts {
		if p.content == nil {
			continue
		}
		for _, b := range p.content.blobs() {
			if !trust || !slices.ContainsFunc(p.based, func(c contract.Chunk) bool { return c.SHA256 == b.SHA256 }) {
				blobs = append(blobs, b)
			}
		}
	}
	return s.putMissing(ctx, blobs)
}

// noteRoom takes the answer of a request that stores. After a refusal for room nothing is stored for uploadHoldRetryMs
// (state.md §2.5): a pass runs every second, and each try takes requests of the router's day. The wait ends with that day
// at the latest, by the wall clock, and with this device's own part of the time after it. A refusal of what can wait
// says nothing about the rest (hold.go).
func (s *Sync) noteRoom(ctx context.Context, err error) {
	if isOlder(ctx) {
		return
	}
	s.answered(err)
	if !contract.IsNoRoom(err) || canWait(ctx) {
		return
	}
	seen, _ := s.room(true)
	budget := s.lastWelcome().Settings.StorageBudgetBytes
	s.mu.Lock()
	defer s.mu.Unlock()
	wait := contract.UploadHoldRetryMs * time.Millisecond
	var e *contract.Error
	if errors.As(err, &e) && e.RetryAfterMs > 0 {
		wait = min(wait, time.Duration(e.RetryAfterMs)*time.Millisecond+s.spread)
	}
	s.roomAt, s.roomErr = s.clock.Now().Round(0).Add(wait), err
	s.roomSeen, s.roomBudget = seen, budget
}

// held is the refusal because of which nothing is stored now; nil when there is none. More room ends one for the room, and
// so does another budget, which the owner or a new storage sets.
func (s *Sync) held() error {
	free, known := s.room(true)
	budget := s.lastWelcome().Settings.StorageBudgetBytes
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.clock.Now().Before(s.roomAt) || contract.IsRouterFull(s.roomErr) && (known && free > s.roomSeen || budget != s.roomBudget) {
		return nil
	}
	return s.roomErr
}

// tryNow ends that wait. A session that is handed over or taken up does not wait for it: there may be room by now.
func (s *Sync) tryNow() {
	s.mu.Lock()
	s.roomAt = time.Time{}
	s.mu.Unlock()
}

// putMissing stores the blobs that the router lacks before a commit or an event names them
// (state.md §2.2): the missing check, then the puts. When both together took longer than
// blobRecheckAfterMs by the wall clock (the device slept in the middle of them), the check runs
// again: the router's cleanup may have removed chunks that nothing names yet. While the router has
// no room it is not asked (noteRoom).
func (s *Sync) putMissing(ctx context.Context, blobs []contract.BlobSource) error {
	if len(blobs) > 0 {
		s.goFirst(ctx)
	}
	ctx = contract.WithUpload(ctx, !canWait(ctx) && !isOlder(ctx))
	srcs := map[string]contract.BlobSource{}
	var hashes []string
	for _, b := range blobs {
		if _, ok := srcs[b.SHA256]; !ok {
			srcs[b.SHA256] = b
			hashes = append(hashes, b.SHA256)
		}
	}
	if err := s.askRoom(ctx, srcs); err != nil {
		return err
	}
	for len(hashes) > 0 {
		if err := s.held(); err != nil {
			return err
		}
		checked := s.clock.Now().Round(0) // wall time: Round drops the reading that stands still in a suspend
		missing, err := s.deps.Storage.MissingBlobs(ctx, hashes)
		if err == nil && len(missing) > 0 {
			list := make([]contract.BlobSource, 0, len(missing))
			var bytes int64
			for _, h := range missing {
				list = append(list, srcs[h])
				bytes += srcs[h].Size + contract.BlobOverheadBytes
			}
			if canWait(ctx) {
				s.setup.lacks = bytes
			}
			if err = s.fits(ctx, bytes); err == nil {
				err = s.deps.Storage.PutBlobs(ctx, list)
			}
		}
		if err != nil {
			s.noteRoom(ctx, err)
			return err
		}
		if s.clock.Now().Round(0).Sub(checked) < contract.BlobRecheckAfterMs*time.Millisecond {
			return nil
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

// openRoot is the one place for the words of a copy that is open here (state.md §13.4, D-1102): the newest text replaces
// the one before.
func (s *Sync) openRoot(sessionID string) string {
	if s.id == "" {
		return s.conflictRoot(sessionID)
	}
	return "conflicts/sessions/" + sessionID + "/" + s.safeDeviceName() + "-" + s.id
}

// branch commits divergent session files to a conflict branch (no epoch needed) and reports
// warning conflict_branch.
func (s *Sync) branch(ctx context.Context, sessionID string, files map[string]*content) error {
	return s.branchAt(ctx, sessionID, s.conflictRoot(sessionID), files)
}

func (s *Sync) branchAt(ctx context.Context, sessionID, root string, files map[string]*content) error {
	if len(files) == 0 {
		return nil
	}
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
	w := contract.Warning{Code: contract.WarnConflictBranch,
		Message: "This device's copy of a session diverged; it was saved as a conflict branch.",
		Details: map[string]any{"sessionId": sessionID, "path": root}}
	if devID := s.lastWelcome().DeviceID; devID != "" {
		w.DeviceID = &devID
	}
	s.warn(w)
	return nil
}

// isStale reports a stale_epoch or not_lease_holder refusal.
func isStale(err error) bool {
	return contract.IsCode(err, contract.CodeStaleEpoch) || contract.IsCode(err, contract.CodeNotLeaseHolder)
}

// hasAgain reports whether err refused a commit under epoch because this device itself has the session again: it
// holds a newer lease, or the refusal names it as the holder, since its grant is on its way.
func (s *Sync) hasAgain(sessionID string, epoch int64, err error) bool {
	if e, held := s.leases.Held(sessionID); held && e > epoch {
		return true
	}
	var ce *contract.Error
	if !errors.As(err, &ce) {
		return false
	}
	holder, _ := ce.Details["holderDeviceId"].(string)
	return holder != "" && holder == s.lastWelcome().DeviceID
}
