//go:build darwin || linux

package starts

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/diskimage"
)

// smallDiskEnv is the folder of a small disk for the test on Linux, such as a tmpfs of a container.
const smallDiskEnv = "LUNAFOLD_TEST_SMALL_DISK"

func smallDisk(t *testing.T) string {
	t.Helper()
	on := os.Getenv(smallDiskEnv)
	if runtime.GOOS == "darwin" {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		must(t, err)
		image := filepath.Join(dir, "disk.sparseimage")
		on = filepath.Join(dir, "drive")
		must(t, os.Mkdir(on, 0o755))
		for _, args := range [][]string{
			{"create", "-quiet", "-size", "20m", "-type", "SPARSE", "-fs", "APFS", "-volname", "LFTEST", image},
			{"attach", "-quiet", "-nobrowse", "-noautoopen", "-mountpoint", on, image},
		} {
			if out, err := exec.Command("/usr/bin/hdiutil", args...).CombinedOutput(); err != nil {
				t.Skipf("no disk image here: hdiutil %s: %v %s", args[0], err, out)
			}
		}
		t.Cleanup(func() {
			if err := diskimage.LetGo(on, func() error { return exec.Command("/usr/bin/hdiutil", "detach", "-quiet", "-force", on).Run() }); err != nil {
				t.Errorf("detaching %s: %v", on, err)
			}
		})
	}
	if on == "" {
		t.Skip("no small disk: " + smallDiskEnv + " is not set")
	}
	var st unix.Statfs_t
	must(t, unix.Statfs(on, &st))
	if total := int64(st.Blocks) * int64(st.Bsize); total >= 1<<30 { //nolint:unconvert // the types differ by system
		t.Fatalf("%s is on a disk of %d bytes: this test fills it", on, total)
	}
	return on
}

// fill fills a disk and keeps it full until the test lets go of it.
func fill(t *testing.T, path string) (letGo func()) {
	t.Helper()
	f, err := os.Create(path)
	must(t, err)
	// APFS gives room back a moment later than it says that there is none: full is what stays full.
	for full := 0; full < 3; full++ {
		for size := 1 << 16; size >= 1<<9; size >>= 1 {
			for err = nil; err == nil; {
				var n int
				if n, err = f.Write(make([]byte, size)); n > 0 && size > 1<<12 {
					full = 0
				}
			}
			if !errors.Is(err, unix.ENOSPC) {
				t.Fatal(err)
			}
		}
		unix.Sync()
		time.Sleep(200 * time.Millisecond)
	}
	// And now and then it does so once more, much later.
	done, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		for {
			select {
			case <-done:
				return
			case <-time.After(time.Millisecond):
				for err := error(nil); err == nil; {
					_, err = f.Write(make([]byte, 1<<9))
				}
			}
		}
	}()
	return sync.OnceFunc(func() {
		close(done)
		<-over
		f.Close()
	})
}

// A yes stands on the disk or is none.
func TestAFullDisk(t *testing.T) {
	disk := smallDisk(t)
	w := newWorld(t)
	w.notes = filepath.Join(disk, "starts")
	w.o.Notes = w.notes
	s, err := New(w.o)
	must(t, err)
	w.s = s
	filler := filepath.Join(disk, "filler")
	letGo := fill(t, filler)
	defer letGo()
	var m *contract.JobStartMsg
	for stood := 0; ; stood++ {
		m = w.msg()
		m.Command = fmt.Sprintf("echo %d %s", stood, strings.Repeat("x", 7000)) // each its own: the same one is refused
		r := w.ask(m)
		if r.State == contract.JobStartRefused && r.Why == contract.JobStartDisk {
			if left, err := os.ReadDir(w.notes); err != nil || len(left) != stood || s.Waiting() != stood {
				t.Fatalf("%d starts stand on the disk, and left are: %v, %v", stood, left, err)
			}
			break
		}
		// APFS can give room back in this very moment. Then the yes stands on the disk, and the next one is asked once it is full again.
		b, err := os.ReadFile(filepath.Join(w.notes, m.JobID+".json"))
		if r.State != contract.JobStartWaits || err != nil || !strings.Contains(string(b), m.Command) || stood == 5 {
			t.Fatalf("the answer after %d starts is %+v, and its note has %d bytes: %v", stood, r, len(b), err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	letGo()
	must(t, os.Remove(filler))
	eventually(t, "a yes with room again", func() bool { return w.ask(m).State == contract.JobStartWaits })
}
