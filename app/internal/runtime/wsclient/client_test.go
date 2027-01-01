package wsclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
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

const fakeToken = "lfd_FAKE-ws-token"

// routerConn is one accepted device socket on the fake router.
type routerConn struct {
	ws     *websocket.Conn
	hello  contract.DeviceHelloMsg
	frames chan []byte
	pings  atomic.Int32
	done   chan struct{}
	code   atomic.Int32
}

func (rc *routerConn) send(t *testing.T, m contract.Message, id string) {
	t.Helper()
	data, err := contract.EncodeMessage(m, id, time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	_ = rc.ws.Write(context.Background(), websocket.MessageText, data)
}

func (rc *routerConn) sendRaw(s string) {
	_ = rc.ws.Write(context.Background(), websocket.MessageText, []byte(s))
}

// next returns the next non-heartbeat frame as a map.
func (rc *routerConn) next(t *testing.T) map[string]any {
	t.Helper()
	select {
	case f := <-rc.frames:
		var m map[string]any
		if err := json.Unmarshal(f, &m); err != nil {
			t.Fatalf("frame %s: %v", f, err)
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no frame from device")
		return nil
	}
}

type fakeRouter struct {
	t       *testing.T
	url     string
	conns   chan *routerConn
	reject  atomic.Int32 // HTTP status to answer the next upgrades with (0 = accept)
	page    atomic.Value // what a gateway answers in the router's place with that status, a string
	noPong  atomic.Bool
	welcome func(h contract.DeviceHelloMsg) *contract.DeviceWelcomeMsg
	headers chan http.Header
}

func newFakeRouter(t *testing.T) *fakeRouter {
	fr := &fakeRouter{t: t, conns: make(chan *routerConn, 16), headers: make(chan http.Header, 16)}
	srv := testnet.NewServer(t, http.HandlerFunc(fr.serve))
	fr.url = srv.URL
	return fr
}

func (fr *fakeRouter) serve(w http.ResponseWriter, r *http.Request) {
	select {
	case fr.headers <- r.Header.Clone():
	default:
	}
	if page, _ := fr.page.Load().(string); page != "" && fr.reject.Load() != 0 {
		w.WriteHeader(int(fr.reject.Load()))
		_, _ = io.WriteString(w, page)
		return
	}
	if st := fr.reject.Load(); st != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(int(st))
		code := map[int32]contract.ErrorCode{401: contract.CodeUnauthorized, 403: contract.CodeOriginMismatch, 404: contract.CodeNotFound, 400: contract.CodeUnsupportedVersion, 426: contract.CodeUpgradeRequired, 429: contract.CodeRateLimited}[st]
		retry := int64(30)
		_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: contract.ErrorBody{Code: code, Message: "rejected", RetryAfterMs: &retry}})
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{contract.WSSubprotocol}})
	if err != nil {
		return
	}
	ws.SetReadLimit(64 << 20)
	ctx := context.Background()
	_, data, err := ws.Read(ctx)
	if err != nil {
		return
	}
	rc := &routerConn{ws: ws, frames: make(chan []byte, 256), done: make(chan struct{})}
	if err := json.Unmarshal(data, &rc.hello); err != nil {
		fr.t.Errorf("hello: %v", err)
		return
	}
	wm := &contract.DeviceWelcomeMsg{ReplyTo: rc.hello.ID, DeviceID: "dev_1", Protocol: 1}
	if fr.welcome != nil {
		wm = fr.welcome(rc.hello)
	}
	if wm != nil {
		out, _ := contract.EncodeMessage(wm, "", time.Now().UnixMilli())
		_ = ws.Write(ctx, websocket.MessageText, out)
	}
	fr.conns <- rc
	go func() {
		defer close(rc.done)
		for {
			_, f, err := ws.Read(ctx)
			if err != nil {
				rc.code.Store(int32(websocket.CloseStatus(err)))
				return
			}
			if string(f) == pingFrame {
				rc.pings.Add(1)
				if !fr.noPong.Load() {
					_ = ws.Write(ctx, websocket.MessageText, []byte(pongFrame))
				}
				continue
			}
			rc.frames <- f
		}
	}()
}

func (fr *fakeRouter) accept(t *testing.T) *routerConn {
	t.Helper()
	select {
	case rc := <-fr.conns:
		return rc
	case <-time.After(5 * time.Second):
		t.Fatal("device did not connect")
		return nil
	}
}

func testConfig(fr *fakeRouter) Config {
	return Config{
		URL:       fr.url,
		Token:     func(context.Context) (string, error) { return fakeToken, nil },
		UserAgent: contract.UserAgent("0.1.0", contract.OSDarwin, contract.ArchARM64, contract.DeviceLaptop),
		Hello: func(context.Context) (*contract.DeviceHelloMsg, error) {
			return &contract.DeviceHelloMsg{InstanceID: "inst", Role: contract.DeviceLaptop, AppVersion: "0.1.0", OS: contract.OSDarwin, Arch: contract.ArchARM64}, nil
		},
		ReconnectBase: 5 * time.Millisecond,
		ReconnectMax:  20 * time.Millisecond,
		AckTimeout:    2 * time.Second,
	}
}

