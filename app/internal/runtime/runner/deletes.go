package runner

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

// watchBringBack does what `lunafold sync reject` on this server asks for: files whose deletes wait here come back (state.md §18.7).
// Any command may ask it, since nothing gets lost by it.
func (r *runner) watchBringBack(ctx context.Context) {
	look := r.clock.NewTicker(contract.BringBackLookMs * time.Millisecond)
	defer look.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-look.C():
		}
		file := contract.BringBackFile(r.layoutNow().Profile.Home)
		if _, err := os.Lstat(file); err != nil {
			continue
		}
		err := r.bringBack(ctx)
		if err == nil {
			err = os.Remove(file)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) && ctx.Err() == nil {
			r.log.Warn("files that were deleted here did not come back yet", "error", logsafe.Err(err))
		}
	}
}

func (r *runner) bringBack(ctx context.Context) error {
	s, ok := r.n.Syncer.(contract.DeletesHolder)
	if !ok {
		return nil
	}
	held, err := s.HeldDeletes(ctx)
	for _, h := range held {
		if err == nil {
			_, err = s.RejectDeletes(ctx, h.Text.SpaceID)
		}
	}
	return err
}
