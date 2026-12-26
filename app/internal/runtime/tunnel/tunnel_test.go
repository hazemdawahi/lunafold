package tunnel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testnet"
)

// send writes n random bytes in random pieces and returns their digest.
func send(c io.Writer, n int, seed uint64) (hash.Hash, error) {
	rnd, sum := rand.New(rand.NewPCG(seed, 1)), sha256.New()
	buf := make([]byte, 100<<10)
	for n > 0 {
		piece := buf[:min(n, 1+rnd.IntN(len(buf)))]
		for i := range piece {
			piece[i] = byte(rnd.Uint32())
		}
		sum.Write(piece)
		if _, err := c.Write(piece); err != nil {
			return nil, err
		}
		n -= len(piece)
	}
	return sum, nil
}

// Random bytes in random pieces arrive the same, both ways, on 50 connections at once.
func TestBytesArriveUnchanged(t *testing.T) {
	const size = 1 << 20
	r := newRig(t, program(t, func(c *net.TCPConn) { _, _ = io.Copy(c, c) }))
	port := r.machinePort()
	var all sync.WaitGroup
	for i := range 50 {
		c, done := r.browser(t, context.Background(), port)
		all.Go(func() {
			sent := make(chan hash.Hash, 1)
			go func() {
				sum, err := send(c, size, uint64(i))
				if err != nil {
					t.Error(err)
				}
				_ = c.CloseWrite()
				sent <- sum
			}()
			got := sha256.New()
			n, err := io.Copy(got, c)
			if sum := <-sent; err != nil || n != size || sum == nil || !bytes.Equal(got.Sum(nil), sum.Sum(nil)) {
				t.Errorf("connection %d: %d bytes back, %v", i, n, err)
			}
			if err := <-done; err != nil {
				t.Errorf("connection %d: Connect: %v", i, err)
			}
		})
	}
	all.Wait()
}

func (r *rig) machinePort() int {
	r.machine.mu.Lock()
	defer r.machine.mu.Unlock()
	return r.machine.list.Forwards[0].Port
}

// quietProgram answers one byte (join) and says nothing more. It tells how its connection ended.
func quietProgram(t *testing.T) (port int, heard chan error) {
	heard = make(chan error, 1)
	return program(t, func(c *net.TCPConn) {
		_, err := io.CopyN(c, c, 1)
		if err == nil {
			_, err = io.Copy(io.Discard, c)
		}
		heard <- err
	}), heard
}

// join waits until both directions of a connection to a quietProgram are open. Until the machine's answer is there, Go's
// client notices the end of a context by itself, and a test would not miss our own rule for it.
func join(t *testing.T, c *net.TCPConn) {
	t.Helper()
	_, _ = c.Write([]byte("x"))
	if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
}

