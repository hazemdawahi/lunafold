package agentstate

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	scopeResume = contract.UploadResume
	scopeFull   = contract.UploadFull
)

// syncLocalSession uploads what changed of a local session this device may write (resume set;
// lazy set too once the turn is idle), emits its events while the lease is held here, and sends
// local divergence to a conflict branch when another device holds the session.
func (s *Sync) syncLocalSession(ctx context.Context, ls contract.LocalSession, scanFiles bool) error {
	sid := ls.SessionID
	r := s.session(sid)
	r.Cwd = ls.CwdAbs
	epoch, writer := s.writerEpoch(sid)
	if !writer && s.suspended(sid) {
		// modes.md §5.5 (CR-21): the local lines wait for welcome.leases or an ok renew. Confirmed,
		// they are uploaded as the holder's; lost, they become a conflict branch if they diverge.
		return nil
	}
	if _, held := s.leases.Held(sid); held && s.awaitsPreparation(sid, epoch) {
		return nil
	}
	if writer && r.Fenced && r.FencedEpoch != epoch {
		r.Fenced = false // a newer lease than the one that was refused
	}
	if !writer || r.Fenced {
		return s.branchLocalChanges(ctx, sid, ls.TranscriptPath)
	}
	recent := s.clock.Now().Sub(time.UnixMilli(ls.UpdatedAt)) <= contract.SessionRecentDays*24*time.Hour
	if !recent && r.StateSync == contract.StateSyncMetadata {
		return nil // older sessions upload on demand (session.upload_request)
	}
	scope := ""
	if scanFiles && s.held() == nil {
		scope = scopeResume
		if ts, err := s.adapter.TurnState(ctx, sid); err == nil && ts == contract.TurnIdle {
			scope = scopeFull
		}
	}
	err := s.uploadSession(ctx, sid, epoch, scope, 0, false)
	if err != nil && !(contract.IsNoRoom(err) && (epoch == 1 || s.goesOn(sid, epoch))) {
		return err
	}
	// Without room the session still goes on here, and its events reach the other devices.
	if e, held := s.leases.Held(sid); held {
		if e == epoch {
			r.PreparedEpoch = e // this device's copy is the stored transcript's basis under e
		}
		if err := s.emitEvents(ctx, sid, e); err != nil && !isStale(err) {
			return err // a stale epoch here means the lease just moved; the oracle catches up
		}
	}
	return err
}

// awaitsPreparation: this device holds sid at epoch, a transcript is stored, and this device's copy
// has not become its basis under that epoch (PrepareSession, or a pass of its own). A newly granted
// session's copy is current only after A2–A3 of handoff.md §2.2, and this device's view of the store
// may still lag the previous holder's release flush. So a background pass neither uploads the copy
// nor sends its events; taken for the whole transcript, the copy would retract the previous holder's
// last events as never stored.
//
// A lease right after this device's own needs no preparation (D-146): epochs count every grant,
// so with its copy the basis under epoch-1 no other device held the session between the two, and
// the copy still is the basis. The same holds for the first lease of a session this device
// uploaded as its registering device: no other device wrote before epoch 1. Such a lease is one
// the device took itself with lease.request (a terminal opened on the session its agent ran, a
// terminal's next prompt after a sleep), which nothing prepares: waiting, the terminal's messages
// left the device only when it closed.
func (s *Sync) awaitsPreparation(sid string, epoch int64) bool {
	_, stored := s.remote[transcriptLP(sid)]
	return stored && !s.goesOn(sid, epoch)
}

// goesOn reports that this device's copy of sid already is the basis under epoch (awaitsPreparation).
func (s *Sync) goesOn(sid string, epoch int64) bool {
	r := s.session(sid)
	p := r.PreparedEpoch
	return p == epoch || (p > 0 && p == epoch-1) || (epoch == 1 && r.Registered)
}

