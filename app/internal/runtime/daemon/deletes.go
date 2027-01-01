package daemon

import (
	"context"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The deletes that wait on this computer for its owner (state.md §18.7). `lunafold sync confirm` asks him and brings his yes.

func (b *backend) HeldDeletes(ctx context.Context) ([]contract.HeldDeletes, error) {
	if s, ok := b.d.Node.Syncer.(contract.DeletesHolder); ok {
		return s.HeldDeletes(ctx)
	}
	return []contract.HeldDeletes{}, nil
}

func (b *backend) AnswerDeletes(ctx context.Context, a contract.HeldDeletesAnswer) (done contract.HeldDeletesDone, err error) {
	s, ok := b.d.Node.Syncer.(contract.DeletesHolder)
	if !ok {
		return done, contract.NewError(contract.CodeNotSupported, "no deletes wait here")
	}
	if a.Yes != nil {
		return done, s.ConfirmDeletes(ctx, a.SpaceID, *a.Yes)
	}
	done.Files, err = s.RejectDeletes(ctx, a.SpaceID)
	return done, err
}
