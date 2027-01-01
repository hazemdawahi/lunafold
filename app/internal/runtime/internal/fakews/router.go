// Package fakews is a fake Lunafold router for daemon, runner and CLI tests: the device
// WebSocket (hello/welcome, acks, lease renewals, pushes) and extra HTTP routes, on a test port.
package fakews

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testnet"
)

// Router records device messages and answers them.
type Router struct {
	Server *httptest.Server
	URL    string

	mu      sync.Mutex
	mux     *http.ServeMux
	welcome func(*contract.DeviceWelcomeMsg)
	refuse  func(*contract.DeviceHelloMsg) (contract.Message, websocket.StatusCode)
	respond map[string]func(contract.Message) (any, error)
	got     []contract.Message
	hellos  []*contract.DeviceHelloMsg
	greeted []*contract.DeviceHelloMsg // the hellos whose welcome was written
	tokens  []string
	dead    []string
	conn    *websocket.Conn
	wmu     sync.Mutex
	notify  chan struct{}
	nextID  int
}

// New starts a router on 127.0.0.1 in the A3 port range.
func New(t testing.TB) *Router {
	r := &Router{mux: http.NewServeMux(), respond: map[string]func(contract.Message) (any, error){}, notify: make(chan struct{}, 1)}
	r.mux.HandleFunc("GET /v1/ws/device", r.serveWS)
	r.Server = testnet.NewServer(t, r.mux)
	r.URL = r.Server.URL
	return r
}

// Handle adds an HTTP route (http.ServeMux pattern).
func (r *Router) Handle(pattern string, h http.HandlerFunc) { r.mux.HandleFunc(pattern, h) }

// SetWelcome edits every welcome before it is sent.
func (r *Router) SetWelcome(fn func(*contract.DeviceWelcomeMsg)) {
	r.mu.Lock()
	r.welcome = fn
	r.mu.Unlock()
}

// End makes token count for nothing: an open socket goes on, as at the hub, and no other one opens with it.
func (r *Router) End(token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dead = append(r.dead, token)
}

// Refuse answers a hello for which fn returns a message with that in place of a welcome, and closes the socket
// with code.
func (r *Router) Refuse(fn func(*contract.DeviceHelloMsg) (m contract.Message, code websocket.StatusCode)) {
	r.mu.Lock()
	r.refuse = fn
	r.mu.Unlock()
}

// On replaces the reply to one request type (nil result = ack without result).
func (r *Router) On(typ string, fn func(contract.Message) (any, error)) {
	r.mu.Lock()
	r.respond[typ] = fn
	r.mu.Unlock()
}

// Received returns every message the device sent (pings excluded).
func (r *Router) Received() []contract.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]contract.Message(nil), r.got...)
}

// Hellos returns the hellos received.
func (r *Router) Hellos() []*contract.DeviceHelloMsg {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*contract.DeviceHelloMsg(nil), r.hellos...)
}

// Welcomed returns the hellos whose welcome was written, in order: a push made after a hello is listed here reaches
// the device after that welcome.
func (r *Router) Welcomed() []*contract.DeviceHelloMsg {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*contract.DeviceHelloMsg(nil), r.greeted...)
}

// Tokens returns the bearer tokens of the WebSocket upgrades.
func (r *Router) Tokens() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.tokens...)
}

// Connected reports whether a device socket is open.
func (r *Router) Connected() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conn != nil
}

