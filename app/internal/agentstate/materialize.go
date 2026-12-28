package agentstate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Materialization (state.md §13.3, §15.4): stored session state is written to this device with a
// temp file and rename (files 0600, dirs 0700), only while no local process has the session open,
// keeping exactly one <sid>.jsonl.

// tokenizedPath reports whether a logical path is stored tokenized (state.md §13.2).
func tokenizedPath(lp string) bool {
	switch {
	case strings.HasPrefix(lp, "sessions/"):
		parts := strings.SplitN(lp, "/", 3)
		if len(parts) < 3 {
			return false
		}
		rest := parts[2]
		switch {
		case rest == "transcript.jsonl":
			return true
		case strings.HasPrefix(rest, "dir/subagents/"):
			return strings.HasSuffix(rest, ".jsonl") || strings.HasSuffix(rest, ".meta.json")
		case strings.HasPrefix(rest, "dir/workflows/"):
			return strings.HasSuffix(rest, ".json")
		}
		return false
	case lp == "config/settings.json", lp == "config/claude.json", lp == "config/plugins/installed_plugins.json",
		lp == "config/plugins/known_marketplaces.json", lp == "history/history.jsonl":
		return true
	}
	return false
}

func (s *Sync) openLocally(sid string) (bool, []int) {
	if oc, ok := s.adapter.(OpenChecker); ok {
		return oc.SessionOpen(sid)
	}
	return false, nil
}

func openErr(sid string, pids []int) error {
	return contract.Errorf(contract.CodeOpenInTerminal, "session %s is open in a local process", sid).WithDetails(
		map[string]any{"sessionId": sid, "pids": pids, "pausedReason": string(contract.PausedOpenInStaleTerminal)})
}

// errAhead refuses to replace a transcript that has lines nobody looked at yet: the next look takes them.
var errAhead = contract.NewError(contract.CodeInvalidState, "agent state: the transcript here has new lines")

// lazyPath reports whether the session file lp is of the lazy set (state.md §13.2): a session goes on without it.
func lazyPath(lp string) bool {
	parts := strings.SplitN(lp, "/", 5)
	if len(parts) < 4 || parts[0] != "sessions" {
		return false
	}
	switch parts[2] {
	case "uploads", "scratchpad":
		return true
	case "dir":
		return parts[3] == "subagents" || parts[3] == "workflows"
	}
	return false
}

// materializeSession writes the stored state of sid here. On a computer the lazy set comes later (older.go).
func (s *Sync) materializeSession(ctx context.Context, sid string) error {
	if err := s.placeTranscript(ctx, sid); err != nil {
		return err
	}
	return s.placeFiles(ctx, s.session(sid).Cwd, s.filesOf(sid, func(lp string) bool {
		return s.deps.Role != contract.DeviceLaptop || !lazyPath(lp)
	}))
}

