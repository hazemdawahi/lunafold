package agentstate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/pace"
)

// The older sessions of a computer go up in the background (state.md §13.3, D-877, D-878).

// spentDay is how much of its older sessions this computer sent on a UTC day.
type spentDay struct {
	Day   string `json:"day"` // 2006-01-02
	Bytes int64  `json:"bytes"`
}

// olderPutBytes is about how much of an older session one request sends: what is lost when something goes first.
const olderPutBytes = contract.WorkerChunkBytes

// errDaySpent ends a step when the older sessions had their part of the day (sessionBackfillDayBytes).
var errDaySpent = errors.New("the older sessions had their part of the day")

// made is a file of an older session in its stored form, for the size and time that it was read with (filePut); without
// content one that stays here (contentOf).
type made struct {
	size, mtime int64
	content     *content
}

func utcDay(t time.Time) string { return t.UTC().Format(time.DateOnly) }

// dayLeft is what older sessions may still send today.
func (s *Sync) dayLeft() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if today := utcDay(s.clock.Now()); s.older.spent.Day != today {
		s.older.spent = spentDay{Day: today}
	}
	return s.older.dayMax - s.older.spent.Bytes
}

// backfill sends the next part of the next older session, when nothing else goes up and the day allows it. more: there is
// something left, for a later step.
func (s *Sync) backfill(ctx context.Context) (more bool, err error) {
	now := s.clock.Now()
	s.mu.Lock()
	idle := now.Sub(s.older.last) >= contract.SessionBackfillIdleMs*time.Millisecond
	s.mu.Unlock()
	if !idle || s.held() != nil || !s.setup.hold.Ready(now) || s.dayLeft() <= 0 {
		return false, nil
	}
	sid, scope, err := s.nextOlder(ctx)
	if sid == "" || err != nil {
		return false, err
	}
	err = s.sendOlder(ctx, sid, scope)
	if serr := s.saveSpent(); err == nil {
		err = serr
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, errDaySpent) || ctx.Err() != nil:
		return false, nil
	case contract.IsNoRoom(err):
		s.olderRefused(ctx, err)
		return false, nil
	case tryAgain(err):
		return false, err
	}
	// It is of this session, so the others go on.
	if !errors.Is(err, errPrivate) {
		s.logf().Warn("an older session does not go up", "sessionId", sid, "code", string(contract.CodeOf(err)), "err", err)
	}
	if err := s.lockOlder(ctx); err != nil {
		return false, err
	}
	defer s.work.Unlock()
	s.leaveAlone(sid)
	return true, nil
}

// waitingOlder are the older sessions of which scope is to go up, the newest first. The caller holds work.
func (s *Sync) waitingOlder(scope string) (out []contract.LocalSession) {
	for _, ls := range s.older.list {
		if s.goesUp(ls.SessionID, scope) && !s.leftAlone(ls.SessionID) {
			out = append(out, ls)
		}
	}
	return out
}

// goesUp reports whether scope is what the router lacks of the older session sid, and this computer is to send it.
func (s *Sync) goesUp(sid, scope string) bool {
	has := contract.StateSyncMetadata
	if scope == scopeFull {
		has = contract.StateSyncPartial
	}
	r := s.st.Sessions[sid]
	if r == nil || !r.Filtered || r.StateSync != has || r.Fenced {
		return false
	}
	if _, held := s.leases.Held(sid); held {
		return false // a pass sends it
	}
	_, writer := s.writerEpoch(sid)
	return writer
}

// countUp counts the older sessions of which something still goes up, for the status: also one whose step failed, and none
// that waits for room (tellOlder). The caller holds work.
func (s *Sync) countUp() {
	s.mu.Lock()
	waits := s.older.waits != nil
	s.mu.Unlock()
	n := int64(0)
	for _, ls := range s.older.list {
		if !waits && s.goesUp(ls.SessionID, scopeResume) || !s.older.noLazy && s.goesUp(ls.SessionID, scopeFull) {
			n++
		}
	}
	s.mu.Lock()
	s.older.up = n
	s.mu.Unlock()
}

