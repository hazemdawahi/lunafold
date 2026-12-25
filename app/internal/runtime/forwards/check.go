package forwards

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// checked is a connection of a program of this computer whose requests are checked before the machine gets them
// (stream.md §12.4). From the line on that begins an HTTP/1 request its head is held until it is whole, however long that
// takes. Its body passes, and the next head is held again: a browser sends the form that a page of another site posts
// through a connection that the app's own page opened. It embeds the interface: io.Copy would use the WriteTo of a
// *net.TCPConn and check nothing.
type checked struct {
	contract.PortConn
	tcp  *net.TCPConn
	port int          // where this computer listens, for the answers
	web  *atomic.Bool // the port's program answered a request as a web server does

	buf    []byte      // what came and did not go on, and of a first line also what did
	given  int         // how many of them did
	judged int         // how many of them were looked at
	free   int64       // how many of the next bytes pass, all: the rest of the connection
	http   atomic.Bool // a request passed
}

const all = math.MaxInt64

func newChecked(c *net.TCPConn, port int, web *atomic.Bool) *checked {
	return &checked{PortConn: c, tcp: c, port: port, web: web}
}

var errRefused = errors.New("refused")

// Read gives what passed the check, or fails and has answered the program itself.
func (c *checked) Read(p []byte) (int, error) {
	for c.free == 0 {
		if n := copy(p, c.buf[c.given:]); n > 0 && !c.asks() {
			c.given += n
			return n, nil
		}
		if err := c.more(); err != nil {
			return 0, err
		}
	}
	p = p[:min(int64(len(p)), c.free)]
	n, err := copy(p, c.buf), error(nil)
	if c.buf = c.buf[n:]; n == 0 {
		n, err = c.PortConn.Read(p)
	}
	if c.free != all {
		c.free -= int64(n)
	}
	return n, err
}

// Write is what the machine's program says. One that answers a request like this never speaks first (first).
func (c *checked) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("HTTP/1.")) && c.http.Load() {
		c.web.Store(true)
	}
	return c.PortConn.Write(p)
}

// asks tells whether the bytes so far are held. Of a first request that is what comes from the end of its first line on: no
// server answers half a request line, and some protocols begin with a few words and then wait for the machine's answer.
func (c *checked) asks() bool { return c.http.Load() || bytes.IndexByte(c.buf, '\n') >= 0 }

// first judges the first bytes if they come within forwardFirstBytesWaitMs: a quiet program may wait for the machine's to
// speak. A web server never does, and browsers open connections that they may not use, so there it waits for them. Once a
// request began it waits for the whole head.
func (c *checked) first() error {
	if !c.web.Load() {
		_ = c.SetReadDeadline(time.Now().Add(ms(contract.ForwardFirstBytesWaitMs)))
	}
	for c.free == 0 {
		err := c.more()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			break
		}
		if err != nil {
			return err
		}
		if c.asks() {
			_ = c.SetReadDeadline(time.Time{})
		}
	}
	return c.SetReadDeadline(time.Time{})
}

// more reads on, unless this request came with the one before it, and judges what is here.
func (c *checked) more() error {
	if len(c.buf) == c.judged {
		piece := make([]byte, 4<<10)
		n, err := c.PortConn.Read(piece)
		c.buf = append(c.buf, piece[:n]...)
		if err == io.EOF && len(c.buf) > c.given {
			c.pass(all) // no whole request will come
			return nil
		}
		if err != nil {
			return err
		}
	}
	c.judged = len(c.buf)
	head, end, http1 := request(c.buf)
	switch {
	case !http1:
		c.pass(all)
	case end > 0:
		line, fields := parse(head)
		if text := refusal(line, fields, c.port); text != "" {
			c.answer(http.StatusForbidden, text)
			return errRefused
		}
		c.http.Store(true)
		if n := body(fields); n == all {
			c.pass(all)
		} else {
			c.pass(int64(end) + n)
		}
	case len(c.buf) >= contract.ForwardRequestHeadMaxBytes:
		c.answer(http.StatusRequestHeaderFieldsTooLarge, "The head of this request is too long.")
		return errRefused
	}
	return nil
}

