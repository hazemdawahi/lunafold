package secrets

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// testService is the real store under a service name of the test's own: never the credential of the
// person who runs the tests.
type testService struct{ name string }

func (s testService) Get(_, user string) (string, error) { return goKeyring{}.Get(s.name, user) }
func (s testService) Set(_, user, password string) error {
	return goKeyring{}.Set(s.name, user, password)
}
func (s testService) Delete(_, user string) error { return goKeyring{}.Delete(s.name, user) }

// credential is the start of CREDENTIALW (wincred.h).
type credential struct {
	Flags, Type         uint32
	TargetName, Comment *uint16
	LastWritten         windows.Filetime
	BlobSize            uint32
	Blob                *byte
	Persist             uint32
}

// config.md §2 (D-427): the token is a generic credential of this user, kept on this PC only
// (CRED_PERSIST_LOCAL_MACHINE), and comes back as it was stored.
func TestCredentialManager(t *testing.T) {
	ctx := context.Background()
	service := "lunafold-test-" + contract.NewULID(time.Now())
	k := NewKeychainWith(testService{service})
	t.Cleanup(func() { _ = k.Delete(ctx, contract.KeychainDeviceToken) })
	if _, err := k.Get(ctx, contract.KeychainDeviceToken); !errors.Is(err, contract.ErrSecretNotFound) {
		t.Fatalf("before it is stored: %v", err)
	}
	for _, token := range []string{fakeToken, "lfd_" + strings.Repeat("x", 200)} { // the second replaces the first
		if err := k.Set(ctx, contract.KeychainDeviceToken, token); err != nil {
			t.Fatal(err)
		}
		if v, err := k.Get(ctx, contract.KeychainDeviceToken); err != nil || v != token {
			t.Fatalf("read back %d bytes of %d: %v", len(v), len(token), err)
		}
	}

	advapi := windows.NewLazySystemDLL("advapi32.dll")
	name, err := windows.UTF16PtrFromString(service + ":device-token")
	if err != nil {
		t.Fatal(err)
	}
	var c *credential
	const generic, localMachine = 1, 2
	if ok, _, err := advapi.NewProc("CredReadW").Call(uintptr(unsafe.Pointer(name)), generic, 0, uintptr(unsafe.Pointer(&c))); ok == 0 {
		t.Fatalf("no generic credential %s:device-token: %v", service, err)
	}
	defer advapi.NewProc("CredFree").Call(uintptr(unsafe.Pointer(c)))
	if c.Persist != localMachine {
		t.Fatalf("persistence %d, want %d (this PC only)", c.Persist, localMachine)
	}

	if err := k.Delete(ctx, contract.KeychainDeviceToken); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Get(ctx, contract.KeychainDeviceToken); !errors.Is(err, contract.ErrSecretNotFound) {
		t.Fatalf("after the delete: %v", err)
	}
}
