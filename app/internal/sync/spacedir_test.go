//go:build darwin || linux

package sync

import (
	"errors"
	"os"
	"path/filepath"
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

func put(t *testing.T, p, text string) string {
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
	in(put(t, filepath.Join(own, "a"), "one"), "x/y/a", nil)
	st, err := d.Stat("x/y/a")
	if err != nil || st.Size != 3 || st.Ino == 0 || st.Exec || d.Empty() {
		t.Fatalf("%+v, %v", st, err)
	}
	no := errors.New("no")
	if err := d.MoveIn(put(t, filepath.Join(own, "b"), "two"), "x/y/a", func(cur contract.DataStat) error {
		if cur != st {
			t.Errorf("the look saw %+v", cur)
		}
		return no
	}); !errors.Is(err, no) {
		t.Errorf("a look that said no: %v", err)
	}
	// A file that comes between the look and the rename stays.
	if err := d.MoveIn(filepath.Join(own, "b"), "x/new", func(contract.DataStat) error {
		put(t, filepath.Join(d.Root(), "x/new"), "by a program")
		return nil
	}); !errors.Is(err, os.ErrExist) {
		t.Errorf("over a file that came meanwhile: %v", err)
	}
	in(filepath.Join(own, "b"), "x/y/a", nil)
	if b, _ := os.ReadFile(filepath.Join(d.Root(), "x/y/a")); string(b) != "two" {
		t.Errorf("the file has %q", b)
	}
	if err := d.LinkOut("x/y/a", filepath.Join(own, "link")); err != nil {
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
	for name, target := range map[string]string{"dir": own, "file": put(t, filepath.Join(own, "secret"), "secret")} {
		if err := os.Symlink(target, filepath.Join(d.Root(), name)); err != nil {
			t.Fatal(err)
		}
	}
	put(t, filepath.Join(d.Root(), "plain"), "x")
	fresh := put(t, filepath.Join(own, "fresh"), "x")
	want := func(what string, err error, codes ...contract.ErrorCode) {
		t.Helper()
		for _, c := range codes {
			if contract.IsCode(err, c) {
				return
			}
		}
		t.Errorf("%s: %v, want %v", what, err, codes)
	}
	_, err := d.Stat("dir/secret")
	want("a stat through a link", err, contract.CodeParentNotDir)
	_, err = d.Stat("file")
	want("a stat of a link", err, contract.CodeConflict)
	_, _, err = d.Open("file")
	want("opening a link", err, contract.CodeParentNotDir)
	_, err = d.Missing("dir/a/b")
	want("a folder that is a link", err, contract.CodeParentNotDir)
	_, err = d.Missing("plain/a")
	want("a folder that is a file", err, contract.CodeParentNotDir)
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
	put(t, filepath.Join(d.Root(), "Data/Übung/A.txt"), "")
	same := []string{"Data/Übung/A.txt"}
	if detectFold(d.Root()) {
		same = append(same, "Data/U\u0308bung/A.txt")
		if got, err := d.Spelling("data/übung/a.TXT"); err != nil || got != "Data/Übung/A.txt" {
			t.Errorf("spelled %q, %v", got, err)
		}
	}
	for _, p := range same {
		if got, err := d.Spelling(p); err != nil || got != p {
			t.Errorf("%q is spelled %q, %v", p, got, err)
		}
	}
}
