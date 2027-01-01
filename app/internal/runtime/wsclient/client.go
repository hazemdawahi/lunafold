// Package wsclient implements contract.RouterClient: the device WebSocket of stream.md (hello,
// welcome, acks, in-flight limit, heartbeats, offline watchdog, close codes and backoff).
package wsclient

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Config configures a Client. Zero durations use the contract defaults (config.md §9).
type Config struct {
	// URL is the router origin (https://host; http only for loopback tests).
	URL string
	// Token returns the device token for each upgrade.
	Token     func(ctx context.Context) (string, error)
	UserAgent string
	// Hello builds the hello of each connection (held leases, heads, agents).
	Hello func(ctx context.Context) (*contract.DeviceHelloMsg, error)
	// OnHello runs right before the hello of each connection is sent.
	OnHello func()
	// OnWelcome runs after welcome and before any pushed message is dispatched and before the
	// state becomes ready. It must not wait for replies of Call.
	OnWelcome func(ctx context.Context, w contract.DeviceWelcomeMsg)
	// OnUnauthorized runs on the router's own upgrade 401 or close 4401; returning true retries at once (the
	// runner falls back to another token, machine.md §1.5).
	OnUnauthorized func(ctx context.Context) bool
	// OnConnError receives connection-level error frames (no replyTo).
	OnConnError func(e *contract.Error)
	// OnReplaced runs when the socket is closed with 4409: another process connected as this
	// device, and its hello ended the leases of this one (modes.md §2 Instances, CR-4).
	OnReplaced func()
	// OnSilent runs when nothing came from the router for OfflineAfter: the line is dead, and the socket closes.
	OnSilent func()
	// Outgoing is what goes out for a message that Call was given: itself, or a changed copy. nil: itself.
	Outgoing func(msg contract.Message) contract.Message
	// Sleeping: no message of a feature that sleeps comes in or goes out (launch.md §3). The zero value: none sleeps.
	Sleeping contract.Sleeping
	Clock    contract.Clock
	// Rand returns a number in [0, n); defaults to math/rand/v2.
	Rand       func(n int64) int64
	HTTPClient *http.Client
	Logger     *slog.Logger

	HeartbeatInterval time.Duration
	OfflineAfter      time.Duration
	AckTimeout        time.Duration
	ReconnectBase     time.Duration
	ReconnectMax      time.Duration
	ResetAfter        time.Duration
	MaxInFlight       int
	MaxMessageBytes   int
}

func ms(v int64) time.Duration { return time.Duration(v) * time.Millisecond }

func (c *Config) defaults() {
	if c.Clock == nil {
		c.Clock = contract.SystemClock
	}
	if c.Rand == nil {
		c.Rand = func(n int64) int64 {
			if n <= 0 {
				return 0
			}
			return rand.Int64N(n)
		}
	}
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	setDur := func(p *time.Duration, v int64) {
		if *p <= 0 {
			*p = ms(v)
		}
	}
	setDur(&c.HeartbeatInterval, contract.DeviceHeartbeatIntervalMs)
	setDur(&c.OfflineAfter, contract.OfflineAfterMs)
	setDur(&c.AckTimeout, contract.AckTimeoutMs)
	setDur(&c.ReconnectBase, contract.ReconnectBaseMs)
	setDur(&c.ReconnectMax, contract.ReconnectMaxMs)
	setDur(&c.ResetAfter, contract.ReconnectResetAfterMs)
	if c.MaxInFlight <= 0 {
		c.MaxInFlight = contract.WsMaxInFlight
	}
	if c.MaxMessageBytes <= 0 {
		c.MaxMessageBytes = contract.WsMessageMaxBytes
	}
}

// Status is the connection status for DaemonStatus and health files.
type Status struct {
	State           contract.ConnState
	LastConnectedAt *time.Time
	LastError       *contract.ErrorBody
	Stopped         StopReason
}

// Client is a contract.RouterClient.
type Client struct {
	cfg Config
	tm  timing

	mu        sync.Mutex
	state     contract.ConnState
	cur       *conn
	welcome   *contract.DeviceWelcomeMsg
	handlers  map[string]contract.MessageHandler
	listeners map[int]func(contract.ConnState)
	nextL     int
	status    Status
	offline   bool
	// nobodySince is when Cloudflare first answered in the place of the hub, and nothing else since; only Run's goroutine has it.
	nobodySince time.Time
	wake        chan struct{} // signalled by SetOnline(true) and Reconnect
	sem         chan struct{}
}

var (
	_ contract.RouterClient = (*Client)(nil)
	_ contract.Announcer    = (*Client)(nil)
)

