package forwards

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// patience bounds waits that end at once unless something is broken.
const patience = 30 * time.Second

// bench is a laptop's forwards with a router and a machine that the test plays.
type bench struct {
	*Forwards
	t      *testing.T
	clock  *fakes.Clock
	tunnel *fakes.PortTunnel

	mu      sync.Mutex
	told    []contract.ForwardListeningMsg
	deleted []string
	create  func(contract.CreateForwardRequest) (contract.Forward, error)
	gone    error // what DELETE answers
}

type router struct{ b *bench }

func (r router) CreateForward(_ context.Context, req contract.CreateForwardRequest) (contract.Forward, error) {
	return r.b.create(req)
}

func (r router) DeleteForward(_ context.Context, id string) error {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	r.b.deleted = append(r.b.deleted, id)
	return r.b.gone
}

// newBench runs forwards to a machine whose program is program.
func newBench(t *testing.T, program func(net.Conn) error) *bench {
	t.Helper()
	b := &bench{t: t, clock: fakes.NewClock(time.Date(2026, 12, 21, 20, 0, 0, 0, time.UTC))}
	b.tunnel = fakes.NewPortTunnel(func(_ string, _ int, c net.Conn) error { return program(c) })
	b.Forwards = New(Config{Tunnel: b.tunnel, API: router{b}, Clock: b.clock, Listening: func(_ context.Context, m *contract.ForwardListeningMsg) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.told = append(b.told, *m)
		return nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = b.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(patience):
			t.Error("the forwards did not stop")
		}
	})
	return b
}

func forwardTo(port int, state contract.ForwardState) contract.Forward {
	return contract.Forward{ForwardID: "fwd_" + strconv.Itoa(port), MachineID: "dev_m", DeviceID: "dev_l", Port: port, State: state}
}

// give is a list of the router, and waits until it is in force.
func (b *bench) give(list ...contract.Forward) {
	b.t.Helper()
	b.Set(contract.ForwardsChangedMsg{Forwards: list})
	b.settle()
}

func (b *bench) settle() {
	b.t.Helper()
	b.eventually("the list is in force, and the router has heard of it", func() bool {
		b.Forwards.mu.Lock()
		defer b.Forwards.mu.Unlock()
		for _, fw := range b.all {
			if fw.telling {
				return false
			}
		}
		return b.next == nil
	})
}

func (b *bench) eventually(what string, cond func() bool) {
	b.t.Helper()
	for deadline := time.Now().Add(patience); !cond(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			b.t.Fatalf("timed out: %s", what)
		}
	}
}

// at is where the forward to port listens on this computer, 0: nowhere.
func (b *bench) at(port int) int {
	b.Forwards.mu.Lock()
	defer b.Forwards.mu.Unlock()
	if fw := b.all["fwd_"+strconv.Itoa(port)]; fw != nil {
		return fw.at
	}
	return 0
}

func (b *bench) toldPorts() []int {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []int
	for _, m := range b.told {
		out = append(out, m.LocalPort)
	}
	return out
}

// freePort returns a port that is free here, and so are the two after it. It lies below the ports that a busy computer gives
// to its connections at any moment.
func freePort(t *testing.T) int {
	t.Helper()
	var err error
	for range 1000 {
		port := 10000 + rand.IntN(8000)
		for p := port; p < port+3; p++ {
			var ls []net.Listener
			if ls, err = listen(p); err != nil {
				break
			}
			for _, l := range ls {
				_ = l.Close()
			}
		}
		if err == nil {
			return port
		}
	}
	t.Fatalf("no free ports: %v", err)
	return 0
}

func echo(c net.Conn) error { _, err := io.Copy(c, c); return err }

// app answers one HTTP request.
func app(c net.Conn) error {
	r, err := http.ReadRequest(bufio.NewReader(c))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\napp %s %s", r.Method, r.URL)
	return err
}

func dial(t *testing.T, port int) *net.TCPConn {
	t.Helper()
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(patience))
	return c.(*net.TCPConn)
}

// request sends a request's bytes and returns the status and the text of the answer.
func request1(t *testing.T, port int, raw string) (int, string, http.Header) {
	t.Helper()
	c := dial(t, port)
	go func() { _, _ = c.Write([]byte(raw)) }()
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("%q: %v", raw[:min(len(raw), 60)], err)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("%q: %v", raw[:min(len(raw), 60)], err)
	}
	return res.StatusCode, string(body), res.Header
}

// It listens on 127.0.0.1 and ::1 and on nothing else, and tells the router where.
func TestListensOnLoopbackOnly(t *testing.T) {
	b, port := newBench(t, echo), freePort(t)
	b.give(forwardTo(port, contract.ForwardOpening))
	if b.at(port) != port {
		t.Fatalf("listens on %d, want %d", b.at(port), port)
	}
	b.eventually("the router is told", func() bool { return slices.Equal(b.toldPorts(), []int{port}) })
	b.Forwards.mu.Lock()
	for _, l := range b.all["fwd_"+strconv.Itoa(port)].listeners {
		if ip := l.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
			t.Errorf("listens on %s", ip)
		}
	}
	b.Forwards.mu.Unlock()
	if _, err := net.Dial("tcp", fmt.Sprintf("[::1]:%d", port)); err != nil && haveIPv6(t) {
		t.Errorf("::1: %v", err)
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil {
			if c, err := net.DialTimeout("tcp", net.JoinHostPort(n.IP.String(), strconv.Itoa(port)), time.Second); err == nil {
				_ = c.Close()
				t.Errorf("answers at %s", n.IP)
			}
		}
	}
}

