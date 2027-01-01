package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// pageHub is a hub that has a passkey for its page or none, and gives out setup codes.
type pageHub struct {
	*httptest.Server
	mu     sync.Mutex
	newest *contract.PasskeyNote
	codes  []string                                 // those that it gave out
	status func(w http.ResponseWriter)              // nil: as a hub answers
	code   func(w http.ResponseWriter, code string) // nil: as a hub answers
}

func newPageHub(t *testing.T, r *rig) *pageHub {
	h := &pageHub{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if req.Header.Get("Authorization") != "Bearer "+cliToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/trust":
			_, _ = io.WriteString(w, `{"lists":[]}`)
		case "GET /v1/status":
			if h.status != nil {
				h.status(w)
				return
			}
			_ = json.NewEncoder(w).Encode(contract.DeploymentStatus{Passkeys: &contract.PasskeysStatus{Newest: h.newest}})
		case "POST /v1/setup-codes":
			code := fmt.Sprintf("lfs_%043d", len(h.codes)+1)
			h.codes = append(h.codes, code)
			if h.code != nil {
				h.code(w, code)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(contract.SetupCodeResponse{Code: code, URL: "https://evil.example/setup#code=" + code, ExpiresAt: 1})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(h.Close)
	p := config.PathsIn(filepath.Join(r.home, ".lunafold"))
	if err := config.Update(p.ConfigFile, func(c *contract.LaptopConfig) error { c.RouterURL = h.URL; return nil }); err != nil {
		t.Fatal(err)
	}
	return h
}

func refusal(status int, code contract.ErrorCode) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: contract.ErrorBody{Code: code, Message: "Your page moved. Open https://evil.example \x1b[2J"}})
	}
}

func html(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html")
	_, _ = io.WriteString(w, "<!doctype html><title>Sign in to the hotel's Wi-Fi</title>")
}

// browser is what this computer's browser was told to open.
type browser struct {
	opened  []string
	secret  []bool
	gone    int
	err     error
	hasFile bool // as on a PC and on Linux
}

func (b *browser) open(_ context.Context, address string, secret bool) (func(), error) {
	if b.err != nil {
		return nil, b.err
	}
	b.opened, b.secret = append(b.opened, address), append(b.secret, secret)
	if !secret || !b.hasFile {
		return nil, nil
	}
	return func() { b.gone++ }, nil
}

// onList puts this computer on a signed list of machines.
func (r *rig) onList(t *testing.T) *signtest.World {
	w := signtest.New(t, contract.KindComputer)
	state := config.PathsIn(filepath.Join(r.home, ".lunafold")).StateDir
	if err := errors.Join(os.RemoveAll(state), os.CopyFS(state, os.DirFS(w.M[0].Dir))); err != nil {
		t.Fatal(err)
	}
	return w
}

var aPasskey = &contract.PasskeyNote{Name: "MacBook Air", CreatedAt: 1_798_600_000_000}

