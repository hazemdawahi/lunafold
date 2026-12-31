package daemon

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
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
	if got["keychain"].Fix == nil || *got["keychain"].Fix != contract.SetupCommand("") {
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

// Cloudflare stopped the hub: nothing on this computer is wrong, and nobody is sent to his network.
func TestDoctorSaysWhenTheRouterRests(t *testing.T) {
	// The body that a hub at its limit answers with.
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		at := time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour).UnixMilli()
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintf(w, `{"error":{"code":"platform_quota_exceeded","message":"a Cloudflare daily quota is used up","retryable":true,"retryAfterMs":%d,`+
			`"details":{"quota":"doRowsWrittenPerDay","resetAt":%d}}}`, at-time.Now().UnixMilli(), at)
	}))
	defer hub.Close()
	api := &routerapi.Client{BaseURL: hub.URL, Token: func(context.Context) (string, error) { return "a token", nil }}
	_, err := api.GetMode(context.Background())
	const day = `^Your hub rests: Cloudflare's limit for today is reached\. It goes on (at|tomorrow,) \d\d:\d\d\. There is nothing to do\.$`
	capped := contract.NewError(contract.CodePlatformQuotaExceeded, "the Cloudflare account reached the spending limit that its owner set")
	capped.Details = map[string]any{"quota": "spendingCap"}
	stopped := contract.DaemonStatus{Spaces: []contract.DaemonSpaceStatus{{LastError: &contract.ErrorBody{Code: contract.CodeUnavailable}}, {}},
		AgentFiles: []contract.NamespaceSyncStatus{{LastError: &contract.ErrorBody{Code: contract.CodePlatformQuotaExceeded}}}}
	words := statustext.Words{Now: time.Now()}
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"not connected", fmt.Errorf("mode: %w", err), day},
		{"connected, and the hub takes nothing new", stoppedForTheDay(stopped, words), day},
		{"his own spending limit", capped, `^Your hub rests: the spending limit that you set at Cloudflare is reached\.$`},
	} {
		in := DoctorInput{Secrets: fakes.NewSecrets(), Adapter: fakes.NewAdapter(), RouterErr: c.err}
		got := checksByID(Doctor(context.Background(), in))["router"]
		if got.OK || got.Severity != "warn" || got.Fix != nil || !regexp.MustCompile(c.want).MatchString(got.Message) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	if err := stoppedForTheDay(contract.DaemonStatus{Spaces: stopped.Spaces}, words); err != nil {
		t.Errorf("a hub that does not answer a folder: %v", err)
	}
}

// A hub that was deleted is no lost network: doctor names both ways.
func TestDoctorNamesAHubThatIsGone(t *testing.T) {
	gone := contract.NewError(contract.CodeUnavailable, "upgrade failed with status 404").WithDetails(map[string]any{"gone": true})
	in := DoctorInput{Secrets: fakes.NewSecrets(), Adapter: fakes.NewAdapter(), RouterErr: gone}
	got := checksByID(Doctor(context.Background(), in))["router"]
	want := "Your hub does not answer at its address any more. If you deleted it at Cloudflare: `" + contract.SetupCommand("uninstall") + "`, then `" + contract.SetupCommand("") + "`. Your files stay."
	if got.OK || got.Severity != "error" || got.Message != want {
		t.Errorf("%+v", got)
	}
}

