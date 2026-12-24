package login

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What may never leave the container, or stand in an error.
const (
	secretToken = "tok-very-secret"
	secretName  = "somebody@example.com"
	secretState = "st-7731"
	secretQuery = "qc-5512"
	secretCode  = "WXYZ-98765"
)

// fake is the stand-in for `codex app-server`: this test program itself, told by a variable how to behave.
type fake struct {
	Home string // auth.json is the login; typed says that the person typed the code; port is where it listens
	Port string // what its links name

	Link, Page, Code string // instead of the right ones
	StartError       string
	End              string // completed with this error, once it started
	SayNo            bool   // the login is stored, and completed says false
	Refresh          bool   // the old login is refreshed first, which sends account/updated
	Long             bool   // a line of 40 MB first
	Stubborn         bool   // it ends for nothing but force
	Quits            bool
}

const fakeVariable = "LUNAFOLD_TEST_CODEX_APP"

func TestMain(m *testing.M) {
	if text := os.Getenv(fakeVariable); text != "" {
		var f fake
		if err := json.Unmarshal([]byte(text), &f); err != nil {
			panic(err)
		}
		f.run()
		return
	}
	os.Exit(m.Run())
}

func (f *fake) run() {
	var mu sync.Mutex
	say := func(m map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		raw, _ := json.Marshal(m)
		os.Stdout.Write(append(raw, '\n'))
	}
	news := func(method string, params any) { say(map[string]any{"method": method, "params": params}) }
	completed := func(ok bool, why any) {
		news("account/login/completed", map[string]any{"loginId": "login-1", "success": ok, "error": why})
	}
	updated := func() { news("account/updated", map[string]any{"authMode": "chatgpt", "planType": secretName}) }
	store := func() { os.WriteFile(filepath.Join(f.Home, "auth.json"), []byte(secretToken), 0o600) }
	stored := func() {
		if f.SayNo {
			completed(false, "account "+secretName+" cannot be read")
		} else {
			completed(true, nil)
		}
		updated()
	}
	fmt.Fprintln(os.Stderr, secretToken, secretName)
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var m struct {
			ID     *int
			Method string
			Params struct {
				Type, LoginID string
				ClientInfo    struct{ Name string }
			}
		}
		if json.Unmarshal(in.Bytes(), &m) != nil || m.ID == nil {
			continue
		}
		result := func(r any) { say(map[string]any{"id": *m.ID, "result": r}) }
		switch {
		case m.Method == "initialize" && m.Params.ClientInfo.Name == "lunafold":
			if f.Quits {
				return
			}
			if f.Long {
				news("app/list/updated", map[string]any{"data": strings.Repeat("x", 40<<20)})
			}
			result(map[string]any{"userAgent": secretName})
			news("configWarning", map[string]any{"error": map[string]any{"no": "text"}})
		case m.Method == "account/login/start" && f.StartError != "":
			say(map[string]any{"id": *m.ID, "error": map[string]any{"code": -32603, "message": f.StartError}})
		case m.Method == "account/login/start":
			if m.Params.Type == "chatgpt" {
				link := f.Link
				if link == "" {
					link = f.link()
				}
				f.listen(store, stored, completed)
				result(map[string]any{"type": "chatgpt", "loginId": "login-1", "authUrl": link})
			} else {
				page, code := f.Page, f.Code
				if page == "" {
					page = codePage
				}
				if code == "" {
					code = secretCode
				}
				result(map[string]any{"type": "chatgptDeviceCode", "loginId": "login-1", "verificationUrl": page, "userCode": code})
				go func() {
					for {
						if _, err := os.Stat(filepath.Join(f.Home, "typed")); err == nil {
							store()
							stored()
							return
						}
						time.Sleep(5 * time.Millisecond)
					}
				}()
			}
			if f.Refresh {
				updated()
			}
			if f.End != "" {
				completed(false, f.End)
			}
		case m.Method == "account/login/cancel" && m.Params.LoginID == "login-1" && !f.Stubborn:
			result(map[string]any{"status": "canceled"})
			completed(false, "Login was not completed")
		}
	}
	if f.Stubborn {
		time.Sleep(time.Hour)
	}
}

func (f *fake) link() string {
	return "https://auth.openai.com/oauth/authorize?response_type=code&redirect_uri=" +
		url.QueryEscape("http://127.0.0.1:"+f.Port+callbackPath) + "&scope=openid%20profile&state=" + secretState + "&originator=lunafold"
}

// listen is Codex's own little web server: a login is over only when somebody asks for /success.
func (f *fake) listen(store, stored func(), completed func(bool, any)) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	part := filepath.Join(f.Home, "port.part")
	os.WriteFile(part, []byte(l.Addr().String()), 0o600)
	os.Rename(part, filepath.Join(f.Home, "port"))
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/success" && q.Get("id_token") == secretToken:
			io.WriteString(w, "good")
			stored()
		case r.URL.Path != callbackPath:
			http.NotFound(w, r)
		case !strings.HasPrefix(q.Get("state"), secretState) || q.Get("code") == "stale":
			http.Error(w, "State mismatch", 400)
		case q.Get("error") != "":
			io.WriteString(w, "no") // with status 200
			completed(false, "Login server error: Sign-in failed: "+secretName)
		default:
			store()
			w.Header().Set("Location", "http://127.0.0.1:"+f.Port+"/success?id_token="+secretToken)
			w.WriteHeader(302)
		}
	}))
}

