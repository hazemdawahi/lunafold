package agentstate

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// The remote view: the namespace index read once, then kept current from the change feed.

// readIndex reads the whole index; id is this device's, as far as the router said it.
func (s *Sync) readIndex(ctx context.Context, id string) error {
	remote := map[string]contract.Entry{}
	cursor := ""
	var asOf int64 = -1
	for {
		page, err := s.deps.Storage.Index(ctx, s.ns, contract.IndexOptions{Cursor: cursor, Limit: contract.PageMax})
		s.answered(err)
		if err != nil {
			return err
		}
		if asOf < 0 {
			asOf = page.AsOfSeq
		}
		for _, e := range page.Entries {
			remote[e.Path] = e
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = *page.NextCursor
	}
	if asOf < s.st.Applied || s.anothers(id, remote) {
		// another deployment, or one set up again, or this computer joined again: what was recorded is not about it (state.md §13.7)
		s.logf().Warn("this device's state is of another device or of another index; starting over", "namespace", s.ns)
		s.st = newPersisted()
	}
	s.remote, s.indexed, s.asOf = remote, true, max(asOf, 0)
	if s.st.Applied == 0 && s.st.LastSeq == 0 && len(s.st.Files) == 0 {
		s.st.Since = s.asOf
	}
	// a laptop reads the feed from where it stopped: only that says how what is gone was deleted (state.md §13.7)
	if s.st.Applied == 0 || s.deps.Role != contract.DeviceLaptop {
		s.setApplied(s.asOf)
	}
	return nil
}

// anothers reports that the state was made by another device than id, which is this one: the computer was removed and joined again,
// here or at another hub (state.md §13.7, D-723). A state from before D-723 does not name its device: it is this one's when an entry
// of remote is.
func (s *Sync) anothers(id string, remote map[string]contract.Entry) bool {
	switch {
	case id == "" || s.st.Device == id:
		return false
	case s.st.Device != "":
		return true
	case s.st.Applied == 0 && len(s.st.Files) == 0:
		return false
	}
	for _, e := range remote {
		if e.DeviceID == id {
			return false
		}
	}
	return true
}

func (s *Sync) setApplied(seq int64) {
	s.mu.Lock()
	if seq < s.applied {
		s.known = 0 // it begins again
	}
	s.applied = seq
	if seq > s.head {
		s.head = seq
	}
	s.mu.Unlock()
	s.st.Applied = seq
}

func (s *Sync) appliedSeq() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applied
}

// pull applies the change feed; with toHead it reads until the router reports no more pages,
// else only while the known head is ahead.
func (s *Sync) pull(ctx context.Context, toHead bool) error {
	s.noteID()
	id := s.lastWelcome().DeviceID
	if s.onNews() && !toHead && !s.indexed && s.st.Applied == 0 && s.st.LastSeq == 0 {
		s.mu.Lock()
		none := s.head == 0
		s.mu.Unlock()
		if none {
			return nil // nobody ever stored anything of this agent, as far as the router said: there is nothing to ask for
		}
	}
	if !s.indexed || s.anothers(id, s.remote) { // the welcome can come after the index
		if err := s.readIndex(ctx, id); err != nil {
			return err
		}
	}
	s.st.Device = cmp.Or(id, s.st.Device)
	for {
		s.mu.Lock()
		behind := s.applied < s.head
		s.mu.Unlock()
		if !toHead && !behind {
			return nil
		}
		more, err := s.pullPage(ctx)
		if err != nil {
			return err
		}
		if !more {
			return nil
		}
	}
}

