package sync

import (
	"errors"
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

// A folder can move between the look at it and its watch. Two that swap their places are watched under the names they have then:
// the watch of the one must not go when the other is found. And one that moved, and moves on out of the space, takes the
// watches of the folders in it along.
func TestInotifyAFolderMovesWhileItIsLookedAt(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("inotify")
	}
	root, out := t.TempDir(), t.TempDir()
	a, b, c := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c")
	mv := func(moves ...string) {
		t.Helper()
		for i := 0; i < len(moves); i += 2 {
			if err := os.Rename(moves[i], moves[i+1]); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := errors.Join(os.MkdirAll(filepath.Join(a, "sub"), 0o755), os.Mkdir(b, 0o755)); err != nil {
		t.Fatal(err)
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	made := make(chan string, 100)
	go func() {
		for ev := range w.Events {
			if ev.Has(fsnotify.Create) {
				made <- ev.Name
			}
		}
	}()
	fw := &fsnotifyWatcher{w: w, root: root, at: map[dirID]string{}, ids: map[string]dirID{}}
	look := func(at string, then func()) {
		t.Helper()
		fw.looked = func(p string) {
			if p == at {
				fw.looked = nil
				then()
			}
		}
	}

	look(a, func() { mv(a, a+".x", b, a, a+".x", b) })
	if err := fw.addTree(root); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{a, b, filepath.Join(b, "sub")} {
		f := filepath.Join(dir, "new.txt")
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		for got, late := "", time.After(10*time.Second); got != f; {
			select {
			case got = <-made:
			case <-late:
				t.Fatalf("nobody told of %s; watched are %q", f, w.WatchList())
			}
		}
	}

	mv(b, c)
	look(c, func() { mv(c, filepath.Join(out, "c")) })
	if err := fw.addTree(c); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if got := w.WatchList(); slices.Contains(got, filepath.Join(b, "sub")) || len(fw.ids) != 2 || len(fw.at) != 2 {
		t.Errorf("watched are %q (%d names, %d folders), and only the space's folder and a are there", got, len(fw.ids), len(fw.at))
	}
}

// A directory that moved is told so last of all, after the folder that it came to. When it has its new watch by then, that one hears of the
// move, and fsnotify drops it as a watch whose folder went away. A word about a folder that was at this place before comes late in the same way.
func TestInotifyALateWordTakesNoWatchAway(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("inotify")
	}
	for _, op := range []fsnotify.Op{fsnotify.Rename, fsnotify.Remove} {
		t.Run(op.String(), func(t *testing.T) {
			root := t.TempDir()
			a, x := filepath.Join(root, "n", "a"), filepath.Join(root, "n", "a", "x")
			if err := os.MkdirAll(x, 0o755); err != nil {
				t.Fatal(err)
			}
			told := make(chan []string, 64)
			w, err := startFsnotify(root, nil, func(rel []string, _ bool) { told <- rel })
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { w.Close() })
			fw := w.(*fsnotifyWatcher)
			isTold := func(name string) {
				t.Helper()
				for end := time.After(5 * time.Second); ; {
					select {
					case rel := <-told:
						if slices.Contains(rel, name) {
							return
						}
					case <-end:
						t.Fatalf("nobody was told of %s; watched are %q", name, fw.w.WatchList())
					}
				}
			}
			hears := func(name string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, name), []byte("text"), 0o644); err != nil {
					t.Fatal(err)
				}
				isTold(name)
			}
			hears("n/a/x/before")
			if op == fsnotify.Rename {
				_ = fw.w.Remove(a) // as fsnotify does before it says so
			}
			fw.w.Events <- fsnotify.Event{Name: a, Op: op}
			isTold("n/a") // what came while it had no watch is found by the look at the folder that this begins
			hears("n/a/after")
			hears("n/a/x/after")
		})
	}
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

// A folder that this user may not read, as the database of a container leaves behind, does not end the watcher, and it is
// watched once it opens (state.md §8.1, D-689).
func TestInotifyGoesOnPastAClosedFolder(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		t.Skip("inotify, for a user who may not read everything")
	}
	root := t.TempDir()
	data, late := filepath.Join(root, "data"), filepath.Join(root, "late")
	mode := func(dir string, mode fs.FileMode) {
		t.Helper()
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{filepath.Join(data, "in"), filepath.Join(root, "web")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _, _ = os.Chmod(data, 0o755), os.Chmod(late, 0o755) })
	mode(data, 0)
	named := make(chan string, 1000)
	w, err := startFsnotify(root, nil, func(rels []string, _ bool) {
		for _, rel := range rels {
			named <- rel
		}
	})
	if err != nil {
		t.Fatal("a closed folder ends the watcher: ", err)
	}
	defer w.Close()
	tells := func(rel string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, rel), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		for end := time.After(20 * time.Second); ; {
			select {
			case got := <-named:
				if got == rel {
					return
				}
			case <-end:
				t.Fatal("nobody told of ", rel)
			}
		}
	}
	tells("web/a.txt")
	if err := os.Mkdir(late, 0); err != nil { // one that comes closed
		t.Fatal(err)
	}
	tells("web/b.txt")
	mode(data, 0o755)
	mode(late, 0o755)
	eventually(t, 20*time.Second, "both are watched", func() bool {
		list := w.(*fsnotifyWatcher).w.WatchList()
		return slices.Contains(list, late) && slices.Contains(list, filepath.Join(data, "in"))
	})
	tells("late/c.txt")
	tells("data/in/d.txt")
}
