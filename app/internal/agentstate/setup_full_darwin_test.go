package agentstate_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/diskimage"
)

// A computer whose disk is full takes nothing, and breaks nothing: every file is as it was, or whole. When there is room
// again, everything comes by itself.
func TestTheSetupOnAFullDisk(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file, on := filepath.Join(dir, "disk.sparseimage"), filepath.Join(dir, "drive")
	if err := os.Mkdir(on, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"create", "-quiet", "-size", "40m", "-type", "SPARSE", "-fs", "HFS+", "-volname", "LFTEST", file},
		{"attach", "-quiet", "-nobrowse", "-noautoopen", "-mountpoint", on, file},
	} {
		if out, err := exec.Command("/usr/bin/hdiutil", args...).CombinedOutput(); err != nil {
			t.Skipf("no disk image here: hdiutil %s: %v %s", args[0], err, out)
		}
	}
	t.Cleanup(func() {
		detach := func() error { return exec.Command("/usr/bin/hdiutil", "detach", "-quiet", "-force", on).Run() }
		if err := diskimage.LetGo(on, detach); err != nil {
			t.Errorf("detaching %s: %v", on, err)
		}
	})
	var disk syscall.Statfs_t
	if err := syscall.Statfs(on, &disk); err != nil || disk.Blocks*uint64(disk.Bsize) > 100<<20 {
		t.Fatalf("%s is no small disk (%v)", on, err)
	}
	f := newFleet()
	text := strings.Repeat("a line of an agent\n", 20_000)
	book := f.laptop(t, bookID, "MacBook", map[string]string{"CLAUDE.md": "one\ntwo\n", "agents/a.md": "a\n", "agents/b.md": "b\n", "settings.json": allowText("Bash(ls)", "Bash(pwd)")})
	t.Run("on the small disk", func(t *testing.T) {
		t.Setenv("TMPDIR", on)
		t.Setenv("GOTMPDIR", on)
		desk := f.laptop(t, deskID, "Desktop", nil)
		if !strings.HasPrefix(desk.home, on) {
			t.Fatalf("the computer is at %s", desk.home)
		}
		f.meet(t, book, desk)
		want(t, "with room", "CLAUDE.md", "one\ntwo\n", desk)
		later(t)
		filler, err := os.Create(filepath.Join(on, "filler"))
		if err != nil {
			t.Fatal(err)
		}
		defer filler.Close()
		for size := 1 << 20; size > 0; size /= 2 {
			for err = nil; err == nil; {
				_, err = filler.Write(make([]byte, size))
			}
		}
		_ = filler.Sync()
		book.write(t, "CLAUDE.md", "one\ntwo\nthree\n")
		book.write(t, "agents/a.md", text)
		book.write(t, "agents/new.md", text)
		book.write(t, "settings.json", allowText("Bash(ls)"))
		failed := 0
		for range 20 {
			f.clock.Advance(debounce)
			book.run(t)
			desk.s.OnHead(ns, f.storage.Head(ns))
			if desk.s.RunOnce(context.Background()) != nil {
				failed++
			}
			for rel, whole := range map[string][]string{"CLAUDE.md": {"one\ntwo\n", "one\ntwo\nthree\n"}, "agents/a.md": {"a\n", text}, "agents/new.md": {"", text}, "agents/b.md": {"b\n"}} {
				if got := desk.read(t, rel); got != whole[0] && got != whole[len(whole)-1] {
					t.Fatalf("%s is cut: %d bytes", rel, len(got))
				}
			}
		}
		if failed == 0 {
			t.Fatal("the disk was never full")
		}
		if err := os.Remove(filler.Name()); err != nil {
			t.Fatal(err)
		}
		_ = filler.Close()
		f.clock.Advance(10 * 60 * 1e9)
		f.meet(t, book, desk)
		want(t, "with room again", "CLAUDE.md", "one\ntwo\nthree\n", book, desk)
		want(t, "with room again", "agents/new.md", text, desk)
		want(t, "with room again", "agents/a.md", text, desk)
		if got := desk.allowed(t); len(got) != 1 {
			t.Errorf("it allows %v", got)
		}
		if got := desk.keptTexts(t, "agents/a.md"); len(got) == 0 || got[0] != "a\n" {
			t.Errorf("kept %d copies", len(got))
		}
	})
}