// uploadSession commits the session's changed files under epoch: the transcript always, the rest
// of the resume set when scope is set, the lazy set with scopeFull (at most lazyBudget bytes when
// lazyBudget > 0). flush waits for the end of an open compaction (handoff.md R4). A stale_epoch
// refusal sends the files to a conflict branch and re-materializes, unless this device has the
// session again (state.md §13.4).
func (s *Sync) uploadSession(ctx context.Context, sid string, epoch int64, scope string, lazyBudget int64,
	flush bool) error {
	files, err := s.adapter.StateMap(ctx, sid)
	if err != nil {
		return err
	}
	r := s.session(sid)
	var puts []put
	branchable := map[string]*content{}
	var lazyBytes, lazyTotal int64
	for _, f := range files {
		if f.Class != contract.ClassSession {
			continue
		}
		rest := strings.TrimPrefix(f.LogicalPath, "sessions/"+sid+"/")
		if rest == "transcript.jsonl" {
			if flush {
				err = s.flushMirror(ctx, sid, f.DevicePath)
			} else {
				_, err = s.updateMirror(sid, f.DevicePath)
			}
			if err != nil {
				return err
			}
			if p := s.transcriptPut(sid, flush); p != nil {
				puts = append(puts, *p)
				branchable[f.LogicalPath] = p.content
			}
			continue
		}
		if scope == "" {
			continue
		}
		if f.Set == contract.StateSetLazy {
			info, err := s.devLstat(f.DevicePath)
			if err != nil {
				continue // vanished files are retried next pass
			}
			lazyTotal += info.Size()
			if scope != scopeFull || (lazyBudget > 0 && lazyBytes+info.Size() > lazyBudget) {
				continue // a file that cannot fit the budget is not even read
			}
		}
		p, size, err := s.filePut(f, contract.BaseAny())
		if err != nil || p == nil {
			continue // vanished or unreadable files are retried next pass
		}
		if f.Set == contract.StateSetLazy {
			if lazyBudget > 0 && lazyBytes+size > lazyBudget {
				continue
			}
			lazyBytes += size
		}
		puts = append(puts, *p)
		if p.content != nil {
			branchable[f.LogicalPath] = p.content
		}
	}
	if lazyTotal > contract.SessionLazyWarnBytes {
		s.warn(contract.Warning{Code: contract.WarnSessionLarge, Message: "A session's state is large.",
			Details: map[string]any{"sessionId": sid, "bytes": lazyTotal}})
	}
	s.setPending(int64(len(puts)), s.pendingDn)
	auto := true
	err = s.commit(ctx, puts, map[string]int64{sid: epoch}, &contract.CommitOptions{AutoParents: &auto}, "")
	if contract.IsCode(err, contract.CodeConflict) {
		// our view of the transcript entry was old: refresh and retry once
		if perr := s.pull(ctx, true); perr == nil {
			if p := s.transcriptPut(sid, flush); p != nil {
				for i := range puts {
					if puts[i].change.Path == p.change.Path {
						puts[i] = *p
					}
				}
			}
			err = s.commit(ctx, puts, map[string]int64{sid: epoch}, &contract.CommitOptions{AutoParents: &auto}, "")
		}
	}
	if isStale(err) && s.hasAgain(sid, epoch, err) {
		return err // the files go up under the new lease (PrepareSession or the next pass)
	}
	if isStale(err) {
		r.Fenced, r.FencedEpoch = true, epoch
		if berr := s.branch(ctx, sid, branchable); berr != nil {
			return berr
		}
		r.Branched = contract.ContentID(r.Transcript.Chunks)
		if perr := s.pull(ctx, true); perr != nil {
			return perr
		}
		if merr := s.materializeSession(ctx, sid); merr != nil && !contract.IsCode(merr, contract.CodeOpenInTerminal) {
			return merr
		}
		return err
	}
	if err != nil {
		return err
	}
	s.setPending(0, s.pendingDn)
	if epoch == 0 {
		// Only the device whose registration created the session writes before its first lease
		// (modes.md §5.3 rule c): its copy is the basis under that lease too (awaitsPreparation).
		r.Registered = true
	}
	if scope == scopeFull && lazyBudget == 0 {
		r.StateSync = contract.StateSyncFull
	} else if scope != "" && r.StateSync != contract.StateSyncFull {
		r.StateSync = contract.StateSyncPartial
	}
	return nil
}

