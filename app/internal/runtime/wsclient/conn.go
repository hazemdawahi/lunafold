package wsclient

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	pingFrame    = `{"v":1,"type":"ping"}`
	pongFrame    = `{"v":1,"type":"pong"}`
	writeTimeout = 10 * time.Second
)

// result describes how one connection ended.
type result struct {
	code       int // close code; -1 without a close frame
	welcomed   bool
	livedLong  bool
	stop       StopReason
	retryAfter time.Duration
	err        *contract.Error
	manual     bool                      // closed by SetOnline(false) or Reconnect: no backoff
	nobody     bool                      // Cloudflare answered in the place of the hub
	copied     *contract.DeviceCopiedMsg // the router's answer to a copy of another computer
}

type reply struct {
	result json.RawMessage
	err    error
}

type conn struct {
	c       *Client
	ws      *websocket.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	writeMu sync.Mutex

	// ahead are the frames send(ahead) queued: whoever takes writeMu next writes them before its
	// own frame, so no frame asked for later goes out first (Client.Announce).
	amu   sync.Mutex
	ahead []aheadFrame

	pmu     sync.Mutex
	pending map[string]chan reply

	closed    chan struct{}
	closeOnce sync.Once
	selfCode  atomic.Int64
	manual    atomic.Bool
	lastFrame atomic.Int64

	qmu    sync.Mutex
	queue  []inbound
	qready chan struct{}

	retryAfter atomic.Int64
	// quickest is the smallest difference between this computer's clock and a frame's ts: what the clocks differ by, and the
	// quickest way of a frame. Only the reading goroutine writes it.
	quickest atomic.Int64
}

type inbound struct {
	id  string
	ts  int64
	msg contract.Message
}

// came notes when a frame of the router arrived that was sent at ts by its clock.
func (cn *conn) came(ts int64) {
	if late := cn.now().UnixMilli() - ts; ts > 0 && late < cn.quickest.Load() {
		cn.quickest.Store(late)
	}
}

type onWay struct{}

// OnWay is how long the message of a handler was on its way and waited here, more than the quickest frame of its
// connection: the clocks of two computers can differ. It is 0 with another ctx.
func OnWay(ctx context.Context) time.Duration {
	d, _ := ctx.Value(onWay{}).(time.Duration)
	return d
}

// WithOnWay is the ctx of a handler whose message took d (tests).
func WithOnWay(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, onWay{}, d)
}

func (c *Client) connectOnce(ctx context.Context) result {
	cfg := c.cfg
	token, err := cfg.Token(ctx)
	if err != nil {
		e := contract.NewError(contract.CodeUnauthorized, "no device token: "+err.Error())
		c.setLastError(e)
		return result{code: -1, stop: StopUnauthorized, err: e}
	}
	hello, err := cfg.Hello(ctx)
	if err != nil {
		c.setLastError(asError(err))
		return result{code: -1}
	}
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+token)
	if cfg.UserAgent != "" {
		hdr.Set("User-Agent", cfg.UserAgent)
	}
	dctx, dcancel := context.WithTimeout(ctx, cfg.AckTimeout)
	ws, resp, err := websocket.Dial(dctx, deviceURL(cfg.URL), &websocket.DialOptions{
		HTTPClient:   cfg.HTTPClient,
		HTTPHeader:   hdr,
		Subprotocols: []string{contract.WSSubprotocol},
	})
	dcancel()
	if err != nil {
		return c.upgradeFailure(resp, err)
	}
	if ws.Subprotocol() != contract.WSSubprotocol {
		cfg.Logger.Warn("router did not select the lunafold.v1 subprotocol")
	}
	ws.SetReadLimit(contract.WsReceiveMaxBytes)
	cctx, cancel := context.WithCancel(ctx)
	cn := &conn{c: c, ws: ws, ctx: cctx, cancel: cancel, pending: map[string]chan reply{}, closed: make(chan struct{}), qready: make(chan struct{}, 1)}
	cn.quickest.Store(math.MaxInt64)
	cn.touch()
	c.mu.Lock()
	c.cur = cn
	c.mu.Unlock()
	return cn.serve(hello)
}

