package starts

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// The states of a note (jobs.md §13.3).
const (
	waits     = "waits"
	launching = "launching"
	started   = "started"
	ended     = "ended"
	refused   = "refused" // it did nothing: the note only keeps the id, so that a start that comes again does nothing either
)

// The steps, as contract.JobWaits has them.
const (
	files = "files"
	env   = "env"
	setup = "setup"
	data  = "data"
)

const results = "results" // after the end, before what the start named goes

// The two reasons of an end that are no step.
const (
	unknown = "unknown"
	target  = "target"
)

// note is <jobId>.json (jobs.md §13.3). It never holds an environment.
type note struct {
	V       int    `json:"v"`
	JobID   string `json:"jobId"`
	SpaceID string `json:"spaceId"`
	Cwd     string `json:"cwd"`
	Dir     string `json:"dir"`
	// Command and Git go with the start of the command, and with an end without it. Name is what is left.
	Command string              `json:"command,omitempty"`
	Git     *contract.GitAuthor `json:"git,omitempty"`
	Name    string              `json:"name,omitempty"`
	Seq     int64               `json:"seq"`
	// Keeps: the command keeps the files that it started with (jobs.md §13.11). A note of an older release has no such field, and its
	// command was told that it sees each edit.
	Keeps bool `json:"keeps,omitempty"`
	// TakesOlder is JobStartMsg.OlderFiles: the caller knows that newer files wait here for another command.
	TakesOlder bool             `json:"takesOlder,omitempty"`
	WithoutEnv bool             `json:"withoutEnv,omitempty"`
	From       contract.JobFrom `json:"from"`
	// By signed the start, under the list List, good until ValidUntil. Same is the other job of a start that was refused for it.
	By         string `json:"by,omitempty"`
	List       int64  `json:"list,omitempty"`
	ValidUntil int64  `json:"validUntil,omitempty"`
	Same       string `json:"same,omitempty"`
	// Stays is JobStartMsg.Stays. It goes with Command.
	Stays   []contract.HomeFiles `json:"stays,omitempty"`
	AskedAt int64                `json:"askedAt"`
	BootID  string               `json:"bootId"`

	State string `json:"state"`
	// Over are the steps that are over, and Notes the JobNotes that each gave, with those of the job's end as `end`.
	Over  []string            `json:"over,omitempty"`
	Notes map[string][]string `json:"notes,omitempty"`
	// MovedAt is when something moved last, and Until the time before which nothing had to (jobs.md §13.6).
	MovedAt int64 `json:"movedAt"`
	Until   int64 `json:"until,omitempty"`
	// Counted: the router said once that a big file is missing here.
	Counted bool `json:"counted,omitempty"`

	StartedAt int64               `json:"startedAt,omitempty"`
	EndedAt   int64               `json:"endedAt,omitempty"` // of the job, or of a start without one
	Lost      bool                `json:"lost,omitempty"`    // nobody saw the job's end
	Gone      bool                `json:"gone,omitempty"`    // and its folder is not there any more
	Well      bool                `json:"well,omitempty"`    // it ended by itself with exit code 0
	Why       string              `json:"why,omitempty"`
	Text      string              `json:"text,omitempty"`
	Older     bool                `json:"older,omitempty"` // JobRef.OlderFiles, with State ended
	StoppedBy contract.JobStopper `json:"stoppedBy,omitempty"`
	EndSeq    int64               `json:"endSeq,omitempty"`
	// Databases are those that did not go with the results, with EndSeq.
	Databases *contract.JobDatabases `json:"databases,omitempty"`
	// Behind is JobRef.Behind.
	Behind *contract.JobResultStays `json:"behind,omitempty"`
	// Results are the space paths that the start named (jobs.md §13.12), and Sent is what became of them after the end. Went: nothing of
	// them waits any more.
	Results []string             `json:"results,omitempty"`
	Sent    *contract.JobResults `json:"sent,omitempty"`
	Went    bool                 `json:"went,omitempty"`
}

// results is JobRef.Results; nil: the start named none.
func (n *note) results() *contract.JobResults {
	if len(n.Results) == 0 || n.Sent != nil {
		return n.Sent
	}
	return &contract.JobResults{Named: n.Results}
}

