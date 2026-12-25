package node

import (
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Every agent has a state sync and a state folder of its own, one that comes later too, and only the first one gets the
// program, the config folder and the credential of the device's settings.
func TestMoreAgents(t *testing.T) {
	folders := map[string]string{}
	states := map[string]*fakes.AgentState{}
	agent := func(kind string) *fakes.Adapter {
		ad := fakes.NewAdapter()
		ad.KindValue = kind
		return ad
	}
	n, p := newNode(t, func(c *Config) {
		c.Executable, c.ConfigDir = "/opt/claude", "/Users/sam/.claude-work"
		c.Spawn = func(o contract.SpawnOptions) (contract.SpawnOptions, error) {
			o.Credential = &contract.AgentCredential{Kind: contract.AuthAPIKey, Value: "not a real key"}
			return o, nil
		}
		first := c.Components.AgentSync
		c.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) {
			kind := d.Adapter.Kind()
			folders[kind] = d.StateDir
			if kind == "claude" {
				return first(d)
			}
			states[kind] = fakes.NewAgentState()
			return states[kind], nil
		}
		c.Components.Agents = func(AdapterOptions) ([]contract.AgentAdapter, error) {
			return []contract.AgentAdapter{agent("early")}, nil
		}
	})
	started := func(st *fakes.AgentState) bool {
		calls := st.Calls()
		return len(calls) == 1 && calls[0].Method == "Start"
	}
	if err := n.StartSync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := n.AddAgent(agent("late")); err != nil {
		t.Fatal(err)
	}
	if !started(p.agent) || !started(states["early"]) || !started(states["late"]) {
		t.Error("a state sync does not run")
	}
	dir := n.cfg.StateDir
	if folders["claude"] != dir || folders["early"] != filepath.Join(dir, "agents", "early") || folders["late"] != filepath.Join(dir, "agents", "late") {
		t.Errorf("state folders %v", folders)
	}

	if o, err := n.spawnOptions("claude", "s1", "/x", true); err != nil || o.Untrusted || o.Credential == nil || o.Executable == "" || o.ConfigDir == "" {
		t.Errorf("the first agent starts with %+v, %v", o, err)
	}
	if o, err := n.spawnOptions("late", "s1", "/x", false); err != nil || !o.Untrusted || o.Credential != nil || o.Executable != "" || o.ConfigDir != "" {
		t.Error("another agent got what belongs to the first one")
	}

	if err := n.RemoveAgent("late"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-states["late"].Stopped():
	default:
		t.Error("the state sync of the removed agent still runs")
	}
	if err := n.AddAgent(agent("retired")); err != nil {
		t.Fatal(err)
	}
	if err := n.RetireAgent("retired"); err != nil {
		t.Fatal(err)
	}
	if _, here := n.Engine.AdapterOf("retired"); here {
		t.Error("the agent that the owner removed is still here")
	}
	n.stopSync()
	select {
	case <-states["early"].Stopped():
	default:
		t.Error("a state sync outlived the stop")
	}
}
