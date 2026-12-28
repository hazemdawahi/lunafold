package inuse

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// One question for one file (data.md §5.7): a program that does not let others delete it has it, and one that does is not seen.
func TestWindowsLook(t *testing.T) {
	dir := t.TempDir()
	at := filepath.Join(dir, "m.pt")
	if err := os.WriteFile(at, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	look := func(p string) ([]contract.DataOpen, error) { return Look(-1, -1)(t.Context(), p) }
	hold := func(access, share uint32) func() {
		name, err := windows.UTF16PtrFromString(at)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return func() { windows.CloseHandle(h) }
	}
	const readWrite = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	for name, c := range map[string]struct {
		access, share uint32
		seen          bool
	}{
		"reads":               {windows.GENERIC_READ, readWrite, true},
		"writes":              {windows.GENERIC_WRITE, readWrite, true},
		"has it alone":        {windows.GENERIC_READ, 0, true},
		"lets others take it": {windows.GENERIC_READ | windows.GENERIC_WRITE, readWrite | windows.FILE_SHARE_DELETE, false},
	} {
		letGo := hold(c.access, c.share)
		open, err := look(at)
		letGo()
		if err != nil || (len(open) == 1) != c.seen || c.seen && (open[0].Path != at || open[0].Folder) {
			t.Errorf("a program that %s: %+v, %v", name, open, err)
		}
		if open, err := look(at); err != nil || len(open) != 0 {
			t.Errorf("after a program that %s: %+v, %v", name, open, err)
		}
	}
	if open, err := look(filepath.Join(dir, "none", "x")); err != nil || len(open) != 0 {
		t.Errorf("a file that is not there: %+v, %v", open, err)
	}
	if open, err := look(dir); !contract.IsCode(err, contract.CodeNotSupported) || open != nil {
		t.Errorf("a folder: %+v, %v", open, err)
	}
	if b, err := os.ReadFile(at); err != nil || string(b) != "x" {
		t.Errorf("the file has %q, %v", b, err)
	}
	// The question leaves nothing open.
	if err := os.Remove(at); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
}
