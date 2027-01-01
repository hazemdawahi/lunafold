package node

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// refusedToken sees that the hub refused this device's token to a request: another program of this computer, or a copy of its disk,
// signed for a new one, and the one here is good for nothing while the socket that it opened stays open. The device then connects
// anew. The hub refuses the socket too, and what follows is as for any refused token (Config.OnUnauthorized): one signature, and
// `lunafold status` says no "Connected" meanwhile (trust.md §10.2).
type refusedToken struct {
	token     func(ctx context.Context) (string, error)
	reconnect func()
	clock     contract.Clock

	mu   sync.Mutex
	last string // the token that the device connected anew for
	at   time.Time
	wait time.Duration // before the same one does so again, for a hub that takes it at the socket alone
}

// client is c for the requests of this node, whose refusals count.
func (f *refusedToken) client(c http.Client) *http.Client {
	if c.Transport == nil {
		c.Transport = http.DefaultTransport
	}
	c.Transport = seen{c.Transport, f}
	return &c
}

type seen struct {
	http.RoundTripper
	f *refusedToken
}

func (s seen) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := s.RoundTripper.RoundTrip(r)
	if err == nil && res.StatusCode == http.StatusUnauthorized && s.f.counts(r) {
		go s.f.reconnect() // it may write to the socket
	}
	return res, err
}

// counts says whether the request had the token that is the one here now, and it is time to connect for it.
func (f *refusedToken) counts(r *http.Request) bool {
	token, err := f.token(r.Context())
	if err != nil || r.Header.Get("Authorization") != "Bearer "+token {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.clock.Now()
	switch {
	case f.last != token:
		f.wait = contract.ReconnectMaxMs * time.Millisecond
	case now.Sub(f.at) < f.wait:
		return false
	default:
		f.wait = min(2*f.wait, contract.TrustAskAgainMs*time.Millisecond)
	}
	f.last, f.at = token, now
	return true
}
