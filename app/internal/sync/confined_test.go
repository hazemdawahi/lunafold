package sync

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a cut write left goes, files and links, but no folder, nothing that a link names, nothing in another folder, and no file that
// a swap put aside: it can hold what a person saved in that moment.
func TestRemoveTemps(t *testing.T) {
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, p) }
	aside := asideName(noMark, noMark, ".env")
	err := errors.Join(os.MkdirAll(at("shop/"+tmpPrefix+"dir"), 0o755), os.WriteFile(at("shop/.env"), nil, 0o600), os.WriteFile(at("other"), nil, 0o600),
		os.WriteFile(at("shop/"+tmpPrefix+"file"), nil, 0o600), os.WriteFile(at(tmpPrefix+"above"), nil, 0o600), os.WriteFile(at("shop/"+aside), nil, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	makeSymlink(t, "../other", at("shop/"+tmpPrefix+"link"))
	d, err := OpenConfinedDir(root, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.RemoveTemps("shop"); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string][]string{"shop": {".env", tmpPrefix + "dir", aside}, "": {tmpPrefix + "above", "other", "shop"}} {
		var got []string
		entries, err := os.ReadDir(at(dir))
		for _, e := range entries {
			got = append(got, e.Name())
		}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%q holds %q %v, want %q", dir, got, err, want)
		}
	}
	if err := d.RemoveTemps("gone"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a folder that is gone: %v", err)
	}
}

// A look makes no folder, and works in one that is there.
func TestFindConfinedDir(t *testing.T) {
	top := filepath.Join(t.TempDir(), "agent")
	dir := filepath.Join(top, "sessions")
	if _, err := FindConfinedDir(dir, true, nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a folder that is not there: %v", err)
	}
	if _, err := os.Lstat(top); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a look made a folder: %v", err)
	}
	for _, open := range []func(string, bool, *contract.FileOwner) (*ConfinedDir, error){OpenConfinedDir, FindConfinedDir} {
		d, err := open(dir, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.WriteFile("a.json", nil, false); err != nil {
			t.Error(err)
		}
		d.Close()
	}
}

// A file that is written over what was read takes no other file's place: one that changed, came or went meanwhile stays.
func TestWriteFileOver(t *testing.T) {
	root := t.TempDir()
	d, err := OpenConfinedDir(root, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	at := filepath.Join(root, "a.json")
	write := func(text string, was os.FileInfo) bool {
		t.Helper()
		ok, err := d.WriteFileOver("a.json", []byte(text), false, was)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	stat := func() os.FileInfo {
		t.Helper()
		info, err := d.Lstat("a.json")
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	if !write("one", nil) {
		t.Error("a new file was not written")
	}
	if write("two", nil) {
		t.Error("it took the place of a file that nobody read")
	}
	read := stat()
	if err := os.WriteFile(at, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if write("two", read) {
		t.Error("it took the place of a file that changed since it was read")
	}
	if data, err := os.ReadFile(at); err != nil || string(data) != "mine" {
		t.Errorf("the file has %q %v", data, err)
	}
	if read = stat(); !write("two", read) {
		t.Error("a file as it was read was not replaced")
	}
	read = stat()
	if err := os.Remove(at); err != nil {
		t.Fatal(err)
	}
	if write("three", read) {
		t.Error("a file that was deleted meanwhile came back")
	}
	if left, err := os.ReadDir(root); err != nil || len(left) != 0 {
		t.Errorf("%v %v is left", left, err)
	}
}
