// Package machinetest is a machine for the tests of projectenv: folders of its own, stand-ins for the programs, and a web that
// is only in this process.
package machinetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// World is one machine with one project. Its programs are the stand-ins in Bin and those of the system.
type World struct {
	T testing.TB
	// Dir holds all of it: data (the volume), project, bin, home, calls (what the stand-ins were called with).
	Dir, Data, Root, Bin string
	Machine              machine.Machine
	Web                  *Web
	published            map[string]map[string]any // the versions of each package in the registry
}

// Web answers for every host, by whole address.
type Web struct {
	mu    sync.Mutex
	pages map[string]http.HandlerFunc
	asked []string
}

func (w *Web) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	at := r.URL.String()
	w.asked = append(w.asked, at)
	page := w.pages[at]
	w.mu.Unlock()
	if page == nil {
		page = http.NotFound
	}
	// A server of its own, so that a cut connection is a real one.
	s := httptest.NewServer(page)
	defer s.CloseClientConnections()
	req, err := http.NewRequestWithContext(r.Context(), r.Method, s.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header = r.Header
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	res.Body = &body{bytes.NewReader(b), err}
	return res, nil
}

// body gives what came, and then the error that ended it.
type body struct {
	*bytes.Reader
	err error
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF && b.err != nil {
		err = b.err
	}
	return n, err
}
func (b *body) Close() error { return nil }

// Page serves bytes at an address, also in parts.
func (w *Web) Page(address string, content []byte) {
	w.Handle(address, func(rw http.ResponseWriter, r *http.Request) {
		http.ServeContent(rw, r, "", time.Time{}, bytes.NewReader(content))
	})
}

func (w *Web) Handle(address string, h http.HandlerFunc) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pages == nil {
		w.pages = map[string]http.HandlerFunc{}
	}
	w.pages[address] = h
}

// Asked are the addresses that were asked for until now.
func (w *Web) Asked() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string{}, w.asked...)
}

// New makes a world below dir, or finds the one that is there.
func New(t testing.TB, dir string) *World {
	w := &World{T: t, Dir: dir, Data: filepath.Join(dir, "data"), Root: filepath.Join(dir, "project"), Bin: filepath.Join(dir, "bin"), Web: &Web{}}
	for _, d := range []string{w.Data, w.Root, w.Bin, filepath.Join(dir, "home")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.Machine = machine.Machine{Data: w.Data, User: os.Getuid(), Now: time.Now, HTTP: &http.Client{Transport: w.Web},
		Run:  machine.Exec(os.Getuid(), os.Getgid(), w.env(), filepath.Join(w.Data, "logs", "project")),
		Free: func(string) (int64, int64, error) { return 90e9, 100e9, nil },
		Busy: func() bool { return false }}
	return w
}

func (w *World) env() []string {
	return []string{"PATH=" + w.Bin + ":/usr/bin:/bin", "HOME=" + filepath.Join(w.Dir, "home"), "GIT_CONFIG_NOSYSTEM=1"}
}

// Program puts a stand-in on the machine: a shell script that first writes its name and arguments to calls. $W is Dir.
func (w *World) Program(name, script string) {
	w.File(filepath.Join(w.Bin, name), 0o755, w.Script(name, script))
}

// Script is the text of a stand-in.
func (w *World) Script(name, script string) string {
	return "#!/bin/sh\nW='" + w.Dir + "'\necho \"" + name + " $*\" >> \"$W/calls\"\n" + script + "\n"
}

// Calls returns the lines that the stand-ins wrote since the last time.
func (w *World) Calls() []string {
	at := filepath.Join(w.Dir, "calls")
	b, err := os.ReadFile(at)
	if err != nil {
		return nil
	}
	_ = os.Remove(at)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (w *World) File(path string, mode os.FileMode, content string) {
	w.T.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.T.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		w.T.Fatal(err)
	}
}

// Project writes the files of the project and commits them. A name that ends with .sh can be run.
func (w *World) Project(files map[string]string) {
	w.T.Helper()
	for name, content := range files {
		w.File(filepath.Join(w.Root, name), 0o644, content)
	}
	if _, err := os.Stat(filepath.Join(w.Root, ".git")); err != nil {
		w.Git("init", "-q")
		for _, tidies := range []string{"maintenance.autoDetach", "gc.autoDetach"} { // git tidies up while its command runs, not while a test copies the folder
			w.Git("config", tidies, "false")
		}
	}
	w.Git("add", "-A")
	w.Git("-c", "user.name=t", "-c", "user.email=t@localhost", "commit", "-q", "--allow-empty", "-m", "all")
}

// Git runs git in the project.
func (w *World) Git(args ...string) string {
	w.T.Helper()
	// It tidies up nothing behind a test's back: a test may read every file of the repository meanwhile.
	c := exec.Command("git", append([]string{"-c", "maintenance.auto=false", "-c", "gc.auto=0"}, args...)...)
	c.Dir, c.Env = w.Root, w.env()
	out, err := c.CombinedOutput()
	if err != nil {
		w.T.Fatalf("git %s: %v\n%s", args, err, out)
	}
	return string(out)
}

// Clean fails when git sees a change in the project.
func (w *World) Clean() {
	w.T.Helper()
	if s := w.Git("status", "--porcelain"); s != "" {
		w.T.Errorf("git status:\n%s", s)
	}
}

// Read gives a file below Dir, "" when it is not there.
func (w *World) Read(name string) string {
	b, _ := os.ReadFile(filepath.Join(w.Dir, name))
	return strings.TrimSpace(string(b))
}

// Has says whether something is at a place below Dir.
func (w *World) Has(name string) bool {
	_, err := os.Lstat(filepath.Join(w.Dir, name))
	return err == nil
}

// Entry is something in an archive: Link makes it a link, else it is a file that can be run.
type Entry struct{ Name, Content, Link string }

// Tar packs an archive and gives its SHA-256.
func Tar(entries ...Entry) (archive []byte, sum string) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	t := tar.NewWriter(z)
	for _, e := range entries {
		h := &tar.Header{Name: e.Name, Mode: 0o755, Size: int64(len(e.Content)), Typeflag: tar.TypeReg}
		if e.Link != "" {
			h.Typeflag, h.Linkname = tar.TypeSymlink, e.Link
		}
		_ = t.WriteHeader(h)
		_, _ = t.Write([]byte(e.Content))
	}
	_ = t.Close()
	_ = z.Close()
	s := sha256.Sum256(b.Bytes())
	return b.Bytes(), hex.EncodeToString(s[:])
}
