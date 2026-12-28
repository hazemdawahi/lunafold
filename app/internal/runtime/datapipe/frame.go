// Package datapipe is the straight path of big files between a laptop and an own machine (data.md §6): ssh with a key that
// can do nothing else, frames on its input and output, and both ends of a transfer.
package datapipe

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	pingAfter = time.Duration(contract.DeviceHeartbeatIntervalMs) * time.Millisecond
	silentMax = time.Duration(contract.OfflineAfterMs) * time.Millisecond
	openMax   = time.Duration(contract.DataPipeOpenMs) * time.Millisecond
	idleMax   = time.Duration(contract.DataPipeIdleMs) * time.Millisecond

	// lastWord is how long a side waits for a fail that may be on its way.
	lastWord = time.Second
	// readAhead is how many pieces wait for the side that takes them, so the line is read while it hashes and writes.
	readAhead = 3
)

// The kinds of a frame (data.md §6.4). A kind that read does not know is passed over, as a ping is.
const (
	framePing byte = iota
	frameMessage
	frameBytes
)

// lost is the end of a connection that nobody meant: it was cut, or the other side went silent.
type lost struct{ err *contract.Error }

func (l lost) Error() string { return l.err.Error() }
func (l lost) Unwrap() error { return l.err }

func cut(why string) error {
	return lost{contract.NewError(contract.CodeUnavailable, "data pipe: "+why)}
}
func isLost(err error) bool { return errors.As(err, new(lost)) }

// broken is what the other side did against the protocol.
func broken(why string) error {
	return contract.NewError(contract.CodeInvalidRequest, "data pipe: "+why)
}

// conn is one side's end of a pipe. One goroutine does transfers on it; read and watch run beside that one until end.
type conn struct {
	rwc   io.ReadWriteCloser
	clock contract.Clock
	batch int64 // the most bytes in one want; 0: what the sink names

	wmu sync.Mutex // held for one frame
	w   *bufio.Writer

	mu     sync.Mutex
	wrote  time.Time // when bytes last left
	since  time.Time // since when read waits for the other side; zero: it does not
	fed    time.Time // when a part of a bytes frame last came
	rests  time.Time // since when no transfer goes on, on the laptop's side; zero: one does
	proven bool      // the other side has proven itself, on this connection or a transfer before

	in   chan frame
	free chan []byte // the buffers of bytes frames: whoever takes a piece gives its buffer back

	once sync.Once
	gone chan struct{}
	why  error // why it ended; set before gone is closed
}

// frame is a message, or a piece, or what was wrong with the other side's frame.
type frame struct {
	msg *contract.DataPipeMessage
	b   []byte
	err error
}

func newConn(rwc io.ReadWriteCloser, clock contract.Clock) *conn {
	c := &conn{rwc: rwc, clock: clock, wrote: clock.Now(), in: make(chan frame, 2*readAhead), free: make(chan []byte, readAhead),
		gone: make(chan struct{})}
	c.w = bufio.NewWriterSize(c, 256<<10)
	for range readAhead {
		c.free <- nil
	}
	go c.read()
	go c.watch()
	return c
}

// end closes the connection. The first reason stays, and is returned.
func (c *conn) end(why error) error {
	c.once.Do(func() {
		c.why = why
		close(c.gone)
		c.rwc.Close()
	})
	return c.why
}

// Read is the raw input. Only the time it waits for a byte is the other side's silence, so neither a slow line in the
// middle of a piece nor a busy disk on this side ends a connection.
func (c *conn) Read(p []byte) (int, error) {
	c.waiting(c.clock.Now())
	n, err := c.rwc.Read(p)
	c.waiting(time.Time{})
	return n, err
}

func (c *conn) waiting(since time.Time) {
	c.mu.Lock()
	c.since = since
	c.mu.Unlock()
}

// prove notes that the other side has proven itself. Until then it can be anybody.
func (c *conn) prove() {
	c.mu.Lock()
	c.proven = true
	c.mu.Unlock()
}