// UpgradeError is why the router took no WebSocket: the error of its answer, or unavailable without one.
func UpgradeError(resp *http.Response, err error) *contract.Error {
	if resp == nil {
		return contract.NewError(contract.CodeUnavailable, "router unreachable: "+err.Error())
	}
	if resp.Body != nil {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		var er contract.ErrorResponse
		if json.Unmarshal(data, &er) == nil && er.Error.Code != "" {
			return contract.HubError(er.Error, resp.StatusCode)
		}
	}
	e := contract.Errorf(contract.CodeUnavailable, "upgrade failed with status %d", resp.StatusCode)
	e.Status = resp.StatusCode
	return e
}

// statusNoOrigin is Cloudflare's answer for a name that leads nowhere any more.
const statusNoOrigin = 530

func (c *Client) upgradeFailure(resp *http.Response, err error) result {
	e := UpgradeError(resp, err)
	// Cloudflare's own page in the place of the hub: a deploy or an outage gives one for minutes, a hub that was deleted for good.
	nobody := resp != nil && e.Code == contract.CodeUnavailable && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == statusNoOrigin)
	if nobody {
		if c.nobodySince.IsZero() {
			c.nobodySince = c.cfg.Clock.Now()
		}
		if c.cfg.Clock.Now().Sub(c.nobodySince) >= contract.HubGoneAfterMs*time.Millisecond {
			e = e.WithDetails(map[string]any{"gone": true})
		}
	}
	c.setLastError(e)
	res := result{code: -1, err: e, nobody: nobody}
	if resp == nil {
		return res
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusBadRequest, http.StatusUpgradeRequired:
		switch e.Code { // the router's own word; any other page, such as a hotel's login, is a lost connection
		case contract.CodeUnauthorized:
			res.stop = StopUnauthorized
		case contract.CodeForbidden, contract.CodeOriginMismatch:
			res.stop = StopForbidden
		case contract.CodeUnsupportedVersion, contract.CodeUpgradeRequired:
			res.stop = StopUnsupportedVersion
		}
	case http.StatusTooManyRequests:
		res.code = contract.CloseRateLimited
		res.retryAfter = ms(e.RetryAfterMs)
	}
	return res
}

func (cn *conn) now() time.Time { return cn.c.cfg.Clock.Now() }
func (cn *conn) touch()         { cn.lastFrame.Store(cn.now().UnixNano()) }

// serve sends hello, waits for welcome, then reads until the socket ends.
func (cn *conn) serve(hello *contract.DeviceHelloMsg) result {
	c := cn.c
	cfg := c.cfg
	defer cn.cancel()
	helloID := contract.NewULID(cn.now())
	data, err := contract.EncodeMessage(hello, helloID, cn.now().UnixMilli())
	var res result
	if err == nil {
		if cfg.OnHello != nil {
			cfg.OnHello()
		}
		err = cn.write(data)
	}
	if err != nil {
		cn.abort()
	}
	helloTimer := cfg.Clock.NewTimer(cfg.AckTimeout)
	go func() {
		select {
		case <-helloTimer.C():
			cn.abort()
		case <-cn.closed:
		}
	}()
	var welcomedAt time.Time
	for {
		typ, frame, rerr := cn.ws.Read(cn.ctx)
		if rerr != nil {
			res.code = int(websocket.CloseStatus(rerr))
			if sc := cn.selfCode.Load(); sc != 0 {
				res.code = int(sc)
			}
			break
		}
		cn.touch()
		if typ != websocket.MessageText {
			cfg.Logger.Warn("router sent a binary frame")
			continue
		}
		if !res.welcomed {
			w, copied, herr := cn.helloPhase(frame, helloID)
			if copied != nil {
				// Another computer is connected with this identity and keeps it (stream.md §5, D-403).
				res.copied, res.stop = copied, StopDuplicateInstance
				res.err = contract.NewError(contract.ErrorCode(contract.WarnDuplicateInstance), "another computer uses the identity of "+copied.DeviceName)
				break
			}
			if herr != nil {
				res.err = herr
				c.setLastError(herr)
				continue
			}
			if w == nil {
				continue
			}
			helloTimer.Stop()
			res.welcomed = true
			welcomedAt = cn.now()
			cn.came(w.TS)
			cn.onWelcome(w)
			continue
		}
		cn.handleFrame(frame)
	}
	cn.shutdown()
	if res.welcomed && cn.now().Sub(welcomedAt) >= cfg.ResetAfter {
		res.livedLong = true
	}
	res.manual = cn.manual.Load()
	res.retryAfter = time.Duration(cn.retryAfter.Load())
	return res
}

