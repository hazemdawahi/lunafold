package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// config.md §1 uploadConcurrency (app-core request): A1's storage client runs that many blob PUTs at
// a time.
func TestStorageUploadsAtTheConfiguredConcurrency(t *testing.T) {
	var mu sync.Mutex
	inFlight, peak := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		inFlight++
		peak = max(peak, inFlight)
		mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	st, err := components().Storage(node.StorageOptions{BaseURL: srv.URL, UserAgent: "lunafold-test", HTTPClient: srv.Client(),
		Token: func(context.Context) (string, error) { return "lfd_FAKE-token-for-tests", nil }, Clock: contract.SystemClock,
		Caps: func() contract.Caps { return contract.CapsFor(contract.PlanPaid) }, UploadConcurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	var blobs []contract.BlobSource
	for i := range 6 {
		data := bytes.Repeat([]byte{byte('a' + i)}, contract.BlobBatchItemMaxBytes+1) // above the batch size: single PUTs
		sum := sha256.Sum256(data)
		blobs = append(blobs, contract.BlobSource{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }})
	}
	if err := st.PutBlobs(context.Background(), blobs); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if peak != 2 {
		t.Fatalf("%d blob PUTs at a time, want 2", peak)
	}
}

// decisions-device.md A1 #2: DaemonStatus spaces get lastSyncAt from A1's Report (the end of the
// space's last error-free round); a Syncer that is not A1's has none.
func TestLastSyncAtComesFromTheSyncReport(t *testing.T) {
	c := components()
	if c.LastSyncAt == nil || c.LastSyncAt(fakes.NewSyncer()) != nil {
		t.Fatal("lastSyncAt is not wired, or answers for a Syncer that is not A1's")
	}
	space := contract.LocalSpace{SpaceID: "spc_1", Path: t.TempDir(), Name: "proj"}
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: "dev_a", DeviceName: "A", Kind: contract.DeviceLaptop, ServerTime: time.Now().UnixMilli(),
		Spaces: []contract.Space{{SpaceID: space.SpaceID, Name: space.Name, CaseInsensitive: true}}})
	s, err := lfsync.NewWithOptions(contract.SyncDeps{Storage: fakes.NewStorage("dev_a", "A", nil), Router: router, Role: contract.DeviceLaptop,
		StateDir: t.TempDir(), Settings: func() contract.Settings { return contract.Settings{} },
		Spaces: func() []contract.LocalSpace { return []contract.LocalSpace{space} }}, lfsync.Options{NoWatcher: true})
	if err != nil {
		t.Fatal(err)
	}
	before := time.Now().UnixMilli()
	if err := s.Start(context.Background(), []contract.LocalSpace{space}, contract.PathProfile{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop(context.Background()) })
	if err := s.Rescan(context.Background(), space.SpaceID); err != nil {
		t.Fatal(err)
	}
	if at, ok := c.LastSyncAt(s)[space.SpaceID]; !ok || at < before {
		t.Fatalf("lastSyncAt %d %v", at, ok)
	}
}

// Every seam is wired in a default build, and A2's tokenizer offers RedactOwnSecrets, which
// node's wrapper passes on to A2's event pipeline and to the events' SEC-2 text redaction
// (stream.md §8.7).
func TestComponentsAreWired(t *testing.T) {
	c := components()
	if c.Storage == nil || c.Syncer == nil || c.AgentSync == nil || c.Adapter == nil || c.AgentAdapter == nil || c.Tokenizer == nil ||
		c.Hooks == nil || c.RedactText == nil {
		t.Fatalf("unwired components: %+v", c)
	}
	if review() == nil {
		t.Fatal("review is not wired")
	}
	const fakeSecret = "lfd_FAKE-wire-test-secret"
	profile := contract.PathProfile{Home: "/Users/sam", Spaces: map[string]string{"spc_1": "/Users/sam/proj"},
		TmpRoot: "/private/tmp/claude-501", ClaudeConfigDir: "/Users/sam/.claude", UID: 501}
	tok, err := c.Tokenizer(profile, fakeSecret)
	if err != nil {
		t.Fatal(err)
	}
	sr, ok := tok.(interface{ RedactOwnSecrets(string) string })
	if !ok {
		t.Fatal("A2's tokenizer has no RedactOwnSecrets")
	}
	if out := sr.RedactOwnSecrets("token " + fakeSecret); strings.Contains(out, fakeSecret) || !strings.Contains(out, "@@LF_SECRET:") {
		t.Fatalf("own secret not replaced: %q", out)
	}
	if out, changed := c.RedactText("key ghp_FAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKE"); !changed || !strings.Contains(out, "[redacted:github_token]") {
		t.Fatalf("detector redaction: %q", out)
	}
}

