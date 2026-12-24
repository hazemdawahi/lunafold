package portprobe

import (
	"bufio"
	"context"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	answerMax    = 2 * time.Second
	greetingWait = 50 * time.Millisecond
	headMax      = 4 << 10
	triesMax     = 3
	wait         = 10 * time.Second
	systemFirst  = 32768
)

func config(dial func(context.Context, int) (net.Conn, error)) Config {
	return Config{Dial: dial, Answer: answerMax, Greeting: greetingWait, HeadMax: headMax, SystemFirst: systemFirst, Tries: triesMax, Wait: wait}
}

// ask asks the server at addr.
func ask(t *testing.T, addr string) Kind {
	t.Helper()
	_, port, _ := net.SplitHostPort(addr)
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return config(func(ctx context.Context, port int) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	}).Ask(t.Context(), n)
}

// serve runs a server that hands each connection to handle and closes it afterwards.
func serve(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var open sync.WaitGroup
	open.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			open.Go(func() {
				defer c.Close()
				handle(c)
			})
		}
	})
	t.Cleanup(func() { l.Close(); open.Wait() })
	return l.Addr().String()
}

// request reads a request to its end.
func request(c net.Conn) string {
	var all strings.Builder
	for r := bufio.NewReader(c); ; {
		line, err := r.ReadString('\n')
		all.WriteString(line)
		if err != nil || line == "\r\n" {
			return all.String()
		}
	}
}

func TestAskRawAnswers(t *testing.T) {
	const ok, page = "HTTP/1.1 200 OK\r\n", "Content-Type: text/html; charset=utf-8\r\n\r\n<p>"
	for name, c := range map[string]struct {
		answer string // HOST is what the request named
		want   Kind
	}{
		"page":                        {ok + page, Page},
		"HTTP/1.0 page":               {"HTTP/1.0 200 OK\n" + page, Page},
		"no reason phrase":            {"HTTP/1.1 200\r\n" + page, Page},
		"xhtml, small letters":        {ok + "content-type:application/xhtml+xml\r\n\r\n", Page},
		"big letters":                 {ok + "CONTENT-TYPE: Text/HTML\r\n\r\n", Page},
		"page that needs a login":     {"HTTP/1.1 401 Unauthorized\r\n" + page, Page},
		"page that is forbidden":      {"HTTP/1.1 403 Forbidden\r\n" + page, Page},
		"page after early hints":      {"HTTP/1.1 103 Early Hints\r\nLink: </a.css>\r\n\r\n" + ok + page, Page},
		"Express without a page":      {"HTTP/1.1 404 Not Found\r\nContent-Security-Policy: default-src 'none'\r\n" + page, Web},
		"HTTPS server asked in HTTP":  {"HTTP/1.1 400 Bad Request\r\nServer: nginx\r\n" + page, Web},
		"JSON":                        {ok + "Content-Type: application/json\r\n\r\n{}", Web},
		"JSON that names html":        {ok + "Content-Type: application/json; is=text/html\r\n\r\n{}", Web},
		"JSON behind a login":         {"HTTP/1.1 401 Unauthorized\r\nContent-Type: application/json\r\n\r\n{}", Web},
		"no type":                     {ok + "\r\nhello", Web},
		"no content":                  {"HTTP/1.1 204 No Content\r\n\r\n", Web},
		"JSON 404":                    {"HTTP/1.1 404 Not Found\r\nContent-Type: application/json\r\n\r\n{}", Web},
		"redirect without an address": {"HTTP/1.1 304 Not Modified\r\n" + page, Web},
		"redirect to a path":          {"HTTP/1.1 302 Found\r\nContent-Type: text/plain\r\nLocation: /login\r\n\r\n", Page},
		"redirect to itself in full":  {"HTTP/1.1 307 Temporary Redirect\r\nLocation: http://HOST/en\r\n\r\n", Page},
		"redirect to 127.0.0.1":       {"HTTP/1.1 301 Moved\r\nLocation: http://127.0.0.1:PORT/\r\n\r\n", Page},
		"redirect to 0.0.0.0":         {"HTTP/1.1 307 Temporary Redirect\r\nLocation: http://0.0.0.0:PORT/en\r\n\r\n", Page},
		"redirect to a name of its":   {"HTTP/1.1 302 Found\r\nLocation: http://Shop.localhost:PORT/\r\n\r\n", Page},
		"redirect to another host":    {"HTTP/1.1 302 Found\r\nContent-Type: text/html\r\nLocation: http://example.com:PORT/\r\n\r\n", Unknown},
		"redirect to a like name":     {"HTTP/1.1 302 Found\r\nLocation: http://notlocalhost:PORT/\r\n\r\n", Unknown},
		"redirect without a scheme":   {"HTTP/1.1 302 Found\r\nLocation: //example.com/\r\n\r\n", Unknown},
		"redirect to another port":    {"HTTP/1.1 302 Found\r\nLocation: http://localhost:1/\r\n\r\n", Unknown},
		"redirect to HTTPS":           {"HTTP/1.1 302 Found\r\nLocation: https://HOST/\r\n\r\n", Unknown},
		"error with a page":           {"HTTP/1.1 500 Internal Server Error\r\n" + page, Unknown},
		"cut in the head":             {ok + "Content-Ty", Unknown},
		"longer head than it reads":   {ok + "Link: " + strings.Repeat("a", headMax) + "\r\n" + page, Unknown},
		"page before a long head":     {ok + "Content-Type: text/html\r\nLink: " + strings.Repeat("a", headMax), Page},
		"Redis":                       {"-ERR wrong number of arguments for 'get' command\r\n", Other},
		"TLS alert":                   {"\x15\x03\x01\x00\x02\x02\x46", Other},
		"no number for a status":      {"HTTP/1.1 yes\r\n" + page, Other},
		"empty first line":            {"\r\n", Other},
		"hangs up":                    {"", Other},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			addr := serve(t, func(conn net.Conn) {
				_, host, _ := strings.Cut(request(conn), "\r\nHost: ")
				host, _, _ = strings.Cut(host, "\r\n")
				_, port, _ := net.SplitHostPort(host)
				io.WriteString(conn, strings.NewReplacer("HOST", host, "PORT", port).Replace(c.answer))
			})
			if got := ask(t, addr); got != c.want {
				t.Errorf("%s, want %s", got, c.want)
			}
		})
	}
}