// nextOlder is the session that goes next, and what of it: what is needed to go on of all of them, then their lazy sets.
// One that does not fit into the router's room lets an older one pass.
func (s *Sync) nextOlder(ctx context.Context) (sid, scope string, err error) {
	if err := s.lockOlder(ctx); err != nil {
		return "", "", err
	}
	defer s.work.Unlock()
	if err := s.ready(); err != nil || !s.indexed {
		return "", "", err
	}
	defer func() {
		s.countUp()
		s.tell()
	}()
	resume := s.waitingOlder(scopeResume)
	for asked := false; len(resume) > 0; asked = true {
		free, known := s.roomFor()
		for _, ls := range resume {
			if !known {
				return ls.SessionID, scopeResume, nil
			}
			if _, bytes := s.sizeOf(ctx, ls.SessionID, contract.StateSetResume); bytes <= free {
				return ls.SessionID, scopeResume, nil
			}
		}
		if asked {
			s.older.noLazy = true
			s.tellOlder(ctx, resume, contract.SyncWaiting{For: contract.WaitForRoom})
			s.setup.hold.Refused(pace.ReasonRoom, s.clock.Now(), time.Time{})
			return "", "", nil
		}
		// The router may have room by now: every answer to a check says it.
		sum := sha256.Sum256([]byte(resume[0].SessionID))
		if _, err := s.deps.Storage.MissingBlobs(contract.WithUpload(ctx, false), []string{hex.EncodeToString(sum[:])}); err != nil {
			return "", "", err
		}
	}
	s.tellOlder(ctx, nil, contract.SyncWaiting{})
	lazy := s.waitingOlder(scopeFull)
	s.older.noLazy = false
	for _, ls := range lazy {
		if _, bytes := s.sizeOf(ctx, ls.SessionID, contract.StateSetLazy); s.lazyFits(bytes) {
			return ls.SessionID, scopeFull, nil
		}
	}
	s.older.noLazy = len(lazy) > 0
	return "", "", nil
}

// sizeOf counts the files of one set of a session.
func (s *Sync) sizeOf(ctx context.Context, sid, set string) (files, bytes int64) {
	list, err := s.adapter.StateMap(ctx, sid)
	if err != nil {
		return 0, 0
	}
	for _, f := range list {
		if f.Class != contract.ClassSession || f.Set != set {
			continue
		}
		if info, err := s.devLstat(f.DevicePath); err == nil {
			files, bytes = files+1, bytes+info.Size()+contract.BlobOverheadBytes
		}
	}
	return files, bytes
}

// lazyFits reports whether a lazy set leaves the part of the room free at which earlier versions of files give way.
func (s *Sync) lazyFits(bytes int64) bool {
	budget := s.lastWelcome().Settings.StorageBudgetBytes
	t, ok := s.deps.Storage.(contract.RoomTeller)
	if !ok || budget <= 0 {
		return true
	}
	free, known := t.Room(true)
	return !known || free-bytes >= budget/100*(100-contract.HistoryGivePercent)
}

// olderRefused takes the refusal of a router without room, or whose day is used up: the older sessions wait, and the
// status says how many files.
func (s *Sync) olderRefused(ctx context.Context, err error) {
	now, reason, until := s.clock.Now(), pace.ReasonRoom, time.Time{}
	w := contract.SyncWaiting{For: contract.WaitForRoom}
	var ce *contract.Error
	if contract.IsCode(err, contract.CodePlatformQuotaExceeded) && errors.As(err, &ce) {
		reason, until = pace.ReasonDay, now.Add(time.Duration(ce.RetryAfterMs)*time.Millisecond)
		ms := until.UnixMilli()
		w.For, w.Until = contract.WaitForDay, &ms
	}
	s.setup.hold.Refused(reason, now, until)
	if s.lockOlder(ctx) == nil {
		s.older.noLazy = reason == pace.ReasonRoom
		s.tellOlder(ctx, s.waitingOlder(scopeResume), w)
		s.countUp()
		s.work.Unlock()
	}
}

