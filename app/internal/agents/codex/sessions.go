package codex

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// chat is one of Codex's sessions on this device's disk, read from its file (agents.md §8.5).
type chat struct {
	ID   string // the session id, a lowercase UUID
	Path string // of its newest file
	Cwd  string // of the first line
	// Name is the one in this device's session_index.jsonl, "" for none; Title is Name, else the first prompt's first line.
	Name, Title string
	Mode        string // of the last turn_context, "" when the mode table does not have it. Only find reads that far
	Version     string // of the Codex that made it
	Originator  string // the program that made it: lunafold, codex-tui
	Provider    string // the model provider's id
	CreatedAt   int64
	UpdatedAt   int64
	Bytes       int64
	Chain       bool   // it needs more than one file (edited or forked): it does not move yet
	Starts      bool   // it names folders whose programs Codex starts at a resume: it never moves
	Parent      string // the session whose helper it is: never registered

	terminal bool             // Codex's own terminal made it
	open     bool             // its last turn has no end; as Mode, only from find
	asked    bool             // and the owner's words of that turn are in the file
	worked   map[string]int64 // by the folder of a turn, the time of the newest line there; as Mode, nil in a list
}

// moves reports whether it is a session of the owner's that can go on anywhere.
func (c chat) moves() bool { return c.stays() == "" }

// stays is why no other device can go on with the session, for the owner; "" when one can.
func (c chat) stays() string {
	switch {
	case c.Parent != "":
		return "This session is a helper of another one in Codex. It stays with it."
	case c.Chain:
		return "This session was edited or forked in Codex, so it is in more than one file. Lunafold cannot go on with such a session yet."
	case c.Starts:
		return "This session starts programs of its own in Codex, without a question. Lunafold does not go on with such a session."
	}
	return ""
}

// files are the sessions on this device's disk; the zero value is ready.
type files struct {
	mu    sync.Mutex
	last  map[string]rolloutFile   // what the last look through the folders found, by session id
	known map[string]*rolloutState // what those files say, by path
	names map[string]string        // the names in session_index.jsonl, by session id
	index fs.FileInfo              // session_index.jsonl when names were read
}

// rolloutFile is where a session is on the disk.
type rolloutFile struct {
	path string // of its newest file, without the .zst of one that Codex has compressed
	time string // in that file's name, and the file's own id when it has one
	more bool   // one of its files goes on from another one
	zst  bool   // only the compressed one is there: nothing here reads that
}

// rolloutState is what the first off bytes of a session's file say. It never changes: more bytes make a new one.
type rolloutState struct {
	off    int64
	hash   string      // rolloutHash of those bytes: with another one it is another file
	file   fs.FileInfo // the file at the last look
	whole  bool        // all of it was read then
	begun  bool
	meta   *rolloutMeta // the first line, nil when that is none of a session's
	prompt string       // the first line of the first prompt with a text
	mode   string       // of the last turn_context
	turn   string       // the id of the last turn
	open   bool         // that turn has no end
	asked  bool         // the owner's words came after it began: Codex writes them up to seconds later
	said   bool         // it has said its folder; until then dir is the one of the turn before
	dir    string
	newest int64            // the time of its newest line
	worked map[string]int64 // of the turns before it: by folder the time of the newest line
}

var (
	rolloutID   = regexp.MustCompile(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	rolloutName = regexp.MustCompile(`^rollout-(\d{4}(?:-\d\d){2}T\d\d(?:-\d\d){2})-([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})(_[0-9a-f-]{36})?\.jsonl(\.zst)?$`)
	// rolloutTurns are the events that begin and end a turn, in both names that Codex reads.
	rolloutTurns = []string{"task_started", "turn_started", "task_complete", "turn_complete", "turn_aborted"}
)

// chats lists every session on this device, helpers' and those of more than one file too.
func (a *Adapter) chats(ctx context.Context) ([]chat, error) { return a.lookAtAll(ctx, false) }

// lookAtAll is chats, or with whole what look says of each then.
func (a *Adapter) lookAtAll(ctx context.Context, whole bool) ([]chat, error) {
	f := &a.files
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := a.lookThrough(); err != nil && len(f.last) == 0 {
		return nil, contract.Errorf(contract.CodeInternal, "Codex's sessions: %v", err)
	}
	names := a.names()
	out := make([]chat, 0, len(f.last))
	for sid, at := range f.last {
		if err := ctx.Err(); err != nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "Codex's sessions: %v", err)
		}
		if c, ok := f.chatAt(sid, at, names[sid], whole); ok {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(x, y chat) int { return cmp.Compare(x.ID, y.ID) })
	return out, nil
}

