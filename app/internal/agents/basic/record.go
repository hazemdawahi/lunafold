package basic

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// The record of a session (agent-profiles.md §6.2): sessions/<uuid>/transcript.jsonl below StateDir, one AgentRecordLine
// per line, written by the device that runs the session.

const recordFile = "transcript.jsonl"

var sessionID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func (a *Adapter) recordsDir() string { return filepath.Join(a.o.StateDir, "sessions") }

func (a *Adapter) recordPath(sid string) string {
	return filepath.Join(a.recordsDir(), sid, recordFile)
}

// lines calls fn with every complete line of r after cp. A file that is no longer the one cp was taken of, since it is
// shorter or has another end there, is read from its start, after a call of again.
func lines(r io.ReaderAt, size int64, cp contract.TailCheckpoint, again func(), fn func(line []byte) error) (contract.TailCheckpoint, bool, error) {
	at, rewritten := cp.Offset, false
	if at > 0 {
		h, err := tailHash(r, min(at, size))
		if err != nil {
			return cp, false, err
		}
		if at > size || h != cp.TailHash {
			at, rewritten = 0, true
			again()
		}
	}
	for br := bufio.NewReaderSize(io.NewSectionReader(r, at, size-at), 64<<10); ; {
		line, err := br.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			break // what is left has no newline: a line still being written, or one that a crash cut
		}
		if err == nil {
			err = fn(line[:len(line)-1])
		}
		if err != nil {
			return cp, false, contract.Errorf(contract.CodeInternal, "read a session's record: %v", err)
		}
		at += int64(len(line))
	}
	h, err := tailHash(r, at)
	return contract.TailCheckpoint{Offset: at, TailHash: h}, rewritten, err
}

