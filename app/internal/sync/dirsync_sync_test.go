package sync

import (
	"fmt"
	"slices"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The folders a change touched are on disk before the records that describe it (state.md §5.4,
// D-323; reliability audit, gap 15).

type diskEvent struct{ op, path string }

// diskLog records what the package puts on the disk while a test asks for it. fsTrace is set once
// here, before any engine runs, so no engine reads the variable while a test changes it.
var diskLog struct {
	mu     gosync.Mutex
	on     bool
	events []diskEvent
}

// onDisk, while a test sets it, runs right after each change that the package made on the disk.
var onDisk atomic.Pointer[func(op, path string)]

func init() {
	fsTrace = func(op, path string) {
		if fn := onDisk.Load(); fn != nil {
			(*fn)(op, path)
		}
		diskLog.mu.Lock()
		if diskLog.on {
			diskLog.events = append(diskLog.events, diskEvent{op, path})
		}
		diskLog.mu.Unlock()
	}
}

// recordDisk starts the disk log and returns what it holds so far; it ends with the test.
func recordDisk(t *testing.T) func() []diskEvent {
	t.Helper()
	diskLog.mu.Lock()
	diskLog.on, diskLog.events = true, nil
	diskLog.mu.Unlock()
	t.Cleanup(func() {
		diskLog.mu.Lock()
		diskLog.on, diskLog.events = false, nil
		diskLog.mu.Unlock()
	})
	return func() []diskEvent {
		diskLog.mu.Lock()
		defer diskLog.mu.Unlock()
		return append([]diskEvent(nil), diskLog.events...)
	}
}

// indexAfter is the first index after from of the event, or -1.
func indexAfter(log []diskEvent, from int, ev diskEvent) int {
	for i := from + 1; i < len(log); i++ {
		if log[i] == ev {
			return i
		}
	}
	return -1
}

// A device that downloaded a new file, a new version, a file in new folders and a remote delete
// flushes each folder it changed before it saves the record of that change. A power cut then
// cannot leave a saved record whose rename or removal is not on disk: the next scan would commit a
// delete of the new file, the old bytes of the changed one, and the deleted file again.
func TestApplySyncsTheFolderBeforeItSavesTheRecord(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"a/old.txt": "v1", "gone/bye.txt": "deleted soon"}))
	b := c.device("Beta", contract.DeviceLaptop)
	b.apply()
	a.write("a/new.txt", "new")
	a.write("a/old.txt", "v2, changed on Alpha")
	a.write("deep/er/x.txt", "in two new folders")
	a.remove("gone/bye.txt")
	a.flush()

	events := recordDisk(t)
	b.apply()
	log := events()
	b.mustRead("a/new.txt", "new")
	b.mustRead("a/old.txt", "v2, changed on Alpha")
	if b.exists("gone/bye.txt") {
		t.Fatal("the remote delete was not applied")
	}
	for _, tc := range []struct{ op, path, folder string }{
		{"rename", "a/new.txt", "a"},
		{"rename", "a/old.txt", "a"},
		{"rename", "deep/er/x.txt", "deep/er"},
		{"mkdir", "deep", ""},
		{"mkdir", "deep/er", "deep"},
		{"remove", "gone/bye.txt", "gone"},
	} {
		done := indexAfter(log, -1, diskEvent{tc.op, tc.path})
		if done < 0 {
			t.Fatalf("no %s of %s in the disk log: %v", tc.op, tc.path, log)
		}
		saved := indexAfter(log, done, diskEvent{"save", tc.path})
		if saved < 0 {
			t.Fatalf("the record of %s was not saved after its %s: %v", tc.path, tc.op, log)
		}
		synced := indexAfter(log, done, diskEvent{"syncdir", tc.folder})
		if synced < 0 || synced > saved {
			t.Fatalf("the %s of %s is not on disk when its record is saved: no flush of folder %q between them (flush at %d, save at %d)\n%s",
				tc.op, tc.path, tc.folder, synced, saved, fmtDisk(log))
		}
	}
}

func fmtDisk(log []diskEvent) string {
	out := ""
	for i, e := range log {
		out += fmt.Sprintf("%3d %-8s %q\n", i, e.op, e.path)
	}
	return out
}

// The folders are flushed once each for a batch of changes, not once per file.
func TestApplySyncsEachFolderOnce(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	files := map[string]string{}
	for i := range 40 {
		p, content := fmt.Sprintf("many/f%02d.txt", i), fmt.Sprintf("file %d", i)
		files[p] = content
		a.write(p, content)
	}
	a.flush()
	events := recordDisk(t)
	b.apply()
	n := 0
	for _, e := range events() {
		if e == (diskEvent{"syncdir", "many"}) {
			n++
		}
	}
	for p, want := range files {
		b.mustRead(p, want)
	}
	if n == 0 || n > 3 {
		t.Fatalf("folder many was flushed %d times for 40 files in one pull, want 1 to 3", n)
	}
}

// A folder is deleted, or another one takes its place, right after a file of another computer was put in it: the file
// is gone with the folder. That is a write that failed, so the device tries it again (state.md §8.1).
func TestApplyWritesAFileAgainThatWentWithItsFolder(t *testing.T) {
	for name, next := range map[string]func(d *device){
		"another folder takes its place": func(d *device) { d.mv("went/a", "went/b") },
		"the folder is made again":       func(d *device) { d.mkdir("went/b") },
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			a.write("went/a/x.txt", "x")
			a.flush()
			b.apply()
			b.write("went/b/one.txt", "of Beta")
			b.flush()
			var once gosync.Once
			fn := func(op, path string) {
				if op == "rename" && path == "went/b/one.txt" {
					once.Do(func() {
						a.remove("went/b")
						next(a)
					})
				}
			}
			onDisk.Store(&fn)
			defer onDisk.Store(nil)
			a.apply()
			onDisk.Store(nil)
			eventually(t, 20*time.Second, "the same files on both computers", func() bool {
				a.flush()
				b.flush()
				return slices.Equal(a.tree(), b.tree())
			})
			a.mustRead("went/b/one.txt", "of Beta")
			b.mustRead("went/b/one.txt", "of Beta")
			if moved := name == "another folder takes its place"; a.exists("went/b/x.txt") != moved || a.exists("went/a") == moved {
				t.Errorf("Alpha holds %v", a.tree())
			}
		})
	}
}
