//go:build unix

package portpicture

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The tests here run a real browser. They are skipped without LUNAFOLD_TEST_BROWSER: the path of a chrome-headless-shell, or
// "fetch" for the pinned one (LUNAFOLD_TEST_BROWSER_URL: from another address, such as a file server beside it). With
// LUNAFOLD_TEST_BROWSER_USER=<number> the browser runs as that user, for tests that run as root, and
// LUNAFOLD_TEST_BROWSER_LIBS is its folder of libraries.
func realTaker(t *testing.T, change func(*Options)) *Taker {
	program := os.Getenv("LUNAFOLD_TEST_BROWSER")
	if program == "" {
		t.Skip("LUNAFOLD_TEST_BROWSER is not set")
	}
	c := Options{Browser: program, LibDir: os.Getenv("LUNAFOLD_TEST_BROWSER_LIBS"), FetchTimeout: 10 * time.Minute,
		Total: time.Minute, LoadWait: 5 * time.Second, QuietFor: 500 * time.Millisecond, MaxBytes: 2 << 20}
	if program == "fetch" {
		c.Browser, c.Dir = "", filepath.Join(os.TempDir(), "lunafold-test-browser")
		c.Release, _ = Pinned("linux", runtime.GOARCH)
		c.Release.URL = cmp.Or(os.Getenv("LUNAFOLD_TEST_BROWSER_URL"), c.Release.URL)
	}
	if id, err := strconv.ParseUint(os.Getenv("LUNAFOLD_TEST_BROWSER_USER"), 10, 32); err == nil {
		c.User = &User{UID: uint32(id), GID: uint32(id)}
	}
	temp, err := os.MkdirTemp("", "lunafold-real-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(temp, 0o755); err != nil {
		t.Fatal(err)
	}
	c.TempDir = temp
	t.Cleanup(func() {
		if err := os.Remove(temp); err != nil {
			t.Errorf("a folder is left: %v", err)
		}
		out, err := exec.Command("ps", "-axo", "stat=,command=").Output()
		if err != nil {
			t.Error(err)
		}
		for line := range strings.Lines(string(out)) {
			if strings.Contains(line, temp) && !strings.HasPrefix(line, "Z") {
				t.Errorf("still runs: %s", line)
			}
		}
	})
	if change != nil {
		change(&c)
	}
	return New(c)
}

func realRequest(port int) Request { return Request{Port: port, Width: 390, Height: 844, Scale: 2} }

