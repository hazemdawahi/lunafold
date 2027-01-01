package node

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// onCompare answers another machine that asks which stamps this one knows (state.md §18.10).
func (n *Node) onCompare(_ context.Context, m contract.Message) (any, error) {
	q, ok := m.(*contract.StateCompareMsg)
	s, can := n.Syncer.(contract.Comparer)
	if !ok || !can {
		return nil, contract.NewError(contract.CodeNotSupported, "this device compares nothing")
	}
	a, err := s.CompareAnswer(q.CompareRequest)
	if err != nil {
		return nil, err
	}
	return contract.SignedAnswer{Answer: &a}, nil
}

// ListsChanged tells the file sync that this machine took a newer list of machines.
func (n *Node) ListsChanged() {
	if s, ok := n.Syncer.(contract.ListsFollower); ok {
		s.ListsChanged()
	}
}
