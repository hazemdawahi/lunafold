package contract

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/semver"
)

// go:embed cannot reach contracts/, so agentlist/ holds a copy of contracts/agent-list.json.
func TestAgentListCopy(t *testing.T) {
	want, err := os.ReadFile(filepath.Join(contractsDir, "agent-list.json"))
	if err != nil {
		t.Fatal(err)
	}
	if updating() {
		if err := os.WriteFile("agentlist/agent-list.json", want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if !bytes.Equal(agentListFile, want) {
		t.Errorf("agentlist/agent-list.json is not contracts/agent-list.json: look at the change, then run: cd app && LUNAFOLD_UPDATE=1 go test ./internal/contract -run AgentListCopy")
	}
}

// The rules of agent-profiles.md §11 that the schema cannot say.
func TestAgentListRules(t *testing.T) {
	var f AgentListFile
	if err := strictDecode(agentListFile, &f); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	once := func(what, value string) {
		if key := what + " " + strings.ToLower(value); seen[key] {
			t.Errorf("%s is there twice", key)
		} else {
			seen[key] = true
		}
	}
	for _, o := range f.LeftOut {
		once("registry id", o.RegistryID)
	}
	for _, p := range AgentProfiles() {
		once("kind", p.Kind)
		once("name", p.Name)
	}
	for _, a := range f.Agents {
		once("registry id", a.RegistryID)
		once("kind", a.Kind)
		once("name", a.Name)
		if (a.Npm == nil) == (a.Archives == nil) {
			t.Errorf("%s: npm or archives", a.Kind)
		}
		entries := []string{}
		if a.Npm != nil {
			entries = append(entries, a.Npm.Entry)
			if n := a.Npm.Node; n != nil && n.Before != "" && semver.Compare("v"+n.Min, "v"+n.Before) >= 0 {
				t.Errorf("%s: no version of Node.js is from %s and before %s", a.Kind, n.Min, n.Before)
			}
		}
		for system, pin := range a.Archives {
			entries = append(entries, pin.Entry)
			if strings.HasPrefix(system, "windows-") != (path.Ext(pin.Entry) == ".exe" || path.Ext(pin.Entry) == ".cmd") {
				t.Errorf("%s: %s starts %s", a.Kind, system, pin.Entry)
			}
		}
		for _, e := range entries {
			if !filepath.IsLocal(e) || path.Clean(e) != e {
				t.Errorf("%s: its program %s is not a plain path in the copy", a.Kind, e)
			}
		}
		for _, s := range a.Systems {
			if _, ok := a.Archives[s]; a.Archives != nil && !ok {
				t.Errorf("%s passed on %s and has no archive for it", a.Kind, s)
			}
		}
		for name := range a.Env {
			if MovesTheProgram(name) || HoldsAgentCredential(name) || secretName.MatchString(name) {
				t.Errorf("%s: env sets %s", a.Kind, name)
			}
		}
		for _, w := range a.SignIn {
			for name := range w.Env {
				if MovesTheProgram(name) {
					t.Errorf("%s: the sign-in %s sets %s", a.Kind, w.ID, name)
				}
			}
		}
		for _, m := range a.Modes { // that a mode asks less, somebody can have read; that it asks, only the real job says
			less := slices.Contains([]ModeAsks{"", ModeAsksCommands, ModeAsksModel, ModeAsksNever}, m.Asks)
			if !less && (a.Job == nil || a.Job.Version != a.Version) {
				t.Errorf("%s: no real job of version %s saw what its mode %s asks", a.Kind, a.Version, m.ID)
			}
		}
		if len(a.Systems) > 0 && len(a.Modes) > 0 && len(a.Profile().PhoneModes(DeviceLaptop)) == 0 {
			t.Errorf("%s: it is offered, and no session can start in one of its modes", a.Kind)
		}
		if p := a.Profile(); p.Level != AgentLevelBasic || p.Trust != nil || p.Settings != nil || p.Listed == nil || p.Kind != a.Kind {
			t.Errorf("%s: its profile is %+v", a.Kind, p)
		}
	}
}

func TestListedAgent(t *testing.T) {
	a := ListedAgent{
		Kind: "acme", Name: "Acme CLI", Version: "1.0.0", Args: []string{"--acp"}, Npm: &ListedNpm{Package: "@acme/agent", Entry: "bin/acme"},
		Modes: []ListedMode{{ID: "code", Name: "Code", Asks: ModeAsksCommands}, {ID: "write", Name: "Write"}, {ID: "ask", Name: "Ask", Asks: ModeAsksChanges},
			{ID: "pilot", Name: "Autopilot"}, {ID: "YOLO", Name: "Fast"}, {ID: "free", Name: "Free", Asks: ModeAsksNever}, {ID: "judge", Name: "Judge", Asks: ModeAsksModel},
			{ID: "accept-edits", Name: "Work"}, {ID: "accept_edits", Name: "Work"}, {ID: "dont-ask", Name: "Quiet"}},
	}
	p := a.Profile()
	// The mode that was seen to ask comes first, one that is known to ask less last, and none that nobody answers in is there.
	if got := p.PhoneModes(DeviceMachine); !slices.Equal(got, []string{"ask", "write", "code"}) || len(p.Modes) != 3 || p.WithoutModes() {
		t.Errorf("modes %v", p.Modes)
	}
	if m, _ := p.Mode("write"); m.Asks.Owner() {
		t.Error("a mode counts as one that asks, and nobody saw it")
	}
	if p.Modes[0].Name != "Ask me" || p.Modes[1].Name != "Write" {
		t.Errorf("the names are %v", p.Modes)
	}
	a.Modes = a.Modes[3:]
	if p := a.Profile(); len(p.PhoneModes(DeviceLaptop)) != 0 || p.WithoutModes() {
		t.Error("an agent whose every mode asks nobody can start")
	}
	a.Modes = nil
	if !a.Profile().WithoutModes() || p.PickerName != "Acme CLI" {
		t.Error("an agent without modes")
	}
	if got := a.Command(); got != "@acme/agent --acp" {
		t.Errorf("command %q", got)
	}
	for entry, system := range map[string]string{"acme/acme.exe": "windows-x64", "acme-linux-arm64": "linux-arm64", "acme-windows-amd64.exe": "windows-x64", "acme": "darwin-x64"} {
		a.Npm, a.Archives, a.Args = nil, map[string]ListedArchive{system: {Entry: entry}}, []string{"acp"}
		if got := a.Command(); got != "acme acp" {
			t.Errorf("command %q for %s", got, entry)
		}
	}
	for _, c := range []struct{ version, says, said, other string }{
		{"1.0.0", "", "v1.0.0 (stable)", ""}, {"1.0.0", "", "", ""}, {"1.0.0", "", "the latest", ""}, {"1.0.0", "", "1.0.1", "1.0.1"}, {"1.0.0", "", "1.0.0-beta.1", "1.0.0-beta.1"},
		{"1.0.73+18.e6", "", "1.0.73+18.e6", ""}, {"4327.12.0", "", "26.12.2 (4327.12)", "26.12.2"}, {"4327.12.0", "26.12.2", "26.12.2 (4327.12)", ""}, {"4327.12.0", "26.12.2", "4327.12.0", "4327.12.0"},
	} {
		if got := (ListedAgent{Version: c.version, Says: c.says}).OtherVersion(c.said); got != c.other {
			t.Errorf("version %s says %q: %q, want %q", c.version, c.said, got, c.other)
		}
	}
	for _, name := range strings.Fields("PATH Path HOME BROWSER NODE_OPTIONS http_proxy LD_PRELOAD BUN_OPTIONS GIT_EDITOR VISUAL ACME_BASE_URL ACME_CONFIG_DIR NODE_EXTRA_CA_CERTS PYTHONPATH LUNAFOLD_X") {
		if !MovesTheProgram(name) {
			t.Errorf("%s may be set", name)
		}
	}
	for _, name := range strings.Fields("GITLAB_DUO_UPDATE_CHECK ACME_LOGIN QWEN_ACP_TERMINAL_AUTH ACME_NO_BROWSERS PATHS") {
		if MovesTheProgram(name) {
			t.Errorf("%s may not be set", name)
		}
	}
	if got := []string{AgentSystem("darwin", "amd64"), AgentSystem("linux", "arm64")}; !slices.Equal(got, []string{"darwin-x64", "linux-arm64"}) {
		t.Errorf("systems %v", got)
	}
	for _, a := range knownAgents() {
		if AgentName(a.Kind) != a.Name {
			t.Errorf("%s is called %s", a.Kind, AgentName(a.Kind))
		}
	}
	for _, a := range AgentList() {
		if len(a.Systems) == 0 {
			t.Errorf("%s is offered and passed nowhere", a.Kind)
		}
	}
}
