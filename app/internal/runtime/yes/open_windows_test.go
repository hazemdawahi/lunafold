package yes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// A program of the same name that stands earlier on the PATH, or a variable that names another folder, gets no page.
func TestTheOpenerIsThatOfWindows(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rundll32.exe"), []byte("not the one"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SystemRoot", dir)
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	got, err := openerOf("windows", "x")
	if err != nil || !strings.EqualFold(got[0], filepath.Join(system, "rundll32.exe")) {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := os.Stat(got[0]); err != nil {
		t.Fatal(err)
	}
}
