// Package netcost knows whether the network of this computer costs money, as its system says it (contracts/data-moves.md
// §10). Where the system cannot say, it costs nothing.
//
// Not switched on: nothing calls it yet.
package netcost

import (
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// firstWord is how long Costly waits for what the system says first: a report has no longer to be written.
const firstWord = contract.DataAnswerMs * time.Millisecond

var (
	mu     sync.Mutex
	costly bool
	hear   = map[int]func(bool){}
	next   int

	first = make(chan struct{}) // closed when the system has spoken
	spoke = sync.OnceFunc(func() { close(first) })

	// turn lets one change after the other reach those who hear.
	turn sync.Mutex
)

// begin asks the system once in the life of this process, and hears of each change from then on.
var begin = sync.OnceFunc(func() {
	if !follow() {
		spoke()
	}
})

// Costly reports whether what goes over this computer's network now costs money, or its owner told it to save data.
func Costly() bool {
	begin()
	select {
	case <-first:
	case <-time.After(firstWord):
	}
	mu.Lock()
	defer mu.Unlock()
	return costly
}

// OnChange calls f with each new answer, one at a time, until stop. f may ask Costly and must not wait for long.
func OnChange(f func(costly bool)) (stop func()) {
	begin()
	mu.Lock()
	defer mu.Unlock()
	id := next
	next++
	hear[id] = f
	return func() {
		mu.Lock()
		defer mu.Unlock()
		delete(hear, id)
	}
}

// says takes what the system says.
func says(now bool) {
	turn.Lock()
	defer turn.Unlock()
	mu.Lock()
	changed := costly != now
	costly = now
	all := slices.Collect(maps.Values(hear))
	mu.Unlock()
	spoke()
	if changed {
		for _, f := range all {
			f(now)
		}
	}
}
