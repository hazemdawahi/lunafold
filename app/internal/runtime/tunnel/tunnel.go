// Package tunnel carries forwarded connections between a laptop and a machine (stream.md §12.2): for each pair of devices
// one HTTP/2 connection over one WebSocket through the router, the laptop its client and the machine its server. Each
// forwarded TCP connection is one CONNECT stream. DialData opens a tunnel of its own for a big file between two computers.
package tunnel

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// Config configures the Tunnels of one device.
type Config struct {
	Role      contract.DeviceKind
	RouterURL string
	// Token returns the device token for each upgrade.
	Token     func(context.Context) (string, error)
	UserAgent string
	// HTTPClient is the device socket's, so that the test switch for the network cuts both.
	HTTPClient *http.Client
	Clock      contract.Clock
	Logger     *slog.Logger
	// Dial connects to a program of the agents' user (ports.Watcher.Dial); nil on a laptop.
	Dial func(ctx context.Context, port int) (*net.TCPConn, error)
}

// Tunnels keeps one tunnel to every device that shares a forward with this one which is not waiting.
type Tunnels struct {
	cfg     Config
	backoff func(attempt int) time.Duration

	mu      sync.Mutex
	running bool
	list    *contract.ForwardsChangedMsg // nil: none since the device connected
	peers   map[string]*peer
	links   map[string]*link // laptop: the tunnels that carry now, by machine
	linked  chan struct{}    // closed, and made anew, when links gets one
	tasks   sync.WaitGroup
}

var _ contract.PortTunnel = (*Tunnels)(nil)

// peer is another device this one keeps a tunnel to.
type peer struct {
	id  string
	ctx context.Context // ends when no forward needs the tunnel
	end context.CancelFunc
	// listed is signalled by every list of the router, changed by one that differs from the last.
	listed, changed chan struct{}
	forwards        map[int]*forward // between the two devices, by port
}

// forward ends its streams on the machine when it leaves the list.
type forward struct {
	id  string
	ctx context.Context
	end context.CancelFunc
}

// New returns the tunnels of a device; nothing is opened before Run and a list.
func New(cfg Config) *Tunnels {
	if cfg.Clock == nil {
		cfg.Clock = contract.SystemClock
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &Tunnels{cfg: cfg, backoff: wsclient.Backoff, peers: map[string]*peer{}, links: map[string]*link{}, linked: make(chan struct{})}
}

// Run keeps the tunnels until ctx ends.
func (t *Tunnels) Run(ctx context.Context) error {
	t.mu.Lock()
	t.running = true
	for _, p := range t.peers {
		t.startLocked(p)
	}
	t.mu.Unlock()
	<-ctx.Done()
	t.mu.Lock()
	t.running = false
	t.mu.Unlock()
	t.Drop()
	t.tasks.Wait()
	return nil
}

func (t *Tunnels) startLocked(p *peer) {
	if t.running {
		t.tasks.Go(func() { t.keep(p) })
	}
}

// Set takes the router's list of forwards (forwards.changed). It waits for nothing, and an unchanged list changes nothing.
func (t *Tunnels) Set(m contract.ForwardsChangedMsg) {
	needed := map[string]bool{}
	forwards := map[string]map[int]string{}
	for _, f := range m.Forwards {
		id := f.MachineID
		if t.cfg.Role == contract.DeviceMachine {
			id = f.DeviceID
		}
		if forwards[id] == nil {
			forwards[id] = map[int]string{}
		}
		forwards[id][f.Port] = f.ForwardID
		needed[id] = needed[id] || f.State == contract.ForwardOpening || f.State == contract.ForwardOpen
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	changed := t.list == nil || !reflect.DeepEqual(t.list.Forwards, m.Forwards) || !reflect.DeepEqual(t.list.PausedUntil, m.PausedUntil)
	t.list = &m
	for id, p := range t.peers {
		if !needed[id] {
			p.end()
			delete(t.peers, id)
		}
	}
	for id, on := range needed {
		if !on {
			continue
		}
		p := t.peers[id]
		if p == nil {
			p = &peer{id: id, listed: make(chan struct{}, 1), changed: make(chan struct{}, 1), forwards: map[int]*forward{}}
			p.ctx, p.end = context.WithCancel(context.Background())
			t.peers[id] = p
			t.startLocked(p)
		}
		p.setForwards(forwards[id])
		signal(p.listed)
		if changed {
			signal(p.changed)
		}
	}
}

func (p *peer) setForwards(ids map[int]string) {
	for port, f := range p.forwards {
		if ids[port] != f.id {
			f.end()
			delete(p.forwards, port)
		}
	}
	for port, id := range ids {
		if p.forwards[port] == nil {
			f := &forward{id: id}
			f.ctx, f.end = context.WithCancel(p.ctx)
			p.forwards[port] = f
		}
	}
}

// Drop ends every tunnel and forgets the list: this device's connection to the router ended, and the tunnels with it.
func (t *Tunnels) Drop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.list = nil
	for id, p := range t.peers {
		p.end()
		delete(t.peers, id)
	}
}

func (t *Tunnels) now() time.Time { return t.cfg.Clock.Now() }

func (t *Tunnels) pausedUntil() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.list == nil || t.list.PausedUntil == nil {
		return time.Time{}
	}
	return time.UnixMilli(*t.list.PausedUntil)
}

