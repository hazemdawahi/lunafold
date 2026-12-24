package daemon

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
)

// What only a Windows PC makes doctor say.

// D-429: a PC that gets no notices of sleep claims no sleep_events, and doctor says why.
func TestDoctorSaysThatWindowsGivesNoNotices(t *testing.T) {
	for _, fault := range []string{"", "Windows gives no notice before this PC sleeps: test"} {
		e := newEnv(t)
		e.opts.TestHooks = false
		e.opts.StartPower = func(*power.Hub, time.Duration, *slog.Logger) (power.Source, error) {
			if fault == "" {
				return power.Source{Name: "windows", Announces: true, Budget: time.Second}, nil
			}
			return power.Source{Name: "none", Fault: fault}, errors.New("test")
		}
		c, _ := e.start(t)
		if got := slices.Contains(e.router.Hellos()[0].Capabilities, contract.CapabilitySleepEvents); got != (fault == "") {
			t.Fatalf("fault %q: sleep_events %v", fault, got)
		}
		checks, err := c.Doctor(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if p, there := checksByID(checks)["power"]; there != (fault != "") || there && (p.OK || p.Severity != "error" || p.Message != fault || p.Fix == nil) {
			t.Fatalf("fault %q: power check %+v", fault, p)
		}
	}
}

// overSSH is Credential Manager for a sign-in over the network.
type overSSH struct{ contract.SecretStore }

func (overSSH) Get(context.Context, contract.KeychainAccount) (string, error) {
	return "", secrets.ErrNoCredentials
}

// config.md §2: over SSH doctor cannot see the token; that is no missing token.
func TestDoctorOverSSH(t *testing.T) {
	in := DoctorInput{Secrets: overSSH{}, Adapter: fakes.NewAdapter(), Probes: DoctorProbes{Command: func(context.Context, string, ...string) (string, error) { return "v22.22.0", nil }}}
	if c := checksByID(Doctor(context.Background(), in))["keychain"]; c.OK || c.Severity != "warn" || c.Fix != nil || !strings.Contains(c.Message, "SSH") {
		t.Fatalf("%+v", c)
	}
}
