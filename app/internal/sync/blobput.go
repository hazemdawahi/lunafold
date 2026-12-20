package sync

import (
	"context"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// putMissing stores the chunks of hashes that the router lacks before a commit names them
// (state.md §2.2): the missing check, then the puts.
//
// Only the check is bounded by opTimeout. The puts get the round's context: one deadline for all
// the pieces cut a large file on a slow link again and again, and the router stores nothing of a
// request that was cut, so the same pieces started over in every round (D-99, D-322). The round
// still ends when the router is away: a put that keeps failing is given up opTimeout after its
// first failed attempt (withRetryLimit), and every attempt has the client's no-progress limit.
//
// When the puts took longer than blobRecheckAfterMs by the wall clock (the device slept in the
// middle of them), the check runs again before the caller commits: the router's cleanup may have
// removed chunks that no entry names yet.
func (e *engine) putMissing(ctx context.Context, hashes []string, srcs map[string]contract.BlobSource) error {
	for {
		checked := e.clock().Now().Round(0) // wall time: Round drops the reading that stands still in a suspend
		cctx, cancel := context.WithTimeout(ctx, opTimeout)
		missing, err := e.s.deps.Storage.MissingBlobs(cctx, hashes)
		cancel()
		if err != nil || len(missing) == 0 {
			return err
		}
		list := make([]contract.BlobSource, 0, len(missing))
		for _, h := range missing {
			list = append(list, srcs[h])
		}
		if err := e.s.deps.Storage.PutBlobs(withRetryLimit(ctx, opTimeout), list); err != nil {
			return err
		}
		if e.clock().Now().Round(0).Sub(checked) < contract.BlobRecheckAfterMs*time.Millisecond {
			return nil
		}
		e.log.Info("the upload took longer than blobRecheckAfterMs; checking the chunks again", "chunks", len(hashes))
	}
}
