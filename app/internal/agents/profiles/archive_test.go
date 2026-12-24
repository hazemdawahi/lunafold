package profiles

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// tarBz2 holds bin/agent, bin/helper with an execute bit, and doc.txt. Go does not write bzip2.
const tarBz2 = "QlpoOTFBWSZTWU8fqVgAAK9bgcqwaAH/gAGgfuXeQAAwCAggAJKGkEAANA0AGgaCKUajQGgZAaGhoDS+70Us5DE88wLEkFNFWzCwVYxwVSzOVxqJAMWsOtvehcVsJW4hChgVssskrJp5Wb0x1UkcWBCQqAHgBzGBYi4l4NMkug1CwweDgek+GL7PiwfD6TFDhfzbfEZH8XtZtRD+LuSKcKEgnj9SsA=="

// part is one entry of an archive that a test makes: a folder when its name ends with a slash, a link when it has a target.
type part struct {
	name, body string
	exec       bool
	link       string
	hard       bool
}

func tarGz(t *testing.T, parts ...part) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, p := range parts {
		h := &tar.Header{Name: p.name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(p.body)), Linkname: p.link}
		switch {
		case p.hard:
			h.Typeflag = tar.TypeLink
		case p.link != "":
			h.Typeflag = tar.TypeSymlink
		case strings.HasSuffix(p.name, "/"):
			h.Typeflag = tar.TypeDir
		case p.name == "pipe":
			h.Typeflag = tar.TypeFifo
		}
		if p.exec {
			h.Mode = 0o755
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(p.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func zipped(t *testing.T, parts ...part) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, p := range parts {
		h := &zip.FileHeader{Name: p.name, Method: zip.Deflate}
		mode, body := fs.FileMode(0o644), p.body
		if p.exec {
			mode = 0o755
		}
		if p.link != "" {
			mode, body = 0o777|fs.ModeSymlink, p.link
		}
		if strings.HasSuffix(p.name, "/") {
			mode = 0o755 | fs.ModeDir
		}
		h.SetMode(mode)
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// served is data at a local server under this file name, and how often it was asked for.
func served(t *testing.T, name string, data []byte, entry string) (d download, gets *atomic.Int32) {
	t.Helper()
	gets = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		gets.Add(1)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return download{url: srv.URL + "/v1/" + name + "?channel=x", sha256: hash(data), entry: entry, links: true, limits: agentLimits()}, gets
}

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func names(t *testing.T, dir string) (out []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func content(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Error(err)
	}
	return string(b)
}

func isExec(t *testing.T, file string) bool {
	t.Helper()
	st, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	return runtime.GOOS == "windows" || st.Mode().Perm() == 0o755
}

// agent-profiles.md §11.2: each kind of download, by the end of its address's path. The program can always be run, another
// file when the archive says so.
func TestFetchFormats(t *testing.T) {
	packed, err := base64.StdEncoding.DecodeString(tarBz2)
	if err != nil {
		t.Fatal(err)
	}
	parts := []part{{name: "./"}, {name: "./bin/"}, {name: "./bin/agent", body: "#!/bin/sh\nbin/agent"},
		{name: "bin/helper", body: "#!/bin/sh\nbin/helper", exec: true}, {name: "doc.txt", body: "#!/bin/sh\ndoc.txt"}}
	for name, data := range map[string][]byte{
		"a.tar.gz": tarGz(t, parts...), "a.TGZ": tarGz(t, parts...), "a.zip": zipped(t, parts...), "a.tar.bz2": packed, "a.tbz2": packed,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			d, _ := served(t, name, data, "bin/agent")
			if err := fetch(t.Context(), d, dir); err != nil {
				t.Fatal(err)
			}
			if got := names(t, dir); !slices.Equal(got, []string{"bin", "doc.txt"}) {
				t.Errorf("it holds %v", got)
			}
			for _, file := range []string{"bin/agent", "bin/helper", "doc.txt"} {
				if got := content(t, filepath.Join(dir, file)); got != "#!/bin/sh\n"+file {
					t.Errorf("%s holds %q", file, got)
				}
			}
			if !isExec(t, filepath.Join(dir, "bin/agent")) || !isExec(t, filepath.Join(dir, "bin/helper")) {
				t.Error("a program cannot be run")
			}
			if runtime.GOOS != "windows" && isExec(t, filepath.Join(dir, "doc.txt")) {
				t.Error("doc.txt can be run")
			}
		})
	}
	for _, name := range []string{"download", "agent.exe"} {
		dir := t.TempDir()
		d, _ := served(t, name, []byte("a program"), "bin/agent")
		if err := fetch(t.Context(), d, dir); err != nil {
			t.Fatal(err)
		}
		if program := filepath.Join(dir, "bin", "agent"); content(t, program) != "a program" || !isExec(t, program) || len(names(t, dir)) != 1 {
			t.Errorf("%s: it holds %v", name, names(t, dir))
		}
	}
}

func TestFetchLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a link needs a right there that most people do not have")
	}
	parts := []part{{name: "agent", link: "lib/v1/agent"}, {name: "lib/v1/agent", body: "a program"}, {name: "lib/now", link: "v1"},
		{name: "lib/now2", link: "../lib/now/agent"}}
	for name, data := range map[string][]byte{"a.zip": zipped(t, parts...), "a.tar.gz": tarGz(t, append(parts, part{name: "same", link: "lib/v1/agent", hard: true})...)} {
		dir := t.TempDir()
		d, _ := served(t, name, data, "agent")
		if err := fetch(t.Context(), d, dir); err != nil {
			t.Fatal(name, err)
		}
		files := []string{"agent", "lib/now/agent", "lib/now2"}
		if name == "a.tar.gz" {
			files = append(files, "same")
		}
		for _, file := range files {
			if got := content(t, filepath.Join(dir, file)); got != "a program" {
				t.Errorf("%s: %s holds %q", name, file, got)
			}
		}
		if !isExec(t, filepath.Join(dir, "lib/v1/agent")) {
			t.Errorf("%s: the program behind the link cannot be run", name)
		}
	}
}

