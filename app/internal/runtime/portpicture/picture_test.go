//go:build unix

package portpicture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// lab is a stand-in browser, the folder for its pictures' folders, and what is left of both.
type lab struct {
	t           *testing.T
	links, temp string
	c           Options
}

func newLab(t *testing.T, name string) *lab {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	l := &lab{t: t, links: t.TempDir(), temp: t.TempDir()}
	program := filepath.Join(l.links, name)
	if err := os.Symlink(self, program); err != nil {
		t.Fatal(err)
	}
	l.c = Options{Browser: program, TempDir: l.temp, FetchTimeout: time.Minute, Total: time.Minute,
		LoadWait: time.Minute, QuietFor: 10 * time.Millisecond, MaxBytes: 2 << 20}
	t.Cleanup(l.nothingLeft)
	return l
}

func (l *lab) started() (all []started) {
	files, _ := filepath.Glob(filepath.Join(l.links, "started-*"))
	for _, file := range files {
		var s started
		if b, err := os.ReadFile(file); err != nil || strings.HasSuffix(file, ".new") || json.Unmarshal(b, &s) != nil {
			continue
		}
		all = append(all, s)
	}
	return all
}

// nothingLeft fails when a process of a browser runs or a folder of a picture is there.
func (l *lab) nothingLeft() {
	l.t.Helper()
	for _, s := range l.started() {
		if err := syscall.Kill(-s.Pid, 0); err == nil {
			l.t.Errorf("a process of the browser %d still runs", s.Pid)
		}
	}
	if out, err := exec.Command("ps", "-axo", "pid=,stat=,command=").Output(); err != nil {
		l.t.Error(err)
	} else {
		for line := range strings.Lines(string(out)) {
			if strings.Contains(line, l.links) {
				l.t.Errorf("still runs: %s", line)
			}
		}
	}
	if left, _ := os.ReadDir(l.temp); len(left) != 0 {
		l.t.Errorf("%d folders are left, such as %s", len(left), left[0].Name())
	}
}

// serve gives a page on the loopback and its port.
func serve(t *testing.T, h http.HandlerFunc) int {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return portOf(t, s.URL)
}

func portOf(t *testing.T, address string) int {
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func text(s string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(s)) }
}

func phone(port int) Request { return Request{Port: port, Width: 40, Height: 80, Scale: 2} }

func TestAPictureOfAPage(t *testing.T) {
	t.Setenv("LUNAFOLD_SOMETHING_SECRET", "x")
	l := newLab(t, "browser")
	l.c.LibDir = "/opt/libs"
	var asked atomic.Value
	port := serve(t, func(w http.ResponseWriter, r *http.Request) {
		asked.Store(r.URL.String())
		w.Header().Set("X-Title", " Shop\u202e\u2028and\u200b "+strings.Repeat("é", 200))
	})
	s := phone(port)
	s.Dark = true
	taker := New(l.c)
	if !taker.Ready() {
		t.Error("not ready with a program of its own")
	}
	before := time.Now()
	p, err := taker.Take(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	if asked.Load() != "/" {
		t.Errorf("asked for %v", asked.Load())
	}
	if p.Width != 80 || p.Height != 160 || p.Status != 200 || p.MimeType != "image/jpeg" || p.TakenAt.Before(before) {
		t.Errorf("got %d x %d, status %d, %s, %s", p.Width, p.Height, p.Status, p.MimeType, p.TakenAt)
	}
	if want := "Shop and " + strings.Repeat("é", contract.HardwareTextMaxChars-9); p.Title != want {
		t.Errorf("title %q", p.Title)
	}
	if picture, err := jpeg.Decode(bytes.NewReader(p.Data)); err != nil {
		t.Error(err)
	} else if r, _, _, _ := picture.At(3, 3).RGBA(); r > 0x1000 {
		t.Error("the page was not asked for its dark colours")
	}
	l.nothingLeft()

	runs := l.started()
	if len(runs) != 1 {
		t.Fatalf("%d browsers were started", len(runs))
	}
	for _, kv := range runs[0].Env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains([]string{"PATH", "HOME", "TMPDIR", "LANG", "LD_LIBRARY_PATH"}, name) {
			t.Errorf("the browser got %s", name)
		}
	}
	if !slices.Contains(runs[0].Env, "LD_LIBRARY_PATH=/opt/libs") {
		t.Error("the browser did not get its libraries")
	}
	if slices.Contains(runs[0].Args, "--no-sandbox") || slices.ContainsFunc(runs[0].Args, func(a string) bool { return strings.HasPrefix(a, "--remote-debugging-port") }) {
		t.Errorf("started with %q", runs[0].Args)
	}
}

