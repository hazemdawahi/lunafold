//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
)

// freeLocalPort is a port that nothing on this computer uses. It lies below the ports that a busy computer gives to its
// connections at any moment.
func freeLocalPort(t *testing.T) int {
	t.Helper()
	var err error
	for range 1000 {
		port := 10000 + rand.IntN(8000)
		var l net.Listener
		if l, err = net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port)); err == nil {
			_ = l.Close()
			return port
		}
	}
	t.Fatal(err)
	return 0
}

// The whole laptop side with a router and a machine that the test plays: `ports open` answers with the address, a page
// comes through the tunnel, a lost connection to the router takes the tunnel along but not the port, and `ports close`
// and a revoked laptop give the port back (stream.md §12).
func TestForwardedPort(t *testing.T) {
	e := newEnv(t)
	port := freeLocalPort(t)
	forward := contract.Forward{ForwardID: "fwd_1", MachineID: "dev_m", DeviceID: "dev_01test", Port: port, State: contract.ForwardOpening}
	push := func(list ...contract.Forward) {
		t.Helper()
		if err := e.router.Push(&contract.ForwardsChangedMsg{Forwards: list}); err != nil {
			t.Error(err)
		}
	}
	e.router.Handle("POST /v1/forwards", func(w http.ResponseWriter, r *http.Request) {
		var req contract.CreateForwardRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req != (contract.CreateForwardRequest{Port: port}) {
			t.Errorf("request %+v", req)
		}
		push(forward)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(forward)
	})
	var deleted atomic.Int64
	e.router.Handle("DELETE /v1/forwards/fwd_1", func(w http.ResponseWriter, r *http.Request) {
		deleted.Add(1)
		push()
		w.WriteHeader(http.StatusNoContent)
	})
	e.router.Handle("GET /v1/ports", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.PortsStatus{Machines: []contract.MachinePorts{{DeviceID: "dev_m", Name: "build-box", Online: true}}, Forwards: []contract.Forward{}})
	})
	var tunnels atomic.Int64
	h2c := new(http.Protocols)
	h2c.SetUnencryptedHTTP2(true)
	machine := &http.Server{Protocols: h2c, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != fmt.Sprintf("localhost:%d", port) {
			t.Errorf("stream %s %s", r.Method, r.Host)
		}
		_, _ = r.Body.Read(make([]byte, 4096))
		_, _ = io.WriteString(w, "HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello")
	})}
	streams, over := make(chan net.Conn, 4), make(chan struct{}) // a tunnel can come while the test ends
	go func() { _ = machine.Serve(connections{streams, over}) }()
	t.Cleanup(func() { close(over); _ = machine.Close() })
	e.router.Handle("GET /v1/ws/tunnel", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("peer") != "dev_m" || r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("upgrade for %s", r.URL.Query())
		}
		if c, err := fakews.AcceptTunnel(w, r); err == nil {
			tunnels.Add(1)
			streams <- c
		}
	})
	c, _ := e.start(t)
	ctx := context.Background()
	get := func() string {
		t.Helper()
		client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		res, err := client.Get(fmt.Sprintf("http://localhost:%d/", port))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return string(body)
	}
	listens := func() bool {
		conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			_ = conn.Close()
		}
		return err == nil
	}

	f, err := c.OpenPort(ctx, port)
	if err != nil || f.LocalPort == nil || *f.LocalPort != port || f.State != contract.ForwardOpen {
		t.Fatalf("open %+v %v", f, err)
	}
	if got := get(); got != "hello" {
		t.Fatalf("page %q", got)
	}
	if ok := e.router.WaitFor(30*time.Second, func([]contract.Message) bool {
		m := fakews.OfType[*contract.ForwardListeningMsg](e.router)
		return len(m) == 1 && m[0].ForwardID == "fwd_1" && m[0].LocalPort == port
	}); !ok {
		t.Fatal("the router was not told where the laptop listens")
	}
	if st, err := c.Ports(ctx); err != nil || len(st.Machines) != 1 || st.Machines[0].Name != "build-box" {
		t.Fatalf("ports %+v %v", st, err)
	}

	hellos := len(e.router.Hellos())
	e.router.Drop(1001)
	waitFor(t, func() bool { return len(e.router.Welcomed()) > hellos })
	if !listens() {
		t.Fatal("a short loss of the router closed the port")
	}
	push(forward) // as after every welcome
	if got := get(); got != "hello" || tunnels.Load() != 2 {
		t.Fatalf("page after the reconnect %q, %d tunnels", got, tunnels.Load())
	}

	if err := c.ClosePort(ctx, port); err != nil || deleted.Load() != 1 || listens() {
		t.Fatalf("close: %v, %d deleted, listens %v", err, deleted.Load(), listens())
	}
	if err := c.ClosePort(ctx, port); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("close again: %v", err)
	}
	push(forward)
	waitFor(t, listens)
	e.router.Drop(contract.CloseUnauthorized) // the laptop was revoked
	waitFor(t, func() bool { return !listens() })
}

// connections is a listener that gives the connections of a channel until it is over.
type connections struct {
	c    chan net.Conn
	over chan struct{}
}

func (l connections) Accept() (net.Conn, error) {
	select {
	case c := <-l.c:
		return c, nil
	case <-l.over:
		return nil, net.ErrClosed
	}
}
func (l connections) Close() error   { return nil }
func (l connections) Addr() net.Addr { return &net.TCPAddr{} }

// A router from before forwarded ports answers 404, which must not read as a missing port (files-api.md §13.1).
func TestPortsWithAnOlderRouter(t *testing.T) {
	c, _ := newEnv(t).start(t)
	_, listErr := c.Ports(context.Background())
	_, openErr := c.OpenPort(context.Background(), 3000)
	for _, err := range []error{listErr, openErr} {
		if ce, ok := err.(*contract.Error); !ok || ce.Code != contract.CodeNotSupported || ce.Message != "Your hub needs an update before it can open ports." {
			t.Errorf("%v", err)
		}
	}
	if err := c.ClosePort(context.Background(), 3000); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("close: %v", err)
	}
}