func TestAskSendsOneRequest(t *testing.T) {
	got := make(chan string, 1)
	addr := serve(t, func(c net.Conn) {
		head := request(c)
		io.WriteString(c, "HTTP/1.1 302 Found\r\nLocation: /home\r\n\r\n")
		c.(*net.TCPConn).CloseWrite()
		rest, _ := io.ReadAll(c)
		got <- head + string(rest) // a second connection would block here, and the test with it
	})
	if kind := ask(t, addr); kind != Page {
		t.Errorf("%s, want a page", kind)
	}
	_, port, _ := net.SplitHostPort(addr)
	want := "GET / HTTP/1.1\r\nHost: localhost:" + port + "\r\nAccept: text/html\r\nUser-Agent: Lunafold\r\nConnection: close\r\n\r\n"
	if s := <-got; s != want {
		t.Errorf("sent %q, want %q", s, want)
	}
}

// A server that cannot send its page to the end logs an error, such as Python's with a trace.
func TestAskTakesTheWholePage(t *testing.T) {
	sent := make(chan error, 1)
	addr := serve(t, func(c net.Conn) {
		request(c)
		_, err := io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\n\r\n"+strings.Repeat("x", 9<<20))
		sent <- err
	})
	if kind := ask(t, addr); kind != Page {
		t.Errorf("%s, want a page", kind)
	}
	if err := <-sent; err != nil {
		t.Errorf("the server could not send its page: %v", err)
	}
}

func TestAskSaysNothingToAProgramThatSpeaksFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := make(chan string, 1)
		kind := config(pipe(func(c net.Conn) {
			time.Sleep(greetingWait / 2)
			io.WriteString(c, "J")
			all, _ := io.ReadAll(c)
			got <- string(all)
		})).Ask(t.Context(), 3000)
		if s := <-got; kind != Other || s != "" {
			t.Errorf("%s, want other; sent %q", kind, s)
		}
	})
}

func TestAskASlowFirstBuild(t *testing.T) {
	t.Parallel()
	built := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-built
		io.WriteString(w, "<!doctype html>")
	}))
	defer s.Close()
	addr := s.Listener.Addr().String()
	if got := ask(t, addr); got != Unknown {
		t.Errorf("%s while it builds, want unknown", got)
	}
	close(built)
	if got := ask(t, addr); got != Page {
		t.Errorf("%s once it is built, want page", got)
	}
}

