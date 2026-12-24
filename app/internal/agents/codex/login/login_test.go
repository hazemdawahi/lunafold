package login

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestBrowserSignsIn(t *testing.T) {
	w := newWorld(t, fake{})
	open, page := w.browser(goodQuery)
	c := w.wire(never)
	r, driveErr, serveErr := w.both(t.Context(), c, open)
	w.expect(r, driveErr, serveErr, "")
	if got := <-page; got != "Codex is signed in on gpu-box. You can close this page.\n" {
		t.Fatalf("the browser shows %q", got)
	}
	if w.login() != secretToken || c.lines("done") != 1 || c.lines("answered") != 1 {
		t.Fatal("the login or the lines are not right")
	}
}

func TestStateWithAWordBehindIt(t *testing.T) {
	w := newWorld(t, fake{})
	open, _ := w.browser(goodQuery + "-extra")
	r, driveErr, serveErr := w.both(t.Context(), w.wire(never), open)
	w.expect(r, driveErr, serveErr, "")
}

func TestCodeSignsIn(t *testing.T) {
	for name, set := range map[string]func(*world) func(string) error{
		"no browser": func(*world) func(string) error { return nil },
		"it does not open": func(*world) func(string) error {
			return func(string) error { return errors.New("no display") }
		},
		"port taken": func(w *world) func(string) error {
			var err error
			if w.busy, err = net.Listen("tcp4", "127.0.0.1:"+w.fake.Port); err != nil {
				t.Fatal(err)
			}
			return func(string) error { t.Error("a page was opened for nothing"); return nil }
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, fake{})
			open, c := set(w), w.wire(never)
			r, driveErr, serveErr := w.both(t.Context(), c, open)
			w.expect(r, driveErr, serveErr, "")
			w.expectSteps(StepCode)
			s := w.steps[0]
			if s.URL != codePage || s.Code != secretCode || s.Ends.Before(time.Now().Add(-time.Minute)) || c.lines("done") != 1 {
				t.Fatal("the step or the lines are not right")
			}
		})
	}
}

func TestWhyNot(t *testing.T) {
	timedOut := "error sending request for url (https://auth.openai.com/x?" + secretName + "): operation timed out"
	for name, c := range map[string]struct {
		fake  fake
		query string // "": by code
		why   contract.AgentSignInWhy
	}{
		"refused on the page":  {fake{}, "error=access_denied&state=" + secretState, contract.SignInRefused},
		"refused by the maker": {fake{End: "device auth failed with status 403 " + secretName}, "", contract.SignInRefused},
		"ran out, browser":     {fake{End: "Login timed out"}, "nothing", contract.SignInRanOut},
		"ran out, code":        {fake{End: "device auth timed out after 15 minutes"}, "", contract.SignInRanOut},
		"code off":             {fake{StartError: "device code login is not enabled for this Codex server. " + secretName}, "", contract.SignInCodeOff},
		"no network":           {fake{StartError: "failed to request device code: " + timedOut}, "", contract.SignInNoNetwork},
		"anything else":        {fake{End: secretToken}, "", contract.SignInFailed},
		"app server ends":      {fake{Quits: true}, "", contract.SignInFailed},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, c.fake)
			w.idle = true
			var open func(string) error
			if c.query != "" {
				open, _ = w.browser(c.query)
			}
			r, driveErr, serveErr := w.both(t.Context(), w.wire(never), open)
			w.expect(r, driveErr, serveErr, c.why)
			if w.login() != "" {
				t.Fatal("a login came from nowhere")
			}
		})
	}
}

func TestNotInstalled(t *testing.T) {
	for name, app := range map[string]App{
		"not found": func(context.Context) (*exec.Cmd, error) {
			return nil, &exec.Error{Name: "codex", Err: exec.ErrNotFound}
		},
		"gone": func(ctx context.Context) (*exec.Cmd, error) {
			return exec.CommandContext(ctx, t.TempDir()+"/codex"), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			var out strings.Builder
			o := ServeOptions{App: app, Wait: time.Minute, SignedIn: func(context.Context) (bool, error) { return false, exec.ErrNotFound }}
			err := Serve(t.Context(), o, strings.NewReader(`{"t":"hello","v":1,"way":"code"}`+"\n"), &out)
			if err == nil || out.String() != `{"t":"done","ok":false,"why":"not_installed"}`+"\n" {
				t.Fatalf("%v, %s", err, out.String())
			}
		})
	}
}