// pullPage applies one page of the change feed and reports whether more pages follow.
func (s *Sync) pullPage(ctx context.Context) (bool, error) {
	since := s.appliedSeq()
	page, err := s.deps.Storage.Changes(ctx, s.ns, since, contract.ChangesOptions{Limit: contract.PageMax})
	s.answered(err)
	if contract.IsCode(err, contract.CodeFeedExpired) {
		s.indexed = false
		if err := s.readIndex(ctx, s.st.Device); err != nil {
			return false, err
		}
		s.setApplied(s.asOf)
		for lp := range s.st.Files {
			if _, stored := s.remote[lp]; !stored {
				s.deletedByHand(lp) // most likely: the feed no longer says
			}
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, rec := range page.Changes {
		s.noteDeletes(rec)
		for _, it := range rec.Items {
			if rec.Seq <= s.asOf {
				continue // the index had it
			}
			switch it.Op {
			case contract.OpDelete:
				delete(s.remote, it.Path)
				prefix := it.Path + "/"
				for p := range s.remote {
					if strings.HasPrefix(p, prefix) {
						delete(s.remote, p)
					}
				}
			default:
				if it.Entry != nil {
					s.remote[it.Path] = *it.Entry
				}
			}
		}
	}
	next := page.NextSince
	if next < since {
		next = since
	}
	s.mu.Lock()
	if page.Head > s.head {
		s.head = page.Head
	}
	s.mu.Unlock()
	s.setApplied(next)
	return page.HasMore, nil
}

// waitFor pulls until cond holds; no progress for HandoffSyncStallMs → sync_timeout.
func (s *Sync) waitFor(ctx context.Context, cond func() bool) error {
	last, lastSeq := s.clock.Now(), s.appliedSeq()
	for {
		// Every try is one of its own: the lock is free between two of them.
		err := s.pull(lfsync.WithRetryLimit(ctx, 0), true)
		if err != nil && !tryAgain(err) {
			return err
		}
		if err == nil && cond() {
			return nil
		}
		if seq := s.appliedSeq(); seq != lastSeq {
			last, lastSeq = s.clock.Now(), seq
		}
		if s.clock.Now().Sub(last) >= contract.HandoffSyncStallMs*time.Millisecond {
			return contract.Errorf(contract.CodeSyncTimeout, "agent namespace made no progress for %d ms",
				contract.HandoffSyncStallMs)
		}
		t := s.clock.NewTimer(s.debounce)
		err = nil
		s.unlocked(func() {
			select {
			case <-ctx.Done():
				err = ctxError(ctx)
			case <-t.C():
			case <-s.wake:
			}
		})
		t.Stop()
		if err != nil {
			return err
		}
	}
}

// downloadReusing reads a file entry, taking its leading chunks that equal the local copy's chunks at
// the same index from that copy (fixed chunk boundaries: an append changes only the last chunks).
// A reused chunk that no longer hashes right falls back to a full download.
func (s *Sync) downloadReusing(ctx context.Context, e contract.Entry, localPath string, local []contract.Chunk) ([]byte, error) {
	n := 0
	for n < len(local) && n < len(e.Chunks) && local[n] == e.Chunks[n] {
		n++
	}
	if n == 0 || e.Kind != contract.EntryFile {
		return s.download(ctx, e)
	}
	f, err := os.Open(localPath)
	if err != nil {
		return s.download(ctx, e)
	}
	defer f.Close()
	var buf bytes.Buffer
	buf.Grow(int(e.Size))
	var off int64
	for _, c := range e.Chunks[:n] {
		start := buf.Len()
		if _, err := io.Copy(&buf, io.NewSectionReader(f, off, c.Size)); err != nil || int64(buf.Len()-start) != c.Size {
			return s.download(ctx, e)
		}
		if sum := sha256.Sum256(buf.Bytes()[start:]); hex.EncodeToString(sum[:]) != c.SHA256 {
			return s.download(ctx, e)
		}
		off += c.Size
	}
	rest, err := s.download(ctx, contract.Entry{Path: e.Path, Kind: e.Kind, Chunks: e.Chunks[n:], Size: e.Size - off})
	if err != nil {
		return nil, err
	}
	buf.Write(rest)
	return buf.Bytes(), nil
}

// download reads an entry's content: the chunks read ahead (s.pre) as they are, the others s.conc
// at a time. A chunk whose read-ahead failed fails the file without another request.
func (s *Sync) download(ctx context.Context, e contract.Entry) ([]byte, error) {
	if e.Kind == contract.EntrySymlink {
		return []byte(e.Target), nil
	}
	for _, c := range e.Chunks {
		if err := s.preErr[c.SHA256]; err != nil {
			s.answered(err)
			return nil, err
		}
	}
	parts := make([][]byte, len(e.Chunks))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(s.conc)
	for i, c := range e.Chunks {
		if data, ok := s.pre[c.SHA256]; ok {
			parts[i] = data
			continue
		}
		g.Go(func() (err error) {
			parts[i], err = readChunk(gctx, s.deps.Storage, c, e.Path)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		s.answered(err)
		return nil, err
	}
	var buf bytes.Buffer
	buf.Grow(int(e.Size))
	for _, p := range parts {
		buf.Write(p)
	}
	if int64(buf.Len()) != e.Size {
		return nil, contract.Errorf(contract.CodeDigestMismatch, "download %s: %d bytes, want %d", e.Path, buf.Len(), e.Size)
	}
	return buf.Bytes(), nil
}
