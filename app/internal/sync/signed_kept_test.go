package sync

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

type keptWorld struct {
	*keptFiles
	t     *testing.T
	root  *localFS
	clock *fakes.Clock
}

func newKept(t *testing.T) *keptWorld {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := openRoot(filepath.Join(dir, "dev"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	clock := fakes.NewClock(time.Date(2026, 12, 30, 11, 49, 12, 0, time.UTC))
	return &keptWorld{&keptFiles{dir: filepath.Join(dir, ".lunafold", "kept", "files"), clock: clock}, t, root, clock}
}

func (w *keptWorld) write(p, text string, mode os.FileMode) {
	w.t.Helper()
	at := filepath.Join(w.root.root, filepath.FromSlash(p))
	if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte(text), mode)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *keptWorld) reads(at, want string) {
	w.t.Helper()
	if b, err := os.ReadFile(at); err != nil || string(b) != want {
		w.t.Fatalf("%s is %q (%v), want %q", at, b, err, want)
	}
}

func (w *keptWorld) folders() []string {
	w.t.Helper()
	all, err := os.ReadDir(w.dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		w.t.Fatal(err)
	}
	var names []string
	for _, d := range all {
		names = append(names, d.Name())
	}
	return names
}

func TestKeptFilesAreACopyAndTheFileStays(t *testing.T) {
	w := newKept(t)
	w.write("work/shop/café.txt", "what was here", 0o755)
	w.write("work/app.db", "rows", 0o644)
	w.write("work/app.db-wal", "more rows", 0o644)
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	from := filepath.Join(w.root.root, "work", "shop", "café.txt")
	if err := os.Chtimes(from, old, old); err != nil {
		t.Fatal(err)
	}
	place, err := w.put(w.root, "work/shop/café.txt")
	if err != nil || filepath.Base(place) != "2026-12-30 114912" {
		t.Fatal(place, err)
	}
	kept := filepath.Join(place, "work", "shop", "café.txt")
	w.reads(from, "what was here") // a program that ends now has lost nothing, and finds no delete
	w.reads(kept, "what was here")
	st, err := os.Stat(kept)
	if err != nil || !st.ModTime().Equal(old) || runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
		t.Fatal(st.ModTime(), st.Mode(), err)
	}
	// a program that saves in place changes the file and never the copy
	w.write("work/shop/café.txt", "newer", 0o755)
	w.reads(kept, "what was here")

	// a database and its -wal go together, into a place of their own in the same second
	if place, err = w.put(w.root, "work/app.db", "work/app.db-wal"); err != nil || filepath.Base(place) != "2026-12-30 114912 2" {
		t.Fatal(place, err)
	}
	w.reads(filepath.Join(place, "work", "app.db"), "rows")
	w.reads(filepath.Join(place, "work", "app.db-wal"), "more rows")
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(place); err != nil || st.Mode().Perm() != 0o700 {
			t.Fatal(st.Mode(), err)
		}
	}
}

func TestKeptFilesOfALink(t *testing.T) {
	w := newKept(t)
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("not of the folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(w.root.root, "link")); err != nil {
		t.Skip("no links here:", err)
	}
	place, err := w.put(w.root, "link")
	if runtime.GOOS == "windows" { // a link to a drive never syncs there, and nothing may take its place
		if err == nil || place != "" || len(w.folders()) != 0 {
			t.Fatal(place, err, w.folders())
		}
		outside = "beside.txt"
		if err := errors.Join(os.Remove(filepath.Join(w.root.root, "link")), os.Symlink(outside, filepath.Join(w.root.root, "link"))); err != nil {
			t.Fatal(err)
		}
		place, err = w.put(w.root, "link")
	}
	if err != nil {
		t.Fatal(err)
	}
	if to, err := os.Readlink(filepath.Join(place, "link")); err != nil || to != outside {
		t.Fatal(to, err)
	}
}

func TestNothingToKeep(t *testing.T) {
	w := newKept(t)
	w.write("work/.git/objects/ab/cdef0123456789cdef0123456789cdef012345", "object", 0o444)
	place, err := w.put(w.root, "gone.txt", "work", "work/.git/objects/ab/cdef0123456789cdef0123456789cdef012345")
	if err != nil || place != "" || len(w.folders()) != 0 {
		t.Fatal(place, err, w.folders())
	}
}