// Codex can call a login failed that it stored, and one from before is no yes to a new one that failed.
func TestCompletedSaysNo(t *testing.T) {
	const old = "old login"
	for name, c := range map[string]struct {
		fake   fake
		before string
		query  string
		why    contract.AgentSignInWhy
	}{
		"stored":                       {fake{SayNo: true}, "", goodQuery, ""},
		"stored, over an old one":      {fake{SayNo: true}, old, goodQuery, ""},
		"only the old one":             {fake{}, old, "error=x&state=" + secretState, contract.SignInRefused},
		"only the old one, refreshed":  {fake{Refresh: true}, old, "error=x&state=" + secretState, contract.SignInRefused},
		"a new one over the old one":   {fake{}, old, goodQuery, ""},
		"failed at once, with the old": {fake{End: "no", Refresh: true}, old, "nothing", contract.SignInFailed},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, c.fake)
			if c.before != "" {
				w.put("auth.json", c.before)
			}
			open, _ := w.browser(c.query)
			r, driveErr, serveErr := w.both(t.Context(), w.wire(never), open)
			w.expect(r, driveErr, serveErr, c.why)
			if c.why != "" && w.login() != c.before {
				t.Fatal("the old login changed")
			}
		})
	}
}

// The person leaves, the time runs out: the app server ends, even one that does not want to.
func TestGivenUp(t *testing.T) {
	for _, stubborn := range []bool{false, true} {
		for _, way := range []contract.AgentSignInWay{contract.SignInBrowser, contract.SignInCode} {
			for name, why := range map[string]contract.AgentSignInWhy{
				"cancel": contract.SignInLeft, "input ends": contract.SignInLeft, "ctx": contract.SignInLeft, "time": contract.SignInRanOut,
			} {
				t.Run(name+" "+string(way)+map[bool]string{true: " stubborn"}[stubborn], func(t *testing.T) {
					t.Parallel()
					w := newWorld(t, fake{Stubborn: stubborn})
					if stubborn {
						w.exit = 2 * time.Second
					}
					if name == "time" {
						w.wait = 3 * time.Second
					}
					w.put("auth.json", "old")
					ctx, stop := context.WithCancel(t.Context())
					defer stop()
					c := w.wire(never)
					served := make(chan error, 1)
					go func() { served <- Serve(ctx, w.serve(), c.toServe, c.serveOut); c.serveOut.Close() }()
					io.WriteString(c.driveOut, `{"t":"hello","v":1,"way":"`+string(way)+`"}`+"\n")
					in := bufio.NewScanner(c.toDrive)
					if !in.Scan() && name != "time" {
						t.Fatal("no page came")
					}
					switch name {
					case "cancel":
						io.WriteString(c.driveOut, `{"t":"cancel"}`+"\n")
					case "input ends":
						c.driveOut.Close()
					case "ctx":
						stop()
					}
					for in.Scan() { // done
					}
					err := <-served
					c.cut()
					w.quiet(err)
					var e *contract.Error
					if !errors.As(err, &e) || e.Message != string(why) || w.login() != "old" {
						t.Fatalf("Serve says %v, want %s", err, why)
					}
				})
			}
		}
	}
}

func TestDriveGivenUp(t *testing.T) {
	w := newWorld(t, fake{})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	c := w.wire(never)
	served := make(chan error, 1)
	go func() { served <- Serve(t.Context(), w.serve(), c.toServe, c.serveOut); c.serveOut.Close() }()
	r, err := Drive(ctx, w.drive(func(string) error { stop(); return nil }), c.toDrive, c.driveOut)
	serveErr := <-served
	c.cut()
	w.quiet(err, serveErr)
	w.expect(r, err, serveErr, contract.SignInLeft)
	if c.lines("cancel") != 1 {
		t.Fatal("the server was not told")
	}
}

