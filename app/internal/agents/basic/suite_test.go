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

// profile is the shipped profile of a kind, or for "plain" that of an agent the person added.
func profile(t *testing.T, kind string) contract.AgentProfile {
	t.Helper()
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
