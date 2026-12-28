package sync

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// openTestSpace opens an empty space folder, and gives the path of a folder of the caller's own beside it.
func openTestSpace(t *testing.T) (d *SpaceDir, own string) {
	t.Helper()
	top := t.TempDir()
	root, own := filepath.Join(top, "space"), filepath.Join(top, "own")
	for _, p := range []string{root, own} {
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	d, err := OpenSpaceDir(root, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d, own
}

func putFile(t *testing.T, p, text string) string {
	t.Helper()
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// data.md §5.4: a file comes in and goes out by a rename, after a last look, and replaces nothing that the look did not see.
func TestSpaceDirMoves(t *testing.T) {
	d, own := openTestSpace(t)
	if !d.Empty() {
		t.Error("a new folder is not empty")
	}
	in := func(from, rel string, check func(contract.DataStat) error) {
		t.Helper()
		if err := d.MoveIn(from, rel, check); err != nil {
			t.Fatal(err)
		}
	}
	in(putFile(t, filepath.Join(own, "a"), "one"), "x/y/a", nil)
	st, err := d.Stat("x/y/a")
	if err != nil || st.Size != 3 || st.Ino == 0 || st.Exec || d.Empty() {
		t.Fatalf("%+v, %v", st, err)
	}
	no := errors.New("no")
	if err := d.MoveIn(putFile(t, filepath.Join(own, "b"), "two"), "x/y/a", func(cur contract.DataStat) error {
		if cur != st {
			t.Errorf("the look saw %+v", cur)
		}
		return no
	}); !errors.Is(err, no) {
		t.Errorf("a look that said no: %v", err)
	}
	// A file that comes between the look and the rename stays.
	if err := d.MoveIn(filepath.Join(own, "b"), "x/new", func(contract.DataStat) error {
		putFile(t, filepath.Join(d.Root(), "x/new"), "by a program")
		return nil
	}); !errors.Is(err, os.ErrExist) {
		t.Errorf("over a file that came meanwhile: %v", err)
	}
	in(filepath.Join(own, "b"), "x/y/a", nil)
	if b, _ := os.ReadFile(filepath.Join(d.Root(), "x/y/a")); string(b) != "two" {
		t.Errorf("the file has %q", b)
	}
	err = d.LinkOut("x/y/a", filepath.Join(own, "link"))
	if runtime.GOOS == "windows" && errors.Is(err, syscall.ENOTSUP) {
		err = nil // a PC has one copy of a file (data.md §5.2)
	}
	if err != nil {
		t.Error(err)
	}
	if err := d.Rename("x/y/a", "x/y/c"); err != nil {
		t.Error(err)
	}
	if err := d.Rename("x/new", "x/y"); err == nil {
		t.Error("a rename replaced something")
	}
	if err := d.MoveOut("x/y/c", filepath.Join(own, "out"), nil); err != nil {
		t.Error(err)
	}
	if !d.RemoveDir("x/y") || d.RemoveDir("x") || d.Exists("x/y") || !d.Exists("x/new") {
		t.Error("only an empty folder goes")
	}
	if st, err := d.SetExec("x/new", true); err != nil || !st.Exec {
		t.Errorf("%+v, %v", st, err)
	}
	if err := d.Remove("x/new", nil); err != nil || d.Exists("x/new") {
		t.Error(err)
	}
	if err := d.SyncDirs(); err != nil {
		t.Error(err)
	}
}

// state.md §5.4: no component is followed, and nothing but a file is taken for one.
func TestSpaceDirFollowsNothing(t *testing.T) {
	d, own := openTestSpace(t)
	for name, target := range map[string]string{"dir": own, "file": putFile(t, filepath.Join(own, "secret"), "secret")} {
		if err := os.Symlink(target, filepath.Join(d.Root(), name)); err != nil {
			if runtime.GOOS == "windows" {
				t.Skip("this user may make no link: ", err) // TestWindowsSpaceDirThroughAJunction needs no right
			}
			t.Fatal(err)
		}
	}
	putFile(t, filepath.Join(d.Root(), "plain"), "x")
	fresh := putFile(t, filepath.Join(own, "fresh"), "x")
	want := func(what string, err error, codes ...contract.ErrorCode) {
		t.Helper()
		for _, c := range codes {
			if contract.IsCode(err, c) {
				return
			}
		}
		t.Errorf("%s: %v, want %v", what, err, codes)
	}
	// named has the link itself in the answer, and nothing when it is a file.
	named := func(what string, err error, link any) {
		t.Helper()
		var e *contract.Error
		if !errors.As(err, &e) || e.Code != contract.CodeParentNotDir || e.Details["blockingPath"] != link {
			t.Errorf("%s: %v, want %v in the way", what, err, link)
		}
	}
	_, err := d.Stat("dir/secret")
	named("a stat through a link", err, "dir")
	_, err = d.Stat("file")
	want("a stat of a link", err, contract.CodeConflict)
	_, _, err = d.Open("file")
	want("opening a link", err, contract.CodeParentNotDir)
	_, err = d.Missing("dir/a/b")
	named("a folder that is a link", err, "dir")
	_, err = d.Missing("plain/a")
	named("a folder that is a file", err, nil)
	want("moving in through a link", d.MoveIn(fresh, "dir/x", nil), contract.CodeParentNotDir)
	want("moving in over a link", d.MoveIn(fresh, "file", nil), contract.CodeConflict)
	want("moving out through a link", d.MoveOut("dir/secret", filepath.Join(own, "stolen"), nil), contract.CodeParentNotDir)
	for _, rel := range []string{"", "../own/secret", "/etc/passwd", "a//b", "."} {
		if err := d.MoveIn(fresh, rel, nil); err == nil {
			t.Errorf("a file went to %q", rel)
		}
	}
	if b, err := os.ReadFile(filepath.Join(own, "secret")); err != nil || string(b) != "secret" {
		t.Errorf("the file outside: %q, %v", b, err)
	}
	if top, err := d.Missing("new/a/b"); err != nil || top != "new" {
		t.Errorf("the highest missing folder is %q, %v", top, err)
	}
}

// state.md §5.3: the disk's own spelling, where it folds names; the two forms of an accent are one spelling.
func TestSpaceDirSpelling(t *testing.T) {
	d, _ := openTestSpace(t)
	if err := os.MkdirAll(filepath.Join(d.Root(), "Data/Übung"), 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(d.Root(), "Data/Übung/Ä.txt"), "")
	same := []string{"Data/Übung/Ä.txt", "Data/Übung/A\u0308.txt"}
	// A Mac's disk opens a folder by either form. Windows folds the case of a name and keeps its two forms apart, as Linux does:
	// the other one is a folder that is not there.
	other := "Data/U\u0308bung"
	if _, err := os.Lstat(filepath.Join(d.Root(), other)); err == nil {
		same = append(same, other+"/Ä.txt")
	} else if top, err := d.Missing(other + "/Ä.txt"); err != nil || top != other {
		t.Errorf("the highest missing folder is %q, %v", top, err)
	}
	if detectFold(d.Root()) {
		if got, err := d.Spelling("data/übung/ä.TXT"); err != nil || got != "Data/Übung/Ä.txt" {
			t.Errorf("spelled %+q, %v", got, err)
		}
	}
	for _, p := range same {
		if got, err := d.Spelling(p); err != nil || got != p {
			t.Errorf("%+q is spelled %+q, %v", p, got, err)
		}
	}
}
