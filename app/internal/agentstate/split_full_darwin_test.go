package agentstate_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/diskimage"
)

// The disk gets full in the middle of the second session: the caller hears it, and nothing has its name.
func TestASplitOnAFullDisk(t *testing.T) {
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
	t.Run("on the small disk", func(t *testing.T) {
		t.Setenv("TMPDIR", on)
		t.Setenv("GOTMPDIR", on)
		eachAgent(t, func(t *testing.T, r *splitRig) {
			if !strings.HasPrefix(r.root, on) {
				t.Fatalf("the computer is at %s", r.root)
			}
			first, long := r.say("My own words"), strings.Repeat("a", 2<<20)
			full := func(own ...string) {
				t.Helper()
				writeFile(t, r.path, r.shared+strings.Join(own, ""))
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
				if err := filler.Truncate(max(0, fileSize(t, filler)-(1<<20))); err != nil { // room for a half of it
					t.Fatal(err)
				}
				text := r.shared + strings.Join(own, "")
				if made, err := r.s.SplitOff(t.Context(), r.sid, r.path, []byte(text), []byte(strings.Join(own, ""))); made || err == nil {
					t.Errorf("made %v, %v", made, err)
				}
				if err := os.Remove(filler.Name()); err != nil {
					t.Fatal(err)
				}
			}
			full(first, r.say(long))
			if all := r.seconds(t); len(all) != 0 {
				t.Fatalf("a cut session has its name: %v", all)
			}
			// One that is there and does not get the longer copy stays as it is.
			r.mustSplit(t, first)
			id, path, was := r.only(t)
			full(first, r.say(long))
			if _, _, now := r.only(t); now != was {
				t.Errorf("the second session has %d bytes, it had %d", len(now), len(was))
			}
			r.mustSplit(t, first, r.say(long))
			r.whole(t, id, path, "My own words", long)
		})
	})
}

func fileSize(t *testing.T, f *os.File) int64 {
	t.Helper()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}
