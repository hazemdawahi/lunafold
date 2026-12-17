package daemon

import (
	"net"
	"net/http"
	"sync/atomic"
	"syscall"
)

// testNet is the daemon's HTTP transport under test hooks: while POST /v1/test/network has the
// network off, every HTTP call to the router (routerapi, A1/A2 transfers) fails as an unreachable
// network (harness N7).
type testNet struct {
	base    http.RoundTripper
	offline atomic.Bool
}

// newTestNet returns a copy of c (nil: a default client) whose transport goes through the switch.
func newTestNet(c *http.Client) (*testNet, *http.Client) {
	n := &testNet{base: http.DefaultTransport}
	out := &http.Client{}
	if c != nil {
		*out = *c
		if c.Transport != nil {
			n.base = c.Transport
		}
	}
	out.Transport = n
	return n, out
}

func (n *testNet) RoundTrip(r *http.Request) (*http.Response, error) {
	if n.offline.Load() {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ENETUNREACH}
	}
	return n.base.RoundTrip(r)
}
