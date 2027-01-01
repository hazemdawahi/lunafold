package cli

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
	started "github.com/hazemdawahi/lunafold/app/internal/runtime/asked"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// noteAsked writes a start down before it goes out, when it can wait on its server for the owner's yes to .env values: the daemon
// then sees that it waits, and `lunafold yes` asks (trust.md §12). Without the note only `lunafold jobs` says it.
func (c *caller) noteAsked(ctx context.Context, order contract.Signed) {
	var t contract.StartText
	if json.Unmarshal([]byte(order.Text), &t) != nil || t.WithoutEnv {
		return
	}
	if _, again := c.noted.LoadOrStore(t.Job, true); again { // the same start once more, after an answer that was lost
		return
	}
	cfg, err := c.config()
	if err != nil {
		return
	}
	i := slices.IndexFunc(cfg.Spaces, func(s contract.LocalSpace) bool { return s.SpaceID == t.SpaceID })
	if i < 0 {
		return
	}
	v, err := c.e.valuesComputer(ctx)
	if err != nil {
		return
	}
	p, err := v.ProjectOf(ctx, cfg.Spaces[i], t.Cwd)
	if err != nil || !started.Needs(c.book.List(), t.To, p) {
		return
	}
	_ = started.Keep(c.e.paths().StateDir, started.Start{JobID: t.Job, DeviceID: t.To, Project: p, Name: tools.NameOfCommand(t.Command), Agent: t.Agent, At: t.At})
}

// askValues asks for the .env values that a job of this computer waits for on a server, each project of a server once. After a no
// it never asks for these jobs again.
func askValues(ctx context.Context, e *Env, d *signing.Disk, a *yes.Asker) (did bool, err error) {
	state := e.paths().StateDir
	starts := started.List(state)
	if len(starts) == 0 {
		return false, nil
	}
	api, _, err := e.api(ctx)
	if err != nil {
		return false, err
	}
	said, err := tools.NewSigned(api, d).Reports(ctx)
	if err != nil {
		return false, err
	}
	for {
		waits, over := started.Look(starts, d.List(), said, e.Now().UnixMilli())
		started.Forget(state, over...)
		if len(waits) == 0 {
			return did, nil
		}
		one := waits[0]
		same := func(s started.Start) bool { return s.DeviceID == one.DeviceID && s.Project == one.Project }
		server, _ := machineOf(d.List(), one.DeviceID)
		q := yes.Question{Lines: []string{restore.Clean(one.Name) + " waits on " + server.Name + " for them."}}
		if one.Agent != "" {
			q.Asked = yes.Name(one.Agent) + " on this computer asked at " + e.words().At(one.At) + "."
		}
		done, err := mayUse(ctx, d, a, server, &one.Project, true, q)
		if errors.Is(err, yes.ErrNo) {
			started.Forget(state, slices.DeleteFunc(slices.Clone(waits), func(s started.Start) bool { return !same(s) })...)
			done = "The command goes on waiting there. To end it: lunafold jobs stop " + one.JobID
		} else if err != nil {
			return true, err
		}
		did, starts = true, slices.DeleteFunc(starts, same)
		a.Tell(done)
	}
}
