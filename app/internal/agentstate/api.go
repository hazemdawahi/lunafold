package agentstate

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The handoff entry points (handoff.md §2.1 R4–R5, §2.2 A2–A3) and the on-demand calls.

// compactionPoll is how often a flush re-reads the transcript while it waits for a compaction summary.
const compactionPoll = 250 * time.Millisecond

// compactionWindow is how much of the transcript tail a flush searches for an open compaction.
const compactionWindow = 16 << 20

// readyFiles is ready for the calls that need no leases or events (config and shared classes).
func (s *Sync) readyFiles() error {
	if s.adapter == nil || s.tok == nil {
		return contract.NewError(contract.CodeInvalidState, "agent state: adapter and tokenizer are required")
	}
	return nil
}

// SyncConfig pulls the namespace, then syncs the shared class both ways and the config class in this
// role's direction (laptop uploads, machine materializes).
func (s *Sync) SyncConfig(ctx context.Context) error {
	s.work.Lock()
	defer s.work.Unlock()
	if err := s.readyFiles(); err != nil {
		return err
	}
	err := s.pull(ctx, true)
	if err == nil {
		err = s.syncSharedAndConfig(ctx)
	}
	if serr := s.save(); err == nil {
		err = serr
	}
	return s.fail(err)
}

// Apply pulls the namespace to the router head, materializes the config and shared classes and
// returns the applied seq.
func (s *Sync) Apply(ctx context.Context) (int64, error) {
	s.work.Lock()
	defer s.work.Unlock()
	if err := s.readyFiles(); err != nil {
		return 0, err
	}
	err := s.pull(ctx, true)
	if err == nil {
		err = s.syncSharedAndConfig(ctx)
	}
	if serr := s.save(); err == nil {
		err = serr
	}
	return s.appliedSeq(), s.fail(err)
}

// FlushSession is R4 (2)–(3) and R5 for this namespace: the resume set and changed lazy files up to
// sessionLazyWarnBytes under epoch, then the transcript events up to its last complete line.
func (s *Sync) FlushSession(ctx context.Context, sessionID string, epoch int64) (contract.FlushResult, error) {
	s.work.Lock()
	defer s.work.Unlock()
	if err := s.ready(); err != nil {
		return contract.FlushResult{}, err
	}
	if !validSessionID(sessionID) {
		return contract.FlushResult{}, contract.Errorf(contract.CodeInvalidRequest, "bad session id %q", sessionID)
	}
	err := s.pull(ctx, false)
	if err == nil {
		err = s.uploadSession(ctx, sessionID, epoch, scopeFull, contract.SessionLazyWarnBytes, true)
	}
	if err == nil {
		err = s.emitEvents(ctx, sessionID, epoch)
	}
	if serr := s.save(); err == nil {
		err = serr
	}
	if err != nil {
		return contract.FlushResult{}, err
	}
	res := contract.FlushResult{AgentSeq: s.st.LastSeq}
	if res.AgentSeq == 0 {
		res.AgentSeq = s.appliedSeq()
	}
	if e, ok := s.remote[transcriptLP(sessionID)]; ok {
		res.Transcript = &contract.TranscriptRef{Version: e.Version, Size: e.Size, ContentID: e.ContentID}
	}
	return res, nil
}

// flushMirror brings the mirror to the transcript's last complete line without splitting a
// compaction: after a compact_boundary without its summary it waits up to compactionWait, then
// mirrors only the prefix before the boundary (CR-8).
func (s *Sync) flushMirror(ctx context.Context, sid, localPath string) error {
	deadline := s.clock.Now().Add(compactionWait)
	for {
		if _, _, err := s.updateMirror(sid, localPath, 0); err != nil {
			return err
		}
		off, err := s.openCompactionAt(localPath, s.session(sid).Transcript.LocalSize)
		if err != nil || off < 0 {
			return err
		}
		if !s.clock.Now().Before(deadline) {
			_, _, err := s.updateMirror(sid, localPath, off)
			return err
		}
		t := s.clock.NewTimer(compactionPoll)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctxError(ctx)
		case <-t.C():
		}
	}
}

// openCompactionAt is the device offset of an open compaction in the first size bytes of path, or -1.
func (s *Sync) openCompactionAt(path string, size int64) (int64, error) {
	f, err := s.devOpen(path)
	if err != nil {
		return -1, contract.Errorf(contract.CodeInternal, "transcript: %v", err)
	}
	defer f.Close()
	start := max(size-compactionWindow, 0)
	buf := make([]byte, size-start)
	if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
		return -1, contract.Errorf(contract.CodeInternal, "transcript: %v", err)
	}
	off := openCompaction(buf)
	if off < 0 {
		return -1, nil
	}
	return start + off, nil
}

// PrepareSession is A2–A3 of handoff.md §2.2 for the agent namespace.
func (s *Sync) PrepareSession(ctx context.Context, sessionID string, epoch int64, from contract.ResumeFrom,
	lastHolder bool) error {
	s.work.Lock()
	defer s.work.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if !validSessionID(sessionID) {
		return contract.Errorf(contract.CodeInvalidRequest, "bad session id %q", sessionID)
	}
	lp := transcriptLP(sessionID)
	err := s.waitFor(ctx, func() bool {
		if s.appliedSeq() < from.AgentSeq {
			return false
		}
		if from.Transcript == nil {
			return true
		}
		e, ok := s.remote[lp]
		return ok && e.Version >= from.Transcript.Version
	})
	if err != nil {
		return s.fail(err)
	}
	err = s.prepare(ctx, sessionID, epoch, lastHolder)
	if err == nil {
		s.session(sessionID).PreparedEpoch = epoch
	}
	if serr := s.save(); err == nil {
		err = serr
	}
	return err
}