func TestAskRealServers(t *testing.T) {
	files := httptest.NewServer(http.FileServer(http.Dir(t.TempDir())))
	t.Cleanup(files.Close)
	secure := httptest.NewUnstartedServer(http.NotFoundHandler())
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.StartTLS()
	t.Cleanup(secure.Close)
	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gone.Close()
	for name, c := range map[string]struct {
		addr string
		want Kind
	}{
		"Go files":       {files.Listener.Addr().String(), Page},
		"Go TLS":         {secure.Listener.Addr().String(), Web}, // it says 400 in plain HTTP
		"nobody listens": {gone.Addr().String(), Unknown},
		"never answers":  {serve(t, func(c net.Conn) { io.Copy(io.Discard, c) }), Unknown},
		"closes at once": {serve(t, func(net.Conn) {}), Other},
		"speaks first":   {serve(t, func(c net.Conn) { io.WriteString(c, "220 mail ESMTP\r\n"); io.Copy(io.Discard, c) }), Other},
		"floods":         {serve(t, func(c net.Conn) { request(c); flood(c, "", "x") }), Other},
		"floods at once": {serve(t, func(c net.Conn) { flood(c, "", "x") }), Other},
		"endless head":   {serve(t, func(c net.Conn) { request(c); flood(c, "HTTP/1.1 200 OK\r\n", "A: b\r\n") }), Unknown},
		"endless page": {serve(t, func(c net.Conn) {
			request(c)
			flood(c, "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\n\r\n", "<p>")
		}), Page},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := ask(t, c.addr); got != c.want {
				t.Errorf("%s, want %s", got, c.want)
			}
		})
	}
}

// flood sends without end, until the other side is gone.
func flood(c net.Conn, head, part string) {
	io.WriteString(c, head)
	for part = strings.Repeat(part, 10000); ; {
		if _, err := io.WriteString(c, part); err != nil {
			return
		}
	}
}

func TestAskNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	for name, c := range map[string]struct {
		handler string
		want    Kind
	}{
		"page":       {`(q, a) => a.writeHead(200, {'Content-Type': 'text/html'}).end('<p>')`, Page},
		"API":        {`(q, a) => a.writeHead(200, {'Content-Type': 'application/json'}).end('{}')`, Web},
		"redirect":   {`(q, a) => a.writeHead(302, {Location: 'http://' + q.headers.host + '/app'}).end()`, Page},
		"hints":      {`(q, a) => a.writeEarlyHints({link: '</a.css>; rel=preload'}, () => a.setHeader('Content-Type', 'text/html').end())`, Page},
		"wants HTML": {`(q, a) => a.setHeader('Content-Type', q.headers.accept === 'text/html' ? 'text/html' : 'text/plain').end()`, Page},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.CommandContext(t.Context(), node, "-e", `const s = require('http').createServer(`+c.handler+`)
				s.listen(0, '127.0.0.1', () => console.log(s.address().port))`)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { cmd.Process.Kill(); cmd.Wait() }()
			port, err := bufio.NewReader(out).ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if got := ask(t, "127.0.0.1:"+strings.TrimSpace(port)); got != c.want {
				t.Errorf("%s, want %s", got, c.want)
			}
		})
	}
}

// pipe is a dial to a server in this bubble of fake time.
func pipe(handle func(net.Conn)) func(context.Context, int) (net.Conn, error) {
	return func(context.Context, int) (net.Conn, error) {
		near, far := net.Pipe()
		go func() { defer far.Close(); handle(far) }()
		return near, nil
	}
}

func TestAskEndsInTime(t *testing.T) {
	silent := func(c net.Conn) { io.Copy(io.Discard, c) }
	for name, c := range map[string]struct {
		dial  func(context.Context, int) (net.Conn, error)
		leave time.Duration // when the caller leaves
		took  time.Duration
		want  Kind
	}{
		"silent":            {pipe(silent), time.Hour, answerMax, Unknown},
		"reads nothing":     {pipe(func(net.Conn) { time.Sleep(time.Minute) }), time.Hour, answerMax, Unknown},
		"drips a head":      {pipe(func(c net.Conn) { request(c); drip(c, "HTTP/1.1 200 OK\r\nA: b") }), time.Hour, answerMax, Unknown},
		"drips a page":      {pipe(func(c net.Conn) { request(c); io.WriteString(c, page); drip(c, strings.Repeat("x", 99)) }), time.Hour, answerMax, Page},
		"no connection":     {func(ctx context.Context, _ int) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }, time.Hour, answerMax, Unknown},
		"left while asking": {pipe(silent), answerMax / 2, answerMax / 2, Unknown},
		"left at the start": {pipe(silent), greetingWait / 2, greetingWait / 2, Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), c.leave)
				defer cancel()
				start := time.Now()
				got := config(c.dial).Ask(ctx, 3000)
				if took := time.Since(start); got != c.want || took != c.took {
					t.Errorf("%s after %s, want %s after %s", got, took, c.want, c.took)
				}
				time.Sleep(time.Minute) // fake time stands still once this function ends, and the servers with it
			})
		})
	}
}

