package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testnet"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

const cliToken = "lfd_FAKE-cli-token"

// notOnAPC skips a test of what a PC does not do itself, or what it cannot stand in for.
func notOnAPC(t *testing.T, why string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip(why)
	}
}

const (
	runsOnAServer   = "a server runs Linux, and this command runs only there"
	standInServer   = "the server's part runs in a shell on this computer, with a server's paths and file modes"
	standInTerminal = "a PTY stands for the terminal"
)

type rig struct {
	home     string
	router   *fakews.Router
	secrets  *fakes.Secrets
	adapter  *fakes.Adapter
	syncer   *fakes.Syncer
	spaceID  string
	command  func(ctx context.Context, name string, args ...string) (string, error)
	runInput func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) error
	flyAPI   string
	task     func(ctx context.Context) error // starts the scheduled task of a PC
	stdin    string                          // of the commands in the container, "" for a code
	realSync func(contract.SyncDeps) (contract.Syncer, error)
	review   func(contract.Syncer) control.ReviewBackend
}

func newRig(t *testing.T, withConfig bool) *rig {
	t.Helper()
	home, err := os.MkdirTemp("", "lfh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	r := &rig{home: home, router: fakews.New(t), secrets: fakes.NewSecrets(), adapter: fakes.NewAdapter(), syncer: fakes.NewSyncer(),
		spaceID: contract.NewID(contract.IDPrefixSpace, time.Unix(1_800_000_000, 0))}
	r.command = func(_ context.Context, name string, _ ...string) (string, error) { return "v22.22.0\n", nil }
	if runtime.GOOS == "windows" { // never this PC's own task
		r.task = func(context.Context) error { return errors.New("no task") }
	}
	if withConfig {
		now := time.Unix(1_800_000_000, 0)
		cfg := contract.LaptopConfig{Version: 1, RouterURL: r.router.URL, DeploymentID: contract.NewID(contract.IDPrefixDeployment, now),
			DeviceID: contract.NewID(contract.IDPrefixDevice, now), DeviceName: "Mac", Plan: contract.PlanFree,
			Spaces: []contract.LocalSpace{{SpaceID: r.spaceID, Path: filepath.Join(home, "work"), Name: "work"}},
			Agents: contract.AgentsConfig{Claude: contract.ClaudeAgentConfig{Enabled: true, AcpAdapter: config.AcpAdapterSpec}}}
		p := config.PathsIn(filepath.Join(home, ".lunafold"))
		if err := p.EnsureDirs(); err != nil {
			t.Fatal(err)
		}
		if err := config.Save(p.ConfigFile, cfg); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(home, "work"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = r.secrets.Set(context.Background(), contract.KeychainDeviceToken, cliToken)
	}
	return r
}

func (r *rig) env(stdin string, args ...string) (Env, *bytes.Buffer, *bytes.Buffer) {
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	return Env{Args: args, Stdin: strings.NewReader(stdin), Stdout: out, Stderr: errOut, Home: r.home, Version: "0.1.0",
		Executable: "/usr/local/bin/lunafold", Environ: []string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=on", "LUNAFOLD_BIG_FILES=on", "LUNAFOLD_AWAKE=all"}, Secrets: r.secrets, Command: r.command,
		RunInput: r.runInput, FlyAPI: r.flyAPI, adminPoll: 5 * time.Millisecond, startTask: r.task, Review: r.review, Components: node.Components{
			Storage: func(node.StorageOptions) (contract.Storage, error) {
				return fakes.NewStorage("dev_01test", "Mac", nil), nil
			},
			Syncer: func(d contract.SyncDeps) (contract.Syncer, error) {
				if r.realSync != nil {
					return r.realSync(d)
				}
				return r.syncer, nil
			},
			AgentSync: func(contract.AgentDeps) (contract.AgentStateSync, error) { return fakes.NewAgentState(), nil },
			Adapter:   func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) { return r.adapter, nil },
			Tokenizer: func(p contract.PathProfile, _ ...string) (contract.Tokenizer, error) {
				return fakes.NewTokenizer(p), nil
			},
		}}, out, errOut
}

func (r *rig) run(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	e, out, errOut := r.env(stdin, args...)
	code := Run(context.Background(), e)
	return code, out.String(), errOut.String()
}