// transcriptPut is the put of the mirror when it differs from the stored entry (nil when equal). The router is asked
// for the chunks that the stored version does not name, with all for every one.
func (s *Sync) transcriptPut(sid string, all bool) *put {
	lp := transcriptLP(sid)
	t := &s.session(sid).Transcript
	if t.LogicalSize == 0 && len(t.Chunks) == 0 {
		if _, err := os.Stat(s.mirrorPath(sid)); err != nil {
			return nil
		}
	}
	cid := contract.ContentID(t.Chunks)
	e, has := s.remote[lp]
	if has && e.ContentID == cid {
		t.RemoteVersion, t.RemoteCID = e.Version, cid
		return nil
	}
	if has && cid == t.RemoteCID && e.Version != t.RemoteVersion {
		// The mirror is what this device last synced and another device moved the stored transcript on:
		// nothing local to upload (materializing the newer one is materializeRecent's job).
		return nil
	}
	base := contract.BaseAbsent()
	if has {
		base = contract.BaseVersion(e.Version)
	}
	var based []contract.Chunk
	if has && !all {
		based = e.Chunks
	}
	mtime := s.clock.Now().UnixMilli()
	if info, err := s.devLstat(t.LocalPath); err == nil {
		mtime = info.ModTime().UnixMilli()
	}
	return &put{change: contract.PutFile(lp, base, t.Chunks, contract.CRC32Hex(t.CRC), mtime, false),
		content: s.mirrorContent(sid), based: based, done: func(e *contract.Entry) {
			if e != nil {
				t.RemoteVersion, t.RemoteCID = e.Version, e.ContentID
			}
		}}
}

// filePut is the put of a state file when its content changed since it was last synced, and its
// size. Tokenized files are uploaded in their logical form.
func (s *Sync) filePut(f contract.StateFile, base *contract.Base) (*put, int64, error) {
	info, err := s.devLstat(f.DevicePath)
	if unsafePath(err) {
		return nil, 0, nil // skipped with warning unsafe_path
	}
	if err != nil {
		return nil, 0, err
	}
	rec := s.st.Files[f.LogicalPath]
	mt := info.ModTime().UnixNano()
	if rec != nil && rec.DevicePath == f.DevicePath && rec.LocalSize == info.Size() && rec.LocalMtime == mt {
		return nil, 0, nil
	}
	record := func(cid string) func(e *contract.Entry) {
		return func(e *contract.Entry) {
			nr := &fileRec{DevicePath: f.DevicePath, ContentID: cid, LocalSize: info.Size(), LocalMtime: mt}
			if e != nil {
				nr.Version = e.Version
			}
			s.st.Files[f.LogicalPath] = nr
		}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := s.devReadlink(f.DevicePath)
		if err != nil {
			return nil, 0, err
		}
		target = s.tok.TokenizeString(target)
		ch := contract.PutSymlink(f.LogicalPath, base, target, info.ModTime().UnixMilli())
		if e, ok := s.remote[f.LogicalPath]; ok && e.ContentID == ch.ContentID {
			record(ch.ContentID)(&e)
			return nil, 0, nil
		}
		return &put{change: ch, done: record(ch.ContentID)}, int64(len(target)), nil
	}
	if !info.Mode().IsRegular() {
		return nil, 0, nil
	}
	var c *content
	// tool results get no path tokens but do get own-secret tokens (state.md §13.2, §15.1)
	if f.Tokenize || IsToolResult(f.LogicalPath) {
		data, err := s.devReadFile(f.DevicePath)
		if err != nil {
			return nil, 0, err
		}
		logical, err := s.tok.TokenizeFile(f.LogicalPath, data)
		if err != nil {
			return nil, 0, err
		}
		c = memContent(logical)
	} else if c, err = fileContent(func() (*os.File, error) { return s.devOpen(f.DevicePath) }); err != nil {
		return nil, 0, err
	}
	cid := c.contentID()
	if e, ok := s.remote[f.LogicalPath]; ok && e.ContentID == cid {
		record(cid)(&e)
		return nil, 0, nil
	}
	if rec != nil && rec.ContentID == cid && rec.DevicePath == f.DevicePath {
		rec.LocalSize, rec.LocalMtime = info.Size(), mt
		return nil, 0, nil
	}
	return &put{change: putContent(f.LogicalPath, base, c, info.ModTime().UnixMilli()), content: c,
		done: record(cid)}, c.size, nil
}

