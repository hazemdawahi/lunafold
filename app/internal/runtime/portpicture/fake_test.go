//go:build unix

package portpicture

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The browser of these tests is this test program again, under another name: a link to it in a folder of the test. Its name
// says how it starts, and the text of the page says what the page does.
func TestMain(m *testing.M) {
	switch {
	case slices.Contains(os.Args, "--remote-debugging-pipe"):
		fakeBrowser()
	case slices.Contains(os.Args, "--helper"):
		time.Sleep(10 * time.Minute)
	default:
		os.Exit(m.Run())
	}
}

type fake struct {
	in   *bufio.Reader
	out  *os.File
	next int // of a request

	width, height int
	scale         float64
	dark          bool
	address       string // of the page
	text          string
	title         string
}

type command struct {
	ID     int
	Method string
	Params struct {
		URL, RequestID, TargetID, BrowserContextID string

		Width, Height     int
		DeviceScaleFactor float64
		Quality           int
		Accept            *bool
		Features          []struct{ Name, Value string }
		MaxPostDataSize   int
	}
}

func fakeBrowser() {
	name := filepath.Base(os.Args[0])
	// What it was started with, for the test: the folder of its link.
	note, _ := json.Marshal(started{Pid: os.Getpid(), Args: os.Args, Env: os.Environ()})
	file := filepath.Join(filepath.Dir(os.Args[0]), fmt.Sprintf("started-%d", os.Getpid()))
	if os.WriteFile(file+".new", note, 0o644) != nil || os.Rename(file+".new", file) != nil {
		os.Exit(3)
	}
	if name == "nosandbox" && !slices.Contains(os.Args, "--no-sandbox") {
		fmt.Fprintln(os.Stderr, "[1:1:FATAL:zygote_host_impl_linux.cc(128)] No usable sandbox! If you are running on Ubuntu 23.10+")
		os.Exit(133)
	}
	if name == "broken" {
		fmt.Fprintln(os.Stderr, "error while loading shared libraries")
		os.Exit(127)
	}
	syscall.CloseOnExec(3) // the pipes are the browser's own, or its end would not end them
	syscall.CloseOnExec(4)
	helper := exec.Command(os.Args[0], "--helper")
	helper.SysProcAttr = &syscall.SysProcAttr{Setsid: name == "leaver"}
	if err := helper.Start(); err != nil {
		os.Exit(3)
	}
	if name == "deaf" {
		time.Sleep(10 * time.Minute)
	}
	f := &fake{in: bufio.NewReader(os.NewFile(3, "in")), out: os.NewFile(4, "out")}
	_ = os.WriteFile("profile", []byte("x"), 0o600)
	for {
		f.run(f.read())
	}
}

type started struct {
	Pid       int
	Args, Env []string
}

func (f *fake) read() (c command) {
	text, err := f.in.ReadBytes(0)
	if err != nil {
		os.Exit(0) // as the real one: without its pipe it ends
	}
	if err := json.Unmarshal(text[:len(text)-1], &c); err != nil {
		os.Exit(4)
	}
	return c
}

func (f *fake) write(v any) {
	text, _ := json.Marshal(v)
	if _, err := f.out.Write(append(text, 0)); err != nil {
		os.Exit(0)
	}
}

func (f *fake) event(method string, p params) { f.write(params{"method": method, "params": p}) }
func (f *fake) answer(c command, p params)    { f.write(params{"id": c.ID, "result": p}) }

// until reads commands until one of this name comes, and answers the others.
func (f *fake) until(method string) command {
	for {
		c := f.read()
		f.answer(c, params{})
		if c.Method == method {
			return c
		}
	}
}

