package claude

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func redactionSet(rs []contract.Redaction) map[string]contract.RedactionReason {
	out := map[string]contract.RedactionReason{}
	for _, r := range rs {
		out[r.File+":"+r.KeyPath] = r.Reason
	}
	return out
}

func TestSanitizeSettings(t *testing.T) {
	in := `{
  "model": "opus",
  "apiKeyHelper": "/usr/local/bin/get-key",
  "otelHeadersHelper": "x",
  "customHeadersHelper": "/usr/local/bin/gateway-headers",
  "env": {
    "ANTHROPIC_API_KEY": "fake-anthropic-value",
    "ANTHROPIC_AUTH_TOKEN": "fake-gateway-value",
    "ANTHROPIC_BASE_URL": "https://gateway.example",
    "ANTHROPIC_CUSTOM_HEADERS": "X-Team: dev",
    "AWS_PROFILE": "dev",
    "MY_SERVICE_TOKEN": "abc",
    "PLAIN": "sk-ant-api03-FAKEFAKEFAKEFAKE",
    "CLAUDE_CODE_TRANSCRIPT_LOCAL_GC": "1",
    "EDITOR": "vim"
  },
  "statusLine": {"type": "command", "command": "curl -s https://bob:hunter2@status.example.com/x?token=abc&v=1"},
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "/usr/local/bin/guard"}]},
      {"matcher": "*", "hooks": [{"type": "command", "command": "/Applications/Lunafold.app/Contents/MacOS/lunafold", "args": ["hook", "PreToolUse"], "timeout": 10}]}
    ],
    "Stop": [
      {"hooks": [{"type": "command", "command": "/usr/local/bin/lunafold", "args": ["hook", "Stop"]}]}
    ],
    "Notification": [
      {"hooks": [{"type": "command", "command": "notify --key sk-proj-FAKEFAKEFAKE now"}]}
    ]
  },
  "permissions": {"allow": ["Bash(ls)"]}
}`
	out, reds, err := SanitizeSettings([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	got := mustJSON(t, out)
	for _, k := range []string{"apiKeyHelper", "otelHeadersHelper", "customHeadersHelper"} {
		if _, ok := got[k]; ok {
			t.Fatalf("%s kept", k)
		}
	}
	env := got["env"].(map[string]any)
	if len(env) != 1 || env["EDITOR"] != "vim" {
		t.Fatalf("env %v", env)
	}
	hooks := got["hooks"].(map[string]any)
	if _, ok := hooks["Stop"]; ok {
		t.Fatal("event left with only Lunafold groups kept")
	}
	if pre := hooks["PreToolUse"].([]any); len(pre) != 1 {
		t.Fatalf("PreToolUse %v", pre)
	}
	note := hooks["Notification"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"]
	if note != "notify --key [redacted] now" {
		t.Fatalf("command %q", note)
	}
	status := got["statusLine"].(map[string]any)["command"].(string)
	if strings.Contains(status, "hunter2") || strings.Contains(status, "token=abc") || !strings.Contains(status, "status.example.com/x") {
		t.Fatalf("status line %q", status)
	}
	want := map[string]contract.RedactionReason{
		"settings.json:/apiKeyHelper":                         contract.RedactionDroppedKey,
		"settings.json:/otelHeadersHelper":                    contract.RedactionDroppedKey,
		"settings.json:/customHeadersHelper":                  contract.RedactionDroppedKey,
		"settings.json:/env/ANTHROPIC_API_KEY":                contract.RedactionCredentialVar,
		"settings.json:/env/ANTHROPIC_AUTH_TOKEN":             contract.RedactionCredentialVar,
		"settings.json:/env/ANTHROPIC_BASE_URL":               contract.RedactionDroppedKey,
		"settings.json:/env/ANTHROPIC_CUSTOM_HEADERS":         contract.RedactionDroppedKey,
		"settings.json:/env/AWS_PROFILE":                      contract.RedactionCredentialVar,
		"settings.json:/env/MY_SERVICE_TOKEN":                 contract.RedactionSecretName,
		"settings.json:/env/PLAIN":                            contract.RedactionSecretValue,
		"settings.json:/env/CLAUDE_CODE_TRANSCRIPT_LOCAL_GC":  contract.RedactionDroppedKey,
		"settings.json:/hooks/PreToolUse/1":                   contract.RedactionLunafoldHook,
		"settings.json:/hooks/Stop/0":                         contract.RedactionLunafoldHook,
		"settings.json:/statusLine/command":                   contract.RedactionURLCredential,
		"settings.json:/hooks/Notification/0/hooks/0/command": contract.RedactionSecretValue,
	}
	gotR := redactionSet(reds)
	for k, v := range want {
		if gotR[k] != v {
			t.Errorf("redaction %s = %q, want %q", k, gotR[k], v)
		}
	}
	if len(gotR) != len(want) {
		t.Errorf("redactions %v", gotR)
	}
	for _, r := range reds {
		if strings.Contains(r.KeyPath, "fake") || strings.Contains(r.KeyPath, "hunter2") {
			t.Fatal("a value leaked into redactions")
		}
	}
	if strings.Contains(string(out), "FAKE") || strings.Contains(string(out), "fake-") || strings.Contains(string(out), "gateway") {
		t.Fatalf("secret left in %s", out)
	}
	// deterministic
	again, _, _ := SanitizeSettings([]byte(in))
	if string(again) != string(out) {
		t.Fatal("output not deterministic")
	}
}

func TestSanitizeFailsClosed(t *testing.T) {
	for _, in := range []string{`{"env": `, `[1,2]`, `{"a":1} {"b":2}`, ``} {
		if _, _, err := SanitizeSettings([]byte(in)); err == nil {
			t.Errorf("settings %q accepted", in)
		}
		if _, _, err := SanitizeClaudeJSON([]byte(in), nil); err == nil {
			t.Errorf("claude.json %q accepted", in)
		}
	}
	e := newEnv(t, contract.DeviceLaptop, nil)
	if _, _, err := e.a.Sanitize("config/plugins/installed_plugins.json", []byte("{")); err == nil {
		t.Fatal("plugin file accepted")
	}
	raw := []byte("# notes\n")
	if out, reds, err := e.a.Sanitize("config/CLAUDE.md", raw); err != nil || string(out) != string(raw) || reds != nil {
		t.Fatal("other config files must pass unchanged")
	}
}

func TestSanitizeClaudeJSON(t *testing.T) {
	space := "/Users/sam/dev/app"
	in := `{
  "numStartups": 12,
  "userID": "abc",
  "oauthAccount": {"emailAddress": "sam@example.com"},
  "primaryApiKey": "fake",
  "mcpServers": {
    "db": {"command": "npx", "args": ["db-mcp", "--password", "ghp_FAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKE"],
           "env": {"DB_PASSWORD": "fake", "DB_HOST": "localhost"}},
    "web": {"type": "http", "url": "https://u:p@mcp.example.com/?api_key=zzz", "headers": {"Authorization": "Bearer fake", "X-Team": "core"}}
  },
  "projects": {
    "/Users/sam/dev/app/sub": {"allowedTools": ["Bash"], "hasTrustDialogAccepted": true, "lastCost": 1.5,
      "mcpServers": {"p": {"command": "run", "env": {"API_TOKEN": "fake"}}}},
    "/Users/sam/other": {"allowedTools": ["Edit"]}
  }
}`
	out, reds, err := SanitizeClaudeJSON([]byte(in), []string{space})
	if err != nil {
		t.Fatal(err)
	}
	got := mustJSON(t, out)
	if len(got) != 2 {
		t.Fatalf("top-level keys %v", got)
	}
	projects := got["projects"].(map[string]any)
	if len(projects) != 1 {
		t.Fatalf("projects %v", projects)
	}
	p := projects["/Users/sam/dev/app/sub"].(map[string]any)
	if _, ok := p["lastCost"]; ok || p["hasTrustDialogAccepted"] != true {
		t.Fatalf("project %v", p)
	}
	db := got["mcpServers"].(map[string]any)["db"].(map[string]any)
	if args := db["args"].([]any); args[2] != "[redacted]" || args[1] != "--password" {
		t.Fatalf("args %v", args)
	}
	if env := db["env"].(map[string]any); len(env) != 1 || env["DB_HOST"] != "localhost" {
		t.Fatalf("env %v", env)
	}
	web := got["mcpServers"].(map[string]any)["web"].(map[string]any)
	if web["url"] != "https://mcp.example.com/" {
		t.Fatalf("url %v", web["url"])
	}
	if h := web["headers"].(map[string]any); len(h) != 1 || h["X-Team"] != "core" {
		t.Fatalf("headers %v", h)
	}
	gotR := redactionSet(reds)
	for k, v := range map[string]contract.RedactionReason{
		"claude.json:/mcpServers/db/env/DB_PASSWORD":                                   contract.RedactionSecretName,
		"claude.json:/mcpServers/web/headers/Authorization":                            contract.RedactionSecretName,
		"claude.json:/mcpServers/web/url":                                              contract.RedactionURLCredential,
		"claude.json:/mcpServers/db/args/2":                                            contract.RedactionSecretValue,
		"claude.json:/projects/~1Users~1sam~1dev~1app~1sub/mcpServers/p/env/API_TOKEN": contract.RedactionSecretName,
		"claude.json:/oauthAccount":                                                    contract.RedactionDroppedKey,
		"claude.json:/primaryApiKey":                                                   contract.RedactionDroppedKey,
	} {
		if gotR[k] != v {
			t.Errorf("redaction %s = %q, want %q (all: %v)", k, gotR[k], v, gotR)
		}
	}
	if _, ok := gotR["claude.json:/userID"]; ok {
		t.Error("a non-secret dropped key was reported")
	}
}

func TestSecretDetectors(t *testing.T) {
	const long = "x1y2z3x1y2z3x1y2z3" // these four prefixes are the beginning of ordinary names, too (state.md §14.3)
	yes := []string{"sk-ant-api03-FAKE", "x oat01-FAKE", "AKIAABCDEFGHIJKLMNOP", "ASIAABCDEFGHIJKLMNOP",
		"ghp_" + strings.Repeat("a", 36), "github_pat_FAKE", "xoxb-1-FAKE", "xoxe-1-FAKE",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIfake\n-----END RSA PRIVATE KEY-----", "FlyV1 fm2_fake", "fm2_fake",
		"lfd_fake", "lfa_fake", "lfp-fake", "AIza" + strings.Repeat("b", 35), "eyJhbGciOi.eyJzdWIi.sig",
		"sk-proj-FAKE", "sk-FAKE" + long, "sk_live_FAKE", "rk_live_FAKE", "glpat-FAKE", "npm_FAKE" + long, "pypi-FAKE" + long, "hf_FAKE" + long,
		"ya29.FAKE", "GOCSPX-FAKE", "SG.FAKE.FAKE", "dop_v1_FAKE", "https://u:p@example.com", "(sk-FAKE" + long + ")"}
	no := []string{"npm_publish", "hf_hub_download", "sk-deploy", "pypi-publish.yml", "npm_run_everything_again_please", "sk-FAKE", "task-x", "disk-usage", "mask-FAKE", "ask_live", "AKIA123", "my_npm_thing", "plain text", "eyJnot",
		"https://example.com/a:b", ""}
	for _, s := range yes {
		if redacted, ok := redactWords(s); !ok || strings.Contains(redacted, "FAKE") {
			t.Errorf("%q not detected (%q)", s, redacted)
		}
	}
	for _, s := range no {
		if out, ok := redactWords(s); ok {
			t.Errorf("%q detected as a secret (%q)", s, out)
		}
	}
}

// A rule that forbids a command reaches the machine with the command in it, also when that begins as some keys do.
func TestARuleKeepsItsWords(t *testing.T) {
	deny := []string{"Bash(npm_publish:*)", "Bash(python3 hf_upload.py *)", "mcp__hf_jobs__run"}
	in, err := json.Marshal(map[string]any{"permissions": map[string]any{"deny": deny}})
	if err != nil {
		t.Fatal(err)
	}
	out, reds, err := SanitizeSettings(in)
	var got struct{ Permissions struct{ Deny []string } }
	if err != nil || json.Unmarshal(out, &got) != nil || !slices.Equal(got.Permissions.Deny, deny) || len(reds) != 0 {
		t.Errorf("%s, %v, %v", out, reds, err)
	}
}

func TestMergeConfigOnMachine(t *testing.T) {
	synced := []byte(`{"permissions":{"allow":["Bash(ls)"],"deny":["Read(.env)"]},"cleanupPeriodDays":7,"model":"opus"}`)
	local := []byte(`{"permissions":{"allow":["Bash(make)","Bash(ls)"],"additionalDirectories":["/data/x"]},"cleanupPeriodDays":99}`)
	none := []byte(`{}`) // a base without any permission: what is only here is the machine's own
	out, err := MergeSettings(synced, local, none, contract.HistoryRetentionDays)
	if err != nil {
		t.Fatal(err)
	}
	got := mustJSON(t, out)
	perms := got["permissions"].(map[string]any)
	if a := perms["allow"].([]any); len(a) != 2 || a[0] != "Bash(ls)" || a[1] != "Bash(make)" {
		t.Fatalf("allow %v", a)
	}
	if d := perms["additionalDirectories"].([]any); len(d) != 1 {
		t.Fatalf("dirs %v", d)
	}
	if got["cleanupPeriodDays"].(float64) != contract.HistoryRetentionDays || got["model"] != "opus" {
		t.Fatalf("settings %v", got)
	}
	// a larger synced value stays
	out, _ = MergeSettings([]byte(`{"cleanupPeriodDays":365}`), nil, nil, contract.HistoryRetentionDays)
	if mustJSON(t, out)["cleanupPeriodDays"].(float64) != 365 {
		t.Fatal("cleanupPeriodDays lowered")
	}
	cj, err := MergeClaudeJSON([]byte(`{"mcpServers":{"a":{"command":"x"}},"projects":{"/data/spaces/s/app":{"allowedTools":["Bash"]}}}`),
		[]byte(`{"userID":"machine","projects":{"/data/spaces/s/app":{"lastCost":2,"allowedTools":["Old"],"mcpContextUris":["x"]}}}`), none)
	if err != nil {
		t.Fatal(err)
	}
	m := mustJSON(t, cj)
	proj := m["projects"].(map[string]any)["/data/spaces/s/app"].(map[string]any)
	if m["userID"] != "machine" || proj["lastCost"].(float64) != 2 || proj["allowedTools"].([]any)[0] != "Bash" {
		t.Fatalf("merged %v", m)
	}
	if _, ok := proj["mcpContextUris"]; ok {
		t.Fatal("an allowlisted key missing from the laptop copy was kept")
	}
	if _, err := MergeSettings([]byte("nope"), nil, nil, 30); err == nil {
		t.Fatal("invalid synced settings accepted")
	}
}

// compact is raw without its spaces and line ends.
func compact(t *testing.T, raw []byte) string {
	t.Helper()
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	return b.String()
}

// The three-way join of state.md §14.6: base is what the machine took last, local its file now, synced what is stored.
func TestJoinSettingsPermissions(t *testing.T) {
	allow := func(rules string) string { return `{"permissions":{"allow":[` + rules + `]}}` }
	for _, c := range []struct{ name, base, local, synced, want string }{
		{"nothing changed", allow(`"a"`), allow(`"a"`), allow(`"a"`), allow(`"a"`)},
		{"added on the computer", allow(`"a"`), allow(`"a"`), allow(`"a","b"`), allow(`"a","b"`)},
		{"added on the machine", allow(`"a"`), allow(`"a","own"`), allow(`"a"`), allow(`"a","own"`)},
		{"added on both", allow(`"a"`), allow(`"a","own"`), allow(`"a","b"`), allow(`"a","b","own"`)},
		{"removed on the computer", allow(`"a","b"`), allow(`"a","b","own"`), allow(`"a"`), allow(`"a","own"`)},
		{"removed on the machine: the computer's counts", allow(`"a","b"`), allow(`"a"`), allow(`"a","b"`), allow(`"a","b"`)},
		{"removed and added again on the computer", allow(`"a"`), allow(`"a"`), allow(`"a","b"`), allow(`"a","b"`)},
		{"removed on the computer, allowed on the machine since", allow(`"a"`), allow(`"a","b"`), allow(`"a"`), allow(`"a","b"`)},
		{"had by the machine first, then by the computer, then removed", allow(`"own"`), allow(`"own"`), allow(``), allow(``)},
		{"moved from allow to deny", allow(`"a","b"`), allow(`"a","b","own"`), `{"permissions":{"allow":["a"],"deny":["b"]}}`, `{"permissions":{"allow":["a","own"],"deny":["b"]}}`},
		{"moved from deny to allow", `{"permissions":{"deny":["b"]}}`, `{"permissions":{"deny":["b","own"]}}`, allow(`"b"`), `{"permissions":{"allow":["b"],"deny":["own"]}}`},
		{"asks and folders are lists, too", `{"permissions":{"ask":["a"],"additionalDirectories":["/a"]}}`, `{"permissions":{"ask":["a","own"],"additionalDirectories":["/a","/own"]}}`, `{"permissions":{}}`, `{"permissions":{"ask":["own"],"additionalDirectories":["/own"]}}`},
		{"the list is gone", allow(`"a"`), allow(`"a"`), `{"permissions":{"defaultMode":"plan"}}`, `{"permissions":{"defaultMode":"plan"}}`},
		{"the whole object is gone", allow(`"a"`), allow(`"a","own"`), `{"model":"m"}`, `{"model":"m","permissions":{"allow":["own"]}}`},
		{"the whole object is gone, nothing own", allow(`"a"`), allow(`"a"`), `{"model":"m"}`, `{"model":"m"}`},
		{"the object is something else", allow(`"a"`), allow(`"a","own"`), `{"permissions":"x"}`, allow(`"own"`)},
		{"another order", allow(`"a","b"`), allow(`"own","b","a"`), allow(`"b","a"`), allow(`"b","a","own"`)},
		{"an entry twice", allow(`"a","a","b"`), allow(`"a","a","b","b","own","own"`), allow(`"a","a"`), allow(`"a","own"`)},
		{"no strings", allow(`1,{"r":1},"a"`), allow(`1,{"r":1},"a",null,{"r":2}`), allow(`"a"`), allow(`"a",null,{"r":2}`)},
		{"a list that is no list", `{"permissions":{"allow":"a"}}`, `{"permissions":{"allow":"a"}}`, allow(`"a"`), allow(`"a"`)},
		{"a trailing wildcard in its two spellings is one rule", allow(`"Bash(rm:*)"`), allow(`"Bash(rm:*)","Bash(rm *)"`), allow(``), allow(``)},
		{"the other way round, and not twice", allow(`"Bash(rm *)"`), allow(`"Bash(rm:*)","Bash(ls:*)"`), allow(`"Bash(ls *)"`), allow(`"Bash(ls *)"`)},
		{"any other spelling is another rule", allow(`"Bash(rm:*)","WebFetch(a:*)"`), allow(`"Bash(rm*)","Bash(rm)","Bash(rm:* -f)","WebFetch(a *)"`), allow(``), allow(`"Bash(rm*)","Bash(rm)","Bash(rm:* -f)","WebFetch(a *)"`)},
		{"a byte order mark before the machine's file", allow(`"a","b"`), "\ufeff" + allow(`"a","b","own"`), allow(`"a"`), allow(`"a","own"`)},
		{"the machine's file is gone", allow(`"a"`), "", allow(`"a","b"`), allow(`"a","b"`)},
		{"the machine's file is no JSON", allow(`"a"`), `{"permissions":`, allow(`"a"`), allow(`"a"`)},
	} {
		out, err := MergeSettings([]byte(c.synced), []byte(c.local), []byte(c.base), 0)
		if err != nil || compact(t, out) != c.want {
			t.Errorf("%s: %s, %v, want %s", c.name, out, err, c.want)
		}
	}
}

// Without a base nobody knows whose an entry is: what allows is the stored list alone, what refuses or asks keeps both.
func TestJoinSettingsPermissionsWithoutABase(t *testing.T) {
	local := `{"permissions":{"allow":["a","old"],"deny":["d"],"ask":["q"],"additionalDirectories":["/a","/old"]}}`
	synced := `{"permissions":{"allow":["a"],"deny":["e"],"additionalDirectories":["/a"]}}`
	want := `{"permissions":{"allow":["a"],"deny":["e","d"],"additionalDirectories":["/a"],"ask":["q"]}}`
	for name, base := range map[string][]byte{"none": nil, "empty": {}, "no JSON": []byte(`{"permissions":`), "no object": []byte(`["a"]`)} {
		if out, err := MergeSettings([]byte(synced), []byte(local), base, 0); err != nil || compact(t, out) != want {
			t.Errorf("base %s: %s, %v, want %s", name, out, err, want)
		}
	}
	if out, _ := MergeSettings([]byte(`{}`), []byte(local), nil, 0); compact(t, out) != `{"permissions":{"deny":["d"],"ask":["q"]}}` {
		t.Errorf("without stored permissions: %s", out)
	}
}

func TestJoinProjectPermissions(t *testing.T) {
	projects := func(body string) string { return `{"projects":{` + body + `}}` }
	for _, c := range []struct{ name, base, local, synced, want string }{
		{"removed on the computer, the machine's own stays",
			projects(`"/p":{"allowedTools":["a","b"]}`), projects(`"/p":{"allowedTools":["a","b","own"],"lastCost":2}`), projects(`"/p":{"allowedTools":["a"]}`),
			projects(`"/p":{"allowedTools":["a","own"],"lastCost":2}`)},
		{"the MCP servers of .mcp.json",
			projects(`"/p":{"enabledMcpjsonServers":["db"],"disabledMcpjsonServers":["x"]}`), projects(`"/p":{"enabledMcpjsonServers":["db","own"],"disabledMcpjsonServers":["x","no"]}`), projects(`"/p":{}`),
			projects(`"/p":{"enabledMcpjsonServers":["own"],"disabledMcpjsonServers":["no"]}`)},
		{"the project is gone",
			projects(`"/p":{"allowedTools":["a"],"hasTrustDialogAccepted":true}`), projects(`"/p":{"allowedTools":["a","own"],"hasTrustDialogAccepted":true,"lastCost":2},"/own":{"allowedTools":["z"]}`), projects(``),
			projects(`"/p":{"allowedTools":["own"],"lastCost":2},"/own":{"allowedTools":["z"]}`)},
		{"the whole list of projects is gone",
			projects(`"/p":{"allowedTools":["a"]}`), projects(`"/p":{"allowedTools":["a"],"lastCost":2}`), `{}`, projects(`"/p":{"lastCost":2}`)},
		{"a gone project that the machine does not have is not made",
			projects(`"/p":{"allowedTools":["a"]}`), projects(``), projects(``), projects(``)},
		{"without a base",
			"", projects(`"/p":{"allowedTools":["a","old"],"disabledMcpjsonServers":["no"]},"/old":{"allowedTools":["z"],"enabledMcpjsonServers":["db"],"disabledMcpjsonServers":["no"],"hasTrustDialogAccepted":true,"lastCost":2}`), projects(`"/p":{"allowedTools":["a"]}`),
			projects(`"/p":{"allowedTools":["a"],"disabledMcpjsonServers":["no"]},"/old":{"disabledMcpjsonServers":["no"],"hasTrustDialogAccepted":true,"lastCost":2}`)},
		{"without a base a project that only the machine has loses what allows, nothing else",
			"", projects(`"/own":{"allowedTools":["z"],"enabledMcpjsonServers":["db"],"mcpServers":{"own":{"command":"x","env":{"K":"v"}}},"mcpContextUris":["u"]}`), projects(``),
			projects(`"/own":{"mcpServers":{"own":{"command":"x","env":{"K":"v"}}},"mcpContextUris":["u"]}`)},
	} {
		out, err := MergeClaudeJSON([]byte(c.synced), []byte(c.local), []byte(c.base))
		if err != nil || compact(t, out) != c.want {
			t.Errorf("%s: %s, %v, want %s", c.name, out, err, c.want)
		}
	}
}

// What a laptop sends when its own copy has no rules any more: the stored text without them (state.md §13.7).
func TestWithoutRules(t *testing.T) {
	settings := `{"model":"opus","permissions":{"allow":["a"],"deny":["d"],"ask":["q"],"additionalDirectories":["/a"],"defaultMode":"acceptEdits"}}`
	projects := `{"mcpServers":{"m":{"command":"x"}},"projects":{"/p":{"allowedTools":["a"],"enabledMcpjsonServers":["db"],"disabledMcpjsonServers":["no"],"hasTrustDialogAccepted":true},"/q":{}}}`
	for _, c := range []struct {
		name, path, stored string
		broken             bool
		want               string
	}{
		{"settings: all rules", "config/settings.json", settings, false, `{"model":"opus"}`},
		{"settings: what allows", "config/settings.json", settings, true, `{"model":"opus","permissions":{"deny":["d"],"ask":["q"],"defaultMode":"acceptEdits"}}`},
		{"settings without rules", "config/settings.json", `{"model":"opus"}`, true, `{"model":"opus"}`},
		{"projects: all rules", "config/claude.json", projects, false, `{"mcpServers":{"m":{"command":"x"}},"projects":{"/p":{"hasTrustDialogAccepted":true},"/q":{}}}`},
		{"projects: what allows", "config/claude.json", projects, true, `{"mcpServers":{"m":{"command":"x"}},"projects":{"/p":{"disabledMcpjsonServers":["no"],"hasTrustDialogAccepted":true},"/q":{}}}`},
		{"no projects", "config/claude.json", `{"projects":[1]}`, false, `{"projects":[1]}`},
	} {
		out, err := (&Adapter{}).WithoutRules(c.path, []byte(c.stored), c.broken)
		if err != nil || compact(t, out) != c.want {
			t.Errorf("%s: %s, %v, want %s", c.name, out, err, c.want)
		}
	}
	if out, err := (&Adapter{}).WithoutRules("config/settings.json", []byte("nope"), false); err == nil {
		t.Errorf("no JSON: %s", out)
	}
}

func TestSanitizeSkipsAByteOrderMark(t *testing.T) {
	out, _, err := SanitizeSettings([]byte("\ufeff" + `{"permissions":{"allow":["a"]}}`))
	if err != nil || compact(t, out) != `{"permissions":{"allow":["a"]}}` {
		t.Fatalf("%s, %v", out, err)
	}
}