// Whatever is wrong with an archive, nothing is written outside of its folder. A path and a link that lead out are found
// before anything is written at all.
func TestFetchRefused(t *testing.T) {
	agent := part{name: "agent", body: "a program"}
	const escapes, linkOut, windows = "path escapes from parent", "the archive holds a link to something outside of it",
		"the archive holds a name that Windows does not take"
	small := limits{download: 1 << 20, unpacked: 100, files: 3}
	for _, c := range []struct {
		name    string
		parts   []part
		windows bool
		why     string
		written bool // some of it was, inside the folder
	}{
		{"out of it", []part{agent, {name: "../outside", body: "x"}}, false, escapes, false},
		{"out of it from inside", []part{agent, {name: "a/../../outside", body: "x"}}, false, escapes, false},
		{"a whole path", []part{agent, {name: "/tmp/outside", body: "x"}}, false, escapes, false},
		{"backslashes", []part{agent, {name: `..\outside`, body: "x"}}, true, "", false}, // by the format
		{"a drive", []part{agent, {name: "C:/outside", body: "x"}}, true, windows, false},
		{"another stream", []part{agent, {name: "agent:hidden", body: "x"}}, true, windows, false},
		{"a device", []part{agent, {name: "lib/NUL", body: "x"}}, true, windows, false},
		{"a device with an end", []part{agent, {name: "com1.txt", body: "x"}}, true, windows, false},
		{"a device's folder", []part{agent, {name: "Aux/x", body: "x"}}, true, windows, false},
		{"a dot at the end", []part{agent, {name: "agent.", body: "x"}}, true, windows, false},
		{"a link to a whole path", []part{agent, {name: "l", link: "/etc/passwd"}}, false, linkOut, false},
		{"a link out", []part{agent, {name: "a/l", link: "../../outside"}}, false, linkOut, false},
		{"a link to nothing", []part{agent, {name: "l", link: "gone"}}, false, linkOut, true},
		{"a link out through a link", []part{agent, {name: "a/b/c", link: "../.."}, {name: "a/b/d", link: "c/../outside"}}, false, linkOut, true},
		{"two links that lead out", []part{agent, {name: "a/b/up", link: "../.."}, {name: "a/b/up/l", link: "../../outside"}}, false, linkOut, true},
		{"too many files", []part{agent, {name: "1"}, {name: "2"}, {name: "3"}}, false, "the archive holds more than 3 files", false},
		{"too large", []part{agent, {name: "1", body: strings.Repeat("0", 92)}}, false, "the archive holds more than 1 MB", false},
		{"one name twice", []part{agent, agent}, false, "the archive holds two files that have one name on this disk", true},
	} {
		for _, format := range []string{"a.tar.gz", "a.zip"} {
			t.Run(c.name+" "+format, func(t *testing.T) {
				if runtime.GOOS == "windows" && c.why == linkOut && c.written {
					t.Skip("a link needs a right there that most people do not have")
				}
				parent := t.TempDir()
				dir := filepath.Join(parent, "tree")
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				why, data := c.why, tarGz(t, c.parts...)
				if format == "a.zip" {
					data = zipped(t, c.parts...)
				}
				if c.name == "backslashes" {
					why = map[string]string{"a.zip": escapes, "a.tar.gz": windows}[format]
				}
				d, _ := served(t, format, data, "agent")
				d.windows, d.limits = c.windows, small
				if err := fetch(t.Context(), d, dir); err == nil || cause(err).Error() != why {
					t.Errorf("error %v, want %s", err, why)
				}
				if got := names(t, parent); !slices.Equal(got, []string{"tree"}) {
					t.Errorf("beside it are %v", got)
				}
				if got := names(t, dir); !c.written && !slices.Equal(got, []string{".download"}) {
					t.Errorf("it wrote %v", got)
				}
			})
		}
	}
	for name, c := range map[string]struct {
		parts []part
		why   string
	}{
		"a pipe":          {[]part{agent, {name: "pipe"}}, "the archive holds more than files and folders"},
		"a hard link out": {[]part{agent, {name: "l", link: "../outside", hard: true}}, escapes},
	} {
		d, _ := served(t, "a.tar.gz", tarGz(t, c.parts...), "agent")
		if err := fetch(t.Context(), d, t.TempDir()); err == nil || err.Error() != c.why {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What Windows takes for a device or another name, and what it does not.
func TestNamesForWindows(t *testing.T) {
	for name, ok := range map[string]bool{
		"nul": false, "NUL.tar.gz": false, "con ": false, "CONOUT$": false, "lpt9": false, "COM¹": false, "a/prn/b": false, "a b ": false,
		"what?": false, "a|b": false, "a\nb": false,
		"null": true, "console": true, "com": true, "com10": true, "agent.exe": true, ".hidden": true, "a b": true, "ünï/ç": true, "lpt-1": true,
	} {
		if err := (download{windows: true}).checkName(name); (err == nil) != ok {
			t.Errorf("%q: %v", name, err)
		}
		if err := (download{}).checkName(name); err != nil {
			t.Errorf("%q elsewhere: %v", name, err)
		}
	}
}

// README and readme are two files on one disk and one file on another: there the archive is refused, never half unpacked.
func TestNamesThatDifferInCase(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "probe"), "x")
	_, err := os.Stat(filepath.Join(dir, "PROBE"))
	oneName := err == nil
	d, _ := served(t, "a.zip", zipped(t, part{name: "agent", body: "x"}, part{name: "README", body: "1"}, part{name: "readme", body: "2"}), "agent")
	a := listedAt(d)
	_, err = onPath().InstallListed(t.Context(), a, dir, here)
	if oneName {
		failedListed(t, err, "the archive holds two files that have one name on this disk")
	} else if err != nil {
		t.Error(err)
	}
	if got := names(t, dir); slices.Contains(got, ".goose.partial") || slices.Contains(got, "goose") == oneName {
		t.Errorf("the folder holds %v", got)
	}
}

// A download is checked before it is read: with another byte, too long, or cut off, nothing of it is unpacked.
func TestFetchChecksFirst(t *testing.T) {
	data := tarGz(t, part{name: "agent", body: "a program"})
	d, _ := served(t, "a.tar.gz", data, "agent")
	other := d
	other.sha256 = hash([]byte("another"))
	long := d
	long.limits.download = int64(len(data)) - 1
	chunked := long
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cut.tar.gz" {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			_, _ = w.Write(data[:len(data)/2])
			return
		}
		_, _ = w.Write(data[:len(data)/2])
		_ = http.NewResponseController(w).Flush() // now it does not say its length
		_, _ = w.Write(data[len(data)/2:])
	}))
	t.Cleanup(srv.Close)
	chunked.url = srv.URL + "/a.tar.gz"
	cut := d
	cut.url = srv.URL + "/cut.tar.gz"
	for name, c := range map[string]struct {
		d   download
		why string
	}{
		"another byte":                {other, "the download is not the pinned archive (its SHA-256 is another)"},
		"too long":                    {long, "the download is larger than 1 MB"},
		"too long, without saying so": {chunked, "the download is larger than 1 MB"},
		"cut off":                     {cut, "the download stopped before its end"},
	} {
		dir := t.TempDir()
		if err := fetch(t.Context(), c.d, dir); err == nil || cause(err).Error() != c.why {
			t.Errorf("%s: %v", name, err)
		}
		if got := names(t, dir); len(got) > 1 || len(got) == 1 && got[0] != ".download" {
			t.Errorf("%s: it wrote %v", name, got)
		}
	}
}