// believed is an error that the other side told or caused. Before its proof it can hang up, and say that it has no such transfer
// or speaks another version. All else then means that it is somebody else.
func (c *conn) believed(err error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proven || err == nil || isLost(err) || contract.IsCode(err, contract.CodeNotFound) || contract.IsCode(err, contract.CodeUnsupportedVersion) {
		return err
	}
	return contract.NewError(contract.CodeUnauthorized, "data pipe: the other side did not prove itself")
}

// rest notes on the laptop that no transfer goes on, or that the next one begins. While none does, the machine has nothing to say.
func (c *conn) rest(yes bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rests = (time.Time{}); yes {
		c.rests = c.clock.Now()
	}
}

// Write is the raw output.
func (c *conn) Write(p []byte) (int, error) {
	n, err := c.rwc.Write(p)
	c.mu.Lock()
	c.wrote = c.clock.Now()
	c.mu.Unlock()
	return n, err
}

// read hands on what comes in until the connection ends, or until a frame that makes no sense.
func (c *conn) read() {
	br := bufio.NewReaderSize(c, 64<<10)
	for {
		f, err := c.readFrame(br)
		if err != nil {
			c.end(c.believed(err))
			return
		}
		if f == nil {
			continue
		}
		f.err = c.believed(f.err)
		select {
		case c.in <- *f:
		case <-c.gone:
			return
		}
		if f.err != nil {
			c.waiting(c.clock.Now()) // so that watch ends a side that is stuck in a write and never sees the error
			return
		}
	}
}

// readFrame reads one frame: nil for one that is passed over, an error when there is no more.
func (c *conn) readFrame(br *bufio.Reader) (*frame, error) {
	var head [5]byte
	if _, err := io.ReadFull(br, head[:]); err != nil {
		return nil, cut("the connection ended")
	}
	c.mu.Lock()
	most, rests := contract.ChunkMaxBytes, !c.rests.IsZero()
	if !c.proven {
		most = contract.DataPipeFirstFrameMaxBytes
	}
	c.mu.Unlock()
	kind, n := head[0], int(binary.BigEndian.Uint32(head[1:]))
	switch {
	case kind == framePing && n == 0:
		return nil, nil
	case rests:
		return nil, broken("a frame that nobody waits for")
	case kind == framePing, n > most:
		return &frame{err: broken("a frame that is too long")}, nil
	case kind != frameMessage && kind != frameBytes:
		if _, err := br.Discard(n); err != nil {
			return nil, cut("the connection ended")
		}
		return nil, nil
	}
	var b []byte
	select {
	case b = <-c.free:
	case <-c.gone:
		return nil, c.why
	}
	if cap(b) < n {
		b = make([]byte, n)
	}
	b = b[:n]
	for got := 0; got < n; {
		k, err := br.Read(b[got:])
		if err != nil {
			return nil, cut("the connection ended")
		}
		if got += k; kind == frameBytes {
			c.mu.Lock()
			c.fed = c.clock.Now()
			c.mu.Unlock()
		}
	}
	if kind == frameBytes {
		return &frame{b: b}, nil
	}
	defer func() { c.free <- b }()
	m := new(contract.DataPipeMessage)
	if json.Unmarshal(b, m) != nil {
		return &frame{err: broken("a message that cannot be read")}, nil
	}
	switch m.Type {
	case contract.DataPipeFail:
		if _, ok := contract.ErrorCodes[m.Code]; !ok {
			m.Code = contract.CodeInternal
		}
		return nil, contract.NewError(m.Code, "data pipe: the other side ended the transfer")
	case contract.DataPipeHello, contract.DataPipeProof, contract.DataPipeWant, contract.DataPipeDone:
		return &frame{msg: m}, nil
	}
	return nil, nil
}