// tellOlder puts what list needs to go on into w, for the status.
func (s *Sync) tellOlder(ctx context.Context, list []contract.LocalSession, w contract.SyncWaiting) {
	for _, ls := range list {
		files, bytes := s.sizeOf(ctx, ls.SessionID, contract.StateSetResume)
		w.Files, w.Bytes = w.Files+files, w.Bytes+bytes
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.older.waits = nil; w.Files > 0 {
		s.older.waits = &w
	}
}

// sendOlder sends the conversation of sid and then the files of the set that scope adds, in parts that are each whole in
// the router. What a step before this one stored is not sent again.
func (s *Sync) sendOlder(ctx context.Context, sid, scope string) error {
	files, err := s.adapter.StateMap(ctx, sid)
	if err != nil {
		return err
	}
	set := contract.StateSetResume
	if scope == scopeFull {
		set = contract.StateSetLazy
	} else if !slices.ContainsFunc(files, func(f contract.StateFile) bool {
		return f.Class == contract.ClassSession && f.Set == contract.StateSetLazy
	}) {
		scope = scopeFull // it has no lazy set, so nothing is left for a second step
	}
	cwd := ""
	if err := s.locked(ctx, sid, func(int64) error {
		cwd = s.session(sid).Cwd
		files = slices.DeleteFunc(files, func(f contract.StateFile) bool {
			if f.LogicalPath == transcriptLP(sid) {
				return false
			}
			info, err := s.devLstat(f.DevicePath)
			return f.Class != contract.ClassSession || f.Set != set || err != nil || sameStat(info, s.st.Files[f.LogicalPath], f.DevicePath)
		})
		return nil
	}); err != nil {
		return err
	}
	if s.typed() && s.deps.KeepOut != nil {
		s.deps.KeepOut(ctx, "")
	}
	if i := slices.IndexFunc(files, func(f contract.StateFile) bool { return f.LogicalPath == transcriptLP(sid) }); i >= 0 {
		if err := s.sendTranscript(ctx, sid, cwd, files[i]); err != nil {
			return err
		}
		files = slices.Delete(files, i, i+1)
	}
	for len(files) > 0 {
		batch, n, err := s.makeFiles(ctx, cwd, files)
		if err != nil {
			return err
		}
		if err := s.sendFiles(ctx, sid, files[:n], batch); err != nil {
			return err
		}
		files = files[n:]
	}
	// Nothing is left to send but what changed meanwhile: this says that the set is stored.
	return s.locked(ctx, sid, func(epoch int64) error {
		_, err := s.uploadSession(ctx, sid, epoch, scope, 0, false)
		s.takeSpent()
		return errors.Join(err, s.saveStep())
	})
}

// locked runs fn with the lock while sid is still this computer's to send.
func (s *Sync) locked(ctx context.Context, sid string, fn func(epoch int64) error) error {
	if err := s.lockOlder(ctx); err != nil {
		return err
	}
	defer s.work.Unlock()
	epoch, writer := s.writerEpoch(sid)
	if _, held := s.leases.Held(sid); !writer || held || s.session(sid).Fenced {
		return contract.Errorf(contract.CodeInvalidState, "session %s went on meanwhile", sid)
	}
	if err := s.maySend(ctx, transcriptLP(sid)); err != nil {
		return err
	}
	return fn(epoch)
}

// sendTranscript brings the mirror of an older session, which ran in cwd, up to its transcript, stores its chunks and commits
// them.
func (s *Sync) sendTranscript(ctx context.Context, sid, cwd string, f contract.StateFile) error {
	info, err := s.devLstat(f.DevicePath)
	if err != nil {
		return err
	}
	var mirror *content
	fresh := false // the mirror is as it was made for this very file
	if err := s.locked(ctx, sid, func(int64) error {
		t := s.session(sid).Transcript
		st, err := os.Stat(s.mirrorPath(sid))
		fresh = err == nil && t.LocalPath == f.DevicePath && t.LocalSize == info.Size() && st.Size() == t.LogicalSize
		return nil
	}); err != nil {
		return err
	}
	if !fresh {
		data, err := s.devReadFile(f.DevicePath)
		if err != nil {
			return err
		}
		lines, _ := takeable(data)
		s.keepOutIn(ctx, cwd, lines, true)
		cut := false
		logical, err := s.filter(ctx, f.LogicalPath, lines, &cut)
		if err != nil {
			return err
		}
		if err := s.locked(ctx, sid, func(int64) error {
			r := s.session(sid)
			if !r.Filtered {
				return contract.Errorf(contract.CodeInvalidState, "session %s is none of the older ones", sid)
			}
			if before, err := os.ReadFile(s.mirrorPath(sid)); err == nil {
				logical = keepSent(logical, before)
			}
			if err := s.setMirror(sid, logical); err != nil {
				return contract.Errorf(contract.CodeInternal, "transcript mirror: %v", err)
			}
			r.Cut = cut
			t := &r.Transcript
			t.LocalPath, t.LocalSize, t.LocalTailHash = f.DevicePath, int64(len(lines)), bytesTailHash(lines)
			return nil
		}); err != nil {
			return err
		}
	}
	if err := s.locked(ctx, sid, func(int64) error { mirror = s.mirrorContent(sid); return nil }); err != nil {
		return err
	}
	if err := s.sendBlobs(ctx, sid, mirror.blobs()); err != nil {
		return err
	}
	return s.locked(ctx, sid, func(epoch int64) error {
		aside, err := s.uploadSession(ctx, sid, epoch, "", 0, false)
		if aside && err == nil {
			err = s.takeStored(ctx, sid)
		}
		return err
	})
}

// makeFiles reads the next files up to sessionStepBytes, at least one, in their stored form. n is how many it looked at, cwd
// the folder of their session.
func (s *Sync) makeFiles(ctx context.Context, cwd string, files []contract.StateFile) (batch map[string]made, n int, err error) {
	batch = map[string]made{}
	var bytes int64
	for n < len(files) && (n == 0 || bytes < contract.SessionStepBytes && len(batch) < contract.CommitMaxChanges) {
		f := files[n]
		n++
		if ctx.Err() != nil {
			return nil, 0, ctxError(ctx)
		}
		info, err := s.devLstat(f.DevicePath)
		if err != nil || !info.Mode().IsRegular() {
			continue // filePut looks at what is no file, and a file that is gone is none of the session
		}
		m := made{size: info.Size(), mtime: info.ModTime().UnixNano()}
		if m.content, err = s.contentOf(ctx, f, info, cwd, true); err != nil {
			if ctx.Err() != nil {
				return nil, 0, ctxError(ctx)
			}
			continue // it is looked at again when all else is stored
		}
		batch[f.LogicalPath], bytes = m, bytes+m.size
	}
	return batch, n, nil
}

// sendFiles stores what the router lacks of files and commits them.
func (s *Sync) sendFiles(ctx context.Context, sid string, files []contract.StateFile, batch map[string]made) error {
	var blobs []contract.BlobSource
	for _, f := range files {
		if m := batch[f.LogicalPath]; m.content != nil {
			blobs = append(blobs, m.content.blobs()...)
		}
	}
	if err := s.sendBlobs(ctx, sid, blobs); err != nil {
		return err
	}
	return s.locked(ctx, sid, func(epoch int64) error {
		s.made = batch
		defer func() { s.made = nil }()
		var puts []put
		for _, f := range files {
			if p, _, err := s.filePut(f, contract.BaseAny()); err == nil && p != nil {
				puts = append(puts, *p)
			}
		}
		auto := true
		err := s.commitStored(ctx, puts, map[string]int64{sid: epoch}, &contract.CommitOptions{AutoParents: &auto}, "", true)
		return errors.Join(err, s.saveStep())
	})
}

// sendBlobs stores the blobs that the router lacks, about olderPutBytes at a time, and counts them for the day.
func (s *Sync) sendBlobs(ctx context.Context, sid string, blobs []contract.BlobSource) error {
	if len(blobs) == 0 {
		return nil
	}
	ctx = contract.WithUpload(ctx, false)
	srcs := map[string]contract.BlobSource{}
	var hashes []string
	for _, b := range blobs {
		if _, ok := srcs[b.SHA256]; !ok {
			srcs[b.SHA256] = b
			hashes = append(hashes, b.SHA256)
		}
	}
	missing, err := s.deps.Storage.MissingBlobs(ctx, hashes)
	if err != nil {
		return err
	}
	var saved int64
	for len(missing) > 0 {
		var group []contract.BlobSource
		var bytes int64
		for len(missing) > 0 && (len(group) == 0 || bytes+srcs[missing[0]].Size <= olderPutBytes) {
			b := srcs[missing[0]]
			group, bytes, missing = append(group, b), bytes+b.Size, missing[1:]
		}
		if s.dayLeft() < bytes {
			return errDaySpent
		}
		if ctx.Err() != nil {
			return ctxError(ctx)
		}
		if err := s.locked(ctx, sid, func(int64) error { return nil }); err != nil {
			return err // the session went on, or became private
		}
		if err := s.deps.Storage.PutBlobs(ctx, group); err != nil {
			return err
		}
		s.mu.Lock()
		s.older.spent.Bytes += bytes
		s.mu.Unlock()
		if saved += bytes; saved >= contract.SessionStepBytes {
			saved = 0
			if err := s.saveSpent(); err != nil {
				return err
			}
		}
	}
	return nil
}

// saveSpent writes the count of the day to the disk, so that a restart begins no new day.
func (s *Sync) saveSpent() error {
	s.work.Lock()
	defer s.work.Unlock()
	if !s.takeSpent() {
		return nil
	}
	return s.save()
}

// takeSpent puts the count of the day into the state. The caller holds work.
func (s *Sync) takeSpent() (changed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed = s.st.Spent != s.older.spent
	s.st.Spent = s.older.spent
	return changed
}