// helloPhase handles frames before welcome; it returns the welcome, or the device.copied sent in its
// place, when it arrives.
func (cn *conn) helloPhase(frame []byte, helloID string) (*contract.DeviceWelcomeMsg, *contract.DeviceCopiedMsg, *contract.Error) {
	if string(frame) == pingFrame {
		_ = cn.writeString(pongFrame)
		return nil, nil, nil
	}
	msg, err := contract.DecodeMessage(contract.DeviceChannel, frame)
	if err != nil {
		return nil, nil, asError(err)
	}
	switch m := msg.(type) {
	case *contract.DeviceWelcomeMsg:
		if m.ReplyTo == helloID {
			return m, nil, nil
		}
	case *contract.DeviceCopiedMsg:
		if m.ReplyTo == helloID {
			return nil, m, nil
		}
	case *contract.ErrorMsg:
		e := m.Err()
		cn.noteRetryAfter(e)
		return nil, nil, e
	}
	return nil, nil, nil
}

func (cn *conn) onWelcome(w *contract.DeviceWelcomeMsg) {
	c := cn.c
	now := cn.now()
	c.mu.Lock()
	c.welcome = w
	c.status.LastConnectedAt = &now
	c.status.LastError = nil
	c.status.Stopped = ""
	c.mu.Unlock()
	if c.cfg.OnWelcome != nil {
		c.cfg.OnWelcome(cn.ctx, *w)
	}
	if cn.selfCode.Load() != 0 {
		// OnWelcome closed this socket (Reconnect, SetOnline(false)): nothing pushed on it runs.
		cn.closeOnce.Do(func() { close(cn.closed) })
		return
	}
	go cn.heartbeat()
	go cn.watchdog()
	go cn.dispatch()
	c.setState(contract.ConnReady)
}

func (cn *conn) heartbeat() {
	t := cn.c.cfg.Clock.NewTicker(cn.c.cfg.HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-cn.closed:
			return
		case <-t.C():
			if err := cn.writeString(pingFrame); err != nil {
				return
			}
		}
	}
}

// watchdog closes the socket after OfflineAfter without any frame (stream.md §3).
func (cn *conn) watchdog() {
	limit := cn.c.cfg.OfflineAfter
	t := cn.c.cfg.Clock.NewTimer(limit)
	defer t.Stop()
	for {
		select {
		case <-cn.closed:
			return
		case <-t.C():
			idle := cn.now().Sub(time.Unix(0, cn.lastFrame.Load()))
			if idle >= limit {
				cn.c.cfg.Logger.Warn("router silent; reconnecting", "idleMs", idle.Milliseconds())
				if cn.c.cfg.OnSilent != nil {
					cn.c.cfg.OnSilent()
				}
				cn.abort()
				return
			}
			t.Reset(limit - idle)
		}
	}
}

func (cn *conn) handleFrame(frame []byte) {
	switch string(frame) {
	case pingFrame:
		_ = cn.writeString(pongFrame)
		return
	case pongFrame:
		return
	}
	var head struct {
		ID string `json:"id"`
		TS int64  `json:"ts"`
	}
	_ = json.Unmarshal(frame, &head)
	cn.came(head.TS)
	msg, err := contract.DecodeMessage(contract.DeviceChannel, frame)
	if err != nil {
		cn.c.cfg.Logger.Warn("invalid router frame", "code", string(contract.CodeOf(err)))
		cn.replyErr(head.ID, err)
		return
	}
	switch m := msg.(type) {
	case *contract.AckMsg:
		cn.resolve(m.ReplyTo, reply{result: m.Result})
	case *contract.ErrorMsg:
		e := m.Err()
		if m.ReplyTo != "" && cn.resolve(m.ReplyTo, reply{err: e}) {
			return
		}
		// No replyTo, or one that answers no pending call: a connection-level error.
		cn.noteRetryAfter(e)
		cn.c.setLastError(e)
		if cn.c.cfg.OnConnError != nil {
			cn.c.cfg.OnConnError(e)
		}
	case *contract.DeviceWelcomeMsg:
		// A second welcome on one connection is ignored.
	default:
		// Before the look for a handler: a type without one gets an ack, which would say that the work was accepted.
		if e := cn.c.cfg.Sleeping.Refuses(msg.MsgType()); e != nil {
			if head.ID != "" {
				cn.replyErr(head.ID, e)
			}
			return
		}
		cn.c.mu.Lock()
		_, ok := cn.c.handlers[msg.MsgType()]
		cn.c.mu.Unlock()
		if !ok {
			if head.ID != "" {
				cn.replyAck(head.ID, nil)
			}
			return
		}
		cn.enqueue(inbound{id: head.ID, ts: head.TS, msg: msg})
	}
}