// The hub's certificate is good only between two dates. When this computer's day is not between them, its clock is named.
func TestDoctorNamesAWrongClock(t *testing.T) {
	const wrong = "this computer's clock looks wrong, so its secure connection to the hub fails"
	hour, day := time.Hour, 24*time.Hour
	for _, c := range []struct {
		name     string
		from, to time.Duration
		clock    bool
	}{
		{"begins in an hour", hour, 90 * day, true},
		{"ended yesterday", -90 * day, -day, true},
		{"signed by nobody known", -day, 90 * day, false},
	} {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cert := &x509.Certificate{SerialNumber: big.NewInt(1), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
			NotBefore: time.Now().Add(c.from), NotAfter: time.Now().Add(c.to), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		hub := httptest.NewUnstartedServer(http.NotFoundHandler())
		hub.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
		hub.Config.ErrorLog = log.New(io.Discard, "", 0)
		hub.StartTLS()
		api := &routerapi.Client{BaseURL: hub.URL, Attempts: 1, Token: func(context.Context) (string, error) { return "a token", nil }}
		_, err = api.GetMode(context.Background())
		hub.Close()
		got := checksByID(Doctor(context.Background(), DoctorInput{Secrets: fakes.NewSecrets(), Adapter: fakes.NewAdapter(), RouterErr: err}))["router"]
		if got.OK || got.Severity != "error" || got.Fix == nil {
			t.Errorf("%s: %+v", c.name, got)
			continue
		}
		if c.clock && (got.Message != wrong || *got.Fix != "set the clock") {
			t.Errorf("%s: %s; fix: %s", c.name, got.Message, *got.Fix)
		}
		if !c.clock && (got.Message != "something between this computer and your hub breaks the secure connection, such as the network of a company" || *got.Fix != "try another network") {
			t.Errorf("%s: %s; fix: %s", c.name, got.Message, *got.Fix)
		}
	}
}

// On a Linux computer the token is a file (D-189): doctor names it, and a file another user could
// open is a leaked token whose fix is to remove the computer and add it again, not chmod or a new copy of the same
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
	if c := check(); c.OK || !strings.Contains(c.Message, file) || c.Fix == nil || *c.Fix != contract.SetupCommand("") {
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
	if c := check(); c.OK || c.Severity != "error" || !strings.Contains(c.Message, "leaked") || c.Fix == nil || !strings.HasSuffix(*c.Fix, "npx lunafold uninstall, then npx lunafold. Your files stay") {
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

// What a person reads in `lunafold doctor` has none of the code's own words, on no system.
func TestDoctorSpeaksToAPerson(t *testing.T) {
	kept := secrets.FileStore{Dir: filepath.Join(t.TempDir(), "secrets"), Private: true}
	if err := kept.Set(t.Context(), contract.KeychainDeviceToken, "lfd_FAKE-doctor"); err != nil {
		t.Fatal(err)
	}
	away := &routerapi.Client{BaseURL: "https://127.0.0.1:1", Attempts: 1, Token: func(context.Context) (string, error) { return "a token", nil }}
	_, noAnswer := away.GetMode(t.Context())
	if noAnswer == nil {
		t.Fatal("something answers at port 1")
	}
	for name, c := range map[string]struct {
		in    DoctorInput
		about string // the check
		want  string
	}{
		"in order, the hub":    {DoctorInput{Secrets: kept, DaemonUp: true}, "router", "your hub answers"},
		"in order, Lunafold":   {DoctorInput{Secrets: kept, DaemonUp: true}, "daemon", "Lunafold runs on this computer"},
		"it does not run":      {DoctorInput{Secrets: kept}, "daemon", "Lunafold does not run on this computer"},
		"no connection":        {DoctorInput{Secrets: kept, RouterErr: noAnswer}, "router", "this computer has no connection to your hub"},
		"too long":             {DoctorInput{Secrets: kept, RouterErr: context.DeadlineExceeded}, "router", "this computer has no connection to your hub"},
		"taken off the list":   {DoctorInput{Secrets: kept, RouterErr: contract.NewError(contract.CodeUnauthorized, "the device token is not valid")}, "router", statustext.TakenOff},
		"a key in a file":      {DoctorInput{Secrets: kept, DaemonUp: true}, "keychain", "the key of this computer is in " + secrets.Where(kept) + ", and only you can read it"},
		"the key is gone":      {DoctorInput{Secrets: secrets.FileStore{Dir: t.TempDir(), Private: true}}, "keychain", ""},
		"settings that do not": {DoctorInput{Secrets: kept, ConfigErr: errors.New("no hub in them")}, "config", "Lunafold's settings cannot be used: no hub in them"},
	} {
		if runtime.GOOS == "windows" && c.about == "keychain" {
			continue // Credential Manager has it there
		}
		c.in.BackgroundOnly, c.in.Sleeping = true, contract.SleepingIn(nil)
		all := Doctor(t.Context(), c.in)
		got := checksByID(all)[c.about]
		if got.Message == "" || c.want != "" && got.Message != c.want {
			t.Errorf("%s: %q, want %q", name, got.Message, c.want)
		}
		for _, check := range all {
			said := check.Message
			if check.Fix != nil {
				said += " " + *check.Fix
			}
			said = strings.ReplaceAll(said, secrets.Where(c.in.Secrets), "") // the name of the file is no word of ours
			for _, word := range []string{"router", "daemon is", "device", "Keychain", "https://", "dial"} {
				if strings.Contains(said, word) {
					t.Errorf("%s: %s says %q: %s", name, check.ID, word, said)
				}
			}
		}
	}
}