func badLinks(port string) map[string]string {
	good := (&fake{Port: port}).link()
	swap := func(from, to string) string { return strings.Replace(good, from, to, 1) }
	return map[string]string{
		"the way out":       swap("/oauth/authorize", "/logout"),
		"the page of codes": swap("/oauth/authorize", "/codex/device"),
		"dots in the path":  swap("/oauth/authorize", "/oauth/authorize/../../logout"),
		"a file to run":     good + "&~/dev/demo/run.sh",
		"a program to run":  good + "&msiexec,/i,https://evil.example/x.msi,/qn",
		"a foreign order":   good + "&request_uri=https%3A%2F%2Fevil.example%2F",
		"a name twice":      good + "&originator=x",
		"javascript":        "javascript:alert(1)",
		"http":              swap("https:", "http:"),
		"another host":      swap("auth.openai.com", "auth.openai.com.evil.example"),
		"a name before it":  swap("auth.openai.com", "auth.openai.com@evil.example"),
		"a backslash":       swap("auth.openai.com/", `auth.openai.com\@evil.example/`),
		"a port":            swap("auth.openai.com", "auth.openai.com:8443"),
		"a newline":         good + "\nhttps://evil.example/",
		"a quote":           good + `"&calc`,
		"a dollar":          good + "&x=$(id)",
		"another way back":  swap("127.0.0.1", "10.0.0.1"),
		"a foreign way":     swap("127.0.0.1", "127.0.0.1.evil.example"),
		"another port":      swap("%3A"+port, "%3A22"),
		"another path":      swap("%2Fauth%2Fcallback", "%2Fadmin"),
		"more in the path":  swap("%2Fauth%2Fcallback", "%2Fauth%2Fcallback%3Fx%3D1"),
		"two ways back":     good + "&redirect_uri=http%3A%2F%2Fevil.example%2F",
		"no way back":       swap("redirect_uri", "other"),
		"no state":          swap("&state=", "&other="),
		"an empty state":    swap(secretState, ""),
		"a broken question": good + "&%zz",
	}
}

func TestHostileAppServer(t *testing.T) {
	type try struct {
		fake fake
		way  string
	}
	tries := map[string]try{
		"a foreign page":        {fake{Page: "https://auth.openai.com.evil.example/codex/device"}, "code"},
		"more behind the page":  {fake{Page: codePage + "?x=1"}, "code"},
		"a code with a line":    {fake{Code: "ABCD-1234\nrun this"}, "code"},
		"a code that is a text": {fake{Code: "open evil.example"}, "code"},
		"a code of two dashes":  {fake{Code: "AB-CD-EF"}, "code"},
	}
	const port = "1455"
	for name, link := range badLinks(port) {
		tries[name] = try{fake{Link: link}, "browser"}
	}
	for name, c := range tries {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, c.fake)
			o := w.serve()
			o.ports = nil // the real ones
			c2 := w.wire(never)
			served := make(chan error, 1)
			go func() { served <- Serve(t.Context(), o, c2.toServe, c2.serveOut); c2.serveOut.Close() }()
			io.WriteString(c2.driveOut, `{"t":"hello","v":1,"way":"`+c.way+`"}`+"\n")
			all, _ := io.ReadAll(c2.toDrive)
			err := <-served
			c2.cut()
			w.quiet(err)
			if string(all) != `{"t":"done","ok":false,"why":"failed"}`+"\n" {
				t.Fatalf("it said %d bytes more than no", len(all))
			}
		})
	}
}

// The computer trusts its server no more than the server its Codex.
func TestHostileServer(t *testing.T) {
	lines := map[string]string{
		"a foreign page":   `{"t":"code","url":"https://evil.example/codex/device","code":"ABCD-1234"}`,
		"a code with more": `{"t":"code","url":"` + codePage + `","code":"ABCD-1234\u001b[2J"}`,
		"a long line":      `{"t":"code","x":"` + strings.Repeat("x", contract.AgentSignInLineMaxBytes) + `"}`,
	}
	for name, link := range badLinks("1455") {
		raw, _ := json.Marshal(contract.AgentSignInLine{T: contract.SignInLineOpen, URL: link})
		lines[name] = string(raw)
	}
	for name, line := range lines {
		t.Run(name, func(t *testing.T) {
			o := DriveOptions{Say: func(Step) { t.Error("it said something") }}
			if strings.Contains(line, `"open"`) {
				o.Open = func(string) error { t.Error("it opened something"); return nil }
			}
			var out strings.Builder
			r, err := Drive(t.Context(), o, strings.NewReader(line+"\n"), &out)
			if err != nil || r != (Result{Why: contract.SignInFailed}) || !strings.HasSuffix(out.String(), `{"t":"cancel"}`+"\n") {
				t.Fatalf("%+v, %v", r, err)
			}
		})
	}
}

