package runner

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/ports"
)

func statuses(r *fakews.Router) (out []contract.DeviceRuntimeStatus) {
	for _, m := range fakews.OfType[*contract.DeviceStatusMsg](r) {
		out = append(out, m.Status)
	}
	return out
}

// The runner reports what its sockets show, nothing before it read them twice, and answers connections to the ports that
// its list of forwards opens, for as long as the list does (machine.md §1.9, stream.md §12.3).
func TestRunnerReportsAndAnswersPorts(t *testing.T) {
	g := newRig(t, nil)
	app, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	go func() {
		for {
			c, err := app.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	addr := app.Addr().(*net.TCPAddr)
	g.opts.ReadSockets = func() (sockets []ports.Socket, _ error) { // the app's port is one too many for the list, and the highest
		for i := range contract.PortsListMax {
			sockets = append(sockets, ports.Socket{Addr: netip.AddrPortFrom(addr.AddrPort().Addr(), uint16(i+1)), UID: uint32(os.Getuid()), Inode: uint64(i)})
		}
		return append(sockets, ports.Socket{Addr: addr.AddrPort(), UID: uint32(os.Getuid()), Inode: 1000}), nil
	}
	tunnels := make(chan net.Conn, 4)
	var peer atomic.Value
	g.router.Handle("GET /v1/ws/tunnel", func(w http.ResponseWriter, r *http.Request) {
		peer.Store(r.URL.Query().Get("peer") + " " + r.Header.Get("Authorization"))
		if c, err := fakews.AcceptTunnel(w, r); err == nil {
			tunnels <- c
		}
	})
	g.run(t)
	ok := g.router.WaitFor(60*time.Second, func([]contract.Message) bool {
		all := statuses(g.router)
		return len(all) > 0 && all[len(all)-1].Ports != nil
	})
	all := statuses(g.router)
	if !ok || all[0].Ports != nil {
		t.Fatalf("statuses %+v", all)
	}
	if got := all[len(all)-1].Ports; len(got) != contract.PortsListMax || got[0] != (contract.ListeningPort{Port: 1}) || got[63].Port != 64 {
		t.Fatalf("ports %+v", got)
	}

	forward := contract.Forward{ForwardID: "fwd_1", MachineID: "dev_01test", DeviceID: "dev_laptop", Port: addr.Port, State: contract.ForwardOpening}
	if err := g.router.Push(&contract.ForwardsChangedMsg{Forwards: []contract.Forward{forward}}); err != nil {
		t.Fatal(err)
	}
	var tunnel net.Conn
	select {
	case tunnel = <-tunnels:
	case <-time.After(30 * time.Second):
		t.Fatal("no tunnel")
	}
	if got := peer.Load(); got != "dev_laptop Bearer "+machineToken {
		t.Errorf("the tunnel's upgrade: %v", got)
	}
	h2c := new(http.Protocols)
	h2c.SetUnencryptedHTTP2(true)
	laptop, err := (&http.Transport{Protocols: h2c, DialContext: func(context.Context, string, string) (net.Conn, error) { return tunnel, nil }}).
		NewClientConn(context.Background(), "http", "tunnel:80")
	if err != nil {
		t.Fatal(err)
	}
	defer laptop.Close()
	connect := func(port int) (*http.Response, error) {
		host := "localhost:" + strconv.Itoa(port)
		return laptop.RoundTrip(&http.Request{Method: http.MethodConnect, URL: &url.URL{Scheme: "http", Host: host}, Host: host, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader("hello")), ContentLength: -1})
	}
	res, err := connect(addr.Port)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(res.Body); res.StatusCode != 200 || string(got) != "hello" || err != nil {
		t.Fatalf("%d %q %v", res.StatusCode, got, err)
	}
	if res, err := connect(1); err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("a port without a forward: %+v %v", res, err)
	}
	if !g.router.WaitFor(60*time.Second, func([]contract.Message) bool {
		all := statuses(g.router)
		return all[len(all)-1].Ports[63].Port == addr.Port
	}) {
		t.Error("a port that somebody opened is not in the list")
	}

	g.router.Drop(1001) // the device's connection ends, and the tunnel with it
	eventually(t, "the end of the tunnel", func() bool { return laptop.Err() != nil })
}
