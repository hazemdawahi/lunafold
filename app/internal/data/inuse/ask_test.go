package inuse

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A process that hangs in the kernel holds up who asks about it. Nobody waits for that for ever, and one question is enough.
func TestAskGivesUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var a asker
		const limit = 10 * time.Second
		asked, hangs, free := 0, true, make(chan struct{})
		look := func() ([]contract.DataOpen, error) {
			if asked++; hangs {
				<-free
			}
			return []contract.DataOpen{{Path: "/x"}}, nil
		}
		start := time.Now()
		for _, want := range []time.Duration{limit, limit, limit} { // the second and the third have their answer at once
			if open, err := a.ask(t.Context(), limit, look); !contract.IsCode(err, contract.CodeUnavailable) || open != nil || time.Since(start) != want {
				t.Fatalf("after %s: %v, %v", time.Since(start), open, err)
			}
			synctest.Wait()
		}
		if asked != 1 {
			t.Errorf("asked %d times", asked)
		}
		hangs = false
		close(free)
		synctest.Wait()
		if open, err := a.ask(t.Context(), limit, look); err != nil || len(open) != 1 {
			t.Errorf("after the process went on: %v, %v", open, err)
		}
		ctx, stop := context.WithCancel(t.Context())
		stop()
		hangs, free = true, make(chan struct{})
		if _, err := a.ask(ctx, limit, look); err != context.Canceled {
			t.Errorf("for nobody: %v", err)
		}
		close(free)
	})
}
