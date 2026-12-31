package daemon

import (
	"context"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/joining"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
)

// joins answers a computer that wants to join while this one is the only computer that is on (trust.md §15.3), so that its
// number is there when the person comes. It signs nothing and lets nobody in.
type joins struct {
	c    *joining.Computer
	mu   sync.Mutex
	busy bool
	more bool // something came meanwhile: look once more
}

func (d *Daemon) makeJoins(api *routerapi.Client) {
	d.joins.c = &joining.Computer{API: api, Dir: d.opts.Paths.StateDir, Disk: d.book, Say: func(string) {}}
}

// askJoins looks for such a computer. It returns at once.
func (d *Daemon) askJoins() {
	j := &d.joins
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.c == nil || d.book.Me() == "" {
		return
	}
	if j.more = j.busy; j.busy {
		return
	}
	j.busy = true
	go func() {
		for again := true; again; {
			ctx, cancel := context.WithTimeout(context.Background(), contract.SetupHttpTimeoutMs*time.Millisecond)
			if err := j.c.Answer(ctx); err != nil {
				d.log.Warn("a computer that wants to join has no answer yet", "error", err.Error())
			}
			cancel()
			j.mu.Lock()
			again, j.more = j.more, false
			j.busy = again
			j.mu.Unlock()
		}
	}()
}