// placeTranscript writes the stored conversation of sid here.
func (s *Sync) placeTranscript(ctx context.Context, sid string) error {
	if open, pids := s.openLocally(sid); open {
		return openErr(sid, pids)
	}
	placer, ok := s.adapter.(Placer)
	if !ok {
		return contract.NewError(contract.CodeNotSupported, "agent state: the adapter cannot place files")
	}
	lp := transcriptLP(sid)
	te, ok := s.remote[lp]
	if !ok {
		return contract.Errorf(contract.CodeNotFound, "no stored transcript for session %s", sid)
	}
	// One that cannot be here is not downloaded again in every pass, while it and the folders stay as they are.
	about := fmt.Sprint(te.ContentID, s.tok.Profile().Spaces)
	if no := s.refused[sid]; no.about == about {
		return no.err
	}
	refuse := func(err error) error {
		note(&s.refused, sid, noPlace{about, err})
		s.dropKept(sid, nil)
		return err
	}
	logical, err := s.downloadReusing(ctx, te, s.mirrorPath(sid), s.session(sid).Transcript.Chunks)
	if err != nil {
		return err
	}
	if lines, open := takeable(logical); open {
		// A device from before D-409 stored half a compaction. The holder's agent starts from the
		// conversation before it, and the holder's next upload replaces what is stored. Any other device
		// takes what is stored as it is: with less, its copy would count as changed here.
		if _, held := s.leases.Held(sid); held {
			logical = lines
		}
	}
	s.addFolder(s.tok.DetokenizeString(placer.TranscriptCwd(logical))) // the text is written as it is read again here
	device, err := s.deviceText(sid, logical)
	if err != nil {
		return err
	}
	cwd := placer.TranscriptCwd(device)
	at := foldersOf(s.tok.Profile()).of(cwd)
	if at.state == contract.KeepKept {
		s.session(sid).Cwd = cwd // from now on it is left out before the download (comes)
		return errPrivate
	}
	if !at.linked {
		return refuse(contract.Errorf(contract.CodeInvalidState, "session %s: its cwd %q is not in a space on this device", sid, cwd))
	}
	target, ok := placer.SessionDevicePath(sid, cwd, "transcript.jsonl")
	if !ok {
		return refuse(contract.Errorf(contract.CodeInvalidState, "session %s: no transcript path for cwd %q", sid, cwd))
	}
	if c, ok := s.adapter.(contract.TranscriptChecker); ok {
		// The router takes no conversation from a server while sessions are typed (§13.4). With sessions of our own nobody says
		// here who wrote it, so it is taken as one's.
		if err := c.CheckTranscript(sid, device, !s.typed()); err != nil {
			return refuse(err)
		}
	}
	// The download took its time: a terminal can have the session open again, or have written its last lines and closed.
	if open, pids := s.openLocally(sid); open {
		return openErr(sid, pids)
	}
	r := s.session(sid)
	copied, err := s.copyHere(ctx, sid)
	if err != nil {
		return err
	}
	if copied != nil {
		if err := s.keepCut(ctx, sid, copied); err != nil {
			return err
		}
	}
	own, err := s.ownWords(ctx, sid, te, logical, copied)
	if err != nil {
		return err
	}
	wrote := false
	write := func() error {
		if err := s.sameCopy(sid, target, copied); err != nil {
			return err
		}
		if own != nil {
			made, err := s.splitOff(ctx, sid, r.Transcript.LocalPath, copied, own)
			if err != nil {
				return err
			}
			if !made {
				return errNoSplit
			}
			s.clearSessionWarn(contract.WarnConflictBranch, sid)
			if _, wait := s.adapter.(contract.SessionGuard); !wait { // else no program opens it meanwhile, and the answer needs that lock
				if open, pids := s.openLocally(sid); open { // making the second session took its time too
					return openErr(sid, pids)
				}
			}
			if err := s.sameCopy(sid, target, copied); err != nil {
				return err
			}
		}
		if err := s.displaceCopies(sid, target); err != nil {
			return err
		}
		if err := s.writeTranscript(sid, target, device, s.transcriptTime(ctx, te)); err != nil {
			return materializeErr(target, err)
		}
		wrote = true
		return nil
	}
	if err = s.whileClosed(sid, write); errors.Is(err, errNoSplit) {
		// It stays one session: the words of this copy go to conflicts/ before the copy does.
		if cid := contract.ContentID(r.Transcript.Chunks); r.Branched != cid {
			if err := s.branch(ctx, sid, map[string]*content{lp: s.mirrorContent(sid)}); err != nil {
				return err
			}
			r.Branched = cid
		}
		own = nil
		err = s.whileClosed(sid, write)
	}
	if err != nil || !wrote {
		return err
	}
	if err := s.setMirror(sid, logical); err != nil {
		return contract.Errorf(contract.CodeInternal, "mirror: %v", err)
	}
	t := &r.Transcript
	t.LocalPath, t.LocalSize, t.LocalTailHash = target, int64(len(device)), bytesTailHash(device)
	s.backOnTrack(sid)
	s.goesOnFrom(sid, te.Version, te.ContentID)
	r.Branched = contract.ContentID(t.Chunks)
	r.Cwd = cwd
	if info, err := s.devLstat(target); err == nil {
		r.LookSize, r.LookTime = info.Size(), info.ModTime().UnixNano()
	}
	return nil
}

