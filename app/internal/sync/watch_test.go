package sync

import (
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A file made in a folder that was renamed before, or moved into a new folder at once, reaches the router without a
// full scan.
func TestWatcherSeesFilesInRenamedFolders(t *testing.T) {
	c := newCluster(t)
	d := c.device("Server", contract.DeviceMachine, withWatcher(100*time.Millisecond))
	arrive := func(paths ...string) {
		t.Helper()
		eventually(t, 30*time.Second, fmt.Sprint(paths), func() bool {
			return !slices.ContainsFunc(paths, func(p string) bool { _, ok := c.entry(p); return !ok })
		})
	}
	d.write("a/one.txt", "1")
	d.write("a/sub/one.txt", "1")
	arrive("a/one.txt", "a/sub/one.txt")
	d.mv("a", "b")
	arrive("b/one.txt", "b/sub/one.txt")
	d.write("b/sub/two.txt", "2")
	arrive("b/sub/two.txt")
	d.write("b/two.txt", "2")
	arrive("b/two.txt")
	d.mkdir("work")
	d.mv("b", "work/b")
	arrive("work/b/two.txt", "work/b/sub/two.txt")
	d.write("work/b/sub/three.txt", "3")
	arrive("work/b/sub/three.txt")
	d.write("work/b/three.txt", "3")
	arrive("work/b/three.txt")
}

// inotify has a watch for every folder of the space and for no other, whatever was made, moved and deleted in it.
func TestInotifyWatchesWhatIsThere(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("inotify")
	}
	seed := time.Now().UnixNano()
	r := rand.New(rand.NewSource(seed))
	root, out := t.TempDir(), t.TempDir()
	w, err := startFsnotify(root, nil, func([]string, bool) {})
	if err != nil {
		t.Fatal(err)
	}
	fw := w.(*fsnotifyWatcher)
	dirs := func() []string {
		var list []string
		_ = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
			if err == nil && e.IsDir() {
				list = append(list, p)
			}
			return nil
		})
		slices.Sort(list)
		return list
	}
	same := func() bool {
		watched := fw.w.WatchList()
		slices.Sort(watched)
		return slices.Equal(watched, dirs())
	}
	for round := range 40 {
		for i := range 12 {
			all := dirs()
			a, b := all[r.Intn(len(all))], filepath.Join(all[r.Intn(len(all))], string(rune('a'+r.Intn(4))))
			switch r.Intn(6) {
			case 0, 1:
				_ = os.MkdirAll(filepath.Join(b, "sub"), 0o755)
			case 2, 3: // into a folder made just now
				n := filepath.Join(root, fmt.Sprintf("n%d-%d", round, i))
				if a != root && os.Mkdir(n, 0o755) == nil {
					_ = os.Rename(a, filepath.Join(n, "x"))
				}
			case 4:
				if a != root {
					_ = os.Rename(a, b)
				}
			case 5:
				if a != root && r.Intn(2) == 0 {
					_ = os.RemoveAll(a)
				} else if a != root {
					_ = os.Rename(a, filepath.Join(out, fmt.Sprintf("%d-%d", round, i)))
				}
			}
		}
		for end := time.Now().Add(20 * time.Second); !same(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("seed %d, round %d: watched %q\nthere %q", seed, round, fw.w.WatchList(), dirs())
			}
		}
	}
	// Renamed and deleted at once: fsnotify fails to drop such a watch, and that must not stop the others.
	for i := range 200 {
		a, b := filepath.Join(root, "gone"), filepath.Join(root, fmt.Sprint("g", i))
		if err := os.MkdirAll(filepath.Join(a, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		eventually(t, 20*time.Second, fmt.Sprint("the watch of round ", i), same)
		_ = os.Rename(a, b)
		_ = os.RemoveAll(b)
	}
	// Events were lost: the folders they told of are watched all the same.
	want := len(dirs()) + 1
	fw.w.Remove(root)
	if err := os.Mkdir(filepath.Join(root, "unseen"), 0o755); err != nil {
		t.Fatal(err)
	}
	fw.w.Errors <- fsnotify.ErrEventOverflow
	eventually(t, 20*time.Second, "the folders after an overflow", func() bool { return len(fw.w.WatchList()) == want && same() })
	if err := fw.Close(); err != nil || len(fw.ids) != want || len(fw.at) != want {
		t.Errorf("%d paths and %d folders kept for %d (%v)", len(fw.ids), len(fw.at), want, err)
	}
}
