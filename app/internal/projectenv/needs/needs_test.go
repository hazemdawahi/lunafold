//go:build !windows

package needs

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

func TestNoPasswordIsPrinted(t *testing.T) {
	s := Service{Kind: Postgres, Password: "magical"}
	j, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{fmt.Sprint(s), fmt.Sprintf("%+v", s), fmt.Sprintf("%#v", s), string(j)} {
		if strings.Contains(text, "magical") {
			t.Fatalf("the password is in %s", text)
		}
	}
}

func TestReadFileStaysInTheProject(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(t.TempDir(), "secret")
	for _, err := range []error{
		os.WriteFile(out, []byte("x"), 0o600),
		os.WriteFile(filepath.Join(dir, "a"), []byte("in"), 0o600),
		os.Symlink(out, filepath.Join(dir, "link")),
		syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600),
		os.WriteFile(filepath.Join(dir, "big"), make([]byte, machine.ProjectFileReadMaxBytes+1), 0o600),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if b, err := ReadFile(root, "a"); err != nil || string(b) != "in" {
		t.Fatalf("a: %q %v", b, err)
	}
	for _, name := range []string{"pipe", "big"} {
		if _, err := ReadFile(root, name); !errors.Is(err, ErrNotRead) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := ReadFile(root, "link"); err == nil {
		t.Fatal("a link led out of the project")
	}
}
