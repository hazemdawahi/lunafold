package agentstate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The handoff entry points (handoff.md §2.1 R4–R5, §2.2 A2–A3) and the on-demand calls.

// compactionPoll is how often a flush re-reads the transcript while it waits for the end of a compaction.
const compactionPoll = 250 * time.Millisecond

// readyFiles is ready for the calls that need no leases or events (config and shared classes).
func (s *Sync) readyFiles() error {
	if s.adapter == nil || s.tok == nil {
		return contract.NewError(contract.CodeInvalidState, "agent state: adapter and tokenizer are required")
	}
	return nil
}

// SyncConfig pulls the namespace, then syncs the shared class both ways and the config class in this
// role's direction (laptop uploads, machine materializes). It waits for a config pass that is
// already running and then runs its own, so it returns only when nothing is left to copy; when ctx
// ends it returns within 5 s, and its pass saves its records (state.md §13.6).
func (s *Sync) SyncConfig(ctx context.Context) error {
	done := make(chan error, 1)
	go func() { done <- s.syncConfig(ctx) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	// The pass stops at its next step and saves its records. Between two steps it takes the lock
	// again, and another pass can hold that for long (a session being materialized): the caller, a
	// runner that is stopping, does not wait for it. The pass then ends as soon as it has the lock.
	t := time.NewTimer(cancelWait)
	defer t.Stop()
	select {
	case err := <-done:
		return err
	case <-t.C:
		return ctxError(ctx)
	}
}

// cancelWait is how long SyncConfig waits, once its context has ended, for its pass to stop and
// save. A fetch in flight ends at once, so the call returns inside the 5 s of state.md §13.6.
const cancelWait = 3 * time.Second

func (s *Sync) syncConfig(ctx context.Context) error {
	if err := s.lockCtx(ctx); err != nil {
		return err
	}
	defer s.work.Unlock()
	if err := s.readyFiles(); err != nil {
		return err
	}
	err := s.waitConfig(ctx)
	if err == nil {
		err = s.pull(ctx, true)
	}
	if err == nil {
		err = s.syncSharedAndConfig(ctx, false)
	}
	if serr := s.save(); err == nil {
		err = serr
	}
	return s.fail(err)
}

// lockPoll is how often lockCtx tries the lock again.
const lockPoll = 5 * time.Millisecond

// lockCtx takes work, or gives up when ctx ends: nobody waits for the lock longer than his caller does (state.md §13.6).
// The runner's set-up calls SyncConfig under a context its stop signal ends, and that stop must not wait behind a long
// step of the background pass (a session being materialized).
func (s *Sync) lockCtx(ctx context.Context) error {
	if s.work.TryLock() {
		return nil
	}
	t := time.NewTicker(lockPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctxError(ctx)
		case <-t.C:
			if s.work.TryLock() {
				return nil
			}
		}
	}
}

// lockNow is lockCtx for a flush, before which this computer may not sleep: it ends the pass that has the lock.
func (s *Sync) lockNow(ctx context.Context) error {
	s.goFirst(ctx) // also when nobody has the lock: a request for an older session does not go on under a closed lid
	if s.work.TryLock() {
		return nil
	}
	s.flushes.Add(1)
	defer s.flushes.Add(-1)
	s.endPass(errFlush)
	return s.lockCtx(ctx)
}

