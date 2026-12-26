package runner

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hoststop"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// lastFiles are the big files that only this server has. The router knows of them and has no byte (data-moves.md §1), so a stop
// waits while they go to a computer, and names those that stay (power.md §11.3).
type lastFiles struct {
	big   node.BigFiles // nil: this server has no big files
	every time.Duration

	mu sync.Mutex
	// at is Moved when it changed last, and since is when that was.
	at    int64
	since time.Time
	last  map[string][]hoststop.File // by space, as the router said last
	more  bool                       // it named only the largest
}

func newLastFiles(n *node.Node) *lastFiles {
	l := &lastFiles{every: contract.PowerProgressMinMs * time.Millisecond, last: map[string][]hoststop.File{}}
	if big := n.BigFiles(); big != nil {
		l.big, n.Meter.Big = big, big.Moved
	}
	return l
}

// still is when files that come and do not move count as left: before the stop takes the router for one that is away.
const still = (contract.PowerSaveStallMs - 5*contract.PowerProgressMinMs) * time.Millisecond

// save finds every big file of a space, and returns when none of them is on its way to another device any more, or none moves.
func (l *lastFiles) save(ctx context.Context, spaceID string) error {
	if l.big == nil {
		return nil
	}
	if err := l.big.LookNow(ctx, spaceID); err != nil {
		return err
	}
	l.mu.Lock()
	l.at, l.since = l.big.Moved(), time.Now()
	l.mu.Unlock()
	for {
		only, err := l.big.Only(ctx)
		if err != nil {
			return err
		}
		if !l.take(only, spaceID, l.big.Moved()) {
			return nil
		}
		select {
		case <-time.After(l.every):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// take notes what the router said, and reports whether something of the space still comes to another device. What waits for the
// work to end counts as that: the router hears in a moment that it ended.
func (l *lastFiles) take(only contract.DataOnly, spaceID string, moved int64) (comes bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if moved != l.at {
		l.at, l.since = moved, time.Now()
	}
	stands := time.Since(l.since) >= still
	clear(l.last)
	l.more = only.More
	for _, f := range only.Files {
		moves := !stands && (f.Coming || f.Why == contract.DataWhyPaced)
		l.last[f.SpaceID] = append(l.last[f.SpaceID], hoststop.File{Path: f.Path, Bytes: f.Size, Held: !moves})
		comes = comes || moves && f.SpaceID == spaceID
	}
	return comes
}

// join adds them to what the file sync has not sent.
func (l *lastFiles) join(spaceID string, files []hoststop.File, whole bool) ([]hoststop.File, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, f := range l.last[spaceID] {
		if !slices.ContainsFunc(files, func(o hoststop.File) bool { return o.Path == f.Path }) {
			files = append(files, f)
		}
	}
	return files, whole && !(l.more && len(l.last[spaceID]) > 0)
}