func (cn *conn) noteRetryAfter(e *contract.Error) {
	if e != nil && e.RetryAfterMs > 0 {
		cn.retryAfter.Store(int64(ms(e.RetryAfterMs)))
	}
}

func (cn *conn) enqueue(in inbound) {
	cn.qmu.Lock()
	cn.queue = append(cn.queue, in)
	cn.qmu.Unlock()
	select {
	case cn.qready <- struct{}{}:
	default:
	}
}

// dispatch runs handlers one at a time in arrival order; a *Deferred result is answered when it
// resolves, so later messages do not wait for it.
func (cn *conn) dispatch() {
	for {
		cn.qmu.Lock()
		if len(cn.queue) == 0 {
			cn.qmu.Unlock()
			select {
			case <-cn.closed:
				return
			case <-cn.qready:
				continue
			}
		}
		in := cn.queue[0]
		cn.queue = cn.queue[1:]
		cn.qmu.Unlock()
		select {
		case <-cn.closed:
			return
		default:
		}
		cn.c.mu.Lock()
		h := cn.c.handlers[in.msg.MsgType()]
		cn.c.mu.Unlock()
		ctx := cn.ctx
		if in.ts > 0 {
			ctx = WithOnWay(ctx, ms(cn.now().UnixMilli()-in.ts-cn.quickest.Load()))
		}
		res, err := h(ctx, in.msg)
		if in.id == "" {
			continue
		}
		if d, ok := res.(*Deferred); ok && err == nil {
			go func(id string) {
				select {
				case <-d.Done():
					r, e := d.Wait(context.Background())
					cn.answer(id, r, e)
				case <-cn.closed:
				}
			}(in.id)
			continue
		}
		cn.answer(in.id, res, err)
	}
}

func (cn *conn) answer(id string, res any, err error) {
	if err != nil {
		cn.replyErr(id, err)
		return
	}
	cn.replyAck(id, res)
}

func (cn *conn) replyAck(id string, res any) {
	ack := &contract.AckMsg{ReplyTo: id}
	if res != nil {
		switch r := res.(type) {
		case json.RawMessage:
			ack.Result = r
		default:
			data, err := contract.Marshal(r)
			if err != nil {
				cn.replyErr(id, err)
				return
			}
			if string(data) != "null" {
				ack.Result = data
			}
		}
	}
	data, err := contract.EncodeMessage(ack, "", cn.now().UnixMilli())
	if err == nil {
		_ = cn.write(data)
	}
}

func (cn *conn) replyErr(id string, err error) {
	e := asError(err)
	b := e.Body()
	m := &contract.ErrorMsg{ReplyTo: id, Code: b.Code, Message: b.Message, Retryable: b.Retryable, RetryAfterMs: b.RetryAfterMs, Details: b.Details}
	data, merr := contract.EncodeMessage(m, "", cn.now().UnixMilli())
	if merr == nil {
		_ = cn.write(data)
	}
}

// resolve answers the pending call id; false when no call waits for it.
func (cn *conn) resolve(id string, r reply) bool {
	cn.pmu.Lock()
	ch, ok := cn.pending[id]
	delete(cn.pending, id)
	cn.pmu.Unlock()
	if ok {
		ch <- r
	}
	return ok
}

func (cn *conn) call(ctx context.Context, msg contract.Message) (json.RawMessage, error) {
	wait, err := cn.send(ctx, msg, false)
	if err != nil {
		return nil, err
	}
	return wait()
}

// aheadFrame is a frame of send(ahead) waiting for the write lock.
type aheadFrame struct {
	id   string
	data []byte
}