func TestPagesThatAreNotSimple(t *testing.T) {
	elsewhere := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("X-Title", "other") })
	for name, c := range map[string]struct {
		page   http.HandlerFunc
		status int
		title  string
	}{
		"never loaded":  {text("[noload]"), 200, ""},
		"never quiet":   {text("[open]"), 200, ""},
		"a dialog":      {text("[alert]"), 200, ""},
		"an error":      {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, 500, ""},
		"another port":  {http.RedirectHandler("http://127.0.0.1:"+strconv.Itoa(elsewhere)+"/", 302).ServeHTTP, 200, "other"},
		"it moves on":   {text("[goto http://localhost:" + strconv.Itoa(elsewhere) + "/]"), 200, "other"},
		"a slow answer": {func(w http.ResponseWriter, _ *http.Request) { time.Sleep(2 * time.Second) }, 200, ""}, // longer than LoadWait
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "browser")
			l.c.LoadWait = time.Second
			p, err := New(l.c).Take(t.Context(), phone(serve(t, c.page)))
			if err != nil {
				t.Fatal(err)
			}
			if p.Status != c.status || p.Title != c.title {
				t.Errorf("status %d, title %q", p.Status, p.Title)
			}
		})
	}
}

// A message longer than any that is needed is not kept, and those after it count.
func TestAPageThatMakesLongMessages(t *testing.T) {
	l := newLab(t, "browser")
	l.c.Total = 30 * time.Second // before LoadWait: this request without an end would hold the picture up until then
	if _, err := New(l.c).Take(t.Context(), phone(serve(t, text("[long]")))); err != nil {
		t.Error(err)
	}
}

func TestHere(t *testing.T) {
	for address, want := range map[string]bool{
		"http://localhost:3000/":              true,
		"https://localhost/":                  true,
		"http://127.0.0.1:3000/":              true,
		"http://[::1]:3000/":                  true,
		"http://0.0.0.0:3000/":                true,
		"http://[::]:3000/":                   true,
		"http://shop.localhost:3000/a?b":      true,
		"http://localhost.example.com:3000/":  false,
		"http://notlocalhost:3000/":           false,
		"http://localhost@example.com/":       false,
		"http://example.com/http://localhost": false,
		"http://127.0.0.1.example.com/":       false,
		"http://192.168.1.2:3000/":            false,
		"file:///etc/passwd":                  false,
		"http://%zz/":                         false,
	} {
		if got := here(address); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
}

func TestThePageStaysOnThisMachine(t *testing.T) {
	for name, page := range map[string]http.HandlerFunc{
		"redirect": http.RedirectHandler("http://192.0.2.1/", 302).ServeHTTP,
		"script":   text("[goto http://localhost.example.com:3000/]"),
	} {
		t.Run(name, func(t *testing.T) {
			// The stand-in asks only after it was told to go on, so a wrong answer would be another error.
			if _, err := New(newLab(t, "browser").c).Take(t.Context(), phone(serve(t, page))); !errors.Is(err, ErrAway) {
				t.Errorf("got %v", err)
			}
		})
	}
}

func TestNoPage(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := closed.Addr().(*net.TCPAddr).Port
	closed.Close()
	l := newLab(t, "browser")
	if _, err := New(l.c).Take(t.Context(), phone(port)); !errors.Is(err, ErrClosed) {
		t.Errorf("a closed port: %v", err)
	}
	if n := len(l.started()); n != 0 {
		t.Errorf("%d browsers were started for a closed port", n)
	}

	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	go func() {
		for {
			conn, err := other.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte("-ERR unknown command\r\n"))
			conn.Close()
		}
	}()
	if _, err := New(l.c).Take(t.Context(), phone(other.Addr().(*net.TCPAddr).Port)); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("another protocol: %v", err)
	}
}

