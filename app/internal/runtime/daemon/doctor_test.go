package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
)

func checksByID(cs []contract.DoctorCheck) map[string]contract.DoctorCheck {
	out := map[string]contract.DoctorCheck{}
	for _, c := range cs {
		out[c.ID] = c
	}
	return out
}

func TestDoctorReportsEveryProblem(t *testing.T) {
	ad := fakes.NewAdapter()
	old, adapter := "2.1.100 (Claude Code)", "0.117.0"
	ad.Auth = contract.AgentAuthStatus{Agent: "claude", OK: false, CLIVersion: &old, AdapterVersion: &adapter}
	ad.Installer.(*fakes.HookInstaller).CheckValue = []contract.DoctorCheck{{ID: "hooks.installed", OK: false, Severity: "error", Message: "hooks missing"}}
	in := DoctorInput{ConfigErr: errors.New("bad routerUrl"), ConfigWarn: []string{"unknown override x"}, Secrets: fakes.NewSecrets(),
		Adapter: ad, Probes: DoctorProbes{Command: func(context.Context, string, ...string) (string, error) { return "v20.11.0", nil }},
		RouterErr: errors.New("router unreachable")}
	got := checksByID(Doctor(context.Background(), in))
	for id, sev := range map[string]string{"config": "error", "config.overrides": "warn", "keychain": "error", "hooks.installed": "error",
		"claude": "error", "adapter": "warn", "agent_auth": "warn", "node": "error", "daemon": "error", "router": "error"} {
		c, ok := got[id]
		if !ok || c.OK || c.Severity != sev {
			t.Errorf("%s: %+v (want failing %s)", id, c, sev)
		}
	}
	if got["keychain"].Fix == nil || *got["keychain"].Fix != "lunafold keychain set device-token" {
		t.Errorf("keychain fix %+v", got["keychain"])
	}
	// Setup installs the pinned adapter (D-111): its adapter step alone is the fix.
	if f := got["adapter"].Fix; f == nil || *f != "run lunafold setup --adapter: it installs only @agentclientprotocol/claude-agent-acp@"+contract.ClaudeAgentAcpVersion+" with npm, without the rest of setup" {
		t.Errorf("adapter fix %+v", got["adapter"])
	}
	for _, c := range got {
		if strings.Contains(c.Message, "lfd_") {
			t.Fatalf("doctor printed a token: %s", c.Message)
		}
	}
}

// On a Linux computer the token is a file (D-189): doctor names it, and a file another user could
// open is a leaked token whose fix is to revoke the device, not chmod or a new copy of the same
// token (review R6).
func TestDoctorNamesTheTokenFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the token is in Credential Manager, never in a file")
	}
	dir := filepath.Join(t.TempDir(), "secrets")
	store := secrets.FileStore{Dir: dir, Private: true}
	file := filepath.Join(dir, string(contract.KeychainDeviceToken))
	check := func() contract.DoctorCheck {
		t.Helper()
		in := DoctorInput{Secrets: store, Adapter: fakes.NewAdapter(), Probes: DoctorProbes{Command: func(context.Context, string, ...string) (string, error) { return "v22.22.0", nil }}}
		return checksByID(Doctor(context.Background(), in))["keychain"]
	}
	if c := check(); c.OK || !strings.Contains(c.Message, file) || c.Fix == nil || *c.Fix != "lunafold keychain set device-token" {
		t.Fatalf("no token file: %+v", c)
	}
	if err := store.Set(context.Background(), contract.KeychainDeviceToken, "lfd_FAKE-doctor-token"); err != nil {
		t.Fatal(err)
	}
	if c := check(); !c.OK || !strings.Contains(c.Message, file) {
		t.Fatalf("a private token file: %+v", c)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	if c := check(); c.OK || c.Severity != "error" || !strings.Contains(c.Message, "leaked") || c.Fix == nil || !strings.HasPrefix(*c.Fix, "revoke this device") {
		t.Fatalf("a token file others can read: %+v", c)
	}
}

// ownChecks is an adapter with its own doctor checks (A2's DoctorChecks).
type ownChecks struct {
	*fakes.Adapter
	checks []contract.DoctorCheck
}

func (o ownChecks) DoctorChecks(context.Context) []contract.DoctorCheck { return o.checks }

