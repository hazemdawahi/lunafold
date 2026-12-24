package login

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// App returns `codex app-server` as a command of the agent's user, with no credential in its environment. It is not
// started and has no input and output yet. The end of ctx has to end the command and all that it started. The error for a
// Codex that is not there wraps exec.ErrNotFound.
type App func(ctx context.Context) (*exec.Cmd, error)

type ServeOptions struct {
	App      App
	SignedIn func(context.Context) (bool, error) // what `codex login status` says
	Wait     time.Duration                       // for the whole sign-in: contract.AgentLoginWaitMs
	Version  string                              // Lunafold's own, which Codex wants beside the client's name

	// For tests, where both halves stand on one computer. Zero: the real ones.
	ports    []string
	dial     func(ctx context.Context, network, addr string) (net.Conn, error)
	exitWait time.Duration
}

var errRanOut = errors.New("the time is over")

// Serve signs Codex in on this machine, driven by the lines of in, and says on out how it goes. It returns nil only when
// Codex is signed in, else agent_auth_missing with the reason as its only text. No app server runs after it. A read from in
// can still wait then: it ends with in, or with the program.
func Serve(ctx context.Context, o ServeOptions, in io.Reader, out io.Writer) error {
	if o.ports == nil {
		o.ports = codexPorts
	}
	o.exitWait = cmp.Or(o.exitWait, contract.AgentExitWaitMs*time.Millisecond)
	ctx, stop := context.WithTimeoutCause(ctx, o.Wait, errRanOut)
	defer stop()
	s := &serving{ServeOptions: o, lines: receive(in, ctx.Done()), out: out}
	ok, why := s.run(ctx)
	end := contract.AgentSignInLine{T: contract.SignInLineDone, OK: &ok}
	if !ok {
		end.Why = why
	}
	last, stopLast := s.after(ctx)
	defer stopLast()
	_ = send(last, out, end) // when nobody reads it any more, the login still counts
	if !ok {
		return contract.Errorf(contract.CodeAgentAuthMissing, "%s", why)
	}
	return nil
}

type serving struct {
	ServeOptions
	lines <-chan received
	out   io.Writer
	was   bool // there was a login before, or nobody knows
}

// after is the time for what is still to do when ctx may be over.
func (s *serving) after(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), s.exitWait)
}

func (s *serving) run(ctx context.Context) (ok bool, why contract.AgentSignInWhy) {
	var way contract.AgentSignInWay
	for way == "" {
		if way, why = s.next(ctx); why != "" {
			return false, why
		}
	}
	was, err := s.SignedIn(ctx)
	s.was = was || err != nil
	for way != "" {
		if way, ok, why = s.try(ctx, way); ok {
			return true, ""
		}
	}
	return false, why
}

// next waits for the first line that counts.
func (s *serving) next(ctx context.Context) (contract.AgentSignInWay, contract.AgentSignInWhy) {
	select {
	case <-ctx.Done():
		return "", ended(ctx)
	case l, more := <-s.lines:
		return heard(ctx, l, more)
	}
}

// heard says what a line of the computer changes: a way to start with, or why it is over.
func heard(ctx context.Context, l received, more bool) (contract.AgentSignInWay, contract.AgentSignInWhy) {
	switch {
	case !more:
		return "", ended(ctx)
	case l.T == contract.SignInLineCancel:
		return "", contract.SignInLeft
	case l.bad, l.T == contract.SignInLineHello && l.Way != contract.SignInBrowser && l.Way != contract.SignInCode:
		return "", contract.SignInFailed
	case l.T == contract.SignInLineHello:
		return l.Way, ""
	}
	return "", ""
}

func ended(ctx context.Context) contract.AgentSignInWhy {
	if errors.Is(context.Cause(ctx), errRanOut) {
		return contract.SignInRanOut
	}
	return contract.SignInLeft
}

// try is one sign-in with an app server of its own, so nothing of it is left for the next one. It returns the way of the
// next one when the computer asks for that.
func (s *serving) try(ctx context.Context, way contract.AgentSignInWay) (contract.AgentSignInWay, bool, contract.AgentSignInWhy) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	a, err := s.start(ctx)
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return "", false, contract.SignInNotInstalled
	case err != nil:
		return "", false, contract.SignInFailed
	}
	next, why := s.follow(ctx, a, way)
	late, stopLate := s.after(ctx)
	defer stopLate()
	// Codex's status decides, not what the app server said. When that said no, account/updated can still come right behind it:
	// so the status first, then the end, which reads all that is left.
	now := a.completed && s.signedIn(late)
	a.end(s.exitWait)
	if next != "" {
		return next, false, ""
	}
	if !now {
		last, stopLast := s.after(ctx)
		defer stopLast()
		now = s.signedIn(last)
	}
	return "", now && (a.success || a.completed && a.updated || !s.was), why
}