var portsUsed atomic.Int64

// freePort is one that no program has, below those that a system gives away by itself.
func freePort(t *testing.T) string {
	t.Helper()
	for range 200 {
		port := strconv.Itoa(20000 + (os.Getpid()*37+int(portsUsed.Add(1)))%10000)
		if c := listen(link{port: port}); c != nil {
			c.close("")
			return port
		}
	}
	t.Fatal("no free port")
	return ""
}

// world is a server with its Codex and the computer beside it.
type world struct {
	t    *testing.T
	fake fake
	exit time.Duration
	wait time.Duration
	idle bool         // the person types no code
	busy net.Listener // another program's, on the port of the link

	mu     sync.Mutex
	apps   []*exec.Cmd
	seen   strings.Builder // all that came to the computer
	steps  []Step
	cookie *http.Cookie // of the person's browser
}

func newWorld(t *testing.T, f fake) *world {
	f.Home, f.Port = t.TempDir(), freePort(t)
	return &world{t: t, fake: f, exit: 5 * time.Second, wait: time.Minute}
}

func (w *world) path(name string) string { return filepath.Join(w.fake.Home, name) }

func (w *world) put(name, text string) {
	w.t.Helper()
	if err := os.WriteFile(w.path(name), []byte(text), 0o600); err != nil {
		w.t.Error(err)
	}
}

func (w *world) login() string {
	raw, _ := os.ReadFile(w.path("auth.json"))
	return string(raw)
}

func (w *world) serve() ServeOptions {
	return ServeOptions{
		App: func(ctx context.Context) (*exec.Cmd, error) {
			self, err := os.Executable()
			if err != nil {
				return nil, err
			}
			how, _ := json.Marshal(w.fake)
			cmd := exec.CommandContext(ctx, self)
			cmd.Env = append(os.Environ(), fakeVariable+"="+string(how), "GORACE=atexit_sleep_ms=0") // else each one ends a second late
			w.mu.Lock()
			w.apps = append(w.apps, cmd)
			w.mu.Unlock()
			return cmd, nil
		},
		SignedIn: func(context.Context) (bool, error) { return w.login() != "", nil },
		Wait:     w.wait,
		ports:    []string{w.fake.Port},
		exitWait: w.exit,
		dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != "127.0.0.1:"+w.fake.Port {
				return nil, errors.New("a request to somewhere else")
			}
			real, err := os.ReadFile(w.path("port"))
			if err != nil {
				return nil, err
			}
			var d net.Dialer
			return d.DialContext(ctx, network, string(real))
		},
	}
}

func (w *world) drive(open func(string) error) DriveOptions {
	return DriveOptions{Server: "gpu-box", Open: open, ports: []string{w.fake.Port}, exitWait: w.exit, Say: func(s Step) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.steps = append(w.steps, s)
		if s.Kind == StepCode && !w.idle {
			w.put("typed", "")
		}
	}}
}

func (w *world) said() (kinds []StepKind) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, s := range w.steps {
		kinds = append(kinds, s.Kind)
	}
	return kinds
}

// quiet checks what has to hold after every sign-in, whatever became of it.
func (w *world) quiet(errs ...error) {
	w.t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, cmd := range w.apps {
		if cmd.ProcessState == nil {
			w.t.Error("an app server was not waited for")
		}
	}
	if w.busy != nil {
		w.busy.Close()
	}
	if c := listen(link{port: w.fake.Port}); c == nil {
		w.t.Error("somebody still listens")
	} else {
		c.close("")
	}
	for _, s := range []string{secretToken, secretName} {
		if strings.Contains(w.seen.String(), s) {
			w.t.Error("a secret of the server came to the computer")
		}
	}
	for _, err := range errs {
		for _, s := range []string{secretToken, secretName, secretState, secretQuery, secretCode} {
			if err != nil && strings.Contains(err.Error(), s) {
				w.t.Error("a secret stands in an error")
			}
		}
	}
}

// wire is the connection between the halves. It is cut behind its line number cutAt, for good.
type wire struct {
	toServe, fromServe, toDrive, fromDrive *io.PipeReader
	serveIn, serveOut, driveIn, driveOut   *io.PipeWriter

	mu    sync.Mutex
	count int
	cutAt int
	all   []string
}

func (w *world) wire(cutAt int) *wire {
	c := &wire{cutAt: cutAt}
	c.toServe, c.serveIn = io.Pipe()
	c.fromServe, c.serveOut = io.Pipe()
	c.toDrive, c.driveIn = io.Pipe()
	c.fromDrive, c.driveOut = io.Pipe()
	if cutAt == 0 {
		c.cut()
	}
	go c.pump(c.fromDrive, c.serveIn, nil)
	go c.pump(c.fromServe, c.driveIn, func(line string) {
		w.mu.Lock()
		w.seen.WriteString(line)
		w.mu.Unlock()
	})
	return c
}

