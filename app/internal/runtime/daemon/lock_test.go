package daemon

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// Two daemons started at the same moment (terminals restored together, each running
// `lunafold daemon start`): exactly one runs; the other ends with ErrAlreadyRunning before it
// touches the socket or the state (R3 of the review, D-187).
func TestTwoDaemonsStartedAtOnce(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan error, 2)
	var gate sync.WaitGroup
	gate.Add(1)
	for range 2 {
		go func() {
			gate.Wait()
			results <- Run(ctx, e.opts)
		}()
	}
	gate.Done()
	select {
	case err := <-results:
		if !errors.Is(err, ErrAlreadyRunning) {
			t.Fatalf("the second daemon ended with %v, want ErrAlreadyRunning", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("two daemons run")
	}
	c := control.NewClient(e.paths.Socket)
	waitFor(t, func() bool {
		st, err := c.Status(context.Background())
		return err == nil && st.Router.Connected
	})
	cancel()
	select {
	case err := <-results:
		if err != nil {
			t.Fatalf("the daemon that ran: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the daemon did not stop")
	}
	if len(e.router.Hellos()) != 1 {
		t.Fatalf("%d hellos: the second daemon reached the router", len(e.router.Hellos()))
	}
}
