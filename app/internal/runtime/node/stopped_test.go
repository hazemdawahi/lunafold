package node

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// stubborn is an agent in a long command: neither the cancel nor its closed input ends it, only SIGKILL.
type stubborn struct{ *fakes.Process }

func (p stubborn) Stdin() io.WriteCloser { return keptOpen{p.Process.Stdin()} }

type keptOpen struct{ io.Writer }

func (keptOpen) Close() error { return nil }

// stopSyncer notes whether the agent still lived when the file sync stopped.
type stopSyncer struct {
	*fakes.Syncer
	agent *fakes.Process
	mu    sync.Mutex
	early bool
}

func (s *stopSyncer) Stop(ctx context.Context) error {
	if !s.agent.Exited() {
		s.mu.Lock()
		s.early = true
		s.mu.Unlock()
	}
	return s.Syncer.Stop(ctx)
}

// A device that the router will not serve again ends its sessions first (modes.md §5.5, D-406): when Run returns,
// no agent lives, and the file sync, which stops after them, has heard until when they could write.
func TestStoppedForGoodEndsEveryAgent(t *testing.T) {
	const sid = "0198c0de-0000-7000-8000-00000000000a"
	// The connection that runs the reply is closed with drop, every later one with code after its hello: a close code
	// can get lost with its connection.
	none := func(*contract.DeviceHelloMsg) contract.Message { return &contract.PongMsg{} }
	for _, c := range []struct {
		name       string
		drop, code websocket.StatusCode
		answer     func(*contract.DeviceHelloMsg) contract.Message
		want       wsclient.StopReason
	}{
		{"its token was revoked", contract.CloseUnauthorized, contract.CloseUnauthorized, none, wsclient.StopUnauthorized},
		{"it is refused", contract.CloseForbidden, contract.CloseForbidden, none, wsclient.StopForbidden},
		{"its protocol is too old", contract.CloseUnsupportedVersion, contract.CloseUnsupportedVersion, none, wsclient.StopUnsupportedVersion},
		{"another process took its place three times", contract.CloseReplaced, contract.CloseReplaced, none, wsclient.StopDuplicateInstance},
		{"it is a copy of another computer", contract.CloseGoingAway, contract.CloseForbidden, func(h *contract.DeviceHelloMsg) contract.Message {
			return &contract.DeviceCopiedMsg{ReplyTo: h.ID, DeviceName: "MacBook"}
		}, wsclient.StopDuplicateInstance},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			proc := fakes.NewProcess(4242)
			t.Cleanup(func() { proc.Exit(nil) })
			ss := &stopSyncer{agent: proc}
			n, p := newNode(t, func(cfg *Config) {
				cfg.Spaces = func() []contract.LocalSpace {
					return []contract.LocalSpace{{SpaceID: "spc_1", Path: root, Name: "proj"}}
				}
				cfg.Timing = engine.Timing{AcpCancelWait: 100 * time.Millisecond, AgentExitWait: 100 * time.Millisecond, KillGrace: 100 * time.Millisecond}
				mk := cfg.Components.Syncer
				cfg.Components.Syncer = func(d contract.SyncDeps) (contract.Syncer, error) {
					s, err := mk(d)
					ss.Syncer = s.(*fakes.Syncer)
					return ss, err
				}
			})
			p.adapter.SpawnFunc = func(_ context.Context, o contract.SpawnOptions) (contract.AgentProcess, error) {
				fakes.NewACPAgent(proc).AddSession(sid, o.Cwd)
				return stubborn{proc}, nil
			}
			done := make(chan error, 1)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go func() { done <- n.Run(ctx) }()
			waitWelcomed(t, n)
			if err := n.StartSync(ctx); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UnixMilli()
			push := func(m contract.Message) {
				t.Helper()
				if err := p.router.Push(m); err != nil {
					t.Fatal(err)
				}
			}
			push(&contract.LeaseGrantedMsg{Reason: contract.GrantPrompt,
				Lease:   contract.Lease{SessionID: sid, HolderDeviceID: "dev_01test", Epoch: 2, Kind: contract.RunnerACP, Status: contract.LeaseGranted, GrantedAt: now, ExpiresAt: now + 60_000},
				Session: contract.SessionSummary{SessionID: sid, Agent: "claude", SpaceID: "spc_1", Cwd: ""}})
			eventually(t, "the session here", func() bool { return reported(p, sid, contract.HolderIdle) })
			push(&contract.SessionPromptMsg{SessionID: sid, Epoch: 2, Prompt: contract.QueuedPrompt{PromptID: "prm_1", QueuedAt: now, State: "delivering",
				Content: []contract.PromptContentBlock{contract.TextBlock("fake:hang")}, From: contract.PromptSource{Kind: "web_session", ID: "ws_1"}}})
			eventually(t, "a running reply", func() bool { return reported(p, sid, contract.HolderRunning) })

			p.router.Refuse(func(h *contract.DeviceHelloMsg) (contract.Message, websocket.StatusCode) { return c.answer(h), c.code })
			p.router.Drop(c.drop)
			select {
			case err := <-done:
				var stop *wsclient.StopError
				if !errors.As(err, &stop) || stop.Reason != c.want {
					t.Fatalf("Run: %v, want %s", err, c.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Run did not return")
			}
			if !proc.Exited() {
				t.Fatal("Run returned while an agent still ran")
			}
			if st := n.Status().Router; st.Connected || !st.Stopped || st.LastError == nil || string(st.LastError.Code) != string(c.want) {
				t.Fatalf("the status says %+v, last error %+v", st, st.LastError)
			}
			ss.mu.Lock()
			early := ss.early
			ss.mu.Unlock()
			if calls := ss.LeaseLost; early || len(calls) != 2 || !calls[0].Until.IsZero() || calls[1].Until.IsZero() {
				t.Fatalf("the file sync stopped before the agent: %v; it heard %+v, want one call while the agent may write and one with its end", early, calls)
			}
		})
	}
}

