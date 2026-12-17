// Package testnet gives tests listeners on 127.0.0.1 inside A3's port range 18300-18399.
package testnet

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// First and Last bound the ports A3's tests may use.
const (
	First = 18300
	Last  = 18399
)

// Listen binds the first free port of the range on 127.0.0.1.
func Listen(t testing.TB) net.Listener {
	t.Helper()
	for p := First; p <= Last; p++ {
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			return l
		}
	}
	t.Fatalf("no free port in %d-%d", First, Last)
	return nil
}

// NewServer starts an httptest server on a port of the range and closes it at cleanup.
func NewServer(t testing.TB, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	_ = srv.Listener.Close()
	srv.Listener = Listen(t)
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}