// New returns a Client; call Run to connect.
func New(cfg Config) *Client {
	cfg.defaults()
	return &Client{
		cfg:       cfg,
		tm:        timing{base: cfg.ReconnectBase, max: cfg.ReconnectMax, rnd: cfg.Rand},
		state:     contract.ConnDisconnected,
		handlers:  map[string]contract.MessageHandler{},
		listeners: map[int]func(contract.ConnState){},
		wake:      make(chan struct{}, 1),
		sem:       make(chan struct{}, cfg.MaxInFlight),
	}
}

func unavailable(msg string) error { return contract.NewError(contract.CodeUnavailable, msg) }

// Handle registers the handler of one router→device type (one per type).
func (c *Client) Handle(msgType string, h contract.MessageHandler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.handlers[msgType] = h
}

// Welcome returns the welcome of the current connection.
func (c *Client) Welcome() (contract.DeviceWelcomeMsg, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.welcome == nil || c.state != contract.ConnReady {
		return contract.DeviceWelcomeMsg{}, false
	}
	return *c.welcome, true
}

// State returns the connection state.
func (c *Client) State() contract.ConnState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// Status returns a copy of the status.
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.status
	s.State = c.state
	return s
}

// OnState registers fn for state changes.
func (c *Client) OnState(fn func(contract.ConnState)) (cancel func()) {
	c.mu.Lock()
	id := c.nextL
	c.nextL++
	c.listeners[id] = fn
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.listeners, id)
		c.mu.Unlock()
	}
}

func (c *Client) setState(s contract.ConnState) {
	c.mu.Lock()
	if c.state == s {
		c.mu.Unlock()
		return
	}
	c.state = s
	fns := make([]func(contract.ConnState), 0, len(c.listeners))
	for _, fn := range c.listeners {
		fns = append(fns, fn)
	}
	c.mu.Unlock()
	for _, fn := range fns {
		fn(s)
	}
}

func (c *Client) setLastError(e *contract.Error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e == nil {
		c.status.LastError = nil
		return
	}
	b := e.Body()
	c.status.LastError = &b
}

// SetOnline(false) closes the socket and keeps it closed (dark wake, test-only network loss);
// SetOnline(true) reconnects at once.
func (c *Client) SetOnline(online bool) {
	c.mu.Lock()
	c.offline = !online
	cur := c.cur
	c.mu.Unlock()
	if !online && cur != nil {
		cur.abort()
	}
	if online {
		c.kick()
	}
}

// Reconnect closes the current socket normally and connects again at once (token rotation,
// changed mirror paths).
func (c *Client) Reconnect() {
	c.mu.Lock()
	cur := c.cur
	c.mu.Unlock()
	if cur != nil {
		cur.closeWith(contract.CloseNormal, "normal")
	}
	c.kick()
}

func (c *Client) kick() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Call sends a request and waits for its ack (result) or error (*contract.Error). Without an
// ack within AckTimeout the socket is closed with 4000 and the call returns unavailable; the
// caller re-sends after the reconnect with a new id (stream.md §4.1).
func (c *Client) Call(ctx context.Context, msg contract.Message) (json.RawMessage, error) {
	if e := c.cfg.Sleeping.Refuses(msg.MsgType()); e != nil {
		return nil, e
	}
	if c.cfg.Outgoing != nil {
		msg = c.cfg.Outgoing(msg)
	}
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.sem }()
	c.mu.Lock()
	cur := c.cur
	ready := c.state == contract.ConnReady
	c.mu.Unlock()
	if cur == nil || !ready {
		return nil, unavailable("router not connected")
	}
	return cur.call(ctx, msg)
}

// Announce implements contract.Announcer: msg takes no in-flight slot, and every frame asked for
// after Announce returned is written after it (presence.sleeping, D-185).
func (c *Client) Announce(ctx context.Context, msg contract.Message) (func() (json.RawMessage, error), error) {
	c.mu.Lock()
	cur := c.cur
	ready := c.state == contract.ConnReady
	c.mu.Unlock()
	if cur == nil || !ready {
		return nil, unavailable("router not connected")
	}
	return cur.send(ctx, msg, true)
}

// Send sends a message without id; unavailable while offline.
func (c *Client) Send(msg contract.Message) error {
	if e := c.cfg.Sleeping.Refuses(msg.MsgType()); e != nil {
		return e
	}
	c.mu.Lock()
	cur := c.cur
	ready := c.state == contract.ConnReady
	c.mu.Unlock()
	if cur == nil || !ready {
		return unavailable("router not connected")
	}
	data, err := contract.EncodeMessage(msg, "", c.cfg.Clock.Now().UnixMilli())
	if err != nil {
		return err
	}
	if len(data) > c.cfg.MaxMessageBytes {
		return contract.Errorf(contract.CodeTooLarge, "%s frame of %d bytes exceeds wsMessageMaxBytes", msg.MsgType(), len(data))
	}
	return cur.write(data)
}