func html(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><meta name="viewport" content="width=device-width"><title>A page</title><body style="margin:0">`+body)
	}
}

// colorAt is the red, green and blue at a point, each from 0 to 255.
func colorAt(p image.Image, x, y int) [3]int {
	r, g, b, _ := p.At(x, y).RGBA()
	return [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
}

func near(a, b [3]int) bool {
	for i := range a {
		if a[i]-b[i] > 12 || b[i]-a[i] > 12 {
			return false
		}
	}
	return true
}

func TestRealPages(t *testing.T) {
	taker := realTaker(t, nil)
	white, blue, green, black := [3]int{255, 255, 255}, [3]int{0, 0, 255}, [3]int{0, 128, 0}, [3]int{0, 0, 0}
	const paint = `<div style="height:100vh;background:blue"></div>`
	other := serve(t, html(`<div style="height:100vh;background:green"></div>`))
	otherHost := "http://localhost:" + strconv.Itoa(other)

	// moved sends the browser to the same page under another name of this machine.
	moved := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if port, ok := strings.CutPrefix(r.Host, "localhost"); ok {
				http.Redirect(w, r, "http://"+name+port+"/", http.StatusFound)
				return
			}
			html(paint)(w, r)
		}
	}

	mux := http.NewServeMux() // what the pages ask for
	mux.HandleFunc("/never", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for {
			if _, err := fmt.Fprint(w, "data: x\n\n"); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	})
	mux.HandleFunc("/main.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprint(w, `import "/style.js"; document.body.style.background = "blue"`)
	})
	mux.HandleFunc("/style.js", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprint(w, `export {}`)
	})
	var windows atomic.Int32
	mux.HandleFunc("/window", func(http.ResponseWriter, *http.Request) { windows.Add(1) })
	t.Cleanup(func() {
		if n := windows.Load(); n != 0 {
			t.Errorf("%d new windows were opened", n)
		}
	})
	mux.HandleFunc("/file", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", "attachment")
		fmt.Fprint(w, "x")
	})

	for _, c := range []struct {
		name   string
		page   http.HandlerFunc
		dark   bool
		want   [3]int // in the middle of the picture
		status int
	}{
		{name: "static", page: html(paint), want: blue},
		{name: "modules", page: html(`<div style="height:100vh"></div><script type="module" src="/main.js"></script>`), want: blue},
		{name: "a stream without end", page: html(paint + `<script>new EventSource("/events")</script>`), want: blue},
		{name: "polling", page: html(paint + `<script>setInterval(() => fetch("/main.js"), 100)</script>`), want: blue},
		{name: "a picture that never comes", page: html(paint + `<img src="/never">`), want: blue},
		{name: "dark", dark: true, page: html(`<style>body{background:blue}@media (prefers-color-scheme:dark){body{background:black}}</style>`), want: black},
		{name: "light", page: html(`<style>body{background:blue}@media (prefers-color-scheme:dark){body{background:black}}</style>`), want: blue},
		{name: "a login", page: html(`<form style="height:100vh;background:blue"><input name="user"><input type="password" autofocus><button>Sign in</button></form>`), want: blue},
		{name: "very high", page: html(`<div style="height:844px;background:blue"></div><div style="height:29156px;background:green"></div>`), want: blue},
		{name: "a dialog", page: html(paint + `<script>alert("a"); confirm("b"); prompt("c")</script>`), want: blue},
		{name: "a dialog when it is loaded", page: html(paint + `<script>onload = () => { while (!window.n || n < 20) { window.n = (window.n || 0) + 1; alert(n) } }</script>`), want: blue},
		{name: "a new window", page: html(paint + `<script>open("/window")</script>`), want: blue},
		{name: "a download", page: html(paint + `<script>onload = () => location = "/file"</script>`), want: blue},
		{name: "a permission", page: html(paint + `<script>navigator.geolocation.getCurrentPosition(() => document.body.remove()); Notification.requestPermission().then(p => { if (p === "granted") document.body.remove() })</script>`), want: blue},
		{name: "an error", status: 500, page: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500); html(paint)(w, r) }, want: blue},
		{name: "an error without a text", status: 500, page: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, want: white},
		{name: "another port", page: http.RedirectHandler(otherHost, http.StatusFound).ServeHTTP, want: green},
		{name: "a script to another port", page: html(paint + `<script>location = "` + otherHost + `"</script>`), want: green},
		{name: "a name of this machine", page: moved("shop.localhost"), want: blue},
		{name: "every address of this machine", page: moved("0.0.0.0"), want: blue},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := realRequest(serve(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/" {
					c.page(w, r)
				} else {
					mux.ServeHTTP(w, r)
				}
			}))
			s.Dark = c.dark
			p, err := taker.Take(t.Context(), s)
			if err != nil {
				t.Fatal(err)
			}
			keep(t, p)
			seen, err := jpeg.Decode(bytes.NewReader(p.Data))
			if err != nil {
				t.Fatal(err)
			}
			if p.Width != 780 || p.Height != 1688 || p.Status != cmp.Or(c.status, 200) {
				t.Errorf("%d x %d, status %d", p.Width, p.Height, p.Status)
			}
			if got := colorAt(seen, 390, 1200); !near(got, c.want) && c.want != white {
				t.Errorf("the middle is %v, not %v", got, c.want)
			}
			if c.want != white && p.Title != "A page" {
				t.Errorf("title %q", p.Title)
			}
		})
	}
}

// keep writes the picture into LUNAFOLD_TEST_BROWSER_KEEP, for a person to look at.
func keep(t *testing.T, p Picture) {
	if dir := os.Getenv("LUNAFOLD_TEST_BROWSER_KEEP"); dir != "" {
		name := strings.ReplaceAll(filepath.Base(t.Name()), " ", "-") + ".jpg"
		if err := os.WriteFile(filepath.Join(dir, name), p.Data, 0o644); err != nil {
			t.Error(err)
		}
	}
}

func TestRealPageWithoutItsEmoji(t *testing.T) {
	taker := realTaker(t, nil)
	p, err := taker.Take(t.Context(), realRequest(serve(t, html(`<div style="font:300px serif">&#x1F34E;</div>`))))
	if err != nil {
		t.Fatal(err)
	}
	keep(t, p)
	seen, err := jpeg.Decode(bytes.NewReader(p.Data))
	if err != nil {
		t.Fatal(err)
	}
	red := 0
	for y := range p.Height {
		for x := range p.Width {
			if c := colorAt(seen, x, y); c[0] > 150 && c[1] < 90 && c[2] < 90 {
				red++
			}
		}
	}
	if red < 5000 {
		t.Errorf("the apple has %d red points: it is a box", red)
	}
}

