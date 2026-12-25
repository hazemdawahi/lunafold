package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The daemon keeps the owner's list: an agent that this Lunafold does not know has its reason, the hub may send one, and a
// tap for a server that this computer added opens a window for it. Another computer's server opens none.
func TestTheDaemonKeepsAgents(t *testing.T) {
	e := newEnv(t)
	if err := os.WriteFile(filepath.Join(e.paths.Root, "setup-state.json"), []byte(`{"own":{"host":"sam@gpu-box","deviceId":"dev_SERVER"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) { w.Settings.Agents = []string{"unknownagent"} })
	problem := contract.ProblemOutdated
	if runtime.GOOS == "windows" {
		problem = contract.ProblemNoBuild // Lunafold starts only Claude there, so a newer one would not help
	}
	e.start(t)
	if !e.router.WaitFor(20*time.Second, func(got []contract.Message) bool {
		return slices.ContainsFunc(got, func(m contract.Message) bool {
			s, ok := m.(*contract.DeviceStatusMsg)
			return ok && slices.ContainsFunc(s.Status.Agents, func(a contract.AgentAuthStatus) bool {
				return a.Agent == "unknownagent" && a.State == contract.AgentUnsupported && a.Problem == problem
			})
		})
	}) {
		t.Fatal("the hub does not hear why the agent is not there")
	}
	if !slices.Contains(e.router.Hellos()[0].Capabilities, contract.CapabilityAgents) {
		t.Error("the hello does not say that this daemon knows the list")
	}
	for _, device := range []string{"dev_OTHER", "dev_SERVER"} {
		if err := e.router.Push(&contract.AgentSignInMsg{Agent: "claude", MethodID: "own_login", ForDevice: &contract.AgentSignInFor{DeviceID: device, Name: "gpu-box"}}); err != nil {
			t.Fatal(err)
		}
	}
	const want = `["agent","login","claude","--on","sam@gpu-box"]` + "\n"
	got := ""
	if !e.router.WaitFor(20*time.Second, func([]contract.Message) bool {
		b, _ := os.ReadFile(filepath.Join(e.paths.RunDir, "windows.jsonl"))
		got = string(b)
		return got == want
	}) {
		t.Fatalf("windows %q", got)
	}
	// The hub hears that nothing opened for the other one, so that the page can say so (files-api.md §12.1).
	if !e.router.WaitFor(20*time.Second, func(got []contract.Message) bool {
		return slices.ContainsFunc(got, func(m contract.Message) bool {
			no, ok := m.(*contract.ErrorMsg)
			return ok && no.Code == contract.CodeInvalidRequest
		})
	}) {
		t.Error("the computer keeps to itself that it opened no window")
	}
}

func TestServerOf(t *testing.T) {
	e := newEnv(t)
	file := filepath.Join(e.paths.Root, "setup-state.json")
	for content, want := range map[string]string{
		`{"own":{"host":"sam@box","deviceId":"dev_1"}}`:          "sam@box",
		`{"own":{"host":"sam@box","deviceId":"dev_2"}}`:          "",
		`{"own":{"host":"-oProxyCommand=x","deviceId":"dev_1"}}`: "",
		`{"own":{"deviceId":"dev_1"}}`:                           "",
		`{}`:                                                     "",
		`not json`:                                               "",
	} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		host, ok := ServerOf(e.paths, "dev_1")
		if ok != (want != "") || ok && host != want {
			t.Errorf("%s: %q %v", content, host, ok)
		}
	}
	if err := os.WriteFile(file, []byte(`{"own":{"host":"sam@box"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if host, ok := ServerOf(e.paths, ""); ok {
		t.Errorf("no device id: %q", host)
	}
}