func (r *rig) startDaemon(t *testing.T) {
	t.Helper()
	e, _, errOut := r.env("", "daemon")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- Run(ctx, e) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	c := control.NewClient(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := c.Status(context.Background())
		if err == nil && st.Router.Connected {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon not ready: %v %s", err, errOut)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUsageAndVersion(t *testing.T) {
	r := newRig(t, false)
	if code, _, errOut := r.run(t, ""); code != exitUsage || !strings.Contains(errOut, "lunafold status") {
		t.Fatalf("no args: %d %s", code, errOut)
	}
	if code, _, _ := r.run(t, "", "nonsense"); code != exitUsage {
		t.Fatalf("unknown: %d", code)
	}
	if code, out, _ := r.run(t, "", "version"); code != 0 || out != "lunafold 0.1.0\n" {
		t.Fatalf("version: %d %q", code, out)
	}
	if code, _, errOut := r.run(t, "", "status", "--bogus"); code != exitUsage || !strings.Contains(errOut, "unknown flag") {
		t.Fatalf("bad flag: %d %s", code, errOut)
	}
}

func TestKeychainSet(t *testing.T) {
	r := newRig(t, false)
	// D-372: a token set by hand makes this computer trust the owner's passkeys afresh; one that is refused changes nothing.
	owner := filepath.Join(r.home, ".lunafold", "state", "owner.json")
	keep := func() {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(owner), 0o700), os.WriteFile(owner, []byte("{}"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	keep()
	code, out, errOut := r.run(t, "lfd_FAKE-new-token\n", "keychain", "set", "device-token")
	if code != 0 || strings.Contains(out+errOut, "lfd_FAKE-new-token") {
		t.Fatalf("set: %d %q %q", code, out, errOut)
	}
	if v, _ := r.secrets.Get(context.Background(), contract.KeychainDeviceToken); v != "lfd_FAKE-new-token" {
		t.Fatal("token not stored")
	}
	if _, err := os.Stat(owner); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the owner's old passkeys stay: %v", err)
	}
	keep()
	if code, out, errOut := r.run(t, "not a token\n", "keychain", "set", "device-token"); code != exitError || strings.Contains(out+errOut, "not a token") {
		t.Fatalf("invalid: %d %q", code, errOut)
	}
	if _, err := os.Stat(owner); err != nil {
		t.Fatalf("a refused token reset the owner's passkeys: %v", err)
	}
	if code, _, _ := r.run(t, "x\n", "keychain", "set", "admin-token"); code != exitUsage {
		t.Fatalf("other account: %d", code)
	}
}

func TestHookFailsOpenAndPassesReplies(t *testing.T) {
	r := newRig(t, true)
	if code, out, errOut := r.run(t, `{"session_id":"s"}`, "hook", "PreToolUse"); code != 0 || out != "" || errOut != "" {
		t.Fatalf("daemon down: %d %q %q", code, out, errOut)
	}
	sock := config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket
	l, err := control.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	be := &hookBackend{reply: contract.HookReply{ExitCode: 2, Stdout: ptr(`{"decision":"block"}`), Stderr: ptr("guard")}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = (&control.Server{Backend: be}).Serve(ctx, l) }()
	code, out, errOut := r.run(t, `{"session_id":"s"}`, "hook", "UserPromptSubmit")
	if code != 2 || out != `{"decision":"block"}` || errOut != "guard" {
		t.Fatalf("reply: %d %q %q", code, out, errOut)
	}
	if be.lastEvent() != "UserPromptSubmit" {
		t.Fatalf("event %q", be.lastEvent())
	}
	if code, out, _ := r.run(t, `{}`, "hook", "SessionEnd"); code != 0 || out != "" {
		t.Fatalf("SessionEnd: %d %q", code, out)
	}
	be.setDelay(3 * time.Second)
	start := time.Now()
	if code, out, _ := r.run(t, `{}`, "hook", "PreToolUse"); code != 0 || out != "" || time.Since(start) > 2500*time.Millisecond {
		t.Fatalf("late daemon: %d %q after %s", code, out, time.Since(start))
	}
	if code, _, _ := r.run(t, "", "hook"); code != 0 {
		t.Fatalf("no event: %d", code)
	}
}

// The claude that the ACP adapter runs (LUNAFOLD_ACP=1, agents.md §4.3) runs the user's hooks too. The first real run
// of 0.1.2 showed the daemon refusing that claude a terminal's lease, which blocked the agent's own prompt: the hook
// now does nothing there, whatever the daemon would answer, and a terminal's claude still gets the daemon's answer.
func TestHookDoesNothingForTheACPAgentsClaude(t *testing.T) {
	r := newRig(t, true)
	l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	if err != nil {
		t.Fatal(err)
	}
	be := &hookBackend{reply: contract.HookReply{ExitCode: 2, Stdout: ptr(`{"decision":"block"}`), Stderr: ptr("guard")}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = (&control.Server{Backend: be}).Serve(ctx, l) }()
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "Stop", "SessionEnd"} {
		e, out, errOut := r.env(`{"session_id":"s"}`, "hook", event)
		e.Environ = append(e.Environ, contract.ACPAgentEnv+"=1")
		if code := Run(context.Background(), e); code != 0 || out.Len() != 0 || errOut.Len() != 0 {
			t.Fatalf("%s: %d %q %q", event, code, out, errOut)
		}
	}
	if ev := be.lastEvent(); ev != "" {
		t.Fatalf("the daemon got %s", ev)
	}
	if code, out, _ := r.run(t, `{"session_id":"s"}`, "hook", "UserPromptSubmit"); code != 2 || out != `{"decision":"block"}` {
		t.Fatalf("terminal: %d %q", code, out)
	}
}

func ptr(s string) *string { return &s }

type hookBackend struct {
	control.Backend
	mu    sync.Mutex
	reply contract.HookReply
	event string
	delay time.Duration
}

func (h *hookBackend) Hook(ctx context.Context, event string, _ json.RawMessage, _ int64) (contract.HookReply, error) {
	h.mu.Lock()
	h.event = event
	d := h.delay
	h.mu.Unlock()
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
	return h.reply, nil
}

func (h *hookBackend) lastEvent() string { h.mu.Lock(); defer h.mu.Unlock(); return h.event }

func (h *hookBackend) setDelay(d time.Duration) { h.mu.Lock(); h.delay = d; h.mu.Unlock() }

func TestDaemonCommandsEndToEnd(t *testing.T) {
	r := newRig(t, true)
	r.router.Handle("PUT /v1/mode", func(w http.ResponseWriter, req *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.ModeResponse{Mode: contract.ModeCloud, ChangedAt: 1})
	})
	r.router.Handle("GET /v1/sessions", func(w http.ResponseWriter, req *http.Request) {
		title, away, off := "Fix the build", contract.PausedLaptopAway, contract.PausedMachineOffline
		_ = json.NewEncoder(w).Encode(contract.SessionsPage{Sessions: []contract.SessionSummary{
			{SessionID: "ses_1", State: contract.StateIdle, Title: &title},
			{SessionID: "ses_2", State: contract.StateHandoff, Lease: &contract.Lease{Status: contract.LeaseRevoking}},
			{SessionID: "ses_3", State: contract.StateHandoff},
			{SessionID: "ses_4", State: contract.StatePaused, PausedReason: &away},
			{SessionID: "ses_5", State: contract.StatePaused, PausedReason: &off},
		}})
	})
	r.router.Handle("POST /v1/guards/{id}/reject", func(w http.ResponseWriter, req *http.Request) {
		if req.PathValue("id") != "gc_1" || !strings.HasPrefix(req.Header.Get("Authorization"), "Bearer lfd_") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeNotFound, Message: "no such guard"}})
			return
		}
		_ = json.NewEncoder(w).Encode(contract.GuardRejectResponse{Guard: contract.GuardConfirmation{ConfirmationID: "gc_1", Namespace: "spc_1",
			Reason: "mass_delete", State: "rejected", DeleteCount: 40}})
	})
	signtest.CopyDir(t, config.PathsIn(filepath.Join(r.home, ".lunafold")).StateDir, signtest.New(t, contract.KindComputer).M[0].Dir)
	r.startDaemon(t)
	code, out, _ := r.run(t, "", "status", "--json")
	var st contract.DaemonStatus
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil || !st.Router.Connected || st.Version != "0.1.0" {
		t.Fatalf("status: %d %s", code, out)
	}
	if code, out, _ := r.run(t, "", "status"); code != 0 || !strings.HasPrefix(out, "Connected.") || strings.Contains(out, "mode") {
		t.Fatalf("status text: %s", out)
	}
	if code, out, note := r.run(t, "", "mode"); code != 0 || out != "laptop\n" || note != modeNote+"\n" {
		t.Fatalf("mode: %d %q %q", code, out, note)
	}
	if code, out, note := r.run(t, "", "mode", "cloud"); code != 0 || out != "mode: cloud\n" || note != modeNote+"\n" {
		t.Fatalf("set mode: %d %q %q", code, out, note)
	}
	if code, _, _ := r.run(t, "", "mode", "turbo"); code != exitUsage {
		t.Fatalf("bad mode: %d", code)
	}
	code, out, _ = r.run(t, "", "sessions")
	for _, want := range []string{"ses_1  idle ", "Fix the build", "ses_2  moving ", "ses_3  starting ", "ses_4  waits for the laptop ", "ses_5  waits for the cloud machine "} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("sessions: %q, want %q", out, want)
		}
	}
	cli, adapter := "2.1.347", contract.ClaudeAgentAcpVersion
	r.adapter.Auth = contract.AgentAuthStatus{Agent: "claude", OK: true, CLIVersion: &cli, AdapterVersion: &adapter}
	if code, out, _ := r.run(t, "", "doctor"); code != 0 || !strings.Contains(out, "Lunafold runs on this computer") {
		t.Fatalf("doctor: %d %s", code, out)
	}
	if code, out, _ := r.run(t, "", "sync", "pause"); code != 0 || r.syncer.Paused(r.spaceID) != "user" || !pausedUntil(out, 2*time.Hour) {
		t.Fatalf("sync pause: %d %q %q", code, r.syncer.Paused(r.spaceID), out)
	}
	if code, out, _ := r.run(t, "", "sync", "resume", r.spaceID); code != 0 || r.syncer.Paused(r.spaceID) != "" || out != "Sync goes on.\n" {
		t.Fatalf("sync resume: %d %q", code, out)
	}
	if code, out, _ := r.run(t, "", "sync", "pause", "--for", "30m", r.spaceID); code != 0 || r.syncer.Paused(r.spaceID) != "user" || !pausedUntil(out, 30*time.Minute) {
		t.Fatalf("sync pause --for 30m: %d %q", code, out)
	}
	for _, args := range [][]string{{"pause", "--for", "25h"}, {"pause", "--for", "0"}, {"pause", "--for", "soon"}, {"resume", "--for", "30m"}} {
		if code, _, errOut := r.run(t, "", append([]string{"sync"}, args...)...); code != exitUsage {
			t.Fatalf("sync %v: %d %q", args, code, errOut)
		}
	}
	if code, _, _ := r.run(t, "", "sync", "resume"); code != 0 || r.syncer.Paused(r.spaceID) != "" {
		t.Fatalf("sync resume: %d", code)
	}
	if code, out, _ := r.run(t, "", "sync", "flush"); code != 0 || !strings.HasPrefix(out, r.spaceID+" ") {
		t.Fatalf("sync flush: %d %q", code, out)
	}
	if code, _, errOut := r.run(t, "", "sync", "rescan", "spc_unknown"); code != exitError || !strings.Contains(errOut, "not_found") {
		t.Fatalf("sync rescan unknown: %d %q", code, errOut)
	}
	if code, out, _ := r.run(t, "", "sync", "reject", "gc_1"); code != 0 || out != "Nothing was changed on your machines.\n" {
		t.Fatalf("sync reject: %d %q", code, out)
	}
	if code, _, errOut := r.run(t, "", "sync", "reject", "gc_9"); code != exitError || !strings.Contains(errOut, "not_found") {
		t.Fatalf("sync reject unknown: %d %q", code, errOut)
	}
	if code, _, _ := r.run(t, "", "sync", "jump"); code != exitUsage {
		t.Fatalf("sync jump: %d", code)
	}
	code, out, _ = r.run(t, "", "daemon", "stop")
	if code != 0 || out != stoppedHere {
		t.Fatalf("stop: %d %q", code, out)
	}
	if sl := fakews.OfType[*contract.PresenceSleepingMsg](r.router); len(sl) != 1 || sl[0].Reason != "user" {
		t.Fatalf("presence.sleeping %+v", sl)
	}
	// Every system starts it the same way (D-187): no launch agent to log out and in for on Linux.
	if code, _, errOut := r.run(t, "", "status"); code != exitError || errOut != "lunafold: "+notRunning+"\n" {
		t.Fatalf("status after stop: %d %s", code, errOut)
	}
}

