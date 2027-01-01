package sync

import (
	"bytes"
	"fmt"
	"hash/crc32"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestDigestProfiles(t *testing.T) {
	mib := int64(1 << 20)
	cases := []struct {
		size   int64
		chunks []int64
	}{
		{0, nil},
		{1, []int64{1}},
		{mib, []int64{mib}},
		{mib + 1, []int64{mib + 1}},
		{4 * mib, []int64{4 * mib}},
		{9*mib + 5, []int64{4 * mib, 4 * mib, mib + 5}},
	}
	for _, tc := range cases {
		data := make([]byte, tc.size)
		for i := range data {
			data[i] = byte(i*7 + i/4096)
		}
		d := digestBytes(data)
		var sizes []int64
		for _, c := range d.Chunks {
			sizes = append(sizes, c.Size)
		}
		if fmt.Sprint(sizes) != fmt.Sprint(tc.chunks) {
			t.Errorf("size %d: chunks %v, want %v", tc.size, sizes, tc.chunks)
		}
		var off int64
		for i, c := range d.Chunks {
			if chunkOffset(d.Chunks, i) != off || c.SHA256 != contract.SHA256Hex(data[off:off+c.Size]) {
				t.Errorf("size %d: chunk %d wrong", tc.size, i)
			}
			off += c.Size
		}
		if d.CRC32 != contract.CRC32Hex(crc32.ChecksumIEEE(data)) || d.ContentID != contract.ContentID(d.Chunks) || d.Size != tc.size {
			t.Errorf("size %d: crc %s contentId %s", tc.size, d.CRC32, d.ContentID)
		}
	}
	if d := digestBytes(nil); d.ContentID != contract.SHA256Hex([]byte("lf1\n")) || d.CRC32 != "00000000" || d.Chunks == nil {
		t.Errorf("empty file digest %+v", d)
	}
	if _, err := digestReader(bytes.NewReader(make([]byte, 10)), 11); err != errFileChanged {
		t.Errorf("short read: %v", err)
	}
	if _, err := digestReader(bytes.NewReader(make([]byte, 12)), 11); err != errFileChanged {
		t.Errorf("long read: %v", err)
	}
}

func TestPathRule(t *testing.T) {
	cases := [][2]string{
		{"a/b.txt", ""},
		{"", "empty"},
		{"/a", "slash"},
		{"a/", "slash"},
		{"a//b", "empty_segment"},
		{"a/../b", "dot_segment"},
		{"./a", "dot_segment"},
		{"a\\b", "backslash"},
		{"a\x01b", "control_character"},
		{"café", "nfc"},
		{"café", ""},
		{string([]byte{0xff}), "utf8"},
		{strings.Repeat("a", 256), "segmentMaxBytes"},
		{strings.Repeat("a/", 600)[1:], "pathMaxBytes"},
	}
	for _, tc := range cases {
		if got := pathRule(tc[0]); got != tc[1] {
			t.Errorf("pathRule(%q) = %q, want %q", tc[0], got, tc[1])
		}
	}
}

func TestConflictNames(t *testing.T) {
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("X", 3600))
	cases := []struct{ base, want string }{
		{"report.txt", "report (conflict from Adas MacBook 2026-03-04 040607).txt"},
		{".env", ".env (conflict from Adas MacBook 2026-03-04 040607)"},
		{"archive.tar.gz", "archive.tar (conflict from Adas MacBook 2026-03-04 040607).gz"},
		{"Makefile", "Makefile (conflict from Adas MacBook 2026-03-04 040607)"},
	}
	for _, tc := range cases {
		if got := conflictName(tc.base, "Ada's MacBook", at, nil); got != tc.want {
			t.Errorf("conflictName(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}
	taken := map[string]bool{"d/a (conflict from Adas MacBook 2026-03-04 040607).txt": true}
	if got := conflictPath("d/a.txt", "Ada's MacBook", at, func(p string) bool { return taken[p] }); got != "d/a (conflict from Adas MacBook 2026-03-04 040607 2).txt" {
		t.Errorf("taken name: %q", got)
	}
	long := conflictName(strings.Repeat("é", 200)+".md", "Ada", at, nil)
	if len(long) > contract.SegmentMaxBytes || !strings.HasSuffix(long, "040607).md") || pathRule(long) != "" {
		t.Errorf("long name %q (%d bytes)", long, len(long))
	}
	if refComponent("Ada's Mac Book") != "Adas-Mac-Book" || cleanDeviceName("!!!") != "device" {
		t.Error("device name cleaning")
	}
}

// agentFilesAwake lets the agents' own files along although git ignores them (contract.IgnoredAgentFiles), as before the launch.
func agentFilesAwake(t testing.TB) {
	contract.IgnoredAgentFiles = true
	t.Cleanup(func() { contract.IgnoredAgentFiles = false })
}

func TestIgnoreRules(t *testing.T) {
	agentFilesAwake(t)
	root := (&frame{}).child([]byte("build/\n*.log\n!keep.log\nCLAUDE.md\n/top.txt\ndist/\n# comment\n\\#hash\n"),
		[]byte("notes/\n!dist/\n"), []byte("*.bak\n!important.bak\n"), "")
	sub := root.child([]byte("*.tmp\n"), nil, nil, "sub")
	r := newRules(nil, true)
	cases := []struct {
		f      *frame
		p      string
		dir    bool
		reason string
	}{
		{root, "build", true, "gitignore"},
		{root, "build", false, ""},
		{root, "a.log", false, "gitignore"},
		{root, "keep.log", false, ""},
		{root, "CLAUDE.md", false, ""},
		{root, "top.txt", false, "gitignore"},
		{root, "x/top.txt", false, ""},
		{root, "dist", true, ""},
		{root, "notes", true, "lunafoldignore"},
		{root, "#hash", false, "gitignore"},
		{root, "x.bak", false, "gitignore"},
		{root, "important.bak", false, ""},
		{sub, "sub/a.tmp", false, "gitignore"},
		{root, "a.tmp", false, ""},
		{root, "node_modules", true, "builtin"},
		{root, "x/.DS_Store", false, "builtin"},
		{root, "~$report.docx", false, "builtin"},
		{root, ".~lock.report.odt#", false, "builtin"},
		{root, tmpPrefix + "abc", false, "builtin"},
		{root, ".env", false, "never_synced"},
		{root, "app/.env.local", false, "never_synced"},
		{root, ".env.example", false, ""},
		{root, "certs/server.pem", false, "never_synced"},
		{root, ".git/index.lock", false, "git_internal"},
		{root, ".git/hooks", true, "git_internal"},
		{root, ".git/objects/pack/tmp_pack_1", false, "git_internal"},
		{root, ".git/lunafold-conflicts", true, "git_internal"},
		{root, ".git/objects/ab/cdef", false, ""},
		{root, ".git/refs/heads/main", false, ""},
		{root, ".claude/settings.json", false, ""},
	}
	for _, tc := range cases {
		d := r.decide(tc.f, tc.p, tc.dir)
		if d.reason != tc.reason || d.excluded != (tc.reason != "") {
			t.Errorf("decide(%q, dir=%v) = %+v, want reason %q", tc.p, tc.dir, d, tc.reason)
		}
	}
	// gitignore does not exclude force-included Claude files, even under a pattern that matches them.
	claude := (&frame{}).child([]byte(".claude/\n*.json\n"), nil, nil, "")
	for _, p := range []string{".claude", ".mcp.json", ".claude/agents/x.json"} {
		if d := r.decide(claude, p, p == ".claude"); d.excluded {
			t.Errorf("%s excluded: %+v", p, d)
		}
	}
	// Nor the files of the other agents. Of a .codex that git ignores only two sync, on every kind of disk.
	for _, fold := range []contract.RuleFold{contract.FoldNone, contract.FoldAPFS} {
		for _, ignored := range []string{".codex/\nAGENTS.md\nGEMINI.md\n", ".codex\n*.md\n", ".CODEX/\n.codex/\n*.md\n"} {
			f := (&frame{fold: fold}).child([]byte(ignored), nil, nil, "")
			for p, want := range map[string]string{".codex": "", ".codex/config.toml": "", ".codex/hooks.json": "", "a/AGENTS.md": "", "GEMINI.md": "",
				".codex/history.jsonl": "gitignore", ".codex/log": "gitignore", ".codex/auth.json": "never_synced"} {
				if d := r.decide(f, p, p == ".codex" || p == ".codex/log"); d.reason != want {
					t.Errorf("%s with %q on fold %v: %+v, want %q", p, ignored, fold, d, want)
				}
			}
		}
	}
	if f := (&frame{fold: contract.FoldAPFS}).child([]byte(".CODEX/\n"), nil, nil, ""); r.decide(f, ".codex/log", true).reason != "gitignore" || r.decide(f, ".codex", true).excluded {
		t.Error("a .CODEX/ that a folding disk opens as .codex")
	}
	// A .lunafoldignore that takes everything back in takes no temp file along: it may hold a file that never syncs.
	for _, pattern := range []string{"!*", "!.*", "!/shop/**", "!.lunafold-tmp-*"} {
		top := (&frame{}).child(nil, []byte(pattern+"\n"), nil, "")
		for p, f := range map[string]*frame{tmpPrefix + "abc": top, "shop/" + tmpPrefix + "abc": top.child(nil, nil, nil, "shop")} {
			if d := r.decide(f, p, false); !d.excluded || d.reason != "builtin" {
				t.Errorf("%s in a folder with %q: %+v", p, pattern, d)
			}
		}
	}
	if d := r.decide((&frame{}).child(nil, []byte("!*\n"), nil, ""), "a.swp", false); d.excluded {
		t.Errorf("!* takes a.swp back in: %+v", d)
	}
	// neverSyncOverrides apply on laptops only.
	laptop, machine := newRules([]string{".env", "certs/"}, true), newRules([]string{".env", "certs/"}, false)
	for _, p := range []string{".env", "certs/server.pem"} {
		if d := laptop.decide(root, p, false); d.excluded || !d.override {
			t.Errorf("laptop override %s: %+v", p, d)
		}
		if d := machine.decide(root, p, false); !d.excluded || d.reason != "never_synced" {
			t.Errorf("machine override %s: %+v", p, d)
		}
	}
	if d := laptop.decide(root, "id_rsa", false); !d.excluded {
		t.Errorf("an override must not open other never-synced paths: %+v", d)
	}
	if !isRuleFile("a/.gitignore") || !isRuleFile(".lunafoldignore") || !isRuleFile("x/.git/info/exclude") || isRuleFile("gitignore") {
		t.Error("isRuleFile")
	}
}

func TestSecretScanners(t *testing.T) {
	const settings = `{"env":{"ANTHROPIC_API_KEY":"fake","PATH":"/usr/bin","PROXY":"https://u:fakepass@proxy.invalid","EMPTY_TOKEN":""},"model":"x"}`
	for _, data := range []string{settings, "\ufeff" + settings} {
		if got := fmt.Sprint(settingsSecretKeys([]byte(data))); got != "[/env/ANTHROPIC_API_KEY /env/PROXY] true" {
			t.Errorf("settings %q: keys, whole = %s", data, got)
		}
	}
	for _, data := range []string{"not json", "", settings[:len(settings)-1], settings + "}", `{"env":["ANTHROPIC_API_KEY=fake"]}`} {
		if got := fmt.Sprint(settingsSecretKeys([]byte(data))); got != "[] false" {
			t.Errorf("unparsable settings %q: keys, whole = %s", data, got)
		}
	}
	// A value of any kind, an entry that is there twice, a key in an approved command; digits under "…TOKENS" are a count.
	for data, want := range map[string]string{
		`{"env":{"DB_PASSWORD":48151623,"API_TOKENS":["fake"]}}`:                                "[/env/API_TOKENS/0 /env/DB_PASSWORD]",
		`{"env":{"API_KEY":"fake","API_KEY":""},"env":null}`:                                    "[/env/API_KEY]",
		`{"permissions":{"allow":["Bash(ls:*)","Bash(curl -H \"k: sk-ant-FAKEFAKEFAKE\")"]}}`:   "[/permissions/allow/1]",
		`{"permissions":{"allow":["Bash(curl -H \"a: Bearer eyJhbGci.eyJmYWtl.ZmFrZQ\")"]}}`:    "[/permissions/allow/0]",
		`{"env":{"MAX_THINKING_TOKENS":"8000","MAX_MCP_OUTPUT_TOKENS":9},"apiKeyHelper":"~/k"}`: "[]",
		// Names that begin as some keys do (D-923): a rule that forbids them syncs.
		`{"permissions":{"deny":["Bash(npm_publish:*)","Bash(python hf_upload.py *)","mcp__hf_jobs__run"]}}`: "[]",
		`{"permissions":{"allow":["Bash(echo hf_FAKEfakeFAKEfakeFAKEfakeFAKEfake)"]}}`:                       "[/permissions/allow/0]",
	} {
		if got := fmt.Sprint(settingsSecretKeys([]byte(data))); got != want+" true" {
			t.Errorf("settings %s: keys, whole = %s, want %s", data, got, want)
		}
	}
	mcp := []byte(`{"mcpServers":{"gh":{"command":"gh-mcp","env":{"GITHUB_TOKEN":"fake-token-value","HOME":"/h"},"args":["--key","sk-ant-FAKEFAKEFAKE"]}}}`)
	if got := fmt.Sprint(jsonSecretKeys(mcp)); got != "[/mcpServers/gh/args/1 /mcpServers/gh/env/GITHUB_TOKEN]" {
		t.Errorf(".mcp.json keys %s", got)
	}
	// The other agents' settings have comments, and names of variables and files where a secret goes.
	open := []byte("{ // mine\n\"mcp\": {\"a\": {\"environment\": {\"API_KEY\": \"{env:KEY}\", \"GH_TOKEN\": \"fake-token-value\"}},\n" +
		"\"b\": {\"headers\": {\"Authorization\": \"Bearer {file:~/k}\", \"X-Auth\": \"$MY_TOKEN\", \"X-Token\": \"${T}\"}},},}")
	if got := fmt.Sprint(projectSecretScanner("opencode.jsonc")(open)); got != "[/mcp/a/environment/GH_TOKEN]" {
		t.Errorf("opencode.jsonc keys %s", got)
	}
	toml := []byte("model = \"x\"\n[mcp_servers.gh.env]\nGITHUB_TOKEN = \"fake-token-value\"\n")
	if got := fmt.Sprint(projectSecretScanner(".codex/config.toml")(toml)); got != "[/mcp_servers/gh/env/GITHUB_TOKEN]" {
		t.Errorf("config.toml keys %s", got)
	}
	// Codex takes a variable by its name, and a table can stand on one line. What does not parse is read by its lines.
	for text, want := range map[string]string{
		"[mcp_servers.gh]\ncommand = \"gh\"\nenv = { API_KEY = \"fake\", HOME = \"/h\" }\n":                                         "[/mcp_servers/gh/env/API_KEY]",
		"[mcp_servers.a]\nurl = \"https://a.invalid\"\nbearer_token_env_var = \"MY_TOKEN\"\nenv_vars = [\"API_KEY\"]\n":             "[]",
		"[mcp_servers.a]\nenv_http_headers = { Authorization = \"MY_AUTH\" }\nhttp_headers = { Authorization = \"Bearer fake\" }\n": "[/mcp_servers/a/http_headers/Authorization]",
		"[mcp_servers.gh.env]\nAPI_KEY = \"fake\"\nhalf = \"\n":                                                                     "[mcp_servers.gh.env.api_key]",
		"[mcp_servers.a]\nbearer_token_env_var = \"ghp_FAKEfakeFAKEfakeFAKEfakeFAKEfake01\"\n":                                      "[/mcp_servers/a/bearer_token_env_var]", // the key itself, by mistake
		"cli_auth_credentials_store = \"keyring\"\n":                                                                                "[]",
	} {
		if got := fmt.Sprint(projectSecretScanner("a/.codex/config.toml")([]byte(text))); got != want {
			t.Errorf("%s: keys %s, want %s", text, got, want)
		}
	}
	// A reference in .mcp.json keeps the key at home. A value that stands in for it does not.
	refs := []byte(`{"mcpServers":{"a":{"env":{"API_KEY":"${API_KEY}","B_TOKEN":"${B_TOKEN:-}","C_TOKEN":"${C_TOKEN:-fake}"},"headers":{"Authorization":"Bearer ${D}"}}}}`)
	if got := fmt.Sprint(projectSecretScanner("a/.mcp.json")(refs)); got != "[/mcpServers/a/env/C_TOKEN]" {
		t.Errorf("references in .mcp.json: keys %s", got)
	}
	// A number, a switch and the place of a file are no keys, whatever their name says.
	for file, text := range map[string]string{
		"a/.mcp.json":   `{"mcpServers":{"a":{"env":{"MAX_MCP_OUTPUT_TOKENS":"25000","USE_AUTH":"true","TOKEN_FILE":"~/.token","KEY_SECRET":"/home/ada/k.json","A_CREDENTIALS":"${HOME}/key.json","B_TOKEN":"C:\\k.txt"}}}}`,
		"a/.git/config": "[http]\n\tcookieFile = cookies.txt\n\tsslCertPasswordProtected = true\n\tproxyAuthMethod = basic\n",
	} {
		if got := projectSecretScanner(file)([]byte(text)); len(got) > 0 {
			t.Errorf("%s: no key is in it, and %q is named", file, got)
		}
	}
	// What a file holds is in no key path: not where a name is an address with a password, and not where a line is no name and value.
	for _, x := range []struct{ file, text, want string }{
		{"a/.mcp.json", `{"mcpServers":{"https://ada:fakepass@a.invalid/":{"headers":{"Authorization":"x"}},"my own":{"env":{"Fake Pass Token":"x"}}}}`, "[/mcpServers/0/headers/Authorization /mcpServers/1/env/0]"},
		{"a/.mcp.json", `{"mcpServers":{"a":{"env":{"ghp_FAKEfakeFAKEfakeFAKEfakeFAKEfake01":"sk-ant-FAKE"}}}}`, "[/mcpServers/a/env/0]"},
		{"a/.claude/settings.json", `{"env":{"Fake Pass Token":"x"}}`, "[/env/0]"},
		{"a/.codex/config.toml", "[mcp_servers.\"https://ada:fakepass@a.invalid/\".env]\nAPI_KEY = \"x\"\n", "[/mcp_servers/0/env/API_KEY]"},
		{"a/.codex/config.toml", "[mcp_servers.\"https://ada:fakepass@a.invalid/\".env]\nAPI_KEY = \"x\"\nhalf = \"\n", "[mcp_servers.url mcp_servers.api_key]"},
		{"a/.codex/config.toml", "[mcp_servers.a]\nargs = [\n  \"--header\",\n  \"Authorization: Basic ZmFrZTpmYWtl==\",\n]\nhalf = \"\n", "[mcp_servers.a.line 4]"},
		{"a/.codex/config.toml", "[mcp_servers.a]\nargs = [\n  \"https://x-access-token:fakepass@git.invalid/?a=b\",\n]\nhalf = \"\n", "[mcp_servers.a.line 3]"},
		{"a/.git/config", "[http \"https://fakepass@a.invalid/\"]\n\textraheader = x\n[remote \"origin\"]\n\turl = https://ada:fakepass@a.invalid/x?y=z\n", "[http.extraheader remote.origin.url]"},
	} {
		keys, _ := settingsSecretKeys([]byte(x.text))
		if scan := projectSecretScanner(x.file); scan != nil {
			keys = scan([]byte(x.text))
		}
		if got := fmt.Sprint(keys); got != x.want {
			t.Errorf("%s\n%s\nkeys %s, want %s", x.file, x.text, got, x.want)
		}
	}
	// The address can be the name of a section, and no key path has it.
	if got := fmt.Sprint(gitConfigSecretKeys([]byte("[url \"https://ada:fakepass@git.invalid/\"]\n\tinsteadOf = https://git.invalid/\n[url \"https://b.invalid/\"]\n\tinsteadOf = b:\n"))); got != "[url.url]" {
		t.Errorf("a section with a password: keys %s", got)
	}
	gitcfg := []byte("[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://ada:fakepass@git.invalid/x.git\n[http]\n\textraHeader = AUTHORIZATION: basic ZmFrZQ==\n[user]\n\tname = Ada\n")
	if got := fmt.Sprint(gitConfigSecretKeys(gitcfg)); got != "[remote.origin.url http.extraheader]" {
		t.Errorf("git config keys %s", got)
	}
	if !isClaudeSettings("a/.claude/settings.local.json") || isClaudeSettings("settings.json") {
		t.Error("isClaudeSettings")
	}
	for p, want := range map[string]bool{"x/.mcp.json": true, ".git/config": true, "a.json": false, "app/config": false, ".git/refs/heads/config": false,
		"x/.mcp (conflict from Air 2026-12-31 100000).json": true, "x/.git/modules/lib/config": true, ".git/worktrees/w/config.worktree": true, // a submodule's and a worktree's own
		"opencode.json": true, "a/.opencode/opencode.jsonc": true, ".gemini/settings.json": true, "gemini/settings.json": false, ".codex/config.toml": true} {
		if got := projectSecretScanner(p) != nil; got != want {
			t.Errorf("projectSecretScanner(%q) = %v", p, got)
		}
	}
}