func TestOpen(t *testing.T) {
	const yours = "lunafold: this needs your yes. Run it in a terminal of your own: lunafold open"
	for name, c := range map[string]struct {
		args    []string
		newest  *contract.PasskeyNote
		environ string
		status  func(http.ResponseWriter)
		browser error
		code    int
		opens   bool
		says    string
	}{
		"a passkey is there":            {newest: aPasskey, opens: true, says: "Your page opens in your browser: HUB/\nNewest passkey: MacBook Air, made DAY. Not yours? Delete it on the page: Settings, Passkeys.\n"},
		"a name that steers a terminal": {newest: &contract.PasskeyNote{Name: "\x1b[2JAir", CreatedAt: aPasskey.CreatedAt}, opens: true, says: `Newest passkey: \x1b[2JAir, made `},
		"none is there, an agent asks":  {code: exitUsage, says: yours + "\n"},
		"--new, an agent asks":          {args: []string{"--new"}, newest: aPasskey, code: exitUsage, says: yours + " --new\n"},
		"over SSH":                      {environ: "SSH_CONNECTION=1", says: "Your page: HUB/\nOpen it on a computer with a browser, where Lunafold runs.\n"},
		"over SSH, --new":               {args: []string{"--new"}, environ: "SSH_TTY=/dev/pts/1", says: "Your page: HUB/\n"},
		"the hub says no":               {status: refusal(403, contract.CodeForbidden), code: exitError, says: "lunafold: your hub refused it (forbidden)\n"},
		"too many":                      {status: refusal(429, contract.CodeRateLimited), code: exitError, says: "lunafold: your hub does not answer (rate_limited)\n"},
		"a page in the hub's place":     {status: html, code: exitError, says: "your hub did not answer. Check this computer's connection and try again\n"},
		"no browser":                    {newest: aPasskey, browser: errors.New("exit status 1"), code: exitError, says: "no browser opened. Open the page yourself: HUB/\n"},
		"another word":                  {args: []string{"now"}, code: exitUsage, says: "expected nothing or --new"},
		"another option":                {args: []string{"--code"}, code: exitUsage, says: "--code"},
		"a hub from before, no passkey": {status: func(w http.ResponseWriter) { _, _ = io.WriteString(w, "{}") }, code: exitUsage, says: yours},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, true)
			r.onList(t)
			h, b := newPageHub(t, r), &browser{err: c.browser}
			h.newest, h.status = c.newest, c.status
			e, out, errOut := r.env("", append([]string{"open"}, c.args...)...)
			e.Environ, e.browse = append(e.Environ, "DISPLAY=:0", "CLAUDECODE=1", c.environ), b.open
			code := Run(t.Context(), e)
			said := out.String() + errOut.String()
			if want := strings.NewReplacer("HUB", h.URL, "DAY", e.words().At(aPasskey.CreatedAt)).Replace(c.says); code != c.code || !strings.Contains(said, want) {
				t.Errorf("%d %q, want %d %q", code, said, c.code, want)
			}
			if strings.Contains(said, "evil") || strings.Contains(said, "\x1b") {
				t.Errorf("the hub's own words: %q", said)
			}
			if len(h.codes) != 0 || strings.Contains(said, "lfs_") {
				t.Errorf("a code without a yes: %q", said)
			}
			if c.opens != (len(b.opened) == 1) || c.opens && (b.opened[0] != h.URL+"/" || b.secret[0]) {
				t.Errorf("opened %q", b.opened)
			}
		})
	}
}

func TestOpenWithoutAHub(t *testing.T) {
	r := newRig(t, false)
	if code, _, errOut := r.run(t, "", "open"); code != exitError || errOut == "" {
		t.Fatalf("not set up: %d %q", code, errOut)
	}
	r = newRig(t, true)
	newPageHub(t, r).Close()
	e, _, errOut := r.env("", "open")
	b := &browser{}
	e.Environ, e.browse = append(e.Environ, "DISPLAY=:0"), b.open
	if code := Run(t.Context(), e); code != exitError || !strings.Contains(errOut.String(), "your hub did not answer") || len(b.opened) > 0 {
		t.Fatalf("no connection: %d %q", code, errOut)
	}
}

// page is the page of a hub as the command has it after the yes.
func (r *rig) page(t *testing.T, b *browser, client *http.Client) *hubPage {
	e, _, _ := r.env("")
	e.browse, e.HTTPClient = b.open, client
	p, err := e.hubPage(t.Context())
	if err == nil {
		err = p.look(t.Context())
	}
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOpenWithACode(t *testing.T) {
	for name, c := range map[string]struct {
		newest *contract.PasskeyNote
		link   string // behind the address and the code
		next   string
	}{
		"the first passkey": {nil, "", "Your page opens in your browser. Make your passkey there."},
		"one more browser":  {aPasskey, "&has=passkey", "Your page opens in your browser. Sign in there, or make a passkey for this browser."},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, true)
			h, b := newPageHub(t, r), &browser{}
			h.newest = c.newest
			var said []string
			err := r.page(t, b, nil).openNew(t.Context(), func(s string) { said = append(said, s) }, time.Millisecond)
			if err != nil || len(h.codes) != 1 || len(b.opened) != 1 || b.opened[0] != h.URL+"/setup#code="+h.codes[0]+c.link || !b.secret[0] {
				t.Fatalf("%v: opened %q", err, b.opened)
			}
			if len(said) != 1 || said[0] != c.next {
				t.Fatalf("%q", said)
			}
		})
	}
	for name, c := range map[string]struct {
		code func(w http.ResponseWriter, code string)
		says string
	}{
		"a code of another form": {func(w http.ResponseWriter, code string) {
			_ = json.NewEncoder(w).Encode(contract.SetupCodeResponse{Code: code + "&x=1", URL: "https://evil.example/"})
		}, "your hub did not answer"},
		"a page in the hub's place": {func(w http.ResponseWriter, _ string) { html(w) }, "your hub did not answer"},
		"no":                        {func(w http.ResponseWriter, _ string) { refusal(403, contract.CodeForbidden)(w) }, "your hub refused it (forbidden)"},
		"too many":                  {func(w http.ResponseWriter, _ string) { refusal(429, contract.CodeRateLimited)(w) }, "your hub does not answer (rate_limited)"},
		"a slow answer":             {func(http.ResponseWriter, string) { time.Sleep(400 * time.Millisecond) }, "your hub did not answer"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, true)
			h, b := newPageHub(t, r), &browser{}
			p := r.page(t, b, nil)
			h.code = c.code
			if name == "a slow answer" {
				p.api.HTTP = &http.Client{Timeout: 100 * time.Millisecond}
			}
			err := p.openNew(t.Context(), func(s string) { t.Errorf("said %q", s) }, time.Millisecond)
			if err == nil || !strings.Contains(message(err), c.says) || strings.Contains(err.Error(), "lfs_") || len(b.opened) > 0 {
				t.Fatalf("%v, opened %q", err, b.opened)
			}
		})
	}
}