func TestDoctorWithoutDaemonOrConfig(t *testing.T) {
	r := newRig(t, false)
	code, out, _ := r.run(t, "", "doctor", "--json")
	var res contract.DoctorResponse
	if code != exitError || json.Unmarshal([]byte(out), &res) != nil {
		t.Fatalf("doctor: %d %s", code, out)
	}
	failed := map[string]bool{}
	for _, c := range res.Checks {
		if !c.OK {
			failed[c.ID] = true
		}
	}
	if !failed["config"] || !failed["keychain"] || !failed["daemon"] || !failed["router"] || failed["node"] {
		t.Fatalf("checks %+v", res.Checks)
	}
}

type releaser struct {
	*fakes.Adapter
	released int
}

func (r *releaser) KeepSessions(context.Context) error    { return nil }
func (r *releaser) ReleaseSessions(context.Context) error { r.released++; return nil }

func TestHooksInstallAndUninstall(t *testing.T) {
	r := newRig(t, true)
	if code, out, errOut := r.run(t, "", "hooks", "install"); code != 0 || !strings.Contains(out, "installed") {
		t.Fatalf("install: %d %s %s", code, out, errOut)
	}
	inst := r.adapter.Installer.(*fakes.HookInstaller)
	cfg, _, _ := config.Load(config.PathsIn(filepath.Join(r.home, ".lunafold")).ConfigFile)
	if inst.Installed != "/usr/local/bin/lunafold" || cfg.Hooks == nil || !*cfg.Hooks.Installed {
		t.Fatalf("installed %q %+v", inst.Installed, cfg.Hooks)
	}
	k := &releaser{Adapter: r.adapter}
	e, _, _ := r.env("", "hooks", "uninstall")
	e.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) { return k, nil }
	if code := Run(context.Background(), e); code != 0 {
		t.Fatalf("uninstall: %d", code)
	}
	cfg, _, _ = config.Load(config.PathsIn(filepath.Join(r.home, ".lunafold")).ConfigFile)
	if inst.Installed != "" || *cfg.Hooks.Installed {
		t.Fatal("not uninstalled")
	}
	if k.released != 1 {
		t.Fatalf("what the daemon changed so that old conversations stay was put back %d times", k.released) // agents.md §4.7
	}
	if code, _, _ := r.run(t, "", "hooks", "reinstall"); code != exitUsage {
		t.Fatalf("bad verb: %d", code)
	}
}