func (s *serving) signedIn(ctx context.Context) bool {
	ok, err := s.SignedIn(ctx)
	return ok && err == nil
}

// follow goes along with one sign-in until it is over, one way or the other.
func (s *serving) follow(ctx context.Context, a *app, way contract.AgentSignInWay) (contract.AgentSignInWay, contract.AgentSignInWhy) {
	var port string // where Codex waits for the browser's answer, once the link is out
	var answered chan int64
	a.ask(askInitialize, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "lunafold", "title": "Lunafold", "version": s.Version},
		"capabilities": map[string]any{"experimentalApi": true},
	})
	for {
		var say *contract.AgentSignInLine
		select {
		case <-ctx.Done():
			return "", ended(ctx)
		case l, more := <-s.lines:
			if next, why := heard(ctx, l, more); next != "" || why != "" {
				return next, why
			}
			if l.T == contract.SignInLineAnswer && port != "" && answered == nil {
				answered = make(chan int64, 1)
				go s.pass(ctx, port, l.Query, answered)
			}
		case status := <-answered:
			answered = nil
			say = &contract.AgentSignInLine{T: contract.SignInLineAnswered, Status: &status}
		case m, more := <-a.said:
			if !more {
				return "", contract.SignInFailed
			}
			a.note(m)
			switch {
			case a.completed:
				return "", a.why
			case m.Method == newsUpdated && a.updated && !s.was && s.signedIn(ctx):
				return "", contract.SignInFailed // which the status corrects
			case m.is(askInitialize) && m.Error == nil:
				a.tell(map[string]any{"method": "initialized"})
				kind := "chatgpt"
				if way == contract.SignInCode {
					kind = "chatgptDeviceCode"
				}
				a.ask(askStart, "account/login/start", map[string]any{"type": kind})
			case m.is(askInitialize):
				return "", contract.SignInFailed
			case m.is(askStart) && m.Error != nil:
				return "", reason(m.Error.Message)
			case m.is(askStart):
				r := m.Result
				a.login = r.LoginID
				if way == contract.SignInCode {
					if r.VerificationURL != codePage || !codeShape.MatchString(r.UserCode) {
						return "", contract.SignInFailed
					}
					until, _ := ctx.Deadline()
					ends := until.UnixMilli()
					say = &contract.AgentSignInLine{T: contract.SignInLineCode, URL: codePage, Code: r.UserCode, EndsAt: &ends}
				} else {
					page, ok := parseLink(r.AuthURL, s.ports)
					if !ok {
						return "", contract.SignInFailed
					}
					port = page.port
					say = &contract.AgentSignInLine{T: contract.SignInLineOpen, URL: r.AuthURL}
				}
			}
		}
		if say != nil {
			if err := send(ctx, s.out, say); errors.Is(err, errLong) {
				return "", contract.SignInFailed
			} else if err != nil && ctx.Err() == nil {
				return "", contract.SignInLeft
			}
		}
	}
}

// pass hands the browser's answer to Codex, on this machine only, and gives back the status.
func (s *serving) pass(ctx context.Context, port, query string, status chan<- int64) {
	home := &url.URL{Scheme: "http", Host: "127.0.0.1:" + port, Path: callbackPath, RawQuery: query}
	if !queryShape.MatchString(query) {
		status <- http.StatusBadRequest
		return
	}
	var d net.Dialer
	t := &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true} // and no proxy
	if s.dial != nil {
		t.DialContext = s.dial
	}
	client := &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(u *url.URL) (int, *url.URL) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return http.StatusBadGateway, nil
		}
		res, err := client.Do(req)
		if err != nil {
			return http.StatusBadGateway, nil
		}
		res.Body.Close()
		to, _ := res.Location()
		return res.StatusCode, to
	}
	code, to := get(home)
	status <- int64(code)
	// Codex ends a sign-in only when the page is asked for to which it sends the browser. That address holds tokens, so it is
	// asked for here and goes nowhere.
	if to != nil && to.Scheme == "http" && (to.Host == home.Host || to.Host == "localhost:"+port) {
		to.Host, to.User = home.Host, nil
		get(to)
	}
}

