// Package portprobe finds out which port of a project serves its web page (D-856). Nothing calls it yet, but
// `lunafold ports` takes Skip.
package portprobe

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kind is what a port answered.
type Kind int

const (
	// Unknown is no clear answer: not asked, none in time, a server error, a redirect to another address.
	Unknown Kind = iota
	// Other does not speak HTTP, or is never asked.
	Other
	// Web speaks HTTP and has no page at /: an API.
	Web
	// Page is a web page that a browser can open.
	Page
)

func (k Kind) String() string { return [...]string{"unknown", "other", "web", "page"}[k] }

// Config says how to ask. What stands after HeadMax is for a Book.
type Config struct {
	// Dial connects to the program that listens on a port of this machine.
	Dial        func(ctx context.Context, port int) (net.Conn, error)
	Answer      time.Duration // one question, with its connection
	Greeting    time.Duration // a program that speaks first has done so by then
	HeadMax     int64         // bytes read of an answer's head
	SystemFirst int           // from here on the system gives ports to programs that ask for any
	Tries       int           // questions to a program that gives no clear answer
	Wait        time.Duration // the least time between two of them
	Changed     func()        // the Kind of a port became known; nil: nobody listens
}

// Ask asks the program on port once for its page at /, and is back after Answer at the latest if Dial heeds its context.
func (c Config) Ask(ctx context.Context, port int) Kind {
	ctx, cancel := context.WithTimeout(ctx, c.Answer)
	defer cancel()
	conn, err := c.Dial(ctx, port)
	if err != nil {
		return Unknown
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	r := bufio.NewReader(io.LimitReader(conn, c.HeadMax))
	conn.SetReadDeadline(time.Now().Add(c.Greeting))
	_, err = r.Peek(1)
	if ctx.Err() != nil {
		return Unknown
	}
	if e, ok := err.(net.Error); !ok || !e.Timeout() {
		return Other // it spoke first, or hung up
	}
	conn.SetReadDeadline(time.Time{})

	host := "localhost:" + strconv.Itoa(port)
	// An error of this write shows in the read. What came before it still counts.
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: "+host+"\r\nAccept: text/html\r\nUser-Agent: Lunafold\r\nConnection: close\r\n\r\n")
	kind := answer(ctx, r, host)
	io.Copy(io.Discard, conn) // a server that is hung up on in the middle of its page logs an error
	return kind
}

// answer reads the head of the answer as far as it needs it.
func answer(ctx context.Context, r *bufio.Reader, host string) Kind {
	for {
		line, err := r.ReadString('\n')
		version, rest, _ := strings.Cut(line, " ")
		status, _ := strconv.Atoi(rest[:min(3, len(rest))])
		switch {
		case line == "" && ctx.Err() != nil:
			return Unknown
		case !strings.HasPrefix(version, "HTTP/1.") || err == nil && status < 100:
			return Other
		case err != nil || status >= 500:
			return Unknown
		}
		for {
			if line, err = r.ReadString('\n'); err != nil {
				return Unknown // the head is longer than HeadMax, or not whole
			}
			name, value, _ := strings.Cut(strings.TrimSpace(line), ":")
			value = strings.TrimSpace(value)
			redirect := status >= 300 && status < 400
			if name == "" {
				break
			}
			if redirect && strings.EqualFold(name, "Location") {
				if own(value, host) {
					return Page
				}
				return Unknown
			}
			if status >= 200 && !redirect && strings.EqualFold(name, "Content-Type") {
				// 401 and 403: a page behind a login. An API says 404 in HTML too, such as Express.
				if html(value) && (status < 300 || status == 401 || status == 403) {
					return Page
				}
				return Web
			}
		}
		if status >= 200 {
			return Web
		}
		// 1xx comes ahead of the answer itself.
	}
}

func html(contentType string) bool {
	kind, _, _ := strings.Cut(contentType, ";")
	kind = strings.ToLower(strings.TrimSpace(kind))
	return kind == "text/html" || kind == "application/xhtml+xml"
}

// own reports whether a redirect stays with the program on host, "localhost:<port>".
func own(location, host string) bool {
	to, err := (&url.URL{Scheme: "http", Host: host, Path: "/"}).Parse(location)
	if err != nil || to.Scheme != "http" {
		return false
	}
	port := to.Port()
	if port == "" {
		port = "80"
	}
	name := strings.ToLower(to.Hostname())
	ip := net.ParseIP(name)
	return "localhost:"+port == host && (name == "localhost" || strings.HasSuffix(name, ".localhost") || ip.IsLoopback() || ip.IsUnspecified())
}

// Skip reports whether a program is never asked: it is a database, a queue, a debugger or a tunnel to who knows what, or its
// port is the usual one of such a program, or the system gave the port out by itself. It would log an error or raise an
// alarm, and MySQL locks out a host after many bad starts.
func Skip(program string, port, systemFirst int) bool {
	return port < 1024 && port != 80 || port >= systemFirst || slices.Contains(skipPorts, port) || slices.Contains(skipPrograms, program)
}

var skipPorts = []int{
	1025, 2525, // SMTP on a developer's machine; the real ones are below 1024, like SSH
	1433, 1521, // SQL Server, Oracle
	2049,       // NFS
	2181,       // ZooKeeper
	2345,       // Delve
	2375, 2376, // Docker
	2379, 2380, // etcd
	3306, 33060, // MySQL, MariaDB
	4369, 5671, 5672, 25672, // RabbitMQ; 15672 is its page
	5005,             // Java's debugger
	5432, 5433, 6432, // Postgres, PgBouncer
	5678,                     // debugpy
	6000,                     // X11
	6379, 6380, 16379, 26379, // Redis, Valkey
	9000,       // ClickHouse, native
	9042,       // Cassandra
	9092, 9093, // Kafka
	9200, 9300, // Elasticsearch, OpenSearch
	9222, 9229, // a browser's and Node's debugger
	11211,               // Memcached
	27017, 27018, 27019, // MongoDB
}

// skipPrograms are names of program files, not of links: Debian's redis-server is redis-check-rdb, valkey-server is
// valkey-check-rdb and socat is socat1. Kafka and Elasticsearch are not here: theirs is java, as of many a web app.
var skipPrograms = []string{
	"postgres", "pgbouncer", "mysqld", "mariadbd", "redis-server", "redis-check-rdb", "redis-sentinel", "valkey-server",
	"valkey-check-rdb", "valkey-sentinel", "mongod", "mongos", "memcached", "epmd", "etcd", "clickhouse", "clickhouse-server",
	"sshd", "sshd-session", "dlv",
	"ssh", "kubectl", "cloud-sql-proxy", "cloud_sql_proxy", "socat", "socat1", "nc", "nc.openbsd", "nc.traditional", "ncat",
}

// Listener is a program that listens on a port of this machine, one for each port.
type Listener struct {
	Port    int
	Program string // the name of its file, "" when it has none that can be shown
	// Project names the project that the program runs in: one tap chooses among the ports of a project. "": it is in none,
	// or nobody knows yet.
	Project string
}

// Book knows the Kind of each port. It asks only where a tap has a choice: in a project with two or more ports that could be
// its page. There it asks one after the other, the lowest first, until one is a page or only one is left. For a question is a
// line in the program's log, and a program that waits for one request, such as a login, is done after ours.
type Book struct {
	cfg Config

	mu       sync.Mutex
	projects map[string]*project
}

type project struct {
	ports []*entry // the lowest first
	busy  bool     // one of them is asked now
}

type entry struct {
	Listener
	kind  Kind
	sure  bool // it needs no question. Else kind is what it was before a port of the project went, or Unknown
	asked int
	next  time.Time // not asked before
}

// NewBook returns an empty Book.
func NewBook(cfg Config) *Book { return &Book{cfg: cfg} }

// Look takes all that listens now, forgets the rest, and has what is due asked in the background, until ctx ends. What is
// due later is asked by a later Look. It never blocks.
func (b *Book) Look(ctx context.Context, now []Listener) {
	b.mu.Lock()
	defer b.mu.Unlock()
	lists := map[string][]Listener{}
	for _, l := range now {
		lists[l.Project] = append(lists[l.Project], l)
	}
	projects := make(map[string]*project, len(lists))
	for name, list := range lists {
		p := b.projects[name]
		if p == nil {
			p = &project{}
		}
		projects[name] = p
		b.update(p, list)
		if e := p.due(b.cfg.Tries); e != nil && name != "" {
			p.busy = true
			go b.ask(ctx, p, e)
		}
	}
	b.projects = projects
}

// update brings a project up to what listens now. A program that started anew on its port is the same one: a dev server does
// so at each change.
func (b *Book) update(p *project, now []Listener) {
	slices.SortFunc(now, func(a, b Listener) int { return a.Port - b.Port })
	was, kept := p.ports, 0
	p.ports = make([]*entry, len(now))
	for i, l := range now {
		if j := slices.IndexFunc(was, func(e *entry) bool { return e.Listener == l }); j >= 0 {
			p.ports[i] = was[j]
			kept++
		} else {
			p.ports[i] = &entry{Listener: l}
		}
	}
	for _, e := range p.ports {
		if kept < len(was) { // one is gone: another may do its work now, on a port that did something else
			e.sure, e.asked = false, 0
		}
		if Skip(e.Program, e.Port, b.cfg.SystemFirst) {
			e.kind, e.sure = Other, true
		}
	}
}

// due is the one to ask now, if any.
func (p *project) due(tries int) *entry {
	var first *entry
	could := 0 // be the page
	for _, e := range p.ports {
		if e.sure && e.kind == Page {
			return nil
		}
		if !e.sure {
			could++
			if first == nil && e.asked < tries {
				first = e
			}
		}
	}
	if p.busy || could < 2 || first == nil || time.Now().Before(first.next) {
		return nil
	}
	return first
}

func (b *Book) ask(ctx context.Context, p *project, e *entry) {
	kind := b.cfg.Ask(ctx, e.Port)
	b.mu.Lock()
	p.busy = false
	e.asked++
	e.next = time.Now().Add(b.cfg.Wait)
	changed := kind != Unknown && kind != e.kind
	if kind != Unknown {
		e.kind, e.sure = kind, true
	}
	b.mu.Unlock()
	if changed && b.cfg.Changed != nil {
		b.cfg.Changed()
	}
}

// Kind returns what is known of a port now. It never waits for an answer.
func (b *Book) Kind(port int) Kind {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.projects {
		for _, e := range p.ports {
			if e.Port == port {
				return e.kind
			}
		}
	}
	return Unknown
}