func TestABrowserThatFails(t *testing.T) {
	for _, c := range []struct {
		name, page string
		limit      time.Duration
		want       error
	}{
		{"broken", "", time.Minute, ErrBrowser},
		{"browser", "[crash]", time.Minute, ErrBrowser},
		{"deaf", "", 500 * time.Millisecond, ErrSlow},
		{"browser", "[hang]", 3 * time.Second, ErrSlow},
	} {
		t.Run(c.name+c.page, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, c.name)
			l.c.Total = c.limit
			taker := New(l.c)
			if _, err := taker.Take(t.Context(), phone(serve(t, text(c.page)))); !errors.Is(err, c.want) {
				t.Errorf("got %v", err)
			}
			l.nothingLeft()
			if len(l.started()) > 1 {
				t.Errorf("started %d times", len(l.started()))
			}
		})
	}
	l := newLab(t, "browser")
	l.c.Browser = filepath.Join(l.links, "missing")
	if _, err := New(l.c).Take(t.Context(), phone(serve(t, text("")))); !errors.Is(err, ErrBrowser) {
		t.Errorf("no such program: %v", err)
	}
}

func TestNoSandboxIsRemembered(t *testing.T) {
	l := newLab(t, "nosandbox")
	taker := New(l.c)
	port := serve(t, text(""))
	for range 2 {
		if _, err := taker.Take(t.Context(), phone(port)); err != nil {
			t.Fatal(err)
		}
	}
	without := 0
	for _, s := range l.started() {
		if slices.Contains(s.Args, "--no-sandbox") {
			without++
		}
	}
	if all := len(l.started()); all != 3 || without != 2 {
		t.Errorf("%d starts, %d of them without the sandbox", all, without)
	}
}

func TestThePictureIsNeverTooLarge(t *testing.T) {
	l := newLab(t, "browser")
	port := serve(t, text("[noise]"))
	l.c.MaxBytes = 1 << 30
	s := Request{Port: port, Width: 200, Height: 400, Scale: 2}
	full, err := New(l.c).Take(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	l.c.MaxBytes = int64(len(full.Data)) * 3 / 4
	if p, err := New(l.c).Take(t.Context(), s); err != nil || p.Width != 400 || int64(len(p.Data)) > l.c.MaxBytes {
		t.Errorf("a lower quality: %d wide, %d bytes, %v", p.Width, len(p.Data), err)
	}
	l.c.MaxBytes = int64(len(full.Data)) / 5
	if p, err := New(l.c).Take(t.Context(), s); err != nil || p.Width != 200 || p.Height != 400 || int64(len(p.Data)) > l.c.MaxBytes {
		t.Errorf("half the scale: %d wide, %d bytes, %v", p.Width, len(p.Data), err)
	}
	l.c.MaxBytes = 500
	if _, err := New(l.c).Take(t.Context(), s); !errors.Is(err, ErrTooLarge) {
		t.Errorf("got %v", err)
	}
}

func TestOnePictureAtATime(t *testing.T) {
	l := newLab(t, "browser")
	taker := New(l.c)
	arrived, goOn := make(chan struct{}, 2), make(chan struct{})
	port := serve(t, func(http.ResponseWriter, *http.Request) {
		arrived <- struct{}{}
		<-goOn
	})
	first := make(chan error, 1)
	go func() {
		_, err := taker.Take(t.Context(), phone(port))
		first <- err
	}()
	<-arrived
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := taker.Take(ctx, phone(port)); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the second call: %v", err)
	}
	if n := len(l.started()); n != 1 {
		t.Errorf("%d browsers at once", n)
	}
	close(goOn)
	if err := <-first; err != nil {
		t.Error(err)
	}
	if _, err := taker.Take(t.Context(), phone(port)); err != nil {
		t.Errorf("the next one: %v", err)
	}
}