// How a connection ends on one side is how it ends on the other: a FIN stays a FIN, and a cut never looks like one.
func TestEndsOfAConnection(t *testing.T) {
	quiet, heard := quietProgram(t)
	answersLate := program(t, func(c *net.TCPConn) {
		got, _ := io.ReadAll(c)
		_, _ = c.Write(bytes.Repeat(got, 1<<18))
	})
	closesIdle := program(t, func(c *net.TCPConn) {
		_, _ = c.Read(make([]byte, 16))
		_, _ = c.Write([]byte("answer"))
		time.Sleep(100 * time.Millisecond)
	})
	resets := program(t, func(c *net.TCPConn) {
		_, _ = io.ReadFull(c, make([]byte, 4))
		_ = c.SetLinger(0)
	})
	refuses := program(t, func(c *net.TCPConn) { // closes with bytes unread, which resets the connection
		_, _ = c.Read(make([]byte, 16))
		_, _ = c.Write([]byte("too large"))
	})
	nothing := program(t, func(*net.TCPConn) {})
	r := newRig(t, answersLate, closesIdle, resets, refuses, quiet, nothing, 1)
	bg := context.Background()

	t.Run("the browser's FIN first", func(t *testing.T) {
		c, done := r.browser(t, bg, answersLate)
		_, _ = c.Write([]byte("abcd"))
		_ = c.CloseWrite()
		if n, err := io.Copy(io.Discard, c); n != 1<<20 || err != nil {
			t.Errorf("read %d bytes, %v", n, err)
		}
		if err := result(t, done); err != nil {
			t.Error(err)
		}
	})
	t.Run("the program's FIN while the browser is quiet", func(t *testing.T) {
		c, done := r.browser(t, bg, closesIdle)
		_, _ = c.Write([]byte("GET"))
		_ = c.SetReadDeadline(time.Now().Add(patience))
		if got, err := io.ReadAll(c); string(got) != "answer" || err != nil {
			t.Errorf("read %q, %v", got, err)
		}
		if err := result(t, done); err != nil {
			t.Error(err)
		}
	})
	t.Run("the program resets", func(t *testing.T) {
		c, done := r.browser(t, bg, resets)
		_, _ = c.Write([]byte("ping"))
		if _, err := io.ReadAll(c); !errors.Is(err, syscall.ECONNRESET) {
			t.Errorf("the browser read %v", err)
		}
		if result(t, done) == nil {
			t.Error("Connect returned no error")
		}
	})
	t.Run("the program answers an upload before its end", func(t *testing.T) {
		for range 20 {
			c, done := r.browser(t, bg, refuses)
			go func() { _, _ = io.Copy(c, zeros{}) }()
			if got, _ := io.ReadAll(c); string(got) != "too large" {
				t.Fatalf("the browser read %q", got)
			}
			_ = result(t, done)
		}
	})
	t.Run("the browser resets", func(t *testing.T) {
		c, done := r.browser(t, bg, quiet)
		join(t, c)
		_ = c.SetLinger(0)
		_ = c.Close()
		if err := <-heard; !errors.Is(err, syscall.ECONNRESET) {
			t.Errorf("the program read %v", err)
		}
		if result(t, done) == nil {
			t.Error("Connect returned no error")
		}
	})
	t.Run("the caller ends a quiet one", func(t *testing.T) {
		ctx, cancel := context.WithCancel(bg)
		c, done := r.browser(t, ctx, quiet)
		join(t, c)
		cancel()
		if _, err := io.ReadAll(c); !errors.Is(err, syscall.ECONNRESET) {
			t.Errorf("the browser read %v", err)
		}
		if err := <-heard; !errors.Is(err, syscall.ECONNRESET) {
			t.Errorf("the program read %v", err)
		}
		if err := result(t, done); !errors.Is(err, context.Canceled) {
			t.Errorf("Connect: %v", err)
		}
	})
	t.Run("nothing listens", func(t *testing.T) {
		c, done := r.browser(t, bg, 1)
		if _, err := io.ReadAll(c); !errors.Is(err, syscall.ECONNRESET) {
			t.Errorf("the browser read %v", err)
		}
		if err := result(t, done); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("Connect: %v", err)
		}
	})
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

// While nobody reads, only the machine's write hears that the program reset the connection, and the read after it says that
// the program is done. That still ends as a reset.
func TestAStalledResetIsNoEnd(t *testing.T) {
	cut := make(chan struct{})
	resets := program(t, func(c *net.TCPConn) {
		go func() { _, _ = io.Copy(c, zeros{}) }()
		<-cut
		_ = c.SetLinger(0)
	})
	r := newRig(t, resets)
	c, done := r.browser(t, context.Background(), resets)
	go func() { _, _ = io.Copy(c, zeros{}) }()
	r.stall(t, contract.TunnelStreamBufferBytes, contract.TunnelStreamBufferBytes)
	close(cut)
	time.Sleep(100 * time.Millisecond)
	_, _ = io.Copy(io.Discard, c)
	if result(t, done) == nil {
		t.Error("the connection ended as if the answer was whole")
	}
}

