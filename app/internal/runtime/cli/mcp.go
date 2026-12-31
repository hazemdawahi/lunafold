package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
)

// runMCP is `lunafold mcp`, the tool server that an agent starts beside itself. In a run of Lunafold's own it opens no Keychain
// and knows its session only from the file of its run (jobs.md §7). On a computer it serves the tools that start commands on
// the owner's other machines (§14).
func runMCP(ctx context.Context, e *Env, args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--not-kept" {
		return usageError{"expected nothing or --not-kept"}
	}
	path := e.getenv(contract.JobRunEnv)
	if path == "" {
		if len(args) == 1 || e.getenv(runner.EnvData) != "" {
			return errors.New("only an agent that Lunafold runs starts this: " + contract.JobRunEnv + " is not set")
		}
		there := e.there(ctx, false)
		defer there.Close()
		return tools.Serve(ctx, e.Stdin, e.Stdout, tools.Options{There: there, Version: e.Version, Sleeping: e.sleeping()})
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
