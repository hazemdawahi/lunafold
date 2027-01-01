package agentstate

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// The sessions of a computer that nobody waits for (state.md §13.3, D-877): a goroutine beside the loop brings those of
// the other computers here, then sends the older ones of this one (backfill.go). It holds the lock only to look, to put
// a file in its place and to commit, never while it reads, filters or waits for the network: a new message and a flush
// do not wait for it.

// olderState is what the goroutine and the others share. The first part is guarded by work, the second by mu.
type olderState struct {
	list    []contract.LocalSession // this computer's older sessions, the newest first, as the last pass listed them
	unsaved map[string]bool         // by session listed, as in materializeRecent
	stays   map[string]bool         // those of a kept folder: nothing comes for them
	apart   map[string]bool         // those whose copy on this disk is of a folder that is not linked: nothing is written over it
	skip    map[string]time.Time    // sessions whose step failed on this computer, and until when
	places  map[string]string       // session → "<spaceId>/<folder>", as the router says it; "" when it does not
	asked   time.Time               // when places was read
	folders map[string]string       // a session's cwd → the same, for one pass
	runs    bool                    // the goroutine runs, so the pass brings no sessions here
	away    bool                    // the agent's folder was missing in a pass (forgetWiped)
	full    bool                    // the disk has no room for more sessions
	came    bool                    // something came since a step found nothing left to come
	saved   time.Time               // when a step wrote the state to the disk
	unwrote bool                    // a step changed the state since
	noLazy  bool                    // the router has no room for one of the lazy sets that are left
	dayMax  int64
	cannot  []restore.Cannot // of the setup, as the last pass over it found

	last  time.Time          // when something else went up last
	end   context.CancelFunc // ends the step that runs
	spent spentDay
	waits *contract.SyncWaiting // older sessions for which the router has no room
	up    int64                 // the others that still go up, each as one file (D-680)
	down  int64                 // the stored sessions that still come, counted alike
	back  Back
	told  time.Time
}

type olderKey struct{}

// isOlder reports whether ctx is of a step for older sessions.
func isOlder(ctx context.Context) bool { return ctx.Value(olderKey{}) != nil }

// goFirst says that something goes up which cannot wait for the older sessions: their step ends.
func (s *Sync) goFirst(ctx context.Context) {
	if isOlder(ctx) {
		return
	}
	s.mu.Lock()
	s.older.last = s.clock.Now()
	end := s.older.end
	s.mu.Unlock()
	if end != nil {
		end()
	}
}

// lockOlder takes work for a step. It stands in line, as lockCtx does not: passes that follow one another without a pause
// would keep a step out for as long as they do.
func (s *Sync) lockOlder(ctx context.Context) error {
	s.work.Lock()
	if ctx.Err() != nil {
		s.work.Unlock()
		return ctxError(ctx)
	}
	return nil
}

// olderLoop runs steps until ctx ends: at once after one that did something, else with each tick.
func (s *Sync) olderLoop(ctx context.Context) {
	t := s.clock.NewTicker(s.debounce)
	defer t.Stop()
	wait, next := s.debounce, time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
		if s.clock.Now().Before(next) {
			continue
		}
		for ctx.Err() == nil {
			more, err := s.Older(ctx)
			if err != nil {
				wait = min(2*wait, contract.SessionStepRetryMaxMs*time.Millisecond)
				next = s.clock.Now().Add(wait)
				s.logf().Info("older sessions wait", "namespace", s.ns, "code", string(contract.CodeOf(err)), "err", err)
				break
			}
			wait = s.debounce
			if !more {
				break
			}
		}
	}
}

// Older is one step for the sessions that nobody waits for: a part of one comes, or, when none is left to come, a part of
// one goes up. more: it did something, so another step may follow at once.
func (s *Sync) Older(ctx context.Context) (more bool, err error) {
	if s.deps.Role != contract.DeviceLaptop || s.tok == nil || !s.heard() {
		return false, nil
	}
	step, end := context.WithCancel(context.WithValue(ctx, olderKey{}, true))
	defer end()
	if more, err = s.bring(step); !more && err == nil {
		s.mu.Lock()
		s.older.end = end
		s.mu.Unlock()
		more, err = s.backfill(step)
		s.mu.Lock()
		s.older.end = nil
		s.mu.Unlock()
	}
	if step.Err() != nil && ctx.Err() == nil {
		more, err = false, nil // something else goes first
	}
	if !more {
		s.work.Lock()
		defer s.work.Unlock()
		if s.older.unwrote {
			s.older.unwrote = false
			err = errors.Join(err, s.save())
		}
	}
	return more, err
}

// saveStep writes the state to the disk, but at most once a second: it is as long as there are sessions, and a step whose
// record is lost is only compared again. The caller holds work.
func (s *Sync) saveStep() error {
	now := s.clock.Now()
	if s.older.unwrote = now.Sub(s.older.saved) < time.Second; s.older.unwrote {
		return nil
	}
	s.older.saved = now
	return s.save()
}