// StopError ends Run after a terminal close or upgrade failure.
type StopError struct {
	Reason StopReason
	Err    *contract.Error
	// Copied is the router's answer to a computer that runs on a copy of another one, which is connected
	// (reason duplicate_instance): a machine enrolls with its code as a new device (machine.md §1.4).
	Copied *contract.DeviceCopiedMsg
}

func (e *StopError) Error() string {
	if e.Err != nil {
		return "router connection stopped: " + string(e.Reason) + ": " + e.Err.Message
	}
	return "router connection stopped: " + string(e.Reason)
}

// Run connects and reconnects until ctx ends (nil) or a terminal stop (*StopError).
func (c *Client) Run(ctx context.Context) error {
	attempt, replaced := 0, 0
	for {
		if err := c.waitOnline(ctx); err != nil {
			return nil
		}
		c.setState(contract.ConnConnecting)
		// This attempt serves every kick so far (Reconnect, SetOnline(true)): one left in wake
		// would cut the next wait short, a 4409's reconnectMaxMs included (stream.md §4.3).
		select {
		case <-c.wake:
		default:
		}
		res := c.connectOnce(ctx)
		if !res.nobody { // also when there was no network: the time begins again
			c.nobodySince = time.Time{}
		}
		c.mu.Lock()
		c.cur, c.welcome = nil, nil
		c.mu.Unlock()
		c.setState(contract.ConnDisconnected)
		if ctx.Err() != nil {
			return nil
		}
		if res.livedLong {
			attempt = 0
		}
		if res.code == contract.CloseReplaced {
			replaced++
			if c.cfg.OnReplaced != nil {
				c.cfg.OnReplaced()
			}
		} else if res.welcomed {
			replaced = 0
		}
		if res.manual {
			continue
		}
		// Not a 401 of a proxy in between, which has no error of the router: the token is as good as before (machine.md §1.5).
		refused := res.stop == StopUnauthorized && res.err.Code == contract.CodeUnauthorized || res.code == contract.CloseUnauthorized
		if refused && c.cfg.OnUnauthorized != nil && c.cfg.OnUnauthorized(ctx) {
			continue
		}
		var d decision
		if res.stop != "" {
			d = decision{stop: res.stop}
		} else {
			d = c.tm.decide(res.code, attempt, replaced, res.retryAfter)
		}
		if d.stop != "" {
			c.mu.Lock()
			c.status.Stopped = d.stop
			c.mu.Unlock()
			switch {
			case res.copied != nil:
				c.setLastError(res.err)
			case d.stop == StopDuplicateInstance:
				c.setLastError(contract.NewError(contract.ErrorCode(contract.WarnDuplicateInstance), "another lunafold process uses this device"))
			default: // not what an earlier try failed with
				if last := c.Status().LastError; last == nil || last.Code != contract.ErrorCode(d.stop) {
					c.setLastError(contract.NewError(contract.ErrorCode(d.stop), "the router serves this device no more"))
				}
			}
			c.cfg.Logger.Warn("router connection stopped", "reason", string(d.stop))
			return &StopError{Reason: d.stop, Err: res.err, Copied: res.copied}
		}
		if d.countAttempt {
			attempt++
		}
		c.cfg.Logger.Info("router reconnect scheduled", "closeCode", res.code, "delayMs", d.delay.Milliseconds())
		// A 4409's wait yields the device to the newer instance (stream.md §4.3): no wake shortens it,
		// neither one left from while the socket was up (did-wake) nor one during the wait.
		if err := c.sleep(ctx, d.delay, res.code != contract.CloseReplaced); err != nil {
			return nil
		}
	}
}

func (c *Client) waitOnline(ctx context.Context) error {
	for {
		c.mu.Lock()
		off := c.offline
		c.mu.Unlock()
		if !off {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.wake:
		}
	}
}

// sleep waits d, returning early on Reconnect/SetOnline(true) when wakeable.
func (c *Client) sleep(ctx context.Context, d time.Duration, wakeable bool) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := c.cfg.Clock.NewTimer(d)
	defer t.Stop()
	var wake <-chan struct{}
	if wakeable {
		wake = c.wake
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
	case <-wake:
	}
	return nil
}

func deviceURL(origin string) string { return URL(origin, contract.DeviceWSPath) }

// URL maps the router origin to its WebSocket endpoint at path.
func URL(origin, path string) string {
	u := strings.TrimRight(origin, "/")
	switch {
	case strings.HasPrefix(u, "https://"):
		u = "wss://" + strings.TrimPrefix(u, "https://")
	case strings.HasPrefix(u, "http://"):
		u = "ws://" + strings.TrimPrefix(u, "http://")
	}
	return u + path
}

func asError(err error) *contract.Error {
	var e *contract.Error
	if errors.As(err, &e) {
		return e
	}
	return contract.NewError(contract.CodeInternal, err.Error())
}