// watch sends a ping when this side was quiet, and ends the connection when the other one is, or when it was kept for a next
// transfer that did not come.
func (c *conn) watch() {
	for {
		c.mu.Lock()
		now, left := c.clock.Now(), silentMax
		if !c.since.IsZero() {
			left -= now.Sub(c.since)
		}
		idle := idleMax
		if !c.rests.IsZero() {
			idle -= now.Sub(c.rests)
		}
		ping := pingAfter - now.Sub(c.wrote)
		c.mu.Unlock()
		if left <= 0 {
			c.end(cut("the other side is silent"))
			return
		}
		if idle <= 0 {
			c.end(cut("nobody uses the connection"))
			return
		}
		if ping <= 0 {
			go c.ping()
			ping = pingAfter
		}
		t := c.clock.NewTimer(min(ping, left, idle))
		select {
		case <-t.C():
		case <-c.gone:
			t.Stop()
			return
		}
	}
}

// ping also sends what waits in the buffer. A side in the middle of a frame needs none.
func (c *conn) ping() {
	if c.wmu.TryLock() {
		defer c.wmu.Unlock()
		_ = c.put(framePing, nil, true)
	}
}

func (c *conn) put(kind byte, p []byte, flush bool) error {
	head := [5]byte{kind}
	binary.BigEndian.PutUint32(head[1:], uint32(len(p)))
	c.w.Write(head[:]) // its error comes back from every later call
	_, err := c.w.Write(p)
	if err == nil && flush {
		err = c.w.Flush()
	}
	return err
}

// write sends one frame, or keeps it back for the next one that flushes.
func (c *conn) write(kind byte, p []byte, flush bool) error {
	c.wmu.Lock()
	err := c.put(kind, p, flush)
	c.wmu.Unlock()
	if err == nil {
		return nil
	}
	c.settle() // the other side may have said why before it closed
	return c.end(cut("the connection ended"))
}

// settle gives the other side a moment to end the connection.
func (c *conn) settle() {
	t := c.clock.NewTimer(lastWord)
	defer t.Stop()
	select {
	case <-c.gone:
	case <-t.C():
	}
}

func (c *conn) send(m contract.DataPipeMessage) error {
	b, err := contract.Marshal(m)
	if err != nil {
		return err
	}
	return c.write(frameMessage, b, true)
}

// next is the next message or piece. After limit without one the connection ends; 0: only silence ends it. With parts, a part of
// a piece is enough: on a slow line a whole one takes longer.
func (c *conn) next(limit time.Duration, parts bool) (frame, error) {
	var late <-chan time.Time
	for left := limit; ; {
		if limit > 0 {
			t := c.clock.NewTimer(left)
			defer t.Stop()
			late = t.C()
		}
		select {
		case f := <-c.in:
			return f, f.err
		case <-late:
			c.mu.Lock()
			left = limit - c.clock.Now().Sub(c.fed)
			c.mu.Unlock()
			if !parts || left <= 0 {
				return frame{}, c.end(cut("no answer in time"))
			}
		case <-c.gone:
			select {
			case f := <-c.in: // what came before the end counts
				return f, f.err
			default:
				return frame{}, c.why
			}
		}
	}
}

func (c *conn) message(limit time.Duration) (*contract.DataPipeMessage, error) {
	f, err := c.next(limit, false)
	if err == nil && f.msg == nil {
		err = c.believed(broken("bytes that nobody asked for"))
	}
	return f.msg, err
}

// bytes is the next bytes frame. The caller gives the buffer back to free.
func (c *conn) bytes() ([]byte, error) {
	f, err := c.next(idleMax, true)
	if err == nil && f.msg != nil {
		err = broken("a message in place of bytes")
	}
	return f.b, err
}

// fail tells the other side that this one stops, by the code alone (a message could name a path), and ends the connection.
func (c *conn) fail(err error) error {
	select {
	case <-c.gone:
	default:
		words := "the transfer ended"
		go c.send(contract.DataPipeMessage{Type: contract.DataPipeFail, Code: contract.CodeOf(err), Message: &words})
		c.settle() // whoever hears it closes; whoever does not read is left
	}
	c.end(err)
	return err
}
