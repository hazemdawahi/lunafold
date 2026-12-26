package firstlook

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestWindowsFolderIsYours(t *testing.T) {
	dir := t.TempDir()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !usable(dir) || !ownedBy(dir, info, 0) {
		t.Errorf("your own folder: usable %v, yours %v", usable(dir), ownedBy(dir, info, 0))
	}
	windows := os.Getenv("SystemRoot")
	if info, err = os.Stat(windows); err != nil {
		t.Fatal(err)
	}
	if ownedBy(windows, info, 0) {
		t.Errorf("%s counts as yours", windows)
	}
	if usable(filepath.Join(dir, "gone")) || ownedBy(filepath.Join(dir, "gone"), nil, 0) {
		t.Error("a folder that is not there counts")
	}
	if a, b := disk(dir, nil), disk(filepath.Dir(dir), nil); a == 0 || a != b {
		t.Errorf("one disk has two numbers: %d and %d", a, b)
	}
}

// A folder is found in any letters, and answered as the disk spells it.
func TestWindowsLook(t *testing.T) {
	home := real(t.TempDir())
	project := filepath.Join(home, "Dev", "app")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	typed := "c" + home[1:] + `\dEV`
	if home[0] != 'C' {
		t.Skip("the temporary folder is on another drive")
	}
	l, err := Look(t.Context(), Options{Cwd: project, Folder: typed, Home: home, Goos: "windows", Environ: os.Environ(), Disk: func(string) bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, "Dev")
	if len(l.Folders) != 1 || l.Folders[0].Path != want || l.Folders[0].Why != contract.FolderNamed || l.Folders[0].Projects != 1 {
		t.Errorf("%+v, refused %+v, want %s with one project", l.Folders, l.Refused, want)
	}
}

func TestWindowsHeadFollowsNoLink(t *testing.T) {
	dir := t.TempDir()
	file, link := filepath.Join(dir, "file"), filepath.Join(dir, "link")
	if err := os.WriteFile(file, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := string(head(file, 3)); got != "tex" {
		t.Errorf("head is %q", got)
	}
	if err := os.Symlink(file, link); err != nil {
		t.Skip("this user may make no links")
	}
	if got := head(link, 3); got != nil {
		t.Errorf("a link gives %q", got)
	}
}
