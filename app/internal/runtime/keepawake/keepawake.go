// Package keepawake keeps this computer from going to sleep by itself while a server waits for its bytes
// (contracts/data-moves.md §9). A lid that is closed and "Sleep" in a menu still work.
//
// Not switched on: nothing calls it yet.
package keepawake

import (
	"context"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// lookEvery is how often Hold looks at where the power comes from: as often as a transfer is spoken of.
var lookEvery = contract.DataProgressMs * time.Millisecond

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
			release, ended, err := lock()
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
			return // somebody ended it: not to be fought
		case <-look.C:
		}
	}
}
