package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
)

// Under LUNAFOLD_TEST_HOOKS only POST /v1/test/power drives sleep and wake: no OS power source.
func TestNoPowerSourceUnderTestHooks(t *testing.T) {
	for _, hooks := range []bool{false, true} {
		e := newEnv(t)
		var started atomic.Bool
		e.opts.TestHooks = hooks
		e.opts.StartPower = func(*power.Hub, time.Duration, *slog.Logger) (power.Source, error) {
			started.Store(true)
			return power.Source{Name: "none"}, nil
		}
		c, done := e.start(t)
		if err := c.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("daemon did not stop")
		}
		if started.Load() == hooks {
			t.Fatalf("test hooks %v: power source started %v", hooks, started.Load())
		}
	}
}

// harness N7: POST /v1/test/network {online:false} also fails the daemon's HTTP calls to the router
// (routerapi, A1/A2 transfers) with a network error until it is back online.
func TestNetworkHookCutsHTTP(t *testing.T) {
	e := newEnv(t)
	var hc atomic.Pointer[http.Client]
	storage := e.opts.Components.Storage
	e.opts.Components.Storage = func(o node.StorageOptions) (contract.Storage, error) {
		hc.Store(o.HTTPClient)
		return storage(o)
	}
	c, _ := e.start(t)
	ctx := context.Background()
	get := func() error {
		client := hc.Load()
		if client == nil {
			t.Fatal("no HTTP client reached the components")
		}
		resp, err := client.Get(e.router.URL + "/v1/health")
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	if err := get(); err != nil {
		t.Fatalf("online: %v", err)
	}
	if err := c.TestNetwork(ctx, false); err != nil {
		t.Fatal(err)
	}
	var op *net.OpError
	if err := get(); !errors.As(err, &op) {
		t.Fatalf("offline: %v", err)
	}
	if err := c.TestNetwork(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := get(); err != nil {
		t.Fatalf("back online: %v", err)
	}
	waitFor(t, func() bool { st, _ := c.Status(ctx); return st.Router.Connected })
}
