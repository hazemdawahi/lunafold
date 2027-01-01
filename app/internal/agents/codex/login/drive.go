package login

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	// CodeWarning stands beside a code: whoever types somebody else's code signs that one in.
	CodeWarning = "Type this code only if you started this sign-in."
	// CodeOffHelp is what to do about contract.SignInCodeOff.
	CodeOffHelp = "Turn on device code sign-in in ChatGPT's security settings. In a workspace, its admin does that."
)

type StepKind string

const (
	StepOpened   StepKind = "opened"   // the browser has the page of URL, which is for one browser only
	StepCode     StepKind = "code"     // Code is to be typed on the page of URL, with CodeWarning beside it
	StepAnswered StepKind = "answered" // the browser came back, and Codex looks at what it brought
)

type Step struct {
	Kind      StepKind
	URL, Code string
	Ends      time.Time // for a code: by the server's clock, only for a screen
}

type DriveOptions struct {
	Server string     // its name, for the browser's last page
	Say    func(Step) // never two at once
	// Open returns once the person's browser has the url; nil: there is none, so a code. It is an address of this computer
	// for one browser, which sends it on to OpenAI, and it may stand in the arguments of a program. OpenAI's own link may
	// not: every user of the computer can read arguments, and with that link sign the server in to an account of his.
	Open func(url string) error

	// For tests. Zero: the real ones.
	ports    []string
	exitWait time.Duration
}

type Result struct {
	OK  bool
	Why contract.AgentSignInWhy // when not OK
}

// Drive leads a person through a sign-in that Serve does at the other end of in and out. The end of ctx gives it up. An
// error means that the lines ended before Serve said how it went: only the agent's status knows then. The caller closes in
// after it.
func Drive(ctx context.Context, o DriveOptions, in io.Reader, out io.Writer) (Result, error) {
	if o.ports == nil {
		o.ports = codexPorts
	}
	o.exitWait = cmp.Or(o.exitWait, contract.AgentExitWaitMs*time.Millisecond)
	over, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	d := &driving{DriveOptions: o, out: out}
	r, err := d.run(ctx, receive(in, over.Done()))
	d.back.close(d.page(r.OK))
	return r, err
}

type driving struct {
	DriveOptions
	out  io.Writer
	back *callback // while the browser is expected
}

func (d *driving) page(ok bool) string {
	if ok {
		return "Codex is signed in on " + d.Server + ". You can close this page."
	}
	return "This sign-in did not finish. Go back to where you started it."
}

// tell sends a line. A connection that is gone shows in the lines that come back.
func (d *driving) tell(ctx context.Context, l contract.AgentSignInLine) error {
	return send(ctx, d.out, l)
}

func (d *driving) hello(ctx context.Context, way contract.AgentSignInWay) {
	v := int64(1)
	_ = d.tell(ctx, contract.AgentSignInLine{T: contract.SignInLineHello, V: &v, Way: way})
}

func (d *driving) run(ctx context.Context, lines <-chan received) (Result, error) {
	way := contract.SignInBrowser
	if d.Open == nil {
		way = contract.SignInCode
	}
	d.hello(ctx, way)
	byCode := func() { // the person sees no error, only the other way
		way = contract.SignInCode
		d.back.close(d.page(false))
		d.back = nil
		d.hello(ctx, way)
	}
	cancel := func() {
		last, stop := context.WithTimeout(context.WithoutCancel(ctx), d.exitWait)
		defer stop()
		_ = d.tell(last, contract.AgentSignInLine{T: contract.SignInLineCancel})
	}
	var (
		opened   chan error // from Open, which can take its time
		asked    *answer    // is with the server
		accepted bool       // Codex took one
		left     = ctx.Done()
		late     <-chan time.Time
	)
	for {
		var got chan *answer // one at a time, and none after a good one
		var odd chan struct{}
		if d.back != nil && left != nil {
			if odd = d.back.odd; asked == nil && !accepted {
				got = d.back.got
			}
		}
		select {
		case <-left:
			cancel()
			left, late = nil, time.After(d.exitWait)
		case <-late:
			return d.lost()
		case err := <-opened:
			opened = nil
			if came := asked != nil || accepted; left == nil || came { // it has the page
				break
			}
			if err != nil {
				byCode()
				break
			}
			d.Say(Step{Kind: StepOpened, URL: d.back.start()})
		case <-odd: // one of two browsers is not the person's, and nobody knows which
			byCode()
			opened, asked, accepted = nil, nil, false
		case a := <-got:
			if d.tell(ctx, contract.AgentSignInLine{T: contract.SignInLineAnswer, Query: a.query}) == nil {
				asked = a
			} else {
				a.status <- http.StatusBadRequest
			}
		case l, more := <-lines:
			switch {
			case !more:
				return d.lost()
			case l.bad:
				cancel()
				return Result{Why: contract.SignInFailed}, nil
			case l.T == contract.SignInLineOpen && way == contract.SignInBrowser && d.back == nil && left != nil:
				page, ok := parseLink(l.URL, d.ports)
				if !ok {
					cancel()
					return Result{Why: contract.SignInFailed}, nil
				}
				if d.back = listen(page); d.back == nil {
					byCode()
					break
				}
				start, result := d.back.start(), make(chan error, 1)
				go func() { result <- d.Open(start) }()
				opened = result
			case l.T == contract.SignInLineCode && way == contract.SignInCode && left != nil:
				if l.URL != codePage || !codeShape.MatchString(l.Code) {
					cancel()
					return Result{Why: contract.SignInFailed}, nil
				}
				s := Step{Kind: StepCode, URL: codePage, Code: l.Code}
				if l.EndsAt != nil {
					s.Ends = time.UnixMilli(*l.EndsAt)
				}
				d.Say(s)
			case l.T == contract.SignInLineAnswered && asked != nil && l.Status != nil:
				if accepted = *l.Status < http.StatusBadRequest; accepted {
					d.Say(Step{Kind: StepAnswered})
				} else {
					asked.status <- http.StatusBadRequest
				}
				asked = nil
			case l.T == contract.SignInLineDone:
				if l.OK != nil && *l.OK {
					return Result{OK: true}, nil
				}
				return Result{Why: known(l.Why)}, nil
			}
		}
	}
}