// Programs that read nothing hold up their own connections only, and what waits for them is bounded: of an endless
// download no more than a stream's buffer leaves the machine, beside what the sockets at the end hold.
func TestStalledConnectionsHoldUpNobody(t *testing.T) {
	endless := program(t, func(c *net.TCPConn) { _, _ = io.Copy(c, zeros{}) })
	stop := make(chan struct{})
	deaf := program(t, func(c *net.TCPConn) { _ = c.SetReadBuffer(4 << 10); <-stop })
	t.Cleanup(func() { close(stop) })
	small := program(t, pong)
	r := newRig(t, endless, deaf, small)
	r.sendBuffer.Store(4 << 10) // what a deaf program does not take waits in the tunnel, not in the system's sockets
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for range 10 {
		c, _ := r.browser(t, ctx, endless)
		_ = c.SetReadBuffer(4 << 10)
		up, _ := r.browser(t, ctx, deaf)
		go func() { _, _ = io.Copy(up, zeros{}) }()
	}
	sent := r.stall(t, 10*contract.TunnelStreamBufferBytes, 10*contract.TunnelStreamBufferBytes)
	for i := range 3 {
		if err := r.ask(t, small, patience); err != nil {
			t.Fatalf("a small request beside 20 stalled connections, try %d: %v", i, err)
		}
	}
	// The loopback sockets of the test hold up to some megabytes each; the tunnel holds 512 KiB of a stream.
	for i, n := range sent {
		if n > 10*8<<20 {
			t.Errorf("direction %d: %d MiB passed the hub for 10 connections that nobody reads", i, n>>20)
		}
	}
}

// stall waits until every stream is held up: the machine and the laptop have sent this much at least and send nothing more.
func (r *rig) stall(t *testing.T, machine, laptop int64) (sent [2]int64) {
	t.Helper()
	eventually(t, "every stream stalled", func() bool {
		before := sent
		sent = [2]int64{r.hub.side(machineID).bytes.Load(), r.hub.side(laptopID).bytes.Load()}
		if sent != before || sent[0] < machine || sent[1] < laptop {
			time.Sleep(200 * time.Millisecond)
			return false
		}
		return true
	})
	return sent
}

// What nobody reads is bounded for a tunnel as a whole too: many stalled downloads cannot fill the laptop's memory.
func TestATunnelHoldsABoundedAmount(t *testing.T) {
	endless := program(t, func(c *net.TCPConn) { _, _ = io.Copy(c, zeros{}) })
	r := newRig(t, endless)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for range contract.TunnelBufferBytes/contract.TunnelStreamBufferBytes + 16 {
		here, browser := net.Pipe() // takes no byte: all that comes stays in the tunnel
		t.Cleanup(func() { _ = browser.Close() })
		go func() { _ = r.laptop.Connect(ctx, machineID, endless, pipe{here}) }()
	}
	if sent := r.stall(t, contract.TunnelBufferBytes*9/10, 0); sent[0] > contract.TunnelBufferBytes*11/10 {
		t.Errorf("%d MiB came for programs that read nothing", sent[0]>>20)
	}
}

type pipe struct{ net.Conn }

func (pipe) SetLinger(int) error { return nil }

// A machine that somebody took over cannot fill it with the heads of its answers either.
func TestLongAnswersToConnectAreRefused(t *testing.T) {
	h := newHub(t)
	laptop := h.end(t, contract.DeviceLaptop, laptopID, nil)
	laptop.Set(list(3000))
	eventually(t, "the laptop's socket", func() bool { return h.side(laptopID) != nil })
	ws, _, err := websocket.Dial(context.Background(), h.srv.URL+"/v1/ws/tunnel?peer="+laptopID, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer lfd_" + machineID}}, Subprotocols: []string{contract.TunnelSubprotocol}})
	if err != nil {
		t.Fatal(err)
	}
	c := newConn(context.Background(), contract.SystemClock)
	c.start(ws)
	if err := c.ready(); err != nil {
		t.Fatal(err)
	}
	long := &http.Server{Protocols: h2c, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Long", strings.Repeat("a", 2*contract.TunnelPieceBytes))
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})}
	go func() { _ = long.Serve(&single{conn: c}) }()
	t.Cleanup(func() { _ = long.Close(); c.Close() })
	_, done := (&rig{hub: h, laptop: laptop}).browser(t, context.Background(), 3000)
	if result(t, done) == nil {
		t.Error("Connect returned no error")
	}
}

