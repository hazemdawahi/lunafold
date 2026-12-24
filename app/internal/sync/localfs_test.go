package sync

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	gosync "sync"
	"syscall"
	"testing"
	"time"
)

func openTestRoot(t *testing.T) (*localFS, string) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "space")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	fs, err := openRoot(root, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	return fs, dir
}

// makeSymlink is os.Symlink; a Windows user without the right to make links skips the test.
func makeSymlink(t testing.TB, target, link string) {
	t.Helper()
	err := os.Symlink(target, link)
	if errors.Is(err, syscall.Errno(1314)) { // ERROR_PRIVILEGE_NOT_HELD
		t.Skip("this user may not make symlinks (Developer Mode is off)")
	}
	if err != nil {
		t.Fatal(err)
	}
}

func writeString(s string) func(io.Writer) error {
	return func(w io.Writer) error { _, err := io.WriteString(w, s); return err }
}

func listNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func TestLocalFSWritesAtomically(t *testing.T) {
	fs, _ := openTestRoot(t)
	mtime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixMilli()
	st, err := fs.writeFile("a/b/c.txt", true, mtime, writeString("hello"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Kind != kindFile || st.Size != 5 || st.exec() == fs.windows || st.MtimeNs != mtime*1e6 {
		t.Fatalf("stat %+v", st)
	}
	b, err := os.ReadFile(filepath.Join(fs.root, "a/b/c.txt"))
	if err != nil || string(b) != "hello" {
		t.Fatalf("content %q, %v", b, err)
	}
	// A failing writer leaves neither the target nor a temp file.
	_, err = fs.writeFile("a/b/d.txt", false, 0, func(w io.Writer) error { return errors.New("download failed") }, nil)
	if err == nil {
		t.Fatal("writer error ignored")
	}
	if names := listNames(t, filepath.Join(fs.root, "a/b")); len(names) != 1 || names[0] != "c.txt" {
		t.Fatalf("leftovers: %v", names)
	}
	// The check sees the current target and can abort the replacement (state.md §8.1).
	_, err = fs.writeFile("a/b/c.txt", false, 0, writeString("remote"), func(cur localStat) error {
		if cur.sameFile(st) {
			return nil
		}
		return errLocalChanged
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fs.root, "a/b/c.txt"), []byte("edited locally"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = fs.writeFile("a/b/c.txt", false, 0, writeString("remote 2"), func(cur localStat) error {
		if cur.Size == int64(len("remote")) {
			return nil
		}
		return errLocalChanged
	})
	if !errors.Is(err, errLocalChanged) {
		t.Fatalf("err = %v, want errLocalChanged", err)
	}
	if b, _ := os.ReadFile(filepath.Join(fs.root, "a/b/c.txt")); string(b) != "edited locally" {
		t.Fatalf("local edit overwritten: %q", b)
	}
	if names := listNames(t, filepath.Join(fs.root, "a/b")); len(names) != 1 {
		t.Fatalf("leftovers: %v", names)
	}
	// A directory is never replaced by a file.
	if err := os.Mkdir(filepath.Join(fs.root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.writeFile("dir", false, 0, writeString("x"), nil); err == nil {
		t.Fatal("a directory was replaced by a file")
	}
}

func TestLocalFSRefusesSymlinkedParents(t *testing.T) {
	fs, dir := openTestRoot(t)
	outside := filepath.Join(dir, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "victim.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeSymlink(t, outside, filepath.Join(fs.root, "link"))
	makeSymlink(t, "../outside/victim.txt", filepath.Join(fs.root, "filelink"))
	var unsafe *unsafePathError
	if _, err := fs.writeFile("link/victim.txt", false, 0, writeString("pwned"), nil); !errors.As(err, &unsafe) {
		t.Fatalf("write through a symlinked parent: %v", err)
	}
	if _, err := fs.writeFile("link/new/x.txt", false, 0, writeString("pwned"), nil); !errors.As(err, &unsafe) {
		t.Fatalf("mkdir through a symlinked parent: %v", err)
	}
	if _, err := fs.mkdir("link/sub"); !errors.As(err, &unsafe) {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fs.remove("link/victim.txt", false); !errors.As(err, &unsafe) {
		t.Fatalf("remove: %v", err)
	}
	if _, _, err := fs.openFile("link/victim.txt"); !errors.As(err, &unsafe) {
		t.Fatalf("read through a symlinked parent: %v", err)
	}
	if _, _, err := fs.openFile("filelink"); !errors.As(err, &unsafe) {
		t.Fatalf("read of a symlink: %v", err)
	}
	if _, err := fs.lstat("link/victim.txt"); !errors.As(err, &unsafe) {
		t.Fatalf("lstat: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "victim.txt")); string(b) != "keep" {
		t.Fatal("a file outside the space changed")
	}
	if names := listNames(t, outside); len(names) != 1 {
		t.Fatalf("files created outside the space: %v", names)
	}
	// Replacing the symlink itself is allowed: the link is replaced, its target untouched.
	if _, err := fs.writeFile("filelink", false, 0, writeString("own"), nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "victim.txt")); string(b) != "keep" {
		t.Fatal("the symlink target was written")
	}
	st, err := fs.writeSymlink("rel", "../outside", nil)
	if err != nil || st.Kind != kindSymlink {
		t.Fatalf("writeSymlink %+v %v", st, err)
	}
	if target, err := fs.readlink("rel"); err != nil || target != "../outside" {
		t.Fatalf("readlink %q %v", target, err)
	}
	// A file where a directory is expected.
	if _, err := fs.writeFile("rel2", false, 0, writeString("f"), nil); err != nil {
		t.Fatal(err)
	}
	var nd *notDirError
	if _, err := fs.writeFile("rel2/x", false, 0, writeString("f"), nil); !errors.As(err, &nd) {
		t.Fatalf("file parent: %v", err)
	}
}

// Paths from the feed are checked again at the filesystem layer: no "..", "." or empty segment,
// no absolute path, no NUL can reach outside the root whatever the tree holds.
func TestLocalFSRejectsEscapingPaths(t *testing.T) {
	fs, dir := openTestRoot(t)
	if err := os.Mkdir(filepath.Join(fs.root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	var unsafe *unsafePathError
	check := func(op, p string, err error) {
		t.Helper()
		if !errors.As(err, &unsafe) {
			t.Errorf("%s(%q): %v, want unsafePathError", op, p, err)
		}
	}
	for _, p := range []string{"..", "../x", "a/..", "a/../../x", "/tmp/x", "a//x", "a/./x", "a/", "./x", "x\x00y"} {
		_, err := fs.writeFile(p, false, 0, writeString("escaped"), nil)
		check("writeFile", p, err)
		_, err = fs.writeSymlink(p, "target", nil)
		check("writeSymlink", p, err)
		_, err = fs.mkdir(p)
		check("mkdir", p, err)
		check("remove", p, fs.remove(p, true))
		_, err = fs.lstat(p)
		check("lstat", p, err)
		_, _, err = fs.openFile(p)
		check("openFile", p, err)
		_, err = fs.readlink(p)
		check("readlink", p, err)
		check("rename to", p, fs.rename("a", p))
		check("rename from", p, fs.rename(p, "b"))
		fd, err := fs.openDir(p, true)
		if err == nil {
			closeDir(fd)
		}
		check("openDir", p, err)
	}
	if names := listNames(t, dir); len(names) != 1 || names[0] != "space" {
		t.Fatalf("entries next to the root: %v", names)
	}
	if names := listNames(t, fs.root); len(names) != 1 || names[0] != "a" {
		t.Fatalf("entries in the root: %v", names)
	}
}

func TestLocalFSRenameRemoveAndIdentity(t *testing.T) {
	fs, dir := openTestRoot(t)
	for _, p := range []string{"a", "b"} {
		if _, err := fs.writeFile(p, false, 0, writeString(p), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := fs.rename("a", "b"); err == nil {
		t.Fatal("rename replaced an existing file")
	}
	if err := fs.rename("a", "c/d"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(fs.root, "c/d")); string(b) != "a" {
		t.Fatal("rename lost content")
	}
	if err := fs.remove("c", true); err == nil {
		t.Fatal("removed a non-empty directory")
	}
	if err := fs.remove("missing/x", false); err != nil {
		t.Fatalf("missing path: %v", err)
	}
	id1, err := fs.identity()
	if err != nil {
		t.Fatal(err)
	}
	if id2, _ := fs.identity(); id2 != id1 || fs.stale() {
		t.Fatal("identity not stable")
	}
	// The folder is replaced by another one with the same path.
	if err := os.Rename(fs.root, filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	if !fs.stale() {
		t.Fatal("a removed root is not stale")
	}
	if err := os.Mkdir(fs.root, 0o755); err != nil {
		t.Fatal(err)
	}
	fs2, err := openRoot(fs.root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer fs2.Close()
	if id3, _ := fs2.identity(); id3 == id1 {
		t.Fatal("a new folder has the old tree identity")
	}
	if !fs.stale() {
		t.Fatal("a replaced root is not stale")
	}
}

func TestWatcherReportsChanges(t *testing.T) {
	needWatcher(t)
	fs, _ := openTestRoot(t)
	if err := os.MkdirAll(filepath.Join(fs.root, "skip"), 0o755); err != nil {
		t.Fatal(err)
	}
	var mu gosync.Mutex
	seen := map[string]bool{}
	got := make(chan struct{}, 100)
	w, err := startWatcher(fs.root, func(rel string) bool { return rel == "skip" }, func(rel []string, all bool) {
		mu.Lock()
		for _, r := range rel {
			seen[r] = true
		}
		mu.Unlock()
		select { // a wake-up for the wait below; one already queued does as well
		case got <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	var closeOnce gosync.Once
	closeWatcher := func() { closeOnce.Do(func() { w.Close() }) }
	defer closeWatcher()
	time.Sleep(200 * time.Millisecond) // FSEvents starts delivering shortly after the stream starts
	if err := os.MkdirAll(filepath.Join(fs.root, "d/e"), 0o755); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(fs.root, "d/e/f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Second)
	for {
		mu.Lock()
		ok := seen["d/e/f.txt"]
		mu.Unlock()
		if ok {
			break
		}
		select {
		case <-got:
		case <-deadline:
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("no event for d/e/f.txt; seen %v", seen)
		}
	}
	// The watcher goes on reporting (f.txt's write, …): stop it first. Close returns after its last
	// callback, so every path it reported is checked and none is added while seen is read.
	closeWatcher()
	mu.Lock()
	defer mu.Unlock()
	for r := range seen {
		if strings.HasPrefix(r, "/") || strings.HasPrefix(r, "..") {
			t.Fatalf("non-relative path %q", r)
		}
	}
}
