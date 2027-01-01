package daemon

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// A step that comes while the program looks for joins is looked at after it, and never two looks at once.
func TestAskJoins(t *testing.T) {
	var looks, now atomic.Int32
	go1 := make(chan struct{})
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if now.Add(1) > 1 {
			t.Error("two looks at once")
		}
		defer now.Add(-1)
		if looks.Add(1) == 1 {
			<-go1
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"joins":[]}`))
	}))
	defer hub.Close()
	w := signtest.New(t, contract.KindComputer)
	d := &Daemon{book: w.M[0].Disk, log: slog.New(slog.DiscardHandler)}
	d.askJoins() // before there is anything to ask with
	d.makeJoins(&routerapi.Client{BaseURL: hub.URL, Token: func(context.Context) (string, error) { return "t", nil }})
	wait := func(what string, there func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !there(); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("timed out: %s, after %d looks", what, looks.Load())
			}
		}
	}
	d.askJoins()
	wait("the first look", func() bool { return looks.Load() == 1 })
	d.askJoins()
	d.askJoins()
	close(go1)
	wait("the second look", func() bool {
		d.joins.mu.Lock()
		defer d.joins.mu.Unlock()
		return looks.Load() == 2 && !d.joins.busy
	})
}
