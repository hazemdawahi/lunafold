package sync

import (
	"os"
	"path/filepath"
	"testing"
)

// takeLock: on Windows the open file is what is seen.
func takeLock(*os.File, int64, int64) error { return nil }

func TestOpenElsewhere(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	is := func() bool {
		t.Helper()
		open, err := openElsewhere(p)
		if err != nil {
			t.Fatal(err)
		}
		return open
	}
	if is() {
		t.Fatal("open in no program")
	}
	letGo := holdsLock(t, p, 0, 0)
	if !is() {
		t.Fatal("the program that has it open is not seen")
	}
	letGo()
	if is() {
		t.Fatal("still open after the program was killed")
	}
}