// noPlace is why a stored conversation cannot be put here, and what that was about.
type noPlace struct {
	about string
	err   error
}

// errNoSplit: the copy cannot become a session of its own.
var errNoSplit = errors.New("the copy cannot become a session of its own")

// whileClosed runs write under the lock that every program of the agent takes before it opens the session, when the
// agent has one (contract.SessionGuard). It says open_in_terminal also when nobody can tell in time.
func (s *Sync) whileClosed(sid string, write func() error) error {
	g, ok := s.adapter.(contract.SessionGuard)
	if !ok {
		return write()
	}
	ran := false
	err := g.WhileClosed(sid, func() error {
		ran = true
		return write()
	})
	if err != nil && !ran {
		return openErr(sid, nil)
	}
	return err
}

// copyHere reads the transcript of sid that the stored one is to replace, nil when there is none. Every line of it is in
// the mirror, but for an open compaction, or it says errAhead.
func (s *Sync) copyHere(ctx context.Context, sid string) ([]byte, error) {
	p := s.session(sid).Transcript.LocalPath
	if p == "" {
		if s.typed() && s.transcriptHere(ctx, sid) {
			return nil, errAhead // nobody has looked at it yet
		}
		return nil, nil
	}
	data, err := s.devReadFile(p)
	if s.localAhead(sid) { // asked after the read, so that no line comes between
		return nil, errAhead
	}
	if err != nil {
		return nil, nil
	}
	return data, nil
}

// sameCopy says errAhead when the transcript here is another one than copied, right before it is replaced: what a program
// wrote since then is in no mirror.
func (s *Sync) sameCopy(sid, target string, copied []byte) error {
	p := s.session(sid).Transcript.LocalPath
	if p == "" {
		if !s.typed() {
			return nil
		}
		p = target
	}
	now, err := s.devReadFile(p)
	if err == nil && !bytes.Equal(now, copied) || err != nil && copied != nil {
		return errAhead
	}
	return nil
}

// ownWords are the lines of copied that only this copy has, when somebody said something in them; nil: nobody did, or the
// session is not typed, and its copy went to conflicts/ when it was put aside. A copy that is to go up is not replaced.
func (s *Sync) ownWords(ctx context.Context, sid string, stored contract.Entry, text, copied []byte) ([]byte, error) {
	if !s.typed() || copied == nil {
		return nil, nil
	}
	l, err := s.compareText(ctx, sid, stored, text)
	if err != nil {
		return nil, err
	}
	switch {
	case l.goesUp():
		return nil, errAhead
	case !l.spoken:
		return nil, nil
	}
	return linesAt(copied, l.at), nil
}

// deviceText is the stored conversation logical as it stands on this device. Where the own copy has what was taken out of
// it before it went up, that copy stays as it is and gets what came since. The thinking in that was signed for the text
// with the placeholders, so it goes.
func (s *Sync) deviceText(sid string, logical []byte) ([]byte, error) {
	lp, r := transcriptLP(sid), s.session(sid)
	if r.Filtered && r.Transcript.LocalPath != "" {
		sent, err := os.ReadFile(s.mirrorPath(sid))
		own, oerr := s.devReadFile(r.Transcript.LocalPath)
		if size := r.Transcript.LocalSize; err == nil && oerr == nil && len(sent) > 0 && bytes.HasPrefix(logical, sent) &&
			int64(len(own)) >= size && bytesTailHash(own[:size]) == r.Transcript.LocalTailHash {
			more, err := s.tok.DetokenizeFile(lp, logical[len(sent):])
			if err != nil {
				return nil, err
			}
			out := own[:size:size]
			for line := range bytes.Lines(more) {
				if r.Cut {
					line = withoutThinking(line)
				}
				out = append(out, line...)
			}
			return out, nil
		}
	}
	return s.tok.DetokenizeFile(lp, logical)
}