// waitConfig waits, with work released, until no config pass runs.
func (s *Sync) waitConfig(ctx context.Context) error {
	for s.cfgBusy {
		done := s.cfgDone
		var err error
		s.unlocked(func() {
			select {
			case <-done:
			case <-ctx.Done():
				err = ctxError(ctx)
			}
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Apply pulls the namespace to the router head, syncs the shared class and at most the first group
// of the config class, and returns the applied seq. It never waits for a config pass: while one
// runs it skips the config class, and what is beyond the first group is the background pass's
// (state.md §13.6).
func (s *Sync) Apply(ctx context.Context) (int64, error) {
	if err := s.lockCtx(ctx); err != nil {
		return s.appliedSeq(), err
	}
	defer s.work.Unlock()
	if err := s.readyFiles(); err != nil {
		return 0, err
	}
	err := s.pull(ctx, true)
	if err == nil {
		err = s.syncSharedAndConfig(ctx, true)
	}
	if serr := s.save(); err == nil {
		err = serr
	}
	return s.appliedSeq(), s.fail(err)
}

// FlushSession is R4 (2)–(3) and R5 for this namespace: the resume set and changed lazy files up to
// sessionLazyWarnBytes under epoch, then the transcript events up to its last complete line, and on a
// laptop the settings that a machine joins with its own (state.md §14.6). A copy that is put aside (mayGoUp)
// is no error: the result names the stored conversation. It ends a pass that has the lock.
func (s *Sync) FlushSession(ctx context.Context, sessionID string, epoch int64) (contract.FlushResult, error) {
	return s.flush(ctx, sessionID, epoch, scopeFull)
}

// flush is FlushSession, or with scopeResume the conversation and what belongs to it alone (FlushConversation).
func (s *Sync) flush(ctx context.Context, sessionID string, epoch int64, scope string) (contract.FlushResult, error) {
	if err := s.lockNow(ctx); err != nil {
		s.setUnsent(sessionID, true) // nobody could look
		return contract.FlushResult{}, err
	}
	defer s.work.Unlock()
	if err := s.ready(); err != nil {
		return contract.FlushResult{}, err
	}
	if !validSessionID(sessionID) {
		return contract.FlushResult{}, contract.Errorf(contract.CodeInvalidRequest, "bad session id %q", sessionID)
	}
	s.tryNow()
	err := s.pull(ctx, false)
	aside := false
	if err == nil {
		aside, err = s.uploadSession(ctx, sessionID, epoch, scope, contract.SessionLazyWarnBytes, true)
	} else if s.hasMore(sessionID) {
		s.session(sessionID).Behind = true
	}
	switch {
	case aside && err != nil:
		// The stored conversation is the newer one and the release names it; the next pass keeps this copy's words.
		s.logf().Warn("an old copy is not in a conflict branch yet", "sessionId", sessionID, "code", string(contract.CodeOf(err)))
		err = nil
	case err == nil && !aside:
		err = s.emitEvents(ctx, sessionID, epoch)
	}
	if errors.Is(err, errPrivate) {
		err = nil // its folder was closed meanwhile: the result names what was stored before
	}
	if err == nil && scope == scopeFull && s.deps.Role == contract.DeviceLaptop {
		// A rule taken back a moment ago goes along: this computer may sleep from here on. The session does not wait for it.
		if _, jerr := s.sendJoined(ctx); jerr != nil {
			s.logf().Warn("settings at a release", "namespace", s.ns, "err", jerr)
		}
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

// hasMore reports whether this device's copy of sid has words that are not stored, for a flush that could not ask the router.
func (s *Sync) hasMore(sid string) bool {
	t := &s.session(sid).Transcript
	if t.LocalPath == "" {
		return false // nothing of it ever went up, which its registration says
	}
	_, err := s.updateMirror(sid, t.LocalPath)
	return err == nil && contract.ContentID(t.Chunks) != t.RemoteCID
}

// setUnsent notes that a flush of sid got no turn to look, until an upload did.
func (s *Sync) setUnsent(sid string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		s.unsent[sid] = true
	} else {
		delete(s.unsent, sid)
	}
}

// flushMirror is updateMirror for a flush: it waits up to compactionWait for the end of an open
// compaction, so that the next holder can go on from the shortened conversation (CR-8).
func (s *Sync) flushMirror(ctx context.Context, sid, localPath string) error {
	deadline := s.clock.Now().Add(compactionWait)
	for {
		open, err := s.updateMirror(sid, localPath)
		if err != nil || !open || !s.clock.Now().Before(deadline) {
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

// PrepareSession is A2–A3 of handoff.md §2.2 for the agent namespace.
func (s *Sync) PrepareSession(ctx context.Context, sessionID string, epoch int64, from contract.ResumeFrom,
	lastHolder bool) error {
	if err := s.lockCtx(ctx); err != nil {
		return err
	}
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
	since := s.clock.Now()
	for try := 1; ; {
		err = s.prepare(ctx, sessionID, epoch, lastHolder)
		if errors.Is(err, errAhead) && try < commitTries {
			try++ // a terminal that closes wrote its last lines meanwhile: they are looked at too
			continue
		}
		// A line that breaks in the middle comes back: only a wait without an end ends the start.
		if !tryAgain(err) || s.clock.Now().Sub(since) >= contract.HandoffSyncStallMs*time.Millisecond {
			break
		}
		if werr := s.pause(ctx); werr != nil {
			err = werr
			break
		}
	}
	s.mu.Lock()
	if s.inUse[sessionID] = contract.IsCode(err, contract.CodeOpenInTerminal); !s.inUse[sessionID] {
		delete(s.inUse, sessionID)
	}
	s.mu.Unlock()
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
	delete(s.refused, sid)
	if s.private(ctx, sid) || s.keptAway(foldersOf(s.tok.Profile()), sid) {
		return errPrivate
	}
	s.tryNow()
	e, stored := s.remote[transcriptLP(sid)]
	local := s.localTranscript(ctx, sid)
	if local != "" && (!stored || s.placedHere(local)) {
		if _, err := s.updateMirror(sid, local); err != nil {
			return err
		}
		// Rewritten since it was stored, the copy is the conversation only under this device's own lease.
		g, err := s.mayGoUp(ctx, sid, s.goesOn(sid, epoch))
		if err != nil {
			return err
		}
		if stored && e.ContentID == contract.ContentID(r.Transcript.Chunks) {
			g.ok = lastHolder // else the session's other files come from the last holder
		}
		if g.ok {
			if err := s.dropOpenCompaction(ctx, sid, local); err != nil {
				return err
			}
			aside, err := s.uploadSession(ctx, sid, epoch, scopeResume, 0, false)
			if err != nil && (aside || !contract.IsNoRoom(err)) {
				return err // without room the session goes on here all the same: this copy has everything
			}
			if !aside {
				return s.emitEvents(ctx, sid, epoch)
			}
			_, stored = s.remote[transcriptLP(sid)] // written a moment ago
		} else if err := s.putAside(ctx, sid, g); err != nil {
			return err
		}
	}
	if stored {
		if local != "" && !s.placedHere(local) {
			r.Transcript.LocalPath = "" // no copy of this session: it is moved away
		}
		if err := s.materializeSession(ctx, sid); err != nil {
			return err
		}
	}
	return s.emitEvents(ctx, sid, epoch)
}

// dropOpenCompaction cuts an open compaction off this device's own copy: the agent that starts from
// it next would find an empty conversation (state.md §15.4).
func (s *Sync) dropOpenCompaction(ctx context.Context, sid, local string) error {
	data, err := s.devReadFile(local)
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "transcript: %v", err)
	}
	lines, open := takeable(data)
	if !open {
		return nil
	}
	if open, pids := s.openLocally(sid); open {
		return openErr(sid, pids)
	}
	if err := s.keepCut(ctx, sid, data); err != nil {
		return err
	}
	if err := s.devWrite(local, lines, false); err != nil {
		return contract.Errorf(contract.CodeInternal, "transcript: %v", err)
	}
	return nil
}

// keepCut sends the transcript data to a conflict branch when somebody said something behind the open compaction that it ends
// in: that part is in no mirror, and it is about to go.
func (s *Sync) keepCut(ctx context.Context, sid string, data []byte) error {
	lines := completePrefix(data)
	off := openCompaction(lines)
	if off < 0 {
		return nil
	}
	if spoken, err := s.spoken(lines[off:]); err != nil || !spoken {
		return err
	}
	if s.typed() {
		s.keepOutNamed(ctx, s.session(sid).Cwd, lines)
	}
	cut := false
	logical, err := s.logical(transcriptLP(sid), lines, &cut)
	if err != nil {
		return err
	}
	return s.branch(ctx, sid, map[string]*content{transcriptLP(sid): memContent(logical)})
}

// localTranscript is the session's transcript on this device ("" when there is none).
func (s *Sync) localTranscript(ctx context.Context, sid string) string {
	if files, err := s.adapter.Locate(ctx, sid); err == nil && files.Transcript != "" {
		return files.Transcript
	}
	return ""
}

// cwdHeadBytes is how much of a local transcript's start placedHere reads for the cwd the session began in.
const cwdHeadBytes = 1 << 20

// placedHere reports whether a local transcript is laid out for this device's space folders now. On a machine whose
// space folder moved (D-337), a transcript written in the old folder names it: the agent does not find it from the
// session's folder now, and its paths do not turn into the space's token. It is then not the session's local copy:
// prepare materializes the committed transcript for the current folder, which moves that copy to displaced/. The cwd
// the session began in decides, as it decided where the agent put the file (a later cd does not). A laptop's copy, and
// one whose cwd cannot be read, always count.
func (s *Sync) placedHere(local string) bool {
	placer, ok := s.adapter.(Placer)
	if !ok || s.deps.Role != contract.DeviceMachine {
		return true
	}
	f, err := s.devOpen(local)
	if err != nil {
		return true
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return true
	}
	head := make([]byte, min(st.Size(), cwdHeadBytes))
	n, err := f.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return true
	}
	cwd := ""
	for rest := head[:n]; cwd == "" && len(rest) > 0; {
		line, more, complete := bytes.Cut(rest, []byte{'\n'})
		if !complete {
			break
		}
		cwd, rest = placer.TranscriptCwd(line), more
	}
	if cwd == "" {
		return true
	}
	_, _, in := LinkedOf(s.tok.Profile().Spaces, cwd)
	return in
}

// Upload answers session.upload_request: the resume set, or everything with UploadFull.
func (s *Sync) Upload(ctx context.Context, sessionID, scope string) error {
	if scope != contract.UploadResume && scope != contract.UploadFull {
		return contract.Errorf(contract.CodeInvalidRequest, "upload scope %q", scope)
	}
	if err := s.lockCtx(ctx); err != nil {
		return err
	}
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
	s.tryNow()
	err := s.pull(ctx, false)
	if err == nil {
		_, err = s.uploadSession(ctx, sessionID, epoch, scope, 0, false)
	}
	if serr := s.save(); err == nil {
		err = serr
	}
	return err
}

// OnStaleEpoch sends this device's divergent session state to a conflict branch and re-materializes
// the stored state once no local process has the session open (state.md §13.4). Of a typed session it says only that a
// reply runs elsewhere: the next pass looks at the text.
func (s *Sync) OnStaleEpoch(ctx context.Context, sessionID string, currentEpoch int64) error {
	if s.typed() {
		return nil
	}
	if err := s.lockCtx(ctx); err != nil {
		return err
	}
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
	if s.private(ctx, sessionID) {
		return nil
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
			err = s.placeStored(ctx, sessionID)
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
