//go:build linux || windows

package power

import (
	"context"
	"log/slog"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// startFreezeWatch reads the three clocks every freezeTick until ctx ends.
func startFreezeWatch(ctx context.Context, h *Hub, log *slog.Logger) {
	w := &freezeWatch{hub: h, limit: time.Duration(contract.FreezeDetectMs) * time.Millisecond, tick: freezeTick, log: log}
	go func() {
		t := time.NewTicker(freezeTick)
		defer t.Stop()
		w.step(readClocks())
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				w.step(readClocks())
			}
		}
	}()
}