// What waits for the hub, in one line and in the person's own time (state.md §2.5).
func TestWaitLine(t *testing.T) {
	until := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC).UnixMilli()
	here := time.FixedZone("here", -8*3600) // the free day ends at 16:00
	noon, evening := time.Date(2026, 12, 24, 12, 0, 0, 0, here), time.Date(2026, 12, 23, 17, 0, 0, 0, here)
	room := func(bytes int64) contract.DaemonSpaceStatus {
		return contract.DaemonSpaceStatus{Waiting: &contract.SyncWaiting{Bytes: bytes, Files: 3, For: contract.WaitForRoom}}
	}
	day := contract.DaemonSpaceStatus{Waiting: &contract.SyncWaiting{Bytes: 5, Files: 1, For: contract.WaitForDay, Until: &until}}
	named := func(more int64, names ...string) contract.DaemonSpaceStatus {
		s := room(4_700_000_000)
		s.Path, s.Waiting.Names, s.Waiting.More = "/w", names, &more
		return s
	}
	namedDay := named(1, "video", "")
	namedDay.Waiting.For, namedDay.Waiting.Until = contract.WaitForDay, &until
	noTime := contract.DaemonSpaceStatus{Waiting: &contract.SyncWaiting{Bytes: 5, Files: 1, For: contract.WaitForDay}}
	for _, tc := range []struct {
		goos   string
		now    time.Time
		spaces []contract.DaemonSpaceStatus
		want   string
	}{
		{"darwin", noon, nil, ""},
		{"darwin", noon, []contract.DaemonSpaceStatus{{PendingUploads: 4}}, ""},
		{"darwin", noon, []contract.DaemonSpaceStatus{room(4_700_000_000)}, "Your hub is full. 4.7 GB of older projects wait on this Mac."},
		{"linux", noon, []contract.DaemonSpaceStatus{room(200_000_000), {}, room(120_000_000)}, "Your hub is full. 320 MB of older projects wait on this computer."},
		{"darwin", noon, []contract.DaemonSpaceStatus{day}, "The rest goes up at 16:00, when Cloudflare's free day starts again."},
		{"darwin", evening, []contract.DaemonSpaceStatus{day}, "The rest goes up tomorrow, 16:00, when Cloudflare's free day starts again."},
		{"darwin", noon, []contract.DaemonSpaceStatus{noTime}, "The rest goes up at 16:00, when Cloudflare's free day starts again."},
		{"darwin", noon.Add(4 * time.Hour), []contract.DaemonSpaceStatus{day}, "The rest waits to go up. It tries again."},
		{"darwin", noon, []contract.DaemonSpaceStatus{day, room(1)}, "Your hub is full. 1 MB of older projects wait on this Mac."},
		{"darwin", noon, []contract.DaemonSpaceStatus{named(0, "video")}, "Your hub is full. 4.7 GB wait on this Mac."},
		{"darwin", noon, []contract.DaemonSpaceStatus{room(1), named(2, "video", "")}, "Your hub is full. 4.7 GB wait on this Mac."},
		{"darwin", noon, []contract.DaemonSpaceStatus{namedDay}, "The rest goes up at 16:00, when Cloudflare's free day starts again. It is 4.7 GB: video, the files in /w and 1 more."},
		{"darwin", noon.Add(4 * time.Hour), []contract.DaemonSpaceStatus{namedDay}, "The rest waits to go up. It tries again. It is 4.7 GB: video, the files in /w and 1 more."},
	} {
		if got := waitLine(tc.spaces, statustext.Words{Now: tc.now}, tc.goos); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
}

