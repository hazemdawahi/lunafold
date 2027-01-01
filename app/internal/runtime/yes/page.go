package yes

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

//go:embed page.html
var pageHTML string

// page is the page for a yes on http://localhost (trust.md §13). It is there only while something waits, answers only its own
// host, secret and origin, and has one question at a time, the oldest first. The page never sends what is signed.
type page struct {
	open func(ctx context.Context, address string) (gone func(), err error)
	tty  *Terminal // says the address where a browser does not open; nil: nobody types

	mu     sync.Mutex
	queue  []*waiting
	said   string   // the last sentence, until the next question
	under  []string // what stands under it
	saidAt int
	n      int
	secret string
	proof  string // in the page and in each answer: another program can get the port and the secret, and never this
	at     int    // the port
	srv    *http.Server
	last   *time.Timer
	seen   chan struct{} // closed once the page has shown said
	gone   func()        // takes away what opened the browser
}

type waiting struct {
	id   string
	s    *screen
	busy bool // an answer is looked at
	done chan result
}

type result struct {
	r   reply
	err error
}

func origin(port int) string { return "http://localhost:" + strconv.Itoa(port) }

func (p *page) port() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.at
}

func (p *page) ask(ctx context.Context, s *screen) (reply, error) {
	p.mu.Lock()
	first := p.srv == nil
	if first {
		if err := p.listen(); err != nil {
			p.mu.Unlock()
			return reply{}, err
		}
	}
	p.n++
	w := &waiting{id: "q" + strconv.Itoa(p.n), s: s, done: make(chan result, 1)}
	p.queue = append(p.queue, w)
	p.said = ""
	address := origin(p.at) + "/" + p.secret
	p.mu.Unlock()
	if first {
		gone, err := p.open(ctx, address)
		p.mu.Lock()
		if p.gone = gone; p.srv == nil {
			gone() // the page ended meanwhile
		}
		p.mu.Unlock()
		if err != nil && p.tty == nil {
			p.stop()
			return reply{}, fmt.Errorf("no browser opens here: %w", ErrNoTerminal)
		}
		if p.tty != nil { // the terminal of the person and nothing else: no log and no output
			p.tty.say("Lunafold asks for your yes in your browser. If no page opens: " + address)
		}
	}
	select {
	case r := <-w.done:
		return r.r, r.err
	case <-ctx.Done():
		p.drop(w, ctx.Err())
		return reply{}, ctx.Err()
	}
}

// drop takes a question off the page.
func (p *page) drop(w *waiting, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.finish(w, result{err: err})
}

func (p *page) finish(w *waiting, r result) {
	if i := slices.Index(p.queue, w); i >= 0 {
		p.queue = slices.Delete(p.queue, i, i+1)
		w.done <- r
	}
}

func (p *page) tell(text string, under ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.srv != nil {
		p.n++
		p.said, p.under, p.saidAt, p.seen = text, under, p.n, make(chan struct{})
	}
}

// close ends the page, after it had a moment to show the last sentence.
func (p *page) close() {
	p.mu.Lock()
	seen, there := p.seen, p.srv != nil && p.said != ""
	p.mu.Unlock()
	if there {
		select {
		case <-seen:
		case <-time.After(3 * time.Second):
		}
	}
	p.stop()
}

func (p *page) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.srv == nil {
		return
	}
	p.last.Stop()
	for len(p.queue) > 0 {
		p.finish(p.queue[0], result{err: ErrClosed})
	}
	if p.gone != nil {
		p.gone()
	}
	srv := p.srv
	p.srv, p.secret, p.said = nil, "", ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if srv.Shutdown(ctx) != nil { // an answer under way gets out first
			_ = srv.Close()
		}
	}()
}

// listen takes a free port on both loopback addresses: else a program of somebody else could answer for localhost on the
// other one.
func (p *page) listen() error {
	var ls []net.Listener
	for range 20 {
		four, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		p.at = four.Addr().(*net.TCPAddr).Port
		six, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(p.at)))
		if err == nil {
			ls = []net.Listener{four, six}
			break
		}
		if !hasIPv6() {
			ls = []net.Listener{four}
			break
		}
		four.Close()
	}
	if ls == nil {
		return errors.New("no free port on this computer")
	}
	p.secret, p.proof = random(), random()
	srv := &http.Server{Handler: http.HandlerFunc(p.serve), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, MaxHeaderBytes: 64 << 10}
	p.srv = srv
	p.last = time.AfterFunc(contract.YesPageTtlMs*time.Millisecond, p.stop)
	for _, l := range ls {
		go func() { _ = srv.Serve(l) }()
	}
	return nil
}

// hasIPv6 says whether this system has ::1 at all.
func hasIPv6() bool {
	l, err := net.Listen("tcp6", "[::1]:0")
	if err == nil {
		l.Close()
	}
	return err == nil
}

const bodyMax = 64 << 10