// A process that left the browser's group ends too when the browser has a user of its own.
func TestEveryProcessOfTheBrowsersUserEnds(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("only root can give the browser a user of its own")
	}
	l := newLab(t, "leaver")
	// That user gets neither at this test's folders nor at the program behind the link: go test keeps it for root alone.
	program, err := os.ReadFile(l.c.Browser)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(l.c.Browser), os.WriteFile(l.c.Browser, program, 0o755), os.Chmod(l.links, 0o777),
		os.Chmod(l.temp, 0o755), os.Chmod(filepath.Dir(l.links), 0o755)); err != nil {
		t.Fatal(err)
	}
	l.c.User = &User{UID: 64000, GID: 64000}
	if _, err := New(l.c).Take(t.Context(), phone(serve(t, text("")))); err != nil {
		t.Error(err)
	}
	if len(l.started()) != 1 {
		t.Error("the browser left no note, so nobody looks for its processes")
	}
}

func TestNothingIsLeftOfCancelledCalls(t *testing.T) {
	l := newLab(t, "browser")
	taker := New(l.c)
	began := time.Now()
	if _, err := taker.Take(t.Context(), phone(serve(t, text("")))); err != nil {
		t.Fatal(err)
	}
	whole := time.Since(began) // on this machine
	port := serve(t, text("[open]"))
	for i := range 100 {
		ctx, cancel := context.WithCancel(t.Context())
		// Some end before the browser runs, most while it opens the page or waits on it.
		time.AfterFunc(rand.N(2*whole), cancel)
		if _, err := taker.Take(ctx, phone(port)); !errors.Is(err, context.Canceled) {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	l.nothingLeft()
	if n := len(l.started()); n < 20 {
		t.Errorf("only %d browsers got as far as their start", n)
	}
}

func TestARequestThatCannotBe(t *testing.T) {
	good := Request{Port: 3000, Width: 1, Height: 1, Scale: 1}
	for name, change := range map[string]func(*Request){
		"port":      func(s *Request) { s.Port = 0 },
		"high port": func(s *Request) { s.Port = 65536 },
		"no width":  func(s *Request) { s.Width = 0 },
		"no scale":  func(s *Request) { s.Scale = 0 },
	} {
		s := good
		change(&s)
		known := new(contract.Error)
		if _, err := New(Options{}).Take(t.Context(), s); !errors.As(err, &known) || known.Code != contract.CodeInvalidRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := good.check(); err != nil {
		t.Error(err)
	}
}

func TestEveryErrorHasACodeOfItsOwn(t *testing.T) {
	seen := map[string]bool{}
	for _, err := range []error{ErrUnsupported, ErrFetch, ErrNoRoom, ErrClosed, ErrNoAnswer, ErrAway, ErrSlow, ErrBrowser, ErrTooLarge} {
		known := new(contract.Error)
		if !errors.As(err, &known) {
			t.Fatalf("%v is no contract.Error", err)
		}
		if _, ok := contract.ErrorCodes[known.Code]; !ok {
			t.Errorf("%s is not in the contract", known.Code)
		}
		reason, _ := known.Details["reason"].(string)
		key := string(known.Code) + " " + reason
		if seen[key] {
			t.Errorf("two errors with %s", key)
		}
		seen[key] = true
	}
}
