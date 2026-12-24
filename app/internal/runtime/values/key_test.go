package values

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// values.md §3.1: a machine makes its key once, in a file for its own eyes, and opens with it what others sealed for the
// public half that `runner seal-key` prints.
func TestAMachineMakesItsKeyOnce(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "values")
	if public, err := PublicKey(dir); !errors.Is(err, ErrNoKey) || public != "" {
		t.Fatalf("no key yet: %q %v", public, err)
	}
	private, public, err := openKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if again, pub, err := openKey(dir); err != nil || again != private || pub != public {
			t.Fatalf("the next start has another key: %v", err)
		}
	}
	if printed, err := PublicKey(dir); err != nil || printed != public {
		t.Fatalf("printed %q %v", printed, err)
	}
	c := contract.EnvSealContext("dep_a", "dev_b", contract.ValuesFileRef{Name: ".env"}, 1)
	sealed, err := contract.Seal(public, c, []byte("A=1"))
	if err != nil {
		t.Fatal(err)
	}
	if text, err := contract.OpenSealed(private, c, sealed); err != nil || string(text) != "A=1" {
		t.Fatalf("opened %q %v", text, err)
	}
	for path, mode := range map[string]os.FileMode{dir: 0o700 | os.ModeDir, filepath.Join(dir, keyFile): 0o600} {
		if st, err := os.Stat(path); err != nil || st.Mode() != mode && runtime.GOOS != "windows" {
			t.Errorf("%s: %v %v", path, st.Mode(), err)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Errorf("left beside the key: %v %v", files, err)
	}
}

// D-538: a file that holds no key gets a new one. One that cannot be read may still hold the key, so it stays, and the
// machine has no key for this run.
func TestADamagedKeyIsReplacedAndAnUnreadableOneIsNot(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, keyFile)
	private, public, err := openKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"nothing": "", "half a key": private[:20], "the public half": public, "another text": "key\n"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := PublicKey(dir); !errors.Is(err, ErrNoKey) {
			t.Errorf("%s: %v", name, err)
		}
		if next, pub, err := openKey(dir); err != nil || next == private || pub == public {
			t.Errorf("%s: no new key: %v", name, err)
		}
	}
	if err := os.WriteFile(file, []byte(private+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if again, _, err := openKey(dir); err != nil || again != private {
		t.Errorf("a line end after the key: %v", err)
	}

	if os.Getuid() != 0 && runtime.GOOS != "windows" { // root reads it all the same, and a mode keeps nobody out there
		if err := os.Chmod(file, 0); err != nil {
			t.Fatal(err)
		}
		if p, pub, err := openKey(dir); err == nil || errors.Is(err, ErrNoKey) || p+pub != "" {
			t.Errorf("a key that cannot be read: %q %v", pub, err)
		}
		if err := os.Chmod(file, 0o600); err != nil {
			t.Fatal(err)
		}
		if again, _, err := openKey(dir); err != nil || again != private {
			t.Errorf("readable again, and another key: %v", err)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, pub, err := openKey(dir); err == nil || errors.Is(err, ErrNoKey) || pub != "" {
		t.Errorf("a folder in the key's place: %q %v", pub, err)
	}
}