// A closed tab gives its place back although the machine's program says nothing and never looks whether somebody is
// there. A program that only closed its side goes on waiting for its answer.
func TestClosedTabsLeave(t *testing.T) {
	left, answer := make(chan struct{}, 2), make(chan struct{})
	stream := program(t, func(c *net.TCPConn) { // as an event stream is while nothing happens
		_, _ = io.CopyN(c, c, 1)
		_, _ = io.Copy(io.Discard, c)
		left <- struct{}{}
		<-answer
		_, _ = c.Write([]byte("answer"))
	})
	clock := newClock()
	r := newRigAt(t, clock, stream)
	closed, freed := r.browser(t, context.Background(), stream)
	waits, done := r.browser(t, context.Background(), stream)
	for _, c := range []*net.TCPConn{closed, waits} {
		join(t, c)
		_ = c.CloseWrite()
		<-left
	}
	_ = closed.SetLinger(0) // the system does this to a closed socket after a minute
	_ = closed.Close()
	for n := range int64(4) {
		clock.Advance(ms(contract.TunnelPingIntervalMs)) // longer than tunnelGoneCheckMs
		eventually(t, "a ping", func() bool { return r.hub.pings.Load() == n+1 })
		time.Sleep(50 * time.Millisecond)
	}
	if result(t, freed) == nil {
		t.Error("the closed tab's connection ended as if it was whole")
	}
	close(answer)
	if got, err := io.ReadAll(waits); string(got) != "answer" || err != nil {
		t.Errorf("who waited read %q, %v", got, err)
	}
	if err := result(t, done); err != nil {
		t.Error(err)
	}
}

// lines counts the log's lines with this text.
type lines struct {
	slog.Handler
	text string
	n    atomic.Int64
}

func (l *lines) Handle(_ context.Context, r slog.Record) error {
	if r.Message == l.text {
		l.n.Add(1)
	}
	return nil
}

// The machine takes tunnelStreamsMax connections of a laptop at a time, whether they carry something or not; more wait for
// their turn, and the log says so once.
func TestMoreConnectionsThanStreamsWait(t *testing.T) {
	endless := programs(t, func(c *net.TCPConn) { // not endless: this many stalled ones would take the system's socket memory
		_, _ = c.Write(make([]byte, contract.TunnelPieceBytes))
		_, _ = io.Copy(io.Discard, c)
	})
	small := program(t, pong)
	r := newRig(t)
	full := &lines{Handler: slog.NewTextHandler(io.Discard, nil), text: "tunnel full"}
	r.laptop.cfg.Logger = slog.New(full)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stalled []*net.TCPConn
	ended := make(chan error, contract.TunnelStreamsMax+6)
	for i := range cap(ended) {
		c, done := r.browser(t, ctx, endless[i%len(endless)])
		stalled = append(stalled, c)
		go func() { ended <- <-done }()
	}
	// All of them wait for the tunnel now, and come in one burst, before the machine could say what it takes.
	r.laptop.Set(list(append(endless, small)...))
	r.machine.Set(list(append(endless, small)...))
	eventually(t, "all streams taken", func() bool { return r.dials.Load() == contract.TunnelStreamsMax })
	time.Sleep(50 * time.Millisecond)
	if len(ended) > 0 {
		t.Fatalf("a connection did not wait for its turn: %v", <-ended)
	}
	if n := full.n.Load(); n != 1 {
		t.Errorf("the log says %d times that the tunnel is full", n)
	}
	c, done := r.browser(t, context.Background(), small)
	_, _ = c.Write([]byte("ping"))
	_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, err := c.Read(make([]byte, 4)); err == nil {
		t.Fatal("a connection too many was served")
	}
	for _, s := range stalled {
		_ = s.Close()
	}
	_ = c.SetReadDeadline(time.Now().Add(patience))
	if got, err := io.ReadAll(c); string(got) != "pong" || err != nil {
		t.Fatalf("after the others left: %q %v", got, err)
	}
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
}