// reported tells whether the device sent state for sid.
func reported(p *parts, sid string, state contract.HolderState) bool {
	for _, m := range p.router.Received() {
		if s, ok := m.(*contract.SessionStateMsg); ok && s.SessionID == sid && s.State == state {
			return true
		}
	}
	return false
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// hello.bootId names the running system (stream.md §4.1, D-403): the same for every process on it, another one on
// another system, and on a server another one per container, since containers share the kernel of their computer.
func TestBootID(t *testing.T) {
	const child = "LUNAFOLD_BOOT_ID_CHILD"
	if os.Getenv(child) != "" {
		_, _ = os.Stdout.WriteString("bootId=" + BootID(contract.DeviceMachine) + "\n")
		return
	}
	laptop, machine := BootID(contract.DeviceLaptop), BootID(contract.DeviceMachine)
	if contract.HostOS() == contract.OSWindows {
		if laptop != "" { // stream.md §4.1: the hub then takes the newest process
			t.Fatalf("a PC has a boot id now, %q: the checks below are for it too", laptop)
		}
		return
	}
	for _, id := range []string{laptop, machine} {
		if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) {
			t.Fatalf("boot id %q", id)
		}
	}
	if laptop == machine {
		t.Fatal("a machine's boot id leaves out its host name")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBootID$")
	cmd.Env = append(os.Environ(), child+"=1")
	out, err := cmd.Output()
	if err != nil || !strings.Contains(string(out), "bootId="+machine+"\n") {
		t.Fatalf("another process says %q (%v), want %s", out, err, machine)
	}

	t.Setenv(TestBootIDEnv, "another-system")
	if BootID(contract.DeviceMachine) != machine {
		t.Fatal(TestBootIDEnv + " counts without the test hooks")
	}
	t.Setenv(control.TestHooksEnv, "1")
	if other := BootID(contract.DeviceMachine); other == machine || other != BootID(contract.DeviceMachine) {
		t.Fatalf("another system has the boot id %q, this one %q", other, machine)
	}

	n, p := newNode(t, nil)
	run(t, n)
	waitWelcomed(t, n)
	if h := p.router.Hellos()[0]; h.BootID != BootID(contract.DeviceLaptop) {
		t.Fatalf("hello.bootId %q", h.BootID)
	}
}
