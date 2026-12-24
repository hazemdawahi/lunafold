package sync

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// What a cut write left goes, files and links, but no folder, nothing that a link names, and nothing in another folder.
func TestRemoveTemps(t *testing.T) {
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, p) }
	err := errors.Join(os.MkdirAll(at("shop/"+tmpPrefix+"dir"), 0o755), os.WriteFile(at("shop/.env"), nil, 0o600), os.WriteFile(at("other"), nil, 0o600),
		os.WriteFile(at("shop/"+tmpPrefix+"file"), nil, 0o600), os.WriteFile(at(tmpPrefix+"above"), nil, 0o600))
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
	for dir, want := range map[string][]string{"shop": {".env", tmpPrefix + "dir"}, "": {tmpPrefix + "above", "other", "shop"}} {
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
