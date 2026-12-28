package agentstate

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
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
	s.noteStored()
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
	if len(page.Changes) > 0 {
		s.noteStored()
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

// noteStored notes which conversations are stored, for StoredAhead.
func (s *Sync) noteStored() {
	all := map[string]storedText{}
	for lp, e := range s.remote {
		if sid, ok := conversationOf(lp); ok {
			all[sid] = storedText{e.ContentID, e.DeviceID}
		}
	}
	s.mu.Lock()
	s.stored = all
	s.mu.Unlock()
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
		if err := s.pause(ctx); err != nil {
			return err
		}
	}
}

// pause is the wait between two tries of a start, with the lock free: a moment, or until something new is known.
func (s *Sync) pause(ctx context.Context) error {
	t := s.clock.NewTimer(s.debounce)
	defer t.Stop()
	var err error
	s.unlocked(func() {
		select {
		case <-ctx.Done():
			err = ctxError(ctx)
		case <-t.C():
		case <-s.wake:
		}
	})
	return err
}

// downloadReusing reads a file entry, taking its leading chunks that equal the local copy's chunks at
// the same index from that copy (fixed chunk boundaries: an append changes only the last chunks).
// A reused chunk that no longer hashes right falls back to a full download.
func (s *Sync) downloadReusing(ctx context.Context, e contract.Entry, localPath string, local []contract.Chunk) ([]byte, error) {
	n := sameChunks(local, e.Chunks)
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
// at a time. A chunk whose read-ahead failed fails the file without another request. What came of a
// typed conversation stays when ctx ends (keptChunk).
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
	read := func(ctx context.Context, c contract.Chunk) ([]byte, error) {
		return readChunk(ctx, s.deps.Storage, c, e.Path)
	}
	if sid, ok := conversationOf(e.Path); ok && s.typed() {
		s.dropKept(sid, e.Chunks)
		read = func(ctx context.Context, c contract.Chunk) ([]byte, error) { return s.keptChunk(ctx, sid, c) }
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
			parts[i], err = read(gctx, c)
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

// keptChunk is a chunk of a stored conversation that was asked for and is not in place yet (state.md §13.4).
type keptChunk struct {
	sid  string
	size int64
	turn int64         // when it was asked for, counted
	done chan struct{} // closed when data or err is there
	data []byte
	err  error
}

// keptChunk reads chunk c of the conversation of sid. Its request goes on when ctx ends, as with a pass that a flush waits for:
// what it brought is there for the next one who asks. It ends with the loop of Start, or as every request that only fails does.
func (s *Sync) keptChunk(ctx context.Context, sid string, c contract.Chunk) ([]byte, error) {
	s.mu.Lock()
	k := s.kept[c.SHA256]
	if k == nil {
		s.keptTurn++
		k = &keptChunk{sid: sid, size: c.Size, turn: s.keptTurn, done: make(chan struct{})}
		note(&s.kept, c.SHA256, k)
		life := s.life
		go func() {
			ctx, end := context.WithCancel(lfsync.WithRetryLimit(context.WithoutCancel(ctx), contract.SyncCallGiveUpMs*time.Millisecond))
			defer end()
			if life != nil {
				defer context.AfterFunc(life, end)()
			}
			data, err := readChunk(ctx, s.deps.Storage, c, transcriptLP(sid))
			s.mu.Lock()
			defer s.mu.Unlock()
			k.data, k.err = data, err
			close(k.done)
			s.keepWithin(c.SHA256, contract.ConversationKeepBytes)
		}()
	}
	s.mu.Unlock()
	select {
	case <-k.done:
		return k.data, k.err
	case <-ctx.Done():
		return nil, fmt.Errorf("download of the conversation %s: %w", sid, ctx.Err())
	}
}

// keepWithin makes room for the chunk sha, which has just come: past most bytes those of other conversations go, the oldest
// first, and then it does not stay itself. s.mu is held.
func (s *Sync) keepWithin(sha string, most int64) {
	k := s.kept[sha]
	if k == nil {
		return // nobody wants it any more
	}
	if k.err != nil {
		delete(s.kept, sha) // the next one who needs it asks again
		return
	}
	var all int64
	var others []string
	for other, o := range s.kept {
		if all += o.size; o.sid != k.sid {
			others = append(others, other)
		}
	}
	slices.SortFunc(others, func(a, b string) int { return cmp.Compare(s.kept[a].turn, s.kept[b].turn) })
	for _, other := range append(others, sha) {
		if all <= most {
			return
		}
		all -= s.kept[other].size
		delete(s.kept, other)
	}
}

// dropKept forgets the chunks of the conversation of sid but those that still count.
func (s *Sync) dropKept(sid string, still []contract.Chunk) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.kept, func(sha string, k *keptChunk) bool {
		return k.sid == sid && !slices.ContainsFunc(still, func(c contract.Chunk) bool { return c.SHA256 == sha })
	})
}

// placeKept puts the newer conversations in place whose every chunk is on this computer. A pass does it before it asks the
// router anything: whoever closes a session to get its newer words opens it again at once, and a router that does not
// answer ends the pass. What goes wrong the pass meets again, and says it.
func (s *Sync) placeKept(ctx context.Context) {
	s.mu.Lock()
	come := map[string]bool{}
	for _, k := range s.kept {
		come[k.sid] = true
	}
	s.mu.Unlock()
	for _, sid := range slices.Sorted(maps.Keys(come)) {
		te, stored := s.remote[transcriptLP(sid)]
		r := s.session(sid)
		if _, held := s.leases.Held(sid); held || !stored || s.suspended(sid) || !s.allHere(te, r.Transcript.Chunks) {
			continue
		}
		s.keepOut(ctx, r.Cwd)
		_ = s.placeTranscript(ctx, sid)
	}
}

// allHere reports whether nothing of the conversation e has to be asked for: mirror are the chunks of the copy here.
func (s *Sync) allHere(e contract.Entry, mirror []contract.Chunk) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !slices.ContainsFunc(e.Chunks[sameChunks(mirror, e.Chunks):], func(c contract.Chunk) bool {
		k := s.kept[c.SHA256]
		return k == nil || k.data == nil
	})
}

// sameChunks is how many chunks at the beginning of a and b are the same.
func sameChunks(a, b []contract.Chunk) (n int) {
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// conversationOf is the session whose conversation is stored at lp.
func conversationOf(lp string) (sid string, ok bool) {
	sid, ok = strings.CutSuffix(strings.TrimPrefix(lp, "sessions/"), "/transcript.jsonl")
	return sid, ok && lp == transcriptLP(sid)
}
