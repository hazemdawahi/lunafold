//go:build !windows

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

const typedSession = "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"

// longWait is for a machine that has too much to do: what should come is there within a moment.
const longWait = 60 * time.Second

func seen(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(longWait); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not seen: %s", what)
		}
	}
}

// hub is what the computers of this test share: the files, and who has the conversation.
type hub struct {
	files *fakes.Storage
	mu    sync.Mutex
	epoch int64
}

type typedHooks struct{ *claude.HookHandler }

func (h typedHooks) Handle(ctx context.Context, event string, in json.RawMessage, _ int64) (contract.HookReply, error) {
	return h.HookHandler.Handle(ctx, event, in)
}

// typed is a computer with the whole program as it is started by hand: its own home, its own connection, stand-ins for the
// other programs, and nothing said about sessions.
type typed struct {
	t      *testing.T
	home   string
	router *fakews.Router
	client *control.Client
	env    Env
	http   func() []string // what it asked the hub for, beside its files
}

// newTypedComputer is the computer m of a workspace, with its list of machines.
func newTypedComputer(t *testing.T, h *hub, name string, space contract.LocalSpace, m *signtest.Machine) *typed {
	t.Helper()
	home, err := os.MkdirTemp("", "lf") // short: a socket's path has little room
	if err != nil {
		t.Fatal(err)
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	bin, log := filepath.Join(home, "bin"), filepath.Join(home, "calls")
	for name, body := range map[string]string{
		"node": "echo v22.22.0",
		"npm":  `case "$1" in root) echo "$HOME/lib" ;; ls) echo '{}' ;; *) exit 1 ;; esac`,
		"claude": `case "$1" in --version) echo '2.1.400 (Claude Code)' ;; --resume) cat "$HOME"/.claude/projects/*/"$2".jsonl ;; *) exit 1 ;; esac
echo "claude ended" >> '` + log + `'`,
	} {
		writeProgramText(t, filepath.Join(bin, name), "#!/bin/sh\necho \""+name+" $*\" >> '"+log+"'\n"+body+"\n", 0o755)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_TMPDIR", filepath.Join(home, "tmp"))
	t.Setenv("LUNAFOLD_TEST_HOOKS", "1")
	t.Setenv(contract.EnvSessions, "")
	_ = os.Unsetenv(contract.EnvSessions) // t.Setenv puts it back

	c := &typed{t: t, home: home, router: fakews.New(t)}
	id := m.ID
	c.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) { w.DeviceID, w.DeviceName = id, name })
	c.router.On(contract.TypeLeaseRequest, func(m contract.Message) (any, error) {
		req := m.(*contract.LeaseRequestMsg)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.epoch++
		h.files.SetSessionLease(req.SessionID, h.epoch, id, id, "")
		at := time.Now()
		return contract.LeaseRequestResult{Lease: contract.Lease{SessionID: req.SessionID, HolderDeviceID: id, Epoch: h.epoch, Kind: req.Kind,
			Status: contract.LeaseActive, GrantedAt: at.UnixMilli(), ExpiresAt: at.Add(time.Minute).UnixMilli()}}, nil
	})
	c.router.On(contract.TypeLeaseRelease, func(m contract.Message) (any, error) {
		rel := m.(*contract.LeaseReleaseMsg)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.files.SetSessionLease(rel.SessionID, rel.Epoch, "", id, "")
		return nil, nil
	})
	var mu sync.Mutex
	var asked []string
	c.router.Handle("/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
	})
	c.http = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}

	space.Path = filepath.Join(home, "work")
	if err := os.MkdirAll(space.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	paths := config.PathsIn(filepath.Join(home, ".lunafold"))
	if err := errors.Join(paths.EnsureDirs(), os.CopyFS(paths.StateDir, os.DirFS(m.Dir))); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(paths.ConfigFile, contract.LaptopConfig{Version: 1, RouterURL: c.router.URL, DeploymentID: signtest.Workspace,
		DeviceID: id, DeviceName: name, Plan: contract.PlanFree, Spaces: []contract.LocalSpace{space},
		Agents: contract.AgentsConfig{Claude: contract.ClaudeAgentConfig{Enabled: true, AcpAdapter: config.AcpAdapterSpec,
			Executable: contract.Some(filepath.Join(bin, "claude"))}}}); err != nil {
		t.Fatal(err)
	}
	secrets := fakes.NewSecrets()
	if err := secrets.Set(t.Context(), contract.KeychainDeviceToken, "lfd_FAKE-background-token"); err != nil {
		t.Fatal(err)
	}
	// The parts of cmd/lunafold, which only it may name; its own test shows that the switch reaches the adapter there.
	parts := node.Components{
		Storage: func(node.StorageOptions) (contract.Storage, error) { return h.files.As(id, name), nil },
		Syncer:  lfsync.New, AgentSync: agentstate.New, RedactText: agentstate.RedactText,
		Adapter: func(role contract.DeviceKind, executable, configDir string) (contract.AgentAdapter, error) {
			return claude.New(claude.Options{Role: role, Executable: executable, ConfigDir: configDir, Home: home, GenerateManifest: true, BackgroundOnly: true})
		},
		Tokenizer: func(p contract.PathProfile, secrets ...string) (contract.Tokenizer, error) {
			return agentstate.NewTokenizer(p, secrets...)
		},
		Hooks: func(d node.HookDeps) (node.HookHandler, error) {
			h, err := claude.NewHookHandler(claude.HookDeps{Adapter: d.Adapter.(*claude.Adapter), Leases: d.Leases, Oracle: d.Oracle, Events: d.Events,
				Permissions: d.Permissions, Router: d.Router, Registration: d.Registration, Profile: d.Profile, DeviceName: d.DeviceName, Wrapped: d.Wrapped,
				Returning: d.Returning, Waiting: d.Waiting, Closed: d.Closed, OnAuthFailed: d.OnAuthFailed, OnReply: d.OnReply, Clock: d.Clock})
			return typedHooks{h}, err
		},
	}
	c.client = control.NewClient(paths.Socket)
	c.env = Env{Stdin: strings.NewReader(""), Environ: append(os.Environ(), "LUNAFOLD_TEST_HOOKS=1", contract.EnvAwake+"=all"), Home: home, Version: "0.1.0",
		Executable: filepath.Join(bin, "lunafold"), Components: parts, Secrets: secrets, Command: func(ctx context.Context, name string, args ...string) (string, error) {
			out, err := proc.Command(ctx, name, args...).Output()
			return string(out), err
		}}
	return c
}

