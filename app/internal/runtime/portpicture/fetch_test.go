//go:build unix

package portpicture

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type member struct {
	name, text string
	mode       fs.FileMode
}

func zipOf(t *testing.T, members ...member) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, m := range members {
		h := &zip.FileHeader{Name: m.name, Method: zip.Deflate}
		h.SetMode(m.mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(m.text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// shelf is a lab whose browser comes from a server: a script that runs the stand-in.
type shelf struct {
	*lab
	zip    []byte
	asked  atomic.Int32
	answer func(w http.ResponseWriter, r *http.Request) // nil: the zip
}

func newShelf(t *testing.T) *shelf {
	s := &shelf{lab: newLab(t, "browser")}
	s.zip = zipOf(t,
		member{"shell/", "", fs.ModeDir | 0o755},
		member{"shell/run", "#!/bin/sh\nexec '" + s.c.Browser + "' \"$@\"\n", 0o755},
		member{"shell/data/icons", "icons", 0o600})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.asked.Add(1)
		if s.answer != nil {
			s.answer(w, r)
			return
		}
		_, _ = w.Write(s.zip)
	}))
	t.Cleanup(server.Close)
	s.c.Browser = ""
	s.c.Dir = filepath.Join(t.TempDir(), "browser")
	s.pin(server.URL + "/shell.zip")
	return s
}

func (s *shelf) pin(address string) {
	sum := sha256.Sum256(s.zip)
	s.c.Release = Release{Version: "2.0.1", URL: address, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(s.zip)), Program: "shell/run"}
}