func TestRealPictureThatWouldBeTooLarge(t *testing.T) {
	const limit = 200 << 10
	taker := realTaker(t, func(o *Options) { o.MaxBytes = limit })
	p, err := taker.Take(t.Context(), realRequest(serve(t, html(`<canvas width="390" height="844"></canvas><script>
const c = document.querySelector("canvas").getContext("2d"), d = c.createImageData(390, 844)
d.data.forEach((_, i) => d.data[i] = i % 4 === 3 ? 255 : Math.random() * 256); c.putImageData(d, 0, 0)</script>`))))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Data) > limit || p.Width >= 780 || p.Width*844 != p.Height*390 {
		t.Errorf("%d bytes, %d x %d", len(p.Data), p.Width, p.Height)
	}
}

func TestRealTitles(t *testing.T) {
	taker := realTaker(t, nil)
	for head, want := range map[string]string{
		"": "",
		"<title>Shop&#x202E;&#x2066;&#x200B; &#x2028;&#xFEFF;now</title>": "Shop now",
	} {
		page := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<!doctype html>"+head+"<p>hello") }
		if p, err := taker.Take(t.Context(), realRequest(serve(t, page))); err != nil || p.Title != want {
			t.Errorf("title %q, not %q: %v", p.Title, want, err)
		}
	}
}

// What a page stores stays in the browser's memory: it cannot fill the disk of the machine.
func TestRealPageThatStoresALot(t *testing.T) {
	taker := realTaker(t, func(o *Options) { o.LoadWait = 30 * time.Second })
	const size = 16 << 20
	page := html(`<img src="/until-stored"><script>(async () => {
const all = new Uint8Array(` + strconv.Itoa(size) + `)
for (let i = 0; i < all.length; i += 65536) crypto.getRandomValues(all.subarray(i, i + 65536))
const file = await (await (await navigator.storage.getDirectory()).getFileHandle("a", { create: true })).createWritable()
await file.write(all); await file.close()
await (await caches.open("a")).put("/a", new Response(all))
await new Promise((done, failed) => { const db = indexedDB.open("a")
db.onupgradeneeded = () => db.result.createObjectStore("a")
db.onsuccess = () => { const t = db.result.transaction("a", "readwrite"); t.objectStore("a").put(all, 1); t.oncomplete = done; t.onabort = failed } })
await fetch("/stored") })()</script>`)
	stored := make(chan struct{})
	onDisk := int64(-1)
	port := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			page(w, r)
		case "/stored":
			onDisk = 0
			_ = filepath.WalkDir(taker.o.TempDir, func(_ string, e fs.DirEntry, _ error) error {
				if file, err := e.Info(); err == nil {
					onDisk += file.Size()
				}
				return nil
			})
			close(stored)
		case "/until-stored":
			select {
			case <-stored:
			case <-r.Context().Done():
			}
		}
	})
	if _, err := taker.Take(t.Context(), realRequest(port)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stored:
		if onDisk > size {
			t.Errorf("%d bytes are on the disk", onDisk)
		}
		t.Logf("%d bytes on the disk", onDisk)
	default:
		t.Error("the page could not store")
	}
}

