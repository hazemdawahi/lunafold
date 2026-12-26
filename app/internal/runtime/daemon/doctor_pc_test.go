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

// One line and one fix for each thing that only a PC can have wrong, and nothing for what is right.
func TestDoctorOnAPC(t *testing.T) {
	unsafe := func(path, rule string) contract.Warning {
		return contract.Warning{Code: contract.WarnUnsafePath, Details: map[string]any{"path": path, "rule": rule}}
	}
	names := refusedNames([]contract.Warning{unsafe("src/aux.c", "windows_reserved"), unsafe("a.txt", "disk_full"), unsafe("a:b.txt", "windows_char"),
		{Code: contract.WarnGitLocked, Details: map[string]any{"path": "web/.git"}}})
	in := DoctorInput{Secrets: fakes.NewSecrets(), PC: &PCFacts{NoGit: true, NoTask: true, Names: names, Scripts: []string{"web/run.sh"}}}
	got := checksByID(Doctor(context.Background(), in))
	for id, want := range map[string]string{"git": "Git for Windows", "startup": "scheduled task is missing", "names": "src/aux.c (and 1 more) cannot be on this PC", "line_ends": "web/run.sh has Windows line ends"} {
		if c := got[id]; c.OK || c.Severity != "warn" || c.Fix == nil || *c.Fix == "" || !strings.Contains(c.Message, want) || strings.Contains(c.Message+*c.Fix, "\n") {
			t.Errorf("%s: %+v", id, c)
		}
	}
	for _, pc := range []*PCFacts{nil, {}} {
		in.PC = pc
		got := checksByID(Doctor(context.Background(), in))
		for _, id := range []string{"git", "startup", "names", "line_ends"} {
			if c, there := got[id]; there {
				t.Errorf("%+v: %+v", pc, c)
			}
		}
	}
}