// drip sends a byte each 200 ms.
func drip(c net.Conn, s string) {
	for i := range s {
		time.Sleep(200 * time.Millisecond)
		if _, err := io.WriteString(c, s[i:i+1]); err != nil {
			return
		}
	}
}

func TestSkip(t *testing.T) {
	for _, c := range []struct {
		program string
		port    int
		want    bool
	}{
		{"node", 3000, false}, {"node", 5173, false}, {"python3.13", 8000, false}, {"java", 8080, false},
		{"beam.smp", 4000, false}, {"", 8080, false}, {"nginx", 80, false}, {"node", 32767, false},
		{"node", 32768, true}, {"node", 65535, true}, {"node", 9229, true}, {"java", 5005, true}, {"python3", 5678, true},
		{"", 22, true}, {"master", 25, true}, {"mailpit", 1025, true}, {"nginx", 443, true}, {"", 1023, true},
		{"", 5432, true}, {"postgres", 15432, true}, {"", 3306, true}, {"mysqld", 3000, true}, {"mariadbd", 3307, true},
		{"", 6379, true}, {"redis-server", 7000, true}, {"valkey-server", 7000, true}, {"", 27017, true}, {"mongod", 3000, true},
		{"redis-check-rdb", 6390, true}, {"valkey-check-rdb", 6390, true},
		{"", 11211, true}, {"memcached", 3000, true}, {"beam.smp", 5672, true}, {"beam.smp", 15672, false}, {"java", 9092, true},
		{"java", 9200, true}, {"java", 9300, true}, {"", 9000, true}, {"clickhouse", 19000, true}, {"", 2379, true},
		{"etcd", 3000, true}, {"sshd", 2222, true}, {"dlv", 40, true}, {"dlv", 4040, true},
		{"ssh", 15432, true}, {"kubectl", 7379, true}, {"cloud-sql-proxy", 15432, true}, {"socat1", 8080, true}, {"nc.openbsd", 7777, true},
	} {
		if got := Skip(c.program, c.port, systemFirst); got != c.want {
			t.Errorf("Skip(%q, %d) = %v", c.program, c.port, got)
		}
	}
}

const (
	page = "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\n\r\n"
	api  = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n"
	scan = 3 * time.Second // from one Look to the next
)

// world is the programs of a machine in fake time.
type world struct {
	mu      sync.Mutex
	asked   map[int]int // connections to a port
	open    int
	changes int
	answer  func(port, time int) (string, time.Duration)
	*testing.T
}

func newWorld(t *testing.T, answer func(port, time int) (string, time.Duration)) (*world, *Book) {
	w := &world{T: t, asked: map[int]int{}, answer: answer}
	cfg := config(w.dial)
	cfg.Changed = func() { w.mu.Lock(); w.changes++; w.mu.Unlock() }
	return w, NewBook(cfg)
}

// says is a world in which each port gives its answer at once, and one without an answer never does.
func says(t *testing.T, answers map[int]string) (*world, *Book) {
	return newWorld(t, func(port, _ int) (string, time.Duration) {
		if answers[port] == "" {
			return "", time.Hour
		}
		return answers[port], 0
	})
}

func (w *world) dial(ctx context.Context, port int) (net.Conn, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked[port]++
	w.open++
	answer, after := w.answer(port, w.asked[port])
	conn, err := pipe(func(c net.Conn) {
		request(c)
		c.SetReadDeadline(time.Now().Add(after)) // or until the Book hangs up
		io.Copy(io.Discard, c)
		io.WriteString(c, answer)
	})(ctx, port)
	return &counted{Conn: conn, w: w}, err
}