// transcriptTime is the time that the conversation e gets here (ms), its last activity; 0: now, since this device's agent
// would delete it by that one (state.md §13.3).
func (s *Sync) transcriptTime(ctx context.Context, e contract.Entry) int64 {
	if s.swept(ctx, e.MtimeMs) {
		return 0
	}
	return e.MtimeMs
}

// swept reports whether this device's agent deletes a conversation whose last activity was at ms.
func (s *Sync) swept(ctx context.Context, ms int64) bool {
	keeps := s.keepsFor(ctx)
	return keeps > 0 && s.clock.Now().Sub(time.UnixMilli(ms)) >= keeps
}

// keepsFor is the age at which this device's agent deletes a conversation; 0: never. While nobody can tell, it is that up
// to which every device takes one.
func (s *Sync) keepsFor(ctx context.Context) time.Duration {
	sw, ok := s.adapter.(contract.SessionSweeper)
	if !ok {
		return 0
	}
	keeps, err := sw.KeepsFor(ctx)
	if err != nil {
		return contract.SessionRecentDays * 24 * time.Hour
	}
	return keeps
}

// filesOf are the stored files of sid without its transcript, those that want wants.
func (s *Sync) filesOf(sid string, want func(lp string) bool) []contract.Entry {
	prefix, lp := "sessions/"+sid+"/", transcriptLP(sid)
	var files []contract.Entry
	for _, p := range sortedRemote(s.remote, func(p string) bool { return strings.HasPrefix(p, prefix) && p != lp && want(p) }) {
		if e := s.remote[p]; e.Kind == contract.EntryFile || e.Kind == contract.EntrySymlink {
			files = append(files, e)
		}
	}
	return files
}

// placeFiles writes list, files of a session whose folder is cwd.
func (s *Sync) placeFiles(ctx context.Context, cwd string, list []contract.Entry) error {
	placer, ok := s.adapter.(Placer)
	if !ok {
		return contract.NewError(contract.CodeNotSupported, "agent state: the adapter cannot place files")
	}
	var files []contract.Entry
	var dps []string
	for _, e := range list {
		sid, rest, _ := strings.Cut(strings.TrimPrefix(e.Path, "sessions/"), "/")
		if dp, ok := placer.SessionDevicePath(sid, cwd, rest); ok {
			files, dps = append(files, e), append(dps, dp)
		}
	}
	// the small files (tool results, file history) come in groups (state.md §13.6)
	current := make([]bool, len(files))
	return s.withBlobs(ctx, files, func(i int) bool {
		current[i] = s.fileCurrent(files[i], dps[i])
		return !current[i]
	}, func(i int) error {
		if current[i] {
			return nil
		}
		return s.materializeFile(ctx, files[i], dps[i])
	})
}

// writeTranscript appends only the new lines when the local file is the previously materialized
// content (state.md §15.4), else replaces it through a temp file and a rename. The file appended
// to is opened without following symlinks and has no other hard links (§5.4). It notes when it wrote (PlacedAt).
func (s *Sync) writeTranscript(sid, target string, device []byte, mtimeMs int64) error {
	t := s.session(sid).Transcript
	if t.LocalPath == target && t.LocalSize > 0 && int64(len(device)) > t.LocalSize {
		if f, err := s.devOpenRW(target); err == nil {
			st, serr := f.Stat()
			h, herr := tailHash(f, t.LocalSize)
			same := serr == nil && herr == nil && st.Size() == t.LocalSize && h == t.LocalTailHash &&
				bytesTailHash(device[:t.LocalSize]) == t.LocalTailHash
			if same {
				at, err := s.appendWhole(f, t.LocalSize, device[t.LocalSize:], mtimeMs)
				if cerr := f.Close(); err == nil {
					err = cerr
				}
				return s.notePlaced(sid, at, err)
			}
			f.Close()
		}
	}
	if cur, err := s.devReadFile(target); err == nil && bytes.Equal(cur, device) {
		return nil
	}
	err := s.devWriteAt(target, device, false, mtimeMs)
	return s.notePlaced(sid, s.clock.Now(), err)
}

