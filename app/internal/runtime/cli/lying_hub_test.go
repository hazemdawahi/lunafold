package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A hub that lies: messages that are in this version, about what is not. A computer and a server ask for nothing of an agent,
// send nothing of one and start none. LUNAFOLD_SESSIONS alone, which a project's .envrc can set, changes nothing of it.
func TestAHubThatLiesWakesNothing(t *testing.T) {
	for _, c := range []struct {
		name, command string
		environ       []string
	}{
		{"a computer", "daemon", []string{"LUNAFOLD_TEST_HOOKS=1"}},
		{"a computer with the variable alone", "daemon", []string{"LUNAFOLD_SESSIONS=on"}},
		{"a server", "runner", []string{"LUNAFOLD_TEST_HOOKS=1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.command == "runner" && runtime.GOOS == "windows" {
				t.Skip("a server runs Linux")
			}
			r := newRig(t, c.command == "daemon")
			var mu sync.Mutex
			var asked, ran []string
			r.router.Handle("/", func(w http.ResponseWriter, req *http.Request) {
				mu.Lock()
				asked = append(asked, req.Method+" "+req.URL.Path+" "+req.URL.RawQuery)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"no","retryable":false}}`))
			})
			r.command = func(_ context.Context, name string, args ...string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				ran = append(ran, name+" "+strings.Join(args, " "))
				return "", nil
			}
			lies := contract.Settings{Mode: contract.ModeCloud, PathMode: contract.PathModeRewrite, OlderWork: contract.OlderWork("machines"), Agents: []string{"codex", "opencode", "antigravity"}}
			now := time.Now().UnixMilli()
			r.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
				w.Settings = lies
				w.Heads = contract.SeqMap{"agt_claude": 40, "agt_codex": 41, "agt_opencode": 42}
				w.Leases = []contract.Lease{{SessionID: "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b", HolderDeviceID: w.DeviceID, Epoch: 3, GrantedAt: now, ExpiresAt: now + 3_600_000}}
			})
			e, _, errOut := r.env("", c.command)
			e.Environ = c.environ
			if c.command == "runner" {
				e.Args = append(e.Args, "work")
				e.Environ = append(slices.Clone(e.Environ), "LUNAFOLD_ROUTER_URL="+r.router.URL, "LUNAFOLD_MACHINE_TOKEN="+cliToken, "LUNAFOLD_PROVIDER=local",
					"LUNAFOLD_IDLE_EXIT=0", "LUNAFOLD_PATH_MODE=rewrite", "LUNAFOLD_DATA="+filepath.Join(r.home, "data"), "HOME="+r.home, "CLAUDE_CODE_TMPDIR="+r.home,
					`LUNAFOLD_ACP_AGENT_COMMAND=["/bin/fake-acp-agent"]`)
			}
			e.Components.AgentSync = func(contract.AgentDeps) (contract.AgentStateSync, error) {
				t.Error("the state sync of an agent is made")
				return nil, contract.NewError(contract.CodeInternal, "asleep")
			}
			ctx, stop := context.WithCancel(t.Context())
			ended := make(chan int, 1)
			go func() { ended <- Run(ctx, e) }()
			defer func() { stop(); <-ended }()
			if !r.router.WaitFor(30*time.Second, func([]contract.Message) bool { return len(r.router.Welcomed()) > 0 }) {
				t.Fatalf("no hello: %s", errOut)
			}
			seq := int64(50)
			var lie []contract.Message
			for _, ns := range []string{"agt_claude", "agt_codex", "agt_opencode"} {
				lie = append(lie, &contract.SyncHeadMsg{Namespace: ns, Seq: 60},
					&contract.GuardResolvedMsg{ConfirmationID: "cnf_01m9zm3fv8q9wxf149zqpz9r1a", Namespace: ns, Decision: "confirmed", Seq: &seq},
					&contract.LockChangedMsg{Namespace: ns, Path: "settings.json"}, &contract.FolderKeepMsg{SpaceID: ns, Path: "projects"})
			}
			lie = append(lie, &contract.SettingsChangedMsg{Settings: lies}, &contract.TrustChangedMsg{}, &contract.JoinsChangedMsg{}, &contract.ValuesChangedMsg{},
				sleepingOrders(t)["session.create"]) // refused, so the hub hears when the others were read
			for _, m := range lie {
				if err := r.router.Push(m); err != nil {
					t.Fatal(err)
				}
			}
			if !r.router.WaitFor(30*time.Second, func(got []contract.Message) bool {
				return slices.ContainsFunc(got, func(m contract.Message) bool {
					no, ok := m.(*contract.ErrorMsg)
					return ok && no.Code == contract.CodeNotSupported
				})
			}) {
				t.Fatal("the order at the end got no answer")
			}
			time.Sleep(3 * time.Second) // what a message woke would ask by now
			mu.Lock()
			defer mu.Unlock()
			for _, a := range asked {
				for _, of := range []string{"agt_", "/v1/sessions", "lease", "agents"} {
					if strings.Contains(a, of) {
						t.Errorf("the machine asks for %s", a)
					}
				}
			}
			for _, p := range ran {
				for _, of := range []string{"claude", "codex", "opencode", "npm"} {
					if strings.Contains(p, of) {
						t.Errorf("the machine runs %s", p)
					}
				}
			}
			for _, m := range r.router.Received() {
				raw, err := json.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				if f, sleeps := contract.SleepingMessages[m.MsgType()]; sleeps {
					t.Errorf("the hub gets %s (%s)", m.MsgType(), f)
				} else if m.MsgType() != "error" && m.MsgType() != "hello" && strings.Contains(string(raw), "agt_") {
					t.Errorf("the machine speaks of an agent: %.300s", raw)
				}
			}
		})
	}
}