// holds are the names in the browser's folder.
func (s *shelf) holds() string {
	all, _ := os.ReadDir(s.c.Dir)
	var names []string
	for _, e := range all {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

func TestTheBrowserIsFetchedOnce(t *testing.T) {
	s := newShelf(t)
	killed := filepath.Join(s.temp, "lunafold-picture-7") // its process was; the lab looks whether it is gone
	for _, old := range []string{filepath.Join(killed, "Default"), filepath.Join(s.c.Dir, "1.9.0", "shell"),
		filepath.Join(s.c.Dir, ".partial-7", "shell"), filepath.Join(s.c.Dir, "notes")} {
		if err := os.MkdirAll(old, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	taker := New(s.c)
	if taker.Ready() {
		t.Error("ready before the fetch")
	}
	port := serve(t, text(""))
	for range 2 {
		if _, err := taker.Take(t.Context(), phone(port)); err != nil {
			t.Fatal(err)
		}
	}
	if !taker.Ready() || s.asked.Load() != 1 {
		t.Errorf("ready %v after %d downloads", taker.Ready(), s.asked.Load())
	}
	if got := s.holds(); got != "2.0.1 notes" {
		t.Errorf("the folder holds %q", got)
	}
	for name, want := range map[string]fs.FileMode{"": 0o755, "shell": 0o755, "shell/run": 0o755, "shell/data": 0o755, "shell/data/icons": 0o644} {
		if st, err := os.Stat(filepath.Join(s.c.Dir, "2.0.1", name)); err != nil || st.Mode().Perm() != want {
			t.Errorf("%q: %v %v", name, st, err)
		}
	}
	if _, err := os.Stat(filepath.Join(s.c.Dir, "2.0.1", "download")); err == nil {
		t.Error("the zip is still there")
	}
}

func TestABrowserThatDoesNotStartIsFetchedAgainOnce(t *testing.T) {
	for name, damaged := range map[string]string{"it ends": "#!/bin/sh\nexit 1\n", "no program": "\x00\x01"} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			taker := New(s.c)
			port := serve(t, text(""))
			take := func(want error) {
				t.Helper()
				if _, err := taker.Take(t.Context(), phone(port)); !errors.Is(err, want) {
					t.Errorf("got %v, want %v", err, want)
				}
			}
			damage := func() {
				if err := os.WriteFile(filepath.Join(s.c.Dir, "2.0.1", "shell", "run"), []byte(damaged), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			take(nil)
			damage()
			take(ErrBrowser)
			take(nil)
			damage()
			take(ErrBrowser)
			take(ErrBrowser)
			if n := s.asked.Load(); n != 2 {
				t.Errorf("%d downloads", n)
			}
		})
	}
}

func TestAnOlderBrowserStaysUntilTheNewOneWorks(t *testing.T) {
	s := newShelf(t)
	if err := os.MkdirAll(filepath.Join(s.c.Dir, "1.9.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(s.c).Take(t.Context(), phone(serve(t, text("[crash]")))); !errors.Is(err, ErrBrowser) {
		t.Fatal(err)
	}
	if got := s.holds(); got != "1.9.0 2.0.1" {
		t.Errorf("the folder holds %q", got)
	}
}

func TestADownloadThatIsNotThePinnedOne(t *testing.T) {
	for name, c := range map[string]func(s *shelf){
		"other bytes": func(s *shelf) {
			other := bytes.Clone(s.zip)
			other[len(other)/2] ^= 1
			s.answer = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(other) }
		},
		"longer": func(s *shelf) {
			s.answer = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(append(bytes.Clone(s.zip), 0)) }
		},
		"cut": func(s *shelf) {
			s.answer = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "100000")
				_, _ = w.Write(s.zip[:100])
			}
		},
		"404": func(s *shelf) { s.answer = http.NotFound },
		"a link": func(s *shelf) {
			s.zip = zipOf(t, member{"shell/run", "/bin/sh", fs.ModeSymlink | 0o777})
			s.pin(s.c.Release.URL)
		},
		"out of its folder": func(s *shelf) {
			s.zip = zipOf(t, member{"../run", "x", 0o755})
			s.pin(s.c.Release.URL)
		},
		"no program": func(s *shelf) {
			s.zip = zipOf(t, member{"shell/other", "x", 0o755})
			s.pin(s.c.Release.URL)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			good := s.zip
			c(s)
			taker := New(s.c)
			port := serve(t, text(""))
			if _, err := taker.Take(t.Context(), phone(port)); !errors.Is(err, ErrFetch) {
				t.Errorf("got %v", err)
			}
			if got := s.holds(); got != "" || taker.Ready() || len(s.started()) != 0 {
				t.Errorf("the folder holds %q, ready %v, %d starts", got, taker.Ready(), len(s.started()))
			}
			// The next call starts clean.
			s.answer, s.zip = nil, good
			s.pin(s.c.Release.URL)
			if _, err := New(s.c).Take(t.Context(), phone(port)); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestCallersShareAFetchThatOutlivesThem(t *testing.T) {
	s := newShelf(t)
	came, goOn := make(chan struct{}, 9), make(chan struct{})
	s.answer = func(w http.ResponseWriter, _ *http.Request) {
		came <- struct{}{}
		<-goOn
		_, _ = w.Write(s.zip)
	}
	taker := New(s.c)
	port := serve(t, text(""))
	leaves, cancel := context.WithCancel(t.Context())
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := taker.Take(leaves, phone(port)); first <- err }()
	<-came
	go func() { _, err := taker.Take(t.Context(), phone(port)); second <- err }()
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("the one that left: %v", err)
	}
	time.Sleep(50 * time.Millisecond) // the second one waits by now, or comes later: both must hold
	close(goOn)
	if err := <-second; err != nil {
		t.Error(err)
	}
	if n := s.asked.Load(); n != 1 {
		t.Errorf("%d downloads", n)
	}
}

func TestAFetchHasAnEnd(t *testing.T) {
	s := newShelf(t)
	s.c.FetchTimeout = 200 * time.Millisecond
	s.answer = func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	if _, err := New(s.c).Take(t.Context(), phone(serve(t, text("")))); !errors.Is(err, ErrFetch) {
		t.Errorf("got %v", err)
	}
	if got := s.holds(); got != "" {
		t.Errorf("the folder holds %q", got)
	}
}

func TestNoRoomForTheBrowser(t *testing.T) {
	s := newShelf(t)
	s.c.Release.Bytes = 1 << 58 // no disk has four times that
	if _, err := New(s.c).Take(t.Context(), phone(serve(t, text("")))); !errors.Is(err, ErrNoRoom) {
		t.Errorf("got %v", err)
	}
	if s.asked.Load() != 0 {
		t.Error("it was asked for all the same")
	}
}

func TestPinned(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		r, ok := Pinned("linux", arch)
		if !ok || len(r.SHA256) != 64 || r.Bytes < 100e6 || !strings.Contains(r.URL, "/"+r.Version+"/") || !strings.HasPrefix(r.URL, "https://") {
			t.Errorf("%s: %+v", arch, r)
		}
	}
	if _, ok := Pinned("darwin", "arm64"); ok {
		t.Error("there is one for a Mac")
	}
	if _, err := New(Options{Total: time.Minute}).Take(t.Context(), phone(serve(t, text("")))); !errors.Is(err, ErrUnsupported) {
		t.Errorf("without a release: %v", err)
	}
}