func (n *note) isOver(step string) bool { return slices.Contains(n.Over, step) }

func (n *note) setOver(step string, over bool) (changed bool) {
	if n.isOver(step) == over {
		return false
	}
	// A new list each time: a copy of the note is being written meanwhile.
	n.Over = slices.DeleteFunc(slices.Clone(n.Over), func(s string) bool { return s == step })
	if over {
		n.Over = append(n.Over, step)
	}
	return true
}

// setNotes gives the notes of a step, or of the job's end, a new list. A copy of the note can be on its way to the disk.
func (n *note) setNotes(of string, notes []string) {
	all := map[string][]string{of: notes}
	for o, was := range n.Notes {
		if o != of {
			all[o] = was
		}
	}
	n.Notes = all
}

// step is the first one that is not over. In launching, and right before it, that is the setup.
func (n *note) step() string {
	for _, step := range []string{files, env, setup, data} {
		if !n.isOver(step) {
			return step
		}
	}
	return setup
}

// waitsFor is the JobWait of a start that waits: env only while the owner is asked, since a page asks him then. Values that come
// by themselves are files. The caller holds Starts.mu.
func (j *one) waitsFor() string {
	step := j.step()
	if step == env && !j.says[env].Asks {
		return files
	}
	return step
}

// canClose: the start needs no other computer any more.
func (n *note) canClose() bool { return n.isOver(files) && n.isOver(env) && n.isOver(data) }

// expired reports whether nothing moved for the time of the one clock.
func (n *note) expired(now time.Time) bool {
	return now.UnixMilli()-max(n.MovedAt, n.Until) > contract.RunWaitMaxMs
}

// moved begins the clock anew. One that is over stays over: at the wake after a long sleep everything moves at once, too late.
func (n *note) moved(now time.Time) {
	if !n.expired(now) {
		n.MovedAt = max(n.MovedAt, now.UnixMilli())
	}
}

func (s *Starts) path(id string) string { return filepath.Join(s.o.Notes, id+".json") }

const newNote = ".new" // behind the name of a note that is being written

// write puts a note on the disk so that it stays there. When that fails nothing of it is left, and what was there before is.
func (s *Starts) write(n note) (err error) {
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	to := s.path(n.JobID)
	tmp := to + newNote
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := ownfile.Replace(tmp, to); err != nil {
		return err
	}
	return syncFolder(s.o.Notes)
}

// empty leaves only the name of a note on the disk, for which a full one has room.
func (s *Starts) empty(id string) bool {
	f, err := os.OpenFile(s.path(id), os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return false
	}
	return errors.Join(f.Sync(), f.Close()) == nil
}

func syncFolder(dir string) error {
	if runtime.GOOS == "windows" { // a folder cannot be flushed there
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// read takes in the notes of the folder and what a program that was killed left of a write.
func (s *Starts) read() error {
	if err := os.MkdirAll(s.o.Notes, 0o700); err != nil {
		return err
	}
	list, err := os.ReadDir(s.o.Notes)
	if err != nil {
		return err
	}
	for _, e := range list {
		if strings.HasSuffix(e.Name(), ".json"+newNote) {
			_ = os.Remove(filepath.Join(s.o.Notes, e.Name()))
			continue
		}
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !contract.IsJobID(id) {
			continue
		}
		b, err := ownfile.Read(filepath.Join(s.o.Notes, e.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var n note
		if st, err := e.Info(); len(b) == 0 && err == nil { // empty did it: the start is over, and its end had no room
			s.all[id] = &one{note: note{V: 1, JobID: id, State: refused, Why: string(contract.JobStartOver), EndedAt: st.ModTime().UnixMilli()},
				says: map[string]said{}, resumed: true, disk: refused, over: closed}
			continue
		}
		if err := json.Unmarshal(b, &n); err != nil || n.JobID != id || n.V != 1 {
			s.o.Logger.Error("the note of a start is none, so its id is refused", "job", id) // Handle finds the file
			continue
		}
		s.all[id] = &one{note: n, says: map[string]said{}, resumed: true, disk: n.State, over: closed}
	}
	return nil
}

// closed is a channel of something that is over.
var closed = func() chan struct{} { c := make(chan struct{}); close(c); return c }()