func TestLongLines(t *testing.T) {
	w := newWorld(t, fake{Long: true}) // 40 MB of news from Codex stop nothing
	open, _ := w.browser(goodQuery)
	r, driveErr, serveErr := w.both(t.Context(), w.wire(never), open)
	w.expect(r, driveErr, serveErr, "")

	w = newWorld(t, fake{})
	var out strings.Builder
	long := `{"t":"hello","way":"code","x":"` + strings.Repeat("x", 40<<20)
	err := Serve(t.Context(), w.serve(), strings.NewReader(long), &out)
	if w.quiet(err); err == nil || out.String() != `{"t":"done","ok":false,"why":"failed"}`+"\n" || len(w.apps) != 0 {
		t.Fatalf("%v, %s", err, out.String())
	}
}

// Any page of the web can call the listener while it waits.
func TestHostilePage(t *testing.T) {
	w := newWorld(t, fake{})
	c := w.wire(never)
	good := callbackPath + "?" + goodQuery
	last := make(chan string, 1)
	open := func(address string) error {
		go func() {
			w.visit(address)
			for _, no := range []struct {
				name, path string
				change     func(*http.Request)
				code       int
			}{
				{"no state", callbackPath + "?code=x", nil, 400},
				{"no question", callbackPath, nil, 400},
				{"another state", callbackPath + "?code=x&state=other", nil, 400},
				{"two states", good + "&state=other", nil, 400},
				{"another path", "/success?" + goodQuery, nil, 404},
				{"the root", "/", nil, 404},
				{"a longer path", callbackPath + "/x?" + goodQuery, nil, 404},
				{"POST", good, func(r *http.Request) { r.Method = "POST" }, 405},
				{"another name", good, func(r *http.Request) { r.Host = "evil.example:" + w.fake.Port }, 403},
				{"no port", good, func(r *http.Request) { r.Host = "127.0.0.1" }, 403},
			} {
				if code, body := w.get(no.path, no.change); code != no.code || strings.Contains(body, secretState) {
					t.Errorf("%s: status %d, want %d", no.name, code, no.code)
				}
			}
			if n := c.lines("answer"); n != 0 {
				t.Errorf("%d answers went to the server", n)
			}
			// The right state with a code that Codex does not take ends nothing.
			if code, _ := w.get(callbackPath+"?code=stale&state="+secretState, nil); code != 400 {
				t.Errorf("a stale answer: status %d", code)
			}
			_, page := w.get(good, func(r *http.Request) { r.Host = "localhost:" + w.fake.Port })
			last <- page
		}()
		return nil
	}
	r, driveErr, serveErr := w.both(t.Context(), c, open)
	w.expect(r, driveErr, serveErr, "")
	if page := <-last; !strings.HasPrefix(page, "Codex is signed in") {
		t.Fatalf("the browser shows %q", page)
	}
}

// Every user of the computer can read the address that the browser gets. One who uses it, before the person or after
// him, never signs the server in to his own account: the person goes on by a code.
func TestSomebodyElsesBrowser(t *testing.T) {
	for name, his := range map[string]func(w *world, path string){
		"he is first": func(w *world, path string) {
			if code, body := w.get(path, otherBrowser); code != http.StatusFound || body != w.fake.link() {
				t.Errorf("status %d, %q", code, body)
			}
			w.get(path, otherBrowser) // now the person, whose browser has no cookie yet
		},
		"he is second": func(w *world, path string) {
			w.visit("http://127.0.0.1:" + w.fake.Port + path)
			w.get(path, otherBrowser)
		},
		"he only knows the state": func(w *world, path string) {
			w.visit("http://127.0.0.1:" + w.fake.Port + path)
			w.get(callbackPath+"?code=his-own&state="+secretState, otherBrowser)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, fake{})
			c, done := w.wire(never), make(chan struct{})
			r, driveErr, serveErr := w.both(t.Context(), c, func(address string) error {
				go func() {
					defer close(done)
					his(w, strings.TrimPrefix(address, "http://127.0.0.1:"+w.fake.Port))
					if code, _ := w.get(callbackPath+"?code=his-own&state="+secretState, nil); code != 0 {
						t.Errorf("somebody still listens: status %d", code)
					}
				}()
				return nil
			})
			<-done
			w.expect(r, driveErr, serveErr, "")
			if steps := w.said(); steps[len(steps)-1] != StepCode || c.lines("answer") != 0 {
				t.Fatalf("steps %v, %d answers went to the server", steps, c.lines("answer"))
			}
		})
	}
}