// send registers msg and writes it; wait waits for its ack. ahead: send queues the frame and does
// not wait for the network; whoever takes the write lock next, a goroutine of its own or a later
// frame's writer, writes it first, so every frame asked for after send returned goes out after it
// (Client.Announce). Only a frame being written at that moment, which can hold the lock for
// writeTimeout on a jammed socket, goes first; the caller is not held for it.
func (cn *conn) send(ctx context.Context, msg contract.Message, ahead bool) (wait func() (json.RawMessage, error), err error) {
	now := cn.now()
	id := contract.NewULID(now)
	data, err := contract.EncodeMessage(msg, id, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	if len(data) > cn.c.cfg.MaxMessageBytes {
		return nil, contract.Errorf(contract.CodeTooLarge, "%s frame of %d bytes exceeds wsMessageMaxBytes", msg.MsgType(), len(data))
	}
	ch := make(chan reply, 1)
	cn.pmu.Lock()
	cn.pending[id] = ch
	cn.pmu.Unlock()
	unregister := func() {
		cn.pmu.Lock()
		delete(cn.pending, id)
		cn.pmu.Unlock()
	}
	if ahead {
		select {
		case <-cn.closed:
			unregister()
			return nil, unavailable("connection closed")
		default:
		}
		cn.amu.Lock()
		cn.ahead = append(cn.ahead, aheadFrame{id: id, data: data})
		cn.amu.Unlock()
		go func() {
			cn.writeMu.Lock()
			defer cn.writeMu.Unlock()
			cn.writeAheadLocked()
		}()
	} else if err := cn.write(data); err != nil {
		unregister()
		return nil, unavailable("send failed")
	}
	t := cn.c.cfg.Clock.NewTimer(cn.c.cfg.AckTimeout)
	return func() (json.RawMessage, error) {
		defer t.Stop()
		select {
		case r := <-ch:
			return r.result, r.err
		case <-t.C():
			unregister()
			cn.closeWith(contract.CloseInvalidMessage, "invalid_message: no ack")
			return nil, unavailable("no reply within ackTimeoutMs")
		case <-cn.closed:
			unregister()
			return nil, unavailable("connection closed")
		case <-ctx.Done():
			unregister()
			return nil, ctx.Err()
		}
	}, nil
}

func (cn *conn) writeString(s string) error { return cn.write([]byte(s)) }

func (cn *conn) write(data []byte) error {
	select {
	case <-cn.closed:
		return unavailable("connection closed")
	default:
	}
	cn.writeMu.Lock()
	defer cn.writeMu.Unlock()
	cn.writeAheadLocked()
	return cn.writeLocked(data)
}

// writeAheadLocked writes the queued frames of send(ahead), oldest first; a frame that could not be
// written fails its call. The caller holds cn.writeMu.
func (cn *conn) writeAheadLocked() {
	cn.amu.Lock()
	queued := cn.ahead
	cn.ahead = nil
	cn.amu.Unlock()
	for _, f := range queued {
		if err := cn.writeLocked(f.data); err != nil {
			cn.resolve(f.id, reply{err: unavailable("send failed")})
		}
	}
}

// writeLocked writes one frame; the caller holds cn.writeMu.
func (cn *conn) writeLocked(data []byte) error {
	ctx, cancel := context.WithTimeout(cn.ctx, writeTimeout)
	defer cancel()
	if err := cn.ws.Write(ctx, websocket.MessageText, data); err != nil {
		cn.abort()
		return unavailable("write failed")
	}
	return nil
}

// closeWith starts a close handshake with code (the read loop then ends).
func (cn *conn) closeWith(code int, reason string) {
	if cn.selfCode.CompareAndSwap(0, int64(code)) {
		if code == contract.CloseNormal {
			cn.manual.Store(true)
		}
		go func() { _ = cn.ws.Close(websocket.StatusCode(code), reason) }()
	}
}

// abort drops the socket without a handshake (dead peer, network loss).
func (cn *conn) abort() {
	cn.c.mu.Lock()
	manual := cn.c.offline
	cn.c.mu.Unlock()
	if manual {
		cn.manual.Store(true)
	}
	cn.selfCode.CompareAndSwap(0, -1)
	_ = cn.ws.CloseNow()
}

func (cn *conn) shutdown() {
	cn.closeOnce.Do(func() { close(cn.closed) })
	cn.cancel()
	_ = cn.ws.CloseNow()
	cn.pmu.Lock()
	for id, ch := range cn.pending {
		ch <- reply{err: unavailable("connection closed")}
		delete(cn.pending, id)
	}
	cn.pmu.Unlock()
}