func TestAfterAnErrorNothingIsKeptAndNothingIsLeft(t *testing.T) {
	w := newKept(t)
	full := syscall.ENOSPC
	if at, err := w.add("work/a.txt", false, 0, func(out io.Writer) error {
		_, _ = out.Write([]byte("half"))
		return full
	}); !errors.Is(err, full) || strings.Contains(at, keptTime[:4]) || len(w.folders()) != 0 {
		t.Fatal(at, err, w.folders())
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	w.write("a.txt", "one", 0o644)
	w.write("b.txt", "nobody may read it", 0o000)
	if _, err := w.put(w.root, "a.txt", "b.txt"); err == nil || len(w.folders()) != 0 {
		t.Fatal("kept a part of what belongs together", err, w.folders())
	}
}

// A program writes the database while the copies are made: nothing of it counts, and the engine looks again.
func TestAFileThatChangesWhileItIsKept(t *testing.T) {
	w := newKept(t)
	w.write("app.db", "rows", 0o644)
	w.write("app.db-wal", "more", 0o644)
	once := true
	fsTrace = func(op, p string) {
		if op == "rename" && p == "app.db-wal" && once {
			once = false
			w.write("app.db", "rows that came meanwhile", 0o644)
		}
	}
	defer func() { fsTrace = nil }()
	if place, err := w.put(w.root, "app.db", "app.db-wal"); !errors.Is(err, errLocalChanged) || place != "" || len(w.folders()) != 0 {
		t.Fatal(place, err, w.folders())
	}
	w.reads(filepath.Join(w.root.root, "app.db"), "rows that came meanwhile")
	if _, err := w.put(w.root, "app.db", "app.db-wal"); err != nil {
		t.Fatal(err)
	}
}

func TestAddAVersionThatNobodySigned(t *testing.T) {
	w := newKept(t)
	at, err := w.add("work/notes.md", false, 1798599999000, func(out io.Writer) error {
		_, err := io.WriteString(out, "false")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	w.reads(at, "false")
	if _, err := os.Lstat(filepath.Join(w.root.root, "work")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("it is in the folder", err)
	}
	if at, err := w.add("../out.txt", false, 0, func(io.Writer) error { return nil }); err == nil {
		t.Fatal("a path that leads out", at)
	}
}

func TestKeptFilesGoAfterTheirDays(t *testing.T) {
	w := newKept(t)
	if err := w.sweep(); err != nil { // nothing was ever kept
		t.Fatal(err)
	}
	w.write("a.txt", "one", 0o644)
	if _, err := w.put(w.root, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.put(w.root, "a.txt"); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(w.dir, "my own notes")
	if err := os.Mkdir(mine, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(w.dir, "2001-01-01 000312"), 0o700); err != nil { // kept while the clock was wrong
		t.Fatal(err)
	}
	w.clock.Advance(contract.SetupKeptDays * 24 * time.Hour)
	if err := w.sweep(); err != nil || len(w.folders()) != 4 {
		t.Fatal("gone on the last day", w.folders(), err)
	}
	w.clock.Advance(time.Second)
	if err := w.sweep(); err != nil || strings.Join(w.folders(), ", ") != "2001-01-01 000312, my own notes" {
		t.Fatal(w.folders(), err)
	}
}

func TestTheLineOfWhatWasKept(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	const place = "~/.lunafold/kept/files/"
	if _, ok, err := s.replacedLine(1, place); ok || err != nil {
		t.Fatal(ok, err)
	}
	at := int64(contract.JobReportMs) * 100
	if err := errors.Join(s.replaced(at, "a"), s.replaced(at+5, "b", "c")); err != nil {
		t.Fatal(err)
	}
	c, ok, err := s.replacedLine(at+contract.JobReportMs, place)
	if err != nil || !ok || c.line() != "3 files here were put into ~/.lunafold/kept/files/ before newer ones took their place. (a, b, c)" {
		t.Fatal(c.line(), ok, err)
	}
	if _, ok, _ := s.replacedLine(at+5+contract.JobReportMs, place); ok {
		t.Fatal("said for ever")
	}
	many := make([]string, 50)
	if err := s.replaced(at+5+contract.JobReportMs, many...); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.replacedLine(at+6+contract.JobReportMs, place); c.Count != 50 || len(c.Paths) != reportPaths {
		t.Fatal(c.Count, len(c.Paths))
	}
}

func TestWhereKeptFilesAre(t *testing.T) {
	state := filepath.Join("home", ".lunafold", "state")
	if got := newKeptFiles(state, false, nil).dir; got != filepath.Join("home", ".lunafold", "kept", "files") {
		t.Error(got)
	}
	if got := newKeptFiles(state, true, nil).dir; got != filepath.Join(state, "kept", "files") {
		t.Error(got)
	}
}
