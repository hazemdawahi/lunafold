package portpicture

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var (
	errStart     = errors.New("the browser did not start")
	errNoSandbox = errors.New("the browser has no sandbox here")
	errEnded     = errors.New("the browser ended")
)

// messageMaxBytes is the longest message of the browser that is read. The largest that is needed is a picture in base64.
const messageMaxBytes = 16 << 20

// browser is one running browser. It takes and gives DevTools messages over two pipes, never over a port.
type browser struct {
	cmd      *exec.Cmd
	user     *User
	dir      string // its home, profile and temporary files
	to, from *os.File
	messages chan []byte // closed when the browser is gone
	closed   chan struct{}
	said     head
}

// head keeps the first bytes that are written to it.
type head struct{ bytes.Buffer }

func (h *head) Write(b []byte) (int, error) {
	h.Buffer.Write(b[:min(len(b), max(0, 8192-h.Len()))])
	return len(b), nil
}

// pictureFolder is how the name of a picture's folder begins.
const pictureFolder = "lunafold-picture-"

func (t *Taker) start(ctx context.Context, program string) (*browser, error) {
	dir, err := os.MkdirTemp(t.o.TempDir, pictureFolder)
	if err != nil {
		return nil, err
	}
	b := &browser{user: t.o.User, dir: dir, messages: make(chan []byte), closed: make(chan struct{})}
	fail := func(err error, files ...*os.File) (*browser, error) {
		for _, f := range files {
			f.Close()
		}
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	if err := giveTo(dir, t.o.User); err != nil {
		return fail(err)
	}
	hears, to, err := os.Pipe()
	if err != nil {
		return fail(err)
	}
	from, says, err := os.Pipe()
	if err != nil {
		return fail(err, hears, to)
	}
	b.to, b.from = to, from
	b.cmd = exec.Command(program, "--remote-debugging-pipe", "--user-data-dir="+dir, "--no-first-run",
		"--disable-dev-shm-usage", "--hide-scrollbars", "--mute-audio", "--block-new-web-contents")
	if t.noSandbox {
		b.cmd.Args = append(b.cmd.Args, "--no-sandbox")
	}
	b.cmd.Dir = dir
	b.cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + dir, "TMPDIR=" + dir, "LANG=C.UTF-8"}
	if t.o.LibDir != "" {
		b.cmd.Env = append(b.cmd.Env, "LD_LIBRARY_PATH="+t.o.LibDir)
	}
	b.cmd.ExtraFiles = []*os.File{hears, says} // 3 and 4, as the browser expects them
	b.cmd.Stderr = &b.said
	b.cmd.WaitDelay = 2 * time.Second
	asUser(b.cmd, t.o.User)
	if err := b.cmd.Start(); err != nil {
		return fail(err, hears, to, from, says)
	}
	hears.Close()
	says.Close()
	if end, ok := ctx.Deadline(); ok {
		_ = to.SetWriteDeadline(end)
	}
	go b.read()
	return b, nil
}

// read passes the messages on. A page can make one as long as it likes, such as one about a request for a "data:" address:
// what is longer than messageMaxBytes is dropped.
func (b *browser) read() {
	defer close(b.messages)
	in := bufio.NewReaderSize(b.from, 64<<10)
	for {
		var text []byte
		size := 0
		for whole := false; !whole; {
			part, err := in.ReadSlice(0)
			if err != nil && err != bufio.ErrBufferFull {
				return
			}
			whole = err == nil
			if size += len(part); size <= messageMaxBytes {
				text = append(text, part...)
			} else {
				text = nil
			}
		}
		if text == nil {
			continue
		}
		select {
		case b.messages <- text[:len(text)-1]:
		case <-b.closed:
			return
		}
	}
}

// close ends the browser with all its processes and deletes its folder.
func (b *browser) close() error {
	killGroup(b.cmd)
	endUser(b.user)
	close(b.closed)
	b.to.Close()
	b.from.Close()
	return os.RemoveAll(b.dir)
}

type params map[string]any

type message struct {
	ID     int
	Method string
	Params json.RawMessage
	Result json.RawMessage
	Error  *struct{ Message string }
}

// page is the one page of a browser. One goroutine uses it: whoever waits for an answer handles the events before it.
type page struct {
	ctx     context.Context
	b       *browser
	sent    int    // the number of the last command
	target  string // the page, and its main frame
	session string

	loaded  bool
	open    map[string]bool // its requests without an end
	last    time.Time       // of a request's start or end, or the load
	leaving string          // the request for the next page of the main frame, while it has no answer
	since   time.Time       // of leaving
	waited  time.Duration   // for such answers
	status  int
}

func (p *page) send(method string, args any) error {
	p.sent++
	text, err := json.Marshal(struct {
		ID        int    `json:"id"`
		Method    string `json:"method"`
		Params    any    `json:"params"`
		SessionID string `json:"sessionId,omitempty"`
	}{p.sent, method, args, p.session})
	if err != nil {
		return err
	}
	if _, err := p.b.to.Write(append(text, 0)); err != nil {
		return errEnded
	}
	return nil
}