// keep holds the tunnel to p for as long as it is needed. Between two tries it waits with the backoff of the device's own
// connection, or until the list changes. In a pause and after a refusal it asks the router for nothing: until the pause
// ends or the router sends a list. Then the backoff goes on where it was, so a wrong clock makes no loop.
func (t *Tunnels) keep(p *peer) {
	attempt, wait := 0, time.Duration(0)
	for {
		if !t.sleep(p, wait, p.changed) {
			return
		}
		drain(p.changed)
		drain(p.listed)
		if pause := t.pausedUntil().Sub(t.now()); pause > 0 {
			if !t.sleep(p, pause, p.listed) {
				return
			}
			wait = t.backoff(attempt)
			continue
		}
		long, err := t.open(p)
		if p.ctx.Err() != nil {
			return
		}
		if long {
			attempt = 0
		}
		wait = t.backoff(attempt)
		attempt++
		var e *contract.Error
		if !errors.As(err, &e) {
			continue
		}
		t.cfg.Logger.Info("tunnel refused", "peer", p.id, "code", string(e.Code))
		switch {
		case e.Code == contract.CodePlatformQuotaExceeded:
			at, _ := e.Details["resetAt"].(float64)
			if !t.sleep(p, time.UnixMilli(int64(at)).Sub(t.now()), p.listed) {
				return
			}
		case e.Status == http.StatusTooManyRequests:
			wait = max(wait, ms(e.RetryAfterMs))
		case e.Status >= 400 && e.Status < 500:
			select {
			case <-p.ctx.Done():
				return
			case <-p.listed:
			}
		}
	}
}

// sleep waits d, or less when wake is signalled; false when the tunnel is not needed any more.
func (t *Tunnels) sleep(p *peer, d time.Duration, wake <-chan struct{}) bool {
	if d > 0 {
		timer := t.cfg.Clock.NewTimer(d)
		defer timer.Stop()
		select {
		case <-timer.C():
		case <-wake:
		case <-p.ctx.Done():
		}
	}
	return p.ctx.Err() == nil
}

func drain(c <-chan struct{}) {
	select {
	case <-c:
	default:
	}
}

// open makes the tunnel to p and serves it until it ends; long: it lasted for reconnectResetAfterMs. The error is why the
// router refused it.
func (t *Tunnels) open(p *peer) (long bool, err error) {
	c, err := t.dial(p)
	if err != nil {
		return false, err
	}
	defer c.Close()
	since := t.now()
	if c.ready() == nil {
		t.cfg.Logger.Info("tunnel ready", "peer", p.id)
		if t.cfg.Role == contract.DeviceMachine {
			t.serve(p, c)
		} else {
			t.carry(p, c)
		}
	}
	lasted := t.now().Sub(since)
	t.cfg.Logger.Info("tunnel ended", "peer", p.id, "closeCode", int(websocket.CloseStatus(context.Cause(c.ctx))),
		"messages", c.messages.Load(), "ms", lasted.Milliseconds())
	return lasted >= ms(contract.ReconnectResetAfterMs), nil
}

func (t *Tunnels) dial(p *peer) (*conn, error) {
	return dial(p.ctx, t.cfg, url.Values{"peer": {p.id}})
}

// DialData opens the tunnel for a big file between this computer and another one, and returns once the other one is there too
// (stream.md §12.2, data-moves.md §5.8). ctx ends it at any time. The bytes in it are the data pipe's. Nothing opens it again.
func DialData(ctx context.Context, cfg Config, peerID string) (net.Conn, error) {
	if cfg.Clock == nil {
		cfg.Clock = contract.SystemClock
	}
	c, err := dial(ctx, cfg, url.Values{"peer": {peerID}, "for": {"data"}})
	if err != nil {
		return nil, err
	}
	if err := c.ready(); err != nil {
		return nil, contract.NewError(contract.CodeUnavailable, "the other computer did not come")
	}
	return c, nil
}

// dial opens the socket of a tunnel that lives as long as ctx.
func dial(ctx context.Context, cfg Config, query url.Values) (*conn, error) {
	token, err := cfg.Token(ctx)
	if err != nil {
		return nil, contract.NewError(contract.CodeUnauthorized, "no device token")
	}
	header := http.Header{"Authorization": {"Bearer " + token}}
	if cfg.UserAgent != "" {
		header.Set("User-Agent", cfg.UserAgent)
	}
	c := newConn(ctx, cfg.Clock)
	ctx, cancel := context.WithTimeout(ctx, ms(contract.AckTimeoutMs))
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, wsclient.URL(cfg.RouterURL, contract.TunnelWSPath)+"?"+query.Encode(), &websocket.DialOptions{
		HTTPClient: cfg.HTTPClient, HTTPHeader: header, Subprotocols: []string{contract.TunnelSubprotocol},
		OnPongReceived: func(context.Context, []byte) { c.hear() }})
	if err != nil {
		c.end(err)
		return nil, wsclient.UpgradeError(resp, err)
	}
	c.start(ws)
	return c, nil
}

// h2c is HTTP/2 with prior knowledge and no TLS of its own: the socket below has it.
var h2c = func() *http.Protocols {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return p
}()

// reset closes c so that its program sees a cut connection, never a short answer that looks whole.
func reset(c contract.PortConn) {
	_ = c.SetLinger(0)
	_ = c.Close()
}