func (p *page) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	secret, proof, port, on := p.secret, p.proof, p.at, p.srv != nil
	p.mu.Unlock()
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	got, route, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !on || r.Host != strings.TrimPrefix(origin(port), "http://") || subtle.ConstantTimeCompare([]byte(got), []byte(secret)) != 1 ||
		r.Method == http.MethodPost && r.Header.Get("Origin") != origin(port) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	h.Set("Lunafold-Page", proof)
	switch r.Method + " " + route {
	case "GET ":
		p.again()
		nonce := random()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'nonce-"+nonce+
			"'; connect-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
		_, _ = w.Write([]byte(strings.NewReplacer("{{nonce}}", nonce, "{{proof}}", proof).Replace(pageHTML)))
	case "GET next":
		p.next(w)
	case "POST press", "POST answer":
		var a answer
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyMax))
		if d.Decode(&a) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		p.again()
		if route == "press" {
			p.press(w, a)
		} else {
			p.answer(w, a)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// again starts the time of the page anew: somebody is there.
func (p *page) again() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.srv != nil {
		p.last.Reset(contract.YesPageTtlMs * time.Millisecond)
	}
}

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type wireButton struct {
	Do   string `json:"do"`
	Text string `json:"text"`
	Need need   `json:"need"`
}

type wireQuestion struct {
	ID      string       `json:"id"`
	Title   string       `json:"title"`
	Lines   []string     `json:"lines"`
	Asked   string       `json:"asked,omitempty"`
	Code    string       `json:"code,omitempty"`
	Field   string       `json:"field,omitempty"`
	Twice   bool         `json:"twice,omitempty"`
	Buttons []wireButton `json:"buttons"`
}

type answer struct {
	ID       string               `json:"id"`
	Do       string               `json:"do"`
	Password string               `json:"password"`
	Twice    string               `json:"twice"`
	Passkey  *contract.PasskeyYes `json:"passkey"`
	Made     *madeKey             `json:"made"`
}

func (p *page) next(w http.ResponseWriter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case len(p.queue) > 0:
		s := p.queue[0].s
		q := wireQuestion{ID: p.queue[0].id, Title: s.Title, Lines: s.Lines, Asked: s.Asked, Code: s.code, Field: s.fieldWords(), Twice: s.twice}
		for i, b := range s.buttons {
			q.Buttons = append(q.Buttons, wireButton{strconv.Itoa(i), b.text, b.need})
		}
		send(w, http.StatusOK, q)
	case p.said != "":
		send(w, http.StatusOK, wireQuestion{ID: "s" + strconv.Itoa(p.saidAt), Title: p.said, Lines: append([]string{}, p.under...), Buttons: []wireButton{}})
		select {
		case <-p.seen:
		default:
			close(p.seen)
		}
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// take finds the question that a answers, if it is the one that the page shows, and holds it: one answer at a time.
func (p *page) take(a answer) (*waiting, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 || p.queue[0].id != a.ID || p.queue[0].busy {
		return nil, 0
	}
	i, err := strconv.Atoi(a.Do)
	if err != nil || i < 0 || i >= len(p.queue[0].s.buttons) {
		return nil, 0
	}
	p.queue[0].busy = true
	return p.queue[0], i
}

// give lets the question go on, or ends it with r.
func (p *page) give(q *waiting, r *result) {
	p.mu.Lock()
	defer p.mu.Unlock()
	q.busy = false
	if r != nil {
		p.finish(q, *r)
	}
}

func (p *page) press(w http.ResponseWriter, a answer) {
	q, i := p.take(a)
	if q == nil {
		w.WriteHeader(http.StatusConflict)
		return
	}
	var options any
	var err error
	if n := q.s.buttons[i].need; q.s.press != nil && n != needClick {
		options, err = q.s.press(i)
	}
	if err != nil {
		p.give(q, &result{err: err})
		w.WriteHeader(http.StatusConflict)
		return
	}
	p.give(q, nil)
	send(w, http.StatusOK, struct {
		Options any `json:"options,omitempty"`
	}{options})
}

func (p *page) answer(w http.ResponseWriter, a answer) {
	q, i := p.take(a)
	if q == nil {
		w.WriteHeader(http.StatusConflict)
		return
	}
	r := reply{button: i}
	if q.s.buttons[i].need != needClick {
		r.secret, r.twice, r.passkey, r.made = a.Password, a.Twice, a.Passkey, a.Made
		err := q.s.check(r)
		var more again
		if errors.As(err, &more) {
			p.give(q, nil)
			send(w, http.StatusForbidden, map[string]string{"said": string(more)})
			return
		}
		r.secret, r.twice = "", ""
		if err != nil {
			p.give(q, &result{err: err})
			w.WriteHeader(http.StatusConflict)
			return
		}
	}
	p.give(q, &result{r: r})
	send(w, http.StatusOK, map[string]string{"said": ""})
}
