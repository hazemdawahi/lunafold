package main

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/cli"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// told is what the environment said to the adapter of `hooks install`, the daemon and the runner.
func told(t *testing.T, ad contract.AgentAdapter, err error) bool {
	t.Helper()
	a, ok := ad.(*claude.Adapter)
	if err != nil || !ok {
		t.Fatalf("adapter %T, %v", ad, err)
	}
	return reflect.ValueOf(a).Elem().FieldByName("opts").FieldByName("BackgroundOnly").Bool()
}

// LUNAFOLD_SESSIONS reaches the adapter by both ways that build one, and `hooks install` writes the hooks that serve only
// sessions of our own with on alone (config.md §3, agents.md §4.1).
func TestTheSwitchReachesTheAdapter(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows
	t.Setenv("PATH", t.TempDir()) // no agent
	settings := filepath.Join(home, ".claude", "settings.json")
	for _, dir := range []string{filepath.Dir(settings), filepath.Join(home, ".lunafold")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	if err := config.Save(filepath.Join(home, ".lunafold", "config.json"), contract.LaptopConfig{Version: 1, RouterURL: "https://hub.example",
		DeploymentID: contract.NewID(contract.IDPrefixDeployment, now), DeviceID: contract.NewID(contract.IDPrefixDevice, now), DeviceName: "Mac",
		Plan: contract.PlanFree, Spaces: []contract.LocalSpace{{SpaceID: contract.NewID(contract.IDPrefixSpace, now), Path: filepath.Join(home, "work"), Name: "work"}},
		Agents: contract.AgentsConfig{Claude: contract.ClaudeAgentConfig{Enabled: true, AcpAdapter: config.AcpAdapterSpec}}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUNAFOLD_TEST_HOOKS", "1")
	t.Setenv(contract.EnvAwake, "all") // `hooks install` sleeps else
	for _, value := range []string{"on", "", "ON", "absent"} {
		t.Setenv(contract.EnvSessions, value)
		if value == "absent" {
			_ = os.Unsetenv(contract.EnvSessions) // t.Setenv puts it back
		}
		want := value != "on"
		c := components()
		ad, err := c.AgentAdapter(node.AdapterOptions{Role: contract.DeviceMachine, Home: home})
		if got := told(t, ad, err); got != want {
			t.Errorf("%q: a machine's adapter has BackgroundOnly %v", value, got)
		}

		if err := os.WriteFile(settings, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var built []bool
		real := c.Adapter
		c.Adapter = func(role contract.DeviceKind, executable, configDir string) (contract.AgentAdapter, error) {
			ad, err := real(role, executable, configDir)
			built = append(built, told(t, ad, err))
			return ad, err
		}
		var errOut strings.Builder
		if code := cli.Run(t.Context(), cli.Env{Args: []string{"hooks", "install"}, Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: &errOut,
			Environ: os.Environ(), Home: home, Version: "0.1.0", Executable: filepath.Join(home, "lunafold"), Components: c, Secrets: fakes.NewSecrets()}); code != 0 {
			t.Fatalf("%q: hooks install: %d %s", value, code, &errOut)
		}
		if !reflect.DeepEqual(built, []bool{want}) {
			t.Errorf("%q: hooks install builds adapters with BackgroundOnly %v", value, built)
		}
		b, err := os.ReadFile(settings)
		if err != nil {
			t.Fatal(err)
		}
		for event, always := range map[string]bool{"SessionStart": true, "UserPromptSubmit": true, "PreToolUse": true, "Stop": true, "StopFailure": true,
			"SessionEnd": true, "Interrupt": true, "PermissionRequest": false, "Notification": false, "MessageDisplay": false} {
			if got := strings.Contains(string(b), `"`+event+`"`); got != (always || value == "on") {
				t.Errorf("%q: hooks install wrote %s: %v\n%s", value, event, got, b)
			}
		}
	}
}
