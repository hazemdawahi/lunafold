package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testnet"
)

const (
	laptopID, machineID = "dev_laptop", "dev_machine"
	// patience bounds waits that end at once unless something is broken.
	patience = 30 * time.Second
)

// hub joins the sockets of two devices as the router does (stream.md §12.2) and counts what they cost it.
type hub struct {
	srv      *httptest.Server
	upgrades atomic.Int64
	pings    atomic.Int64
	silent   atomic.Bool  // it answers no ping and passes nothing on
	late     atomic.Int64 // how long after the end of a socket it hears of that; 0: at once

	mu     sync.Mutex
	sides  map[[2]string]*side             // by the device and its peer
	refuse func(id string) *contract.Error // nil: takes every device
}

type side struct {
	ws       *websocket.Conn
	to       *side // the one socket that it was joined to, never a later one; nil while it waits
	messages atomic.Int64
	bytes    atomic.Int64
}

func newHub(t *testing.T) *hub {
	h := &hub{sides: map[[2]string]*side{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ws/tunnel", h.tunnel)
	h.srv = testnet.NewServer(t, mux)
	return h
}

func (h *hub) tunnel(w http.ResponseWriter, r *http.Request) {
	h.upgrades.Add(1)
	id := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer lfd_")
	h.mu.Lock()
	refuse := h.refuse
	h.mu.Unlock()
	if refuse != nil {
		if e := refuse(id); e != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(e.Status)
			_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: e.Body()})
			return
		}
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{contract.TunnelSubprotocol},
		OnPingReceived: func(context.Context, []byte) bool { h.pings.Add(1); return !h.silent.Load() }})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(contract.TunnelMessageMaxBytes)
	me, peer := &side{ws: ws}, r.URL.Query().Get("peer")
	here, there := [2]string{id, peer}, [2]string{peer, id}
	h.mu.Lock()
	if old := h.sides[here]; old != nil {
		go old.ws.Close(contract.CloseReplaced, "replaced")
	}
	// A side that was joined before never meets a new one: its end is in the middle of the old connection.
	if other := h.sides[there]; other != nil && other.to != nil {
		delete(h.sides, there)
		go other.ws.Close(contract.CloseGoingAway, "peer_gone")
	}
	h.sides[here] = me
	if other := h.sides[there]; other != nil {
		me.to, other.to = other, me
		for _, s := range []*side{me, other} {
			_ = s.ws.Write(context.Background(), websocket.MessageText, []byte(contract.TunnelReady))
		}
	}
	h.mu.Unlock()
	for {
		typ, data, err := ws.Read(context.Background())
		if err != nil {
			break
		}
		h.mu.Lock()
		other := me.to
		h.mu.Unlock()
		if typ != websocket.MessageBinary || other == nil {
			_ = ws.Close(contract.CloseInvalidMessage, "invalid_message")
			break
		}
		me.messages.Add(1)
		me.bytes.Add(int64(len(data)))
		if !h.silent.Load() {
			_ = other.ws.Write(context.Background(), websocket.MessageBinary, data)
		}
	}
	time.Sleep(time.Duration(h.late.Load()))
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sides[here] == me {
		delete(h.sides, here)
	}
	if me.to != nil { // one side gone closes the other
		if h.sides[there] == me.to {
			delete(h.sides, there)
		}
		go me.to.ws.Close(contract.CloseGoingAway, "peer_gone")
	}
}

// side is the laptop's or the machine's socket of the tunnel between the two.
func (h *hub) side(id string) *side {
	h.mu.Lock()
	defer h.mu.Unlock()
	if id == laptopID {
		return h.sides[[2]string{laptopID, machineID}]
	}
	return h.sides[[2]string{machineID, laptopID}]
}

func (h *hub) setRefuse(fn func(id string) *contract.Error) {
	h.mu.Lock()
	h.refuse = fn
	h.mu.Unlock()
}

// end is one device's tunnels, which run until the test ends.
func (h *hub) end(t *testing.T, role contract.DeviceKind, id string, edit func(*Config)) *Tunnels {
	t.Helper()
	cfg := Config{Role: role, RouterURL: h.srv.URL, Token: func(context.Context) (string, error) { return "lfd_" + id, nil }}
	if edit != nil {
		edit(&cfg)
	}
	tun := New(cfg)
	if cfg.Clock == nil {
		tun.backoff = func(int) time.Duration { return 5 * time.Millisecond }
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = tun.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(patience):
			t.Error("the tunnels did not stop")
		}
	})
	return tun
}