// Whatever a person types on a day that is used up, the answer is the same sentence, with its time (D-1121).
func TestEveryCommandSaysThatTheHubRests(t *testing.T) {
	r := newRig(t, true)
	var refusal atomic.Pointer[contract.ErrorResponse] // the daemon asks meanwhile too
	refusal.Store(&contract.ErrorResponse{})
	for _, route := range []string{"PUT /v1/mode", "GET /v1/devices", "GET /v1/sessions", "GET /v1/status"} {
		r.router.Handle(route, func(w http.ResponseWriter, req *http.Request) { addAnswer(503, *refusal.Load())(w, req) })
	}
	r.startDaemon(t)
	for _, tc := range []struct {
		message string // of the hub, for a log
		details map[string]any
		want    string
	}{
		{"the Free plan's daily quota is used up", map[string]any{"quota": "doRowsWrittenPerDay", "resetAt": time.Now().Add(time.Hour).UnixMilli()},
			`Cloudflare's limit for today is reached\. It goes on (at|tomorrow,) \d\d:\d\d\.`},
		{"the Free plan's daily quota is used up", map[string]any{"quota": "doRowsWrittenPerDay", "resetAt": time.Now().Add(-time.Minute).UnixMilli()},
			`Cloudflare's limit for today is reached\.`}, // by a clock that is ahead: no command tries again by itself
		{"the Cloudflare account reached the spending limit that its owner set", map[string]any{"quota": "spendingCap"},
			`the spending limit that you set at Cloudflare is reached\.`},
	} {
		e := contract.NewError(contract.CodePlatformQuotaExceeded, tc.message).WithDetails(tc.details)
		e.RetryAfterMs = time.Hour.Milliseconds()
		refusal.Store(&contract.ErrorResponse{Error: e.Body()})
		want := regexp.MustCompile(`^lunafold: Your hub rests: ` + tc.want + `\n$`)
		for _, args := range [][]string{{"mode", "cloud"}, {"devices"}, {"sessions"}} {
			if code, out, errOut := r.run(t, "", args...); code != exitError || out != "" || !want.MatchString(errOut) {
				t.Errorf("%q: exit %d, %s%s", args, code, out, errOut)
			}
		}
	}
}