// piece is one download of bring: the conversation of a session, or some of its other files.
type piece struct {
	sid   string
	files []contract.Entry
	whole bool // files is the transcript
}

// bring fetches the next part of a session that is to come and puts it in its place.
func (s *Sync) bring(ctx context.Context) (did bool, err error) {
	if err := s.askPlaces(ctx); err != nil {
		return false, err
	}
	if err := s.lockOlder(ctx); err != nil {
		return false, err
	}
	p, err := s.nextPiece(ctx)
	if p == nil {
		s.tellBack(ctx, s.older.came)
		s.older.came = false
	}
	have := map[string]bool{}
	s.work.Unlock()
	if p == nil || err != nil {
		return false, err
	}
	var chunks []contract.Chunk
	var bytes int64
	for _, e := range p.files {
		for _, c := range e.Chunks {
			if !have[c.SHA256] {
				have[c.SHA256] = true
				chunks, bytes = append(chunks, c), bytes+c.Size
			}
		}
	}
	if p.whole {
		bytes *= 2 // the conversation and its mirror
	}
	if free, whole, derr := diskRoom(s.tok.Profile().Home); derr == nil {
		full := free-bytes < contract.DiskReserve(whole)
		if err := s.lockOlder(ctx); err != nil {
			return false, err
		}
		s.older.full = full
		s.work.Unlock()
		if full {
			return false, nil
		}
	}
	got, err := s.fetch(ctx, chunks)
	if err != nil {
		return false, err
	}
	if err := s.lockOlder(ctx); err != nil {
		return false, err
	}
	defer s.work.Unlock()
	for _, e := range p.files {
		if now, ok := s.remote[e.Path]; !ok || now.ContentID != e.ContentID {
			return true, nil // another version came meanwhile: the next step looks again
		}
	}
	if p.files = s.mayPlace(ctx, p.sid, p.files); len(p.files) == 0 {
		return true, nil
	}
	s.pre = got
	if p.whole {
		if err = s.placeTranscript(ctx, p.sid); err == nil && s.older.unsaved != nil {
			s.older.unsaved[p.sid] = false // its other files need no pass between
		}
	} else {
		err = s.placeFiles(ctx, s.session(p.sid).Cwd, p.files)
	}
	s.pre, s.preErr = nil, nil
	if err != nil && ctx.Err() == nil {
		// It is of this session or of this disk, so the others go on.
		s.leaveAlone(p.sid)
		s.logf().Warn("a session does not come", "sessionId", p.sid, "code", string(contract.CodeOf(err)), "err", err)
		err = nil
	}
	serr := s.saveStep()
	s.older.came = true
	s.tellBack(ctx, false)
	return true, errors.Join(err, serr)
}

// fetch reads chunks without the lock: small ones in groups, the others with a request each.
func (s *Sync) fetch(ctx context.Context, chunks []contract.Chunk) (map[string][]byte, error) {
	got, failed := readChunks(ctx, s.deps.Storage, chunks, s.conc)
	for _, err := range failed {
		return nil, err
	}
	return got, nil
}

// leaveAlone keeps the steps off sid for a while.
func (s *Sync) leaveAlone(sid string) {
	if s.older.skip == nil {
		s.older.skip = map[string]time.Time{}
	}
	s.older.skip[sid] = s.clock.Now().Add(contract.SessionStepSkipMs * time.Millisecond)
}

func (s *Sync) leftAlone(sid string) bool { return s.clock.Now().Before(s.older.skip[sid]) }

// mayPlace are the files of list, all of session sid, that may be written here now. While somebody works with the session,
// or this computer's own copy has something that is stored nowhere (materializeRecent) or was never compared with what is
// stored, those are the lazy ones that are not on this disk.
func (s *Sync) mayPlace(ctx context.Context, sid string, list []contract.Entry) []contract.Entry {
	if len(list) == 0 {
		return nil
	}
	unsaved, listed := s.older.unsaved[sid]
	_, held := s.leases.Held(sid)
	open, _ := s.openLocally(sid)
	known := listed && s.session(sid).Transcript.LocalPath != ""
	if !unsaved && !held && !open && !s.localAhead(sid) && (known || !s.transcriptHere(ctx, sid)) {
		return list
	}
	placer, cwd := s.adapter.(Placer), s.session(sid).Cwd
	return slices.DeleteFunc(slices.Clone(list), func(e contract.Entry) bool {
		dp, ok := placer.SessionDevicePath(sid, cwd, strings.TrimPrefix(e.Path, "sessions/"+sid+"/"))
		if !lazyPath(e.Path) || cwd == "" || !ok {
			return true
		}
		_, err := s.devLstat(dp)
		return !errors.Is(err, fs.ErrNotExist)
	})
}