// WaitFor polls until cond holds for the received messages or timeout passes.
func (r *Router) WaitFor(timeout time.Duration, cond func([]contract.Message) bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond(r.Received()) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-r.notify:
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Push sends a router→device message on the open socket.
func (r *Router) Push(m contract.Message) error {
	r.mu.Lock()
	c := r.conn
	r.nextID++
	id := "r" + strconv.Itoa(r.nextID)
	r.mu.Unlock()
	if c == nil {
		return contract.NewError(contract.CodeUnavailable, "no device connected")
	}
	return r.write(c, m, id)
}

// Drop closes the device socket with code.
func (r *Router) Drop(code websocket.StatusCode) {
	r.mu.Lock()
	c := r.conn
	r.mu.Unlock()
	if c != nil {
		_ = c.Close(code, "test")
	}
}

func (r *Router) write(c *websocket.Conn, m contract.Message, id string) error {
	raw, err := contract.EncodeMessage(m, id, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.Write(ctx, websocket.MessageText, raw)
}

func (r *Router) record(m contract.Message) {
	r.mu.Lock()
	r.got = append(r.got, m)
	if h, ok := m.(*contract.DeviceHelloMsg); ok {
		r.hellos = append(r.hellos, h)
	}
	r.mu.Unlock()
	select {
	case r.notify <- struct{}{}:
	default:
	}
}

func (r *Router) serveWS(w http.ResponseWriter, req *http.Request) {
	token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	r.mu.Lock()
	r.tokens = append(r.tokens, token)
	r.mu.Unlock()
	r.mu.Lock()
	dead := slices.Contains(r.dead, token)
	r.mu.Unlock()
	if dead || !strings.HasPrefix(token, contract.TokenPrefixDevice) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"bad token","retryable":false}}`))
		return
	}
	c, err := websocket.Accept(w, req, &websocket.AcceptOptions{Subprotocols: []string{contract.WSSubprotocol}})
	if err != nil {
		return
	}
	c.SetReadLimit(64 << 20)
	r.mu.Lock()
	r.conn = c
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.conn == c {
			r.conn = nil
		}
		r.mu.Unlock()
		c.CloseNow()
	}()
	ctx := req.Context()
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		m, err := contract.DecodeMessage(contract.DeviceChannel, data)
		if err != nil {
			continue
		}
		switch msg := m.(type) {
		case *contract.PingMsg:
			r.wmu.Lock()
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"v":1,"type":"pong"}`))
			r.wmu.Unlock()
			continue
		case *contract.PongMsg, *contract.AckMsg, *contract.ErrorMsg:
			r.record(m)
			continue
		case *contract.DeviceHelloMsg:
			r.record(m)
			r.mu.Lock()
			refuse := r.refuse
			r.mu.Unlock()
			if refuse != nil {
				if no, code := refuse(msg); no != nil {
					_ = r.write(c, no, "")
					_ = c.Close(code, "test")
					return
				}
			}
			wel := &contract.DeviceWelcomeMsg{ReplyTo: msg.ID, DeviceID: "dev_01test", DeviceName: "test device", Kind: msg.Role,
				DeploymentID: "dep_01test", ServerTime: time.Now().UnixMilli(), Protocol: contract.ProtocolVersion, RouterVersion: "0.0.0-test",
				Settings: contract.Settings{Mode: contract.ModeLaptop, PathMode: contract.PathModeRewrite}, Spaces: []contract.Space{}, Leases: []contract.Lease{}, Heads: contract.SeqMap{},
				WholeFolder: msg.Role == contract.DeviceMachine}
			r.mu.Lock()
			fn := r.welcome
			r.mu.Unlock()
			if fn != nil {
				fn(wel)
			}
			if r.write(c, wel, "") == nil {
				r.mu.Lock()
				r.greeted = append(r.greeted, msg)
				r.mu.Unlock()
			}
			continue
		}
		r.record(m)
		id := messageID(data)
		if id == "" {
			continue
		}
		res, rerr := r.reply(m)
		if rerr != nil {
			ce := asError(rerr)
			_ = r.write(c, &contract.ErrorMsg{ReplyTo: id, Code: ce.Code, Message: ce.Message, Retryable: ce.Retryable}, "")
			continue
		}
		ack := &contract.AckMsg{ReplyTo: id}
		if res != nil {
			raw, _ := contract.Marshal(res)
			ack.Result = raw
		}
		_ = r.write(c, ack, "")
	}
}

func (r *Router) reply(m contract.Message) (any, error) {
	r.mu.Lock()
	fn := r.respond[m.MsgType()]
	r.mu.Unlock()
	if fn != nil {
		return fn(m)
	}
	switch msg := m.(type) {
	case *contract.LeaseRenewMsg:
		out := contract.LeaseRenewResult{Leases: []contract.LeaseRenewal{}}
		exp := time.Now().Add(time.Minute).UnixMilli()
		for _, l := range msg.Leases {
			out.Leases = append(out.Leases, contract.LeaseRenewal{SessionID: l.SessionID, Epoch: l.Epoch, OK: true, ExpiresAt: &exp})
		}
		return out, nil
	case *contract.SessionRegisterMsg:
		return contract.SessionRegisterResult{SessionID: msg.Session.SessionID}, nil
	}
	return nil, nil
}

func messageID(data []byte) string {
	var head struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &head)
	return head.ID
}

func asError(err error) *contract.Error {
	if ce, ok := err.(*contract.Error); ok {
		return ce
	}
	return contract.NewError(contract.CodeInternal, err.Error())
}

// AcceptTunnel takes an upgrade of GET /v1/ws/tunnel, says that the other side is there and returns the byte stream to it,
// which the test plays (stream.md §12.2).
func AcceptTunnel(w http.ResponseWriter, req *http.Request) (net.Conn, error) {
	c, err := websocket.Accept(w, req, &websocket.AcceptOptions{Subprotocols: []string{contract.TunnelSubprotocol}})
	if err != nil {
		return nil, err
	}
	c.SetReadLimit(contract.TunnelMessageMaxBytes)
	if err := c.Write(req.Context(), websocket.MessageText, []byte(contract.TunnelReady)); err != nil {
		return nil, err
	}
	return websocket.NetConn(context.Background(), c, websocket.MessageBinary), nil
}

// OfType returns the received messages of one type.
func OfType[T contract.Message](r *Router) []T {
	var out []T
	for _, m := range r.Received() {
		if v, ok := m.(T); ok {
			out = append(out, v)
		}
	}
	return out
}
