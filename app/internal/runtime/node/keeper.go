package node

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// AgentKeeper keeps the agents beside Adapter ready (agents/manager). Every call returns soon.
type AgentKeeper interface {
	// Want is the owner's list; again: he just asked, so what failed is tried at once.
	Want(kinds []string, again bool)
	// Statuses completes the statuses of the agents that are here with those of the agents that are not ready.
	Statuses(asked []contract.AgentAuthStatus) []contract.AgentAuthStatus
	// SignIn opens a sign-in on this computer, for a server too when on is its device id; CancelSignIn ends it.
	SignIn(ctx context.Context, kind, methodID, on string) error
	CancelSignIn(kind, on string)
}

// Keep gives the node its keeper, before Run. Without one this device has the agent of Adapter alone.
func (n *Node) Keep(k AgentKeeper) { n.keeper.Store(&k) }

func (n *Node) keeperNow() AgentKeeper {
	if k := n.keeper.Load(); k != nil {
		return *k
	}
	return nil
}

// RedactText takes this device's secrets, and what looks like one, out of a text.
func (n *Node) RedactText(s string) string { return n.redactText(s) }

// wantAgents passes the owner's list on. A router from before the list sends none: that takes no agent away.
func (n *Node) wantAgents(s contract.Settings, again bool) {
	if k := n.keeperNow(); k != nil && s.Agents != nil {
		k.Want(s.Agents, again)
	}
}

func (n *Node) agentStates(asked []contract.AgentAuthStatus) []contract.AgentAuthStatus {
	if k := n.keeperNow(); k != nil {
		return k.Statuses(asked)
	}
	return asked
}

func (n *Node) onAgentSignIn(ctx context.Context, msg contract.Message) (any, error) {
	m, ok := msg.(*contract.AgentSignInMsg)
	if !ok {
		return nil, contract.NewError(contract.CodeInvalidMessage, "unexpected message shape")
	}
	k := n.keeperNow()
	if k == nil {
		return nil, contract.NewError(contract.CodeNotSupported, "this device signs in to no agent")
	}
	return nil, k.SignIn(ctx, m.Agent, m.MethodID, forDevice(m.ForDevice))
}

func (n *Node) onAgentSignInCancel(_ context.Context, msg contract.Message) (any, error) {
	m, ok := msg.(*contract.AgentSignInCancelMsg)
	if !ok {
		return nil, contract.NewError(contract.CodeInvalidMessage, "unexpected message shape")
	}
	if k := n.keeperNow(); k != nil {
		k.CancelSignIn(m.Agent, forDevice(m.ForDevice))
	}
	return nil, nil
}

func forDevice(d *contract.AgentSignInFor) string {
	if d == nil {
		return ""
	}
	return d.DeviceID
}
