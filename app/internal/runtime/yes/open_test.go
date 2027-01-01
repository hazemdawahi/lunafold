package yes

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A program that ended before its minute was over left the file with the code: the next one takes it away. Nothing of a person goes.
func TestRemoveOldPages(t *testing.T) {
	home := t.TempDir()
	put := func(old bool, folder string, files ...string) {
		t.Helper()
		dir := filepath.Join(home, folder)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if at := time.Now().Add(-2 * openFileFor); old {
			if err := os.Chtimes(dir, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	put(true, "lunafold-page-123", "lunafold.html")
	put(true, "lunafold-page-124") // its file is gone already
	put(false, "lunafold-page-125", "lunafold.html")
	put(true, "lunafold-page-126", "lunafold.html", "notes.txt")
	put(true, "lunafold-page-notes", "lunafold.html")
	put(true, "lunafold-page-", "lunafold.html")
	put(true, "123", "lunafold.html")
	if err := os.WriteFile(filepath.Join(home, "lunafold-page-127"), []byte("a file of the person"), 0o600); err != nil {
		t.Fatal(err)
	}
	RemoveOldPages(home)
	there := func(path string) bool { _, err := os.Lstat(filepath.Join(home, path)); return err == nil }
	for path, want := range map[string]bool{
		"lunafold-page-123": false, "lunafold-page-124": false,
		"lunafold-page-125/lunafold.html": true, // of a program that runs
		"lunafold-page-126/lunafold.html": false, "lunafold-page-126/notes.txt": true,
		"lunafold-page-notes/lunafold.html": true, "lunafold-page-/lunafold.html": true, "123/lunafold.html": true, "lunafold-page-127": true,
	} {
		if there(path) != want {
			t.Errorf("%s: there %v", path, !want)
		}
	}
}