// The machine joins a stream only to a port that its list opens for this very laptop, and a forward that leaves the list
// takes its streams along; the others go on.
func TestOnlyForwardsOfThisLaptop(t *testing.T) {
	quiet, heard := quietProgram(t)
	small := program(t, pong)
	r := newRig(t, quiet, small)
	other := list(small)
	other.Forwards[0].ForwardID, other.Forwards[0].DeviceID = "fwd_other", "dev_other"
	both := list(quiet, small)
	both.Forwards = append(both.Forwards, other.Forwards...)
	r.machine.Set(both)
	second := r.hub.end(t, contract.DeviceLaptop, "dev_other", nil)
	second.Set(other)
	theirs := &rig{hub: r.hub, laptop: second, machine: r.machine}
	if err := theirs.ask(t, small, patience); err != nil {
		t.Fatalf("the second laptop's own forward: %v", err)
	}
	dials := r.dials.Load()
	for _, port := range []int{quiet, 9, 70000, -1} {
		if _, done := theirs.browser(t, context.Background(), port); !contract.IsCode(result(t, done), contract.CodeForbidden) {
			t.Errorf("port %d was not refused", port)
		}
	}
	if r.dials.Load() != dials {
		t.Error("the machine connected for a refused stream")
	}

	c, done := r.browser(t, context.Background(), quiet)
	join(t, c)
	left := list(quiet, small)
	left.Forwards = left.Forwards[1:]
	r.machine.Set(left)
	if err := <-heard; !errors.Is(err, syscall.ECONNRESET) {
		t.Errorf("the program read %v after its forward was gone", err)
	}
	if result(t, done) == nil {
		t.Error("Connect returned no error")
	}
	if err := r.ask(t, small, patience); err != nil {
		t.Errorf("the other forward: %v", err)
	}
}

// Only CONNECT to localhost is answered: a machine is no proxy to other hosts.
func TestOtherRequestsAreRefused(t *testing.T) {
	r := newRig(t, 3000)
	p := &peer{forwards: map[int]*forward{3000: {id: "fwd_a", ctx: context.Background()}}}
	for _, c := range []struct {
		method, host string
		want         bool
	}{{"CONNECT", "localhost:3000", true}, {"CONNECT", "169.254.169.254:3000", false}, {"CONNECT", "127.0.0.1:3000", false}, {"CONNECT", "localhost", false},
		{"CONNECT", "localhost:x", false}, {"CONNECT", "localhost:3001", false}, {"GET", "localhost:3000", false}} {
		if f, _ := r.machine.forward(p, &http.Request{Method: c.method, Host: c.host}); (f != nil) != c.want {
			t.Errorf("%s %s: taken %v", c.method, c.host, f != nil)
		}
	}
}

// A tunnel that ends cuts its connections on both sides, and the next connection finds a new one, also when a device is back
// before the router has heard of the end of its old socket.
func TestTunnelComesBack(t *testing.T) {
	for name, late := range map[string]time.Duration{"the end is heard at once": 0, "the device is back first": 200 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			quiet, heard := quietProgram(t)
			small := program(t, pong)
			r := newRig(t, quiet, small)
			r.hub.late.Store(int64(late))
			for _, cut := range []func(){
				func() { _ = r.hub.side(laptopID).ws.CloseNow() },
				func() { _ = r.hub.side(machineID).ws.CloseNow() },
				func() { r.laptop.Drop(); r.laptop.Set(list(quiet, small)) }, // the device's connection was replaced
				func() { r.machine.Drop(); r.machine.Set(list(quiet, small)) },
			} {
				c, done := r.browser(t, context.Background(), quiet)
				join(t, c)
				cut()
				if _, err := io.ReadAll(c); !errors.Is(err, syscall.ECONNRESET) {
					t.Errorf("the browser read %v", err)
				}
				if err := <-heard; !errors.Is(err, syscall.ECONNRESET) {
					t.Errorf("the program read %v", err)
				}
				if result(t, done) == nil {
					t.Error("Connect returned no error")
				}
				if err := r.ask(t, small, patience); err != nil {
					t.Errorf("the next connection: %v", err)
				}
			}
		})
	}
}