// agents.md §4.4: A2's hooks get the runtime's wrapped and returning checks (a hook neither releases
// nor keeps the lease a return owns); a non-Claude adapter gets no hooks.
func TestHookDepsCarryTheTerminalChecks(t *testing.T) {
	ad, err := components().AgentAdapter(node.AdapterOptions{Role: contract.DeviceLaptop, ConfigDir: t.TempDir(), Home: t.TempDir(), TmpRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	type call struct {
		sid   string
		epoch int64
	}
	var calls, closes []call
	d, err := hookDeps(node.HookDeps{Adapter: ad, Wrapped: func(pid int64) bool { return pid == 7 },
		Returning: func(sid string, epoch int64) bool { calls = append(calls, call{sid, epoch}); return epoch == 3 },
		Closed:    func(sid string, epoch int64) { closes = append(closes, call{sid, epoch}) }})
	if err != nil {
		t.Fatal(err)
	}
	if d.Closed != nil {
		d.Closed("ses_1", 5)
	}
	if len(closes) != 1 || closes[0] != (call{"ses_1", 5}) {
		t.Fatalf("terminal exit not passed on: %v", closes)
	}
	if d.Returning == nil || !d.Returning("ses_1", 3) || d.Returning("ses_1", 4) || len(calls) != 2 || calls[0] != (call{"ses_1", 3}) {
		t.Fatalf("returning check not passed on: %v", calls)
	}
	if d.Wrapped == nil || !d.Wrapped(7) || d.Wrapped(8) {
		t.Fatal("wrapped check not passed on")
	}
	if _, err := hookDeps(node.HookDeps{Adapter: fakes.NewAdapter()}); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("non-Claude adapter: %v", err)
	}
}

// agents.md §2.2: the adapter works in the agent's HOME, config dir and temp root (on the machine
// the agent user's, decided by the runner); a refused option gives no adapter.
func TestAgentAdapterGetsTheAgentPaths(t *testing.T) {
	ad, err := components().AgentAdapter(node.AdapterOptions{Role: contract.DeviceMachine, ConfigDir: "/Users/sam/.claude",
		Home: "/Users/sam", TmpRoot: "/private/tmp/claude-1000", DataDir: "/data"})
	if err != nil {
		t.Fatal(err)
	}
	a, ok := ad.(*claude.Adapter)
	if !ok || a.ConfigDir() != "/Users/sam/.claude" || a.GlobalConfigPath() != "/Users/sam/.claude.json" || a.TmpRoot() != "/private/tmp/claude-1000" {
		t.Fatalf("adapter %T", ad)
	}
	if ad, err := components().AgentAdapter(node.AdapterOptions{Role: contract.DeviceLaptop, Home: "relative"}); err == nil || ad != nil {
		t.Fatalf("relative home accepted: %v %v", ad, err)
	}
}

// Tool setup runs in the HOME the runner gives (its own under LUNAFOLD_PROVIDER=local), else in the
// image's agent user's.
func TestAgentAdapterGetsTheToolSetupHome(t *testing.T) {
	for _, tc := range []struct{ in, want string }{{"/tmp/lf-runner/home", "/tmp/lf-runner/home"}, {"", "/home/luna"}} {
		ad, err := components().AgentAdapter(node.AdapterOptions{Role: contract.DeviceMachine, ConfigDir: "/home/luna/.claude",
			Home: "/home/luna", TmpRoot: "/tmp/claude-1000", DataDir: "/data", AgentHome: tc.in})
		if err != nil {
			t.Fatal(err)
		}
		if a, ok := ad.(*claude.Adapter); !ok {
			t.Fatalf("adapter %T", ad)
		} else if got := a.AgentHome(); got != tc.want {
			t.Fatalf("AgentHome %q gives %q, want %q", tc.in, got, tc.want)
		}
	}
}

// worklist-device app-runtime 12 (C1 #9): a machine agent's PATH ends with the npm globals of the
// runner's data volume (LUNAFOLD_DATA, /data by default); the runner's own PATH is unchanged.
func TestMachineAgentPathHasTheNpmGlobals(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	for _, data := range []string{"/data", "/srv/lunafold"} {
		ad, err := components().AgentAdapter(node.AdapterOptions{Role: contract.DeviceMachine, ConfigDir: "/home/luna/.claude",
			Home: "/home/luna", TmpRoot: "/tmp/claude-1000", DataDir: data})
		if err != nil {
			t.Fatal(err)
		}
		a, ok := ad.(*claude.Adapter)
		if !ok {
			t.Fatalf("adapter %T", ad)
		}
		env, err := a.AgentEnv(contract.SpawnOptions{Executable: data + "/claude/2.1.347/node_modules/.bin/claude",
			Credential: &contract.AgentCredential{Kind: contract.AuthSubscription, Value: "sk-ant-oat01-FAKE-credential"}})
		if err != nil {
			t.Fatal(err)
		}
		var path string
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "PATH="); ok {
				path = v
			}
		}
		if path != "/usr/bin:/bin:"+data+"/npm-global/bin" || os.Getenv("PATH") != "/usr/bin:/bin" {
			t.Fatalf("agent PATH %q, runner PATH %q", path, os.Getenv("PATH"))
		}
	}
}