// nextPiece is what comes next, in the order of state.md §13.8: the newest session, its project, then all the others, and
// their lazy sets last. Of these the sessions that are open here come first.
func (s *Sync) nextPiece(ctx context.Context) (*piece, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if _, ok := s.adapter.(Placer); !ok || !s.indexed {
		return nil, nil
	}
	pieces := restore.Order(s.comes(ctx))
	slices.SortStableFunc(pieces, func(a, b restore.Piece) int {
		first := func(p restore.Piece) int {
			if _, held := s.leases.Held(p.Session); p.Rest && held {
				return 0
			}
			return 1
		}
		if a.Rest && b.Rest {
			return cmp.Compare(first(a), first(b))
		}
		return 0
	})
	for _, p := range pieces {
		sid := p.Session
		if s.leftAlone(sid) {
			continue
		}
		te := s.remote[transcriptLP(sid)]
		if r := s.st.Sessions[sid]; !p.Rest && (r == nil || r.Transcript.RemoteCID != te.ContentID) {
			if files := s.mayPlace(ctx, sid, []contract.Entry{te}); len(files) > 0 {
				return &piece{sid: sid, files: files, whole: true}, nil
			}
			continue
		}
		var files []contract.Entry
		var bytes int64
		for _, e := range s.mayPlace(ctx, sid, s.filesOf(sid, func(lp string) bool { return lazyPath(lp) == p.Rest && !s.has(lp) })) {
			if len(files) > 0 && bytes+e.Size > contract.SessionStepBytes {
				break
			}
			files, bytes = append(files, e), bytes+e.Size
		}
		if len(files) > 0 {
			return &piece{sid: sid, files: files}, nil
		}
	}
	return nil, nil
}

// has reports whether this device took the stored version of the session file lp.
func (s *Sync) has(lp string) bool {
	rec := s.st.Files[lp]
	return rec != nil && rec.ContentID == s.remote[lp].ContentID
}

// comes are the stored sessions that this computer takes by itself, with what is missing of each. It leaves out one that
// its agent would delete at once, and one that the agent or the owner deleted here: they come when somebody opens them.
func (s *Sync) comes(ctx context.Context) []restore.Session {
	by := map[string]*restore.Session{}
	for lp, e := range s.remote {
		sid, _, ok := strings.Cut(strings.TrimPrefix(lp, "sessions/"), "/")
		if !ok || !strings.HasPrefix(lp, "sessions/") || !isContent(e) {
			continue
		}
		b := by[sid]
		if b == nil {
			b = &restore.Session{ID: sid, Here: true}
			by[sid] = b
		}
		switch {
		case lp == transcriptLP(sid):
			b.Active = time.UnixMilli(e.MtimeMs)
			if r := s.st.Sessions[sid]; r == nil || r.Transcript.RemoteCID != e.ContentID {
				b.Here, b.Left = false, b.Left+e.Size
			}
		case s.has(lp):
		case lazyPath(lp):
			b.LeftRest += max(e.Size, 1) // an empty file is one too
		default:
			b.Here, b.Left = false, b.Left+e.Size
		}
	}
	keeps, now, look := s.keepsFor(ctx), s.clock.Now(), foldersOf(s.tok.Profile())
	out := make([]restore.Session, 0, len(by))
	for _, sid := range slices.Sorted(maps.Keys(by)) {
		b := by[sid]
		if b.Active.IsZero() || s.keptAway(look, sid) || !b.Here && keeps > 0 && now.Sub(b.Active) >= keeps || (!b.Here || b.LeftRest > 0) && s.sweptHere(ctx, sid, b.Active) ||
			b.Here && s.gonePast(ctx, sid) {
			continue
		}
		b.Project = s.placeOf(sid)
		out = append(out, *b)
	}
	return out
}

// keptAway reports whether the stored session sid is of a kept folder: it is left out before anything of it is fetched.
func (s *Sync) keptAway(look *folders, sid string) bool {
	if look.p.Kept == nil {
		return false
	}
	if s.older.stays[sid] {
		return true
	}
	if r := s.st.Sessions[sid]; r != nil && r.Cwd != "" && look.of(r.Cwd).state == contract.KeepKept {
		return true
	}
	space, rel, ok := strings.Cut(s.older.places[sid], "/")
	return ok && look.p.Spaces[space] != "" && look.state(space, rel) == contract.KeepKept
}

// sweptHere reports whether sid was on this disk and its transcript is gone, while nobody went on with it lately.
func (s *Sync) sweptHere(ctx context.Context, sid string, active time.Time) bool {
	r := s.st.Sessions[sid]
	if r == nil || r.Transcript.LocalPath == "" || !s.old(active.UnixMilli(), 0) {
		return false
	}
	_, err := s.devLstat(r.Transcript.LocalPath)
	return err != nil && !s.transcriptHere(ctx, sid)
}