func (c *wire) cut() {
	for _, r := range []*io.PipeReader{c.toServe, c.fromServe, c.toDrive, c.fromDrive} {
		r.CloseWithError(io.ErrClosedPipe)
	}
	for _, w := range []*io.PipeWriter{c.serveIn, c.serveOut, c.driveIn, c.driveOut} {
		w.Close()
	}
}

func (c *wire) pump(from *io.PipeReader, to *io.PipeWriter, look func(string)) {
	defer to.Close()
	for in := bufio.NewReader(from); ; {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		if look != nil {
			look(line)
		}
		c.mu.Lock()
		c.count++
		c.all = append(c.all, line)
		now := c.count == c.cutAt
		c.mu.Unlock()
		io.WriteString(to, line)
		if now {
			c.cut()
		}
	}
}

func (c *wire) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.count
}

func (c *wire) lines(t contract.AgentSignInLineType) (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.all {
		if strings.Contains(l, `"t":"`+string(t)+`"`) {
			n++
		}
	}
	return n
}

// both runs the two halves over one wire. No run of a test takes a minute, so nothing waits here for ever.
func (w *world) both(ctx context.Context, c *wire, open func(string) error) (Result, error, error) {
	w.t.Helper()
	served := make(chan error, 1)
	go func() {
		err := Serve(ctx, w.serve(), c.toServe, c.serveOut)
		c.serveOut.Close()
		served <- err
	}()
	type driven struct {
		r   Result
		err error
	}
	drove := make(chan driven, 1)
	go func() {
		r, err := Drive(ctx, w.drive(open), c.toDrive, c.driveOut)
		c.driveOut.Close()
		drove <- driven{r, err}
	}()
	limit := time.After(90 * time.Second)
	var d driven
	var serveErr error
	for range 2 {
		select {
		case serveErr = <-served:
			served = nil
		case d = <-drove:
			drove = nil
		case <-limit:
			w.t.Fatal("a half goes on waiting")
		}
	}
	c.cut()
	w.quiet(serveErr, d.err)
	return d.r, d.err, serveErr
}

const never = -1

// browser opens an address, goes on to OpenAI and comes back with what the person did there. Its last page goes to the
// channel.
func (w *world) browser(query string) (func(string) error, <-chan string) {
	page := make(chan string, 1)
	return func(address string) error {
		go func() {
			w.visit(address)
			_, body := w.get(callbackPath+"?"+query, nil)
			page <- body
		}()
		return nil
	}, page
}

// visit opens an address in the person's browser, which has to land on OpenAI's page. The address is no secret.
func (w *world) visit(address string) {
	path, ours := strings.CutPrefix(address, "http://127.0.0.1:"+w.fake.Port)
	if !ours || strings.Contains(address, secretState) || strings.ContainsAny(path, "?&%#") {
		w.t.Errorf("the browser gets %q", address)
	}
	if code, body := w.get(path, nil); code != 0 && (code != http.StatusFound || body != w.fake.link()) { // 0: it is over already
		w.t.Errorf("the browser goes on to %q, status %d", body, code)
	}
}

const goodQuery = "code=" + secretQuery + "&state=" + secretState

// get is a page as the person's browser gets it: with its cookie, and an address for the text of a page that leads on.
func (w *world) get(path string, change func(*http.Request)) (int, string) {
	req, err := http.NewRequest("GET", "http://127.0.0.1:"+w.fake.Port+path, nil)
	if err != nil {
		w.t.Error(err)
		return 0, ""
	}
	w.mu.Lock()
	if w.cookie != nil {
		req.AddCookie(w.cookie)
	}
	w.mu.Unlock()
	if change != nil {
		change(req)
	}
	res, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(req)
	if err != nil {
		return 0, ""
	}
	defer res.Body.Close()
	for _, cookie := range res.Cookies() {
		if cookie.SameSite != http.SameSiteLaxMode || !cookie.HttpOnly {
			w.t.Error("the cookie goes to more than the listener")
		}
		w.mu.Lock()
		w.cookie = cookie
		w.mu.Unlock()
	}
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, cmp.Or(res.Header.Get("Location"), string(body))
}

// otherBrowser is one without the person's cookie.
func otherBrowser(r *http.Request) { r.Header.Del("Cookie") }

func (w *world) expect(r Result, driveErr, serveErr error, why contract.AgentSignInWhy) {
	w.t.Helper()
	if driveErr != nil || r.OK != (why == "") || r.Why != why {
		w.t.Fatalf("Drive says %+v, %v; want %q", r, driveErr, why)
	}
	if why == "" && serveErr != nil {
		w.t.Fatalf("Serve says %v", serveErr)
	}
	var e *contract.Error
	if why != "" && (!errors.As(serveErr, &e) || e.Code != contract.CodeAgentAuthMissing || e.Message != string(why)) {
		w.t.Fatalf("Serve says %v, want %s", serveErr, why)
	}
}

func (w *world) expectSteps(want ...StepKind) {
	w.t.Helper()
	if got := w.said(); !slices.Equal(got, want) {
		w.t.Fatalf("steps %v, want %v", got, want)
	}
}
