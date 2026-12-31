package daemon

import (
	"context"
	"slices"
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
	open []contract.JoinRequest // those that ask to come in, as of the last look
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
			waits, err := j.c.Waiting(ctx)
			if err == nil {
				d.joinsOpen(waits)
				err = j.c.AnswerOf(ctx, waits)
			}
			if err != nil {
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

// joinsOpen keeps who asks to come in, for the status. One that nobody answers ends in silence, so the hub is asked again then.
func (d *Daemon) joinsOpen(waits []contract.JoinRequest) {
	j := &d.joins
	j.mu.Lock()
	same := slices.EqualFunc(j.open, waits, func(a, b contract.JoinRequest) bool { return a.RequestID == b.RequestID })
	j.open = waits
	j.mu.Unlock()
	if same {
		return
	}
	if len(waits) > 0 {
		time.AfterFunc((contract.JoinRequestTtlMs+contract.JoinPollMs)*time.Millisecond, d.askJoins)
	}
	d.waitsChanged()
}