func TestSpacesAllowSecret(t *testing.T) {
	r := newRig(t, true)
	work := filepath.Join(r.home, "work")
	for _, f := range []string{".env", "app/.env", "app/main.go", ".git/.env"} {
		p := filepath.Join(work, f)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("x"), 0o600)
	}
	if code, _, errOut := r.run(t, "", "spaces", "allow-secret", "work", ".env"); code != exitError || !strings.Contains(errOut, "--yes") {
		t.Fatalf("non-interactive without --yes: %d %s", code, errOut)
	}
	code, out, _ := r.run(t, "", "spaces", "allow-secret", "work", ".env", "--yes")
	if code != 0 || !strings.Contains(out, ".env\napp/.env\n") || !strings.Contains(out, "2 file(s)") {
		t.Fatalf("allow: %d %q", code, out)
	}
	_, _, _ = r.run(t, "", "spaces", "allow-secret", r.spaceID, ".env", "--yes")
	cfg, _, _ := config.Load(config.PathsIn(filepath.Join(r.home, ".lunafold")).ConfigFile)
	if got := cfg.Spaces[0].NeverSyncOverrides; len(got) != 1 || got[0] != ".env" {
		t.Fatalf("overrides %v", got)
	}
	if code, _, _ := r.run(t, "", "spaces", "allow-secret", "nope", ".env", "--yes"); code != exitError {
		t.Fatalf("unknown space: %d", code)
	}
	if code, _, _ := r.run(t, "", "spaces", "allow-secret", "work", "#x", "--yes"); code != exitUsage {
		t.Fatalf("comment pattern: %d", code)
	}
}

