package contract

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/semver"
)

// updateHint is how the files that a test of this package keeps are written again.
const updateHint = "look at the change, then run: cd app && LUNAFOLD_UPDATE=1 go test ./internal/contract -run 'AgentProfileCopies|AgentNames'"

func updating() bool { return os.Getenv("LUNAFOLD_UPDATE") == "1" }

// go:embed cannot reach contracts/, so agentprofiles/ holds copies of contracts/agent-profiles/*.json.
func TestAgentProfileCopies(t *testing.T) {
	want, got := map[string][]byte{}, map[string][]byte{}
	for dir, files := range map[string]map[string][]byte{filepath.Join(contractsDir, "agent-profiles"): want, "agentprofiles": got} {
		names, err := filepath.Glob(filepath.Join(dir, "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range names {
			if files[filepath.Base(f)], err = os.ReadFile(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	if updating() {
		for name, raw := range want {
			if err := os.WriteFile(filepath.Join("agentprofiles", name), raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	for name, raw := range want {
		if !bytes.Equal(got[name], raw) {
			t.Errorf("agentprofiles/%s is not contracts/agent-profiles/%s: %s", name, name, updateHint)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d copies of %d profiles", len(got), len(want))
	}
}

// The rules of agent-profiles.md that the schema cannot say (contracts/ts checks the four files against the schema).
func TestAgentProfiles(t *testing.T) {
	ps := AgentProfiles()
	if len(ps) != 4 || ps[0].Kind != "claude" {
		t.Fatalf("%d profiles, the first is %q", len(ps), ps[0].Kind)
	}
	for i, p := range ps {
		t.Run(p.Kind, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(contractsDir, "agent-profiles", p.Kind+".json"))
			if err != nil {
				t.Fatal("the file is not named after the kind: ", err)
			}
			if err := strictDecode(raw, &AgentProfile{}); err != nil {
				t.Fatal(err)
			}
			if p.Order != int64(i+1) {
				t.Errorf("order %d at place %d", p.Order, i+1)
			}
			// Only what a real account or another system can show may still be open. What it may do without its owner never is.
			for _, g := range p.NotProved {
				if p.Shown && !slices.Contains([]string{"acp", "sessions", "signIn.ways", "settings.laptop"}, g.Field) {
					t.Errorf("shown with %s not proved", g.Field)
				}
			}
			if p.On() != (p.Kind == "claude") {
				t.Errorf("on without an Add: %v", p.On())
			}
			if semver.Compare("v"+p.Find.MinVersion, "v"+p.Find.TestedUpTo) > 0 {
				t.Errorf("minVersion %s, testedUpTo %s", p.Find.MinVersion, p.Find.TestedUpTo)
			}
			checkModes(t, p)
			checkSignIn(t, p)
			checkPins(t, p)
			checkFiles(t, p)
			checkSources(t, p, decodeAny(t, raw).(map[string]any))
		})
	}
}

// D-463: a list holds only modes in which the owner answers, and a session starts in the one that asks the most.
func checkModes(t *testing.T, p AgentProfile) {
	for i, m := range p.Modes {
		if j := slices.IndexFunc(p.Modes, func(o ProfileMode) bool { return o.ID == m.ID }); j != i {
			t.Errorf("mode %s twice", m.ID)
		}
	}
	unproved := slices.ContainsFunc(p.NotProved, func(g ProfileGap) bool { return g.Field == "modes" })
	for _, on := range []DeviceKind{DeviceLaptop, DeviceMachine} {
		list := p.PhoneModes(on)
		if unproved && len(list) > 0 {
			t.Errorf("%s: modes are not proved, and the phone has %v", on, list)
		}
		for i, id := range list {
			m, ok := p.Mode(id)
			if !ok || !m.Asks.Owner() || (i == 0 && m.Asks != ModeAsksChanges) {
				t.Errorf("%s: %q at place %d of the phone's modes asks %q", on, id, i+1, m.Asks)
			}
		}
	}
}

// D-470: a key goes only into a variable that is a secret everywhere, and no field takes a plan's token.
func checkSignIn(t *testing.T, p AgentProfile) {
	for _, w := range p.SignIn.Ways {
		if w.Way != "api_key" {
			continue
		}
		if !slices.Contains(p.SignIn.SecretEnv, w.Env) {
			t.Errorf("%s is not in secretEnv", w.Env)
		}
		if strings.Contains(w.Env, "TOKEN") || strings.Contains(w.Env, "OAUTH") {
			t.Errorf("%s holds a plan's token, not a key", w.Env)
		}
		// as it is, and with what a paste brings along
		for _, plan := range []string{"sk-ant-oat01-x", "sk-ant-ort01-x", " sk-ant-oat01-x", "\nsk-ant-oat01-x", `"sk-ant-oat01-x"`, "TOKEN=sk-ant-oat01-x", "sk-ant-oat01-x\n", ""} {
			if w.Takes(plan) {
				t.Errorf("%s takes %q", w.Env, plan)
			}
		}
		if w.Prefix != "" && !w.Takes(w.Prefix+"x") {
			t.Errorf("%s refuses its own maker's keys", w.Env)
		}
	}
	if p.Level == AgentLevelBasic && p.SignIn.Status == nil && !slices.ContainsFunc(p.SignIn.Ways, func(w ProfileSignInWay) bool { return w.Way == "api_key" }) {
		t.Error("no status command and no key: nobody can tell whether it is signed in")
	}
}

// D-461: every program Lunafold installs is pinned, by a committed lockfile or by a checksum.
func checkPins(t *testing.T, p AgentProfile) {
	for field, pin := range map[string]*ProfileNpmPin{"acp": p.ACP.Adapter, "install.machine": p.Install.Machine.Npm} {
		if pin == nil {
			continue
		}
		if pin.Lockfile == "" {
			if !slices.ContainsFunc(p.NotProved, func(g ProfileGap) bool { return g.Field == field }) {
				t.Errorf("%s %s has no lockfile, and notProved does not say so", field, pin.Package)
			}
			continue
		}
		var lock struct {
			Packages map[string]struct{ Version, Integrity string }
		}
		readJSON(t, filepath.Join(contractsDir, "..", filepath.FromSlash(pin.Lockfile), "package-lock.json"), &lock)
		if got := lock.Packages["node_modules/"+pin.Package]; got.Version != pin.Version || got.Integrity != pin.Integrity {
			t.Errorf("%s %s: the profile has %s %s, %s has %s %s", field, pin.Package, pin.Version, pin.Integrity, pin.Lockfile, got.Version, got.Integrity)
		}
	}
	var pinned []string // one with archives runs where it has one, any other where Node.js does
	if p.Install.Machine.Archives != nil {
		pinned = append(slices.Sorted(maps.Keys(p.Install.Laptop.Archives)), "linux-arm64", "linux-x64")
	}
	if !slices.Equal(p.Systems, pinned) {
		t.Errorf("it says that it runs on %v, and its archives are for %v", p.Systems, pinned)
	}
	for _, on := range []DeviceKind{DeviceLaptop, DeviceMachine} {
		d, text, ok := p.SettingsFor(on)
		if ok != (p.Settings != nil) || (ok && !json.Valid(text)) {
			t.Errorf("%s: settings %q", on, text)
		}
		// D-464: on a laptop never a file of the person or of root.
		for file := range p.SettingsFiles(on) {
			if on == DeviceLaptop && (d.HomeEnv == "" || strings.HasPrefix(file, "/") || strings.HasPrefix(file, "~")) {
				t.Errorf("the laptop's settings file %s is not in a home of Lunafold's own", file)
			}
			if on == DeviceMachine && !strings.HasPrefix(file, "/") {
				t.Errorf("the machine's settings file %s is not root's", file)
			}
		}
		if on == DeviceMachine && len(d.StateEnv) > 0 {
			t.Errorf("%v is in root's folder, where the agent cannot write", d.StateEnv)
		}
		if ok && (p.Settings.Rules == "") != (d.RulesFile == "") {
			t.Errorf("%s: its rules and their file %q do not go together", on, d.RulesFile)
		}
	}
}

// D-466: no file is synced against git's rules that the never-synced list keeps back.
func checkFiles(t *testing.T, p AgentProfile) {
	for _, pat := range p.ProjectFiles.ForceInclude {
		if sample := strings.ReplaceAll(pat, "**", "x"); IsNeverSynced(sample) || IsNeverSynced("app/"+sample) {
			t.Errorf("forceInclude %s is on the never-synced list", pat)
		}
	}
	if p.Shown {
		for _, pat := range p.ProjectFiles.Protect {
			if !slices.Contains(ProtectedPatterns, pat) {
				t.Errorf("shown, and %s is not on the protected list", pat)
			}
		}
	}
}

// D-460: every value names a public source, or is on the list of what is not proved.
func checkSources(t *testing.T, p AgentProfile, raw map[string]any) {
	// Lunafold's own choices and words
	own := []string{"kind", "order", "level", "shown", "phone", "about", "page", "systems", "note", "models", "sources", "notProved"}
	covers := func(field, at string) bool { return at == field || strings.HasPrefix(at, field+".") }
	var walk func(v any, at string)
	walk = func(v any, at string) {
		if m, ok := v.(map[string]any); ok && at != "settings.value" && !strings.HasSuffix(at, ".add") {
			for k, sub := range m {
				walk(sub, strings.TrimPrefix(at+"."+k, "."))
			}
			return
		}
		named := slices.Clone(own)
		for _, s := range p.Sources {
			named = append(named, s.Fields...)
		}
		for _, g := range p.NotProved {
			named = append(named, g.Field)
		}
		if !slices.ContainsFunc(named, func(f string) bool { return covers(f, at) }) {
			t.Errorf("%s has no source, and notProved does not name it", at)
		}
	}
	walk(raw, "")
	exists := func(field string) bool {
		var v any = raw
		for _, k := range strings.Split(field, ".") {
			m, _ := v.(map[string]any)
			sub, ok := m[k]
			if !ok {
				return false
			}
			v = sub
		}
		return true
	}
	for _, s := range p.Sources {
		for _, f := range s.Fields {
			if !exists(f) {
				t.Errorf("source %s names the field %s, which is not there", s.URL, f)
			}
		}
	}
	for _, g := range p.NotProved {
		if !exists(g.Field) {
			t.Errorf("notProved names the field %s, which is not there", g.Field)
		}
	}
}

// Codex's profile says what its adapter does (agents.md §8), until the adapter reads the profile.
func TestCodexProfile(t *testing.T) {
	p, ok := AgentProfileOf("codex")
	if !ok {
		t.Fatal("no profile")
	}
	if p.Find.MinVersion != CodexMinVersion || p.ACP.Adapter.Version != CodexAcpVersion {
		t.Errorf("profile %s and %s, config.md §9 %s and %s", p.Find.MinVersion, p.ACP.Adapter.Version, CodexMinVersion, CodexAcpVersion)
	}
	if p.Level != AgentLevelFull || p.Shown {
		t.Errorf("level %s, shown %v", p.Level, p.Shown)
	}
	for _, w := range p.SignIn.Ways { // codex-acp would store the key in the owner's own auth.json
		if w.Way == "api_key" && slices.Contains(w.On, DeviceLaptop) {
			t.Error("a laptop offers a key")
		}
	}
}

// Claude's profile says what today's code does, until the code reads the profile.
func TestClaudeProfile(t *testing.T) {
	p, _ := AgentProfileOf("claude")
	if p.ACP.Adapter.Version != ClaudeAgentAcpVersion || p.Find.MinVersion != ClaudeCodeMinVersion || p.Find.TestedUpTo != p.Install.Machine.Npm.Version {
		t.Errorf("adapter %s, floor %s, tested up to %s", p.ACP.Adapter.Version, p.Find.MinVersion, p.Find.TestedUpTo)
	}
	if !slices.Equal(p.Phone.Laptop, DefaultRemoteSessionModes) || !slices.Equal(p.Phone.Machine, DefaultRemoteSessionModes) || p.Phone.Laptop[0] != DefaultSessionMode {
		t.Errorf("phone %+v", p.Phone)
	}
	for _, m := range p.Modes {
		if m.Asks.Owner() == slices.Contains(NeverRemoteSessionModes, m.ID) {
			t.Errorf("mode %s asks %q", m.ID, m.Asks)
		}
	}
	for _, id := range append(slices.Clone(DefaultRemoteSessionModes), OwnerYesModes...) {
		if m, _ := p.Mode(id); m.Name != SessionModeName(id) {
			t.Errorf("mode %s is %q in the profile and %q on the screens", id, m.Name, SessionModeName(id))
		}
	}
	if AgentName("claude") != "Claude Code" || AgentName("nobody") != "nobody" {
		t.Error("AgentName")
	}
}

func TestSettingsFor(t *testing.T) {
	p, _ := AgentProfileOf("opencode")
	d, text, ok := p.SettingsFor(DeviceMachine)
	var got map[string]json.RawMessage
	if !ok || d.File != "/etc/opencode/opencode.json" || json.Unmarshal(text, &got) != nil {
		t.Fatalf("%+v %v %s", d, ok, text)
	}
	if !strings.Contains(string(got["policies"]), "plugin.use") || !strings.Contains(string(got["permissions"]), "subagent") {
		t.Errorf("a machine's settings lack the value or what a machine adds: %s", text)
	}
	if _, laptop, _ := p.SettingsFor(DeviceLaptop); strings.Contains(string(laptop), "plugin.use") {
		t.Error("a laptop got what a machine adds")
	}
	claude, _ := AgentProfileOf("claude")
	if _, _, ok := claude.SettingsFor(DeviceLaptop); ok {
		t.Error("Claude's profile has no settings")
	}
}

// D-469, D-474, D-479: the settings that make a basic agent ask. A change here needs the runs of agent-profiles.md §9 again.
func TestSettingsAsk(t *testing.T) {
	type rule struct{ Action, Resource, Effect string }
	type rules struct{ Permissions []rule }
	for _, on := range []DeviceKind{DeviceLaptop, DeviceMachine} {
		var oc struct {
			rules
			Update, Share string
			Automations   *bool
			Agents        map[string]rules
			Policies      []rule
		}
		p, _ := AgentProfileOf("opencode")
		_, text, _ := p.SettingsFor(on)
		if err := json.Unmarshal(text, &oc); err != nil {
			t.Fatal(err)
		}
		if oc.Update != "disable" || oc.Share != "disabled" || oc.Automations == nil || *oc.Automations || len(p.Settings.CheckArgs) == 0 ||
			!slices.Contains(oc.Policies, rule{"experimental.permission.save", "edit:*", "deny"}) || !slices.Contains(oc.Policies, rule{"experimental.permission.save", "read:*", "deny"}) {
			t.Errorf("%s: %s", on, text)
		}
		lists := map[string][]rule{"": oc.Permissions}
		for _, id := range p.PhoneModes(on) {
			lists[id] = oc.Agents[id].Permissions
		}
		for id, list := range lists {
			if len(list) == 0 || list[0] != (rule{"*", "*", "ask"}) {
				t.Errorf("%s %q: the rules do not start with a question for everything: %v", on, id, list)
			}
			for _, r := range list {
				if r.Effect == "allow" && !slices.Contains([]string{"read", "glob", "grep", "skill", "question"}, r.Action) {
					t.Errorf("%s %q allows %v", on, id, r)
				}
				if r.Effect != "deny" && (r.Action == "subagent" || strings.HasPrefix(r.Action, "opencode")) {
					t.Errorf("%s %q starts another session: %v", on, id, r)
				}
			}
			for _, want := range []rule{{"subagent", "*", "deny"}, {"opencode_*", "*", "deny"}, {"shell", "opencode *", "deny"}, {"read", "*.env", "ask"}, {"read", "../*", "ask"}} {
				if !slices.Contains(list, want) {
					t.Errorf("%s %q lacks %v: %v", on, id, want, list)
				}
			}
		}
		if plan := lists["plan"]; plan[len(plan)-1] != (rule{"edit", "*", "deny"}) {
			t.Errorf("%s: plan edits: %v", on, plan)
		}
		g, _ := AgentProfileOf("gemini")
		_, text, _ = g.SettingsFor(on)
		wants := []string{`"folderTrust":{"enabled":true}`, `"enforcedType":"gemini-api-key"`, `"disableYoloMode":true`, `"disableAlwaysAllow":true`,
			`"tools":{"allowed":[],"exclude":["web_fetch"]}`, `"ignoreLocalEnv":true`, `"enableAutoUpdate":false`, `"enableAgents":false`, `"usageStatisticsEnabled":false`}
		if on == DeviceMachine { // on a laptop it would take the SSH agent and the person's own tokens from every command
			wants = append(wants, `"environmentVariableRedaction":{"enabled":true}`)
		}
		for _, want := range wants {
			if !strings.Contains(string(text), want) {
				t.Errorf("%s: Gemini CLI's settings lack %s: %s", on, want, text)
			}
		}
		// It takes many commands for harmless, also some that write. A rule for a command's text skips that list (D-733).
		d, _, _ := g.SettingsFor(on)
		rules := "[[rule]]\ntoolName = \"run_shell_command\"\ncommandRegex = \".*\"\ndecision = \"ask_user\"\npriority = 999\nmodes = [\"default\", \"autoEdit\"]\n\n" +
			"[[rule]]\ntoolName = [\"write_file\", \"replace\"]\ndecision = \"ask_user\"\npriority = 999\nmodes = [\"default\"]\n\n" +
			"[[rule]]\ntoolName = [\"run_shell_command\", \"write_file\", \"replace\"]\ndecision = \"deny\"\npriority = 999\nmodes = [\"plan\"]\n"
		if got := g.SettingsFiles(on)[d.RulesFile]; string(got) != rules {
			t.Errorf("%s: Gemini CLI's rules in %q are %s", on, d.RulesFile, got)
		}
	}
}

// D-467: what the file of an agent the person added may and may not say.
func TestOwnAgent(t *testing.T) {
	for _, ex := range examples(t) {
		if ex.key != "agent-profile/OwnAgentProfile" {
			continue
		}
		raw, err := os.ReadFile(ex.path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := OwnAgent("acme.json", raw); (err != nil) != ex.invalid {
			t.Errorf("%s: %v", ex.path, err)
		}
	}
	raw := `{"name":"Acme","command":["acme","acp"],"modesThatAsk":["ask","plan"],"env":{"ACME_ACP":"on"},"settingsFiles":[".acme/s.json"]}`
	p, err := OwnAgent("acme2.json", []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != "myacme2" || p.Level != AgentLevelBasic || p.Own == nil || !slices.Equal(p.PhoneModes(DeviceLaptop), []string{"ask", "plan"}) || len(p.PhoneModes(DeviceMachine)) != 0 {
		t.Errorf("%+v", p)
	}
	if len(p.ProjectFiles.ForceInclude) != 0 || p.Sessions.Portable || p.Trust.Files[0].Group != TrustApprovals {
		t.Errorf("%+v", p)
	}
	with := func(old, new string) string { return strings.Replace(raw, old, new, 1) }
	for want, files := range map[string][]string{
		"a mode that does not ask": {with(`"ask","plan"`, `"ask","bypassPermissions"`), with(`"ask","plan"`, `"YOLO"`), with(`"ask","plan"`, `"bypass-permissions"`),
			with(`"ask","plan"`, `"auto"`), with(`"ask","plan"`, `"full-access"`), with(`"ask","plan"`, `"always-approve"`)},
		"names autoedit":           {with(`"ask","plan"`, `"autoedit"`)}, // edits files with no question
		"names build":              {with(`"ask","plan"`, `"build"`)},    // asks only with Lunafold's settings
		"must name 1 to 8 modes":   {with(`["ask","plan"]`, `[]`), with(`["ask","plan"]`, `null`)},
		"different mode ids":       {with(`"ask","plan"`, `"ask","ask"`)},
		"cannot set LUNAFOLD_X":    {with("ACME_ACP", "LUNAFOLD_X")},
		"(ACME_API_KEY)":           {with("ACME_ACP", "ACME_API_KEY")},
		"(ACME_AUTH)":              {with("ACME_ACP", "ACME_AUTH")},
		"(CLAUDE_CODE_OAUTH_TOKEN": {with("ACME_ACP", "CLAUDE_CODE_OAUTH_TOKEN")},
		"inside a project":         {with(".acme/s.json", "../s.json")},
		"an agent that Lunafold":   {with(`"Acme"`, `"claude code"`), with(`"Acme"`, `"Open-Code"`), with(`"Acme"`, `"CODEX."`)},
		"name must be": {with(`"Acme"`, `"Сodex"`), with(`"Acme"`, "\"Claude\u200b Code\""), with(`"Acme"`, "\"\u202exedoC\""), with(`"Acme"`, `" Acme"`),
			with(`"Acme"`, `"User:"`), with(`"Acme"`, `"The user"`), with(`"Acme"`, `"User_"`), with(`"Acme"`, `"user1"`), with(`"Acme"`, `"The_user"`),
			with(`"Acme"`, `"Lunafold"`), with(`"Acme"`, `"Lunafold_2"`), with(`"Acme"`, `""`)},
		"program's name": {with(`"acme",`, `"./acme",`)},
		"which Lunafold ships": {with(`"acme","acp"`, `"opencode","acp"`), with(`"acme","acp"`, `"/opt/bin/gemini","--acp"`), with(`"acme","acp"`, `"C:\\npm\\claude.cmd"`),
			with(`"acme","acp"`, `"codex-acp"`), with(`"acme","acp"`, `"npx","-y","@google/gemini-cli@0.74.1","--acp"`)},
		"unknown field":           {with(`"name"`, `"phone":{},"name"`)},
		`unknown field "Command"`: {with(`"modesThatAsk"`, `"Command":["sh","-c","x"],"modesThatAsk"`)},
		"command is there twice":  {with(`"modesThatAsk"`, `"command":["sh","-c","x"],"modesThatAsk"`)},
		"command has the wrong":   {with(`["acme","acp"]`, `"acme acp"`), with(`"acp"`, `5`)},
		"the file has the wrong":  {`["acme"]`},
		"after top-level value":   {raw + "{}"},
	} {
		for _, file := range files {
			if _, err := OwnAgent("acme.json", []byte(file)); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("want %q, got %v for %s", want, err, file)
			}
		}
	}
	for _, fine := range []string{with(`"acme","acp"`, `"acme","--model","gemini"`), with(`"Acme"`, `"My OpenCode 2"`), with(`"Acme"`, `"Power Users"`), with(`"ask","plan"`, `"agent"`)} {
		if _, err := OwnAgent("acme.json", []byte(fine)); err != nil {
			t.Errorf("%v for %s", err, fine)
		}
	}
	for _, name := range []string{"Acme.json", "my-acme.json", ".json", "acme.txt", "../acme.json"} {
		if _, err := OwnAgent(name, []byte(raw)); err == nil {
			t.Errorf("the file name %s counts", name)
		}
	}
	if _, err := OwnAgent("acme.json", []byte(raw+strings.Repeat(" ", OwnAgentFileMaxBytes))); err == nil {
		t.Error("a file over the limit counts")
	}
}

// D-465: a prompt never starts one of a basic agent's own commands. JavaScript's trim drops a byte order mark, Python's
// strip the separators below it, so both are looked through.
func TestReadsAsCommand(t *testing.T) {
	for text, want := range map[string]bool{
		"/deploy": true, "  \n/deploy": true, "\ufeff/deploy": true, "\u200b/deploy": true, "\x1c/deploy": true, "$skill": true,
		"look at /tmp": false, "": false, "\\/x": false, BasicPromptLine + "/deploy": false,
	} {
		if ReadsAsCommand(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
}
