// Package keepawake keeps this computer from going to sleep by itself while a server or another computer waits for its bytes
// (contracts/data-moves.md §9), and while a command of another computer runs here (contracts/jobs.md §13.8). A lid that is
// closed and "Sleep" in a menu still work.
package keepawake

import (
	"context"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// lookEvery is how often Hold looks at where the power comes from: as often as a transfer is spoken of.
var lookEvery = contract.DataProgressMs * time.Millisecond

// held is the lock of the system. Every Hold of this process shares it, and the last one lets go.
type held struct {
	users   int
	release func()
	over    <-chan struct{} // it ended by itself
}

func (h *held) stands() bool {
	select {
	case <-h.over:
		return false
	default:
		return true
	}
}

var (
	mu    sync.Mutex
	now   *held // nil: nothing holds
	cut   bool  // the last lock ended by itself, or there was none to get
	could struct {
		yes bool
		at  time.Time
	}
)

// Hold holds this computer awake until ctx ends, whenever it is on mains power, and returns when nothing holds it any more.
// It returns at once where the system offers nothing for it. When this process dies, the system lets go too.
func Hold(ctx context.Context) {
	look := time.NewTicker(lookEvery)
	defer look.Stop()
	letGo := func() {}
	defer func() { letGo() }()
	var over <-chan struct{} // the lock ended by itself; nil while there is none
	for {
		switch mains := onMains(ctx); {
		case mains && over == nil:
			release, ended, err := take()
			if err != nil {
				return
			}
			letGo, over = release, ended
		case !mains && over != nil:
			letGo()
			letGo, over = func() {}, nil
		}
		select {
		case <-ctx.Done():
			return
		case <-over:
			mu.Lock()
			cut = true
			mu.Unlock()
			return // somebody ended it: not to be fought
		case <-look.C:
		}
	}
}

// take is one more user of the lock.
func take() (letGo func(), over <-chan struct{}, err error) {
	mu.Lock()
	defer mu.Unlock()
	if now == nil || !now.stands() {
		release, ended, err := lock()
		if cut = err != nil; cut {
			return nil, nil, err
		}
		now = &held{release: release, over: ended}
	}
	h := now
	h.users++
	return func() {
		mu.Lock()
		defer mu.Unlock()
		if h.users--; h.users > 0 {
			return
		}
		h.release()
		if now == h {
			now = nil
		}
	}, h.over, nil
}

// Woke says that the computer woke. Windows ends the lock when a person puts the PC to sleep, and tells nobody: a new one
// takes its place while somebody holds.
func Woke() {
	mu.Lock()
	defer mu.Unlock()
	if now != nil && now.stands() {
		again()
	}
}

// Holds reports whether this computer is held awake, or would be as soon as something asks for it: false on battery, where
// the system offers nothing for it, and after somebody ended the lock.
func Holds(ctx context.Context) bool {
	mu.Lock()
	defer mu.Unlock()
	switch {
	case now != nil && now.stands():
		return true
	case cut || !offered():
		return false
	case could.at.IsZero() || time.Since(could.at) >= lookEvery:
		could.yes, could.at = onMains(ctx), time.Now()
	}
	return could.yes
}