// rig is a laptop and a machine with a hub between them.
type rig struct {
	hub             *hub
	laptop, machine *Tunnels
	dials           atomic.Int64
	sendBuffer      atomic.Int64 // of the machine's sockets to its programs; 0: as the system does it
}

// newRig opens the ports of the machine on the laptop.
func newRig(t *testing.T, ports ...int) *rig { return newRigAt(t, nil, ports...) }

// newRigAt is newRig with a clock of the laptop's own; nil: the system's.
func newRigAt(t *testing.T, clock contract.Clock, ports ...int) *rig {
	t.Helper()
	r := &rig{hub: newHub(t)}
	r.laptop = r.hub.end(t, contract.DeviceLaptop, laptopID, func(c *Config) { c.Clock = clock })
	r.machine = r.hub.end(t, contract.DeviceMachine, machineID, func(c *Config) {
		c.Dial = func(ctx context.Context, port int) (*net.TCPConn, error) {
			r.dials.Add(1)
			conn, err := new(net.Dialer).DialContext(ctx, "tcp", (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
			if err != nil {
				return nil, err
			}
			if n := r.sendBuffer.Load(); n > 0 {
				_ = conn.(*net.TCPConn).SetWriteBuffer(int(n))
			}
			return conn.(*net.TCPConn), nil
		}
	})
	r.laptop.Set(list(ports...))
	r.machine.Set(list(ports...))
	if len(ports) > 0 {
		eventually(t, "the tunnel", func() bool { return r.hub.side(laptopID) != nil && r.hub.side(machineID) != nil })
	}
	return r
}

func list(ports ...int) contract.ForwardsChangedMsg {
	m := contract.ForwardsChangedMsg{Forwards: []contract.Forward{}}
	for i, p := range ports {
		m.Forwards = append(m.Forwards, contract.Forward{ForwardID: "fwd_" + string(rune('a'+i)), MachineID: machineID, DeviceID: laptopID, Port: p,
			State: contract.ForwardOpen})
	}
	return m
}

// programs are four of them, for a burst of tunnelStreamsMax connections: macOS refuses what comes to one port while 128 of
// its connections wait to be accepted (kern.ipc.somaxconn).
func programs(t testing.TB, serve func(*net.TCPConn)) (ports []int) {
	t.Helper()
	for range 4 {
		ports = append(ports, program(t, serve))
	}
	return ports
}

// program listens on the machine for the length of the test and runs serve for each connection.
func program(t testing.TB, serve func(*net.TCPConn)) (port int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				serve(c.(*net.TCPConn))
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// browser connects a program of the laptop to port on the machine: that program's end, and what Connect returns.
func (r *rig) browser(t testing.TB, ctx context.Context, port int) (*net.TCPConn, chan error) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	accepted, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- r.laptop.Connect(ctx, machineID, port, accepted.(*net.TCPConn)) }()
	return c.(*net.TCPConn), done
}

func result(t testing.TB, done chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(patience):
		t.Fatal("Connect does not return")
		return nil
	}
}

func eventually(t testing.TB, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(patience); !cond(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

// ask sends "ping" to port and wants "pong" back within limit.
func (r *rig) ask(t testing.TB, port int, limit time.Duration) error {
	t.Helper()
	c, _ := r.browser(t, context.Background(), port)
	_ = c.SetDeadline(time.Now().Add(limit))
	_, _ = c.Write([]byte("ping"))
	got, err := io.ReadAll(c)
	if err == nil && string(got) != "pong" {
		err = errors.New("got " + string(got))
	}
	return err
}

// pong answers "ping" with "pong".
func pong(c *net.TCPConn) {
	if _, err := io.ReadFull(c, make([]byte, 4)); err == nil {
		_, _ = c.Write([]byte("pong"))
	}
}

func newClock() *fakes.Clock { return fakes.NewClock(time.Date(2026, 12, 21, 20, 0, 0, 0, time.UTC)) }