// The end of a tunnel also frees who would never hear of it: a connection whose program reads nothing, and one that waits
// for its turn.
func TestTheEndOfATunnelFreesEverybody(t *testing.T) {
	endless := program(t, func(c *net.TCPConn) { _, _ = io.Copy(c, zeros{}) })
	quiet := programs(t, func(c *net.TCPConn) { _, _ = io.Copy(io.Discard, c) })
	r := newRig(t, append([]int{endless}, quiet...)...)
	var ends []chan error
	for _, port := range append([]int{endless}, slices.Repeat(quiet, contract.TunnelStreamsMax/len(quiet)+1)[:contract.TunnelStreamsMax]...) {
		_, done := r.browser(t, context.Background(), port)
		ends = append(ends, done)
	}
	eventually(t, "all streams taken", func() bool { return r.dials.Load() == contract.TunnelStreamsMax })
	r.stall(t, contract.TunnelStreamBufferBytes, 0)
	_ = r.hub.side(laptopID).ws.CloseNow()
	for i, done := range ends {
		if result(t, done) == nil {
			t.Fatalf("connection %d ended as if it was whole", i)
		}
	}
}

// gathering is a conn to a router that puts the size of each message in the returned channel, and takes no more messages
// when that is full.
func gathering(t *testing.T, room int) (*conn, chan int) {
	t.Helper()
	got := make(chan int, room)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ws.SetReadLimit(contract.TunnelMessageMaxBytes)
		for {
			_, data, err := ws.Read(context.Background())
			if err != nil {
				close(got)
				return
			}
			got <- len(data)
		}
	})
	ws, _, err := websocket.Dial(context.Background(), testnet.NewServer(t, mux).URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := newConn(context.Background(), contract.SystemClock)
	c.start(ws)
	t.Cleanup(func() { c.Close() })
	return c, got
}

// Small writes leave together: at most one message in tunnelMessageGapMs of the time they took, and two more.
func TestSmallWritesAreGathered(t *testing.T) {
	c, got := gathering(t, 1000)
	start, bytes := time.Now(), 0
	for range 200 {
		n, err := c.Write(make([]byte, 100))
		if err != nil {
			t.Fatal(err)
		}
		bytes += n
		time.Sleep(time.Millisecond)
	}
	took := time.Since(start)
	messages := 0
	for bytes > 0 {
		bytes -= <-got
		messages++
	}
	if most := int(took/ms(contract.TunnelMessageGapMs)) + 2; messages > most {
		t.Errorf("%d messages in %s, want at most %d", messages, took, most)
	}
}

// A full message does not wait for the gap, and a writer that is faster than the router's limit is held up, not cut.
func TestFullMessagesGoAtOnce(t *testing.T) {
	c, got := gathering(t, 1000)
	const full = 40
	start := time.Now()
	go func() { _, _ = c.Write(make([]byte, full*contract.TunnelMessageMaxBytes)) }()
	for i := range full {
		if n := <-got; n != contract.TunnelMessageMaxBytes {
			t.Fatalf("message %d has %d bytes", i, n)
		}
	}
	if took, fastest := time.Since(start), (full-1)*time.Second/contract.TunnelMessagesPerSecondMax; took < fastest {
		t.Errorf("%d messages in %s: more than the router takes", full, took)
	}

	// The wait alone: how fast this computer sends ten megabytes says nothing about it.
	ctx, end := context.WithCancel(context.Background())
	defer end()
	waits := newConn(ctx, contract.SystemClock)
	waits.buf = make([]byte, contract.TunnelMessageMaxBytes)
	best := time.Hour
	for range 20 { // on a busy computer a timer can be late
		last := time.Now()
		waits.gather(last)
		best = min(best, time.Since(last))
	}
	if best >= ms(contract.TunnelMessageGapMs) {
		t.Errorf("a full message waited %s, as long as a small one", best)
	}
}

