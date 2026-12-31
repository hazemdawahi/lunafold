package routerapi

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// deadConn is a connection that can die without a word: what is written to it is gone, so no answer comes, and it never ends.
type deadConn struct {
	net.Conn
	dead atomic.Bool
}

func (c *deadConn) Write(p []byte) (int, error) {
	if c.dead.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

// A question over a connection that died gets no answer in its time. The next one has to go out over another connection
// (files-api.md §1, "Stalled requests"), on HTTP/2 too, which the edge of a real hub speaks and the hub of the tests does not. It is
// what `lunafold mcp` meets when a router on the way forgot its connection. Played with a connection that swallows bytes.
func TestTheNextQuestionLeavesADeadConnection(t *testing.T) {
	for _, http2 := range []bool{false, true} {
		t.Run(map[bool]string{false: "HTTP/1.1", true: "HTTP/2"}[http2], func(t *testing.T) {
			var protocol atomic.Int64
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				protocol.Store(int64(r.ProtoMajor))
				_, _ = w.Write([]byte("{}"))
			}))
			srv.EnableHTTP2 = http2
			srv.StartTLS()
			defer srv.Close()
			var last atomic.Pointer[deadConn]
			tr := srv.Client().Transport.(*http.Transport)
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
				if err != nil {
					return nil, err
				}
				c := &deadConn{Conn: conn}
				last.Store(c)
				return c, nil
			}
			c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
			ask := func(most time.Duration) error {
				ctx, stop := context.WithTimeout(context.Background(), most)
				defer stop()
				_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/v1/jobs", NoAuth: true}, nil)
				return err
			}
			if err := ask(10 * time.Second); err != nil {
				t.Fatal(err)
			}
			if got := protocol.Load() == 2; got != http2 {
				t.Fatalf("the server was asked with HTTP/%d", protocol.Load())
			}
			last.Load().dead.Store(true)
			if err := ask(500 * time.Millisecond); err == nil {
				t.Fatal("a dead connection answered")
			}
			if err := ask(5 * time.Second); err != nil {
				t.Errorf("the next question went out over the dead connection again: %v", err)
			}
		})
	}
}
