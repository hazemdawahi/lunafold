package daemon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
)

// These tests run the daemon without sessions of our own (config.md §3).

// Doctor looks at nothing that only sessions need: not at Node.js or the adapter, no agent's sign-in, no added agent.
func TestDoctorWithoutSessions(t *testing.T) {
	for _, own := range []bool{false, true} {
		ad := fakes.NewAdapter()
		old := "0.0.1"
		ad.Auth = contract.AgentAuthStatus{Agent: "claude", OK: false, AdapterVersion: &old}
		var in DoctorInput
		in.BackgroundOnly, in.DaemonUp, in.Secrets, in.Adapter = true, true, fakes.NewSecrets(), ad
		if own {
			in.Adapter = ownChecks{Adapter: ad, checks: []contract.DoctorCheck{{ID: "claude_version", OK: true}, {ID: "claude_hooks_installed", OK: true}}}
		}
		in.Probes.Command = func(_ context.Context, name string, args ...string) (string, error) {
			t.Errorf("own %v: doctor runs %s %v", own, name, args)
			return "", errors.New("no")
		}
		got := checksByID(Doctor(t.Context(), in))
		for _, id := range []string{"node", "adapter", "agent_auth"} {
			if c, ok := got[id]; ok {
				t.Errorf("own %v: %+v", own, c)
			}
		}
		if own && (!got["claude_version"].OK || !got["claude_hooks_installed"].OK) {
			t.Errorf("claude's version and the hooks are not checked: %+v", got)
		}
	}
}

// Without a net the daemon starts, answers the hooks at once and stops. With one it says what it can do, keeps no agent,
// and sleeps and wakes.
func TestDaemonWithoutSessions(t *testing.T) {
	e := newEnv(t)
	e.opts.BackgroundOnly = true
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	reachable, _, err := config.Load(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	cut := reachable
	cut.RouterURL = "http://127.0.0.1:1" // nothing listens there
	if err := config.Save(e.paths.ConfigFile, cut); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- Run(ctx, e.opts) }()
	c := control.NewClient(e.paths.Socket)
	waitFor(t, func() bool { _, err := c.Status(ctx); return err == nil })
	for _, event := range []string{"SessionStart", "PermissionRequest", "Notification", "MessageDisplay", "SessionEnd"} {
		if rep, err := c.Hook(ctx, event, []byte(`{"session_id":"0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"}`)); err != nil || rep.ExitCode != 0 || rep.Stdout != nil {
			t.Errorf("%s: %+v, %v", event, rep, err)
		}
	}
	if st, err := c.Status(ctx); err != nil || st.Router.Connected {
		t.Errorf("status %+v, %v", st, err)
	}
	stop()
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("run: %v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the daemon did not stop without a net")
	}

	if err := config.Save(e.paths.ConfigFile, reachable); err != nil {
		t.Fatal(err)
	}
	c, _ = e.start(t)
	h := e.router.Hellos()[0]
	for _, have := range h.Capabilities {
		switch have {
		case contract.CapabilityACP, contract.CapabilityAgentMode, contract.CapabilityOwnerYes, contract.CapabilityAgents:
			t.Errorf("the hub is told of %s", have)
		}
	}
	if h.Agents == nil || len(h.Agents) != 0 {
		t.Errorf("agents %#v", h.Agents)
	}
	if err := c.TestPower(t.Context(), contract.PowerWillSleep); err != nil {
		t.Fatal(err)
	}
	if n := len(fakews.OfType[*contract.PresenceSleepingMsg](e.router)); n == 0 {
		t.Error("no presence.sleeping")
	}
	waitFor(t, func() bool { st, _ := c.Status(t.Context()); return !st.Router.Connected && !st.Awake })
	if err := c.TestPower(t.Context(), contract.PowerDidWake); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { st, _ := c.Status(t.Context()); return st.Router.Connected && st.Awake })
}

// Without the agent's settings and conversations (contracts/launch.md) doctor asks nothing about an agent.
func TestDoctorAsleepLooksAtNoAgent(t *testing.T) {
	in := DoctorInput{BackgroundOnly: true, DaemonUp: true, Secrets: fakes.NewSecrets(), Sleeping: contract.SleepingIn(nil),
		Adapter: ownChecks{Adapter: fakes.NewAdapter(), checks: []contract.DoctorCheck{{ID: "claude_version", OK: false, Severity: "error"}}}}
	in.Probes.Command = func(_ context.Context, name string, args ...string) (string, error) {
		t.Errorf("doctor runs %s %v", name, args)
		return "", errors.New("no")
	}
	var ids []string
	for _, c := range Doctor(t.Context(), in) {
		ids = append(ids, c.ID)
	}
	if got := strings.Join(ids, ","); got != "config,keychain,daemon,router" {
		t.Errorf("doctor looks at %s", got)
	}
}
