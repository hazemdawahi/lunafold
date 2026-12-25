package kept_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/kept"
)

var start = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func write(t *testing.T, p, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func keep(t *testing.T, s *kept.Store, set *kept.Set, lp, dp string, removed bool) {
	t.Helper()
	if err := s.Keep(set, lp, dp, removed); err != nil {
		t.Fatal(err)
	}
}

func TestAReplacedFileIsKeptAndComesBack(t *testing.T) {
	home := t.TempDir()
	clock := fakes.NewClock(start)
	s := kept.New(filepath.Join(home, ".lunafold", "kept"), clock)
	if sets, err := s.List(); err != nil || len(sets) != 0 {
		t.Fatalf("an empty store: %v %v", sets, err)
	}
	notes, script := filepath.Join(home, ".claude", "CLAUDE.md"), filepath.Join(home, ".claude", "skills", "pdf", "run.sh")
	write(t, notes, "mine", 0o600)
	write(t, script, "run", 0o700)
	set := s.Begin("claude", "Mac/Book ..")
	if _, err := os.Stat(filepath.Join(home, ".lunafold")); err == nil {
		t.Error("Begin wrote something")
	}
	keep(t, s, set, "config/CLAUDE.md", notes, false)
	keep(t, s, set, "config/skills/pdf/run.sh", script, true)
	want := filepath.Join(home, ".lunafold", "kept", "claude", "2026-12-01 100000 MacBook")
	if set.Dir != want {
		t.Errorf("folder %q, want %q", set.Dir, want)
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(want); err != nil || st.Mode().Perm() != 0o700 {
			t.Errorf("the folder: %v %v", st, err)
		}
	}
	if read(t, notes) != "mine" {
		t.Error("the file itself was touched")
	}

	write(t, notes, "theirs", 0o600)
	if err := os.RemoveAll(filepath.Dir(script)); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	sets, err := s.List()
	if err != nil || len(sets) != 1 || len(sets[0].Items) != 2 || sets[0].From != "Mac/Book .." || !sets[0].Items[1].Removed {
		t.Fatalf("sets %+v, %v", sets, err)
	}
	if err := s.Undo(sets[0]); err != nil {
		t.Fatal(err)
	}
	if read(t, notes) != "mine" || read(t, script) != "run" {
		t.Error("the undo did not bring the files back")
	}
	if st, err := os.Stat(script); runtime.GOOS != "windows" && (err != nil || st.Mode().Perm()&0o100 == 0) {
		t.Errorf("the script cannot run any more: %v %v", st, err)
	}
	sets, err = s.List()
	if err != nil || len(sets) != 2 || len(sets[0].Items) != 1 {
		t.Fatalf("after the undo: %+v, %v", sets, err)
	}
	if err := s.Undo(sets[0]); err != nil || read(t, notes) != "theirs" {
		t.Errorf("the undo of the undo: %q, %v", read(t, notes), err)
	}
}

func TestTwoSetsOfOneSecondStayApart(t *testing.T) {
	home := t.TempDir()
	s := kept.New(filepath.Join(home, "kept"), fakes.NewClock(start))
	p := filepath.Join(home, "f")
	for _, text := range []string{"one", "two"} {
		write(t, p, text, 0o600)
		keep(t, s, s.Begin("claude", "PC"), "config/CLAUDE.md", p, false)
	}
	sets, err := s.List()
	if err != nil || len(sets) != 2 {
		t.Fatalf("%+v, %v", sets, err)
	}
	if got := read(t, filepath.Join(sets[0].Dir, "config", "CLAUDE.md")); got != "two" {
		t.Errorf("the newest set has %q", got)
	}
}

func TestOldSetsGo(t *testing.T) {
	home := t.TempDir()
	clock := fakes.NewClock(start)
	s := kept.New(filepath.Join(home, "kept"), clock)
	p := filepath.Join(home, "f")
	write(t, p, "x", 0o600)
	keep(t, s, s.Begin("claude", "PC"), "config/CLAUDE.md", p, false)
	clock.Advance((contract.SetupKeptDays - 1) * 24 * time.Hour)
	keep(t, s, s.Begin("claude", "PC"), "config/CLAUDE.md", p, false)
	for _, c := range []struct {
		later time.Duration
		left  int
	}{{0, 2}, {25 * time.Hour, 1}, {31 * 24 * time.Hour, 0}} {
		clock.Advance(c.later)
		if err := s.Sweep(); err != nil {
			t.Fatal(err)
		}
		if sets, err := s.List(); err != nil || len(sets) != c.left {
			t.Errorf("%v later: %d sets, want %d (%v)", c.later, len(sets), c.left, err)
		}
	}
}

func TestALinkIsKeptAsALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a right there")
	}
	home := t.TempDir()
	s := kept.New(filepath.Join(home, "kept"), fakes.NewClock(start))
	p := filepath.Join(home, "link")
	if err := os.Symlink("nowhere", p); err != nil {
		t.Fatal(err)
	}
	set := s.Begin("claude", "")
	keep(t, s, set, "config/skills/pdf", p, false)
	if got, err := os.Readlink(filepath.Join(set.Dir, "config", "skills", "pdf")); err != nil || got != "nowhere" {
		t.Errorf("%q, %v", got, err)
	}
}

func TestNothingIsKeptOutsideTheFolder(t *testing.T) {
	home := t.TempDir()
	s := kept.New(filepath.Join(home, "kept"), fakes.NewClock(start))
	p := filepath.Join(home, "f")
	write(t, p, "x", 0o600)
	for _, lp := range []string{"../out", "config/../../out", "/etc/x", "index.json", ""} {
		if err := s.Keep(s.Begin("claude", "PC"), lp, p, false); err == nil {
			t.Errorf("%q was taken", lp)
		}
	}
}