func haveIPv6(t *testing.T) bool {
	l, err := net.Listen("tcp", "[::1]:0")
	if err == nil {
		_ = l.Close()
	}
	return err == nil
}

// ownServer starts a server of the owner on host, which says "local" to who connects; false: it could not listen. It is
// the system's Python: macOS asks the person at the screen about a test binary that listens on every address.
func ownServer(t *testing.T, host string, port int) bool {
	t.Helper()
	python := "/usr/bin/python3"
	if _, err := os.Stat(python); err != nil {
		t.Skip("no " + python)
	}
	cmd := exec.Command(python, "-c", `import socket, sys
host, port = sys.argv[1], int(sys.argv[2])
s = socket.socket(socket.AF_INET6 if ":" in host else socket.AF_INET)
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
if host == "::": s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0)
try: s.bind((host, port))
except OSError: print("no", flush=True); sys.exit()
s.listen(); print("up", flush=True)
while True:
    c, _ = s.accept(); c.sendall(b"local"); c.close()`, host, strconv.Itoa(port))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, _ := bufio.NewReader(out).ReadString('\n')
	return line == "up\n"
}

// says is what a program that listens on port at 127.0.0.1 or ::1 says first.
func says(host string, port int) string {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return "refused"
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(patience))
	got, _ := io.ReadAll(c)
	return string(got)
}

// A program of the laptop always wins its port (D-524): the forward takes the next one that is free, and no connection
// meant for that program ever reaches the machine.
func TestTheOwnersServerKeepsItsPort(t *testing.T) {
	forwarded := func(c net.Conn) error { _, err := io.WriteString(c, "forward"); return err }
	for _, c := range []struct{ host, reached string }{{"0.0.0.0", "127.0.0.1"}, {"::", "127.0.0.1"}, {"127.0.0.1", "127.0.0.1"}, {"::1", "::1"}} {
		t.Run("before, on "+c.host, func(t *testing.T) {
			b, port := newBench(t, forwarded), freePort(t)
			if !ownServer(t, c.host, port) {
				t.Skip("no such address here")
			}
			b.give(forwardTo(port, contract.ForwardOpening))
			if at := b.at(port); at <= port || at > port+3 {
				t.Fatalf("the forward listens on %d beside the owner's %d", at, port)
			}
			for _, host := range []string{"127.0.0.1", "::1"} {
				if got := says(host, port); got == "forward" {
					t.Errorf("%s port %d leads to the machine", host, port)
				}
			}
			if got := says(c.reached, port); got != "local" {
				t.Errorf("the owner's server says %q", got)
			}
			if got := says("127.0.0.1", b.at(port)); got != "forward" {
				t.Errorf("the forward says %q", got)
			}
		})
		t.Run("after, on "+c.host, func(t *testing.T) {
			var stays atomic.Bool
			stays.Store(true)
			b, port := newBench(t, func(c net.Conn) error {
				stay := stays.Load() // before the client can have read a word
				if err := forwarded(c); err != nil || !stay {
					return err
				}
				_, err := io.Copy(io.Discard, c)
				return err
			}), freePort(t)
			b.give(forwardTo(port, contract.ForwardOpening))
			old := dial(t, port) // as a browser keeps one for its next request
			if _, err := io.ReadFull(old, make([]byte, len("forward"))); err != nil {
				t.Fatal(err)
			}
			stays.Store(false)
			started := ownServer(t, c.host, port)
			if hidden := runtime.GOOS == "darwin" && (c.host == "0.0.0.0" || c.host == "::"); started != hidden {
				t.Fatalf("the owner's server started: %v", started)
			}
			if !started { // as with any program that has the port: the owner's server says so itself
				if got := says("127.0.0.1", port); b.at(port) != port || got != "forward" {
					t.Fatalf("the forward listens on %d and says %q", b.at(port), got)
				}
				return
			}
			b.eventually("the forward moves", func() bool {
				b.clock.Advance(ms(contract.ForwardPortCheckMs))
				return b.at(port) != port
			})
			if _, err := old.Read(make([]byte, 1)); !errors.Is(err, syscall.ECONNRESET) {
				t.Errorf("a connection from before leads to the machine still: %v", err)
			}
			if got := says(c.reached, port); got != "local" {
				t.Errorf("the owner's server says %q", got)
			}
			if got := says("127.0.0.1", b.at(port)); got != "forward" {
				t.Errorf("the forward says %q", got)
			}
			b.eventually("the router is told", func() bool { return slices.Equal(b.toldPorts(), []int{port, b.at(port)}) })
		})
	}
}