// notePlaced notes when the stored conversation of sid was written here, unless err says that it was not (PlacedAt).
func (s *Sync) notePlaced(sid string, at time.Time, err error) error {
	if err == nil {
		s.mu.Lock()
		note(&s.placed, sid, at)
		s.mu.Unlock()
	}
	return err
}

// appendWhole writes more behind the first size bytes of f, which are all of it, and gives f the time mtimeMs (0: now). When
// that fails, as on a full disk, f is as it was: no agent reads half a line, and it writes its next one behind that. at is
// when more could be read: a busy disk can take a second longer until it has it safe.
func (s *Sync) appendWhole(f *os.File, size int64, more []byte, mtimeMs int64) (at time.Time, err error) {
	_, err = f.WriteAt(more, size)
	at = s.clock.Now()
	if err == nil && mtimeMs > 0 {
		err = lfsync.SetMtime(f, time.UnixMilli(mtimeMs))
	}
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		return at, nil
	}
	behind, rerr := io.ReadAll(io.NewSectionReader(f, size, int64(len(more))+1))
	if rerr == nil && bytes.HasPrefix(more, behind) { // else a program wrote behind it meanwhile
		err = errors.Join(err, f.Truncate(size))
	}
	return at, err
}

// displaceCopies moves every other <sid>.jsonl to <StateDir>/displaced/ (exactly one copy stays).
func (s *Sync) displaceCopies(sid, keep string) error {
	tc, ok := s.adapter.(TranscriptCopier)
	if !ok {
		return nil
	}
	copies, err := tc.TranscriptCopies(sid)
	if err != nil {
		return err
	}
	for _, p := range copies {
		if p == keep {
			continue
		}
		dir := s.displacedDir()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return contract.Errorf(contract.CodeInternal, "displace: %v", err)
		}
		name := sid + "-" + s.clock.Now().UTC().Format("20060102T150405Z") + "-" + filepath.Base(filepath.Dir(p)) + ".jsonl"
		if err := s.devMoveOut(p, filepath.Join(dir, name)); err != nil {
			return contract.Errorf(contract.CodeInternal, "displace %s: %v", p, err)
		}
	}
	return nil
}

// fileCurrent: the local copy at dp is the recorded materialization of e, untouched since.
func (s *Sync) fileCurrent(e contract.Entry, dp string) bool {
	rec := s.st.Files[e.Path]
	if rec == nil || rec.ContentID != e.ContentID || rec.DevicePath != dp || rec.Exec != e.Exec && inConfigTree(e.Path) {
		return false
	}
	info, err := s.devLstat(dp)
	return err == nil && info.Size() == rec.LocalSize && info.ModTime().UnixNano() == rec.LocalMtime
}

