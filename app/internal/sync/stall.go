package sync

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http/httptrace"
	gosync "sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// errStalled is the cause of an attempt abandoned by its stall watch.
var errStalled = errors.New("no progress from the router for offlineAfterMs")

// stallWatch abandons an HTTP attempt that waits on the network without progress for its limit:
// no request body bytes taken by the transport, no response headers, no response body bytes. A
// connection that goes silent without a FIN or an RST (a half-open path, a lost NAT mapping) would
// otherwise hold the request, and the loop waiting on it, for as long as the OS keeps the socket,
// which can be forever. It is the HTTP counterpart of the device socket's watchdog (stream.md §3:
// nothing from the router for offlineAfterMs means the connection is dead). Time the caller spends
// between reads of the response body does not count. What the transport took of a request body can wait in the system for a slow
// line, a whole piece and more, and nothing tells when it is gone. So the next progress gets more time: uploadAnswerExtraMaxMs
// once 4 MiB of the body are out, less before that in proportion, and that for each body that goes up at the moment, since
// they share the line (D-1514).
type stallWatch struct {
	clock  contract.Clock
	limit  time.Duration
	cancel context.CancelCauseFunc
	wake   chan struct{}
	quit   chan struct{}
	once   gosync.Once
	bodies *atomic.Int64 // how many requests with a body the client sends now
	died   *atomic.Int64 // when the line was found dead: what made no progress since gets no extra time

	mu     gosync.Mutex
	active int           // calls waiting on the network now (the round trip, a body read)
	last   time.Time     // last progress
	extra  time.Duration // more time than limit, for each of beside: what is out of the request body can be on its way still
	beside int64         // the most that bodies was since last: each of them had a part of the line, also one that is done now
	conn   net.Conn      // the connection the attempt went out on (httptrace GotConn)
}

// trace records the connection the attempt goes out on, so a stall can close it.
func (w *stallWatch) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		w.mu.Lock()
		w.conn = info.Conn
		w.mu.Unlock()
	}}
}

func startStallWatch(clock contract.Clock, limit time.Duration, bodies, died *atomic.Int64, cancel context.CancelCauseFunc) *stallWatch {
	w := &stallWatch{clock: clock, limit: limit, bodies: bodies, died: died, cancel: cancel, wake: make(chan struct{}, 1),
		quit: make(chan struct{}), last: clock.Now()}
	go w.run()
	return w
}

// enter starts a wait on the network; leave ends it. Both count as progress.
func (w *stallWatch) enter() {
	w.mu.Lock()
	w.active++
	w.last = w.clock.Now()
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *stallWatch) leave() {
	w.mu.Lock()
	w.active--
	w.extra = 0
	w.last = w.clock.Now()
	w.mu.Unlock()
}

// sent notes that the transport took bytes of the request body; what comes next may take extra more than the limit.
func (w *stallWatch) sent(extra time.Duration) {
	w.mu.Lock()
	w.last = w.clock.Now()
	w.extra, w.beside = extra, 0
	w.mu.Unlock()
}

// LineDied says that the device's socket heard nothing for offlineAfterMs. A slow line lets its small frames through, so what is
// still on its way over an old connection will not arrive.
func (s *HTTPStorage) LineDied() { s.died.Store(s.clock.Now().UnixNano()) }

func (w *stallWatch) stop() { w.once.Do(func() { close(w.quit) }) }

func (w *stallWatch) run() {
	for {
		w.mu.Lock()
		w.beside = max(w.beside, w.bodies.Load())
		extra := w.extra * time.Duration(w.beside)
		if w.died.Load() > w.last.UnixNano() {
			extra = 0
		}
		active, left := w.active > 0, w.last.Add(w.limit+extra).Sub(w.clock.Now())
		w.mu.Unlock()
		if !active {
			select {
			case <-w.wake:
				continue
			case <-w.quit:
				return
			}
		}
		if left <= 0 {
			w.cancel(errStalled)
			// HTTP/1.1 closes a cancelled request's connection; HTTP/2 keeps it (the reset stream
			// only holds a slot until a PING ack), and the retry would go back onto the same dead
			// connection. Close it: no request is sent on it again.
			w.mu.Lock()
			c := w.conn
			w.mu.Unlock()
			if c != nil {
				_ = c.Close()
			}
			return
		}
		t := w.clock.NewTimer(min(left, w.limit)) // the line can be found dead meanwhile
		select {
		case <-t.C():
		case <-w.quit:
			t.Stop()
			return
		}
	}
}

// progressBody is a request body whose reads by the transport count as progress.
type progressBody struct {
	rc   io.ReadCloser
	w    *stallWatch
	read int64
}

func (b *progressBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.read += int64(n)
		b.w.sent(contract.UploadAnswerExtraMaxMs * time.Millisecond * time.Duration(min(b.read, contract.ChunkMaxBytes)) / contract.ChunkMaxBytes)
	}
	return n, err
}

func (b *progressBody) Close() error { return b.rc.Close() }

// watchedBody is a response body whose reads the stall watch bounds; Close (or the end of the
// body) ends the watch, and Close releases the attempt's context.
type watchedBody struct {
	rc      io.ReadCloser
	w       *stallWatch
	ctx     context.Context
	release func()
	once    gosync.Once
}

func (b *watchedBody) Read(p []byte) (int, error) {
	b.w.enter()
	n, err := b.rc.Read(p)
	b.w.leave()
	switch {
	case err == nil:
	case errors.Is(err, io.EOF):
		b.w.stop()
	case errors.Is(context.Cause(b.ctx), errStalled):
		err = contract.NewError(contract.CodeUnavailable, "response body: "+errStalled.Error())
	}
	return n, err
}

func (b *watchedBody) Close() error {
	err := b.rc.Close()
	b.once.Do(func() {
		b.w.stop()
		b.release()
	})
	return err
}