func (f *fake) run(c command) {
	switch c.Method {
	case "Target.createBrowserContext":
		f.answer(c, params{"browserContextId": "own"})
	case "Target.createTarget", "Browser.setDownloadBehavior":
		if c.Params.BrowserContextID != "own" {
			os.Exit(7) // the page would store on the disk, or save a file
		}
		f.answer(c, params{"targetId": "main"})
	case "Target.attachToTarget":
		f.answer(c, params{"sessionId": "s1"})
	case "Network.enable":
		if c.Params.MaxPostDataSize != 1 {
			os.Exit(8)
		}
		f.answer(c, params{})
	case "Emulation.setDeviceMetricsOverride":
		f.width, f.height, f.scale = c.Params.Width, c.Params.Height, c.Params.DeviceScaleFactor
		f.answer(c, params{})
	case "Emulation.setEmulatedMedia":
		f.dark = c.Params.Features[0].Value == "dark"
		f.answer(c, params{})
	case "Page.navigate":
		f.answer(c, params{"errorText": f.visit(c.Params.URL)})
		f.page()
	case "Page.captureScreenshot":
		if strings.Contains(f.text, "[hang]") {
			return
		}
		if strings.Contains(f.text, "[crash]") {
			os.Exit(1)
		}
		f.answer(c, params{"data": f.shot(c.Params.Quality)})
	case "Target.getTargetInfo":
		// As the real one: a page without a title has its address for one.
		title := cmp.Or(f.title, strings.TrimSuffix(strings.TrimPrefix(f.address, "http://"), "/"))
		f.answer(c, params{"targetInfo": params{"targetId": c.Params.TargetID, "title": title, "url": f.address}})
	default:
		f.answer(c, params{})
	}
}

// visit loads an address into the main frame, each redirect with a request of its own, and returns the error's name.
func (f *fake) visit(address string) string {
	f.next++
	id := fmt.Sprintf("r%d", f.next)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for {
		f.event("Network.requestWillBeSent", params{"requestId": id, "frameId": "main", "type": "Document", "request": params{"url": address}})
		f.event("Fetch.requestPaused", params{"requestId": "f" + id, "frameId": "main", "request": params{"url": address}})
		if f.until("Fetch.continueRequest").Params.RequestID != "f"+id {
			os.Exit(5)
		}
		res, err := client.Get(address)
		if err != nil {
			text := "net::ERR_INVALID_HTTP_RESPONSE"
			if strings.Contains(err.Error(), "refused") {
				text = "net::ERR_CONNECTION_REFUSED"
			}
			f.event("Network.loadingFailed", params{"requestId": id, "errorText": text})
			return text
		}
		if to := res.Header.Get("Location"); to != "" {
			res.Body.Close()
			next, _ := url.Parse(address)
			next, _ = next.Parse(to)
			address = next.String()
			continue
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		f.address, f.text, f.title = address, string(body), res.Header.Get("X-Title")
		f.event("Network.responseReceived", params{"requestId": id, "frameId": "main", "type": "Document", "response": params{"status": res.StatusCode}})
		f.event("Page.frameNavigated", params{"frame": params{"id": "main"}})
		f.event("Network.loadingFinished", params{"requestId": id})
		return ""
	}
}

// page does what the text of the page says.
func (f *fake) page() {
	if strings.Contains(f.text, "[alert]") {
		f.event("Page.javascriptDialogOpening", params{"type": "alert", "message": "hi"})
		if c := f.until("Page.handleJavaScriptDialog"); c.Params.Accept == nil || *c.Params.Accept {
			os.Exit(6)
		}
	}
	if strings.Contains(f.text, "[long]") { // as a request for a "data:" address of this length
		long := params{"url": "data:," + strings.Repeat("x", messageMaxBytes)}
		f.event("Network.requestWillBeSent", params{"requestId": "long", "frameId": "main", "type": "Fetch", "request": long})
	}
	if strings.Contains(f.text, "[open]") {
		f.event("Network.requestWillBeSent", params{"requestId": "endless", "frameId": "main", "type": "Fetch", "request": params{"url": "x"}})
	}
	if !strings.Contains(f.text, "[noload]") {
		f.event("Page.loadEventFired", params{"timestamp": 1})
	}
	if _, to, ok := strings.Cut(f.text, "[goto "); ok {
		to, _, _ = strings.Cut(to, "]")
		f.visit(to)
		f.page()
	}
}

func (f *fake) shot(quality int) []byte {
	picture := image.NewRGBA(image.Rect(0, 0, int(float64(f.width)*f.scale), int(float64(f.height)*f.scale)))
	ground := color.RGBA{255, 255, 255, 255}
	if f.dark {
		ground = color.RGBA{0, 0, 0, 255}
	}
	for i := 0; i < len(picture.Pix); i += 4 {
		c := ground
		if strings.Contains(f.text, "[noise]") {
			n := rand.Uint32()
			c = color.RGBA{byte(n), byte(n >> 8), byte(n >> 16), 255}
		}
		copy(picture.Pix[i:], []byte{c.R, c.G, c.B, c.A})
	}
	var out bytes.Buffer
	_ = jpeg.Encode(&out, picture, &jpeg.Options{Quality: quality})
	return out.Bytes()
}
