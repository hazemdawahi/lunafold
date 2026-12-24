package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func validConfig() contract.LaptopConfig {
	now := time.Unix(1_800_000_000, 0)
	return contract.LaptopConfig{
		Version:      1,
		RouterURL:    "https://lunafold.example.workers.dev",
		DeploymentID: contract.NewID(contract.IDPrefixDeployment, now),
		DeviceID:     contract.NewID(contract.IDPrefixDevice, now),
		DeviceName:   "My Mac_1",
		Spaces:       []contract.LocalSpace{{SpaceID: contract.NewID(contract.IDPrefixSpace, now), Path: filepath.Join(os.TempDir(), "work"), Name: "work"}},
		Agents:       contract.AgentsConfig{Claude: contract.ClaudeAgentConfig{Enabled: true, AcpAdapter: AcpAdapterSpec}},
		Plan:         contract.PlanFree,
	}
}

func TestSaveLoadRoundTripAndModes(t *testing.T) {
	p := PathsIn(filepath.Join(t.TempDir(), ".lunafold"))
	if err := p.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := validConfig()
	if err := Save(p.ConfigFile, cfg); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 { // there TestPrivateDirsNameOnlyTheUserAndTheSystem
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	for _, d := range []string{p.Root, p.RunDir, p.StateDir, p.LogDir} {
		st, err := os.Stat(d)
		if err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", d, err, st.Mode().Perm())
		}
	}
	got, warnings, err := Load(p.ConfigFile)
	if err != nil || len(warnings) != 0 {
		t.Fatal(err, warnings)
	}
	if got.DeviceName != cfg.DeviceName || got.Spaces[0].Path != cfg.Spaces[0].Path {
		t.Fatalf("got %+v", got)
	}
}

// config.md §1, D-342: remoteSessionModes never holds a mode in which a model or nothing answers, and always holds the
// default mode; such a list is no error.
func TestRemoteModesDropTheModesThatDoNotAskAndKeepTheDefault(t *testing.T) {
	cases := []struct{ list, want []string }{
		{nil, []string{"default", "acceptEdits", "plan"}},
		{[]string{"plan"}, []string{"default", "plan"}},
		{[]string{"auto", "bypassPermissions", "dontAsk"}, []string{"default"}},
		{[]string{"acceptEdits", "auto", "default", "plan", "bypassPermissions"}, []string{"default", "acceptEdits", "plan"}},
	}
	for _, c := range cases {
		cfg := validConfig()
		cfg.RemoteSessionModes = c.list
		if err := Validate(cfg); err != nil {
			t.Errorf("%v: %v", c.list, err)
		}
		if got := RemoteModes(cfg); !slices.Equal(got, c.want) {
			t.Errorf("RemoteModes(%v) = %v, want %v", c.list, got, c.want)
		}
	}
}

// config.md §1, D-374: with no list of its own a laptop takes both modes of the owner's yes, with one only those it names,
// so a list without them keeps them off this laptop; an empty list survives a change of the file.
func TestOwnerModesFollowTheLaptopsOwnList(t *testing.T) {
	for _, c := range []struct{ list, want []string }{
		{nil, []string{"auto", "bypassPermissions"}},
		{[]string{}, nil},
		{[]string{"default", "acceptEdits", "plan"}, nil},
		{[]string{"bypassPermissions", "plan", "dontAsk"}, []string{"bypassPermissions"}},
		{[]string{"bypassPermissions", "auto"}, []string{"auto", "bypassPermissions"}},
	} {
		cfg := validConfig()
		cfg.RemoteSessionModes = c.list
		if got := OwnerModes(cfg); !slices.Equal(got, c.want) {
			t.Errorf("OwnerModes(%v) = %v, want %v", c.list, got, c.want)
		}
	}
	path := filepath.Join(t.TempDir(), "config.json")
	raw, _ := json.Marshal(validConfig())
	raw = append(raw[:len(raw)-1], `,"remoteSessionModes":[]}`...)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Update(path, func(c *contract.LaptopConfig) error { c.Plan = contract.PlanPaid; return nil }); err != nil {
		t.Fatal(err)
	}
	got, _, err := Load(path)
	if err != nil || len(OwnerModes(got)) != 0 {
		t.Fatalf("the empty list was lost: %v %v", got.RemoteSessionModes, err)
	}
}

func TestValidateRules(t *testing.T) {
	cases := map[string]func(c *contract.LaptopConfig){
		"version":         func(c *contract.LaptopConfig) { c.Version = 2 },
		"routerUrl":       func(c *contract.LaptopConfig) { c.RouterURL = "http://example.com" },
		"routerUrl slash": func(c *contract.LaptopConfig) { c.RouterURL = "https://example.com/" },
		"routerUrl path":  func(c *contract.LaptopConfig) { c.RouterURL = "https://example.com/x" },
		"deploymentId":    func(c *contract.LaptopConfig) { c.DeploymentID = "dep_x" },
		"deviceId":        func(c *contract.LaptopConfig) { c.DeviceID = "spc_01J00000000000000000000000" },
		"deviceName":      func(c *contract.LaptopConfig) { c.DeviceName = "bad/name" },
		"deviceName long": func(c *contract.LaptopConfig) { c.DeviceName = strings.Repeat("a", 33) },
		"spaces":          func(c *contract.LaptopConfig) { c.Spaces = nil },
		"space path":      func(c *contract.LaptopConfig) { c.Spaces[0].Path = "rel/path" },
		"space name":      func(c *contract.LaptopConfig) { c.Spaces[0].Name = "" },
		"overrides cap":   func(c *contract.LaptopConfig) { c.Spaces[0].NeverSyncOverrides = make([]string, 101) },
		"adapter": func(c *contract.LaptopConfig) {
			c.Agents.Claude.AcpAdapter = "@agentclientprotocol/claude-agent-acp@latest"
		},
		"executable": func(c *contract.LaptopConfig) { c.Agents.Claude.Executable = contract.Some("claude") },
		"plan":       func(c *contract.LaptopConfig) { c.Plan = "pro" },
		"logLevel":   func(c *contract.LaptopConfig) { c.LogLevel = "trace" },
	}
	for name, mutate := range cases {
		c := validConfig()
		mutate(&c)
		if err := Validate(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c := validConfig()
	c.RouterURL = "http://127.0.0.1:18301"
	if err := Validate(c); err != nil {
		t.Fatalf("loopback http rejected: %v", err)
	}
}

func TestLoadWarnsUnknownOverridesAndKeepsUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg := validConfig()
	raw, _ := json.Marshal(cfg)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m["overrides"] = map[string]any{"uploadConcurrency": 2, "leaseTtlMs": 5}
	m["futureField"] = "kept"
	raw, _ = json.Marshal(m)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	got, warnings, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "leaseTtlMs") {
		t.Fatalf("warnings %v", warnings)
	}
	if got.Overrides == nil || *got.Overrides.UploadConcurrency != 2 {
		t.Fatalf("overrides %+v", got.Overrides)
	}
	if err := Update(path, func(c *contract.LaptopConfig) error {
		c.Spaces[0].NeverSyncOverrides = append(c.Spaces[0].NeverSyncOverrides, ".env")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "futureField") || !strings.Contains(string(data), `".env"`) {
		t.Fatalf("update lost data: %s", data)
	}
	if err := Update(path, func(c *contract.LaptopConfig) error { c.Plan = "bad"; return nil }); err == nil {
		t.Fatal("invalid update accepted")
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, _, err := Load(filepath.Join(t.TempDir(), "none.json")); err == nil || !strings.Contains(err.Error(), "init") {
		t.Fatalf("err %v", err)
	}
}
