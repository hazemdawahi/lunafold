package fakes

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ---------------------------------------------------------------------------------------------
// JobStore
// ---------------------------------------------------------------------------------------------

// JobStore is a contract.JobStore over the jobs that a test puts in. Stop ends a running job at once and records the call,
// Read masks nothing, and every change calls the watchers.
type JobStore struct {
	mu      sync.Mutex
	now     func() time.Time
	jobs    map[string]contract.Job
	outputs map[string]string
	watches map[int]func()
	watched int
	stops   []JobStopCall
	cleaned int
}

// JobStopCall is one JobStore.Stop call.
type JobStopCall struct {
	JobIDs []string
	By     contract.JobStopper
	Grace  time.Duration
}

var _ contract.JobStore = (*JobStore)(nil)

// NewJobStore returns a store without a job.
func NewJobStore(now func() time.Time) *JobStore {
	return &JobStore{now: now, jobs: map[string]contract.Job{}, outputs: map[string]string{}, watches: map[int]func(){}}
}

func (s *JobStore) change(f func()) {
	s.mu.Lock()
	f()
	watches := slices.Collect(maps.Values(s.watches))
	s.mu.Unlock()
	for _, changed := range watches {
		changed()
	}
}

// Put adds a job, or puts it in the place of the one with its id.
func (s *JobStore) Put(j contract.Job) { s.change(func() { s.jobs[j.JobID] = j }) }

// Change changes a job that is there in one step, so what a session reads of it meanwhile stays noted.
func (s *JobStore) Change(jobID string, f func(j *contract.Job)) {
	s.change(func() {
		j := s.jobs[jobID]
		f(&j)
		s.jobs[jobID] = j
	})
}

// SetOutput sets the output of a job that is there.
func (s *JobStore) SetOutput(jobID, text string) {
	s.change(func() {
		j := s.jobs[jobID]
		j.Bytes, j.Lines, j.WorkedAt = int64(len(text)), int64(strings.Count(text, "\n")), s.now().UnixMilli()
		s.jobs[jobID], s.outputs[jobID] = j, text
	})
}

// List returns the jobs, the newest first.
func (s *JobStore) List(context.Context) ([]contract.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.SortedFunc(maps.Values(s.jobs), func(a, b contract.Job) int { return strings.Compare(b.JobID, a.JobID) }), nil
}

// Read returns the output from r.From on, its lines with r.Find, or its last r.Max bytes.
func (s *JobStore) Read(_ context.Context, jobID string, r contract.JobRead) (contract.JobOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jobs[jobID]; !ok {
		return contract.JobOutput{}, contract.NewError(contract.CodeNotFound, "no such job")
	}
	text := s.outputs[jobID]
	size := int64(len(text))
	out := contract.JobOutput{To: size, Size: size}
	if r.Max == 0 {
		r.Max = contract.JobToolChars
	}
	switch {
	case r.From != nil:
		out.From = min(*r.From, size)
		out.To = min(out.From+int64(r.Max), size)
	case r.Find == "":
		out.From = max(0, size-int64(r.Max))
	default:
		for l := range strings.Lines(text) {
			if strings.Contains(l, r.Find) {
				out.Text += l
			}
		}
		return out, nil
	}
	out.Text = text[out.From:out.To]
	return out, nil
}

// Stop ends those of the jobs that run, every one with nil ids.
func (s *JobStore) Stop(_ context.Context, jobIDs []string, by contract.JobStopper, grace time.Duration) error {
	s.change(func() {
		s.stops = append(s.stops, JobStopCall{slices.Clone(jobIDs), by, grace})
		for id, j := range s.jobs {
			if j.State == contract.JobRunning && (jobIDs == nil || slices.Contains(jobIDs, id)) {
				code, now := int64(128+15), s.now().UnixMilli()
				j.State = contract.JobStopped
				j.StopAsked = &contract.JobStop{V: 1, By: by, GraceMs: grace.Milliseconds(), At: now}
				j.End = &contract.JobEnd{V: 1, EndedAt: now, ExitCode: &code, StoppedBy: by}
				s.jobs[id] = j
			}
		}
	})
	return nil
}

// Seen notes what a session has read.
func (s *JobStore) Seen(_ context.Context, jobID, sessionID string, seen contract.JobSeen) error {
	s.change(func() {
		j, ok := s.jobs[jobID]
		if !ok {
			return
		}
		was := j.SeenBy(sessionID)
		j.Seen = maps.Clone(j.Seen) // a job that List gave out stays as it was
		if j.Seen == nil {
			j.Seen = map[string]contract.JobSeen{}
		}
		j.Seen[contract.JobSeenKey(sessionID)] = was.With(seen)
		s.jobs[jobID] = j
	})
	return nil
}

// Watch calls changed at every change until ctx ends.
func (s *JobStore) Watch(ctx context.Context, changed func()) error {
	s.mu.Lock()
	s.watched++
	n := s.watched
	s.watches[n] = changed
	s.mu.Unlock()
	<-ctx.Done()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.watches, n)
	return ctx.Err()
}

// Clean counts its calls.
func (s *JobStore) Clean(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleaned++
	return nil
}

// Recorded returns the Stop calls and how many clean-ups ran.
func (s *JobStore) Recorded() (stops []JobStopCall, cleaned int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.stops), s.cleaned
}

// ---------------------------------------------------------------------------------------------
// CommandKeeper
// ---------------------------------------------------------------------------------------------

// CommandKeeper is an Adapter that is a contract.CommandKeeper too. KeepCommands records the run and adds the path of its
// file to the _meta as "run", or fails with KeepErr. PutBehind reads "putBehind" from the _meta of an update.
type CommandKeeper struct {
	*Adapter
	KeepErr error
	runs    []contract.JobRun
}

var _ contract.CommandKeeper = (*CommandKeeper)(nil)

// NewCommandKeeper returns NewAdapter's adapter whose commands are kept.
func NewCommandKeeper() *CommandKeeper { return &CommandKeeper{Adapter: NewAdapter()} }

func (k *CommandKeeper) KeepCommands(meta json.RawMessage, run contract.JobRun, _ string) (json.RawMessage, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.KeepErr != nil {
		return nil, k.KeepErr
	}
	k.runs = append(k.runs, run)
	m := map[string]any{}
	if len(meta) > 0 { // an adapter may have no _meta of its own
		if err := json.Unmarshal(meta, &m); err != nil {
			return nil, err
		}
	}
	m["run"] = run.File
	return contract.Marshal(m)
}

func (*CommandKeeper) PutBehind(update contract.AcpSessionUpdate) string {
	var u struct {
		Meta struct {
			PutBehind string `json:"putBehind"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(update, &u)
	return u.Meta.PutBehind
}

// Runs returns the runs that KeepCommands was given.
func (k *CommandKeeper) Runs() []contract.JobRun {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.runs)
}