// The adapter's own checks (A2) replace the runtime's agent and Node.js checks; the runtime
// keeps config, Keychain, sign-in, daemon and router.
func TestDoctorUsesTheAdapterChecks(t *testing.T) {
	ad := fakes.NewAdapter()
	ad.Auth = contract.AgentAuthStatus{Agent: "claude", OK: true}
	sec := fakes.NewSecrets()
	_ = sec.Set(context.Background(), contract.KeychainDeviceToken, "lfd_FAKE-doctor")
	in := DoctorInput{Secrets: sec, DaemonUp: true, Adapter: ownChecks{Adapter: ad, checks: []contract.DoctorCheck{
		{ID: "claude_version", OK: false, Severity: "error", Message: "Claude Code was not found."},
		{ID: "node_version", OK: true, Severity: "info", Message: "Node.js 22.22.0."}}},
		Probes: DoctorProbes{Command: func(context.Context, string, ...string) (string, error) {
			t.Error("the runtime probed node although the adapter checked it")
			return "", errors.New("no")
		}}}
	var ids []string
	for _, c := range Doctor(context.Background(), in) {
		ids = append(ids, c.ID)
	}
	if strings.Join(ids, ",") != "config,keychain,claude_version,node_version,agent_auth,daemon,router" {
		t.Fatalf("checks %v", ids)
	}
}

func TestDoctorHealthy(t *testing.T) {
	ad := fakes.NewAdapter()
	cli, adapter := "2.1.347 (Claude Code)", contract.ClaudeAgentAcpVersion
	ad.Auth = contract.AgentAuthStatus{Agent: "claude", OK: true, CLIVersion: &cli, AdapterVersion: &adapter}
	sec := fakes.NewSecrets()
	_ = sec.Set(context.Background(), contract.KeychainDeviceToken, "lfd_FAKE-doctor")
	in := DoctorInput{Secrets: sec, Adapter: ad, DaemonUp: true,
		Probes: DoctorProbes{Command: func(_ context.Context, name string, _ ...string) (string, error) { return "v22.19.0\n", nil }}}
	for _, c := range Doctor(context.Background(), in) {
		if !c.OK {
			t.Errorf("unexpected failure %+v", c)
		}
	}
	got := checksByID(Doctor(context.Background(), DoctorInput{Secrets: sec, AdapterErr: errors.New("claude not on PATH"),
		Probes: DoctorProbes{Command: func(context.Context, string, ...string) (string, error) { return "", errors.New("not found") }}}))
	if got["claude"].OK || !strings.Contains(got["claude"].Message, "claude not on PATH") || got["node"].OK {
		t.Fatalf("missing adapter/node: %+v %+v", got["claude"], got["node"])
	}
}

func TestVersionAtLeast(t *testing.T) {
	for _, c := range []struct {
		have, min string
		want      bool
	}{{"v22.19.0", "22.19.0", true}, {"22.22.0", "22.19.0", true}, {"v22.18.9", "22.19.0", false},
		{"2.1.347 (Claude Code)", "2.1.327", true}, {"garbage", "1.0.0", false}, {"", "1.0.0", false}} {
		if got := versionAtLeast(c.have, c.min); got != c.want {
			t.Errorf("%q >= %q: %v", c.have, c.min, got)
		}
	}
}

func TestRotatingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon.log")
	r, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	r.MaxBytes, r.Keep = 10, 3
	for _, line := range []string{"aaaaaa\n", "bbbbbb\n", "cccccc\n", "dddddd\n"} {
		if _, err := r.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	_ = r.Close()
	read := func(p string) string {
		b, _ := os.ReadFile(p)
		return string(b)
	}
	if read(path) != "dddddd\n" || read(path+".1") != "cccccc\n" || read(path+".2") != "bbbbbb\n" {
		t.Fatalf("rotation: %q %q %q", read(path), read(path+".1"), read(path+".2"))
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Fatal("kept more than Keep files")
	}
	st, _ := os.Stat(path)
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("log mode %v", st.Mode())
	}
	if _, err := r.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("write after close: %v", err)
	}
}

func TestDoctorSaysTheLineOfACard(t *testing.T) {
	card := func(state contract.GPUState, line string) *contract.GPUReport {
		g := &contract.GPUReport{State: state, Maker: "nvidia", Card: "NVIDIA L4", Count: 1, Line: line, At: 1}
		if state == contract.GPURestart {
			g.Restart = contract.GPURestartOwner
		}
		return g
	}
	in := DoctorInput{Secrets: fakes.NewSecrets(), GPUs: []*contract.GPUReport{nil, card(contract.GPUReady, "ready"), card(contract.GPUOff, "off"),
		card(contract.GPURestart, "restart"), card(contract.GPUUnavailable, "broken"), card(contract.GPUReady, "\x1b[2J")}}
	var got []string
	for _, c := range Doctor(t.Context(), in) {
		if c.ID == "gpu" {
			got = append(got, c.Severity+" "+c.Message)
		}
	}
	if want := []string{"info ready", "info off", "warn restart", "warn broken"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
