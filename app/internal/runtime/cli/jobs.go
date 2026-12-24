package cli

import (
	"context"
	"errors"
	"fmt"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
)

// runJobs is `lunafold jobs`, `lunafold jobs read <name>` and `lunafold jobs stop <name>` (jobs.md §7): the commands of
// agents that Lunafold keeps on this machine, over all projects. It reads their folder itself, so it needs no daemon.
// Not switched on, and not in the list of `lunafold help`.
func runJobs(ctx context.Context, e *Env, args []string) error {
	do, name := "", ""
	switch {
	case len(args) == 1 && args[0] == "--json":
		do = args[0]
	case len(args) > 1 && (args[0] == "read" || args[0] == "stop"):
		do, name = args[0], strings.Join(args[1:], " ")
	case len(args) > 0:
		return usageError{"expected nothing, --json, read <name> or stop <name>"}
	}
	dir, err := e.jobsFolder()
	if err != nil {
		return err
	}
	o := store.Options{Secrets: store.EnvSecrets(e.Environ), Now: e.Now}
	if cfg, err := e.loadConfig(); err == nil {
		for _, s := range cfg.Spaces {
			o.Spaces = append(o.Spaces, s.Path)
		}
	}
	st := store.New(dir, o)
	list, err := st.List(ctx)
	if err != nil {
		return err
	}
	store.RunningFirst(list)
	words := e.jobWords(st)
	show := func(list ...contract.Job) {
		for _, j := range list {
			folder := j.Cwd
			if rel, err := filepath.Rel(e.Home, folder); err == nil && filepath.IsLocal(rel) {
				folder = filepath.Join("~", rel)
			}
			e.printf("%s\n", words().Line(j, folder))
		}
	}
	switch do {
	case "":
		if len(list) == 0 {
			e.printf("no commands\n")
		}
		show(list...)
		return nil
	case "--json":
		return e.printJobs(words(), list)
	}

	var named, running []contract.Job
	for _, j := range list {
		if j.JobID != name && bare(j.Command) != bare(name) {
			continue
		}
		named = append(named, j)
		if j.State == contract.JobRunning {
			running = append(running, j)
		}
	}
	switch {
	case len(named) == 0:
		return fmt.Errorf("no command is called %q here: `lunafold jobs` lists them", name)
	case do == "read":
		show(named[0]) // the newest: reading another one does no harm, and the line says which it is
		out, err := st.Read(ctx, named[0].JobID, contract.JobRead{})
		if err != nil {
			return err
		}
		e.printf("%s", out.Text)
		if out.Text != "" && !strings.HasSuffix(out.Text, "\n") {
			e.printf("\n")
		}
		if out.From > 0 {
			e.printf("(the last part of %d bytes: all of it, as it was printed, is in %s)\n", out.Size, filepath.Join(dir, named[0].JobID, "out.log"))
		}
		return nil
	case len(running) == 0:
		show(named[0])
		return nil
	case len(running) > 1:
		show(running...)
		return errors.New("nothing was ended: more than one of them has this name, so say which one by its id")
	}
	id := running[0].JobID
	if err := st.Stop(ctx, []string{id}, contract.JobStopperOwner, contract.JobStopGraceMs*time.Millisecond); err != nil {
		return err
	}
	if list, err = st.List(ctx); err != nil {
		return err
	}
	for _, j := range list {
		if j.JobID == id {
			show(j)
			return nil
		}
	}
	e.printf("%s: stopped\n", id) // a short one leaves no folder
	return nil
}

// bare is a command without its quotes, which the owner's shell takes away when he types it, and without spaces that do
// not count.
func bare(command string) string {
	return strings.Join(strings.Fields(strings.NewReplacer(`"`, "", `'`, "").Replace(command)), " ")
}

// jobsFolder is where the commands are that the owner sees here (jobs.md §2.1).
func (e *Env) jobsFolder() (string, error) {
	data := e.getenv(runner.EnvData)
	if data == "" {
		return filepath.Join(e.paths().Root, "jobs"), nil
	}
	me, err := user.Current()
	if err != nil {
		return "", err
	}
	if me.Uid == "0" {
		return "", errors.New("on a server the commands belong to the user of the agents: run this as that user, not as root")
	}
	return filepath.Join(data, "jobs", me.Username), nil
}

func (e *Env) jobWords(st *store.Store) func() store.Words {
	booted, _ := store.BootedAt() // unknown: of a lost command the words then say when it was last heard of
	return func() store.Words { return store.Words{Now: e.Now(), Booted: booted, Mask: st.Mask} }
}

func (e *Env) printJobs(words store.Words, list []contract.Job) error {
	type job struct {
		JobID       string              `json:"jobId"`
		Command     string              `json:"command"`
		Cwd         string              `json:"cwd"`
		SessionID   *string             `json:"sessionId"`
		Agent       *string             `json:"agent"`
		State       contract.JobState   `json:"state"`
		StartedAt   int64               `json:"startedAt"`
		EndedAt     *int64              `json:"endedAt"`
		ExitCode    *int64              `json:"exitCode"`
		StoppedBy   contract.JobStopper `json:"stoppedBy,omitempty"`
		OutOfMemory bool                `json:"outOfMemory,omitempty"`
		Failed      bool                `json:"failed,omitempty"`
		FailureLine int64               `json:"failureLine,omitempty"`
		QuietSince  int64               `json:"quietSince,omitempty"`
		Lines       int64               `json:"lines"`
		Bytes       int64               `json:"bytes"`
	}
	out := []job{}
	for _, j := range list {
		o := job{JobID: j.JobID, Command: words.Command(j), Cwd: j.Cwd, SessionID: j.SessionID, Agent: j.Agent, State: j.State,
			StartedAt: j.StartedAt, Failed: j.Failed, Lines: j.Lines, Bytes: j.Bytes}
		if j.State != contract.JobRunning {
			at := store.EndedAt(j)
			o.EndedAt = &at
		}
		if j.End != nil {
			o.ExitCode, o.StoppedBy, o.OutOfMemory = j.End.ExitCode, j.End.StoppedBy, j.End.OutOfMemory
		}
		if len(j.FailLines) > 0 {
			o.FailureLine = j.FailLines[0]
		}
		if j.Quiet(e.Now()) {
			o.QuietSince = j.WorkedAt
		}
		out = append(out, o)
	}
	return e.printJSON(map[string]any{"jobs": out})
}

// runMCP is `lunafold mcp`, the tool server that an agent starts beside itself (jobs.md §7). It opens no Keychain and
// knows its session only from the file of its run.
func runMCP(ctx context.Context, e *Env, args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--not-kept" {
		return usageError{"expected nothing or --not-kept"}
	}
	path := e.getenv(contract.JobRunEnv)
	if path == "" {
		return errors.New("only an agent that Lunafold runs starts this: " + contract.JobRunEnv + " is not set")
	}
	run, err := jobs.OpenRun(path)
	if err != nil {
		return fmt.Errorf("the run of this agent: %w", err)
	}
	defer run.Close()
	rec, err := run.Record()
	if err != nil {
		return err
	}
	st := store.New(rec.Jobs, store.Options{Secrets: store.EnvSecrets(e.Environ), Spaces: []string{rec.Space}, Now: e.Now})
	return tools.Serve(ctx, e.Stdin, e.Stdout, tools.Options{Store: st, Failure: st.Failure, Run: run, NotKept: len(args) == 1,
		Words: e.jobWords(st), Version: e.Version})
}
