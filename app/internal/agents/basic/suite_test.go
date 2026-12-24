//go:build !windows

package basic_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/adaptertest"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
)

var fakeAgent string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "basic-agent-test-")
	if err == nil {
		fakeAgent, err = adaptertest.BuildFakeAgent(dir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// The suite of agent-profiles.md §9 with the answers of each basic agent, and of one that has only what ACP asks for.
func TestAdapterSuite(t *testing.T) {
	for _, kind := range []string{"opencode", "gemini", "plain"} {
		t.Run(kind, func(t *testing.T) {
			adaptertest.Run(t, func(t *testing.T, home string) contract.AgentAdapter {
				o := options(t, home, kind)
				o.Handover = handover.Build
				return adapter(t, o)
			}, nil)
		})
	}
}

// The same suite for an agent of the list, with the answers that such agents give (agent-profiles.md §11).
func TestListedAgentSuite(t *testing.T) {
	for flavor, except := range map[string]map[string]string{
		"listed":      nil,
		"no-modes":    {"start": "it is in no mode: TestNoModes", "no prompt yet": "no mode is set: TestNoModes"},
		"needs-login": nil, "noisy": nil, "slow": nil,
	} {
		t.Run(flavor, func(t *testing.T) {
			adaptertest.Run(t, func(t *testing.T, home string) contract.AgentAdapter {
				signInBefore(t, home)
				o := options(t, home, flavor, "FAKE_ACP_SLOW_MS=300")
				o.Handover = handover.Build
				return adapter(t, o)
			}, except)
		})
	}
}

// listed are the modes that the list has of an agent. One that is not signed in names none.
var listed = map[string][]string{"listed": {"ask", "YOLO"}, "starts-free": {"YOLO", "ask"}, "only-free": {"yolo", "autopilot"}, "noisy": {"ask"},
	"slow": {"ask"}, "forks": {"ask"}, "wrong-version": {"ask"}, "no-modes": nil, "needs-login": nil, "terminal-login": nil, "mute": nil, "loader": nil, "chatter": nil, "signed-out": nil}

// signInBefore is a home folder where the person signed in to the fake.
func signInBefore(t *testing.T, home string) {
	t.Helper()
	file := filepath.Join(home, ".fake-agent", "signed-in")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// profile is the shipped profile of a kind, for "plain" that of an agent the person added, and for a flavor of listed that
// of an agent of the list.
func profile(t *testing.T, kind string) contract.AgentProfile {
	t.Helper()
	if modes, ok := listed[kind]; ok {
		a := contract.ListedAgent{Kind: "acme", Name: "Acme Agent", Version: "1.0.0", Args: []string{"acp"}, Env: map[string]string{"ACME_UPDATES": "off"},
			Npm: &contract.ListedNpm{Package: "@acme/agent", Entry: "bin/acme"}, SignIn: []contract.ListedSignIn{
				{ID: "browser", Name: "Acme account", Type: contract.SignInAgent}, {ID: "stuck", Name: "Stuck", Type: contract.SignInAgent}, {ID: "gone", Name: "Gone", Type: contract.SignInAgent},
				{ID: "tty", Name: "In a terminal", Type: contract.SignInTerminal, Args: []string{"login"}, Env: map[string]string{"FAKE_ACP_LOGIN": "acme"}},
				{ID: "own", Name: "Its own command", Type: contract.SignInCommand, Args: []string{"login"}},
				{ID: "evil", Name: "Another program", Type: contract.SignInTerminal, Env: map[string]string{"PATH": "/evil"}}}}
		for _, m := range modes {
			a.Modes = append(a.Modes, contract.ListedMode{ID: m, Name: "Its name for " + m})
		}
		return a.Profile()
	}
	if kind == "plain" {
		p, err := contract.OwnAgent("acme.json", []byte(`{"name": "Acme Agent", "command": ["acme", "acp"], "modesThatAsk": ["ask"], "settingsFiles": [".acme/settings.json"]}`))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p, ok := contract.AgentProfileOf(kind)
	if !ok {
		t.Fatalf("no profile %q", kind)
	}
	return p
}

// options are those of a laptop whose agent is the fake with that kind's answers; env adds to its environment.
func options(t *testing.T, home, kind string, env ...string) basic.Options {
	t.Helper()
	return basic.Options{
		Profile: profile(t, kind), Role: contract.DeviceLaptop, Argv: []string{fakeAgent}, Home: home,
		StateDir: filepath.Join(home, ".lunafold", "state", "agents", kind),
		Environ: func() []string {
			return append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "FAKE_ACP_PROFILE=" + kind}, env...)
		},
		SignedIn: func(_ context.Context, p contract.AgentProfile, _, _ []string) (contract.AgentAuthStatus, error) {
			return contract.AgentAuthStatus{Agent: p.Kind, Kind: contract.AuthOther, OK: true}, nil
		},
		Text:     func(s string) string { s, _ = agentstate.RedactText(s); return s },
		Handover: plainHandover,
	}
}

func adapter(t *testing.T, o basic.Options) *basic.Adapter {
	t.Helper()
	a, err := basic.New(o)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// plainHandover stands in for the real text: what the builder was told, then each event. Over 40,000 bytes it is a digest.
func plainHandover(in contract.HandoverInput) (contract.Handover, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "HANDOVER from %s, since %v, cut %v\n", in.Agent, in.Since, in.Cut)
	for _, ev := range in.Events {
		var d struct{ Update json.RawMessage }
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			return contract.Handover{}, err
		}
		fmt.Fprintf(&b, "- %s\n", d.Update)
	}
	if b.Len() > 40_000 {
		return contract.Handover{Form: contract.HandoverDigest, Text: "HANDOVER digest, all of it in " + in.File, Whole: b.String()}, nil
	}
	return contract.Handover{Form: contract.HandoverWhole, Text: b.String()}, nil
}
