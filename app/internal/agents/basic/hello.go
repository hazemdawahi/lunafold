package basic

import (
	"context"
	"errors"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// HelloResult is what an agent says of itself.
type HelloResult = profiles.HelloResult

// Hello asks the agent of o.Profile who it is, with the environment that its sessions get (agent-profiles.md §11.4). An
// agent of the list must be the version that Lunafold installed.
func Hello(ctx context.Context, o Options) (HelloResult, error) {
	a, err := New(o)
	if err != nil {
		return HelloResult{}, err
	}
	return a.hello(ctx)
}

// Hello is Hello for an adapter that is there already: it knows the agent's modes and its sign-in from then on.
func (a *Adapter) Hello(ctx context.Context) (HelloResult, error) { return a.hello(ctx) }

func (a *Adapter) hello(ctx context.Context) (HelloResult, error) {
	o, err := a.connection(ctx)
	if err != nil {
		return HelloResult{}, err
	}
	r, err := profiles.Hello(ctx, o)
	if no, ok := errors.AsType[*contract.ACPError](err); ok && signIn(&rpcError{Code: no.Code, Message: no.Message, Data: no.Data}).Code == acpAuthRequired {
		r.NeedsSignIn, err = true, nil // in the agent's own words
	}
	if err != nil {
		return r, a.notStarted("%s", a.o.Text(err.Error()))
	}
	if l := a.o.Profile.Listed; l != nil && l.OtherVersion(r.Version) != "" {
		return r, a.notStarted(otherVersion, l.OtherVersion(r.Version), l.Version)
	}
	a.wantsSignIn(r.NeedsSignIn)
	if r.Opened {
		a.names(r.Modes)
	}
	return r, nil
}

// connection is how the agent starts for a hello or a sign-in: as for a session, but in no project.
func (a *Adapter) connection(ctx context.Context) (profiles.HelloOptions, error) {
	env, err := a.env(ctx, contract.SpawnOptions{})
	return profiles.HelloOptions{Argv: slices.Concat(a.o.Argv, a.o.Profile.ACP.Args), Env: env, Version: a.o.Version}, err
}

const otherVersion = "it says that it is version %s, and Lunafold installed version %s"

// SignedOut reports whether the last start of the agent asked for a sign-in.
func (a *Adapter) SignedOut() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.signedOut
}

// wantsSignIn notes whether the last start of an agent asked for a sign-in: one of the list has no other way to say it.
func (a *Adapter) wantsSignIn(yes bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.signedOut, a.askAgain = yes, true
}
