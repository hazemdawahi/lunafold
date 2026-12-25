package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
)

// keysDir has a file for each key that the owner gave for an agent of this server. Only root reads it.
func keysDir(data string) string { return filepath.Join(data, "keys") }

// agentOptions are how this server keeps its agents, for the runner and for a sign-in beside it. text takes secrets out.
func agentOptions(o Options, data, home string, owner *contract.FileOwner, text func(string) string, keep func([]string)) manager.Options {
	dir := o.ManifestDir
	if dir == "" {
		dir = manifestDir
	}
	return manager.Options{Folders: manager.OnMachine(data), Role: contract.DeviceMachine, OnAComputer: o.Env.Provider == "local", Lockfiles: dir, Home: home, Owner: owner,
		Path: os.Getenv("PATH"), Version: o.Version, Text: text, Keys: manager.KeysFrom(secrets.FileStore{Dir: keysDir(data)}, keep)}
}

// AgentsHere is how this server keeps its agents, for a command beside its runner (`lunafold agent`). It waits until the
// runner is ready, since the agents' home can still move before that; waiting is called once when it has to.
func AgentsHere(ctx context.Context, o Options, waiting func()) (manager.Options, error) {
	r := &runner{o: o, env: o.Env, data: o.Env.Data}
	ctx, cancel := context.WithTimeout(ctx, contract.AgentSetUpWaitMs*time.Millisecond)
	defer cancel()
	for first := true; ; first = false {
		h, err := readHealth(r.healthPath())
		if err == nil && h.AgentHome != "" && h.State == StateReady && h.age(time.Now()) <= healthMaxAge {
			_ = setNoCoreDumps() // as at a sign-in to Claude: a key goes through this process
			redact := func(s string) string { s, _ = agentstate.RedactText(s); return s }
			return agentOptions(o, r.data, h.AgentHome, r.fileOwner(), redact, nil), nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return manager.Options{}, err
		}
		if first && waiting != nil {
			waiting()
		}
		select {
		case <-ctx.Done():
			return manager.Options{}, contract.NewError(contract.CodeUnavailable, "Lunafold on this server is not ready: `docker logs lunafold-machine` says why")
		case <-time.After(signInLook):
		}
	}
}

// KeyStore keeps the keys of this server's agents.
func KeyStore(env Env) contract.SecretStore { return secrets.FileStore{Dir: keysDir(env.Data)} }

// keepAgents gives a node that was just built its keeper of the agents that the owner added (agents.md §3.12). What was
// good before is there at once; the rest begins when this server is set up (serve).
func (r *runner) keepAgents(n *node.Node, home string) {
	if r.agents != nil {
		r.agents.Close()
	}
	o := agentOptions(r.o, r.data, home, r.fileOwner(), n.RedactText, r.keepSecret)
	o.First, o.Node, o.Worked, o.Changed = n.Adapter.Kind(), n, n.Engine.ClearAuthFailureOf, n.Engine.RefreshStatus
	o.Handover, o.Clock, o.Logger, o.Rests = n.Engine.BuildHandover, r.clock, r.log.With("component", "agents"), r.resting
	o.Note = func() string { return r.gpu.told() }
	agents := manager.New(o)
	r.mu.Lock()
	r.agents = agents
	r.mu.Unlock()
	n.Keep(agents)
}