func start(t *testing.T, c *Client) (cancel func(), done chan error) {
	ctx, cancelFn := context.WithCancel(context.Background())
	done = make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	t.Cleanup(func() {
		cancelFn()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not return")
		}
	})
	return cancelFn, done
}

func waitState(t *testing.T, c *Client, s contract.ConnState) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for c.State() != s {
		if time.Now().After(deadline) {
			t.Fatalf("state %s, want %s", c.State(), s)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestHelloWelcomeCallsAndPushes(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	var order []string
	var omu sync.Mutex
	note := func(s string) { omu.Lock(); order = append(order, s); omu.Unlock() }
	cfg.OnWelcome = func(ctx context.Context, w contract.DeviceWelcomeMsg) { note("welcome:" + w.DeviceID) }
	c := New(cfg)
	release := NewDeferred()
	c.Handle(contract.TypeLeaseGranted, func(ctx context.Context, m contract.Message) (any, error) {
		note("granted:" + m.(*contract.LeaseGrantedMsg).Lease.SessionID)
		return nil, nil
	})
	c.Handle(contract.TypeSessionPrompt, func(ctx context.Context, m contract.Message) (any, error) {
		note("prompt")
		return release, nil
	})
	c.Handle(contract.TypeSessionCancel, func(ctx context.Context, m contract.Message) (any, error) {
		note("cancel")
		return nil, contract.NewError(contract.CodeSessionNotFound, "no such session")
	})
	start(t, c)
	rc := fr.accept(t)
	h := <-fr.headers
	if h.Get("Authorization") != "Bearer "+fakeToken || !strings.HasPrefix(h.Get("User-Agent"), "lunafold/0.1.0 (darwin/") || h.Get("Sec-WebSocket-Protocol") != contract.WSSubprotocol {
		t.Fatalf("headers %v", h)
	}
	if rc.hello.Type != contract.TypeHello || rc.hello.ID == "" || rc.hello.InstanceID != "inst" {
		t.Fatalf("hello %+v", rc.hello)
	}
	waitState(t, c, contract.ConnReady)
	if w, ok := c.Welcome(); !ok || w.DeviceID != "dev_1" {
		t.Fatal("welcome not stored")
	}

	// Pushes: granted, a prompt answered later, then cancel answered at once with an error.
	rc.send(t, &contract.LeaseGrantedMsg{Lease: contract.Lease{SessionID: "s1", Epoch: 1}}, "g1")
	rc.send(t, &contract.SessionPromptMsg{SessionID: "s1", Epoch: 1}, "p1")
	rc.send(t, &contract.SessionCancelMsg{SessionID: "s1", Epoch: 1}, "c1")
	rc.sendRaw(`{"v":1,"type":"future.thing","id":"u1","ts":1}`)
	got := map[string]map[string]any{}
	for i := 0; i < 3; i++ {
		f := rc.next(t)
		got[f["replyTo"].(string)] = f
	}
	if got["g1"]["type"] != "ack" || got["c1"]["type"] != "error" || got["c1"]["code"] != "session_not_found" || got["u1"]["type"] != "ack" {
		t.Fatalf("replies %v", got)
	}
	if _, ok := got["u1"]["result"]; ok {
		t.Fatal("unknown type must be acked without result")
	}
	release.Resolve(map[string]int{"n": 1}, nil)
	f := rc.next(t)
	if f["replyTo"] != "p1" || f["type"] != "ack" {
		t.Fatalf("deferred ack %v", f)
	}
	omu.Lock()
	if strings.Join(order, ",") != "welcome:dev_1,granted:s1,prompt,cancel" {
		t.Fatalf("order %v", order)
	}
	omu.Unlock()

	// A call gets its ack result; an error reply becomes *contract.Error.
	type out struct {
		res json.RawMessage
		err error
	}
	ch := make(chan out, 2)
	go func() {
		r, err := c.Call(context.Background(), &contract.LeaseRenewMsg{Leases: []contract.HeldLease{{SessionID: "s1", Epoch: 1}}})
		ch <- out{r, err}
	}()
	req := rc.next(t)
	if req["type"] != contract.TypeLeaseRenew || req["id"] == "" {
		t.Fatalf("renew frame %v", req)
	}
	rc.send(t, &contract.AckMsg{ReplyTo: req["id"].(string), Result: json.RawMessage(`{"leases":[]}`)}, "")
	if o := <-ch; o.err != nil || string(o.res) != `{"leases":[]}` {
		t.Fatalf("call %s %v", o.res, o.err)
	}
	go func() {
		r, err := c.Call(context.Background(), &contract.LeaseRequestMsg{SessionID: "s2", Kind: contract.RunnerTUI, Reason: "tui_prompt"})
		ch <- out{r, err}
	}()
	req = rc.next(t)
	rc.send(t, &contract.ErrorMsg{ReplyTo: req["id"].(string), Code: contract.CodeLeaseHeld, Message: "held", Retryable: true, Details: map[string]any{"holderDeviceId": "dev_m"}}, "")
	o := <-ch
	var e *contract.Error
	if !errors.As(o.err, &e) || e.Code != contract.CodeLeaseHeld || !e.Retryable || e.Details["holderDeviceId"] != "dev_m" {
		t.Fatalf("error reply %v", o.err)
	}

	// Malformed frame with an id gets invalid_message.
	rc.sendRaw(`{"v":1,"type":"lease.granted","id":"bad1","ts":1,"lease":"nope"}`)
	f = rc.next(t)
	if f["type"] != "error" || f["code"] != "invalid_message" || f["replyTo"] != "bad1" {
		t.Fatalf("invalid frame reply %v", f)
	}
	// Send works for id-less messages.
	if err := c.Send(&contract.DeviceStatusMsg{}); err != nil {
		t.Fatal(err)
	}
	if f := rc.next(t); f["type"] != contract.TypeDeviceStatus {
		t.Fatalf("send %v", f)
	}
}

// A handler learns how long its message was on its way, also when the router's clock is another one than this computer's.
func TestOnWay(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	cfg.Clock = fakes.NewClock(time.Now().Add(-time.Hour))
	c := New(cfg)
	took := make(chan time.Duration, 10)
	c.Handle(contract.TypeSessionCancel, func(ctx context.Context, _ contract.Message) (any, error) {
		took <- OnWay(ctx)
		return nil, nil
	})
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	for _, late := range []time.Duration{0, time.Minute, 0, 3 * time.Second} {
		data, err := contract.EncodeMessage(&contract.SessionCancelMsg{SessionID: "s1", Epoch: 1}, "c", time.Now().Add(-late).UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		rc.sendRaw(string(data))
		// The clock of this computer stands, so what the messages wait here is no part of it: never more than late.
		if got := <-took; got > late || late > 0 && got < late-20*time.Second && late > 20*time.Second {
			t.Errorf("a message of %v ago was on its way for %v", late, got)
		}
	}
	if OnWay(t.Context()) != 0 {
		t.Error("no message, and it was on its way")
	}
}

func TestInFlightLimitAndTooLarge(t *testing.T) {
	fr := newFakeRouter(t)
	c := New(testConfig(fr))
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = c.Call(context.Background(), &contract.PresenceAwakeMsg{})
		}()
	}
	var ids []string
	for i := 0; i < contract.WsMaxInFlight; i++ {
		ids = append(ids, rc.next(t)["id"].(string))
	}
	select {
	case f := <-rc.frames:
		t.Fatalf("frame beyond the in-flight limit: %s", f)
	case <-time.After(150 * time.Millisecond):
	}
	for _, id := range ids {
		rc.send(t, &contract.AckMsg{ReplyTo: id}, "")
	}
	for i := 0; i < 4; i++ {
		rc.send(t, &contract.AckMsg{ReplyTo: rc.next(t)["id"].(string)}, "")
	}
	wg.Wait()

	big := &contract.SessionEventsMsg{SessionID: "s", Events: []contract.CanonicalEventInput{{EventKey: "k", Data: json.RawMessage(`"` + strings.Repeat("x", contract.WsMessageMaxBytes) + `"`)}}}
	if _, err := c.Call(context.Background(), big); !contract.IsCode(err, contract.CodeTooLarge) {
		t.Fatalf("too large: %v", err)
	}
}

// presence.sleeping goes out through Announce (D-185): with every in-flight slot taken by calls the
// router has not acked, it is still written at once, and its ack still reaches it.
func TestAnnounceTakesNoInFlightSlot(t *testing.T) {
	fr := newFakeRouter(t)
	c := New(testConfig(fr))
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	for i := 0; i < contract.WsMaxInFlight+1; i++ {
		go func() { _, _ = c.Call(context.Background(), &contract.PresenceAwakeMsg{}) }()
	}
	for i := 0; i < contract.WsMaxInFlight; i++ {
		rc.next(t)
	}
	wait, err := c.Announce(context.Background(), &contract.PresenceSleepingMsg{Reason: "system_sleep", FlushBudgetMs: 4500})
	if err != nil {
		t.Fatal(err)
	}
	f := rc.next(t)
	if f["type"] != "presence.sleeping" {
		t.Fatalf("frame after the in-flight limit: %v", f)
	}
	rc.send(t, &contract.AckMsg{ReplyTo: f["id"].(string)}, "")
	if _, err := wait(); err != nil {
		t.Fatalf("ack of the announcement: %v", err)
	}
}

// Only a frame being written when presence.sleeping is announced goes before it: a frame asked
// for after Announce returned does not, even when its writer takes the write lock the moment the
// first frame lets it go (D-185, stream.md §8.8).
func TestAnnounceGoesAheadOfLaterFrames(t *testing.T) {
	fr := newFakeRouter(t)
	c := New(testConfig(fr))
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	c.mu.Lock()
	cn := c.cur
	c.mu.Unlock()
	cn.writeMu.Lock() // a frame is being written
	wait, err := c.Announce(context.Background(), &contract.PresenceSleepingMsg{Reason: "system_sleep", FlushBudgetMs: 4500})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // the announcement waits for the write lock
	next, err := contract.EncodeMessage(&contract.DeviceStatusMsg{}, "", time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	// One P: the writer that lets the lock go asks for its next frame before anything else runs.
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	cn.writeMu.Unlock()
	if err := cn.write(next); err != nil {
		t.Fatal(err)
	}
	f := rc.next(t)
	if f["type"] != "presence.sleeping" {
		t.Fatalf("first frame %v, want presence.sleeping", f["type"])
	}
	if g := rc.next(t); g["type"] != "device.status" {
		t.Fatalf("second frame %v, want device.status", g["type"])
	}
	rc.send(t, &contract.AckMsg{ReplyTo: f["id"].(string)}, "")
	if _, err := wait(); err != nil {
		t.Fatalf("ack of the announcement: %v", err)
	}
}

// Error frames that answer no pending call (no replyTo, or an unknown one) are connection-level
// errors: OnConnError gets them (the late grant ack's stale_epoch, modes.md §5.4). Send refuses
// frames over wsMessageMaxBytes without dropping the socket.
func TestConnErrorsAndSendSizeLimit(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	got := make(chan *contract.Error, 4)
	cfg.OnConnError = func(e *contract.Error) { got <- e }
	c := New(cfg)
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	rc.send(t, &contract.ErrorMsg{Code: contract.CodeStaleEpoch, Message: "the session lease moved on", Details: map[string]any{"sessionId": "s1", "currentEpoch": 3}}, "")
	rc.send(t, &contract.ErrorMsg{ReplyTo: "r_unknown", Code: contract.CodeStaleEpoch, Message: "late"}, "")
	for i := 0; i < 2; i++ {
		select {
		case e := <-got:
			if e.Code != contract.CodeStaleEpoch || (i == 0 && (e.Details["sessionId"] != "s1" || e.Details["currentEpoch"] != float64(3))) {
				t.Fatalf("conn error %d: %+v", i, e)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("conn error %d not delivered", i)
		}
	}
	big := &contract.SessionEphemeralMsg{SessionID: "s", Epoch: 1, Events: []contract.EphemeralEvent{{N: 1, TS: 1,
		Update: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"` + strings.Repeat("x", contract.WsMessageMaxBytes) + `"}}`)}}}
	if err := c.Send(big); !contract.IsCode(err, contract.CodeTooLarge) {
		t.Fatalf("send too large: %v", err)
	}
	if err := c.Send(&contract.DeviceStatusMsg{}); err != nil {
		t.Fatal(err)
	}
	if f := rc.next(t); f["type"] != contract.TypeDeviceStatus {
		t.Fatalf("frame after the refused one: %v", f["type"])
	}
	if c.State() != contract.ConnReady {
		t.Fatal("socket dropped")
	}
}

func TestAckTimeoutClosesWith4000AndReconnects(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	cfg.AckTimeout = 100 * time.Millisecond
	c := New(cfg)
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	_, err := c.Call(context.Background(), &contract.PresenceAwakeMsg{})
	if !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("err %v", err)
	}
	<-rc.done
	if rc.code.Load() != contract.CloseInvalidMessage {
		t.Fatalf("close code %d", rc.code.Load())
	}
	rc2 := fr.accept(t)
	if rc2.hello.ID == rc.hello.ID {
		t.Fatal("hello id reused")
	}
}

func TestHeartbeatsAndOfflineWatchdog(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	cfg.HeartbeatInterval = 20 * time.Millisecond
	cfg.OfflineAfter = 300 * time.Millisecond
	var silent atomic.Int32
	cfg.OnSilent = func() { silent.Add(1) }
	c := New(cfg)
	start(t, c)
	rc := fr.accept(t)
	time.Sleep(150 * time.Millisecond)
	if rc.pings.Load() < 3 || silent.Load() != 0 {
		t.Fatalf("pings %d, found silent %d times", rc.pings.Load(), silent.Load())
	}
	select {
	case <-rc.done:
		t.Fatal("closed while pongs arrive")
	default:
	}
	fr.noPong.Store(true)
	select {
	case <-rc.done:
	case <-time.After(3 * time.Second):
		t.Fatal("watchdog did not close a silent socket")
	}
	if silent.Load() != 1 { // the file sync waits no longer then for what is on its way (D-1491)
		t.Fatalf("found silent %d times", silent.Load())
	}
	fr.noPong.Store(false)
	fr.accept(t)
}

func TestCloseCodes(t *testing.T) {
	stops := map[int]StopReason{
		contract.CloseUnsupportedVersion: StopUnsupportedVersion,
		contract.CloseUnauthorized:       StopUnauthorized,
		contract.CloseForbidden:          StopForbidden,
	}
	for code, want := range stops {
		fr := newFakeRouter(t)
		c := New(testConfig(fr))
		_, done := start(t, c)
		rc := fr.accept(t)
		_ = rc.ws.Close(websocket.StatusCode(code), "x")
		select {
		case err := <-done:
			var se *StopError
			if !errors.As(err, &se) || se.Reason != want || c.Status().Stopped != want {
				t.Fatalf("code %d: %v", code, err)
			}
			done <- nil
		case <-time.After(5 * time.Second):
			t.Fatalf("code %d did not stop", code)
		}
	}
	for _, code := range []int{contract.CloseNormal, contract.CloseGoingAway, contract.CloseTooBig, contract.CloseInternal, contract.CloseInvalidMessage, contract.CloseServerError} {
		fr := newFakeRouter(t)
		c := New(testConfig(fr))
		start(t, c)
		rc := fr.accept(t)
		_ = rc.ws.Close(websocket.StatusCode(code), "x")
		fr.accept(t)
	}
}

// machine.md §1.4: a token that is refused while the socket is open (close 4401) moves to the next token source as a 401
// at the upgrade does, and the client stops when there is none left.
func TestAClosedSocketAsksForAnotherToken(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	var asked atomic.Int32
	cfg.OnUnauthorized = func(context.Context) bool { return asked.Add(1) == 1 }
	_, done := start(t, New(cfg))
	for range 2 {
		rc := fr.accept(t)
		_ = rc.ws.Close(contract.CloseUnauthorized, "unauthorized")
	}
	select {
	case err := <-done:
		var se *StopError
		if !errors.As(err, &se) || se.Reason != StopUnauthorized || asked.Load() != 2 {
			t.Fatalf("asked %d times, then %v", asked.Load(), err)
		}
		done <- nil
	case <-time.After(5 * time.Second):
		t.Fatal("no stop without another token")
	}
}

func TestReplacedThreeTimesStops(t *testing.T) {
	fr := newFakeRouter(t)
	c := New(testConfig(fr))
	_, done := start(t, c)
	for i := 0; i < 3; i++ {
		rc := fr.accept(t)
		_ = rc.ws.Close(contract.CloseReplaced, "replaced")
	}
	select {
	case err := <-done:
		var se *StopError
		if !errors.As(err, &se) || se.Reason != StopDuplicateInstance {
			t.Fatalf("err %v", err)
		}
		if st := c.Status(); st.LastError == nil || st.LastError.Code != "duplicate_instance" {
			t.Fatalf("status %+v", st)
		}
		done <- nil
	case <-time.After(5 * time.Second):
		t.Fatal("no stop after 3 x 4409")
	}
}

// A manual reconnect is served at once; it must not also cut the next 4409 wait short (stream.md
// §4.3), or two processes of one device replace each other without the reconnectMaxMs pause.
func TestReplacedAfterAManualReconnectStillWaits(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	cfg.ReconnectMax = 5 * time.Second
	c := New(cfg)
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	c.Reconnect()
	<-rc.done
	rc2 := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	_ = rc2.ws.Close(contract.CloseReplaced, "replaced")
	select {
	case <-fr.conns:
		t.Fatal("reconnected at once after 4409")
	case <-time.After(300 * time.Millisecond):
	}
}

// A wake while connected (did-wake: SetOnline(true) with the socket up) and one during the wait do
// not shorten the reconnectMaxMs a 4409 asks for (stream.md §4.3): the newer instance keeps the
// device until then.
func TestReplacedWaitIgnoresWakes(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	cfg.ReconnectMax = 5 * time.Second
	c := New(cfg)
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	c.SetOnline(true)
	_ = rc.ws.Close(contract.CloseReplaced, "replaced")
	select {
	case <-fr.conns:
		t.Fatal("a wake from before the 4409 cut its wait")
	case <-time.After(300 * time.Millisecond):
	}
	c.SetOnline(true)
	select {
	case <-fr.conns:
		t.Fatal("a wake during the 4409 wait cut it")
	case <-time.After(300 * time.Millisecond):
	}
}

// A 4409 tells the node that another process connected as this device (CR-4); other closes do not.
func TestReplacedCallsOnReplaced(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	var replaced atomic.Int32
	cfg.OnReplaced = func() { replaced.Add(1) }
	c := New(cfg)
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	_ = rc.ws.Close(contract.CloseReplaced, "replaced")
	rc2 := fr.accept(t)
	if n := replaced.Load(); n != 1 {
		t.Fatalf("OnReplaced ran %d times after a 4409", n)
	}
	waitState(t, c, contract.ConnReady)
	_ = rc2.ws.Close(contract.CloseNormal, "normal")
	fr.accept(t)
	if n := replaced.Load(); n != 1 {
		t.Fatalf("OnReplaced ran %d times after a normal close", n)
	}
}

func TestRateLimitedWaitsRetryAfter(t *testing.T) {
	fr := newFakeRouter(t)
	c := New(testConfig(fr))
	start(t, c)
	rc := fr.accept(t)
	retry := int64(400)
	rc.send(t, &contract.ErrorMsg{Code: contract.CodeRateLimited, Message: "slow down", Retryable: true, RetryAfterMs: &retry}, "")
	time.Sleep(50 * time.Millisecond)
	closedAt := time.Now()
	_ = rc.ws.Close(contract.CloseRateLimited, "rate_limited")
	fr.accept(t)
	if d := time.Since(closedAt); d < 350*time.Millisecond {
		t.Fatalf("reconnected after %v, want >= retryAfterMs", d)
	}
	waitState(t, c, contract.ConnReady)
	if st := c.Status(); st.LastError != nil {
		t.Fatalf("error not cleared after welcome: %+v", st.LastError)
	}
}

// Two computers with one identity (modes.md §2, D-403): the router first lets the newer one wait, then tells it that
// it is a copy. The client keeps the wait, then stops with the code a server enrolls with; a laptop gets none.
func TestACopyWaitsThenStops(t *testing.T) {
	code, exp := "lfe_FAKE-copy", int64(1_800_000_000_000)
	for _, c := range []contract.DeviceCopiedMsg{{DeviceName: "build-box", EnrollmentCode: &code, ExpiresAt: &exp}, {DeviceName: "MacBook"}} {
		fr := newFakeRouter(t)
		fr.welcome = func(contract.DeviceHelloMsg) *contract.DeviceWelcomeMsg { return nil }
		cl := New(testConfig(fr))
		_, done := start(t, cl)
		rc := fr.accept(t)
		wait := int64(400)
		rc.send(t, &contract.ErrorMsg{ReplyTo: rc.hello.ID, Code: contract.CodeUnavailable, Message: "another computer uses this identity", Retryable: true, RetryAfterMs: &wait}, "")
		closedAt := time.Now()
		_ = rc.ws.Close(contract.CloseRateLimited, "unavailable")
		rc = fr.accept(t)
		if d := time.Since(closedAt); d < 350*time.Millisecond {
			t.Fatalf("said hello again after %v, want >= retryAfterMs", d)
		}
		c.ReplyTo = rc.hello.ID
		rc.send(t, &c, "")
		_ = rc.ws.Close(contract.CloseForbidden, "copied")
		select {
		case err := <-done:
			var se *StopError
			if !errors.As(err, &se) || se.Reason != StopDuplicateInstance || se.Copied == nil || se.Copied.DeviceName != c.DeviceName ||
				(se.Copied.EnrollmentCode == nil) != (c.EnrollmentCode == nil) || c.EnrollmentCode != nil && *se.Copied.EnrollmentCode != code {
				t.Fatalf("stopped with %v", err)
			}
			if st := cl.Status(); st.Stopped != StopDuplicateInstance || st.LastError == nil || st.LastError.Code != "duplicate_instance" {
				t.Fatalf("status %+v", st)
			}
			done <- nil
		case <-time.After(5 * time.Second):
			t.Fatal("a copy did not stop")
		}
	}
}

func TestUpgradeFailures(t *testing.T) {
	for status, want := range map[int32]StopReason{401: StopUnauthorized, 403: StopForbidden, 400: StopUnsupportedVersion, 426: StopUnsupportedVersion} {
		fr := newFakeRouter(t)
		fr.reject.Store(status)
		c := New(testConfig(fr))
		_, done := start(t, c)
		select {
		case err := <-done:
			var se *StopError
			if !errors.As(err, &se) || se.Reason != want {
				t.Fatalf("%d: %v", status, err)
			}
			done <- nil
		case <-time.After(5 * time.Second):
			t.Fatalf("%d: no stop", status)
		}
	}
	// 429 retries; an unauthorized fallback retries at once with a new token.
	fr := newFakeRouter(t)
	fr.reject.Store(429)
	cfg := testConfig(fr)
	var fallbacks atomic.Int32
	cfg.OnUnauthorized = func(context.Context) bool { fallbacks.Add(1); fr.reject.Store(0); return true }
	c := New(cfg)
	start(t, c)
	time.Sleep(100 * time.Millisecond)
	fr.reject.Store(401)
	fr.accept(t)
	if fallbacks.Load() != 1 {
		t.Fatalf("fallbacks %d", fallbacks.Load())
	}
}

// The page of a gateway between this device and the router, such as the login of a hotel, is not the router's word: the
// client tries again, as after a lost connection, and gives no token up for it. It stops at the router's own answer.
func TestAGatewaysPageStopsNothing(t *testing.T) {
	pages := map[int32]string{
		403: "<html>Please sign in to the hotel's network</html>", 401: `{"message":"Unauthorized"}`,
		400: `{"error":{"code":"bad_thing","message":"no"}}`, 426: "",
	}
	for status, page := range pages {
		fr := newFakeRouter(t)
		fr.page.Store(page + " ") // an empty one is a page too
		fr.reject.Store(status)
		cfg := testConfig(fr)
		var asked atomic.Int32 // for another token
		cfg.OnUnauthorized = func(context.Context) bool { asked.Add(1); return false }
		c := New(cfg)
		_, done := start(t, c)
		for range 3 { // it was asked, refused and asked again
			select {
			case <-fr.headers:
			case err := <-done:
				t.Fatalf("%d: a gateway's page ended the connection: %v", status, err)
			case <-time.After(5 * time.Second):
				t.Fatalf("%d: no more tries", status)
			}
		}
		if st := c.Status(); st.Stopped != "" || asked.Load() != 0 {
			t.Errorf("%d: stopped as %q, and the token was given up %d times", status, st.Stopped, asked.Load())
		}
		fr.reject.Store(0)
		rc := fr.accept(t)
		waitState(t, c, contract.ConnReady)

		fr.page.Store("")
		fr.reject.Store(401)
		_ = rc.ws.CloseNow()
		select {
		case err := <-done:
			var se *StopError
			if !errors.As(err, &se) || se.Reason != StopUnauthorized || asked.Load() != 1 {
				t.Fatalf("%d: then the router's own 401: %v, asked %d times", status, err, asked.Load())
			}
			done <- nil
		case <-time.After(5 * time.Second):
			t.Fatalf("%d: the router's own 401 did not stop it", status)
		}
	}
}

// ahead is the system's clock, some time ahead of it.
type ahead struct {
	contract.Clock
	by atomic.Int64
}

func (c *ahead) Now() time.Time { return c.Clock.Now().Add(time.Duration(c.by.Load())) }

// Cloudflare's own 404 for minutes is a deploy or an outage: nothing is said of the hub, and it goes on. One that stays is a hub
// that somebody deleted, and the client still tries, for it may come back.
func TestAHubThatIsGone(t *testing.T) {
	fr := newFakeRouter(t)
	fr.page.Store("<html>There is nothing here yet</html>")
	fr.reject.Store(404)
	cfg, clock := testConfig(fr), &ahead{Clock: contract.SystemClock}
	cfg.Clock = clock
	c := New(cfg)
	_, done := start(t, c)
	tries := func(n int) *contract.ErrorBody {
		t.Helper()
		for range n {
			select {
			case <-fr.headers:
			case err := <-done:
				t.Fatalf("it stopped: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("no more tries")
			}
		}
		return c.Status().LastError
	}
	gone := func(e *contract.ErrorBody) bool { return e != nil && e.Details["gone"] == true }
	tries(2)
	clock.by.Store(int64(contract.HubGoneAfterMs*time.Millisecond - time.Minute))
	if e := tries(3); e == nil || gone(e) {
		t.Errorf("after nine minutes: %+v", e)
	}
	fr.reject.Store(0)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	if e := c.Status().LastError; e != nil {
		t.Errorf("it is back: %+v", e)
	}
	fr.reject.Store(404)
	_ = rc.ws.CloseNow()
	if e := tries(4); gone(e) {
		t.Error("the time before it was back counts")
	}
	clock.by.Store(int64(2 * contract.HubGoneAfterMs * time.Millisecond))
	if e := tries(3); !gone(e) {
		t.Errorf("after ten minutes more: %+v", e)
	}
	// The hub's own 404 is a hub.
	fr.page.Store("")
	if e := tries(3); gone(e) {
		t.Errorf("the hub's own answer: %+v", e)
	}
}

// Cloudflare stopped the hub for the day: its answer stays whole, for the status names the time that stands in it.
func TestAUsedUpDayKeepsItsTime(t *testing.T) {
	const body = `{"error":{"code":"platform_quota_exceeded","message":"a Cloudflare daily quota is used up","retryable":true,"retryAfterMs":62484000,` +
		`"details":{"quota":"doRowsWrittenPerDay","resetAt":1798329600000}}}`
	e := UpgradeError(&http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(body))}, errors.New("no upgrade"))
	c := New(Config{})
	c.setLastError(e)
	got := c.Status().LastError
	if got == nil || got.Code != contract.CodePlatformQuotaExceeded || got.Details["resetAt"] != float64(1798329600000) || got.Details["quota"] != "doRowsWrittenPerDay" {
		t.Fatalf("%+v", got)
	}
}

func TestOfflineSwitchAndReconnect(t *testing.T) {
	fr := newFakeRouter(t)
	c := New(testConfig(fr))
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	c.SetOnline(false)
	<-rc.done
	waitState(t, c, contract.ConnDisconnected)
	if err := c.Send(&contract.DeviceStatusMsg{}); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("send offline: %v", err)
	}
	if _, err := c.Call(context.Background(), &contract.PresenceAwakeMsg{}); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("call offline: %v", err)
	}
	select {
	case <-fr.conns:
		t.Fatal("reconnected while offline")
	case <-time.After(100 * time.Millisecond):
	}
	c.SetOnline(true)
	rc2 := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	c.Reconnect()
	<-rc2.done
	if rc2.code.Load() != contract.CloseNormal {
		t.Fatalf("reconnect close code %d", rc2.code.Load())
	}
	fr.accept(t)
}

func TestBackoffPolicy(t *testing.T) {
	maxRnd := func(n int64) int64 { return n - 1 }
	tm := timing{base: time.Second, max: 30 * time.Second, rnd: maxRnd}
	for n, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second} {
		if got := tm.backoff(n); got != want {
			t.Fatalf("attempt %d: %v want %v", n, got, want)
		}
	}
	if d := tm.decide(contract.CloseGoingAway, 5, 0, 0); d.delay != time.Second || d.countAttempt {
		t.Fatalf("1001 %+v", d)
	}
	if d := tm.decide(contract.CloseUnavailable, 0, 0, 0); d.delay != 60*time.Second {
		t.Fatalf("4503 floor %+v", d)
	}
	if d := tm.decide(contract.CloseRateLimited, 0, 0, 9*time.Second); d.delay != 9*time.Second {
		t.Fatalf("4429 %+v", d)
	}
	if d := tm.decide(contract.CloseReplaced, 0, 1, 0); d.delay != 30*time.Second || d.stop != "" {
		t.Fatalf("4409 %+v", d)
	}
	if d := tm.decide(contract.CloseReplaced, 0, 3, 0); d.stop != StopDuplicateInstance {
		t.Fatalf("4409x3 %+v", d)
	}
	zero := timing{base: time.Second, max: 30 * time.Second, rnd: func(int64) int64 { return 0 }}
	if d := zero.decide(-1, 3, 0, 0); d.delay != 0 || !d.countAttempt {
		t.Fatalf("abnormal %+v", d)
	}
	if deviceURL("https://x.example") != "wss://x.example/v1/ws/device" || deviceURL("http://127.0.0.1:18300") != "ws://127.0.0.1:18300/v1/ws/device" {
		t.Fatal("device url")
	}
}

func TestBackoffResetAfterLongConnection(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	cfg.ResetAfter = 50 * time.Millisecond
	cfg.ReconnectBase = 400 * time.Millisecond
	cfg.ReconnectMax = 400 * time.Millisecond
	cfg.Rand = func(n int64) int64 { return n - 1 }
	c := New(cfg)
	start(t, c)
	rc := fr.accept(t)
	time.Sleep(80 * time.Millisecond)
	closed := time.Now()
	_ = rc.ws.Close(contract.CloseInternal, "internal")
	fr.accept(t)
	if d := time.Since(closed); d < 350*time.Millisecond || d > 2*time.Second {
		t.Fatalf("first backoff %v", d)
	}
}

func TestWelcomeRejectedByOnWelcomeDispatchesNothing(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	var welcomes atomic.Int32
	var c *Client
	cfg.OnWelcome = func(ctx context.Context, w contract.DeviceWelcomeMsg) {
		if welcomes.Add(1) == 1 {
			time.Sleep(50 * time.Millisecond) // the push below is already buffered
			c.Reconnect()
		}
	}
	c = New(cfg)
	got := make(chan string, 4)
	c.Handle(contract.TypeLeaseGranted, func(ctx context.Context, m contract.Message) (any, error) {
		got <- m.(*contract.LeaseGrantedMsg).Lease.SessionID
		return nil, nil
	})
	start(t, c)
	rc := fr.accept(t)
	rc.send(t, &contract.LeaseGrantedMsg{Lease: contract.Lease{SessionID: "first"}}, "r1")
	<-rc.done
	if rc.code.Load() != contract.CloseNormal {
		t.Fatalf("close code %d, want 1000", rc.code.Load())
	}
	rc2 := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	rc2.send(t, &contract.LeaseGrantedMsg{Lease: contract.Lease{SessionID: "second"}}, "r2")
	select {
	case sid := <-got:
		if sid != "second" {
			t.Fatalf("dispatched %q from the rejected welcome's socket", sid)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("push on the accepted socket not dispatched")
	}
}

// What sleeps does not pass the connection (contracts/launch.md §3): an order gets the refusal and not the ack of an unknown
// type, one without an id is dropped, no handler sees either, and nothing of it goes out. The rest goes on.
func TestWhatSleepsDoesNotPass(t *testing.T) {
	fr := newFakeRouter(t)
	cfg := testConfig(fr)
	cfg.Sleeping = contract.SleepingIn(nil)
	c := New(cfg)
	for typ := range contract.SleepingMessages {
		c.Handle(typ, func(context.Context, contract.Message) (any, error) {
			t.Errorf("a handler got %s", typ)
			return nil, nil
		})
	}
	settings := make(chan struct{}, 2)
	c.Handle(contract.TypeSettingsChanged, func(context.Context, contract.Message) (any, error) {
		settings <- struct{}{}
		return nil, nil
	})
	start(t, c)
	rc := fr.accept(t)
	waitState(t, c, contract.ConnReady)
	rc.send(t, &contract.SessionPromptMsg{SessionID: "s1", Epoch: 1}, "")
	rc.send(t, &contract.SessionPromptMsg{SessionID: "s1", Epoch: 1}, "p1")
	f := rc.next(t) // the first reply is to the second one: the first got none
	if d, _ := f["details"].(map[string]any); f["type"] != "error" || f["replyTo"] != "p1" || f["code"] != string(contract.CodeNotSupported) ||
		f["message"] != contract.NotInThisVersion || d["reason"] != "not_in_this_version" || d["feature"] != string(contract.FeatureSessions) {
		t.Errorf("a prompt got %v", f)
	}
	rc.send(t, &contract.SettingsChangedMsg{}, "")
	select {
	case <-settings:
	case <-time.After(5 * time.Second):
		t.Error("what is in this version did not come")
	}

	msg := &contract.LeaseRenewMsg{Leases: []contract.HeldLease{{SessionID: "s1", Epoch: 1}}}
	_, called := c.Call(t.Context(), msg)
	for name, err := range map[string]error{"Call": called, "Send": c.Send(msg)} {
		var e *contract.Error
		if !errors.As(err, &e) || e.Code != contract.CodeNotSupported {
			t.Errorf("%s of a lease: %v", name, err)
		}
	}
	if err := c.Send(&contract.DeviceStatusMsg{}); err != nil {
		t.Fatal(err)
	}
	if f = rc.next(t); f["type"] != contract.TypeDeviceStatus {
		t.Errorf("sent %v", f)
	}
}
