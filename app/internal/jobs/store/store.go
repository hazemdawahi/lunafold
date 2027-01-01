// Package store reads and ends the jobs of a folder (contracts/jobs.md §5, §6, §11), in this process or through a helper
// that runs as another user, and has the words for them (§7, §9).
package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/progress"
)

// Options are what a store has to know beside its folder.
type Options struct {
	Secrets []string // the asking program's own: replaced in every text that leaves the folder
	Spaces  []string // the folders of the device's spaces, for the values of environment files
	// Fresh gives Secrets and Spaces anew where they can change: New asks at each text, Connect at each new helper. nil: they
	// stay as they are.
	Fresh func() (secrets, spaces []string)
	Now   func() time.Time // nil: time.Now
	Log   *slog.Logger     // nil: none
	// Owner is for Connect: whose the folder is. The helper is then started as root and becomes this user itself (become). nil:
	// it stays who it is.
	Owner *contract.FileOwner
}

func (o Options) fresh() (secrets, spaces []string) {
	if o.Fresh != nil {
		return o.Fresh()
	}
	return o.Secrets, o.Spaces
}

// Store is a contract.JobStore in this process, which runs as the folder's user. It writes nothing into the folder of a
// job but what jobs.Folder does for Stop, Seen and NoteCounts.
type Store struct {
	jobs string
	o    Options
	// seen: two calls of one tool server that note what a session read must not take each other's back.
	seen sync.Mutex

	mu    sync.Mutex
	known map[string]*known
}

var _ contract.JobStore = (*Store)(nil)

// known is a folder as the store saw it last.
type known struct {
	job    *contract.Job // nil when the folder does not count
	looked looked
	// name is the short name of command, which is masked once: the values of the environment files are read for that.
	name, command string
	// at is the time of the folder when it was opened. A job that is over changes only by a new file in its folder, so with
	// still it is not opened again before that time changes: Watch looks once a second, for months.
	at     time.Time
	still  bool
	logged bool
}

// New is the store of the folder of all jobs. The folder need not be there yet.
func New(jobs string, o Options) *Store {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &Store{jobs: jobs, o: o, known: map[string]*known{}}
}

// open opens the folder of a job, not_found without one.
func (s *Store) open(jobID string) (*jobs.Folder, error) {
	f, err := jobs.Open(s.jobs, jobID)
	return f, notFound(err)
}

func notFound(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return contract.NewError(contract.CodeNotFound, "there is no such command")
	}
	return err
}