// The port from before comes first, then the machine's own, and two forwards to one number live side by side. Ports that
// need an administrator count as taken.
func TestWhichPort(t *testing.T) {
	b, port := newBench(t, echo), freePort(t)
	before := port + 1
	first, second := forwardTo(port, contract.ForwardOpening), forwardTo(port, contract.ForwardOpening)
	first.LocalPort = &before
	second.ForwardID, second.MachineID = "fwd_2", "dev_2"
	third := second
	third.ForwardID = "fwd_3"
	b.give(first, second, third)
	b.Forwards.mu.Lock()
	got := []int{b.all[first.ForwardID].at, b.all["fwd_2"].at, b.all["fwd_3"].at}
	b.Forwards.mu.Unlock()
	if !slices.Equal(got, []int{port + 1, port, port + 2}) {
		t.Errorf("ports %v from %d on", got, port)
	}
	if os.Geteuid() != 0 {
		if ls, err := listen(80); err == nil { // some systems let everybody
			for _, l := range ls {
				_ = l.Close()
			}
			return
		}
		b.give(forwardTo(80, contract.ForwardOpening))
		if at := b.at(80); at <= 80 {
			t.Errorf("port 80 listens on %d", at)
		}
	}
}

// The laptop's port follows the program (D-523): it closes with the program's port, with its connections, and polling it
// costs nothing. When the program is back, so is the port.
func TestTheListRules(t *testing.T) {
	b, port := newBench(t, echo), freePort(t)
	b.give(forwardTo(port, contract.ForwardOpening))
	c := dial(t, port)
	_, _ = c.Write([]byte("x"))
	if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	b.give(forwardTo(port, contract.ForwardOpen))    // nothing new
	b.give(forwardTo(port, contract.ForwardOpening)) // this laptop connected again: it says once more where it listens
	b.eventually("told again", func() bool { return slices.Equal(b.toldPorts(), []int{port, port}) })
	old, stale := port+1, forwardTo(port, contract.ForwardOpen)
	stale.LocalPort = &old // the router has another port than the one this laptop listens on
	b.give(stale)
	b.eventually("corrected", func() bool { return slices.Equal(b.toldPorts(), []int{port, port, port}) })
	_, _ = c.Write([]byte("y"))
	if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
		t.Fatalf("a connection did not live through a new list: %v", err)
	}
	b.give(forwardTo(port, contract.ForwardWaiting))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("the connection of a waiting forward goes on")
	}
	asked, told := b.tunnel.Connects(), len(b.toldPorts())
	for range 60 {
		if c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port)); err == nil {
			_ = c.Close()
			t.Fatal("a waiting forward listens")
		}
		b.clock.Advance(time.Second)
	}
	if b.tunnel.Connects() != asked || len(b.toldPorts()) != told {
		t.Error("polling a closed port cost something")
	}
	odd := forwardTo(port, "a-later-state") // is taken for waiting
	b.give(odd)
	if b.at(port) != 0 {
		t.Error("listens in a state it does not know")
	}
	local := port
	back := forwardTo(port, contract.ForwardOpening)
	back.LocalPort = &local
	b.give(back)
	if b.at(port) != port {
		t.Errorf("came back on %d", b.at(port))
	}
	b.give() // deleted
	if _, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port)); err == nil {
		t.Error("a deleted forward listens")
	}
}