// call sends a command and reads its answer into result, which may be nil.
func (p *page) call(method string, args, result any) error {
	if err := p.send(method, args); err != nil {
		return err
	}
	for id := p.sent; ; {
		m, err := p.next(nil)
		if err != nil {
			return err
		}
		if m.ID != id {
			continue
		}
		if m.Error != nil {
			return errors.New(method + ": " + m.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(m.Result, result)
	}
}

// next returns the browser's next message, an event after it was handled, or nil at wake.
func (p *page) next(wake <-chan time.Time) (*message, error) {
	select {
	case <-p.ctx.Done():
		return nil, p.ctx.Err()
	case <-wake:
		return nil, nil
	case text, ok := <-p.b.messages:
		if !ok {
			return nil, errEnded
		}
		m := new(message)
		if err := json.Unmarshal(text, m); err != nil {
			return nil, err
		}
		if m.Method == "" {
			return m, nil
		}
		return m, p.event(m)
	}
}

func (p *page) event(m *message) error {
	var e struct {
		RequestID string
		FrameID   string
		Type      string
		ErrorText string
		Request   struct{ URL string }
		Response  struct{ Status int }
		Frame     struct{ ID string }
	}
	if err := json.Unmarshal(m.Params, &e); err != nil {
		return err
	}
	switch m.Method {
	case "Page.javascriptDialogOpening":
		return p.send("Page.handleJavaScriptDialog", params{"accept": false})
	case "Fetch.requestPaused":
		if e.FrameID == p.target && !here(e.Request.URL) {
			return ErrAway // the browser ends with this request unsent
		}
		return p.send("Fetch.continueRequest", params{"requestId": e.RequestID})
	case "Page.frameNavigated":
		if e.Frame.ID == p.target {
			p.loaded = false
			clear(p.open) // those of the page before
		}
	case "Page.loadEventFired":
		p.loaded = true
		p.last = time.Now()
	case "Network.requestWillBeSent":
		if e.Type != "EventSource" { // it stays open on purpose, as a socket does
			p.open[e.RequestID] = true
			p.last = time.Now()
		}
		if e.Type == "Document" && e.FrameID == p.target && p.leaving != e.RequestID { // the same again: a redirect
			p.leaving, p.since = e.RequestID, time.Now()
		}
	case "Network.responseReceived":
		if e.RequestID == p.leaving {
			p.status = e.Response.Status
			p.arrived()
		}
	case "Network.loadingFinished", "Network.loadingFailed":
		delete(p.open, e.RequestID)
		p.last = time.Now()
		if e.RequestID == p.leaving {
			p.arrived()
			if e.ErrorText != "net::ERR_ABORTED" { // that one: the page stays, or goes elsewhere
				return netError(e.ErrorText)
			}
		}
	}
	return nil
}

func (p *page) arrived() {
	p.leaving = ""
	p.waited += time.Since(p.since)
}

// here reports whether an address is on this machine.
func here(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0", "::":
		return true
	}
	return strings.HasSuffix(u.Hostname(), ".localhost")
}

// netError says what an error of the browser's network means for the page; nil when there is something to see.
func netError(text string) error {
	switch text {
	case "", "net::ERR_HTTP_RESPONSE_CODE_FAILURE": // an error of the server without a text: the browser shows its own
		return nil
	case "net::ERR_CONNECTION_REFUSED":
		return ErrClosed
	}
	return ErrNoAnswer
}

// attach opens an empty page and listens to it.
func (p *page) attach() error {
	var made struct{ BrowserContextID, TargetID, SessionID string }
	// What a page stores in a context of its own stays in the browser's memory, and off the disk.
	if err := p.call("Target.createBrowserContext", params{}, &made); err != nil {
		return err
	}
	own := made.BrowserContextID
	if err := p.call("Target.createTarget", params{"url": "about:blank", "browserContextId": own}, &made); err != nil {
		return err
	}
	p.target = made.TargetID
	if err := p.call("Browser.setDownloadBehavior", params{"behavior": "deny", "browserContextId": own}, nil); err != nil {
		return err
	}
	if err := p.call("Target.attachToTarget", params{"targetId": p.target, "flatten": true}, &made); err != nil {
		return err
	}
	p.session = made.SessionID
	if err := p.call("Page.enable", params{}, nil); err != nil {
		return err
	}
	// 1: the messages do not repeat what a page sends. 0 would be all of it.
	if err := p.call("Network.enable", params{"maxPostDataSize": 1}, nil); err != nil {
		return err
	}
	return p.call("Fetch.enable", params{"patterns": []params{{"resourceType": "Document"}}}, nil)
}

// navigate opens the address and returns when its server answered, however long that takes.
func (p *page) navigate(address string) error {
	var went struct{ ErrorText string }
	if err := p.call("Page.navigate", params{"url": address}, &went); err != nil {
		return err
	}
	return netError(went.ErrorText)
}

// settle waits until the page is loaded and made no request for quiet, at most wait. The time that a server needs to answer
// for another page of the main frame, as after a sign-in check, does not count.
func (p *page) settle(wait, quiet time.Duration) error {
	limit := time.Now().Add(wait)
	p.waited = 0
	for {
		var wake <-chan time.Time
		if p.leaving == "" {
			until := limit.Add(p.waited)
			if calm := p.last.Add(quiet); p.loaded && len(p.open) == 0 && calm.Before(until) {
				until = calm
			}
			left := time.Until(until)
			if left <= 0 {
				return nil
			}
			wake = time.After(left)
		}
		if _, err := p.next(wake); err != nil {
			return err
		}
	}
}

func (p *page) title() (string, error) {
	var about struct{ TargetInfo struct{ Title, URL string } }
	if err := p.call("Target.getTargetInfo", params{"targetId": p.target}, &about); err != nil {
		return "", err
	}
	title := about.TargetInfo.Title
	if title == strings.TrimSuffix(strings.TrimPrefix(about.TargetInfo.URL, "http://"), "/") { // the page has none
		return "", nil
	}
	return contract.HardwareText(title), nil
}
