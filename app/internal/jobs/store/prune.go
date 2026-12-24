package store

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// diskMaxBytes is what all jobs of a folder may take; a test sets it lower.
var diskMaxBytes int64 = contract.JobsDiskMaxBytes

// Clean is the clean-up of jobs.md §11: jobs that ended more than JobKeepDays ago, then the oldest ended ones while all of
// them take more than JobsDiskMaxBytes. A running job is never touched.
func (s *Store) Clean(ctx context.Context) error {
	now := s.o.Now()
	errs := jobs.Sweep(s.jobs, now.Add(-contract.JobCleanMs*time.Millisecond))
	ids, err := jobs.All(s.jobs)
	errs = errors.Join(errs, err)
	type over struct {
		contract.Job
		at   int64 // when it ended
		disk int64
	}
	var ended []over
	var total int64
	for _, id := range ids {
		if ctx.Err() != nil {
			return errors.Join(errs, ctx.Err())
		}
		f, err := jobs.Open(s.jobs, id)
		if err != nil {
			continue
		}
		j, lookErr := f.Look()
		disk := int64(0)
		if out, err := f.Output(); err == nil {
			if st, err := out.Stat(); err == nil { // what a file says that it has costs the others nothing
				disk = min(jobs.OnDisk(st), contract.JobOutputMaxBytes)
			}
			out.Close()
		}
		total += disk
		_, held, err := f.Keeper()
		f.Close()
		switch {
		case held || err != nil || passing(lookErr):
		case lookErr != nil: // no record that counts, and nobody keeps it: it is as old as its last change
			if st, err := os.Lstat(filepath.Join(s.jobs, id)); err == nil {
				j = contract.Job{JobRecord: contract.JobRecord{JobID: id}}
				ended = append(ended, over{j, st.ModTime().UnixMilli(), disk})
			}
		default:
			ended = append(ended, over{j, EndedAt(j), disk})
		}
	}
	slices.SortFunc(ended, func(a, b over) int { return cmp.Compare(a.at, b.at) })
	for _, j := range ended {
		if j.at >= now.Add(-contract.JobKeepDays*24*time.Hour).UnixMilli() && total <= diskMaxBytes {
			break
		}
		// Only a file that the agent named after its own id of the command: any other one may be somebody's work.
		if j.Copy != nil && j.AgentTaskID != "" && filepath.Base(j.Copy.Path) == j.AgentTaskID+".output" {
			_ = empty(*j.Copy) // most often it is gone, or another file by now
		}
		if err := s.remove(j.JobID); err != nil {
			errs = errors.Join(errs, err)
			continue
		}
		total -= j.disk
	}
	return errs
}

func (s *Store) remove(id string) error {
	f, err := jobs.Open(s.jobs, id)
	if err == nil {
		defer f.Close()
		err = f.Remove()
	}
	if errors.Is(err, fs.ErrNotExist) { // somebody else was first
		return nil
	}
	return err
}