// A router that takes nothing more holds the writer up, and not the memory: one message is gathered, one on its way.
func TestASlowRouterHoldsTheWriterUp(t *testing.T) {
	c, got := gathering(t, 1)
	var written atomic.Int64
	ended := make(chan error, 1)
	go func() {
		for {
			n, err := c.Write(make([]byte, contract.TunnelPieceBytes))
			written.Add(int64(n))
			if err != nil {
				ended <- err
				return
			}
		}
	}()
	before := int64(-1)
	eventually(t, "the writer waits", func() bool {
		now := written.Load()
		same := now == before && now > 0
		before = now
		time.Sleep(200 * time.Millisecond)
		return same
	})
	c.mu.Lock()
	held := cap(c.buf)
	c.mu.Unlock()
	if held > 2*contract.TunnelMessageMaxBytes || before > 32<<20 {
		t.Errorf("%d bytes written to a router that reads nothing, %d held", before, held)
	}
	go func() {
		for range got {
		}
	}()
	eventually(t, "it goes on when the router does", func() bool { return written.Load() > before })
	_ = c.Close()
	if err := <-ended; !errors.Is(err, net.ErrClosed) {
		t.Errorf("a write after the end: %v", err)
	}
}

// drive moves clock on in steps, with time in between for what the step sets off, until cond or the end of span.
func drive(clock interface{ Advance(time.Duration) }, span, step time.Duration, cond func() bool) bool {
	for ; span > 0; span -= step {
		if cond() {
			return true
		}
		clock.Advance(step)
		time.Sleep(3 * time.Millisecond)
	}
	return cond()
}

// Nobody asks the router for a tunnel in vain: not for a forward that waits, not in a pause, and after a refusal not
// before the router said something new.
func TestNoRequestsInVain(t *testing.T) {
	clock, h := newClock(), newHub(t)
	tun := h.end(t, contract.DeviceLaptop, laptopID, func(c *Config) { c.Clock = clock })
	tun.backoff = func(int) time.Duration { return time.Second }
	never := func() bool { return false }
	want := func(what string, n int64) {
		t.Helper()
		if got := h.upgrades.Load(); got != n {
			t.Fatalf("%s: %d requests, want %d", what, got, n)
		}
	}

	waits := list(3000)
	waits.Forwards[0].State = contract.ForwardWaiting
	tun.Set(waits)
	odd := list(3000)
	odd.Forwards[0].State = "new-state" // a reader takes an unknown state for waiting
	tun.Set(odd)
	drive(clock, time.Hour, 10*time.Minute, never)
	want("nothing to forward", 0)

	paused := list(3000)
	until := clock.Now().Add(time.Hour).UnixMilli()
	paused.PausedUntil = &until
	tun.Set(paused)
	drive(clock, 59*time.Minute, time.Minute, never)
	want("in a pause", 0)
	h.setRefuse(func(string) *contract.Error { return contract.NewError(contract.CodeForbidden, "no forward") })
	if !drive(clock, time.Hour, time.Second, func() bool { return h.upgrades.Load() == 1 }) {
		t.Fatal("no request after the pause")
	}
	drive(clock, time.Hour, time.Minute, never)
	want("refused", 1)
	tun.Set(paused) // said again: the backoff goes on
	if !drive(clock, time.Hour, time.Second, func() bool { return h.upgrades.Load() == 2 }) {
		t.Fatal("no request after a new list")
	}
	time.Sleep(20 * time.Millisecond)
	tun.Set(list(3000)) // a change: at once, without the clock
	eventually(t, "a request after a changed list", func() bool { return h.upgrades.Load() == 3 })
}