func TestAgentAuthSetOnFly(t *testing.T) {
	var mu sync.Mutex
	var secretsBody map[string]map[string]*string
	var updates []map[string]any
	state := "stopped"
	fly := testnet.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if req.Header.Get("Authorization") != "FlyV1 fm2_FAKE" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"unauthorized"}`)
			return
		}
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/v1/apps/lf-app/secrets":
			_ = json.NewDecoder(req.Body).Decode(&secretsBody)
			_, _ = io.WriteString(w, `{"secrets":[],"version":7}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/lf-app/machines/m1":
			_, _ = io.WriteString(w, `{"id":"m1","state":"`+state+`","version":"v42","config":{"image":"img"}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/apps/lf-app/machines/m1":
			var u map[string]any
			_ = json.NewDecoder(req.Body).Decode(&u)
			updates = append(updates, u)
			_, _ = io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	r := newRig(t, true)
	r.flyAPI = fly.URL
	code, out, errOut := r.run(t, "sk-ant-api03-FAKE-first\nFlyV1 fm2_FAKE\n", "agent", "auth", "set", "--app", "lf-app", "--machine", "m1")
	if code != 0 || strings.Contains(out+errOut, "FAKE") {
		t.Fatalf("set: %d %q %q", code, out, errOut)
	}
	mu.Lock()
	v := secretsBody["values"]
	// The key takes the place of a token that an earlier setup stored (null deletes it).
	if tok, sent := v["CLAUDE_CODE_OAUTH_TOKEN"]; !sent || tok != nil || *v["ANTHROPIC_API_KEY"] != "sk-ant-api03-FAKE-first" || v["LUNAFOLD_AGENT_CREDENTIAL_SET_AT"] == nil {
		t.Fatalf("secrets %+v", secretsBody)
	}
	if len(updates) != 1 || updates[0]["min_secrets_version"] != float64(7) || updates[0]["skip_launch"] != true || updates[0]["current_version"] != "v42" {
		t.Fatalf("update %+v", updates)
	}
	state = "started"
	mu.Unlock()
	var minted []string
	r.command = func(_ context.Context, name string, args ...string) (string, error) {
		minted = append([]string{name}, args...)
		return "FlyV1 fm2_FAKE\n", nil
	}
	code, out, _ = r.run(t, "sk-ant-api03-FAKE-key\n", "agent", "auth", "set", "--app", "lf-app", "--machine", "m1", "--mint")
	mu.Lock()
	if code != 0 || len(updates) != 1 || !strings.Contains(out, "--now") || strings.Join(minted, " ") != "fly tokens create deploy -a lf-app --expiry 1h" {
		t.Fatalf("running machine: %d %q %v", code, out, minted)
	}
	if secretsBody["values"]["CLAUDE_CODE_OAUTH_TOKEN"] != nil || *secretsBody["values"]["ANTHROPIC_API_KEY"] != "sk-ant-api03-FAKE-key" {
		t.Fatalf("api key secrets %+v", secretsBody)
	}
	mu.Unlock()
	if code, _, _ := r.run(t, "sk-ant-api03-FAKE-key\n", "agent", "auth", "set", "--app", "lf-app", "--machine", "m1", "--mint", "--now"); code != 0 {
		t.Fatalf("--now: %d", code)
	}
	mu.Lock()
	if len(updates) != 2 || updates[1]["skip_launch"] != false {
		t.Fatalf("--now update %+v", updates)
	}
	mu.Unlock()
	if code, _, errOut := r.run(t, "hunter2\n", "agent", "auth", "set", "--app", "lf-app", "--machine", "m1"); code != exitError || strings.Contains(errOut, "hunter2") {
		t.Fatalf("bad credential: %d %s", code, errOut)
	}
	if code, _, errOut := r.run(t, "sk-ant-api03-FAKE-key\nwrong\n", "agent", "auth", "set", "--app", "lf-app", "--machine", "m1"); code != exitError || !strings.Contains(errOut, "status 401") {
		t.Fatalf("bad fly token: %d %s", code, errOut)
	}
	if code, _, _ := r.run(t, "", "agent", "auth", "set", "--app", "../x", "--machine", "m1"); code != exitUsage {
		t.Fatalf("bad app: %d", code)
	}
}

func TestBringBackAndDevicesRevokeWithAdminToken(t *testing.T) {
	r := newRig(t, true)
	var mu sync.Mutex
	var deleteAuth string
	r.router.Handle("POST /v1/sessions/ses_1/bring-back", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+cliToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"session":{"sessionId":"ses_1"}}`)
	})
	r.router.Handle("POST /v1/admin-token-requests", func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(contract.AdminTokenRequest{RequestID: "atr_1", UserCode: "ABCD-EFGH", VerifyURL: "https://x/approve#atr_1", State: "pending"})
	})
	r.router.Handle("GET /v1/admin-token-requests/atr_1", func(w http.ResponseWriter, req *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.AdminTokenRequest{RequestID: "atr_1", State: "delivered", Token: "lfa_FAKE-admin"})
	})
	r.router.Handle("DELETE /v1/devices/dev_old", func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		deleteAuth = req.Header.Get("Authorization")
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	if code, out, errOut := r.run(t, "", "bring-back", "ses_1"); code != 0 || out != "switching ses_1 to this laptop\n" {
		t.Fatalf("bring-back: %d %q %q", code, out, errOut)
	}
	code, out, errOut := r.run(t, "", "devices", "revoke", "dev_old")
	if code != 0 || !strings.Contains(errOut, "ABCD-EFGH") || strings.Contains(out+errOut, "lfa_FAKE-admin") {
		t.Fatalf("revoke: %d %q %q", code, out, errOut)
	}
	mu.Lock()
	defer mu.Unlock()
	if deleteAuth != "Bearer lfa_FAKE-admin" {
		t.Fatalf("revoke used %q", deleteAuth)
	}
	entries, _ := os.ReadDir(filepath.Join(r.home, ".lunafold"))
	for _, e := range entries {
		data, _ := os.ReadFile(filepath.Join(r.home, ".lunafold", e.Name()))
		if bytes.Contains(data, []byte("lfa_")) {
			t.Fatalf("admin token written to %s", e.Name())
		}
	}
}

