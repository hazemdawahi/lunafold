package tunnel

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// link is a laptop's tunnel while it carries.
type link struct {
	http  *http.ClientConn
	ctx   context.Context // ends with the tunnel
	slots chan struct{}   // one for each connection in it
	full  sync.Once       // says that all are taken
}

// carry is the laptop's end: Connect uses the tunnel until it ends.
func (t *Tunnels) carry(p *peer, c *conn) {
	tr := &http.Transport{Protocols: h2c, DisableCompression: true,
		HTTP2: &http.HTTP2Config{MaxReceiveBufferPerStream: contract.TunnelStreamBufferBytes, MaxReceiveBufferPerConnection: contract.TunnelBufferBytes,
			MaxReadFrameSize: contract.TunnelPieceBytes},
		// An honest answer has a status and a date. Go would keep a head of 10 MB for as long as its connection lives.
		MaxResponseHeaderBytes: contract.TunnelPieceBytes,
		DialContext:            func(context.Context, string, string) (net.Conn, error) { return c, nil }}
	cc, err := tr.NewClientConn(c.ctx, "http", "tunnel:80")
	if err != nil {
		c.end(err)
		return
	}
	defer cc.Close()
	l := &link{http: cc, ctx: c.ctx, slots: make(chan struct{}, contract.TunnelStreamsMax)}
	t.mu.Lock()
	t.links[p.id] = l
	close(t.linked)
	t.linked = make(chan struct{})
	t.mu.Unlock()
	<-c.ctx.Done()
	t.mu.Lock()
	if t.links[p.id] == l {
		delete(t.links, p.id)
	}
	t.mu.Unlock()
}

// link waits up to tunnelDialTimeoutMs for the tunnel to a machine.
func (t *Tunnels) link(ctx context.Context, machineID string) (*link, error) {
	timer := t.cfg.Clock.NewTimer(ms(contract.TunnelDialTimeoutMs))
	defer timer.Stop()
	for {
		t.mu.Lock()
		l, linked := t.links[machineID], t.linked
		t.mu.Unlock()
		if l != nil {
			return l, nil
		}
		select {
		case <-linked:
		case <-timer.C():
			return nil, contract.NewError(contract.CodeUnavailable, "no tunnel to the machine")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Connect implements contract.PortTunnel.
func (t *Tunnels) Connect(ctx context.Context, machineID string, port int, conn contract.PortConn) error {
	since := t.now()
	in := &sent{PortConn: conn}
	out, err := t.connect(ctx, machineID, port, in)
	if err != nil {
		reset(conn)
	} else {
		_ = conn.Close()
	}
	t.cfg.Logger.Debug("connection ended", "peer", machineID, "port", port, "bytesIn", in.bytes.Load(), "bytesOut", out,
		"ms", t.now().Sub(since).Milliseconds(), "code", string(contract.CodeOf(err)))
	return err
}

// connect joins in to the port and returns how many bytes came back; no error means that the machine's program closed
// its side.
func (t *Tunnels) connect(ctx context.Context, machineID string, port int, in *sent) (int64, error) {
	l, err := t.link(ctx, machineID)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(l.ctx, cancel)()
	// The transport does not look at ctx while a Read or a Write of ours waits: the reset frees both.
	defer context.AfterFunc(ctx, func() { reset(in.PortConn) })()
	select {
	case l.slots <- struct{}{}:
	default:
		l.full.Do(func() { t.cfg.Logger.Info("tunnel full", "peer", machineID, "connections", cap(l.slots)) })
		select {
		case l.slots <- struct{}{}:
		case <-ctx.Done():
			return 0, ended(ctx)
		}
	}
	defer func() { <-l.slots }()
	in.end = func() { t.leaveWhenGone(ctx, in.PortConn, cancel) }
	host := "localhost:" + strconv.Itoa(port)
	req := (&http.Request{Method: http.MethodConnect, URL: &url.URL{Scheme: "http", Host: host}, Host: host, Header: http.Header{}, Body: in,
		ContentLength: -1}).WithContext(ctx)
	res, err := l.http.RoundTrip(req)
	if err != nil {
		return 0, ended(ctx)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		return 0, contract.NewError(contract.CodeForbidden, "the machine knows no forward to this port")
	case http.StatusBadGateway:
		return 0, contract.NewError(contract.CodeNotFound, "no program answers on this port")
	default:
		return 0, contract.Errorf(contract.CodeUnavailable, "the machine answered %d", res.StatusCode)
	}
	n, err := io.Copy(in.PortConn, res.Body)
	if err != nil {
		return n, ended(ctx)
	}
	return n, nil
}

// leaveWhenGone ends the connection of a program that closed its side once nobody is there for the answer any more. That
// end alone does not tell: a program may still wait. The system asks its side with keep-alives, and a write of nothing fails
// when that side is gone. Else a closed tab would keep its place for as long as the machine's program says nothing.
func (t *Tunnels) leaveWhenGone(ctx context.Context, program io.Writer, cancel func()) {
	tick := t.cfg.Clock.NewTicker(ms(contract.TunnelGoneCheckMs))
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C():
			if _, err := program.Write(nil); err != nil {
				cancel()
				return
			}
		}
	}
}

// ended is the error of a connection that was cut.
func ended(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return contract.NewError(contract.CodeUnavailable, "the connection was cut")
}

// sent is what the laptop's program sends, as a request's body. The transport closes it when the machine ends the
// stream, and waits for a Read that still runs: Close frees that Read and leaves the other direction alone.
type sent struct {
	contract.PortConn
	bytes atomic.Int64
	end   func() // runs once the program closed its side
}

func (s *sent) Read(p []byte) (int, error) {
	n, err := s.PortConn.Read(p)
	s.bytes.Add(int64(n))
	if err == io.EOF {
		go s.end()
	}
	return n, err
}

func (s *sent) Close() error { return s.SetReadDeadline(time.Unix(1, 0)) }