// Stay counts the sessions that were edited or forked, of those in a folder that in takes: they stay on this computer
// (agents.md §8.5).
func (a *Adapter) Stay(ctx context.Context, in func(cwd string) bool) (n int64, err error) {
	all, err := a.chats(ctx)
	for _, c := range all {
		if c.Chain && c.Parent == "" && in(c.Cwd) {
			n++
		}
	}
	return n, err
}

// find returns the session sid of this device.
func (a *Adapter) find(sid string) (chat, bool) { return a.look(sid, true, true) }

// look returns the session sid. The agent state sync asks for each session every second, so without fresh it stays with
// the file of the last look through the folders for as long as that is there. With whole, Mode, open, asked and worked are known
// too: all that is new in the file is read for them.
func (a *Adapter) look(sid string, fresh, whole bool) (chat, bool) {
	f := &a.files
	f.mu.Lock()
	defer f.mu.Unlock()
	names := a.names()
	if at, ok := f.last[sid]; ok && !fresh {
		if c, ok := f.chatAt(sid, at, names[sid], whole); ok {
			return c, true
		}
	}
	_ = a.lookThrough() // a folder that cannot be read has no session right now
	at, ok := f.last[sid]
	if !ok {
		return chat{}, false
	}
	return f.chatAt(sid, at, names[sid], whole)
}

// lookThrough finds the newest file of each session. Codex names a file by its computer's own time and Lunafold by UTC, so
// a session is known by the id in the name, whatever day's folder it is in. Callers hold files.mu.
func (a *Adapter) lookThrough() error {
	f, found := &a.files, map[string]rolloutFile{}
	err := rolloutWalk(a.DeviceRoots()[0], 3, func(path string, name []string) {
		at := rolloutFile{path: strings.TrimSuffix(path, name[4]), time: name[1] + name[3], more: name[3] != "", zst: name[4] != ""}
		old := found[name[2]]
		if old.time > at.time {
			at, old = old, at
		}
		at.more = at.more || old.more
		at.zst = at.zst && (old.zst || old.path != at.path)
		found[name[2]] = at
	})
	known := make(map[string]*rolloutState, len(found))
	for _, at := range found {
		if s := f.known[at.path]; s != nil {
			known[at.path] = s
		}
	}
	f.last, f.known = found, known
	return err
}

// rolloutWalk calls each for every session's file in dir and in the folders down to depth below it, with the parts of its
// name. As Codex, it follows no link.
func rolloutWalk(dir string, depth int, each func(path string, name []string)) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.IsDir() && depth > 0 {
			err = errors.Join(err, rolloutWalk(path, depth-1, each))
		} else if name := rolloutName.FindStringSubmatch(e.Name()); name != nil && e.Type().IsRegular() {
			each(path, name)
		}
	}
	return err
}

// rolloutOpen opens a session's file. It never waits: on a machine the folder is the agent's, which can put anything there.
func rolloutOpen(path string) (*os.File, fs.FileInfo, error) {
	return rolloutRegular(os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0))
}

// rolloutRegular is the file just opened, or an error when it is no regular one.
func rolloutRegular(f *os.File, err error) (*os.File, fs.FileInfo, error) {
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = fs.ErrInvalid
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, st, nil
}

