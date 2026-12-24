package jobs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A run's file (jobs.md §2.2): two fields of 8 bytes and a line feed, the JobRunRecord in one line, then a line
// "bg <agentTaskId>" for each command that the agent has put into its background.
const (
	fieldBytes = 8
	headBytes  = 2*fieldBytes + 1
	wrapUp     = "wrapup"
	behindMark = "bg "
	// idRoom are the spaces behind a record that has no session yet, so that its line stays as long once it has one.
	idRoom = 300
)

// Run is the file of one agent process, as the daemon or the runner keeps it. The file is locked for as long as the Run is
// open, and a run without that lock is over. Safe for concurrent use.
type Run struct {
	mu   sync.Mutex
	f    *os.File
	rec  contract.JobRunRecord
	word contract.JobWord
	line int // the length of the record's line, with its line feed
	size int64
}

// NewRun makes the file of a run in the folder dir, with the word rest. shared is for a machine, where root makes the file
// and the agents' user reads it.
func NewRun(dir string, shared bool, rec contract.JobRunRecord) (*Run, error) {
	folder, file := fs.FileMode(0o700), fs.FileMode(0o600)
	if shared {
		folder, file = 0o755, 0o644
	}
	rec.V = 1
	b, err := contract.Marshal(rec)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(os.MkdirAll(dir, folder), os.Chmod(dir, folder)); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, rec.RunID), os.O_CREATE|os.O_EXCL|os.O_RDWR, file)
	if err != nil {
		return nil, err
	}
	r := &Run{f: f, rec: rec, word: contract.JobWordRest, line: len(b) + idRoom + 1}
	r.size = int64(headBytes + r.line)
	if err := errors.Join(f.Chmod(file), flock(f), r.put(0, field(r.word)+field("")+"\n"+r.padded(b))); err != nil {
		return nil, errors.Join(err, r.Close())
	}
	return r, nil
}

func field[S ~string](s S) string { return fmt.Sprintf("%-*s", fieldBytes, s) }

func (r *Run) padded(b []byte) string { return fmt.Sprintf("%-*s\n", r.line-1, b) }

func (r *Run) put(at int64, s string) error {
	_, err := r.f.WriteAt([]byte(s), at)
	return err
}

// File is the path of the run's file, contract.JobRunEnv.
func (r *Run) File() string { return r.f.Name() }

// Say sets the run's word. The word says what a signal to a command means, so it is written before anything that makes the
// agent send one. stop and leave stay until the reply is over, whatever the agent still reports: only leave may follow
// stop, and only rest follows leave.
func (r *Run) Say(w contract.JobWord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w != contract.JobWordRest &&
		(r.word == contract.JobWordLeave || r.word == contract.JobWordStop && w != contract.JobWordLeave) {
		return nil
	}
	if err := r.put(0, field(w)); err != nil {
		return err
	}
	r.word = w
	return nil
}

// WrapUp notes that the session leaves this device or this agent at the end of its reply; with on false, that it stays
// after all.
func (r *Run) WrapUp(on bool) error {
	s := ""
	if on {
		s = wrapUp
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.put(fieldBytes, field(s))
}

// SetSession fills in the ids that a new session gets from its agent, before its first prompt.
func (r *Run) SetSession(sessionID, conversationID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.rec
	rec.SessionID, rec.ConversationID = &sessionID, &conversationID
	b, err := contract.Marshal(rec)
	if err != nil {
		return err
	}
	if len(b) >= r.line {
		return fmt.Errorf("%s: the ids of its session are too long", rec.RunID)
	}
	if err := r.put(headBytes, r.padded(b)); err != nil {
		return err
	}
	r.rec = rec
	return nil
}

// PutBehind notes that the agent has put a command into its background. The end of that command is then passed on only
// while a tool call runs (jobs.md §3 step 5). The id is the agent's own word, and it becomes a line: one that is empty or
// holds a control character is refused.
func (r *Run) PutBehind(agentTaskID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if agentTaskID == "" || strings.ContainsFunc(agentTaskID, unicode.IsControl) {
		return fmt.Errorf("%s: %q is no id of a command", r.rec.RunID, agentTaskID)
	}
	s := behindMark + agentTaskID + "\n"
	if err := r.put(r.size, s); err != nil {
		return err
	}
	r.size += int64(len(s))
	return nil
}

// Close ends the run, once its agent has ended: the lock goes, and the file.
func (r *Run) Close() error { return errors.Join(r.f.Close(), os.Remove(r.f.Name())) }

// SweepRuns removes what a crash left in the folder of the runs: the files that nobody holds. The daemon and the runner
// call it when they start.
func SweepRuns(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		v, oerr := OpenRun(path)
		if oerr != nil {
			continue
		}
		if v.Over() {
			err = errors.Join(err, os.Remove(path))
		}
		v.Close()
	}
	return err
}

// RunView is a run as the commands and the tool server of its agent see it. It stays good when the file is removed.
type RunView struct{ f *os.File }

// OpenRun opens the file that contract.JobRunEnv names; fs.ErrNotExist when that run is over.
func OpenRun(path string) (*RunView, error) {
	d, err := openDir(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer d.close()
	f, err := d.open(filepath.Base(path))
	if err != nil {
		return nil, err
	}
	return &RunView{f}, nil
}

// Close closes the view.
func (v *RunView) Close() { v.f.Close() }

// Over reports whether the agent has ended, or the program that started it: nobody holds the run's lock.
func (v *RunView) Over() bool { return !flocked(v.f) }

// OnMachine reports whether the run is one of a machine: there root makes it, for the user of the agents.
func (v *RunView) OnMachine() bool { return foreign(v.f) }

// Word is the run's word, and whether the session is about to leave. A word that this version does not know counts as
// reply, with which a signal is a Stop.
func (v *RunView) Word() (w contract.JobWord, wrapsUp bool) {
	b := make([]byte, 2*fieldBytes)
	_, _ = v.f.ReadAt(b, 0)
	word := func(b []byte) string { return string(bytes.TrimRight(b, " \x00")) }
	switch w = contract.JobWord(word(b[:fieldBytes])); w {
	case contract.JobWordRest, contract.JobWordTool, contract.JobWordStop, contract.JobWordLeave:
	default:
		w = contract.JobWordReply
	}
	return w, word(b[fieldBytes:]) == wrapUp
}

// Record is the run's record, read again each time: a new session has its ids only after its tool server was started.
func (v *RunView) Record() (contract.JobRunRecord, error) {
	for range 20 { // the line can be read just while it is written again
		lines, err := v.lines()
		if err != nil {
			return contract.JobRunRecord{}, err
		}
		var rec contract.JobRunRecord
		if json.Unmarshal(lines[0], &rec) == nil && rec.V == 1 {
			return rec, nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	return contract.JobRunRecord{}, fmt.Errorf("%s: %w", v.f.Name(), errRecord)
}

// Behind reports whether the agent has put the command with this id into its background.
func (v *RunView) Behind(agentTaskID string) bool {
	lines, err := v.lines()
	return err == nil && agentTaskID != "" && slices.ContainsFunc(lines[1:], func(l []byte) bool {
		return string(l) == behindMark+agentTaskID
	})
}

// lines are the lines behind the head, at least one.
func (v *RunView) lines() ([][]byte, error) {
	b, err := io.ReadAll(io.NewSectionReader(v.f, headBytes, 16<<20))
	return bytes.Split(b, []byte("\n")), err
}