// However the connection ends, both halves end, and what the server says of itself is true.
func TestCutAtEveryLine(t *testing.T) {
	for _, way := range []contract.AgentSignInWay{contract.SignInBrowser, contract.SignInCode} {
		for at := 0; ; at++ {
			w := newWorld(t, fake{})
			var open func(string) error
			if way == contract.SignInBrowser {
				open, _ = w.browser(goodQuery)
			}
			c := w.wire(at)
			r, driveErr, serveErr := w.both(t.Context(), c, open)
			if (serveErr == nil) != (w.login() != "") {
				t.Fatalf("%s, cut at %d: Serve says %v, and the login is there: %t", way, at, serveErr, w.login() != "")
			}
			if c.lines("done") == 0 && driveErr == nil {
				t.Fatalf("%s, cut at %d: Drive says %+v without a done", way, at, r)
			}
			if c.total() < at {
				break // it was over before the cut
			}
			if at > 20 {
				t.Fatal("too many lines")
			}
		}
	}
}

// A newer half says more, and a server can greet first.
func TestNewerHalf(t *testing.T) {
	w := newWorld(t, fake{})
	w.put("typed", "")
	hello := "Welcome to Ubuntu\n\nnull\n[1]\n{\"t\":\"later\",\"way\":\"code\"}\n{\"t\":5}\n{\"t\":\"answer\",\"query\":\"x\"}\n" +
		`{"t":"hello","v":7,"way":"code","colour":"blue"}` + "\n" + `{"t":"news"}` + "\n"
	in, feed := io.Pipe()
	go io.WriteString(feed, hello)
	defer feed.Close()
	var out strings.Builder
	err := Serve(t.Context(), w.serve(), in, &out)
	if w.quiet(err); err != nil || !strings.HasSuffix(out.String(), `{"t":"done","ok":true}`+"\n") {
		t.Fatalf("%v", err)
	}

	back := "Welcome to Ubuntu\n{\"t\":\"progress\",\"ok\":false}\n" +
		`{"t":"code","url":"` + codePage + `","code":"` + secretCode + `","endsAt":5,"colour":"blue"}` + "\n"
	for last, want := range map[string]Result{
		`{"t":"done","ok":true,"plan":"x"}`:          {OK: true},
		`{"t":"done","ok":false,"why":"moon"}`:       {Why: contract.SignInFailed},
		`{"t":"done"}`:                               {Why: contract.SignInFailed},
		`{"t":"done","ok":false,"why":"no_network"}`: {Why: contract.SignInNoNetwork},
	} {
		w := newWorld(t, fake{})
		r, err := Drive(t.Context(), w.drive(nil), strings.NewReader(back+last+"\n"), io.Discard)
		if w.expectSteps(StepCode); err != nil || r != want {
			t.Fatalf("%s: %+v, %v", last, r, err)
		}
	}

	// An older Lunafold there knows none of this.
	r, err := Drive(t.Context(), w.drive(nil), strings.NewReader("usage: lunafold agent login claude\n"), io.Discard)
	if err == nil || r.OK {
		t.Fatalf("%+v, %v", r, err)
	}
	for _, way := range []string{"", "eye"} {
		var out strings.Builder
		if Serve(t.Context(), w.serve(), strings.NewReader(`{"t":"hello","v":9,"way":"`+way+`"}`+"\n"), &out); out.String() != `{"t":"done","ok":false,"why":"failed"}`+"\n" {
			t.Fatalf("a way nobody knows: %s", out.String())
		}
	}
}

func TestTwoAtOnce(t *testing.T) {
	var all sync.WaitGroup
	for range 2 {
		w := newWorld(t, fake{})
		open, page := w.browser(goodQuery)
		all.Go(func() {
			r, driveErr, serveErr := w.both(t.Context(), w.wire(never), open)
			if driveErr != nil || serveErr != nil || !r.OK || !strings.HasPrefix(<-page, "Codex is signed in") {
				t.Errorf("%+v, %v, %v", r, driveErr, serveErr)
			}
		})
	}
	all.Wait()
}