// Some servers call a .tar.gz an encoding of a .tar, and Go would unpack it on the way.
func TestFetchKeepsTheBytes(t *testing.T) {
	data := tarGz(t, part{name: "agent", body: "a program"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	d := download{url: srv.URL + "/a.tar.gz", sha256: hash(data), entry: "agent", limits: agentLimits()}
	if err := fetch(t.Context(), d, dir); err != nil || content(t, filepath.Join(dir, "agent")) != "a program" {
		t.Error(err)
	}
}

// The disk needs twice the size of what comes: of the download before it starts, of what it holds before that is written.
func TestFetchRoom(t *testing.T) {
	data := tarGz(t, part{name: "agent", body: strings.Repeat("0", 5_000_000)})
	free := freeBytes
	t.Cleanup(func() { freeBytes = free })
	d, gets := served(t, "a.tar.gz", data, "agent")
	for _, c := range []struct {
		free int64
		gets int32
		why  string
	}{
		{int64(2*len(data)) - 1, 1, "the disk needs 1 MB more free space"}, // the server is asked, for the size
		{7_100_000, 1, "the disk needs 3 MB more free space"},
		{10_000_000, 1, ""},
	} {
		freeBytes = func(string) (int64, error) { return c.free, nil }
		gets.Store(0)
		dir := t.TempDir()
		if err := fetch(t.Context(), d, dir); (err == nil) != (c.why == "") || err != nil && err.Error() != c.why {
			t.Errorf("with %d free: %v", c.free, err)
		}
		if gets.Load() != c.gets {
			t.Errorf("with %d free: %d downloads", c.free, gets.Load())
		}
		if _, err := os.Stat(filepath.Join(dir, "agent")); (err == nil) != (c.why == "") {
			t.Errorf("with %d free: %v", c.free, err)
		}
	}
	freeBytes = func(string) (int64, error) { return 0, errors.New("nobody knows") }
	if err := fetch(t.Context(), d, t.TempDir()); err != nil {
		t.Errorf("without an answer of the disk: %v", err)
	}
	if n, err := free(t.TempDir()); err != nil || n < 1<<20 {
		t.Errorf("this disk has %d bytes free: %v", n, err)
	}
}

func TestFetchStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	d, _ := served(t, "a.tar.gz", tarGz(t, part{name: "agent", body: "x"}), "agent")
	dir := t.TempDir()
	if err := d.get(t.Context(), filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(dir, "a"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cancel()
	if err := eachInTar(ctx, f, func(r io.Reader) (io.Reader, error) { return gzip.NewReader(r) }, func(member, io.Reader) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("an unpack that was stopped says %v", err)
	}
}

const here = "linux-arm64" // the tests' archives are for no system: this one's names are the least strict

// listedAt is an agent of the list with this archive.
func listedAt(d download) contract.ListedAgent {
	return contract.ListedAgent{Kind: "goose", Name: "Goose", Version: "1", Args: []string{"acp"},
		Archives: map[string]contract.ListedArchive{here: {URL: d.url, SHA256: d.sha256, Entry: d.entry}}}
}
