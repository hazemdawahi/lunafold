package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
)

// makeValues makes this machine's side of environment values (values.md §6). api is the client that enrolled; the device
// token is resolved by now. The ids of the last welcome come from welcome.json, since a machine often learns that it was
// removed before any welcome.
func (r *runner) makeValues(api routerapi.Client) {
	api.Token = r.tok.get
	last, _, _ := loadWelcome(filepath.Join(r.stateDir(), "welcome.json"))
	r.values = values.NewMachine(values.MachineDeps{Dir: filepath.Join(r.stateDir(), "values"), API: &api, Spaces: r.valuesSpaces,
		Projects: r.usedProjects, Owner: r.fileOwner(), DeploymentID: last.DeploymentID, DeviceID: last.DeviceID, Check: r.checkYes,
		Secrets: r.keepSecret, Clock: r.clock, Logger: slog.New(logsafe.Handler(r.log.Handler())).With("component", "values")})
}

// checkYes checks a yes of the owner to a project's values (values.md §5.5). Without a node no passkey of his is known.
func (r *runner) checkYes(y contract.ValuesYes) error {
	n := r.node()
	if n == nil {
		return errors.New("runner: no passkey of the owner is known yet")
	}
	return n.CheckValuesYes(y)
}

// keepSecret keeps given values out of the chats, events and tool results that leave this machine (values.md §6.7).
func (r *runner) keepSecret(values []string) {
	n := r.node()
	if n == nil {
		return // build tells the first node
	}
	if err := n.Tokenizer.SetSecrets(values); err != nil {
		r.log.Error("environment values may go out with a chat", "error", logsafe.Err(err))
	}
}

// valuesSpaces are the folders that environment files may be written to: none while file sync moves to new ones, since
// sessions still run in the old ones (restartSync asks again after it).
func (r *runner) valuesSpaces() []contract.LocalSpace {
	r.mu.Lock()
	moving := r.moving != nil
	r.mu.Unlock()
	if moving {
		return nil
	}
	return r.spaces()
}

// usedProjects are the lists of a server that has only the projects used on it, by space (values.md §6.1): none before its file
// sync has begun. nil: this machine has everything.
func (r *runner) usedProjects() map[string][]string {
	if !contract.ServerProjectLists || !r.o.BackgroundOnly {
		return nil
	}
	lists := map[string][]string{}
	if n := r.node(); n != nil {
		for _, s := range n.Syncer.Status() {
			if s.Projects != nil {
				lists[s.Namespace] = s.Projects
			}
		}
	}
	return lists
}

// startValues runs it until the node or the process stops.
func (r *runner) startValues(ctx, stop context.Context) {
	ctx, end := context.WithCancel(ctx)
	context.AfterFunc(stop, end)
	r.bg.Go(func() {
		defer end()
		r.values.Run(ctx)
	})
}

// onUnauthorized runs when the router refuses the device token. A machine that the owner removed empties its environment
// files first; the token goes only when that is done, so that the next start goes on where this one stopped.
func (r *runner) onUnauthorized(ctx context.Context) bool {
	if err := r.values.Removed(ctx); err != nil {
		r.log.Error("this machine was removed, and its environment files still hold values", "error", logsafe.Err(err))
		return false
	}
	again := r.tok.onUnauthorized(ctx)
	if r.otherHub {
		// What is open here still belongs to the last hub, and could be written again: Docker starts the program anew.
		exit := r.o.Exit
		if exit == nil {
			exit = os.Exit
		}
		exit(1)
		return false
	}
	return again
}