// `lunafold bring-back` ("Switch to laptop") lets a reply the cloud machine works on end there first
// (turn_end); --now stops it there (D-129).
func TestBringBackWaitsForTheReplyUnlessNow(t *testing.T) {
	r := newRig(t, true)
	var mu sync.Mutex
	var bodies []string
	r.router.Handle("POST /v1/sessions/ses_2/bring-back", func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		if strings.Contains(string(b), "turn_end") {
			_, _ = io.WriteString(w, `{"session":{"sessionId":"ses_2","state":"handoff","switchAtTurnEnd":true}}`)
			return
		}
		// As the router answers after a revoke now: the session moves (handoff), the reply it stopped is not shown.
		_, _ = io.WriteString(w, `{"session":{"sessionId":"ses_2","state":"handoff"}}`)
	})
	// --now reads the session first: the cloud machine works on a reply.
	r.router.Handle("GET /v1/sessions/ses_2", func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `{"sessionId":"ses_2","state":"running"}`)
	})
	r.router.Handle("POST /v1/sessions/ses_3/bring-back", func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `{"changed":false}`)
	})
	// A router before 0.1.1 ignores when and stops the reply: its session shows neither switch field.
	// A 0.1.1 router answers without switchAtTurnEnd only when the reply ended meanwhile.
	r.router.Handle("GET /v1/sessions/ses_4", func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `{"sessionId":"ses_4","state":"running"}`)
	})
	r.router.Handle("GET /v1/sessions/ses_5", func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `{"sessionId":"ses_5","state":"running","canSwitchToLaptop":true}`)
	})
	for _, id := range []string{"ses_4", "ses_5"} {
		r.router.Handle("POST /v1/sessions/"+id+"/bring-back", func(w http.ResponseWriter, req *http.Request) {
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"session":{"sessionId":"`+id+`","state":"handoff"}}`)
		})
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"ses_2"}, "switching ses_2 to this laptop when its reply ends\n"},
		{[]string{"ses_2", "--now"}, "switching ses_2 to this laptop now; its reply stops on the cloud machine and continues here\n"},
		{[]string{"ses_3"}, "ses_3 is not on the cloud machine\n"},
		{[]string{"ses_4"}, "switching ses_4 to this laptop now; its reply stops on the cloud machine and continues here\n"},
		{[]string{"ses_5"}, "switching ses_5 to this laptop\n"},
	} {
		if code, out, errOut := r.run(t, "", append([]string{"bring-back"}, c.args...)...); code != 0 || out != c.want {
			t.Fatalf("%v: %d %q %q", c.args, code, out, errOut)
		}
	}
	mu.Lock()
	if strings.Join(bodies, " ") != `{"when":"turn_end"} {"when":"now"}` {
		t.Fatalf("bodies %v", bodies)
	}
	mu.Unlock()
	for _, args := range [][]string{{"bring-back"}, {"bring-back", "ses_2", "--later"}, {"bring-back", "ses_2", "--now=yes"}} {
		if code, _, _ := r.run(t, "", args...); code != exitUsage {
			t.Fatalf("%v: %d", args, code)
		}
	}
}

func TestRunnerHealthCommand(t *testing.T) {
	notOnAPC(t, runsOnAServer)
	r := newRig(t, false)
	data := t.TempDir()
	_ = os.MkdirAll(filepath.Join(data, "state"), 0o700)
	write := func(ts int64, connected bool) {
		b, _ := json.Marshal(map[string]any{"ts": ts, "state": "ready", "routerConnected": connected, "leases": 0, "version": "0.1.0"})
		_ = os.WriteFile(filepath.Join(data, "state", "health.json"), b, 0o600)
	}
	e, out, _ := r.env("", "runner", "health")
	e.Environ = []string{"LUNAFOLD_DATA=" + data}
	write(time.Now().UnixMilli(), true)
	if code := Run(context.Background(), e); code != 0 || out.String() != "healthy\n" {
		t.Fatalf("healthy: %d %q", code, out)
	}
	// What waits there is told after it, and Docker still gets the same exit code.
	refused := "A command came that none of your computers signed. It did not run. (14:02)\n"
	for connected, want := range map[bool]string{true: "healthy\n~/dev: 3 files wait to go up.\nClaude's files: 1 is coming.\n" + refused, false: "The folder /mnt/big is missing. Connect its disk, or put the folder back, and it goes on by itself.\n" + refused} {
		out.Reset()
		spaces := `{"spaceId":"spc_1","path":"/home/luna/dev","state":"syncing","pendingUploads":3,"pendingDownloads":0}`
		if !connected {
			spaces += `,{"spaceId":"spc_2","path":"/mnt/big","state":"paused_root_missing","pendingUploads":0,"pendingDownloads":0}`
		}
		_ = os.WriteFile(filepath.Join(data, "state", "health.json"), fmt.Appendf(nil, `{"ts":%d,"state":"ready","routerConnected":%t,"agentHome":"/home/luna",
			"sync":{"spaces":[%s],"guards":[],"warnings":[],"agentFiles":[{"namespace":"agt_claude","state":"syncing","appliedSeq":1,"pendingUploads":0,"pendingDownloads":1}],"unsigned":[%q]}}`,
			time.Now().UnixMilli(), connected, spaces, strings.TrimSpace(refused)), 0o600)
		if code := Run(context.Background(), e); (code == 0) != connected || out.String() != want {
			t.Fatalf("connected %t: %d %q, want %q", connected, code, out, want)
		}
	}
	write(time.Now().Add(-time.Minute).UnixMilli(), true)
	if code := Run(context.Background(), e); code != exitError {
		t.Fatalf("stale: %d", code)
	}
	e.Args = []string{"runner", "quiet"}
	out.Reset()
	write(time.Now().UnixMilli(), true)
	if code := Run(context.Background(), e); code != exitError || out.Len() != 0 {
		t.Fatalf("not said to be quiet: %d %q", code, out)
	}
	_ = os.WriteFile(filepath.Join(data, "state", "health.json"), []byte(`{"ts":`+strconv.FormatInt(time.Now().UnixMilli(), 10)+`,"state":"ready","quiet":true}`), 0o600)
	if code := Run(context.Background(), e); code != 0 || out.String() != "quiet\n" {
		t.Fatalf("quiet: %d %q", code, out)
	}
	e.Args = []string{"runner"}
	e.Environ = []string{"LUNAFOLD_PROVIDER=fly"}
	if code := Run(context.Background(), e); code != exitError {
		t.Fatalf("runner without env: %d", code)
	}
}
