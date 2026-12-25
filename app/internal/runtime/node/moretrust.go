package node

import (
	"context"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// trustAdapter adds what a machine asks its owner itself to an agent's list of a folder (values.md §5.6). Only the engine
// has it: every other part keeps the agent's own adapter, with all that it can do besides contract.AgentAdapter.
type trustAdapter struct {
	contract.AgentAdapter
	more func(ctx context.Context, root, cwd string) []contract.TrustItem
}

// withMoreTrust is a itself when there is nothing to add.
func withMoreTrust(a contract.AgentAdapter, more func(context.Context, string, string) []contract.TrustItem) contract.AgentAdapter {
	if more == nil {
		return a
	}
	return trustAdapter{a, more}
}

// FolderTrust is the agent's list with the machine's items first, but for that of group setup where the agent trusts the
// folder itself (environment.md §10.4). With one, the agent's own trust of the folder decides
// nothing: it came along from a computer, and nobody there was asked for this.
func (a trustAdapter) FolderTrust(ctx context.Context, rootAbs, cwdAbs, picked string) (contract.FolderTrust, error) {
	ft, err := a.AgentAdapter.FolderTrust(ctx, rootAbs, cwdAbs, picked)
	if err != nil {
		return ft, err
	}
	items := a.more(ctx, rootAbs, cwdAbs)
	if ft.AgentTrusted { // the folder's own files may run then, and that is all that making its project ready does
		items = slices.DeleteFunc(items, func(it contract.TrustItem) bool { return it.Group == contract.TrustSetup })
	}
	if len(items) > 0 {
		ft = ft.With(items...)
		ft.AgentTrusted = false
	}
	return ft, nil
}

// AgentTrusts says whether the agent itself trusts the folder: then none of its files is asked about.
func (a trustAdapter) AgentTrusts(ctx context.Context, rootAbs, cwdAbs, picked string) bool {
	ft, err := a.AgentAdapter.FolderTrust(ctx, rootAbs, cwdAbs, picked)
	return err == nil && ft.AgentTrusted
}

// Unwrap is the agent's own adapter: the engine asks it for its modes and its name.
func (a trustAdapter) Unwrap() contract.AgentAdapter { return a.AgentAdapter }

// Terminals are those of the agent's adapter, which the engine asks for beside contract.AgentAdapter; none without it.
func (a trustAdapter) Terminals(spaces []contract.LocalSpace) []int64 {
	if l, ok := a.AgentAdapter.(interface {
		Terminals(spaces []contract.LocalSpace) []int64
	}); ok {
		return l.Terminals(spaces)
	}
	return nil
}