// tailHash is the SHA-256 of the last min(65536, size) bytes before size (state.md §15.4).
func tailHash(r io.ReaderAt, size int64) (string, error) {
	h := sha256.New()
	n := min(size, 65536)
	if _, err := io.Copy(h, io.NewSectionReader(r, size-n, n)); err != nil {
		return "", contract.Errorf(contract.CodeInternal, "read a session's record: %v", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// place is the state of a TailCheckpoint: the message of the line before, and its part's number there.
type place struct {
	ID string `json:"id,omitempty"`
	N  int    `json:"n,omitempty"`
}

// Tail maps the lines of a record after cp to events (agent-profiles.md §6.2).
func (a *Adapter) Tail(r io.ReaderAt, size int64, cp contract.TailCheckpoint) (contract.TailResult, error) {
	return a.read(r, size, cp, false)
}

// ReadRecord is the Tail of an agent of kind that need not be on this device: Lunafold writes the records of all of them the
// same way.
func ReadRecord(kind string) func(r io.ReaderAt, size int64, cp contract.TailCheckpoint) (contract.TailResult, error) {
	return (&Adapter{o: Options{Profile: contract.AgentProfile{Kind: kind, Name: contract.AgentName(kind)}}}).Tail
}

// read is Tail; with elsewhere it leaves out the lines before the next start in the record. An agent session writes such
// a line first, so what follows cp up to there was written by the one that cp is of.
func (a *Adapter) read(r io.ReaderAt, size int64, cp contract.TailCheckpoint, elsewhere bool) (contract.TailResult, error) {
	var at place
	if len(cp.State) > 0 && json.Unmarshal(cp.State, &at) != nil {
		cp, at = contract.TailCheckpoint{}, place{}
	}
	var res contract.TailResult
	next, rewritten, err := lines(r, size, cp, func() { at = place{} }, func(line []byte) error {
		var l contract.AgentRecordLine
		if json.Unmarshal(line, &l) != nil {
			return nil
		}
		elsewhere = elsewhere && l.Type != contract.RecordSession
		evs, err := a.events(&l, line, &at)
		if !elsewhere {
			res.Events = append(res.Events, evs...)
		}
		return err
	})
	if err != nil {
		return contract.TailResult{}, err
	}
	next.State, _ = json.Marshal(at)
	res.Checkpoint, res.Rewritten = next, rewritten
	return res, nil
}

// events are the canonical events of one line.
func (a *Adapter) events(l *contract.AgentRecordLine, line []byte, at *place) (out []contract.CanonicalEventInput, err error) {
	add := func(key string, update any) {
		raw, merr := contract.Marshal(update)
		if merr == nil && err == nil {
			var ev contract.CanonicalEventInput
			ev, merr = contract.NewEvent(key, l.At, contract.AcpUpdateData{Update: raw, Source: "transcript"})
			out = append(out, ev)
		}
		if err == nil {
			err = merr
		}
	}
	before := *at
	*at = place{}
	switch l.Type {
	case contract.RecordPrompt:
		for i, block := range l.Content {
			if text := textOf(l.Content[i : i+1]); i == 0 && handover.Starts(text) { // another agent had the conversation before
				add(contract.SysEventKey(l.ID), map[string]any{"sessionUpdate": "notice", "severity": "info", "title": handover.Notice})
				if text = handover.Behind(text); text == "" {
					continue
				}
				block = textBlock(text)
			}
			add(contract.MsgEventKey(l.ID, i), map[string]any{"sessionUpdate": "user_message_chunk", "messageId": l.ID, "content": block})
		}
	case contract.RecordHandover:
		what, from := "The whole conversation", contract.AgentName(l.Agent)
		if l.Form == contract.HandoverDigest {
			what = "A digest of the conversation"
		}
		if l.Agent == a.Kind() {
			from = a.o.Profile.Name
		}
		var size int64
		if l.Bytes != nil {
			size = *l.Bytes
		}
		add(contract.SysEventKey(l.ID), map[string]any{"sessionUpdate": "notice", "severity": "info", "title": handover.Notice,
			"description": fmt.Sprintf("%s with %s went to %s, %d KB.", what, from, a.o.Profile.Name, (size+1023)/1024)})
	case contract.RecordUpdate:
		switch updateKind(l.Update) {
		case "agent_message_chunk", "agent_thought_chunk":
			if *at = (place{ID: l.ID}); before.ID == l.ID {
				at.N = before.N + 1
			}
			add(contract.MsgEventKey(l.ID, at.N), l.Update)
		case "tool_call":
			add(contract.ToolEventKey(l.ID), l.Update)
		case "tool_call_update":
			add(contract.ToolResultEventKey(l.ID), l.Update)
		case "plan":
			add(contract.PlanEventKey(l.ID), l.Update)
		case "compaction_update":
			add(contract.CompactEventKey(l.ID), l.Update)
		case "compaction_summary_chunk":
			add(contract.CompactSummaryEventKey(l.ID), l.Update)
		case "session_info_update":
			add(contract.TitleEventKey(line), l.Update)
		case "notice":
			add(contract.SysEventKey(l.ID), l.Update)
		}
	}
	return out, err
}

func updateKind(update json.RawMessage) string {
	var u struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	_ = json.Unmarshal(update, &u)
	return u.SessionUpdate
}

// facts are what a pass over a record learns. A record that grew adds to them.
type facts struct {
	cp            contract.TailCheckpoint
	size, mtimeNs int64
	start, cwd    string // of the first start, and of the last one
	createdAt     int64
	title, first  string           // the agent's title for it, and the owner's first words
	prompt, mode  string           // the last prompt's id, and the mode it ran in
	stop          string           // how the last reply ended; "" while it has not
	worked        map[string]int64 // by folder, the time of the last line that was written while the session was in it
}

func (f *facts) add(l *contract.AgentRecordLine) {
	if f.createdAt == 0 {
		f.createdAt = l.At
	}
	switch l.Type {
	case contract.RecordSession:
		f.start, f.cwd = cmp.Or(f.start, l.Cwd), l.Cwd
	case contract.RecordPrompt:
		f.prompt, f.mode, f.stop = l.ID, l.Mode, ""
		if f.first == "" && l.From != fromLunafold {
			said := textOf(l.Content)
			if handover.Starts(said) {
				if said = strings.TrimSpace(handover.Behind(said)); said == handover.GoOn {
					said = ""
				}
			}
			f.first = cutRunes(said, 80)
		}
	case contract.RecordEnd:
		if l.ID == f.prompt {
			f.stop = l.StopReason
		}
	case contract.RecordUpdate:
		var u struct {
			SessionUpdate, Title string
		}
		if json.Unmarshal(l.Update, &u) == nil && u.SessionUpdate == "session_info_update" {
			f.title = u.Title
		}
	}
	if f.cwd != "" {
		if f.worked == nil {
			f.worked = map[string]int64{}
		}
		f.worked[f.cwd] = max(f.worked[f.cwd], l.At)
	}
}

// cut reports whether the last reply did not end by itself.
func (f *facts) cut() bool {
	return f.prompt != "" && (f.stop == "" || f.stop == stopCancelled || f.stop == stopError)
}

// scan reads what is new in a session's record and returns its facts; not_found without a record.
func (a *Adapter) scan(sid string) (facts, error) {
	if !sessionID.MatchString(sid) {
		return facts{}, contract.Errorf(contract.CodeNotFound, "invalid session id %q", sid)
	}
	f, err := os.Open(a.recordPath(sid))
	if err != nil {
		return facts{}, contract.Errorf(contract.CodeNotFound, "no record of session %s", sid)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return facts{}, contract.Errorf(contract.CodeNotFound, "no record of session %s", sid)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	got := facts{}
	if old := a.facts[sid]; old != nil {
		if got = *old; got.size == st.Size() && got.mtimeNs == st.ModTime().UnixNano() {
			return got, nil
		}
		got.worked = maps.Clone(old.worked) // the one before is in use
	}
	got.cp, _, err = lines(f, st.Size(), got.cp, func() { got = facts{} }, func(line []byte) error {
		var l contract.AgentRecordLine
		if json.Unmarshal(line, &l) == nil {
			got.add(&l)
		}
		return nil
	})
	if err != nil {
		return facts{}, err
	}
	got.size, got.mtimeNs = st.Size(), st.ModTime().UnixNano()
	a.facts[sid] = &got
	return got, nil
}

// ListLocal are the sessions this device has a record of.
func (a *Adapter) ListLocal(ctx context.Context) ([]contract.LocalSession, error) {
	entries, err := os.ReadDir(a.recordsDir())
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "read the records: %v", err)
	}
	var out []contract.LocalSession
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := a.scan(e.Name())
		if err != nil {
			continue // not a session, or one that went meanwhile
		}
		out = append(out, a.local(e.Name(), f))
	}
	return out, nil
}

func (a *Adapter) local(sid string, f facts) contract.LocalSession {
	return contract.LocalSession{SessionID: sid, CwdAbs: f.cwd, StartAbs: f.start, WorkedIn: f.worked, TranscriptPath: a.recordPath(sid),
		CreatedAt: f.createdAt, UpdatedAt: f.mtimeNs / 1e6, Title: f.name(), StateBytes: f.size}
}

// LocalSession is ListLocal of one session.
func (a *Adapter) LocalSession(_ context.Context, sid string) (contract.LocalSession, error) {
	f, err := a.scan(sid)
	if err != nil {
		return contract.LocalSession{}, err
	}
	return a.local(sid, f), nil
}

// Locate finds a session's record, its only file.
func (a *Adapter) Locate(_ context.Context, sid string) (contract.SessionFiles, error) {
	if _, err := a.scan(sid); err != nil {
		return contract.SessionFiles{}, err
	}
	return contract.SessionFiles{Transcript: a.recordPath(sid)}, nil
}

// StateMap is the record.
func (a *Adapter) StateMap(_ context.Context, sid string) ([]contract.StateFile, error) {
	if _, err := a.scan(sid); err != nil {
		return nil, err
	}
	return []contract.StateFile{{LogicalPath: "sessions/" + sid + "/" + recordFile, DevicePath: a.recordPath(sid),
		Class: contract.ClassSession, Tokenize: true, Set: contract.StateSetResume}}, nil
}

// SessionDevicePath places a session's record, also of a session this device does not have yet.
func (a *Adapter) SessionDevicePath(sid, _, rest string) (string, bool) {
	return a.recordPath(sid), sessionID.MatchString(sid) && rest == recordFile
}

// TranscriptCwd is the folder of the last start in a record with this device's paths.
func (a *Adapter) TranscriptCwd(record []byte) string {
	var f facts
	_, _, _ = lines(bytes.NewReader(record), int64(len(record)), contract.TailCheckpoint{}, nil, func(line []byte) error {
		var l contract.AgentRecordLine
		if json.Unmarshal(line, &l) == nil {
			f.add(&l)
		}
		return nil
	})
	return f.cwd
}

// DeviceRoots is the folder of the records.
func (a *Adapter) DeviceRoots() []string { return []string{a.recordsDir()} }

// TurnState is mid_turn while the last prompt has no end line.
func (a *Adapter) TurnState(_ context.Context, sid string) (contract.TurnState, error) {
	f, err := a.scan(sid)
	switch {
	case err != nil:
		return contract.TurnUnknown, err
	case f.prompt != "" && f.stop == "":
		return contract.TurnMidTurn, nil
	}
	return contract.TurnIdle, nil
}

// Interrupted reports whether the last reply was stopped before its end. The record has the same end for the owner's Stop and
// for a cut (a lost lease): only the router knows which of them it was.
func (a *Adapter) Interrupted(_ context.Context, sid string) bool {
	f, err := a.scan(sid)
	return err == nil && f.stop == stopCancelled
}

// Title is the agent's title for the session, else the owner's first words.
func (a *Adapter) Title(_ context.Context, sid string) (string, error) {
	f, err := a.scan(sid)
	return f.name(), err
}

func (f *facts) name() string {
	if f.title != "" {
		return f.title
	}
	return f.first
}

// SessionMode is the mode the last prompt ran in.
func (a *Adapter) SessionMode(_ context.Context, sid string) string {
	f, _ := a.scan(sid)
	return f.mode
}

// write adds a line to a session's record.
func (a *Adapter) write(sid string, l contract.AgentRecordLine) error {
	l.At = a.o.Clock.Now().UnixMilli()
	raw, err := contract.Marshal(l)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(a.recordsDir(), sid), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(a.recordPath(sid), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if _, err = f.Write(append(raw, '\n')); err != nil {
		_ = f.Truncate(st.Size()) // half a line would spoil the next one
	}
	return err
}

// agentSession is what a device keeps of the agent's own session: its id, and how far the record went when it last ran here.
// sessions.json holds one per session, once the agent answered a prompt with the conversation.
type agentSession struct {
	Agent string                  `json:"agent"`
	Known contract.TailCheckpoint `json:"known"`
	// Moved says that it began with a handover, so the title the agent makes of its first prompt is not the session's.
	Moved bool `json:"moved,omitempty"`
	// Note is the digest of the server's note that it got last.
	Note string `json:"note,omitempty"`
}

func (a *Adapter) sessionsPath() string { return filepath.Join(a.o.StateDir, "sessions.json") }

// loadSessions reads sessions.json. Without it, or without one of its sessions, the agent gets a new session and the
// conversation as text.
func (a *Adapter) loadSessions() {
	a.known = map[string]agentSession{}
	raw, err := os.ReadFile(a.sessionsPath())
	if err == nil {
		err = json.Unmarshal(raw, &a.known)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		a.o.Logger.Warn("the list of the agent's own sessions is not readable; they start again from their records", "agent", a.Kind())
		a.known = map[string]agentSession{}
	}
	for sid := range a.known {
		if _, err := os.Stat(a.recordPath(sid)); err != nil {
			delete(a.known, sid)
		}
	}
}

// keep saves s for the next start of session sid here, nil for none.
func (a *Adapter) keep(sid string, s *agentSession) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if delete(a.known, sid); s != nil {
		a.known[sid] = *s
	}
	raw, err := json.Marshal(a.known)
	if err != nil {
		return err
	}
	return writeFile(a.sessionsPath(), raw, nil)
}

// writeFile replaces a private file whole; owner nil keeps it this process's own.
func writeFile(path string, data []byte, owner *contract.FileOwner) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if owner != nil {
		if err := os.Chown(tmp, owner.UID, owner.GID); err != nil {
			return err
		}
	}
	return ownfile.Replace(tmp, path)
}

// textOf is the text of a prompt's blocks.
func textOf(content []json.RawMessage) string {
	var out []string
	for _, raw := range content {
		var b struct{ Type, Text string }
		if json.Unmarshal(raw, &b) == nil && b.Type == "text" {
			out = append(out, b.Text)
		}
	}
	return strings.Join(out, "\n")
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