type counted struct {
	net.Conn
	w    *world
	once sync.Once
}

func (c *counted) Close() error {
	c.once.Do(func() { c.w.mu.Lock(); c.w.open--; c.w.mu.Unlock() })
	return c.Conn.Close()
}

// look has the Book look again and again, as the scans do, for so long.
func (w *world) look(b *Book, long time.Duration, now ...Listener) {
	w.Helper()
	for end := time.Now().Add(long); time.Now().Before(end); {
		start := time.Now()
		b.Look(w.Context(), slices.Clone(now))
		if time.Since(start) != 0 {
			w.Error("Look waited")
		}
		time.Sleep(min(scan, time.Until(end)))
		synctest.Wait()
	}
}

func (w *world) want(b *Book, port int, kind Kind, asked int) {
	w.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if got := b.Kind(port); got != kind || w.asked[port] != asked {
		w.Errorf("port %d: %s after %d questions, want %s after %d", port, got, w.asked[port], kind, asked)
	}
}

func node(port int) Listener { return Listener{port, "node", "shop"} }

func TestBookAsksOnlyWhereATapHasAChoice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, b := says(t, map[int]string{3000: page, 3001: page, 8000: page, 8080: page, 9000: page})
		w.look(b, time.Minute,
			node(3000), Listener{5432, "postgres", "shop"}, Listener{9229, "node", "shop"}, node(40000), // the only one that could be a page
			Listener{3001, "node", "blog"},
			Listener{8000, "python3", ""}, Listener{8080, "python3", ""}) // in no project
		for _, port := range []int{3000, 3001, 8000, 8080} {
			w.want(b, port, Unknown, 0)
		}
		for _, port := range []int{5432, 9229, 40000} {
			w.want(b, port, Other, 0)
		}
		w.want(b, 4711, Unknown, 0)
		if w.changes != 0 {
			t.Errorf("%d changes", w.changes)
		}
	})
}

func TestBookAsksTheLowestFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, b := says(t, map[int]string{3000: "hello\r\n", 3001: api, 5173: page, 8080: page})
		// Another project's question holds up nobody.
		other := []Listener{{4000, "node", "blog"}, {4001, "node", "blog"}}
		all := append([]Listener{node(8080), node(5173), node(3001), node(3000)}, other...)
		w.look(b, scan, all...)
		w.want(b, 3000, Other, 1)
		w.want(b, 3001, Unknown, 0)
		w.want(b, 4000, Unknown, 1)
		w.look(b, time.Minute, all...)
		w.want(b, 3000, Other, 1)
		w.want(b, 3001, Web, 1)
		w.want(b, 5173, Page, 1)
		w.want(b, 8080, Unknown, 0) // the tap has its page
		if w.changes != 3 {
			t.Errorf("%d changes, want 3", w.changes)
		}
	})
}

func TestBookDoesNotAskTheLastOneLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, b := says(t, map[int]string{3001: api, 8080: api})
		login := Listener{8080, "python3.13", "shop"} // it would take our request for its answer, and end
		w.look(b, time.Minute, node(3001), login)
		w.want(b, 3001, Web, 1)
		w.want(b, 8080, Unknown, 0)
		w.look(b, time.Minute, node(3001))
		w.look(b, time.Minute, node(3001), login) // the next try
		w.want(b, 8080, Unknown, 0)
	})
}

func TestBookAsksAgainWhenNothingIsClear(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, b := newWorld(t, func(port, time int) (string, time.Duration) {
			if port == 3000 && time == 1 || port == 4000 {
				return page, 1 << 40 // it still builds its first page, and the other one never gets there
			}
			return page, 0
		})
		slow, never := []Listener{node(3000), node(5555)}, []Listener{{4000, "node", "blog"}, {6006, "node", "blog"}}
		all := append(slow, never...)
		w.look(b, wait, all...)
		w.want(b, 3000, Unknown, 1)
		w.want(b, 5555, Unknown, 0) // or a tap in this minute would open it
		w.look(b, wait, all...)
		w.want(b, 3000, Page, 2)
		w.want(b, 5555, Unknown, 0)
		w.want(b, 4000, Unknown, 2)
		w.look(b, time.Minute, all...)
		w.want(b, 3000, Page, 2)
		w.want(b, 4000, Unknown, triesMax)
		w.want(b, 6006, Page, 1)
	})
}

func TestBookKeepsAnswersOverARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, b := says(t, map[int]string{3001: api, 5173: page, 6006: page})
		w.look(b, time.Minute, node(3001), node(5173), node(6006))
		w.look(b, time.Minute, node(3001), node(5173), node(6006), node(8080)) // one more came
		w.want(b, 3001, Web, 1)
		w.want(b, 5173, Page, 1)
		w.want(b, 6006, Unknown, 0)
		w.want(b, 8080, Unknown, 0)
		w.look(b, scan)
		w.want(b, 5173, Unknown, 1) // all are gone
		if len(b.projects) != 0 {
			t.Errorf("%d projects are remembered", len(b.projects))
		}
	})
}

func TestBookAsksAnewWhenAPortGoes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		now := map[int]string{3000: api, 5173: page, 6006: page}
		w, b := newWorld(t, func(port, _ int) (string, time.Duration) { mu.Lock(); defer mu.Unlock(); return now[port], time.Second })
		w.look(b, time.Minute, node(3000), node(5173), node(6006))
		w.want(b, 3000, Web, 1)
		w.want(b, 5173, Page, 1)
		mu.Lock()
		now[3000], now[4000] = page, api // the app is on 3000 from now on, its API on 4000
		mu.Unlock()
		w.look(b, time.Second/2, node(3000), node(4000), node(6006))
		w.want(b, 3000, Web, 2) // until it answered
		w.look(b, time.Minute, node(3000), node(4000), node(6006))
		w.want(b, 3000, Page, 2)
		w.want(b, 4000, Unknown, 0)
		w.look(b, time.Minute, Listener{3000, "python3.13", "shop"}, node(4000), node(6006)) // another program on the port
		w.want(b, 3000, Page, 3)
	})
}

// The names come from a helper, together with the folder: until then a port is in no project.
func TestBookWaitsForAName(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, b := says(t, map[int]string{3000: page, 15432: page, 16000: page})
		w.look(b, time.Minute, Listener{Port: 3000}, Listener{Port: 15432}, Listener{Port: 16000})
		w.look(b, time.Minute, node(3000), Listener{15432, "postgres", "shop"}, node(16000))
		w.want(b, 3000, Page, 1)
		w.want(b, 15432, Other, 0)
		w.want(b, 16000, Unknown, 0)
	})
}

// tap is the port that a tap opens (router/web/src/ui/sessions/ports.ts, pageOf).
func tap(b *Book, ports []int) int {
	for _, kind := range []Kind{Page, Unknown} {
		for _, port := range ports {
			if b.Kind(port) == kind {
				return port
			}
		}
	}
	return ports[0]
}

func TestBookFindsTheLowestPageOfEachProject(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	synctest.Test(t, func(t *testing.T) {
		answers := map[int]string{}
		w, b := says(t, answers)
		projects := map[string][]int{}
		var all []Listener
		for port := 3400; port < 3400+300; port++ { // none of these is skipped
			name := strconv.Itoa(r.IntN(100))
			projects[name] = append(projects[name], port)
			all = append(all, Listener{port, "node", name})
			answers[port] = []string{page, api, "hello\r\n", ""}[r.IntN(4)]
		}
		r.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		w.look(b, 10*time.Minute, all...)
		for name, ports := range projects {
			lowest := slices.IndexFunc(ports, func(port int) bool { return answers[port] == page })
			if lowest >= 0 && tap(b, ports) != ports[lowest] {
				t.Errorf("project %s: a tap opens %d, and not %d", name, tap(b, ports), ports[lowest])
			}
			for i, port := range ports {
				if n := w.asked[port]; n > triesMax || n > 1 && answers[port] != "" || n > 0 && (len(ports) == 1 || lowest >= 0 && i > lowest) {
					t.Errorf("project %s: port %d was asked %d times", name, port, n)
				}
			}
		}
		if w.open != 0 {
			t.Errorf("%d connections are left", w.open)
		}
	})
}

func TestBookEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, b := newWorld(t, func(int, int) (string, time.Duration) { return page, time.Hour })
		ctx, cancel := context.WithCancel(t.Context())
		b.Look(ctx, []Listener{node(3000), node(3001)})
		time.Sleep(time.Second)
		cancel()
		synctest.Wait()
		if len(w.asked) != 1 || w.open != 0 {
			t.Errorf("asked %d, %d still open", len(w.asked), w.open)
		}
	})
}