// reason makes one word of Codex's text, which can hold more than anybody should see.
func reason(text string) contract.AgentSignInWhy {
	text = strings.ToLower(text)
	for _, r := range []struct {
		part string
		why  contract.AgentSignInWhy
	}{
		{"error sending request", contract.SignInNoNetwork}, // first: it can also say that this timed out
		{"timed out", contract.SignInRanOut},
		{"device code login is not enabled", contract.SignInCodeOff},
		{"sign-in failed", contract.SignInRefused},
		{"not enabled for your workspace", contract.SignInRefused},
		{"device auth failed with status", contract.SignInRefused},
		{"login is disabled", contract.SignInRefused},
		{"restrict", contract.SignInRefused},
		{"denied", contract.SignInRefused},
	} {
		if strings.Contains(text, r.part) {
			return r.why
		}
	}
	return contract.SignInFailed
}

// The numbers of what the app server is asked.
const (
	askInitialize = "1"
	askStart      = "2"
	askCancel     = "3"
)

const (
	newsCompleted = "account/login/completed"
	newsUpdated   = "account/updated"
)

// message is what the app server says: an answer to a question, or news. Its news come in one shape here.
type message struct {
	ID     json.RawMessage
	Method string
	Result struct{ LoginID, AuthURL, VerificationURL, UserCode string }
	Error  *struct{ Message string }
	Params struct {
		LoginID, Error, AuthMode string
		Success                  bool
	}
}

func (m message) is(id string) bool { return m.Method == "" && string(m.ID) == id }

// app is a running app server.
type app struct {
	in   io.WriteCloser
	said chan message // closed once it has ended
	kill func()

	login              string
	completed, success bool
	updated            bool // Codex stored a login since
	why                contract.AgentSignInWhy
}

func (s *serving) start(ctx context.Context) (*app, error) {
	life, kill := context.WithCancel(context.WithoutCancel(ctx)) // end gives it time first
	cmd, err := s.App(life)
	if err != nil {
		kill()
		return nil, err
	}
	a := &app{said: make(chan message)}
	a.kill = func() {
		kill()
		if cmd.Cancel == nil { // no command of life
			_ = cmd.Process.Kill()
		}
	}
	from, to := io.Pipe()
	cmd.Stdout, cmd.WaitDelay = to, cmp.Or(cmd.WaitDelay, s.exitWait)
	if a.in, err = cmd.StdinPipe(); err == nil {
		err = cmd.Start()
	}
	if err != nil {
		kill()
		return nil, err
	}
	go func() {
		_ = cmd.Wait()
		to.Close()
	}()
	go a.listen(from)
	return a, nil
}

// listen reads what the app server says until it has ended. A line that is too long is left out: news can be long.
func (a *app) listen(r io.Reader) {
	defer close(a.said)
	for in := newLines(r); ; {
		raw, err := nextLine(in)
		if errors.Is(err, errLong) {
			for errors.Is(err, errLong) {
				_, err = nextLine(in)
			}
			raw = nil
		}
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		a.said <- m // end takes what nobody else does
	}
}

// ask and tell give no error: an app server that takes nothing any more has ended, and said says that.
func (a *app) ask(id, method string, params any) {
	a.tell(map[string]any{"id": json.RawMessage(id), "method": method, "params": params})
}

func (a *app) tell(m map[string]any) {
	if raw, err := contract.Marshal(m); err == nil {
		_, _ = a.in.Write(append(raw, '\n'))
	}
}

// note keeps what counts at the end. Codex says account/updated right behind account/login/completed, and only for a login
// that it stored. One from before that can be about the login that was there.
func (a *app) note(m message) {
	switch {
	case m.Method == newsCompleted && !a.completed && (a.login == "" || m.Params.LoginID == a.login):
		a.completed, a.success, a.updated, a.why = true, m.Params.Success, false, reason(m.Params.Error)
	case m.Method == newsUpdated && m.Params.AuthMode == "chatgpt":
		a.updated = true
	}
}

// end gives the sign-in up if it still runs, closes the app server's input, and returns once it has ended, by force after
// wait.
func (a *app) end(wait time.Duration) {
	defer a.kill()
	force := time.AfterFunc(wait, a.kill)
	defer force.Stop()
	if a.login == "" {
		a.in.Close()
	} else {
		a.ask(askCancel, "account/login/cancel", map[string]any{"loginId": a.login})
	}
	for m := range a.said {
		if a.note(m); m.is(askCancel) {
			a.in.Close()
		}
	}
}