func TestRealPagesWithoutAPicture(t *testing.T) {
	away := http.RedirectHandler("http://page.invalid/", http.StatusFound).ServeHTTP
	taker := realTaker(t, nil)
	hello := func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_, _ = conn.Write([]byte{0x15, 3, 1, 0, 2, 2, 70})
			conn.Close()
		}
	}
	for name, c := range map[string]struct {
		page http.HandlerFunc
		want error
	}{
		"a redirect away":  {away, ErrAway},
		"a script away":    {html(`<script>location = "http://page.invalid/"</script>`), ErrAway},
		"a later way":      {html(`<script>onload = () => setTimeout(() => location = "http://page.invalid/", 200)</script>`), ErrAway},
		"another protocol": {hello, ErrNoAnswer},
		"nothing at all": {func(w http.ResponseWriter, _ *http.Request) {
			if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
				conn.Close()
			}
		}, ErrNoAnswer},
		"only a download": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Disposition", "attachment")
			fmt.Fprint(w, "x")
		}, ErrNoAnswer},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := taker.Take(t.Context(), realRequest(serve(t, c.page))); !errors.Is(err, c.want) {
				t.Errorf("got %v", err)
			}
		})
	}
	t.Run("the browser is killed", func(t *testing.T) {
		port := serve(t, func(http.ResponseWriter, *http.Request) {
			out, _ := exec.Command("ps", "-axo", "pid=,ppid=,command=").Output()
			for line := range strings.Lines(string(out)) {
				var pid, parent int
				if n, _ := fmt.Sscan(line, &pid, &parent); n == 2 && parent == os.Getpid() && strings.Contains(line, "--remote-debugging-pipe") {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
		})
		if _, err := taker.Take(t.Context(), realRequest(port)); !errors.Is(err, ErrBrowser) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a loop without end", func(t *testing.T) {
		taker := realTaker(t, func(c *Options) { c.Total = 8 * time.Second })
		if _, err := taker.Take(t.Context(), realRequest(serve(t, html(`<script>onload = () => setTimeout(() => { for (;;); }, 50)</script>`)))); !errors.Is(err, ErrSlow) {
			t.Errorf("got %v", err)
		}
	})
}

// A first build: the answer comes after 20 seconds, longer than LoadWait.
func TestRealPageThatIsStillBuilt(t *testing.T) {
	taker := realTaker(t, nil)
	port := serve(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Second)
		html("built")(w, r)
	})
	if _, err := taker.Take(t.Context(), realRequest(port)); err != nil {
		t.Error(err)
	}
}

// LUNAFOLD_TEST_VITE is the path of a Vite's vite.js. Its page keeps a socket open for changes.
func TestRealVite(t *testing.T) {
	vite := os.Getenv("LUNAFOLD_TEST_VITE")
	if vite == "" {
		t.Skip("LUNAFOLD_TEST_VITE is not set")
	}
	taker := realTaker(t, nil)
	dir := t.TempDir()
	for name, text := range map[string]string{
		"index.html": `<!doctype html><title>Vite here</title><body><script type="module" src="/main.js"></script>`,
		"main.js":    `import "./style.css"; document.body.append("hello")`,
		"style.css":  `body { background: blue; color: white }`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("node", vite, "--port", "0")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killGroup(cmd) })
	address := regexp.MustCompile(`localhost:\D*(\d+)`)
	plain := regexp.MustCompile("\x1b\\[[0-9;]*m")
	port := 0
	for lines := bufio.NewScanner(out); port == 0 && lines.Scan(); {
		if m := address.FindStringSubmatch(plain.ReplaceAllString(lines.Text(), "")); m != nil {
			port, _ = strconv.Atoi(m[1])
		}
	}
	p, err := taker.Take(t.Context(), realRequest(port))
	if err != nil {
		t.Fatal(err)
	}
	keep(t, p)
	seen, err := jpeg.Decode(bytes.NewReader(p.Data))
	if err != nil {
		t.Fatal(err)
	}
	if got := colorAt(seen, 390, 1200); !near(got, [3]int{0, 0, 255}) || p.Title != "Vite here" {
		t.Errorf("the middle is %v, title %q", got, p.Title)
	}
}
