package ownfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// D-433: a file that another program holds for a moment is replaced once it is free. One that stays held gives an error
// after windowsReplaceWaitMs, and is whole.
func TestReplaceWaitsForAFileThatIsHeld(t *testing.T) {
	const most = contract.WindowsReplaceWaitMs * time.Millisecond
	for name, held := range map[string]time.Duration{"for a second": time.Second, "for good": time.Hour} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			from, to := filepath.Join(dir, "new"), filepath.Join(dir, "settings.json")
			for p, text := range map[string]string{from: "new", to: "old"} {
				if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			editor, err := os.Open(to) // lets others read and write, and not put another file in its place
			if err != nil {
				t.Fatal(err)
			}
			defer editor.Close()
			defer time.AfterFunc(held, func() { _ = editor.Close() }).Stop()
			began := time.Now()
			err = Replace(from, to)
			took, want := time.Since(began), "new"
			if held > most {
				want = "old"
				if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) || took < most/2 || took > most+time.Second {
					t.Fatalf("%v after %s", err, took)
				}
			} else if err != nil || took < held/2 {
				t.Fatalf("%v after %s", err, took)
			}
			if got, err := Read(to); err != nil || string(got) != want {
				t.Fatalf("the file has %q %v, want %q", got, err, want)
			}
		})
	}
}

// Lunafold's own reader is in nobody's way, and what is no other program's doing is not waited for.
func TestReplaceAtOnce(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "settings.json")
	for p, text := range map[string]string{from: "new", to: "old"} {
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reader, err := Open(to, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := Replace(from, to); err != nil {
		t.Fatalf("while Lunafold reads it: %v", err)
	}
	began := time.Now()
	if err := Replace(from, to); !errors.Is(err, os.ErrNotExist) || time.Since(began) > time.Second {
		t.Fatalf("a file that is not there: %v after %s", err, time.Since(began))
	}
}