// pass lets the next n bytes go on, counted from the first one of buf.
func (c *checked) pass(n int64) {
	if n != all {
		n -= int64(c.given)
	}
	c.buf, c.given, c.judged, c.free = c.buf[c.given:], 0, 0, n
}

// answer is Lunafold's own answer to a request, one line of text, and ends the connection. It reads on for a moment
// before it closes: closed with unread bytes the connection would be reset, and the text lost.
func (c *checked) answer(status int, text string, header ...string) {
	_, _ = fmt.Fprintf(c.tcp, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n%s\r\n%s\n",
		status, http.StatusText(status), len(text)+1, strings.Join(header, ""), text)
	_ = c.tcp.CloseWrite()
	_ = c.tcp.SetReadDeadline(time.Now().Add(ms(contract.ForwardAnswerLingerMs)))
	_, _ = io.Copy(io.Discard, c.tcp)
	_ = c.tcp.Close()
}

// A request line (RFC 9112 §3), and what can become one.
var (
	requestLine = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+ [^\\x00-\\x1f\\x7f]* HTTP/1\\.[0-9]\\r?$")
	requestPart = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]*( [^\\x00-\\x1f\\x7f]*\\r?)?$")
)

// request tells whether b can be the start of an HTTP/1 request. Once its head is whole it returns that, and where the
// empty line after it ends.
func request(b []byte) (head []byte, end int, http1 bool) {
	line, _, whole := bytes.Cut(b, []byte("\n"))
	if !whole {
		return nil, 0, requestPart.Match(b)
	}
	if !requestLine.Match(line) {
		return nil, 0, false
	}
	for i := len(line); i < len(b); i++ {
		if rest := b[i:]; bytes.HasPrefix(rest, []byte("\n\r\n")) {
			return b[:i], i + 3, true
		} else if bytes.HasPrefix(rest, []byte("\n\n")) {
			return b[:i], i + 2, true
		}
	}
	return nil, 0, true
}

// parse splits a head into its request line and its fields, by their names in small letters.
func parse(head []byte) (line string, fields map[string][]string) {
	line, rest, _ := strings.Cut(string(head), "\n")
	fields = map[string][]string{}
	for l := range strings.SplitSeq(rest, "\n") {
		name, value, _ := strings.Cut(l, ":")
		name = strings.ToLower(strings.TrimSpace(name))
		fields[name] = append(fields[name], strings.TrimSpace(value))
	}
	return line, fields
}

// body is how many bytes of the same request follow its head. all: the rest of the connection belongs to it, because it
// comes in chunks or asks for another protocol than WebSocket, which no browser's request does. A WebSocket needs no rule
// of its own: its first byte begins no request.
func body(fields map[string][]string) int64 {
	if up := fields["upgrade"]; len(fields["transfer-encoding"]) > 0 || len(up) > 0 && !strings.EqualFold(up[0], "websocket") {
		return all
	}
	length := fields["content-length"]
	if len(length) == 0 {
		return 0
	}
	n, err := strconv.ParseUint(length[0], 10, 62)
	if err != nil {
		return all
	}
	return int64(n)
}

// refusal says why the request with this head may not reach the app: it came to another name than this computer's own, so
// a page elsewhere pointed its name here, or a page of another site sent it. A link may open the app. "": it may pass.
func refusal(line string, fields map[string][]string, port int) string {
	for _, host := range fields["host"] {
		if host != "" && !local(host) {
			return fmt.Sprintf("Lunafold opens this app at http://localhost:%d only.", port)
		}
	}
	const elsewhere = "Lunafold lets no other website use this app."
	for _, origin := range fields["origin"] {
		if u, err := url.Parse(origin); err != nil || !local(u.Host) {
			return elsewhere
		}
	}
	is := func(name, value string) bool { v := fields[name]; return len(v) > 0 && v[0] == value }
	link := strings.HasPrefix(line, "GET ") && is("sec-fetch-mode", "navigate") && is("sec-fetch-dest", "document")
	if len(fields["origin"]) == 0 && is("sec-fetch-site", "cross-site") && !link {
		return elsewhere
	}
	return ""
}

// local tells whether host, with or without a port, names this computer and nothing else.
func local(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "127.0.0.1" || host == "::1"
}

func ms(v int64) time.Duration { return time.Duration(v) * time.Millisecond }