// A pause that the router names in its refusal holds as well, and a clock that is ahead of the router's asks once for each
// step of the backoff, never in a loop.
func TestWrongClockMakesNoLoop(t *testing.T) {
	clock, h := newClock(), newHub(t)
	tun := h.end(t, contract.DeviceMachine, machineID, func(c *Config) { c.Clock = clock })
	var steps atomic.Int64
	tun.backoff = func(attempt int) time.Duration {
		steps.Store(int64(attempt + 1))
		return time.Duration(1<<min(attempt, 5)) * time.Second
	}
	var ends atomic.Int64
	ends.Store(clock.Now().Add(-10 * time.Minute).UnixMilli()) // for the router the day is not over yet
	h.setRefuse(func(string) *contract.Error {
		return contract.NewError(contract.CodePlatformQuotaExceeded, "paused").WithDetails(map[string]any{"resetAt": ends.Load()})
	})
	tun.Set(list(3000))
	drive(clock, 10*time.Minute, time.Second, func() bool { return false })
	if n := h.upgrades.Load(); n < 5 || n > steps.Load() || n > 30 {
		t.Fatalf("%d requests in ten minutes, %d steps of the backoff", n, steps.Load())
	}
	ends.Store(clock.Now().Add(10 * time.Hour).UnixMilli()) // and with the right time not one
	n := h.upgrades.Load()
	if !drive(clock, time.Hour, time.Second, func() bool { return h.upgrades.Load() == n+1 }) {
		t.Fatal("the backoff does not go on")
	}
	drive(clock, 8*time.Hour, 10*time.Minute, func() bool { return false })
	if got := h.upgrades.Load(); got != n+1 {
		t.Fatalf("%d requests before resetAt", got-n-1)
	}
}

// A connection that finds no tunnel waits tunnelDialTimeoutMs for one, then it is reset.
func TestConnectWaitsForATunnel(t *testing.T) {
	small := program(t, pong)
	clock := newClock()
	r := &rig{hub: newHub(t)}
	r.laptop = r.hub.end(t, contract.DeviceLaptop, laptopID, func(c *Config) { c.Clock = clock })
	c, done := r.browser(t, context.Background(), small)
	drive(clock, 4*time.Second, time.Second, func() bool { return false })
	select {
	case err := <-done:
		t.Fatalf("gave up early: %v", err)
	default:
	}
	drive(clock, time.Minute, time.Second, func() bool { return len(done) > 0 })
	if err := result(t, done); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("Connect: %v", err)
	}
	if _, err := io.ReadAll(c); !errors.Is(err, syscall.ECONNRESET) {
		t.Errorf("the browser read %v", err)
	}
}

// A router that is silent for offlineAfterMs is given up, and asked again; one that answers pings is kept.
func TestSilentRouterIsNoticed(t *testing.T) {
	clock, h := newClock(), newHub(t)
	laptop := h.end(t, contract.DeviceLaptop, laptopID, func(c *Config) { c.Clock = clock })
	laptop.backoff = func(int) time.Duration { return 0 }
	laptop.Set(list(3000))
	eventually(t, "the laptop's socket", func() bool { return h.side(laptopID) != nil })
	time.Sleep(50 * time.Millisecond) // its timers run
	for n := range int64(10) {
		clock.Advance(ms(contract.TunnelPingIntervalMs))
		eventually(t, "a ping", func() bool { return h.pings.Load() == n+1 })
		time.Sleep(50 * time.Millisecond) // the pong comes back
	}
	if n := h.upgrades.Load(); n != 1 {
		t.Fatalf("a router that answers pings was given up: %d sockets", n)
	}
	h.silent.Store(true)
	clock.Advance(ms(contract.OfflineAfterMs) - time.Second)
	time.Sleep(50 * time.Millisecond)
	if h.upgrades.Load() != 1 {
		t.Fatal("given up early")
	}
	clock.Advance(time.Second)
	eventually(t, "a silent router is given up", func() bool { return h.upgrades.Load() > 1 })
}
