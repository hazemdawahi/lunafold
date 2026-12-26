package node

import (
	"context"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
)

// moreAgent is an agent beside the one of Components.Adapter: the sync of its state, and what ends that.
type moreAgent struct {
	adapter contract.AgentAdapter
	state   contract.AgentStateSync
	stop    context.CancelFunc // nil until the file sync runs
}

// AddAgent makes ad one more agent of this device, now or while the device runs: its state syncs, and its sessions start
// and go on here. invalid_state: an agent of its kind is here already.
func (n *Node) AddAgent(ad contract.AgentAdapter) error {
	kind := ad.Kind()
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	if _, here := n.Engine.AdapterOf(kind); here {
		return contract.Errorf(contract.CodeInvalidState, "agent %q is here already", kind)
	}
	// A folder of its own below StateDir: the state sync of the first agent has its place there since before there were others.
	st, err := n.cfg.Components.AgentSync(n.agentDeps(ad, filepath.Join(n.cfg.StateDir, "agents", kind)))
	if err != nil {
		return wrap("agent state sync", err)
	}
	a := &moreAgent{adapter: ad, state: st}
	if n.syncCtx != nil {
		n.startAgentLocked(a)
	}
	n.more = append(n.more, a)
	return n.Engine.AddAgent(engine.Agent{Adapter: withMoreTrust(ad, n.cfg.MoreTrust), State: st})
}

// RemoveAgent forgets the agent of kind, and returns once nothing here writes to its state folder any more.
// invalid_state: a session of it runs or starts here, and has to go first.
func (n *Node) RemoveAgent(kind string) error {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	if err := n.Engine.RemoveAgent(kind); err != nil {
		return err
	}
	for i, a := range n.more {
		if a.adapter.Kind() == kind {
			n.more = append(n.more[:i:i], n.more[i+1:]...)
			ctx, cancel := context.WithTimeout(context.Background(), syncStopTimeout)
			defer cancel()
			n.stopAgent(ctx, a)
			break
		}
	}
	return nil
}

// RetireAgent is RemoveAgent for an agent that the owner removed: its replies are stopped and its sessions go back to the
// router first, with all they have (engine.ReleaseAgent).
func (n *Node) RetireAgent(kind string) error {
	if err := n.Engine.ReleaseAgent(kind); err != nil {
		return err
	}
	return n.RemoveAgent(kind)
}

// handovers are engine.Deps.Handovers. A server's state folder is closed to its agents, so the file that one of them has to
// read is beside it.
func (n *Node) handovers() engine.Handovers {
	mk := n.cfg.Components.Handovers
	if mk == nil {
		return engine.Handovers{}
	}
	h := mk(n.Profile)
	h.Dir, h.Owner = n.cfg.StateDir, n.cfg.Owner
	if n.cfg.Role == contract.DeviceMachine && n.cfg.DataDir != "" {
		h.Dir = n.cfg.DataDir
	}
	return h
}

// agentDeps are the parts that the state sync of ad works with; dir is its state folder.
func (n *Node) agentDeps(ad contract.AgentAdapter, dir string) contract.AgentDeps {
	return contract.AgentDeps{Storage: n.Storage, Router: n.WS, Clock: n.cfg.Clock, Leases: n.Leases, Events: n.Events,
		Tokenizer: n.Tokenizer, Adapter: ad, Role: n.cfg.Role, StateDir: dir, Overrides: n.cfg.Overrides, Owner: n.cfg.Owner,
		KeepOut: n.cfg.KeepOut, BackgroundOnly: n.cfg.BackgroundOnly, Logger: componentLog(n.cfg.Logger, "agentstate"), OnStatus: n.syncChanged}
}

// startAgentLocked starts the state sync of a, which returns at once; n.syncMu is held and the file sync runs.
func (n *Node) startAgentLocked(a *moreAgent) {
	ctx, stop := context.WithCancel(n.syncCtx)
	a.stop = stop
	if err := a.state.Start(ctx, a.adapter, n.Tokenizer, n.Leases, n.Events); err != nil {
		n.log.Error("agent state sync did not start", "agent", a.adapter.Kind(), "code", string(contract.CodeOf(err)))
	}
}

// stopAgent ends the state sync of a and waits until its last pass saved its state, or ctx ended.
func (n *Node) stopAgent(ctx context.Context, a *moreAgent) {
	if a.stop != nil {
		a.stop()
	}
	n.awaitStopped(ctx, a.state)
}

// awaitStopped waits until the last pass of a stopped state sync saved its state, or ctx ended.
func (n *Node) awaitStopped(ctx context.Context, st contract.AgentStateSync) {
	done := st.Stopped()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
		n.log.Warn("agent state sync did not stop in time")
	}
}