// lost is the end of lines that nobody finished.
func (d *driving) lost() (Result, error) {
	return Result{Why: contract.SignInLeft}, contract.Errorf(contract.CodeAgentAuthMissing, "the connection ended before the sign-in did")
}

func known(why contract.AgentSignInWhy) contract.AgentSignInWhy {
	if slices.Contains([]contract.AgentSignInWhy{contract.SignInLeft, contract.SignInRefused, contract.SignInRanOut,
		contract.SignInNoNetwork, contract.SignInCodeOff, contract.SignInNotInstalled}, why) {
		return why
	}
	return contract.SignInFailed
}

// callback sends the browser to OpenAI's page and takes it when it comes back. Any page of the web can call it, and every
// user of this computer. So it believes only the first browser that asked for path, which has the cookie, and only what
// holds the state of the link.
type callback struct {
	link
	path, cookie string
	begun        atomic.Bool   // a browser asked for path
	odd          chan struct{} // holds one: another browser did, too, or has the state
	srv          *http.Server
	on           []net.Listener
	got          chan *answer
	over         chan struct{} // closed once last says how it went
	last         string
	busy         sync.RWMutex // read: a browser waits for its page
}

const cookieName = "lunafold_sign_in"

// start is the address for the person's browser.
func (c *callback) start() string { return "http://" + c.host + ":" + c.port + c.path }

// answer is what a browser brought, and what to tell it when Codex did not take that.
type answer struct {
	query  string
	status chan int
}

// listen returns nil when another program has the port, such as a `codex login` of the person's own.
func listen(to link) *callback {
	four, err := net.Listen("tcp4", "127.0.0.1:"+to.port)
	if err != nil {
		return nil
	}
	// A browser can take ::1 for localhost. A computer without it needs none.
	six, err := net.Listen("tcp6", "[::1]:"+to.port)
	if err != nil {
		if other, err := net.Listen("tcp6", "[::1]:0"); err == nil {
			other.Close()
			four.Close()
			return nil
		}
	}
	c := &callback{link: to, path: "/" + rand.Text(), cookie: rand.Text(), odd: make(chan struct{}, 1),
		on: []net.Listener{four}, got: make(chan *answer), over: make(chan struct{})}
	c.srv = &http.Server{
		Handler:           c,
		ReadHeaderTimeout: contract.AgentExitWaitMs * time.Millisecond,
		MaxHeaderBytes:    contract.AgentSignInLineMaxBytes,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	c.srv.SetKeepAlivesEnabled(false)
	if six != nil {
		c.on = append(c.on, six)
	}
	for _, l := range c.on {
		go c.srv.Serve(l)
	}
	return c
}

func (c *callback) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.busy.RLock()
	defer c.busy.RUnlock()
	q, start := r.URL.Query(), r.URL.Path == c.path
	cookie, err := r.Cookie(cookieName)
	known := err == nil && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(c.cookie)) == 1
	switch {
	case r.Host != "127.0.0.1:"+c.port && r.Host != "localhost:"+c.port:
		show(w, http.StatusForbidden, "Not for this address.")
		return
	case r.URL.Path != callbackPath && !start:
		show(w, http.StatusNotFound, "Nothing is here.")
		return
	case r.Method != http.MethodGet:
		show(w, http.StatusMethodNotAllowed, "Nothing is here.")
		return
	case start && (known || c.begun.CompareAndSwap(false, true)):
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: c.cookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
		w.Header().Set("Location", c.url)
		show(w, http.StatusFound, "Go on at OpenAI.")
		return
	// ChatGPT can put a word of its own behind the state. Codex looks at the whole of it.
	case !start && (len(q["state"]) != 1 || !strings.HasPrefix(q.Get("state"), c.state) || !queryShape.MatchString(r.URL.RawQuery)):
		show(w, http.StatusBadRequest, "This is not the sign-in that was started.")
		return
	case !known:
		select {
		case c.odd <- struct{}{}:
		default:
		}
		select {
		case <-c.over:
			show(w, http.StatusOK, c.last)
		case <-r.Context().Done():
		}
		return
	}
	a := &answer{query: r.URL.RawQuery, status: make(chan int, 1)}
	select {
	case c.got <- a:
	case <-c.over:
	case <-r.Context().Done():
		return
	}
	select {
	case code := <-a.status:
		show(w, code, "This is not the sign-in that was started.")
	case <-c.over:
		show(w, http.StatusOK, c.last)
	case <-r.Context().Done():
	}
}

func show(w http.ResponseWriter, code int, line string) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(line)+1))
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, line+"\n")
	_ = http.NewResponseController(w).Flush() // close does not wait for more
}

// close ends the listening and gives every browser that waits its page. In this order: whoever has read that page finds nobody here any more.
func (c *callback) close(last string) {
	if c == nil {
		return
	}
	for _, l := range c.on { // srv knows them only once it serves
		l.Close()
	}
	c.last = last
	close(c.over)
	c.busy.Lock()
	c.busy.Unlock()
	c.srv.Close()
}