// materializeFile writes one stored file or symlink at dp unless the local copy already has it. A local
// copy that goes on where the stored one ends stays as it is: what this device added is stored nowhere, as
// when a program held the file while the session left (D-424).
func (s *Sync) materializeFile(ctx context.Context, e contract.Entry, dp string) error {
	if s.fileCurrent(e, dp) {
		return nil
	}
	data, err := s.download(ctx, e)
	if err != nil {
		return err
	}
	if e.Kind == contract.EntrySymlink {
		target, session := s.tok.DetokenizeString(string(data)), strings.HasPrefix(e.Path, "sessions/")
		if s.deps.Role == contract.DeviceLaptop && session && !staysInside(e.Path, dp, target) {
			// A server can write a session: through a link the agent here would write to any file of the owner.
			s.logf().Warn("a link of a session leads out of its folder and is left out", "path", e.Path)
			s.st.Files[e.Path] = &fileRec{DevicePath: dp, Version: e.Version, ContentID: e.ContentID}
			return nil
		}
		switch err := s.devSymlink(dp, target); {
		case lfsync.NoLink(err) && session:
			s.logf().Warn("this PC cannot make a link of a session, and it is left out", "path", e.Path)
			s.st.Files[e.Path] = &fileRec{DevicePath: dp, Version: e.Version, ContentID: e.ContentID}
			return nil
		case lfsync.NoLink(err):
			return nil // the others keep it: without a record its absence is no delete
		case err != nil:
			return materializeErr(dp, err)
		}
	} else {
		if tokenizedPath(e.Path) || secretsOnly(e.Path) {
			if data, err = s.tok.DetokenizeFile(e.Path, data); err != nil {
				return err
			}
		}
		cur, err := s.devReadFile(dp)
		if err == nil && len(cur) > len(data) && bytes.HasPrefix(cur, data) && strings.HasPrefix(e.Path, "sessions/") && strings.HasSuffix(e.Path, ".jsonl") {
			s.st.Files[e.Path] = &fileRec{DevicePath: dp, Version: e.Version, ContentID: e.ContentID, LocalSize: int64(len(data))}
			return nil
		}
		chmod := false
		if info, lerr := s.devLstat(dp); lerr == nil && inConfigTree(e.Path) {
			chmod = mayRun(info, e.Exec) != e.Exec
		}
		if err != nil || chmod || !bytes.Equal(cur, data) {
			if err := s.devWrite(dp, data, e.Exec); err != nil {
				return materializeErr(dp, err)
			}
		}
	}
	info, err := s.devLstat(dp)
	if err != nil {
		return materializeErr(dp, err)
	}
	s.st.Files[e.Path] = &fileRec{DevicePath: dp, Version: e.Version, ContentID: e.ContentID, LocalSize: info.Size(),
		LocalMtime: info.ModTime().UnixNano(), LocalCtime: lfsync.Ctime(info), Exec: e.Exec}
	return nil
}

// staysInside reports whether a link to target at dp, the file lp of a session, leads to something in the folder of the
// session that lp is in (its tool results, its earlier versions of files).
func staysInside(lp, dp, target string) bool {
	_, rest, _ := strings.Cut(strings.TrimPrefix(lp, "sessions/"), "/")
	_, rel, _ := strings.Cut(rest, "/")
	root, ok := strings.CutSuffix(dp, filepath.FromSlash(rel))
	target = filepath.FromSlash(target)
	if !ok || target != filepath.Clean(target) { // a ".." behind a name can go up from where a link leads
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(dp), target)
	}
	in, err := filepath.Rel(root, target)
	return err == nil && filepath.IsLocal(in)
}

// materializeErr is nil for a refused device path (skipped with warning unsafe_path).
func materializeErr(dp string, err error) error {
	if unsafePath(err) {
		return nil
	}
	return contract.Errorf(contract.CodeInternal, "materialize %s: %v", dp, err)
}

// sessionNeedsMaterialize: a stored file of sid that this device takes with it differs from what this device last synced.
func (s *Sync) sessionNeedsMaterialize(sid string) bool {
	r := s.st.Sessions[sid]
	prefix := "sessions/" + sid + "/"
	for p, e := range s.remote {
		if !strings.HasPrefix(p, prefix) || (e.Kind != contract.EntryFile && e.Kind != contract.EntrySymlink) {
			continue
		}
		if p == prefix+"transcript.jsonl" {
			if r == nil || r.Transcript.RemoteCID != e.ContentID {
				return true
			}
			continue
		}
		if rec := s.st.Files[p]; (rec == nil || rec.ContentID != e.ContentID) && (s.deps.Role != contract.DeviceLaptop || !lazyPath(p)) {
			return true
		}
	}
	return false
}

