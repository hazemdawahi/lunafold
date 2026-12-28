package cli

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
)

// runRunning is `lunafold __running`, which setup asks before an uninstall: the commands of other computers that run on this
// one now, from its own folder and without the daemon (jobs.md §14.6). It reads no output, which can be long.
func runRunning(ctx context.Context, e *Env, _ []string) error {
	type job struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	st, dir, err := e.jobStore()
	if err != nil {
		return err
	}
	ids, err := jobs.Unended(dir)
	if err != nil {
		return err
	}
	list := []job{}
	for _, id := range ids {
		if j, err := lookAtJob(ctx, dir, id); err == nil && j.State == contract.JobRunning && j.SessionID == nil {
			list = append(list, job{id, tools.NameOfCommand(filepath.ToSlash(st.Mask(j, j.Command)))})
		}
	}
	return e.printJSON(map[string][]job{"jobs": list})
}

// lookAtJob asks again when there is no answer: Windows can refuse a file for a moment (jobs.md §2.1), and after a wrong no the
// uninstall would end the command.
func lookAtJob(ctx context.Context, dir, id string) (j contract.Job, err error) {
	for n := 0; ; n++ {
		f, err := jobs.Open(dir, id)
		if err == nil {
			j, err = f.Look()
			f.Close()
		}
		if err == nil || errors.Is(err, fs.ErrNotExist) || n == 2 {
			return j, err
		}
		select {
		case <-time.After(contract.JobScanMs * time.Millisecond):
		case <-ctx.Done():
			return j, ctx.Err()
		}
	}
}
