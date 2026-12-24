package sync

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// These run on Windows only: `go test -run TestWindowsWatch ./internal/sync/`.

// toldBy collects what a watcher tells.
type toldBy struct {
	mu    gosync.Mutex
	paths []string
	all   int
}

func (h *toldBy) notify(rel []string, all bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.paths = append(h.paths, rel...)
	if all {
		h.all++
	}
}

func (h *toldBy) has(p string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.paths, p)
}

func (h *toldBy) take() (paths []string, all int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	paths, all = h.paths, h.all
	h.paths, h.all = nil, 0
	return paths, all
}

func (h *toldBy) wait(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		eventually(t, 20*time.Second, "news of "+p, func() bool { return h.has(p) })
	}
}

// watched is a watched folder in a folder of its own.
func watched(t *testing.T, before func(root string)) (string, *toldBy, *treeWatcher) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "top", "space")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if before != nil {
		before(root)
	}
	heard := &toldBy{}
	w, err := watchTree(root, 65536, skipWatch, heard.notify)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return root, heard, w
}

func put(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(p), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsWatchTellsWhatChanged(t *testing.T) {
	root, heard, _ := watched(t, func(root string) {
		put(t, filepath.Join(root, "src", "main.go"))
		put(t, filepath.Join(root, "node_modules", "x", "a.js"))
	})
	at := func(p string) string { return filepath.Join(root, filepath.FromSlash(p)) }
	put(t, at("src/new.go"))
	heard.wait(t, "src/new.go")
	if paths, all := heard.take(); slices.Contains(paths, "src") || all != 0 {
		t.Errorf("a new file in src: told %q, everything %d times", paths, all)
	}
	put(t, at("src/main.go")) // the same size
	heard.wait(t, "src/main.go")
	put(t, at("deep/er/日本 é.txt"))
	heard.wait(t, "deep", "deep/er", "deep/er/日本 é.txt")
	if err := os.Rename(at("src/new.go"), at("deep/moved.go")); err != nil {
		t.Fatal(err)
	}
	heard.wait(t, "deep/moved.go")
	heard.take()
	if err := os.Rename(at("deep/moved.go"), at("deep/again.go")); err != nil {
		t.Fatal(err)
	}
	heard.wait(t, "deep/moved.go", "deep/again.go")
	if err := os.Remove(at("src/main.go")); err != nil {
		t.Fatal(err)
	}
	heard.take()
	if err := os.RemoveAll(at("deep")); err != nil {
		t.Fatal(err)
	}
	heard.wait(t, "deep/er/日本 é.txt", "deep")
	put(t, at("node_modules/x/b.js"))
	put(t, at("last.txt"))
	heard.wait(t, "last.txt")
	paths, all := heard.take()
	for _, p := range paths {
		if strings.HasPrefix(p, "node_modules/") || strings.ContainsAny(p, `\:`) {
			t.Errorf("told %q", p)
		}
	}
	if all != 0 {
		t.Errorf("everything was told %d times", all)
	}
}

// A path that a program wrote in capitals or with short names is told as the folder lists it.
func TestWindowsWatchTellsTheNamesOnTheDisk(t *testing.T) {
	const dir, file = "long folder name", "long file name.txt"
	root, heard, w := watched(t, func(root string) { put(t, filepath.Join(root, dir, file)) })
	put(t, filepath.Join(root, strings.ToUpper(dir), strings.ToUpper(file)))
	heard.wait(t, dir+"/"+file)
	if paths, _ := heard.take(); slices.ContainsFunc(paths, func(p string) bool { return p != dir+"/"+file && p != dir }) {
		t.Errorf("written in capitals: told %q", paths)
	}

	name, err := windows.UTF16PtrFromString(filepath.Join(root, dir, file))
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := windows.GetShortPathName(name, &buf[0], uint32(len(buf))); err != nil {
		t.Fatal(err)
	}
	short := windows.UTF16ToString(buf)
	if !shortName(filepath.Base(short)) || !shortName(filepath.Base(filepath.Dir(short))) {
		t.Skipf("this volume makes no short names: %s", short)
	}
	rel := lastNames(short, `a\b`)
	if got, ok := w.long(rel); !ok || got != dir+`\`+file {
		t.Errorf("the long name of %s is %q, %v", rel, got, ok)
	}
	put(t, short)
	heard.wait(t, dir+"/"+file)
	if err := os.Remove(short); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(root, "last.txt"))
	heard.wait(t, "last.txt")
	paths, _ := heard.take()
	if slices.ContainsFunc(paths, func(p string) bool { return strings.Contains(p, "~") }) {
		t.Errorf("written and deleted by its short name: told %q", paths)
	}
}

// Changes that do not fit are told as "everything", and the watch goes on.
func TestWindowsWatchLosesEventsAndSaysSo(t *testing.T) {
	root, heard := t.TempDir(), &toldBy{}
	held, letGo := make(chan struct{}), make(chan struct{})
	var once gosync.Once
	w, err := watchTree(root, 4096, nil, func(rel []string, all bool) {
		heard.notify(rel, all)
		once.Do(func() { close(held); <-letGo })
	})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	put(t, filepath.Join(root, "first.txt"))
	<-held // nobody reads the events of the next 2,000 files
	for i := range 2000 {
		put(t, filepath.Join(root, "many", strings.Repeat("x", 20)+string(rune('a'+i%26)), "f"+strings.Repeat("y", i%40)+".txt"))
	}
	close(letGo)
	eventually(t, 20*time.Second, "word that events were lost", func() bool { heard.mu.Lock(); defer heard.mu.Unlock(); return heard.all > 0 })
	put(t, filepath.Join(root, "after.txt"))
	eventually(t, 20*time.Second, "news after it", func() bool { return heard.has("after.txt") })
}

func openHandles(t *testing.T) uint32 {
	t.Helper()
	var n uint32
	if ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount").Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&n))); ok == 0 {
		t.Fatal(err)
	}
	return n
}

// Close returns while nothing changes and while much does, tells nothing afterwards and leaves no handle.
func TestWindowsWatchCloses(t *testing.T) {
	root := t.TempDir()
	stop, stopped := make(chan struct{}), make(chan struct{})
	round := func() {
		heard := &toldBy{}
		w, err := watchTree(root, 65536, nil, heard.notify)
		if err != nil {
			t.Fatal(err)
		}
		runtime.Gosched()
		closed := make(chan struct{})
		go func() { w.Close(); w.Close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(20 * time.Second):
			t.Fatal("Close does not return")
		}
		heard.take()
		if err := os.WriteFile(filepath.Join(root, "late.txt"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if paths, all := heard.take(); len(paths) != 0 || all != 0 {
			t.Fatalf("told after Close: %q, %d", paths, all)
		}
	}
	round()
	before := openHandles(t)
	for range 100 {
		round()
	}
	if after := openHandles(t); after > before+50 { // two for each watcher; Go's own threads take a few
		t.Errorf("%d handles before a hundred watchers, %d after", before, after)
	}
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				_ = os.WriteFile(filepath.Join(root, "busy.txt"), []byte("x"), 0o644)
			}
		}
	}()
	defer func() { close(stop); <-stopped }()
	for range 100 {
		round()
	}
}

// The folder can be renamed while it is watched, and the watch goes with it. What Windows says to a new name for the
// folder above is printed: it refuses that for a folder with something open in it.
func TestWindowsWatchedFolderIsRenamed(t *testing.T) {
	root, heard, _ := watched(t, nil)
	top := filepath.Dir(root)
	moved := filepath.Join(top, "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatalf("a watched folder keeps its name: %v", err)
	}
	put(t, filepath.Join(moved, "sub", "a.txt"))
	heard.wait(t, "sub/a.txt")
	err := os.Rename(top, top+"2")
	t.Logf("STATUS the folder above a watched one, rename: %v", err)
	if err == nil {
		put(t, filepath.Join(top+"2", "moved", "b.txt"))
		heard.wait(t, "b.txt")
	}
}

// A folder that is deleted ends its watch, after one last word, and Close still returns.
func TestWindowsWatchEndsWithItsFolder(t *testing.T) {
	root, heard, w := watched(t, func(root string) { put(t, filepath.Join(root, "a.txt")) })
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.done:
	case <-time.After(20 * time.Second):
		t.Fatal("the watch of a deleted folder goes on")
	}
	if _, all := heard.take(); all == 0 || all > 3 {
		t.Errorf("everything was told %d times", all)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Errorf("the name of the deleted folder is still taken: %v", err)
	}
	if _, err := startWatcher(filepath.Join(root, "none"), nil, heard.notify); err == nil {
		t.Error("a folder that is not there is watched")
	}
	put(t, filepath.Join(root, "file"))
	if _, err := startWatcher(filepath.Join(root, "file"), nil, heard.notify); err == nil {
		t.Error("a file is watched")
	}
}
