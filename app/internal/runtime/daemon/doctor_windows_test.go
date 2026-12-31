package daemon

import (
	"context"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

func TestDoctorNamesCredentialManager(t *testing.T) {
	store := fakes.NewSecrets()
	check := func() contract.DoctorCheck {
		t.Helper()
		in := DoctorInput{Secrets: store, Adapter: fakes.NewAdapter(), Probes: DoctorProbes{Command: func(context.Context, string, ...string) (string, error) { return "v22.22.0", nil }}}
		return checksByID(Doctor(context.Background(), in))["keychain"]
	}
	if c := check(); c.OK || c.Message != "the key of this computer is not in Windows Credential Manager any more" || c.Fix == nil || *c.Fix != contract.SetupCommand("") {
		t.Fatalf("no token: %+v", c)
	}
	if err := store.Set(context.Background(), contract.KeychainDeviceToken, "lfd_FAKE-doctor-token"); err != nil {
		t.Fatal(err)
	}
	if c := check(); !c.OK || c.Message != "the key of this computer is in Windows Credential Manager" {
		t.Fatalf("a token: %+v", c)
	}
}