// run is one command line of this computer. HOME has to be its own.
func (c *typed) run(ctx context.Context, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	env := c.env
	env.Args, env.Stdout, env.Stderr = args, &o, &e
	code = Run(ctx, env)
	return code, o.String(), e.String()
}

// start runs the daemon until the test or stop ends it.
func (c *typed) start() (stop func()) {
	c.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if code, _, errOut := c.run(ctx, "daemon"); code != 0 {
			c.t.Errorf("the daemon ended with %d: %s", code, errOut)
		}
	}()
	stop = func() {
		cancel()
		select {
		case <-ended:
		case <-time.After(longWait):
			c.t.Error("the daemon does not stop")
		}
	}
	c.t.Cleanup(stop)
	seen(c.t, "the connection", c.connected)
	return stop
}

func (c *typed) connected() bool {
	st, err := c.client.Status(context.Background())
	return err == nil && st.Router.Connected
}

// calls are how the stand-ins were called.
func (c *typed) calls() []string {
	b, _ := os.ReadFile(filepath.Join(c.home, "calls"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (c *typed) called(how string) bool {
	return slices.ContainsFunc(c.calls(), func(call string) bool { return strings.HasPrefix(call, how) })
}

// hook is what the agent's own window does at event.
func (c *typed) hook(event string, more map[string]any) contract.HookReply {
	c.t.Helper()
	in := map[string]any{"session_id": typedSession, "hook_event_name": event, "cwd": filepath.Join(c.home, "work"), "transcript_path": c.transcript()}
	for k, v := range more {
		in[k] = v
	}
	raw, err := json.Marshal(in)
	if err != nil {
		c.t.Fatal(err)
	}
	reply, err := c.client.Hook(c.t.Context(), event, raw)
	if err != nil {
		c.t.Fatalf("%s: %v", event, err)
	}
	return reply
}

func (c *typed) transcript() string {
	folder := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, filepath.Join(c.home, "work"))
	return filepath.Join(c.home, ".claude", "projects", folder, typedSession+".jsonl")
}

func writeProgramText(t *testing.T, p, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func lastState(r *fakews.Router) contract.HolderState {
	if all := fakews.OfType[*contract.SessionStateMsg](r); len(all) > 0 {
		return all[len(all)-1].State
	}
	return ""
}

// Lunafold as people get it, from end to end, with no session of its own (config.md §3): a conversation in the agent's own
// window on one computer, with its lease, its rest and a sleep, goes on in the agent's own window on the second. No agent
// is started, installed or asked for its sign-in, nothing is made for a page, and no order is taken.
func TestAConversationMovesInTheBackground(t *testing.T) {
	h := &hub{files: fakes.NewStorage("dev_hub", "hub", nil)}
	space := contract.LocalSpace{SpaceID: signtest.SpaceID, Name: "work"}
	world := signtest.New(t, contract.KindComputer, contract.KindComputer)
	a := newTypedComputer(t, h, "MacBook Air", space, world.M[0])
	project := filepath.Join(a.home, "work")
	writeProgramText(t, filepath.Join(project, "hello.txt"), "hello\n", 0o644)
	line := func(v map[string]any) string {
		v["sessionId"], v["cwd"], v["timestamp"] = typedSession, project, time.Now().UTC().Format(time.RFC3339Nano)
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	stop := a.start()

	// One prompt and its reply.
	a.hook("SessionStart", map[string]any{"source": "startup"})
	asked := line(map[string]any{"type": "user", "uuid": "u1", "entrypoint": "cli", "message": map[string]any{"role": "user", "content": "build it"}})
	writeProgramText(t, a.transcript(), asked, 0o600)
	a.hook("UserPromptSubmit", map[string]any{"prompt": "build it", "source": "user"})
	seen(t, "the running conversation", func() bool { return lastState(a.router) == contract.HolderRunning })
	if ls := fakews.OfType[*contract.LeaseRequestMsg](a.router); len(ls) == 0 || ls[len(ls)-1].Kind != contract.RunnerTUI || ls[len(ls)-1].Reason != "tui_prompt" {
		t.Errorf("the prompt asks for no lease: %+v", ls)
	}
	a.hook("PreToolUse", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "make"}, "tool_use_id": "toolu_1"})
	for _, event := range []string{"PermissionRequest", "Notification", "MessageDisplay"} { // a settings file that still names them
		if r := a.hook(event, map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "make"}, "notification_type": "permission_prompt",
			"message_id": "m", "delta": "text"}); r.Stdout != nil || r.ExitCode != 0 {
			t.Errorf("%s: %+v", event, r)
		}
	}

	// A hub that sends orders all the same, in the middle of the reply.
	epoch := func() int64 { h.mu.Lock(); defer h.mu.Unlock(); return h.epoch }()
	other := "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5c"
	lease := contract.Lease{SessionID: typedSession, HolderDeviceID: "x", Epoch: epoch + 9, Kind: contract.RunnerTUI, Status: contract.LeaseGranted,
		GrantedAt: time.Now().UnixMilli(), ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	grant := func(sid string, kind contract.RunnerKind) *contract.LeaseGrantedMsg {
		l := lease
		l.SessionID, l.Kind = sid, kind
		return &contract.LeaseGrantedMsg{Lease: l, Reason: contract.GrantPrompt, Session: contract.SessionSummary{SessionID: sid, Agent: "claude", SpaceID: space.SpaceID},
			Continuation: &contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn}}
	}
	orders := []contract.Message{
		&contract.SessionCreateMsg{RequestID: other, Agent: "claude", SpaceID: space.SpaceID, Lease: lease},
		grant(other, contract.RunnerACP), grant(typedSession, contract.RunnerTUI),
		&contract.SessionPromptMsg{SessionID: typedSession, Epoch: epoch, Prompt: contract.QueuedPrompt{PromptID: "prm_1", Content: []contract.PromptContentBlock{contract.TextBlock("go")}}},
		&contract.SessionSetModeMsg{SessionID: typedSession, Epoch: epoch, AgentModeID: "plan"},
		&contract.SessionPermissionResponseMsg{SessionID: typedSession, Epoch: epoch, RequestID: "req_1", Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"cancelled"}`)},
		&contract.SessionElicitationResponseMsg{SessionID: typedSession, Epoch: epoch, RequestID: "req_1", Response: contract.AcpCreateElicitationResponse(`{"action":"cancel"}`)},
		&contract.SessionCancelMsg{SessionID: typedSession, Epoch: epoch, Reason: "owner"},
		&contract.AgentSignInMsg{Agent: "claude", MethodID: "own_login"}, &contract.AgentSignInCancelMsg{Agent: "claude"},
	}
	for _, m := range orders {
		if err := a.router.Push(m); err != nil {
			t.Fatal(err)
		}
	}
	refused := func() (n int) {
		for _, e := range fakews.OfType[*contract.ErrorMsg](a.router) {
			if e.Code == contract.CodeNotSupported && e.ReplyTo != "" {
				n++
			}
		}
		return n
	}
	seen(t, "a no to every order", func() bool { return refused() == len(orders) })
	if s := lastState(a.router); s != contract.HolderRunning {
		t.Errorf("the orders changed the conversation: %s", s)
	}

	whole := asked + line(map[string]any{"type": "assistant", "uuid": "a1", "message": map[string]any{"id": "msg_1", "role": "assistant", "stop_reason": "end_turn",
		"content": []any{map[string]any{"type": "text", "text": "built in " + project}}}})
	writeProgramText(t, a.transcript(), whole, 0o600)
	a.hook("Stop", nil)
	seen(t, "the conversation at rest", func() bool { return lastState(a.router) == contract.HolderIdle })
	a.hook("SessionEnd", map[string]any{"reason": "prompt_input_exit"})
	seen(t, "the lease given back when the window closes", func() bool {
		all := fakews.OfType[*contract.LeaseReleaseMsg](a.router)
		return len(all) > 0 && all[0].SessionID == typedSession && !all[0].Continuation.Needed
	})
	seen(t, "the conversation at the hub", func() bool {
		return slices.ContainsFunc(fakews.OfType[*contract.SessionRegisterMsg](a.router), func(m *contract.SessionRegisterMsg) bool {
			return m.Session.SessionID == typedSession && m.Session.SpaceID == space.SpaceID && !m.Session.Behind && m.Session.StateSync == contract.StateSyncFull
		})
	})

	// Sleep and wake.
	if err := a.client.TestPower(t.Context(), contract.PowerWillSleep); err != nil {
		t.Fatal(err)
	}
	seen(t, "the sleep", func() bool { return len(fakews.OfType[*contract.PresenceSleepingMsg](a.router)) == 1 && !a.connected() })
	if err := a.client.TestPower(t.Context(), contract.PowerDidWake); err != nil {
		t.Fatal(err)
	}
	seen(t, "the wake", a.connected)
	seen(t, "the list of tools", func() bool {
		return a.called("npm root -g") && a.called("npm ls -g") && a.called("node --version")
	})

	// The second computer has the files and the conversation, with its own paths, and the agent's own command goes on there.
	b := newTypedComputer(t, h, "Mac mini", space, world.M[1])
	stopB := b.start()
	want := strings.ReplaceAll(whole, a.home, b.home)
	seen(t, "the conversation on the second computer", func() bool {
		got, _ := os.ReadFile(b.transcript())
		return string(got) == want
	})
	seen(t, "the file on the second computer", func() bool {
		got, _ := os.ReadFile(filepath.Join(b.home, "work", "hello.txt"))
		return string(got) == "hello\n"
	})
	if code, out, errOut := b.run(t.Context(), "claude", "--resume", typedSession); code != 0 || out != want || errOut != "" {
		t.Errorf("claude --resume: exit %d, %q, %q", code, out, errOut)
	}

	stopB()
	stop()
	for _, c := range []*typed{a, b} {
		for _, m := range c.router.Received() {
			switch m.(type) {
			case *contract.SessionEventsMsg, *contract.SessionEphemeralMsg, *contract.SessionCreateFailedMsg:
				t.Errorf("sent for a page: %s", m.MsgType())
			}
		}
		for _, r := range c.http() {
			if strings.Contains(r, "/events") {
				t.Errorf("asked the hub: %s", r)
			}
		}
		if h := c.router.Hellos()[0]; len(h.Agents) != 0 {
			t.Errorf("the hub is told of %+v", h.Agents)
		}
		began, ended := 0, 0
		for _, call := range c.calls() {
			switch {
			case call == "claude ended":
				ended++
			case call == "claude --version", c == b && call == "claude --resume "+typedSession:
				began++
			case strings.HasPrefix(call, "claude"), strings.HasPrefix(call, "npm") && !strings.HasPrefix(call, "npm root -g") && !strings.HasPrefix(call, "npm ls -g"):
				t.Errorf("called: %s", call)
			}
		}
		if began != ended {
			t.Errorf("%d calls of claude, and %d ended", began, ended)
		}
	}
}