func (s *Sync) prepare(ctx context.Context, sid string, epoch int64, lastHolder bool) error {
	r := s.session(sid)
	r.Fenced = false
	e, stored := s.remote[transcriptLP(sid)]
	if local := s.localTranscript(ctx, sid); local != "" {
		if _, _, err := s.updateMirror(sid, local, 0); err != nil {
			return err
		}
		extends, err := s.extendsStored(sid, e, stored, lastHolder)
		if err != nil {
			return err
		}
		if extends {
			if err := s.uploadSession(ctx, sid, epoch, scopeResume, 0, false); err != nil {
				return err
			}
			return s.emitEvents(ctx, sid, epoch)
		}
		if diverged, err := s.mirrorDiverges(ctx, sid); err != nil {
			return err
		} else if diverged && r.Branched != contract.ContentID(r.Transcript.Chunks) {
			if err := s.branch(ctx, sid, map[string]*content{transcriptLP(sid): s.mirrorContent(sid)}); err != nil {
				return err
			}
			r.Branched = contract.ContentID(r.Transcript.Chunks)
		}
	}
	if stored {
		if err := s.materializeSession(ctx, sid); err != nil {
			return err
		}
	}
	return s.emitEvents(ctx, sid, epoch)
}

// extendsStored: nothing is stored, or this device was the last holder, the stored transcript is
// the version it last uploaded and the mirror is that content plus more complete lines (A3).
func (s *Sync) extendsStored(sid string, e contract.Entry, stored, lastHolder bool) (bool, error) {
	if !stored {
		return true, nil
	}
	t := s.session(sid).Transcript
	if !lastHolder || t.RemoteVersion != e.Version || t.LogicalSize < e.Size {
		return false, nil
	}
	f, err := os.Open(s.mirrorPath(sid))
	if err != nil {
		return false, contract.Errorf(contract.CodeInternal, "transcript mirror: %v", err)
	}
	defer f.Close()
	prefix := make([]byte, e.Size)
	if _, err := io.ReadFull(f, prefix); err != nil {
		return false, contract.Errorf(contract.CodeInternal, "transcript mirror: %v", err)
	}
	return memContent(prefix).contentID() == e.ContentID, nil
}

// localTranscript is the session's transcript on this device ("" when there is none).
func (s *Sync) localTranscript(ctx context.Context, sid string) string {
	if files, err := s.adapter.Locate(ctx, sid); err == nil && files.Transcript != "" {
		return files.Transcript
	}
	return ""
}

// Upload answers session.upload_request: the resume set, or everything with UploadFull.
func (s *Sync) Upload(ctx context.Context, sessionID, scope string) error {
	if scope != contract.UploadResume && scope != contract.UploadFull {
		return contract.Errorf(contract.CodeInvalidRequest, "upload scope %q", scope)
	}
	s.work.Lock()
	defer s.work.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if !validSessionID(sessionID) {
		return contract.Errorf(contract.CodeInvalidRequest, "bad session id %q", sessionID)
	}
	epoch, ok := s.writerEpoch(sessionID)
	if !ok {
		return contract.Errorf(contract.CodeNotLeaseHolder, "session %s is not written from this device", sessionID)
	}
	err := s.pull(ctx, false)
	if err == nil {
		err = s.uploadSession(ctx, sessionID, epoch, scope, 0, false)
	}
	if serr := s.save(); err == nil {
		err = serr
	}
	return err
}

// OnStaleEpoch sends this device's divergent session state to a conflict branch and re-materializes
// the stored state once no local process has the session open (state.md §13.4).
func (s *Sync) OnStaleEpoch(ctx context.Context, sessionID string, currentEpoch int64) error {
	s.work.Lock()
	defer s.work.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if !validSessionID(sessionID) {
		return contract.Errorf(contract.CodeInvalidRequest, "bad session id %q", sessionID)
	}
	if e, held := s.leases.Held(sessionID); held && e >= currentEpoch {
		return nil // the refusal predates the lease this device holds now
	}
	r := s.session(sessionID)
	epoch, _ := s.writerEpoch(sessionID)
	r.Fenced, r.FencedEpoch = true, epoch
	err := s.pull(ctx, true)
	if err == nil {
		if local := s.localTranscript(ctx, sessionID); local != "" {
			err = s.branchLocalChanges(ctx, sessionID, local)
		}
	}
	if err == nil {
		if _, stored := s.remote[transcriptLP(sessionID)]; stored {
			if merr := s.materializeSession(ctx, sessionID); merr != nil && !contract.IsCode(merr, contract.CodeOpenInTerminal) {
				err = merr // an open session is materialized by the loop once it closes
			}
		}
	}
	if serr := s.save(); err == nil {
		err = serr
	}
	return err
}

// sessionIDRe: session ids are lowercase UUIDs (state.md §13.2).
var sessionIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validSessionID(s string) bool { return sessionIDRe.MatchString(s) }
