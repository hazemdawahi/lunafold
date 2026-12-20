package secrets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const privateToken = "lfd_0123456789abcdef"

// On a Linux laptop the device token is a file only the owner may read (D-189): written 0600 in a
// 0700 folder and read back; refused, as leaked, when the file or its folder opens for others or
// is a link. A missing file is "not found", as a missing Keychain item is.
func TestPrivateFileStore(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "secrets")
	s := FileStore{Dir: dir, Private: true}
	if _, err := s.Get(ctx, contract.KeychainDeviceToken); !errors.Is(err, contract.ErrSecretNotFound) {
		t.Fatalf("no file: %v", err)
	}
	if err := s.Set(ctx, contract.KeychainDeviceToken, privateToken); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, string(contract.KeychainDeviceToken))
	if v, err := s.Get(ctx, contract.KeychainDeviceToken); err != nil || v != privateToken {
		t.Fatalf("read back: %v", err)
	}
	leaked := func(what string) {
		t.Helper()
		v, err := s.Get(ctx, contract.KeychainDeviceToken)
		var exp *ExposedError
		if !errors.As(err, &exp) || v != "" || !strings.Contains(err.Error(), "Revoke this device") {
			t.Fatalf("%s: read %q, %v", what, v, err)
		}
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	leaked("a file others can read")
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	leaked("a folder others can open")
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(other, []byte(privateToken), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, file); err != nil {
		t.Fatal(err)
	}
	leaked("a link")
	if v, err := (FileStore{Dir: dir}).Get(ctx, contract.KeychainDeviceToken); err != nil || v != privateToken {
		t.Fatalf("the machine's store keeps reading as before: %q %v", v, err)
	}
}

// Linux keeps the token in ~/.lunafold/secrets, never in a keyring that may prompt or start a bus;
// macOS keeps the Keychain.
func TestDefaultStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	s := Default(dir)
	if runtime.GOOS == "darwin" {
		if _, ok := s.(*Keychain); !ok {
			t.Fatalf("macOS store %T", s)
		}
		return
	}
	if f, ok := s.(FileStore); !ok || f.Dir != dir || !f.Private {
		t.Fatalf("Linux store %#v", s)
	}
	if Where(s) != filepath.Join(dir, "device-token") {
		t.Fatalf("Where %q", Where(s))
	}
}
