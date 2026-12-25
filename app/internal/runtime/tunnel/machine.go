package tunnel

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// serve is the machine's end: it answers the laptop's streams until the tunnel ends.
func (t *Tunnels) serve(p *peer, c *conn) {
	srv := &http.Server{Protocols: h2c, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.answer(p, w, r) }),
		// Room for 64 full streams at once: with Go's default five uploads that nobody reads stop every other connection.
		HTTP2: &http.HTTP2Config{MaxConcurrentStreams: contract.TunnelStreamsMax, MaxReadFrameSize: contract.TunnelPieceBytes,
			MaxReceiveBufferPerStream: contract.TunnelStreamBufferBytes, MaxReceiveBufferPerConnection: contract.TunnelBufferBytes},
		DisableClientPriority: true, // streams take turns: a download does not hold up a small answer
		ErrorLog:              slog.NewLogLogger(t.cfg.Logger.Handler(), slog.LevelDebug)}
	_ = srv.Serve(&single{conn: c})
	_ = srv.Close()
}

// single is a listener with one connection; it ends with it.
type single struct {
	conn  *conn
	given bool
}

func (l *single) Accept() (net.Conn, error) {
	if !l.given {
		l.given = true
		return l.conn, nil
	}
	<-l.conn.ctx.Done()
	return nil, net.ErrClosed
}
func (l *single) Close() error   { return nil }
func (l *single) Addr() net.Addr { return addr{} }

// forward returns the forward of p's CONNECT request r and its port, nil when p has none to it.
func (t *Tunnels) forward(p *peer, r *http.Request) (*forward, int) {
	host, number, err := net.SplitHostPort(r.Host)
	port, perr := strconv.Atoi(number)
	if r.Method != http.MethodConnect || err != nil || perr != nil || host != "localhost" {
		return nil, 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return p.forwards[port], port
}

// answer joins a stream to the program that listens on its port (stream.md §12.3).
func (t *Tunnels) answer(p *peer, w http.ResponseWriter, r *http.Request) {
	f, port := t.forward(p, r)
	if f == nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	// The stream ends with its forward, and with the tunnel or a reset of the laptop.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(f.ctx, cancel)()
	program, err := t.cfg.Dial(ctx, port)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer context.AfterFunc(ctx, func() { reset(program) })()
	since := t.now()
	in := &counted{Reader: r.Body}
	var cut atomic.Bool
	go func() {
		if _, err := io.Copy(program, in); err != nil {
			cut.Store(true) // the program may have answered before it stopped to read: that still goes out
			return
		}
		_ = program.CloseWrite()
	}()
	out, err := pass(w, program)
	t.cfg.Logger.Debug("connection ended", "peer", p.id, "port", port, "bytesIn", in.n.Load(), "bytesOut", out, "ms", t.now().Sub(since).Milliseconds())
	if err != nil || cut.Load() {
		reset(program)
		panic(http.ErrAbortHandler) // resets the stream
	}
	_ = program.Close()
}

// pass sends what the program writes until it closes its side, each piece at once, and returns how much that was.
func pass(w http.ResponseWriter, program io.Reader) (out int64, err error) {
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	buf := make([]byte, contract.TunnelPieceBytes)
	for err == nil {
		if err := rc.Flush(); err != nil { // first the 200 alone: the program may stay quiet
			return out, err
		}
		var n int
		n, err = program.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				return out, err
			}
			out += int64(n)
		}
	}
	if err == io.EOF {
		return out, nil
	}
	return out, err
}

// counted counts what is read from it.
type counted struct {
	io.Reader
	n atomic.Int64
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.n.Add(int64(n))
	return n, err
}
