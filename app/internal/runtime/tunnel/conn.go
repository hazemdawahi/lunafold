package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var errSilent = errors.New("the router was silent for offlineAfterMs")

// conn is a tunnel's byte stream over the binary messages of its socket (stream.md §12.2). The router counts messages,
// so what is written is gathered: a message goes out tunnelGatherMs after its first byte and not sooner than
// tunnelMessageGapMs after the last one, or as soon as it is full.
type conn struct {
	ws    *websocket.Conn
	clock contract.Clock
	ctx   context.Context // ends with the connection; its cause says why
	end   context.CancelCauseFunc
	r     io.Reader    // the message being read, nil between two
	heard atomic.Int64 // when the last frame came

	mu       sync.Mutex
	room     sync.Cond // buf was taken, or the connection ended
	buf      []byte    // the next message
	due      chan struct{}
	messages atomic.Int64
}

func newConn(ctx context.Context, clock contract.Clock) *conn {
	c := &conn{clock: clock, due: make(chan struct{}, 1)}
	c.room.L = &c.mu
	c.ctx, c.end = context.WithCancelCause(ctx)
	c.hear()
	return c
}

func (c *conn) hear() { c.heard.Store(c.clock.Now().UnixNano()) }

// start takes over the socket.
func (c *conn) start(ws *websocket.Conn) {
	ws.SetReadLimit(contract.TunnelMessageMaxBytes)
	c.ws = ws
	context.AfterFunc(c.ctx, func() {
		c.mu.Lock()
		c.room.Broadcast()
		c.mu.Unlock()
		_ = ws.CloseNow()
	})
	go c.send()
	go c.watch()
}

// ready waits until the router says that both sides are there: before that a side sends nothing.
func (c *conn) ready() error {
	for {
		typ, data, err := c.ws.Read(c.ctx)
		if err == nil && typ != websocket.MessageText {
			err = contract.NewError(contract.CodeInvalidMessage, "a binary message before tunnel.ready")
		}
		if err != nil {
			c.end(err)
			return err
		}
		c.hear()
		var m struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &m) == nil && m.Type == "tunnel.ready" {
			return nil
		}
	}
}

// watch pings the router every tunnelPingIntervalMs and ends a connection that was silent for offlineAfterMs.
func (c *conn) watch() {
	ping := c.clock.NewTicker(ms(contract.TunnelPingIntervalMs))
	defer ping.Stop()
	limit := ms(contract.OfflineAfterMs)
	silent := c.clock.NewTimer(limit)
	defer silent.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ping.C():
			go func() { _ = c.ws.Ping(c.ctx) }() // what counts is that the pong is heard
		case <-silent.C():
			idle := c.clock.Now().Sub(time.Unix(0, c.heard.Load()))
			if idle >= limit {
				c.end(errSilent)
				return
			}
			silent.Reset(limit - idle)
		}
	}
}

// Read gives the bytes of the binary messages; a text message says nothing to this version.
func (c *conn) Read(p []byte) (int, error) {
	for {
		if c.r == nil {
			typ, r, err := c.ws.Reader(c.ctx)
			if err == nil && typ == websocket.MessageText {
				_, err = io.Copy(io.Discard, r)
				r = nil
			}
			if err != nil {
				c.end(err)
				return 0, io.EOF
			}
			if c.r = r; r == nil {
				c.hear()
				continue
			}
		}
		n, err := c.r.Read(p)
		c.hear() // each piece counts: a full message can take long on a slow network
		if err == io.EOF {
			c.r = nil
		} else if err != nil {
			c.end(err)
			return n, io.EOF
		}
		if n > 0 {
			return n, nil
		}
	}
}

// Write gathers p. It waits while a full message is on its way, so a slow router holds the writer up, not the memory.
func (c *conn) Write(p []byte) (n int, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(p) > 0 {
		for len(c.buf) == contract.TunnelMessageMaxBytes && c.ctx.Err() == nil {
			c.room.Wait()
		}
		if c.ctx.Err() != nil {
			return n, net.ErrClosed
		}
		first := len(c.buf) == 0
		k := min(len(p), contract.TunnelMessageMaxBytes-len(c.buf))
		c.buf = append(c.buf, p[:k]...)
		p, n = p[k:], n+k
		if first || len(c.buf) == contract.TunnelMessageMaxBytes {
			signal(c.due)
		}
	}
	return n, nil
}

// send writes the gathered messages until the connection ends.
func (c *conn) send() {
	var out []byte
	var last time.Time
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.due:
		}
		c.gather(last)
		c.mu.Lock()
		out, c.buf = c.buf, out[:0]
		c.room.Broadcast()
		c.mu.Unlock()
		if len(out) == 0 {
			continue
		}
		last = time.Now()
		if err := c.ws.Write(c.ctx, websocket.MessageBinary, out); err != nil {
			c.end(err)
			return
		}
		c.messages.Add(1)
	}
}

// gather waits until the message that began just now may go out; last is when the one before it did. A full one waits
// only as long as the router's limit of messages a second asks for.
func (c *conn) gather(last time.Time) {
	at := time.Now().Add(ms(contract.TunnelGatherMs))
	if next := last.Add(ms(contract.TunnelMessageGapMs)); next.After(at) {
		at = next
	}
	for c.ctx.Err() == nil {
		c.mu.Lock()
		if len(c.buf) == contract.TunnelMessageMaxBytes {
			at = last.Add(time.Second / contract.TunnelMessagesPerSecondMax)
		}
		c.mu.Unlock()
		wait := time.Until(at)
		if wait <= 0 {
			return
		}
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-c.due:
		case <-c.ctx.Done():
		}
		t.Stop()
	}
}

func (c *conn) Close() error {
	c.end(net.ErrClosed)
	return nil
}

type addr struct{}

func (addr) Network() string { return "tunnel" }
func (addr) String() string  { return "tunnel" }

func (c *conn) LocalAddr() net.Addr              { return addr{} }
func (c *conn) RemoteAddr() net.Addr             { return addr{} }
func (c *conn) SetDeadline(time.Time) error      { return nil }
func (c *conn) SetReadDeadline(time.Time) error  { return nil }
func (c *conn) SetWriteDeadline(time.Time) error { return nil }

func ms(v int64) time.Duration { return time.Duration(v) * time.Millisecond }

// signal wakes whoever waits on c, a channel with room for one signal, now or later.
func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