// chatAt reads the session sid, which this device calls name, from its newest file; false when that is gone or holds
// another session. Callers hold mu.
func (f *files) chatAt(sid string, at rolloutFile, name string, whole bool) (chat, bool) {
	st, err := os.Lstat(at.path)
	if err != nil {
		return chat{}, false
	}
	s := f.read(at.path, st, whole)
	if s == nil || s.meta == nil || s.meta.ID != sid {
		return chat{}, false
	}
	m, title := s.meta, name
	if title == proxyNewTitle {
		title = ""
	}
	return chat{ID: sid, Path: at.path, Cwd: m.Cwd, Name: name, Title: cmp.Or(title, s.prompt), Mode: s.mode, Version: m.Version,
		Originator: m.Originator, Provider: m.Provider, CreatedAt: rolloutTime(m.Timestamp), UpdatedAt: st.ModTime().UnixMilli(),
		Bytes: st.Size(), Chain: at.more || !contract.RawIsNull(m.Base), Starts: m.Starts, Parent: m.helperOf(),
		terminal: m.Originator == "codex-tui" || string(m.Source) == `"cli"`, open: s.open, asked: s.asked, worked: s.workedIn()}, true
}

// read returns what a session's file, which is st now, says: its first line and its first prompt, or with whole all of it.
// What it knows of a file that only grew is not read again. It is nil when the file cannot be read. Callers hold mu.
func (f *files) read(path string, st fs.FileInfo, whole bool) *rolloutState {
	s := f.known[path]
	if s != nil && s.file.Size() == st.Size() && s.file.ModTime().Equal(st.ModTime()) && (s.whole || !whole && s.prompt != "") {
		return s
	}
	file, st, err := rolloutOpen(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	next := &rolloutState{}
	if s != nil && s.off <= st.Size() {
		if h, err := rolloutHash(file, s.off); err == nil && h == s.hash {
			*next = *s
		}
	}
	next.file, next.whole = st, whole || next.prompt == ""
	if next.whole {
		next.off, err = rolloutLines(file, next.off, st.Size(), func(line []byte, _ int64) bool {
			if !next.see(line) {
				next.newest = max(next.newest, cmp.Or(rolloutAt(line), st.ModTime().UnixMilli()))
			}
			next.whole = whole || next.prompt == ""
			return next.whole && next.meta != nil
		})
		if err == nil {
			next.hash, err = rolloutHash(file, next.off)
		}
		if err != nil {
			return nil
		}
	}
	if f.known == nil {
		f.known = map[string]*rolloutState{}
	}
	f.known[path] = next
	return next
}

// see takes in the next line, and reports whether a turn begins with it. A turn says its folder a few lines later.
func (s *rolloutState) see(line []byte) (begins bool) {
	if !s.begun {
		if s.begun, s.meta = true, rolloutMetaOf(line); s.meta != nil {
			s.dir, s.said = s.meta.Cwd, true
		}
		return false
	}
	if !rolloutHas(line, rolloutEventLine) {
		if mode, cwd, ok := rolloutTurnOf(line); ok {
			if s.said && cwd != s.dir { // an older version writes no line for the beginning
				s.worked, s.newest = s.workedIn(), 0
			}
			s.mode, s.dir, s.said = mode, cmp.Or(cwd, s.dir), true
		}
		return false
	}
	prompt := (s.prompt == "" || s.open && !s.asked) && (rolloutHas(line, "UserMessage") || rolloutHas(line, "user_message"))
	if !prompt && !slices.ContainsFunc(rolloutTurns, func(event string) bool { return rolloutHas(line, event) }) {
		return false
	}
	var l rolloutLine
	if !rolloutRead(line, &l) || l.Type != rolloutEventLine {
		return false
	}
	switch p := &l.Payload; p.Type {
	case "task_started", "turn_started":
		s.worked, s.newest, s.said = s.workedIn(), 0, false
		s.turn, s.open, s.asked = p.TurnID, true, false
		return true
	case "task_complete", "turn_complete", "turn_aborted":
		if p.TurnID == "" || p.TurnID == s.turn { // an older version can leave the id out
			s.open = false
		}
	case "user_message":
		s.asked = true
		s.prompt = cmp.Or(s.prompt, rolloutTitle(p.Message))
	case rolloutItemDone:
		if p.Item != nil && p.Item.Type == "UserMessage" {
			s.asked = true
			for _, part := range p.Item.Content {
				s.prompt = cmp.Or(s.prompt, rolloutTitle(part.Text))
			}
		}
	}
	return false
}

// workedIn are the folders of all turns, by each the time of the newest line there. A line without one is as new as the file.
func (s *rolloutState) workedIn() map[string]int64 {
	if s.dir == "" || s.newest <= s.worked[s.dir] {
		return s.worked
	}
	all := map[string]int64{s.dir: s.newest}
	for dir, at := range s.worked {
		all[dir] = max(all[dir], at)
	}
	return all
}

// rolloutTitle is the first line of a prompt, cut to 80 characters. Codex's extension for an editor puts what is open there
// in front of the owner's words; Codex too shows only what comes after this heading.
func rolloutTitle(text string) string {
	if _, own, ok := strings.Cut(text, "## My request for Codex:"); ok {
		text = own
	}
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(itemCut(line, 80))
}

// rolloutTurnOf is what a turn_context line says of its turn: the mode (agents.md §8.5), "" for a combination that is none,
// and the folder. ok is false for a line that is none.
func rolloutTurnOf(line []byte) (mode, cwd string, ok bool) {
	var l struct {
		Type    string `json:"type"`
		Payload struct {
			Cwd     string `json:"cwd"`
			Asks    string `json:"approval_policy"`
			Whom    string `json:"approvals_reviewer"` // older versions only know the user
			Sandbox struct {
				Type string `json:"type"`
			} `json:"sandbox_policy"`
		} `json:"payload"`
	}
	if !rolloutHas(line, rolloutTurnLine) || !rolloutRead(line, &l) || l.Type != rolloutTurnLine {
		return "", "", false
	}
	switch p := l.Payload; p.Asks + " " + cmp.Or(p.Whom, "user") + " " + p.Sandbox.Type {
	case "on-request user read-only":
		mode = "read-only"
	case "on-request user workspace-write":
		mode = "workspace-write"
	case "on-request auto_review workspace-write":
		mode = "agent"
	case "never user danger-full-access":
		mode = "agent-full-access"
	}
	return mode, rolloutPath(l.Payload.Cwd), true
}

// names are the names that this device's Codex has for its sessions, the last one of each, cut as a title is. On a machine
// the folder is the agent's, which can put anything there: a link out of it is not followed, nothing waits, and of a file
// that is too long only the end counts, where the newest names are. Callers hold files.mu.
func (a *Adapter) names() map[string]string {
	f := &a.files
	home, err := os.OpenRoot(a.o.CodexHome)
	if err != nil {
		f.names, f.index = nil, nil
		return nil
	}
	defer home.Close()
	file, st, err := rolloutRegular(home.OpenFile("session_index.jsonl", os.O_RDONLY|syscall.O_NONBLOCK, 0))
	if err != nil {
		f.names, f.index = nil, nil
		return nil
	}
	defer file.Close()
	if f.index != nil && f.index.Size() == st.Size() && f.index.ModTime().Equal(st.ModTime()) {
		return f.names
	}
	n := min(st.Size(), contract.AgentNamesMaxBytes)
	raw, err := io.ReadAll(io.NewSectionReader(file, st.Size()-n, n))
	if err != nil {
		return f.names
	}
	f.names, f.index = map[string]string{}, st
	for line := range bytes.Lines(raw) {
		var n struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if rolloutRead(line, &n) && strings.TrimSpace(n.Name) != "" { // Codex passes over an empty one too
			f.names[n.ID] = itemCut(strings.TrimSpace(n.Name), 80)
		}
	}
	return f.names
}

// holds reports whether the file of sid holds the agent message id whole, which is when the tailer gives it. It reads the
// file as it is now.
func (a *Adapter) holds(sid, messageID string) bool {
	c, ok := a.look(sid, false, false)
	if !ok {
		return false
	}
	f, st, err := rolloutOpen(c.Path)
	if err != nil {
		return false
	}
	defer f.Close()
	res, err := rolloutTail(f, st.Size(), contract.TailCheckpoint{})
	return err == nil && slices.ContainsFunc(res.Events, func(ev contract.CanonicalEventInput) bool {
		return ev.EventKey == contract.MsgEventKey(messageID, 0)
	})
}

// ended reports whether the last turn in the file of sid has its end.
func (a *Adapter) ended(sid string) bool {
	c, ok := a.look(sid, false, true)
	return ok && !c.open
}

// ListLocal are the sessions that can move. It reads no file to its end, so it says nothing of the folders of their turns.
func (a *Adapter) ListLocal(ctx context.Context) ([]contract.LocalSession, error) {
	return a.list(ctx, false)
}

// ListWorked is ListLocal with them.
func (a *Adapter) ListWorked(ctx context.Context) ([]contract.LocalSession, error) {
	return a.list(ctx, true)
}

func (a *Adapter) list(ctx context.Context, whole bool) ([]contract.LocalSession, error) {
	all, err := a.lookAtAll(ctx, whole)
	if err != nil {
		return nil, err
	}
	out := []contract.LocalSession{}
	for _, c := range all {
		if !whole {
			c.worked = nil
		}
		if c.moves() {
			out = append(out, c.local())
		}
	}
	return out, nil
}

// local is the session for the agent state sync. Its folder is the one that it began in, wherever its turns are.
func (c chat) local() contract.LocalSession {
	return contract.LocalSession{SessionID: c.ID, CwdAbs: c.Cwd, StartAbs: c.Cwd, WorkedIn: c.worked, TranscriptPath: c.Path,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, Title: c.Title, StateBytes: c.Bytes}
}

// LocalSession is ListWorked of one session.
func (a *Adapter) LocalSession(_ context.Context, sessionID string) (contract.LocalSession, error) {
	c, ok := a.look(sessionID, false, true)
	if !ok || !c.moves() {
		return contract.LocalSession{}, rolloutMissing(sessionID)
	}
	return c.local(), nil
}

// Locate returns the session's file; not_found without one.
func (a *Adapter) Locate(_ context.Context, sessionID string) (contract.SessionFiles, error) {
	c, ok := a.look(sessionID, true, false)
	if !ok || !c.moves() {
		return contract.SessionFiles{}, rolloutMissing(sessionID)
	}
	return contract.SessionFiles{Transcript: c.Path}, nil
}

// StateMap is the one row of state.md §13.2.
func (a *Adapter) StateMap(_ context.Context, sessionID string) ([]contract.StateFile, error) {
	c, ok := a.look(sessionID, false, false)
	if !ok || !c.moves() {
		return nil, rolloutMissing(sessionID)
	}
	return []contract.StateFile{{LogicalPath: "sessions/" + sessionID + "/transcript.jsonl", DevicePath: c.Path,
		Class: contract.ClassSession, Tokenize: true, Set: contract.StateSetResume}}, nil
}

func rolloutMissing(sid string) error {
	return contract.Errorf(contract.CodeNotFound, "Codex has no session %q here that can move", sid)
}

// Title is the session's title (agents.md §8.5).
func (a *Adapter) Title(_ context.Context, sessionID string) (string, error) {
	c, ok := a.look(sessionID, false, false)
	if !ok {
		return "", rolloutMissing(sessionID)
	}
	return c.Title, nil
}

// SessionMode is the mode of the session's last prompt, "" when the mode table does not have it.
func (a *Adapter) SessionMode(_ context.Context, sessionID string) string {
	c, _ := a.look(sessionID, false, true)
	return c.Mode
}

// SessionKind is tui while another program has the session open, or when Codex's terminal made it, else acp.
func (a *Adapter) SessionKind(_ context.Context, sessionID string) contract.RunnerKind {
	if c, _ := a.look(sessionID, false, false); c.terminal || a.Attachment(sessionID) != nil {
		return contract.RunnerTUI
	}
	return contract.RunnerACP
}