// List returns every job, the newest first. What a job's record says of its command stands there as it is, cut where it is
// too long: whoever shows it masks it (Words). Nobody changes what a returned job points to.
func (s *Store) List(ctx context.Context) ([]contract.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids, err := jobs.All(s.jobs)
	if err != nil {
		return nil, err
	}
	now := make(map[string]*known, len(ids))
	list := []contract.Job{}
	for _, id := range ids {
		k := s.known[id]
		if k == nil {
			k = &known{looked: looked{count: progress.New(contract.JobFormsMax)}}
			s.known[id] = k // a look that ends too early goes on here the next time
		}
		if !s.see(ctx, id, k) {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		now[id] = k
		if k.job != nil {
			list = append(list, *k.job)
		}
	}
	s.known = now
	return list, nil
}

// see brings what is known of a folder up to now, false when it is gone.
func (s *Store) see(ctx context.Context, id string, k *known) bool {
	st, err := os.Lstat(filepath.Join(s.jobs, id))
	if err != nil {
		return false
	}
	if k.still && k.at.Equal(st.ModTime()) {
		return true
	}
	before := time.Now()
	job, err := s.look(ctx, id, k)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	k.at = st.ModTime()
	if err != nil {
		if k.still = !passing(err); k.still {
			k.job = nil
		} // else what is known of it stands: a job that runs would be over for a moment, and a computer that is held for it falls asleep
		if !k.logged {
			s.o.Log.Warn("a job's folder does not count", "err", err)
			k.logged = true
		}
		return true
	}
	// Two changes that follow each other at once can have the same time, so a folder that changed just now is opened again.
	k.job = job
	k.still = k.job.State != contract.JobRunning && before.Sub(k.at) > contract.JobScanMs*time.Millisecond && ctx.Err() == nil
	return true
}

// passing reports whether the system failed, as with too many open files, and not the folder.
func passing(err error) bool {
	var no syscall.Errno
	return errors.As(err, &no) && !errors.Is(err, fs.ErrNotExist)
}

// look opens a job and goes on through its output.
func (s *Store) look(ctx context.Context, id string, k *known) (*contract.Job, error) {
	f, err := jobs.Open(s.jobs, id)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	j, err := f.Look()
	if err != nil {
		return nil, err
	}
	l := &k.looked
	_, j.Filter = jobs.CutFilter(jobs.Words(j.Command))
	if k.command != j.Command {
		k.command, k.name = j.Command, publicName(s.Mask(j, j.Command))
	}
	j.Name = k.name
	n := l.counts(0)
	if o, err := openOutput(f); err == nil {
		defer o.close()
		over := j.State != contract.JobRunning
		var noted *contract.JobCounts
		if over {
			noted = f.Counts()
		}
		if noted != nil && noted.Size == o.size {
			n = *noted
		} else {
			l.look(ctx, o, over, s.mask(j))
			n = l.counts(o.size)
			// A short output is read as fast as its counts. The command of a lost job can go on, and is no reason to write each
			// second.
			if over && !l.noted && l.next == o.size && o.size > contract.JobToolChars {
				l.noted = true
				_ = f.NoteCounts(n) // on a full disk nobody has them, and the next store reads it all again
			}
		}
	} else if passing(err) {
		return nil, err
	}
	j.Bytes, j.Lines, j.FailEnd, j.Done, j.Total, j.Tests = n.Size, n.Lines, n.End, n.Done, n.Total, n.Tests
	if n.First > 0 {
		j.FailLines = []int64{n.First, n.Last}
	}
	j.Failed = failed(j)
	// Each record can be as long as jobRecordMaxBytes, and one list holds them all.
	j.Masked = nil
	if j.Line = ""; len(j.Command) > contract.JobToolChars {
		j.Command = strings.ToValidUTF8(j.Command[:contract.JobToolChars], "")
	}
	if b, err := contract.Marshal(j); err != nil || len(b) > 10*contract.JobToolChars { // that text can have six bytes for one
		return nil, fmt.Errorf("%s: its records say too much for a list", id)
	}
	return &j, nil
}

// Read returns a part of a job's output, masked and without control codes: with Find the lines that hold it, each behind
// the byte it begins at.
func (s *Store) Read(ctx context.Context, jobID string, r contract.JobRead) (contract.JobOutput, error) {
	var out contract.JobOutput
	err := s.output(jobID, func(o *output, j contract.Job) (err error) {
		o.runs = j.State == contract.JobRunning
		out, err = o.read(ctx, r, s.masker(j))
		return err
	})
	return out, err
}

// Failure is the byte at which the first line begins that has a failure behind the byte from: where to begin when the
// output since then is too long to show. It is from when there is none.
func (s *Store) Failure(ctx context.Context, jobID string, from int64) (int64, error) {
	l := looked{after: from, at: from}
	err := s.output(jobID, func(o *output, j contract.Job) error {
		l.next = o.lineStart(from)
		l.look(ctx, o, j.State != contract.JobRunning, s.mask(j))
		return ctx.Err()
	})
	return l.at, err
}

// Percent is how many whole percent of total are done, -1 without a total: a count is news only when this moved (jobs.md §10).
func Percent(done, total int64) int64 {
	if total < 1 {
		return -1
	}
	return 100 * done / total
}

func (s *Store) output(jobID string, do func(*output, contract.Job) error) error {
	f, err := s.open(jobID)
	if err != nil {
		return err
	}
	defer f.Close()
	j, err := f.Look()
	if err != nil {
		return notFound(err)
	}
	o, err := openOutput(f)
	if err != nil {
		return err
	}
	defer o.close()
	return do(o, j)
}

// Project is the folder with .git around a folder, not above its space; with none it is the folder itself (jobs.md §6.5).
func Project(dir, space string) string {
	for at := dir; ; at = filepath.Dir(at) {
		if _, err := os.Lstat(filepath.Join(at, ".git")); err == nil {
			return at
		}
		if at == space || at == filepath.Dir(at) {
			return dir
		}
	}
}

// Mask takes the control codes and then what is secret out of a text that belongs to a job, such as its command.
func (s *Store) Mask(j contract.Job, text string) string {
	return s.masker(j).mask(uncoded([]byte(text)))
}

// mask is what masks the text of a job. It reads the environment files at its first call: most outputs have no failure, and
// are never masked.
func (s *Store) mask(j contract.Job) func(string) string {
	m := sync.OnceValue(func() masking { return s.masker(j) })
	return func(text string) string { return m().mask(text) }
}

// Stop asks the jobs to end and returns once they have, or when ctx ends; nil ids: every job that runs.
func (s *Store) Stop(ctx context.Context, jobIDs []string, by contract.JobStopper, grace time.Duration) error {
	return jobs.StopJobs(ctx, s.jobs, jobIDs, by, grace)
}

// Seen adds to what a session has read of a job. It never goes back.
func (s *Store) Seen(_ context.Context, jobID, sessionID string, seen contract.JobSeen) error {
	s.seen.Lock()
	defer s.seen.Unlock()
	f, err := s.open(jobID)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Seen(sessionID, seen)
}

// Watch calls changed when a job started, ended, went, was read or went quiet, at most once per JobScanMs, until ctx ends.
// The end of the command itself is one too, and so are somebody's wish for the job's end and each whole percent of its count.
// The first time it does so for the jobs that are there: what changed since the caller's last List is not lost.
func (s *Store) Watch(ctx context.Context, changed func()) error {
	tick := time.NewTicker(contract.JobScanMs * time.Millisecond)
	defer tick.Stop()
	last, logged := map[string]string{}, false
	for {
		list, err := s.List(ctx)
		now := map[string]string{}
		for _, j := range list {
			now[j.JobID] = fmt.Sprint(j.State, j.Main != nil, j.Quiet(s.o.Now()), j.Seen, j.StopAsked, Percent(j.Done, j.Total))
		}
		switch {
		case err != nil && !logged && ctx.Err() == nil:
			s.o.Log.Warn("the jobs cannot be read", "err", err)
			logged = true
		case err == nil && !maps.Equal(last, now):
			last, logged = now, false
			changed()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