// gonePast reports whether sid was on this disk, as its record says, and the last pass did not find it any more. Only then is
// the disk asked: there are thousands of them.
func (s *Sync) gonePast(ctx context.Context, sid string) bool {
	r := s.st.Sessions[sid]
	_, listed := s.older.unsaved[sid]
	return s.older.unsaved != nil && !listed && r != nil && r.Transcript.LocalPath != "" && !s.transcriptHere(ctx, sid)
}

// forgetWiped forgets what this computer had of its sessions when the agent's whole folder was emptied or made again: nobody
// deleted one of them, so each comes back. How one goes up stays known (Filtered).
func (s *Sync) forgetWiped() {
	if s.deps.Role != contract.DeviceLaptop {
		return
	}
	if _, err := s.configDir(); err != nil {
		s.older.away = s.older.away || errors.Is(err, fs.ErrNotExist)
		return
	}
	if s.st.ConfigDir != "" && s.wiped() {
		if err := s.evict(); err != nil { // now: the conversations that come back are no sign of the old folder
			s.logf().Warn("what an emptied folder had is not noted yet", "namespace", s.ns, "err", err)
		}
	} else if !s.older.away {
		return
	}
	s.older.away = false
	left := func(dp string) bool {
		_, err := s.devLstat(dp)
		return !errors.Is(err, fs.ErrNotExist)
	}
	for _, r := range s.st.Sessions {
		if r.Transcript.LocalPath != "" && !left(r.Transcript.LocalPath) {
			r.Transcript, r.Tail, r.TailEpoch = transcriptRec{}, contract.TailCheckpoint{}, 0
		}
	}
	maps.DeleteFunc(s.st.Files, func(lp string, rec *fileRec) bool {
		return strings.HasPrefix(lp, "sessions/") && rec.DevicePath != "" && !left(rec.DevicePath)
	})
}

// placeOf is "<spaceId>/<folder>" of the session's cwd; "" while nobody knows it.
func (s *Sync) placeOf(sid string) string {
	if p := s.older.places[sid]; p != "" {
		return p
	}
	if r := s.st.Sessions[sid]; r != nil && r.Cwd != "" {
		p, ok := s.older.folders[r.Cwd]
		if !ok {
			if id, rel, in := LinkedOf(s.tok.Profile().Spaces, r.Cwd); in {
				p = id + "/" + rel
			}
			if s.older.folders == nil {
				s.older.folders = map[string]string{}
			}
			s.older.folders[r.Cwd] = p
		}
		return p
	}
	return ""
}

// sessionLister is a storage client that can ask the router for its sessions: the index does not say where one was at work.
type sessionLister interface {
	ListSessions(ctx context.Context) ([]contract.SessionSummary, error)
}

// askPlaces reads where the stored sessions were at work, when one is to come of which nobody knows it.
func (s *Sync) askPlaces(ctx context.Context) error {
	l, ok := s.deps.Storage.(sessionLister)
	if !ok {
		return nil
	}
	if err := s.lockOlder(ctx); err != nil {
		return err
	}
	ask := s.wantsPlaces()
	s.work.Unlock()
	if !ask {
		return nil
	}
	list, err := l.ListSessions(ctx)
	if err != nil {
		return err
	}
	if err := s.lockOlder(ctx); err != nil {
		return err
	}
	defer s.work.Unlock()
	s.tookPlaces(list)
	return nil
}

// wantsPlaces reports whether to ask the router for them now, at most once a minute. The caller holds work.
func (s *Sync) wantsPlaces() (ask bool) {
	if s.adapter != nil && s.tok != nil && s.indexed && (s.older.asked.IsZero() || s.clock.Now().Sub(s.older.asked) >= time.Minute) {
		for lp := range s.remote {
			sid, rest, _ := strings.Cut(strings.TrimPrefix(lp, "sessions/"), "/")
			_, asked := s.older.places[sid]
			ask = ask || strings.HasPrefix(lp, "sessions/") && rest == "transcript.jsonl" && !asked && s.placeOf(sid) == ""
		}
	}
	if ask {
		s.older.asked = s.clock.Now()
	}
	return ask
}

// tookPlaces takes the answer. The caller holds work.
func (s *Sync) tookPlaces(list []contract.SessionSummary) {
	s.older.places = make(map[string]string, len(list))
	for lp := range s.remote {
		if sid, _, ok := strings.Cut(strings.TrimPrefix(lp, "sessions/"), "/"); ok && strings.HasPrefix(lp, "sessions/") {
			s.older.places[sid] = "" // unless the list has it: it leaves out what the owner archived
		}
	}
	for _, x := range list {
		s.older.places[x.SessionID] = x.SpaceID + "/" + x.Cwd
	}
}