// branchLocalChanges handles local writes to a session this device may not write (a stale
// terminal): a transcript that is not a prefix of the stored one goes to a conflict branch, once
// per content.
func (s *Sync) branchLocalChanges(ctx context.Context, sid, transcript string) error {
	if transcript == "" {
		return nil
	}
	r := s.session(sid)
	if _, err := s.updateMirror(sid, transcript); err != nil {
		return err
	}
	cid := contract.ContentID(r.Transcript.Chunks)
	if r.Branched == cid {
		return nil
	}
	if _, stored := s.remote[transcriptLP(sid)]; !stored {
		return nil // nothing stored yet: a new local session waits for its registration or lease
	}
	if r.diverges != cid {
		diverged, err := s.mirrorDiverges(ctx, sid)
		if err != nil {
			return err
		}
		if diverged {
			r.diverges = cid
		}
	}
	if r.diverges == cid {
		if err := s.branch(ctx, sid, map[string]*content{transcriptLP(sid): s.mirrorContent(sid)}); err != nil {
			return err
		}
	}
	r.Branched = cid
	return nil
}

// mirrorDiverges reports whether the mirror holds lines the stored transcript lacks (it is not a
// prefix of it). With nothing stored, any local content diverges.
func (s *Sync) mirrorDiverges(ctx context.Context, sid string) (bool, error) {
	t := s.session(sid).Transcript
	e, ok := s.remote[transcriptLP(sid)]
	if !ok {
		return t.LogicalSize > 0, nil
	}
	if e.ContentID == contract.ContentID(t.Chunks) {
		return false, nil
	}
	if t.LogicalSize > e.Size {
		return true, nil
	}
	// equal leading chunks are equal bytes: only the rest of the mirror is compared
	n, off := 0, int64(0)
	for n < len(t.Chunks) && n < len(e.Chunks) && t.Chunks[n] == e.Chunks[n] {
		off += t.Chunks[n].Size
		n++
	}
	if off >= t.LogicalSize {
		return false, nil
	}
	k, size := n, int64(0)
	for k < len(e.Chunks) && size < t.LogicalSize-off {
		size += e.Chunks[k].Size
		k++
	}
	stored, err := s.download(ctx, contract.Entry{Path: e.Path, Kind: contract.EntryFile, Chunks: e.Chunks[n:k], Size: size})
	if err != nil {
		return false, err
	}
	f, err := os.Open(s.mirrorPath(sid))
	if err != nil {
		return false, contract.Errorf(contract.CodeInternal, "transcript mirror: %v", err)
	}
	defer f.Close()
	rest := make([]byte, t.LogicalSize-off)
	if _, err := io.ReadFull(io.NewSectionReader(f, off, int64(len(rest))), rest); err != nil {
		return false, contract.Errorf(contract.CodeInternal, "transcript mirror: %v", err)
	}
	return !bytes.HasPrefix(stored, rest), nil
}
