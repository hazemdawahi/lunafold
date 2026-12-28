package agentstate

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

const (
	scopeResume = contract.UploadResume
	scopeFull   = contract.UploadFull
)

// syncLocalSession uploads what changed of a local session this device may write (resume set;
// lazy set too once the turn is idle), emits its events while the lease is held here, and sends
// local divergence to a conflict branch when another device holds the session. A typed session needs no lease: its text
// decides, and a reply that runs elsewhere (errElsewhere) puts nothing aside.
func (s *Sync) syncLocalSession(ctx context.Context, ls contract.LocalSession, scanFiles bool) error {
	sid := ls.SessionID
	r := s.session(sid)
	r.Cwd = ls.CwdAbs
	if err := s.noteOld(sid, ls.UpdatedAt, ls.CreatedAt); err != nil {
		return err
	}
	epoch, writer := s.writerEpoch(sid)
	if !writer && s.suspended(sid) {
		// modes.md §5.5 (CR-21): the local lines wait for welcome.leases or an ok renew. Confirmed,
		// they are uploaded as the holder's; lost, they become a conflict branch if they diverge.
		return nil
	}
	if _, held := s.leases.Held(sid); held && s.awaitsPreparation(sid, epoch) {
		return nil
	} else if !held && s.typed() && s.clock.Now().Sub(r.refusedAt) < contract.TerminalRestMs*time.Millisecond && s.remote[transcriptLP(sid)].Version == r.refusedOn {
		return errElsewhere
	}
	if writer && r.Fenced && r.FencedEpoch != epoch {
		r.Fenced = false // a newer lease than the one that was refused
	}
	if !writer || r.Fenced {
		return s.branchLocalChanges(ctx, sid, ls.TranscriptPath)
	}
	recent := s.clock.Now().Sub(time.UnixMilli(ls.UpdatedAt)) <= contract.SessionRecentDays*24*time.Hour
	if _, held := s.leases.Held(sid); !recent && (r.StateSync == contract.StateSyncMetadata || r.Filtered && !held) {
		if info, err := s.devLstat(ls.TranscriptPath); err == nil && info.Size() != r.Transcript.LocalSize && r.Transcript.LocalPath != "" && s.localAhead(sid) {
			r.StateSync = contract.StateSyncMetadata // its last words, from before a long sleep
		}
		return nil // older sessions go up in the background, or on demand (session.upload_request)
	}
	scope := ""
	if scanFiles && s.held() == nil {
		scope = scopeResume
		if ts, err := s.adapter.TurnState(ctx, sid); err == nil && ts == contract.TurnIdle {
			scope = scopeFull
		}
	}
	aside, err := s.uploadSession(ctx, sid, epoch, scope, 0, false)
	if err != nil && !(contract.IsNoRoom(err) && (epoch == 1 || s.goesOn(sid, epoch))) {
		return err
	}
	if aside {
		if err != nil {
			return err // the copy's own lines are stored nowhere yet
		}
		return s.takeStored(ctx, sid)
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

// errElsewhere: a reply of a typed session runs on another computer, and this copy goes on from the same version. It waits
// here until that one said more or rests.
var errElsewhere = contract.NewError(contract.CodeStaleEpoch, "agent state: a reply runs on another computer")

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
//
// A typed session never waits: the gate looks at the text of the copy itself (mayGoUp).
func (s *Sync) awaitsPreparation(sid string, epoch int64) bool {
	_, stored := s.remote[transcriptLP(sid)]
	return stored && !s.typed() && !s.goesOn(sid, epoch)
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
// session again (state.md §13.4). aside: this device's copy may not go up (mayGoUp), so nothing was sent.
func (s *Sync) uploadSession(ctx context.Context, sid string, epoch int64, scope string, lazyBudget int64,
	flush bool) (aside bool, err error) {
	defer func() {
		if !isOlder(ctx) && (scope != "" || aside || errors.Is(err, errPrivate)) {
			s.setUnsent(sid, false) // Behind says it now
		}
		switch r := s.session(sid); {
		case isOlder(ctx): // nobody waits for it
		case aside, errors.Is(err, errPrivate): // the session is what is stored, and this copy is none of it
			r.Behind = false
		case err != nil:
			r.Behind = !isStale(err) || s.typed() // nothing keeps a typed copy that was refused but this disk
		case scope != "": // without one only the transcript went
			r.Behind = false
		}
	}()
	for try := 1; ; try++ {
		aside, err = s.sendSession(ctx, sid, epoch, scope, lazyBudget, flush)
		if try == commitTries || !contract.IsCode(err, contract.CodeConflict) {
			return aside, err
		}
		// Another version came between the look and the commit: look again, never send without it.
		if perr := s.pull(ctx, true); perr != nil {
			return false, perr
		}
	}
}

// sendSession is one try of uploadSession.
func (s *Sync) sendSession(ctx context.Context, sid string, epoch int64, scope string, lazyBudget int64,
	flush bool) (aside bool, err error) {
	files, err := s.adapter.StateMap(ctx, sid)
	if err != nil {
		return false, err
	}
	r := s.session(sid)
	var puts []put
	branchable := map[string]*content{}
	for _, f := range files {
		if f.LogicalPath != transcriptLP(sid) {
			continue
		}
		if flush {
			err = s.flushMirror(ctx, sid, f.DevicePath)
		} else {
			_, err = s.updateMirror(sid, f.DevicePath)
		}
		if err == nil {
			err = s.maySend(ctx, f.LogicalPath)
		}
		if err != nil {
			return false, err
		}
		g, err := s.mayGoUp(ctx, sid, true)
		if err != nil {
			return false, err
		}
		if !g.ok {
			return true, s.putAside(ctx, sid, g)
		}
		if p := s.transcriptPut(sid, g, flush); p != nil {
			puts = append(puts, *p) // in the first commit: refused, it takes the others with it
			branchable[f.LogicalPath] = p.content
		}
	}
	var lazyBytes, lazyTotal int64
	for _, f := range files {
		if f.Class != contract.ClassSession || f.LogicalPath == transcriptLP(sid) || scope == "" {
			continue
		}
		if f.Set == contract.StateSetLazy {
			info, err := s.devLstat(f.DevicePath)
			if err != nil {
				continue // vanished files are retried next pass
			}
			lazyTotal += info.Size()
			if scope != scopeFull || (lazyBudget > 0 && lazyBytes+info.Size() > lazyBudget) {
				if info.Mode().IsRegular() && !sameStat(info, s.st.Files[f.LogicalPath], f.DevicePath) {
					s.oweLater(ctx, f)
				}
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
	if lazyTotal > contract.SessionLazyWarnBytes && !isOlder(ctx) {
		s.warn(contract.Warning{Code: contract.WarnSessionLarge, Message: "A session's state is large.",
			Details: map[string]any{"sessionId": sid, "bytes": lazyTotal}})
	}
	auto := true
	err = s.commit(ctx, puts, map[string]int64{sid: epoch}, &contract.CommitOptions{AutoParents: &auto}, "")
	if isStale(err) && s.typed() {
		r.refusedAt, r.refusedOn = s.clock.Now(), s.remote[transcriptLP(sid)].Version
		return false, err // a later pass looks again: the copy still goes on from what is stored, or it became another one
	}
	if isStale(err) && s.hasAgain(sid, epoch, err) {
		return false, err // the files go up under the new lease (PrepareSession or the next pass)
	}
	if isStale(err) {
		r.Fenced, r.FencedEpoch = true, epoch
		if perr := s.pull(ctx, true); perr != nil {
			return false, perr // the next pass puts the copy aside (branchLocalChanges)
		}
		if e, stored := s.remote[transcriptLP(sid)]; stored && branchable[transcriptLP(sid)] != nil {
			l, cerr := s.compare(ctx, sid, e)
			if cerr != nil {
				return false, cerr
			}
			if !l.spoken {
				delete(branchable, transcriptLP(sid))
			}
		}
		if berr := s.branch(ctx, sid, branchable); berr != nil {
			return false, berr
		}
		r.Branched = contract.ContentID(r.Transcript.Chunks)
		if merr := s.placeStored(ctx, sid); merr != nil {
			return false, merr
		}
		return false, err
	}
	if err != nil {
		return false, err
	}
	if epoch == 0 && !s.typed() {
		// Only the device whose registration created the session writes before its first lease
		// (modes.md §5.3 rule c): its copy is the basis under that lease too (awaitsPreparation).
		r.Registered = true
	}
	if scope == scopeFull && lazyBudget == 0 {
		r.StateSync = contract.StateSyncFull
	} else if scope != "" && r.StateSync != contract.StateSyncFull {
		r.StateSync = contract.StateSyncPartial
	}
	return false, nil
}

// transcriptPut is the put of the mirror over the version that g looked at (nil when both are equal). The router is asked
// for the chunks that the stored version does not name, with all for every one.
func (s *Sync) transcriptPut(sid string, g gate, all bool) *put {
	lp := transcriptLP(sid)
	r := s.session(sid)
	t := &r.Transcript
	if t.LogicalSize == 0 && len(t.Chunks) == 0 {
		if _, err := os.Stat(s.mirrorPath(sid)); err != nil {
			return nil
		}
	}
	if g.stored != nil && g.stored.ContentID == contract.ContentID(t.Chunks) {
		return nil
	}
	var based []contract.Chunk
	if g.stored != nil && !all {
		based = s.remote[lp].Chunks
	}
	mtime := s.clock.Now().UnixMilli()
	if info, err := s.devLstat(t.LocalPath); err == nil {
		mtime = info.ModTime().UnixMilli()
	}
	return &put{change: contract.PutFile(lp, &g.base, t.Chunks, contract.CRC32Hex(t.CRC), mtime, false),
		content: s.mirrorContent(sid), based: based, done: func(e *contract.Entry) {
			if e != nil {
				s.goesOnFrom(sid, e.Version, e.ContentID)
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
			nr := &fileRec{DevicePath: f.DevicePath, ContentID: cid, LocalSize: info.Size(), LocalMtime: mt, LocalCtime: lfsync.Ctime(info)}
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
		if s.filtered(f.LogicalPath) && s.hasKeyText([]byte(f.LogicalPath+"\n"+target)) {
			record("")(nil)
			return nil, 0, nil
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
	if m, ok := s.made[f.LogicalPath]; ok && m.size == info.Size() && m.mtime == mt {
		c = m.content
	} else {
		s.keepOutAround(context.Background())
		r := s.sessionOf(f.LogicalPath)
		if c, err = s.contentOf(context.Background(), f, info, r.Cwd, r.Filtered); err != nil {
			return nil, 0, err
		}
	}
	if c == nil { // it stays here, and is not read again until it changes
		record("")(nil)
		return nil, 0, nil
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
// terminal): what somebody said only in this copy goes to a conflict branch, once per content.
func (s *Sync) branchLocalChanges(ctx context.Context, sid, transcript string) error {
	if transcript == "" {
		return nil
	}
	r := s.session(sid)
	e, stored := s.remote[transcriptLP(sid)]
	if !stored {
		return nil // a new local session waits for its registration or lease
	}
	if _, err := s.updateMirror(sid, transcript); err != nil {
		return err
	}
	if err := s.maySend(ctx, e.Path); err != nil {
		return err
	}
	if r.Branched == contract.ContentID(r.Transcript.Chunks) {
		return nil
	}
	l, err := s.compare(ctx, sid, e)
	if err != nil {
		return err
	}
	return s.putAside(ctx, sid, gate{spoken: l.spoken})
}
