package engine

import (
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Agent is one kind of agent of this device: its adapter, and the sync of its state (nil: none).
type Agent struct {
	Adapter contract.AgentAdapter
	State   contract.AgentStateSync
}

// Kind is the agent's id, "" without an adapter.
func (a Agent) Kind() string {
	if a.Adapter == nil {
		return ""
	}
	return a.Adapter.Kind()
}

// namespace is the one of the agent's state, "" without an adapter.
func (a Agent) namespace() string {
	if a.Adapter == nil {
		return ""
	}
	return contract.AgentNamespace(a.Adapter.Kind())
}

// AddAgent makes one more kind of agent known here: sessions of its kind start and go on from now on. invalid_state: an
// agent of that kind is here already.
func (e *Engine) AddAgent(a Agent) error {
	if a.Kind() == "" {
		return contract.NewError(contract.CodeInvalidRequest, "an agent needs an adapter")
	}
	e.mu.Lock()
	if slices.ContainsFunc(e.kinds, func(k Agent) bool { return k.Kind() == a.Kind() }) {
		e.mu.Unlock()
		return contract.Errorf(contract.CodeInvalidState, "agent %q is here already", a.Kind())
	}
	e.kinds = append(slices.Clone(e.kinds), a)
	e.mu.Unlock()
	e.kickStatus()
	e.kickRegistrations()
	return nil
}

// RemoveAgent forgets a kind of agent: nothing of it starts here any more. The agent of Deps always stays. invalid_state: a session of it runs here or is
// being created, and has to go first.
func (e *Engine) RemoveAgent(kind string) error {
	if kind == e.first().Kind() {
		return contract.NewError(contract.CodeInvalidRequest, "this agent cannot be removed")
	}
	e.mu.Lock()
	for _, s := range e.sessions {
		if s.ag.Kind() == kind {
			e.mu.Unlock()
			return contract.NewError(contract.CodeInvalidState, "a session of this agent runs here")
		}
	}
	for _, c := range e.creating {
		if c.agent == kind {
			e.mu.Unlock()
			return contract.NewError(contract.CodeInvalidState, "a session of this agent starts here")
		}
	}
	e.kinds = slices.DeleteFunc(slices.Clone(e.kinds), func(k Agent) bool { return k.Kind() == kind })
	delete(e.authFail, kind)
	delete(e.authSince, kind)
	delete(e.outAtStart, kind)
	delete(e.retired, kind)
	e.mu.Unlock()
	e.kickStatus()
	return nil
}

// ReleaseAgent makes way for RemoveAgent, whatever runs of the kind: nothing of it starts any more, a reply that runs is
// stopped, and its sessions go back to the router with all they have. It returns once they went, those that were still
// starting too.
func (e *Engine) ReleaseAgent(kind string) error {
	if kind == e.first().Kind() {
		return contract.NewError(contract.CodeInvalidRequest, "this agent cannot be removed")
	}
	for {
		var wg sync.WaitGroup
		busy := false
		e.mu.Lock()
		e.retired[kind] = true
		for _, c := range e.creating {
			busy = busy || c.agent == kind
		}
		for _, s := range e.sessions {
			if s.ag.Kind() == kind {
				busy = true
				wg.Go(func() { s.release(contract.ContinuationNone, 0, true) })
			}
		}
		e.mu.Unlock()
		wg.Wait()
		if !busy {
			return nil
		}
		if err := e.sleep(e.runCtx(), 200*time.Millisecond); err != nil {
			return err
		}
	}
}

// agentToStart is agentOfKind for a session that starts or goes on here: one that leaves is none.
func (e *Engine) agentToStart(kind string) (Agent, bool) {
	ag, ok := e.agentOfKind(kind)
	e.mu.Lock()
	defer e.mu.Unlock()
	return ag, ok && !e.retired[kind]
}

// Agents are the agents of this device, the one of Deps first.
func (e *Engine) Agents() []Agent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.kinds)
}

// first is the agent of Deps: the one that is always here, and whose sessions the terminals of this device have.
func (e *Engine) first() Agent { return Agent{Adapter: e.d.Adapter, State: e.d.Agent} }

// agentOfKind is the agent of kind, false when this device does not have it.
func (e *Engine) agentOfKind(kind string) (Agent, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := slices.IndexFunc(e.kinds, func(a Agent) bool { return a.Kind() != "" && a.Kind() == kind })
	if i < 0 {
		return Agent{}, false
	}
	return e.kinds[i], true
}

// AdapterOf is the adapter of a kind of agent, false when this device does not have it.
func (e *Engine) AdapterOf(kind string) (contract.AgentAdapter, bool) {
	a, ok := e.agentOfKind(kind)
	return a.Adapter, ok
}

// agentOf is the agent of the session sid: the one that its session here was made with, else the one that has its files
// here, else the one of Deps.
func (e *Engine) agentOf(sid string) Agent {
	if s := e.session(sid); s != nil {
		return s.ag
	}
	for _, a := range e.Agents()[1:] {
		if _, err := a.Adapter.Locate(e.runCtx(), sid); err == nil {
			return a
		}
	}
	return e.first()
}

// agentOfNamespace is the agent whose state ns holds, false for any other namespace.
func (e *Engine) agentOfNamespace(ns string) (Agent, bool) {
	for _, a := range e.Agents() {
		if ns != "" && a.namespace() == ns {
			return a, true
		}
	}
	return Agent{}, false
}