// materializeRecent materializes stored sessions active within sessionRecentDays that this device
// does not hold, when no local process has them open. The copy of an unsaved one stays: what the
// device wrote there last is in no conflict branch yet (a router without room takes none). So does one
// that is here and not in unsaved, the sessions this pass listed: it could not be read then, as when
// another program on a Windows PC held it (D-424).
func (s *Sync) materializeRecent(ctx context.Context, unsaved map[string]bool) error {
	if _, ok := s.adapter.(Placer); !ok {
		return nil
	}
	cutoff := s.clock.Now().Add(-contract.SessionRecentDays * 24 * time.Hour).UnixMilli()
	var errs []error
	if s.tok.Profile().Kept != nil && s.wantsPlaces() {
		if l, ok := s.deps.Storage.(sessionLister); ok {
			list, err := l.ListSessions(ctx)
			if err != nil {
				return err
			}
			s.tookPlaces(list)
		}
	}
	look := foldersOf(s.tok.Profile())
	pending := int64(0)
	for p, e := range s.remote {
		sid, rest, ok := strings.Cut(strings.TrimPrefix(p, "sessions/"), "/")
		if !strings.HasPrefix(p, "sessions/") || !ok || rest != "transcript.jsonl" || e.MtimeMs < cutoff {
			continue
		}
		if _, held := s.leases.Held(sid); held || unsaved[sid] || s.keptAway(look, sid) || !s.sessionNeedsMaterialize(sid) {
			continue
		}
		if s.localAhead(sid) {
			continue // the next pass takes these lines first
		}
		if _, listed := unsaved[sid]; !listed && s.transcriptHere(ctx, sid) {
			continue
		}
		if open, _ := s.openLocally(sid); open {
			pending++
			continue
		}
		switch err := s.materializeSession(ctx, sid); {
		case contract.IsCode(err, contract.CodeOpenInTerminal):
			pending++ // opened since the question above
		case err != nil && !contract.IsCode(err, contract.CodeInvalidState):
			errs = append(errs, err)
		}
	}
	s.setDown(pending)
	if len(errs) > 0 {
		return errs[0]
	}
	return nil
}

// transcriptHere reports whether this device has a transcript of sid, readable or not.
func (s *Sync) transcriptHere(ctx context.Context, sid string) bool {
	if s.localTranscript(ctx, sid) != "" {
		return true
	}
	r := s.st.Sessions[sid]
	if r == nil || r.Transcript.LocalPath == "" {
		return false
	}
	_, err := s.devLstat(r.Transcript.LocalPath)
	return err == nil
}

// localAhead: the local transcript has lines this device would take and has not mirrored yet, or it is there and cannot
// be read, so that nobody can tell (D-424). An open compaction does not count (takeable): cut off by a move, it never ends.
func (s *Sync) localAhead(sid string) bool {
	r := s.st.Sessions[sid]
	if r == nil || r.Transcript.LocalPath == "" {
		return false
	}
	t := r.Transcript
	info, err := s.devLstat(t.LocalPath)
	if err != nil {
		return false
	}
	if info.Size() < t.LocalSize {
		return true
	}
	f, err := s.devOpen(t.LocalPath)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist) && !unsafePath(err)
	}
	defer f.Close()
	if h, err := tailHash(f, t.LocalSize); err != nil || h != t.LocalTailHash {
		return true
	}
	rest, err := io.ReadAll(io.NewSectionReader(f, t.LocalSize, info.Size()-t.LocalSize))
	lines, _ := takeable(rest)
	return err != nil || len(lines) > 0
}

// placeShared places a shared- or config-class path ("" when it has no device path here).
func (s *Sync) placeShared(lp string) string {
	if p, ok := s.adapter.(Placer); ok {
		if dp, ok := p.SharedDevicePath(lp, s.spaces()); ok {
			return dp
		}
	}
	return ""
}
