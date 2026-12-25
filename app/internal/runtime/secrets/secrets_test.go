package secrets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

type fakeBackend struct {
	items map[string]string
	err   error
}

func (f *fakeBackend) Get(s, u string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	v, ok := f.items[s+"/"+u]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}
func (f *fakeBackend) Set(s, u, p string) error { f.items[s+"/"+u] = p; return f.err }
func (f *fakeBackend) Delete(s, u string) error {
	if _, ok := f.items[s+"/"+u]; !ok {
		return keyring.ErrNotFound
	}
	delete(f.items, s+"/"+u)
	return nil
}

const fakeToken = "lfd_FAKE-test-token-not-real"

func TestKeychainOnlyDeviceToken(t *testing.T) {
	ctx := context.Background()
	b := &fakeBackend{items: map[string]string{}}
	k := NewKeychainWith(b)
	if _, err := k.Get(ctx, contract.KeychainDeviceToken); !errors.Is(err, contract.ErrSecretNotFound) {
		t.Fatalf("get missing: %v", err)
	}
	if err := k.Set(ctx, "admin-token", "lfa_x"); !errors.Is(err, ErrAccount) {
		t.Fatalf("other account: %v", err)
	}
	if err := k.Set(ctx, contract.KeychainDeviceToken, "not-a-token"); err == nil {
		t.Fatal("bad token accepted")
	}
	if err := k.Set(ctx, contract.KeychainDeviceToken, fakeToken); err != nil {
		t.Fatal(err)
	}
	if b.items["lunafold/device-token"] != fakeToken {
		t.Fatalf("stored under %v", b.items)
	}
	if v, err := k.Get(ctx, contract.KeychainDeviceToken); err != nil || v != fakeToken {
		t.Fatalf("get: %v", err)
	}
	if err := k.Delete(ctx, contract.KeychainDeviceToken); err != nil {
		t.Fatal(err)
	}
	if err := k.Delete(ctx, contract.KeychainDeviceToken); err != nil {
		t.Fatalf("delete missing must be a no-op: %v", err)
	}
	b.err = errors.New("locked")
	if _, err := k.Get(ctx, contract.KeychainDeviceToken); err == nil || errors.Is(err, contract.ErrSecretNotFound) {
		t.Fatalf("backend failure: %v", err)
	}
}

// config.md §2: over SSH into a PC, Credential Manager has nothing for the user, and Lunafold says so.
func TestNoCredentialsOverSSH(t *testing.T) {
	ctx := context.Background()
	k := NewKeychainWith(&fakeBackend{items: map[string]string{}, err: syscall.Errno(1312)})
	if _, err := k.Get(ctx, contract.KeychainDeviceToken); !errors.Is(err, ErrNoCredentials) {
		t.Fatalf("get: %v", err)
	}
	if err := k.Set(ctx, contract.KeychainDeviceToken, fakeToken); !errors.Is(err, ErrNoCredentials) {
		t.Fatalf("set: %v", err)
	}
}

// The keys that the owner gave for his agents lie beside the token, each in an item of its own.
func TestKeysOfAgents(t *testing.T) {
	ctx := context.Background()
	b := &fakeBackend{items: map[string]string{}}
	dir := filepath.Join(t.TempDir(), "keys")
	for _, s := range []contract.SecretStore{NewKeychainWith(b), FileStore{Dir: dir}} {
		gemini, other := contract.AgentKeyAccount("gemini", "GEMINI_API_KEY"), contract.AgentKeyAccount("opencode", "OPENAI_API_KEY")
		for a, v := range map[contract.KeychainAccount]string{gemini: "FAKE-one", other: "FAKE-two"} {
			if err := s.Set(ctx, a, v); err != nil {
				t.Fatal(err)
			}
		}
		if v, err := s.Get(ctx, gemini); err != nil || v != "FAKE-one" {
			t.Fatalf("%T: %q %v", s, v, err)
		}
		if err := s.Delete(ctx, gemini); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctx, gemini); !errors.Is(err, contract.ErrSecretNotFound) {
			t.Fatalf("%T after the delete: %v", s, err)
		}
		if v, err := s.Get(ctx, other); err != nil || v != "FAKE-two" {
			t.Fatalf("%T: the other key: %q %v", s, v, err)
		}
		for _, bad := range []contract.KeychainAccount{contract.AgentKeyAccount("../x", "KEY"), contract.AgentKeyAccount("gemini", "../../x"), contract.AgentKeyAccount("gemini", "key"), "agent-key-gemini"} {
			if err := s.Set(ctx, bad, "FAKE-three"); !errors.Is(err, ErrAccount) {
				t.Fatalf("%T %q: %v", s, bad, err)
			}
		}
		for _, bad := range []string{"", "two\nlines"} {
			if err := s.Set(ctx, gemini, bad); err == nil {
				t.Fatalf("%T took %q", s, bad)
			}
		}
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	if st, err := files[0].Info(); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", st, err)
	}
}

func TestFileStoreModes(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	s := FileStore{Dir: dir}
	if _, err := s.Get(ctx, contract.KeychainDeviceToken); !errors.Is(err, contract.ErrSecretNotFound) {
		t.Fatal(err)
	}
	if err := s.Set(ctx, contract.KeychainDeviceToken, fakeToken); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(filepath.Join(dir, "device-token"))
	dst, _ := os.Stat(dir)
	if runtime.GOOS != "windows" && (st.Mode().Perm() != 0o600 || dst.Mode().Perm() != 0o700) {
		t.Fatalf("modes %v %v", st.Mode().Perm(), dst.Mode().Perm())
	}
	if v, err := s.Get(ctx, contract.KeychainDeviceToken); err != nil || v != fakeToken {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, contract.KeychainDeviceToken); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, contract.KeychainDeviceToken); err != nil {
		t.Fatal(err)
	}
}