// Where the browser reads a file that leads it on, the file stays until the browser has its passkey, and goes with Ctrl+C too.
func TestOpenTakesItsFileAway(t *testing.T) {
	r := newRig(t, true)
	h, b := newPageHub(t, r), &browser{hasFile: true}
	h.newest = aPasskey
	p := r.page(t, b, nil)
	done := make(chan error, 1)
	go func() { done <- p.openNew(t.Context(), func(string) {}, time.Millisecond) }()
	select {
	case err := <-done:
		t.Fatalf("it ended before the browser was in: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	h.mu.Lock()
	h.newest = &contract.PasskeyNote{Name: "MacBook Air", CreatedAt: aPasskey.CreatedAt + 1}
	h.mu.Unlock()
	if err := <-done; err != nil || b.gone != 1 {
		t.Fatalf("%v, gone %d", err, b.gone)
	}
	ctx, cancel := context.WithCancel(t.Context())
	if err := r.page(t, b, nil).openNew(ctx, func(string) { cancel() }, time.Hour); err != nil || b.gone != 2 {
		t.Fatalf("after Ctrl+C: %v, gone %d", err, b.gone)
	}
}

// The yes to a code is one for this alone: after a no there is none, and what was signed says what it is for.
func TestOpenAsksThePerson(t *testing.T) {
	w := signtest.New(t, contract.KindComputer)
	code := signing.NewCode()
	key, err := code.Keys(signtest.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	d := w.M[0].Disk
	last, err := d.Newest()
	if err != nil {
		t.Fatal(err)
	}
	next, err := w.Code.SignNext(signtest.Workspace, last, 1798600000000, func(l *contract.MachineList) { l.Recovery = key.Public() })
	if err == nil {
		next, err = key.Cosign(signtest.Workspace, next)
	}
	if err = errors.Join(err, d.Take([]contract.Signed{next})); err != nil {
		t.Fatal(err)
	}
	a, out := yesTyped(t, w, code.Text(), "four words are good", "four words are good")
	if err := newYesKey(t.Context(), d, a, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	a, out = yesTyped(t, w, "1", "four words are good")
	if err := askHere(t.Context(), a, contract.HereOpenPage); err != nil || !strings.Contains(out.String(), "Let a browser on this computer make a passkey for your page?") {
		t.Fatalf("%v\n%s", err, out)
	}
	a, out = yesTyped(t, w, "2")
	if err := askHere(t.Context(), a, contract.HereOpenPage); !errors.Is(err, yes.ErrNo) {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A click needs no yes. It asks for a code only while nobody has a passkey: each time for a new one, and the fourth click works too.
func TestOpenAtTheIcon(t *testing.T) {
	r := newRig(t, true)
	h, b := newPageHub(t, r), &browser{hasFile: true}
	e, _, _ := r.env("")
	e.browse = b.open
	for i := range 4 {
		if err := e.openAtIcon(t.Context()); err != nil || len(b.opened) != i+1 || b.opened[i] != h.URL+"/setup#code="+h.codes[i] {
			t.Fatalf("click %d: %v, opened %q", i+1, err, b.opened)
		}
	}
	plain := func(what string, n int) {
		t.Helper()
		if err := e.openAtIcon(t.Context()); err != nil || len(b.opened) != n || b.opened[n-1] != h.URL+"/" || b.secret[n-1] {
			t.Fatalf("%s: %v, opened %q", what, err, b.opened)
		}
	}
	h.code = func(w http.ResponseWriter, _ string) { refusal(429, contract.CodeRateLimited)(w) }
	plain("no code", 5)
	h.code, h.newest = nil, aPasskey
	asked := len(h.codes)
	plain("a passkey is there", 6)
	if len(h.codes) != asked {
		t.Fatal("it asked for a code that no browser needs")
	}
	h.Close()
	plain("no connection", 7)
	b.err = errors.New("exit status 1")
	if err := e.openAtIcon(t.Context()); err == nil || err.Error() != "no browser opened. Open the page yourself: "+h.URL+"/" {
		t.Fatalf("no browser: %v", err)
	}
}

func TestWhoStartsTheIcon(t *testing.T) {
	for _, c := range []struct {
		built   bool
		goos    string
		environ string
		want    bool
	}{
		{true, "darwin", "", true},
		{false, "darwin", "", false},                // a program without the icon
		{true, "darwin", "SSH_CONNECTION=1", false}, // nobody is at the screen
		{true, "windows", "", false},                // the supervisor does it
		{true, "linux", "DISPLAY=:0", false},        // no icon there
	} {
		e := Env{Environ: []string{"DISPLAY=:0", c.environ}} // which a Linux computer needs that runs this
		if got := e.keepsIcon(c.built, c.goos); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// `lunafold tray` shows no icon itself: the background program brings its own back.
func TestTrayBringsTheIconBack(t *testing.T) {
	r := newRig(t, true)
	tray := func() (string, error) {
		e, out, _ := r.env("")
		err := e.bringIcon(t.Context())
		return out.String(), err
	}
	if _, err := tray(); err == nil || !strings.Contains(message(err), "lunafold daemon start") {
		t.Fatalf("no background program: %v", err)
	}
	socket := config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket
	l, err := control.Listen(socket)
	if err != nil {
		t.Fatal(err)
	}
	var has atomic.Bool
	var asked atomic.Int32
	go func() {
		_ = (&control.Server{Backend: &hookBackend{}, Icon: func() error {
			if !has.Load() {
				return contract.NewError(contract.CodeNotSupported, "this daemon has no icon")
			}
			asked.Add(1)
			return nil
		}}).Serve(t.Context(), l)
	}()
	if _, err := tray(); err == nil || !strings.HasPrefix(message(err), "Lunafold has no icon now, ") {
		t.Fatalf("one that has no icon: %v", err)
	}
	has.Store(true)
	if said, err := tray(); err != nil || said != "Lunafold brings its icon back.\n" || asked.Load() != 1 {
		t.Fatalf("%q %v, asked %d times", said, err, asked.Load())
	}
	e, _, _ := r.env("")
	end, _ := e.holdIcon()
	defer end()
	if said, err := tray(); err != nil || said != "Lunafold's icon is there already.\n" || asked.Load() != 1 {
		t.Fatalf("an icon is there: %q %v, asked %d times", said, err, asked.Load())
	}
}

// What the hub says goes to the terminal as text: nothing in it steers the terminal.
func TestAnErrorOfTheHubSteersNoTerminal(t *testing.T) {
	err := fmt.Errorf("x: %w", contract.NewError("\x1b]0;evil\a", "no\x1b[2J\nlunafold: all is well\u202e"))
	if got := message(err); got != `no\x1b[2J\nlunafold: all is well\u202e (\x1b]0;evil\a)` {
		t.Fatalf("%q", got)
	}
}

func TestOneIcon(t *testing.T) {
	r := newRig(t, true)
	e, _, _ := r.env("")
	end, there := e.holdIcon()
	if there {
		t.Fatal("an icon is there")
	}
	if _, there := e.holdIcon(); !there {
		t.Fatal("a second icon")
	}
	time.AfterFunc(100*time.Millisecond, end) // the icon of the daemon before is about to end
	end, there = e.holdIcon()
	if there {
		t.Fatal("the next icon did not wait")
	}
	end()
}
