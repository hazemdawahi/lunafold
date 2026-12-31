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
	if runtime.GOOS == "windows" {
		t.Skip("the token is in Credential Manager, never in a file")
	}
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
	leaked := func(what, way string) {
		t.Helper()
		v, err := s.Get(ctx, contract.KeychainDeviceToken)
		var exp *ExposedError
		if !errors.As(err, &exp) || v != "" || !strings.Contains(err.Error(), way) {
			t.Fatalf("%s: read %q, %v", what, v, err)
		}
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	const again = "Type: npx lunafold. It makes the file private again."
	leaked("a file others can read", again)
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	key := contract.AgentKeyAccount("opencode", "OPENAI_API_KEY")
	if err := errors.Join(s.Set(ctx, key, "sk-fake"), os.Chmod(filepath.Join(dir, string(key)), 0o644)); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Get(ctx, key); err == nil || v != "" || !strings.HasSuffix(err.Error(), "then give Lunafold a new one with lunafold agent key") {
		t.Fatalf("an agent's key that others can read: %q, %v", v, err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	leaked("a folder others can open", again)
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
	leaked("a link", "Delete it, then type: "+contract.SetupCommand(""))
	if v, err := (FileStore{Dir: dir}).Get(ctx, contract.KeychainDeviceToken); err != nil || v != privateToken {
		t.Fatalf("the machine's store keeps reading as before: %q %v", v, err)
	}
}

// Linux keeps the token in ~/.lunafold/secrets, never in a keyring that may prompt or start a bus;
// macOS keeps the Keychain, and Windows its Credential Manager.
func TestDefaultStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	s := Default(dir)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		if _, ok := s.(*Keychain); !ok {
			t.Fatalf("%s store %T", runtime.GOOS, s)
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
