package claude

import (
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
	yes := []string{"sk-ant-api03-FAKE", "x oat01-FAKE", "AKIAABCDEFGHIJKLMNOP", "ASIAABCDEFGHIJKLMNOP",
		"ghp_" + strings.Repeat("a", 36), "github_pat_FAKE", "xoxb-1-FAKE", "xoxe-1-FAKE",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIfake\n-----END RSA PRIVATE KEY-----", "FlyV1 fm2_fake", "fm2_fake",
		"lfd_fake", "lfa_fake", "lfp-fake", "AIza" + strings.Repeat("b", 35), "eyJhbGciOi.eyJzdWIi.sig",
		"sk-proj-FAKE", "sk-FAKE", "sk_live_FAKE", "rk_live_FAKE", "glpat-FAKE", "npm_FAKE", "pypi-FAKE", "hf_FAKE",
		"ya29.FAKE", "GOCSPX-FAKE", "SG.FAKE.FAKE", "dop_v1_FAKE", "https://u:p@example.com", "(sk-FAKE)"}
	no := []string{"task-x", "disk-usage", "mask-FAKE", "ask_live", "AKIA123", "my_npm_thing", "plain text", "eyJnot",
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

func TestMergeConfigOnMachine(t *testing.T) {
	synced := []byte(`{"permissions":{"allow":["Bash(ls)"],"deny":["Read(.env)"]},"cleanupPeriodDays":7,"model":"opus"}`)
	local := []byte(`{"permissions":{"allow":["Bash(make)","Bash(ls)"],"additionalDirectories":["/data/x"]},"cleanupPeriodDays":99}`)
	out, err := MergeSettings(synced, local, contract.HistoryRetentionDays)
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
	out, _ = MergeSettings([]byte(`{"cleanupPeriodDays":365}`), nil, contract.HistoryRetentionDays)
	if mustJSON(t, out)["cleanupPeriodDays"].(float64) != 365 {
		t.Fatal("cleanupPeriodDays lowered")
	}
	cj, err := MergeClaudeJSON([]byte(`{"mcpServers":{"a":{"command":"x"}},"projects":{"/data/spaces/s/app":{"allowedTools":["Bash"]}}}`),
		[]byte(`{"userID":"machine","projects":{"/data/spaces/s/app":{"lastCost":2,"allowedTools":["Old"],"mcpContextUris":["x"]}}}`))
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
	if _, err := MergeSettings([]byte("nope"), nil, 30); err == nil {
		t.Fatal("invalid synced settings accepted")
	}
}