// What the machine gets of a request: every byte, whatever its pieces and however late, once the check passed it.
func TestCheckedRequestsArrive(t *testing.T) {
	b, port := newBench(t, app), freePort(t)
	b.give(forwardTo(port, contract.ForwardOpen))
	good := fmt.Sprintf("GET /a?b=c HTTP/1.1\r\nHost: localhost:%d\r\nSec-Fetch-Site: none\r\n\r\n", port)
	if code, text, _ := request1(t, port, good); code != 200 || text != "app GET /a?b=c" {
		t.Fatalf("%d %q", code, text)
	}
	for _, wait := range []time.Duration{0, 3 * ms(contract.ForwardFirstBytesWaitMs)} {
		c := dial(t, port)
		time.Sleep(wait) // later than the laptop waits before it asks the machine
		for i := range good {
			if _, err := c.Write([]byte{good[i]}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(200 * time.Microsecond)
		}
		if got, err := io.ReadAll(c); err != nil || !strings.HasSuffix(string(got), "app GET /a?b=c") {
			t.Errorf("byte by byte after %s: %q %v", wait, got, err)
		}
	}
}

// A refused request gets its answer, also when it has a long body, and the machine is not even asked. One that comes later
// than the first bytes are waited for is refused as well, and the machine's program sees nothing of it.
func TestRefusedRequestsNeverArrive(t *testing.T) {
	var mu sync.Mutex
	var seen bytes.Buffer
	b, port := newBench(t, func(c net.Conn) error {
		mu.Lock()
		defer mu.Unlock()
		_, err := io.Copy(&seen, c) // takes a shortcut past Read when the connection offers one
		return err
	}), freePort(t)
	b.give(forwardTo(port, contract.ForwardOpen))
	evil := fmt.Sprintf("POST / HTTP/1.1\r\nHost: evil.example:%d\r\nContent-Length: 300000\r\n\r\n%s", port, strings.Repeat("b", 300000))
	for range 20 {
		if code, text, _ := request1(t, port, evil); code != 403 || text != fmt.Sprintf("Lunafold opens this app at http://localhost:%d only.\n", port) {
			t.Fatalf("%d %q", code, text)
		}
	}
	code, text, _ := request1(t, port, fmt.Sprintf("GET / HTTP/1.1\r\nHost: localhost:%d\r\nOrigin: https://evil.example\r\n\r\n", port))
	if code != 403 || text != "Lunafold lets no other website use this app.\n" {
		t.Fatalf("%d %q", code, text)
	}
	long := "GET / HTTP/1.1\r\nX: " + strings.Repeat("a", contract.ForwardRequestHeadMaxBytes)
	if code, text, _ := request1(t, port, long); code != 431 || text != "The head of this request is too long.\n" {
		t.Fatalf("%d %q", code, text)
	}
	slow := dial(t, port)
	line, rest, _ := strings.Cut(evil[:80], "\n")
	for _, piece := range append([]string{line + "\n"}, strings.SplitAfter(rest, "")...) { // for longer than the first bytes are waited for
		_, _ = io.WriteString(slow, piece)
		time.Sleep(2 * time.Millisecond)
	}
	if got, err := io.ReadAll(slow); err != nil || !strings.HasPrefix(string(got), "HTTP/1.1 403 Forbidden\r\n") {
		t.Errorf("byte by byte: %q %v", got, err)
	}
	if n := b.tunnel.Connects(); n != 0 {
		t.Fatalf("the machine was asked %d times", n)
	}

	c := dial(t, port)
	b.eventually("the machine is asked for a quiet connection", func() bool { return b.tunnel.Connects() == 1 })
	_, _ = io.WriteString(c, evil[:200])
	if got, err := io.ReadAll(c); err != nil || !strings.HasPrefix(string(got), "HTTP/1.1 403 Forbidden\r\n") {
		t.Errorf("late: %q %v", got, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if seen.Len() != 0 {
		t.Errorf("the machine's program got %q", seen.Bytes())
	}
}

// website is an app that keeps its connections open, as a dev server does, and what it got: a request a line.
func website() (serve func(net.Conn) error, got func() string) {
	var mu sync.Mutex
	var all strings.Builder
	serve = func(c net.Conn) error {
		for r := bufio.NewReader(c); ; {
			q, err := http.ReadRequest(r)
			if err != nil {
				return nil
			}
			body, _ := io.ReadAll(q.Body)
			mu.Lock()
			fmt.Fprintf(&all, "%s %s %s %q\n", q.Method, q.URL, q.Header.Get("Origin"), body)
			mu.Unlock()
			if q.URL.Path == "/switch" {
				_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\n\r\n")
				_, err := io.Copy(c, r)
				return err
			}
			_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		}
	}
	return serve, func() string {
		mu.Lock()
		defer mu.Unlock()
		return all.String()
	}
}

// answer reads one answer of a connection that stays open.
func answer(t *testing.T, r *bufio.Reader) int {
	t.Helper()
	res, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		_, _ = io.Copy(io.Discard, res.Body)
	}
	return res.StatusCode
}

// A browser posts the form of a page on another site through a connection that the app's own page opened (measured in
// Chromium and WebKit). So every request of a connection is checked, whatever came before it on the same one.
func TestLaterRequestsAreChecked(t *testing.T) {
	serve, got := website()
	b, port := newBench(t, serve), freePort(t)
	b.give(forwardTo(port, contract.ForwardOpen))
	const evil = "POST /run HTTP/1.1\r\nHost: localhost:3000\r\nOrigin: http://evil.example\r\nSec-Fetch-Site: cross-site\r\nSec-Fetch-Mode: navigate\r\n" +
		"Sec-Fetch-Dest: document\r\nContent-Type: text/plain\r\nContent-Length: 8\r\n\r\ncmd=evil"
	const inside = "\r\n\r\nPOST /run HTTP/1.1\r\nHost: localhost:3000\r\n\r\n" // a body can look like a request
	upload := fmt.Sprintf("POST /up HTTP/1.1\r\nHost: localhost:3000\r\nOrigin: http://localhost:3000\r\nContent-Length: %d\r\n\r\n%s", len(inside), inside)
	for name, first := range map[string]string{
		"a page":                                 "GET / HTTP/1.1\r\nHost: localhost:3000\r\nSec-Fetch-Site: same-origin\r\n\r\n",
		"an upload":                              upload,
		"a link that Go cannot read":             "GET /%zz HTTP/1.1\r\nHost: localhost:3000\r\nSec-Fetch-Site: cross-site\r\nSec-Fetch-Mode: navigate\r\nSec-Fetch-Dest: document\r\n\r\n",
		"a WebSocket that the app does not take": "GET / HTTP/1.1\r\nHost: localhost:3000\r\nOrigin: http://localhost:3000\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n",
	} {
		for _, once := range []bool{false, true} { // in one piece with the first, or after its answer
			if name == "a link that Go cannot read" {
				continue
			}
			c := dial(t, port)
			r := bufio.NewReader(c)
			if once {
				_, _ = io.WriteString(c, first+evil)
			} else {
				_, _ = io.WriteString(c, first)
			}
			if code := answer(t, r); code != 200 {
				t.Fatalf("%s: %d", name, code)
			}
			if !once {
				_, _ = io.WriteString(c, evil)
			}
			if code := answer(t, r); code != 403 {
				t.Errorf("after %s, in one piece %v: a request of a page on another site got %d", name, once, code)
			}
		}
		// The check alone: here what the app makes of the first request does not matter.
		c := &checked{port: 3000, web: new(atomic.Bool), buf: []byte(first)}
		if err := c.more(); err != nil || c.free != int64(len(first)) {
			t.Errorf("%s: %d of %d bytes pass unread, %v", name, c.free, len(first), err)
		}
	}
	if strings.Contains(got(), "evil") {
		t.Errorf("the app got\n%s", got())
	}
	if want := fmt.Sprintf("POST /up http://localhost:3000 %q\n", inside); strings.Count(got(), want) != 2 {
		t.Errorf("the uploads changed:\n%s", got())
	}
}

// What one connection carries after its first request goes on as it is: more requests, an upload in pieces, a WebSocket,
// and what no browser sends: chunks, and another protocol, whose words are not held either.
func TestTheOwnersConnectionsGoOn(t *testing.T) {
	serve, got := website()
	b, port := newBench(t, serve), freePort(t)
	b.give(forwardTo(port, contract.ForwardOpen))
	c := dial(t, port)
	r := bufio.NewReader(c)
	for i := range 50 {
		_, _ = fmt.Fprintf(c, "GET /%d HTTP/1.1\r\nHost: localhost:%d\r\nSec-Fetch-Site: same-origin\r\n\r\n", i, port)
		if code := answer(t, r); code != 200 {
			t.Fatalf("request %d: %d", i, code)
		}
	}
	big := strings.Repeat("GET / HTTP/1.1\r\nHost: evil.example\r\n\r\n", 20000)
	raw := fmt.Sprintf("POST /big HTTP/1.1\r\nHost: localhost:%d\r\nContent-Length: %d\r\n\r\n%s", port, len(big), big)
	go func() {
		for len(raw) > 0 {
			n := min(len(raw), 7001)
			_, _ = io.WriteString(c, raw[:n])
			raw = raw[n:]
		}
	}()
	if code := answer(t, r); code != 200 || !strings.HasSuffix(got(), fmt.Sprintf("POST /big  %q\n", big)) {
		t.Errorf("an upload: %d", code)
	}
	_, _ = fmt.Fprintf(c, "PUT /chunks HTTP/1.1\r\nHost: localhost:%d\r\nTransfer-Encoding: chunked\r\n\r\n4\r\nabcd\r\n0\r\n\r\n", port)
	if code := answer(t, r); code != 200 || !strings.HasSuffix(got(), "PUT /chunks  \"abcd\"\n") {
		t.Errorf("chunks: %d", code)
	}
	for protocol, words := range map[string]string{"websocket": "\x81\x05hello GET / HTTP/1.1\r\nHost: evil.example\r\n\r\n", "tcp": "GET / HTTP/1.1"} {
		c := dial(t, port)
		r := bufio.NewReader(c)
		_, _ = fmt.Fprintf(c, "GET /switch HTTP/1.1\r\nHost: localhost:%d\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", port, protocol)
		if code := answer(t, r); code != 101 {
			t.Fatalf("%s: %d", protocol, code)
		}
		_, _ = io.WriteString(c, words)
		back := make([]byte, len(words))
		if _, err := io.ReadFull(r, back); err != nil || string(back) != words {
			t.Errorf("%s: %q came back as %q, %v", protocol, words, back, err)
		}
	}
}

// Browsers open connections that they never use. Once the port has answered as a web server does, such a one costs the
// router nothing. A program that speaks first is still heard, also after a browser went there by mistake.
func TestSpareConnectionsAskNobody(t *testing.T) {
	serve, _ := website()
	b, port := newBench(t, serve), freePort(t)
	b.give(forwardTo(port, contract.ForwardOpen))
	get := fmt.Sprintf("GET / HTTP/1.1\r\nHost: localhost:%d\r\n\r\n", port)
	c := dial(t, port)
	_, _ = io.WriteString(c, get)
	answer(t, bufio.NewReader(c))
	asked := b.tunnel.Connects()
	spare := dial(t, port)
	time.Sleep(6 * ms(contract.ForwardFirstBytesWaitMs))
	if n := b.tunnel.Connects(); n != asked {
		t.Errorf("the machine was asked %d times for a connection that says nothing", n-asked)
	}
	_, _ = io.WriteString(spare, get)
	if code := answer(t, bufio.NewReader(spare)); code != 200 {
		t.Errorf("once it is used: %d", code)
	}

	database, first := newBench(t, func(c net.Conn) error {
		if _, err := io.WriteString(c, "greeting"); err != nil {
			return err
		}
		_, err := io.Copy(io.Discard, c)
		return err
	}), freePort(t)
	database.give(forwardTo(first, contract.ForwardOpen))
	for _, words := range []string{get, ""} {
		c := dial(t, first)
		_, _ = io.WriteString(c, words)
		if _, err := io.ReadFull(c, make([]byte, len("greeting"))); err != nil {
			t.Errorf("after %q the program is not heard: %v", words, err)
		}
	}
}

// The router answers every forward.listening with a list that still asks for the others. Each is said once all the same,
// again when it failed and a list came meanwhile, and again when the port changed meanwhile.
func TestListeningIsSaidOnce(t *testing.T) {
	b := newBench(t, echo)
	var said atomic.Int64
	answers := make(chan error)
	b.cfg.Listening = func(ctx context.Context, m *contract.ForwardListeningMsg) error {
		said.Add(1)
		select {
		case err := <-answers:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ports := []int{freePort(t), freePort(t), freePort(t)}
	var opening []contract.Forward
	for _, p := range ports {
		opening = append(opening, forwardTo(p, contract.ForwardOpening))
	}
	set := func(list []contract.Forward) {
		b.Set(contract.ForwardsChangedMsg{Forwards: list})
		b.eventually("the list is in force", func() bool { b.Forwards.mu.Lock(); defer b.Forwards.mu.Unlock(); return b.next == nil })
	}
	ask := func(times int) { // lists that were on their way
		for range times {
			set(opening)
		}
	}
	want := func(when string, n int64) {
		t.Helper()
		b.eventually(when, func() bool { return said.Load() >= n })
		time.Sleep(50 * time.Millisecond)
		if got := said.Load(); got != n {
			t.Fatalf("%s: said %d times, want %d", when, got, n)
		}
	}
	ask(10)
	want("ten lists", 3)
	answers <- errors.New("the connection is lost")
	want("one failed", 4)
	for range 3 {
		answers <- nil
	}
	want("all are heard", 4)
	ask(1)
	want("the next connection", 7)
	waiting := slices.Clone(opening)
	for i := range waiting {
		waiting[i].State = contract.ForwardWaiting
	}
	set(waiting)
	ask(1)
	want("closed and open again before an answer", 7)
	for range 3 {
		answers <- nil
	}
	want("where they listen now", 10)
}

// Protocols other than HTTP/1 pass as they are: a server that speaks first is heard although its client is quiet, and a
// client that begins with some words and waits for their echo is not held up, though they could begin a request.
func TestOtherProtocolsPass(t *testing.T) {
	b, port := newBench(t, func(c net.Conn) error {
		if _, err := io.WriteString(c, "220 ready\r\n"); err != nil {
			return err
		}
		return echo(c)
	}), freePort(t)
	b.give(forwardTo(port, contract.ForwardOpen))
	for _, first := range []string{"JDWP-Handshake", "hello world", "GET / HTTP/1.1", "\x16\x03\x01\x02\x00\x01\x00", "\x00\x00\x00\x08\x04\xd2\x16\x2f", "*1\r\n$4\r\nPING\r\n", "EHLO me\r\n",
		"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n", "a1 LOGIN me secret\r\n", "GET /\r\n", "{\"a\": 1}", "SSH-2.0-OpenSSH_9.9 Ubuntu\r\n"} {
		c := dial(t, port)
		hello := make([]byte, 11)
		if _, err := io.ReadFull(c, hello); err != nil {
			t.Fatalf("the server's first words: %q %v", hello, err)
		}
		_, _ = io.WriteString(c, first)
		got := make([]byte, len(first))
		if _, err := io.ReadFull(c, got); err != nil || string(got) != first {
			t.Errorf("%q came back as %q, %v", first, got, err)
		}
	}
	half := dial(t, port) // a request that never gets whole ends with its sender
	_, _ = io.WriteString(half, "GET / HTTP/1.1\r\nHo")
	_ = half.CloseWrite()
	if got, err := io.ReadAll(half); err != nil || string(got) != "220 ready\r\nGET / HTTP/1.1\r\nHo" {
		t.Errorf("a half request: %q %v", got, err)
	}
}

// Which requests a browser may send here (D-525).
func TestWhatPasses(t *testing.T) {
	const page = "Sec-Fetch-Site: cross-site\nSec-Fetch-Mode: navigate\nSec-Fetch-Dest: document"
	for _, c := range []struct {
		method, fields string
		pass           bool
	}{
		{"GET", "Host: localhost:3000", true},
		{"GET", "host:LOCALHOST", true},
		{"GET", "Host: 127.0.0.1:3000", true},
		{"GET", "Host: [::1]:3000", true},
		{"GET", "Host: [::1]", true},
		{"GET", "Host: build-box.localhost:3000", true},
		{"GET", "", true}, // no browser leaves it out
		{"GET", "Host: evil.example:3000", false},
		{"GET", "Host: localhost.evil.example", false},
		{"GET", "Host: notlocalhost", false},
		{"GET", "Host: 127.0.0.1.evil.example", false},
		{"GET", "Host: 192.168.1.4:3000", false},
		{"GET", "Host: 0.0.0.0:3000", false},
		{"GET", "Host: localhost:3000\nHost: evil.example", false},
		{"POST", "Host: localhost:3000\nOrigin: http://localhost:3000", true},
		{"POST", "Host: localhost:3000\nOrigin: http://127.0.0.1:5173\nSec-Fetch-Site: cross-site", true}, // two names of one computer
		{"GET", "Host: localhost:3000\nOrigin: https://evil.example", false},
		{"GET", "Host: localhost:3000\nOrigin: http://localhost.evil.example", false},
		{"GET", "Host: localhost:3000\nOrigin: null", false},
		{"GET", "Host: localhost:3000\nUpgrade: websocket\nOrigin: https://evil.example", false}, // Chromium sends no Sec-Fetch-Site with it
		{"GET", "Host: localhost:3000\n" + page, true},                                           // a link opens the app
		{"POST", "Host: localhost:3000\n" + page, false},
		{"GET", "Host: localhost:3000\n" + strings.Replace(page, "document", "iframe", 1), false},
		{"GET", "Host: localhost:3000\n" + strings.Replace(page, "navigate", "no-cors", 1), false},
		{"GET", "Host: localhost:3000\nSec-Fetch-Site: cross-site", false},
		{"GET", "Host: localhost:3000\nSec-Fetch-Site: same-origin\nSec-Fetch-Mode: cors", true},
		{"GET", "Host: localhost:3000\nSec-Fetch-Site: same-site", true},
		{"GET", "Host: localhost:3000\nSec-Fetch-Site: none", true},
	} {
		raw := c.method + " / HTTP/1.1\r\n" + strings.ReplaceAll(c.fields, "\n", "\r\n") + "\r\n\r\n"
		head, end, http1 := request([]byte(raw))
		if !http1 || end == 0 {
			t.Fatalf("%q is no whole request", raw)
		}
		line, fields := parse(head)
		if text := refusal(line, fields, 3000); (text == "") != c.pass {
			t.Errorf("%s %q: %q, want it to pass: %v", c.method, c.fields, text, c.pass)
		}
	}
	for part, http1 := range map[string]bool{"": true, "GE": true, "GET ": true, "GET /a b": true, "PROPFIND /x HTTP/1.0\r": true, "GET /\x00": false,
		"\r\nGET / HTTP/1.1": false, "GET / HTTP/2.0\r\n": false, " GET / HTTP/1.1\r\n": false, "a:b": false} {
		if _, _, got := request([]byte(part)); got != http1 {
			t.Errorf("%q can become a request: %v, want %v", part, got, http1)
		}
	}
	head, end, _ := request([]byte("GET / HTTP/1.1\nHost: evil.example\n\nbody"))
	if line, fields := parse(head); end != 35 || refusal(line, fields, 3000) == "" {
		t.Errorf("line ends without CR hide the host, or the end of the head: %d", end)
	}
}

// While the free day is used up the laptop answers itself and asks nobody (stream.md §12.5).
func TestPaused(t *testing.T) {
	b, port := newBench(t, app), freePort(t)
	until := b.clock.Now().Add(90 * time.Minute)
	at := until.UnixMilli()
	b.Set(contract.ForwardsChangedMsg{Forwards: []contract.Forward{forwardTo(port, contract.ForwardOpen)}, PausedUntil: &at})
	b.settle()
	get := fmt.Sprintf("GET / HTTP/1.1\r\nHost: localhost:%d\r\n\r\n", port)
	want := fmt.Sprintf("Lunafold paused this port until %s: the rest of today's free Cloudflare requests is for sync.\n", until.Local().Format("15:04"))
	if code, text, h := request1(t, port, get); code != 503 || text != want || h.Get("Retry-After") != "5401" {
		t.Errorf("%d %q Retry-After %q", code, text, h.Get("Retry-After"))
	}
	if code, _, _ := request1(t, port, strings.Replace(get, "localhost", "evil.example", 1)); code != 403 {
		t.Errorf("a refused request in a pause: %d", code)
	}
	for _, first := range []string{"", "PING\r\n"} {
		c := dial(t, port)
		_, _ = io.WriteString(c, first)
		if got, _ := io.ReadAll(c); len(got) != 0 {
			t.Errorf("%q got %q", first, got)
		}
	}
	if n := b.tunnel.Connects(); n != 0 {
		t.Errorf("the machine was asked %d times", n)
	}
	b.clock.Advance(91 * time.Minute)
	if code, _, _ := request1(t, port, get); code != 200 {
		t.Errorf("after the pause: %d", code)
	}
}

// A forward that had no connection for forwardIdleCloseHours is deleted; one that is open counts as use.
func TestForgottenForwardsGo(t *testing.T) {
	b, port := newBench(t, echo), freePort(t)
	b.give(forwardTo(port, contract.ForwardOpen))
	deleted := func() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.deleted) }
	pass := func(span time.Duration) {
		for ; span > 0; span -= time.Hour {
			b.clock.Advance(time.Hour) // at least one check
			time.Sleep(time.Millisecond)
		}
	}
	c := dial(t, port)
	_, _ = c.Write([]byte("x"))
	if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	pass(30 * time.Hour)
	if deleted() != 0 {
		t.Fatal("deleted with a connection open")
	}
	_ = c.Close()
	b.eventually("the connection is over", func() bool {
		b.Forwards.mu.Lock()
		defer b.Forwards.mu.Unlock()
		return b.all["fwd_"+strconv.Itoa(port)].open == 0
	})
	pass(22 * time.Hour)
	if deleted() != 0 {
		t.Fatal("deleted early")
	}
	b.eventually("deleted", func() bool { b.clock.Advance(time.Hour); return deleted() > 0 })
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.deleted[0] != "fwd_"+strconv.Itoa(port) {
		t.Errorf("deleted %v", b.deleted)
	}
}

// Open answers when the laptop listens, with the port it got; at once while nothing listens on the machine; and at the
// latest after ackTimeoutMs.
func TestOpenAndClose(t *testing.T) {
	b, port, ctx := newBench(t, echo), freePort(t), context.Background()
	var list sync.Once
	b.create = func(req contract.CreateForwardRequest) (contract.Forward, error) {
		if req != (contract.CreateForwardRequest{Port: port}) {
			t.Errorf("request %+v", req)
		}
		go list.Do(func() { // the list comes a little later than the answer
			time.Sleep(20 * time.Millisecond)
			b.Set(contract.ForwardsChangedMsg{Forwards: []contract.Forward{forwardTo(port, contract.ForwardOpening)}})
		})
		return forwardTo(port, contract.ForwardOpening), nil
	}
	taken, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	f, err := b.Open(ctx, port)
	if err != nil || f.State != contract.ForwardOpen || f.LocalPort == nil || *f.LocalPort != port+1 {
		t.Fatalf("open %+v %v", f, err)
	}
	c := dial(t, port+1)
	_, _ = c.Write([]byte("x"))
	if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
		t.Fatalf("the port does not lead to the machine: %v", err)
	}
	heard := forwardTo(port, contract.ForwardOpen)
	heard.LocalPort = f.LocalPort
	b.give(heard)
	if f, err := b.Open(ctx, port); err != nil || *f.LocalPort != port+1 { // the one that exists
		t.Fatalf("open again %+v %v", f, err)
	}
	_ = taken.Close() // whose port it was makes room and asks again
	if f, err := b.Open(ctx, port); err != nil || *f.LocalPort != port || b.at(port) != port {
		t.Fatalf("open with its own port free %+v %v", f, err)
	}
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, syscall.ECONNRESET) {
		t.Errorf("a connection to the port from before: %v", err)
	}
	b.eventually("the router is told", func() bool { return slices.Contains(b.toldPorts(), port) })
	if err := b.Close(ctx, port+1); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("close a port that is not open: %v", err)
	}
	b.gone = contract.NewError(contract.CodeUnavailable, "offline")
	if err := b.Close(ctx, port); !contract.IsCode(err, contract.CodeUnavailable) || b.at(port) == 0 {
		t.Fatalf("close without the router: %v", err)
	}
	b.gone = contract.NewError(contract.CodeNotFound, "closed on the page meanwhile")
	if err := b.Close(ctx, port); err != nil || b.at(port) != 0 {
		t.Fatalf("close: %v, listens on %d", err, b.at(port))
	}

	b.create = func(contract.CreateForwardRequest) (contract.Forward, error) {
		return forwardTo(port, contract.ForwardWaiting), nil
	}
	if f, err := b.Open(ctx, port); err != nil || f.State != contract.ForwardWaiting || f.LocalPort != nil {
		t.Fatalf("nothing listens: %+v %v", f, err)
	}
	b.create = func(contract.CreateForwardRequest) (contract.Forward, error) {
		return contract.Forward{}, contract.NewError(contract.CodeMachineNotConfigured, "no machine")
	}
	if _, err := b.Open(ctx, port); !contract.IsCode(err, contract.CodeMachineNotConfigured) {
		t.Fatalf("the router's error: %v", err)
	}
	b.create = func(contract.CreateForwardRequest) (contract.Forward, error) {
		return forwardTo(port, contract.ForwardOpening), nil
	}
	late := make(chan error, 1)
	go func() {
		f, err := b.Open(ctx, port)
		if err == nil && f.State != contract.ForwardOpening {
			err = errors.New(string(f.State))
		}
		late <- err
	}()
	b.eventually("an answer after ackTimeoutMs", func() bool {
		b.clock.Advance(time.Second)
		return len(late) == 1
	})
	if err := <-late; err != nil {
		t.Fatal(err)
	}
}
