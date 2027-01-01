package node

import (
	"context"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// Another program of this computer signed for a new token, so the hub ended the one here, and the socket that it opened stays
// open. The first request that is refused makes the device connect anew, with one new token.
func TestARefusedRequestConnectsAnew(t *testing.T) {
	const old, next = "lfd_FAKE-old", "lfd_FAKE-next"
	var token atomic.Value
	token.Store(old)
	var asked atomic.Int32
	n, p := newNode(t, func(c *Config) {
		c.Token = func(context.Context) (string, error) { return token.Load().(string), nil }
		c.Book = signtest.New(t, contract.KindComputer).M[0].Disk
		c.OnUnauthorized = func(context.Context) bool {
			asked.Add(1)
			token.Store(next)
			return true
		}
	})
	p.router.Handle("GET /v1/mode", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+next {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"no","retryable":false}}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	run(t, n)
	waitWelcomed(t, n)
	ask := func() error {
		_, err := n.API.Do(t.Context(), routerapi.Request{Method: http.MethodGet, Path: "/v1/mode"}, nil)
		return err
	}
	p.router.End(old)
	for range 5 { // all at once, as uploads are
		if err := ask(); err != nil && !contract.IsCode(err, contract.CodeUnauthorized) {
			t.Fatal(err)
		}
	}
	for end := time.Now().Add(5 * time.Second); len(p.router.Welcomed()) < 2; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("it never connected with the new token: the hub saw %q", p.router.Tokens())
		}
	}
	if err := ask(); err != nil {
		t.Errorf("after the new token: %v", err)
	}
	if got := p.router.Tokens(); asked.Load() != 1 || !slices.Equal(got, []string{old, old, next}) {
		t.Errorf("%d new tokens, and the sockets had %q", asked.Load(), got)
	}
}

// A hub that takes a token at the socket and refuses it everywhere else: the device connects anew ever more rarely, and a request
// with an old token never makes it.
func TestAHubThatRefusesEverything(t *testing.T) {
	clock := fakes.NewClock(time.Unix(1_798_700_000, 0))
	token := "lfd_FAKE-a"
	f := &refusedToken{token: func(context.Context) (string, error) { return token, nil }, clock: clock}
	r, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1/", nil)
	count := func(d time.Duration) (n int) {
		for end := clock.Now().Add(d); clock.Now().Before(end); clock.Advance(time.Second) {
			if f.counts(r) {
				n++
			}
		}
		return n
	}
	if f.counts(r) {
		t.Error("a request without a token counts")
	}
	r.Header.Set("Authorization", "Bearer lfd_FAKE-before")
	if f.counts(r) {
		t.Error("a request with the token of before counts")
	}
	r.Header.Set("Authorization", "Bearer "+token)
	if n := count(time.Hour); n != 7 { // at 0, 30 s, 90 s, 3.5 min, 7.5 min, 15.5 min and 31.5 min
		t.Errorf("%d new connections in the first hour", n)
	}
	if n := count(24 * time.Hour); n < 20 || n > 25 {
		t.Errorf("%d new connections in the day after it", n)
	}
	token = "lfd_FAKE-b"
	r.Header.Set("Authorization", "Bearer "+token)
	if !f.counts(r) {
		t.Error("a new token has to wait for the old one")
	}
}
