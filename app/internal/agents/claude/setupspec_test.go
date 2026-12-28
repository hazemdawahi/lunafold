package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/setupmerge"
)

const setupSpace = "spc_app"

var setupSpaces = []string{setupSpace}

func setupTokenizer(t *testing.T, home string) *agentstate.Tokenizer {
	t.Helper()
	noPathsOfWindows(t)
	tok, err := agentstate.NewTokenizer(contract.PathProfile{Home: home, Spaces: map[string]string{setupSpace: home + "/dev/app"},
		TmpRoot: "/tmp/claude-501", ClaudeConfigDir: home + "/.claude"})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func tokenized(t *testing.T, tok *agentstate.Tokenizer, lp, file string) []byte {
	t.Helper()
	out, err := tok.TokenizeFile(lp, []byte(file))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func shared(t *testing.T, lp string, file []byte) []byte {
	t.Helper()
	out, err := setupmerge.Shared(file, setupmerge.Base{}, *SetupRuleFor(lp, setupSpaces).Merge)
	if err != nil {
		t.Fatalf("shared form of %s: %v", file, err)
	}
	return out
}

// assertSanitized: sanitize.go finds nothing left to take out of a shared form. An empty one is a file with nothing to share.
func assertSanitized(t *testing.T, lp string, form []byte) {
	t.Helper()
	if len(form) == 0 {
		return
	}
	switch lp {
	case setupSettings:
		if _, reds, err := SanitizeSettings(form); err != nil || len(reds) > 0 {
			t.Errorf("sanitize still finds %v (%v) in %s", reds, err, form)
		}
	case setupClaudeJSON:
		out, reds, err := SanitizeClaudeJSON(form, []string{contract.PathTokenSpace(setupSpace)})
		if err != nil || len(reds) > 0 {
			t.Fatalf("sanitize still finds %v (%v) in %s", reds, err, form)
		}
		got, want := mustJSON(t, out), mustJSON(t, form)
		for _, m := range []map[string]any{got, want} {
			for k, v := range m {
				if o, ok := v.(map[string]any); ok && len(o) == 0 {
					delete(m, k)
				}
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("sanitize changes %s to %s", form, out)
		}
	default:
		root, err := parseJSON(form)
		if err != nil {
			t.Fatal(err)
		}
		r := &redactor{file: "x"}
		if r.scan(root, ""); len(r.items) > 0 {
			t.Errorf("sanitize still finds %v in %s", r.items, form)
		}
	}
}

// shape is a real shape of a setup file, written on a Mac, and what of it stays there.
type shape struct {
	name, lp, file string
	stays          []Stay
}

func hook(command string) string {
	return fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":%s}]}]}}`, quoted(command))
}

func server(def string) string { return `{"mcpServers":{"figma":` + def + `}}` }

func quoted(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func hookStays(system, why string) []Stay {
	return []Stay{{Path: "/hooks/Stop/0", System: system, Line: "Hook Stop stays on this computer: " + why + "."}}
}

func serverStays(system, why string) []Stay {
	return []Stay{{Path: "/mcpServers/figma", System: system, Line: "MCP server figma stays on this computer: " + why + "."}}
}

const (
	aKey     = "it has a key or a password in it"
	looksKey = "it looks like a key or a part of a sign-in"
	onlyHere = "a folder that only this computer has"
)

var shapes = []shape{
	// hooks that travel
	{"script in Claude's folder", setupSettings, hook("bash /Users/sam/.claude/hooks/done.sh"), nil},
	{"script by tilde", setupSettings, hook("~/.claude/hooks/done.sh"), nil},
	{"script in the project", setupSettings, hook(`"$CLAUDE_PROJECT_DIR"/.claude/hooks/check.sh`), nil},
	{"script in a plugin", setupSettings, hook(`${CLAUDE_PLUGIN_ROOT}/bin/run.sh --all`), nil},
	{"system folders", setupSettings, hook("/usr/bin/env python3 /etc/x.py >/dev/null 2>&1 < /tmp/in"), nil},
	{"formatter in a pipe", setupSettings, hook(`jq -r '.tool_input.file_path // empty' | xargs npx prettier --write`), nil},
	{"a program's name as an argument", setupSettings, hook(`echo open; git commit -m "say hi"; npm run open`), nil},
	{"division and a lone slash", setupSettings, hook(`awk '{print $1 / $2}' f; tr '/' ' '`), nil},
	{"address", setupSettings, hook(`curl -s https://example.com/opt/x http://localhost:8080/done`), nil},
	{"key from a variable", setupSettings, hook(`curl -H "Authorization: Bearer $MY_TOKEN" https://example.com --token ${T}`), nil},
	{"prompt with a slash", setupSettings, `{"hooks":{"Stop":[{"hooks":[{"type":"prompt","prompt":"Use /review, then open it"}]}]}}`, nil},
	{"redirect to a word on the list", setupSettings, hook("date > open"), nil},
	{"comment", setupSettings, hook("date # x; say hi"), nil},
	// hooks that stay
	{"mac sound", setupSettings, hook("afplay /System/Library/Sounds/Glass.aiff"), hookStays("darwin", "it runs afplay, a Mac program")},
	{"mac program by its path", setupSettings, hook("/usr/bin/osascript -e 'beep'"), hookStays("darwin", "it runs osascript, a Mac program")},
	{"at the end of a chain", setupSettings, hook("cd /tmp && FOO=1 say done"), hookStays("darwin", "it runs say, a Mac program")},
	{"in a pipe", setupSettings, hook("cat x|pbcopy"), hookStays("darwin", "it runs pbcopy, a Mac program")},
	{"in the background", setupSettings, hook("sleep 1 & caffeinate -t 5 &"), hookStays("darwin", "it runs caffeinate, a Mac program")},
	{"in a condition", setupSettings, hook("if true; then open x; fi"), hookStays("darwin", "it runs open, a Mac program")},
	{"in a substitution", setupSettings, hook(`echo "now: $(pbpaste | wc -c)"`), hookStays("darwin", "it runs pbpaste, a Mac program")},
	{"in backticks", setupSettings, hook("echo `defaults read x`"), hookStays("darwin", "it runs defaults, a Mac program")},
	{"in a shell in a shell", setupSettings, hook(`bash -lc "nohup terminal-notifier -message hi"`), hookStays("darwin", "it runs terminal-notifier, a Mac program")},
	{"behind other programs", setupSettings, hook("sudo -n timeout 5 launchctl list"), hookStays("darwin", "it runs launchctl, a Mac program")},
	{"linux desktop", setupSettings, hook("notify-send Claude done"), hookStays("linux", "it runs notify-send, a program of a Linux desktop")},
	{"two systems in one line", setupSettings, hook("afplay x.aiff || paplay x.oga"), hookStays("", "it runs afplay, a Mac program")},
	{"windows program", setupSettings, hook("powershell.exe -c beep"), hookStays("windows", "it runs a Windows program")},
	{"windows shell", setupSettings, hook("cmd < in"), hookStays("windows", "it runs a Windows program")},
	{"windows shell with an option that looks like a path", setupSettings, hook("cmd /c echo done"), hookStays("", "it runs a Windows program")},
	{"windows shell without its ending", setupSettings, hook("PowerShell -Command beep"), hookStays("windows", "it runs a Windows program")},
	{"windows script", setupSettings, hook("~/.claude/hooks/Done.PS1"), hookStays("windows", "it runs a Windows program")},
	{"windows script of npm", setupClaudeJSON, server(`{"command":"npx.cmd","args":["figma-mcp"]}`), serverStays("windows", "it runs a Windows program")},
	{"hook for PowerShell", setupSettings, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"Write-Output done","shell":"powershell"}]}]}}`, hookStays("windows", "it runs in PowerShell")},
	{"hook that names its shell", setupSettings, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"date","shell":"bash"}]}]}}`, nil},
	{"PowerShell that each system can have", setupSettings, hook("pwsh -c date"), nil},
	{"windows browser", setupSettings, hook("wslview https://example.com"), hookStays("windows", "it runs a Windows program")},
	{"windows drive in WSL2", setupSettings, hook("cp log /mnt/c/logs"), hookStays("windows", "it uses a path in a Windows drive")},
	{"homebrew", setupSettings, hook("/opt/homebrew/bin/jq ."), hookStays("darwin", "it runs a program in /opt/homebrew")},
	{"local bin after dots", setupSettings, hook("/usr/bin/../local/bin/guard"), hookStays("", "it runs a program in /usr/local")},
	{"app in quotes", setupSettings, hook(`"/Applications/My App.app/Contents/MacOS/run" --now`), hookStays("darwin", "it runs a program in /Applications")},
	{"library below home", setupSettings, hook(`cat "/Users/sam/Library/Application Support/x"`), hookStays("darwin", "it uses a path in ~/Library")},
	{"home by variable", setupSettings, hook(`"$HOME/Applications/x.app/run"`), hookStays("darwin", "it runs a program in ~/Applications")},
	{"another person's folder", setupSettings, hook("cat /Users/samantha/x"), hookStays("", "it uses a path in /Users")},
	{"unknown folder", setupSettings, hook("cat --file=/srv/x"), hookStays("", "it uses a path in "+onlyHere)},
	{"key in a hook", setupSettings, hook("notify --key sk-proj-FAKEFAKEFAKE now"), hookStays("", aKey)},
	{"key before the reason that comes first", setupSettings, hook("say sk-proj-FAKEFAKEFAKE"), hookStays("", aKey)},
	{"program with args", setupSettings, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"bash","args":["-c","say hi"]}]}]}}`,
		hookStays("darwin", "it runs say, a Mac program")},
	{"hook with a matcher", setupSettings, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"say hi"}]}]}}`,
		[]Stay{{"/hooks/PreToolUse/0", "darwin", "Hook PreToolUse for Bash stays on this computer: it runs say, a Mac program.", false}}},
	{"Lunafold's own", setupSettings, hook("/Applications/Lunafold.app/Contents/MacOS/lunafold"), nil},
	// the rest of settings.json
	{"plain settings", setupSettings, `{"model":"opus","enabledPlugins":{"a@b":true},"cleanupPeriodDays":30,"hooks":{}}`, nil},
	{"status line", setupSettings, `{"statusLine":{"type":"command","command":"bash ~/.claude/statusline.sh","padding":0}}`, nil},
	{"status line from homebrew", setupSettings, `{"statusLine":{"type":"command","command":"x | /opt/homebrew/bin/starship"}}`,
		[]Stay{{"/statusLine", "darwin", "The status line stays on this computer: it runs a program in /opt/homebrew.", false}}},
	{"env", setupSettings, `{"env":{"EDITOR":"vim","BROWSER":"open","MODE":"open","MY_TOKEN":"abc","ANTHROPIC_BASE_URL":"https://gateway.example","P":"/opt/homebrew/bin:/usr/bin"}}`,
		[]Stay{{"/env/BROWSER", "darwin", "Variable BROWSER stays on this computer: it runs open, a Mac program.", false},
			{"/env/MY_TOKEN", "", "Variable MY_TOKEN stays on this computer: " + looksKey + ".", false},
			{"/env/ANTHROPIC_BASE_URL", "", "Variable ANTHROPIC_BASE_URL stays on this computer: it is meant for this computer only.", false},
			{"/env/P", "darwin", "Variable P stays on this computer: it uses a path in /opt/homebrew.", false}}},
	{"key helper", setupSettings, `{"apiKeyHelper":"~/bin/key"}`,
		[]Stay{{"/apiKeyHelper", "", "Setting apiKeyHelper stays on this computer: it gets a key.", false}}},
	{"rules", setupSettings, `{"permissions":{"defaultMode":"plan","allow":["Bash(git *)","Read(/docs/**)","Read(//Users/sam/x/**)","Read(//**)","WebFetch(domain:x.com)","mcp__figma__get","Read(//opt/x/**)","Bash(open:*)","Bash(MY_TOKEN=abcdefgh1234 npm run *)"]}}`,
		[]Stay{{"/permissions/allow/6", "", "An entry of permissions.allow stays on this computer: it uses a path in /opt.", false},
			{"/permissions/allow/7", "darwin", "An entry of permissions.allow stays on this computer: it runs open, a Mac program.", false},
			{"/permissions/allow/8", "", "An entry of permissions.allow stays on this computer: " + aKey + ".", false}}},
	{"folders", setupSettings, `{"permissions":{"additionalDirectories":["~/notes","../lib","/Users/sam/dev/app/x","/Volumes/disk","/Users/sam/Library"]}}`,
		[]Stay{{"/permissions/additionalDirectories/3", "", "An entry of permissions.additionalDirectories stays on this computer: it uses a path in /Volumes.", false},
			{"/permissions/additionalDirectories/4", "darwin", "An entry of permissions.additionalDirectories stays on this computer: it uses a path in ~/Library.", false}}},
	{"a list that is no set, deep inside", setupSettings, `{"sandbox":{"enabled":true,"network":{"allowUnixSockets":["/var/run/docker.sock"],"allowLocalBinding":true}}}`,
		[]Stay{{"/sandbox/network/allowUnixSockets", "", "Setting allowUnixSockets stays on this computer: it uses a path in /var.", false}}},
	{"marketplace from a folder", setupSettings, `{"extraKnownMarketplaces":{"own":{"source":{"source":"directory","path":"/opt/plugins"}},"pub":{"source":{"source":"github","repo":"a/b"}}}}`,
		[]Stay{{"/extraKnownMarketplaces/own", "", "Marketplace own stays on this computer: it uses a path in /opt.", false}}},
	// MCP servers
	{"npx", setupClaudeJSON, server(`{"command":"npx","args":["-y","@modelcontextprotocol/server-filesystem","/Users/sam/notes"]}`), nil},
	{"python in home", setupClaudeJSON, server(`{"command":"/Users/sam/.local/bin/uvx","args":["mcp-server-git"]}`), nil},
	{"docker", setupClaudeJSON, server(`{"command":"docker","args":["run","-i","--rm","-e","API_TOKEN","mcp/x"]}`), nil},
	{"http", setupClaudeJSON, server(`{"type":"http","url":"https://mcp.example.com/mcp","headers":{"X-Team":"core"}}`), nil},
	{"remote with a variable", setupClaudeJSON, server(`{"command":"npx","args":["mcp-remote","https://x.example/sse","--header","Authorization:${AUTH_HEADER}"]}`), nil},
	{"app", setupClaudeJSON, server(`{"command":"/Applications/Figma.app/Contents/MacOS/mcp","args":["--stdio"]}`), serverStays("darwin", "it runs a program in /Applications")},
	{"npx from homebrew", setupClaudeJSON, server(`{"command":"/opt/homebrew/bin/npx","args":["x"]}`), serverStays("darwin", "it runs a program in /opt/homebrew")},
	{"docker socket", setupClaudeJSON, server(`{"command":"docker","args":["run","-v","/var/run/docker.sock:/tmp/d"]}`), serverStays("", "it uses a path in /var")},
	{"library", setupClaudeJSON, server(`{"command":"node","args":["/Users/sam/Library/Application Support/Claude/x.js"]}`), serverStays("darwin", "it uses a path in ~/Library")},
	{"windows path", setupClaudeJSON, server(`{"command":"node","args":["C:\\tools\\mcp.js"]}`), serverStays("windows", "it uses a path in a Windows drive")},
	{"windows program for a server", setupClaudeJSON, server(`{"command":"/mnt/c/tools/MCP.EXE"}`), serverStays("windows", "it runs a Windows program")},
	{"file address", setupClaudeJSON, server(`{"command":"npx","args":["db","sqlite:///srv/x.db"]}`), serverStays("", "it uses a path in "+onlyHere)},
	{"key as the next argument", setupClaudeJSON, server(`{"command":"npx","args":["x","--api-key","abcdefgh12345678"]}`), serverStays("", aKey)},
	{"key in the address", setupClaudeJSON, server(`{"type":"http","url":"https://mcp.example.com/?api_key=zzz"}`), serverStays("", aKey)},
	{"what an older version left", setupClaudeJSON, server(`{"command":"npx","args":["x","[redacted]"]}`), serverStays("", aKey)},
	{"env of a server", setupClaudeJSON, server(`{"command":"npx","env":{"DB_PASSWORD":"fake","DB_HOST":"localhost","CERT":"/opt/x.pem"}}`),
		[]Stay{{"/mcpServers/figma/env/DB_PASSWORD", "", "Variable DB_PASSWORD of MCP server figma stays on this computer: " + looksKey + ".", false},
			{"/mcpServers/figma/env/CERT", "", "Variable CERT of MCP server figma stays on this computer: it uses a path in /opt.", false}}},
	{"header of a server", setupClaudeJSON, server(`{"type":"http","url":"https://x.example","headers":{"Authorization":"Bearer fake"}}`),
		[]Stay{{"/mcpServers/figma/headers/Authorization", "", "Header Authorization of MCP server figma stays on this computer: " + looksKey + ".", false}}},
	{"projects", setupClaudeJSON, `{"userID":"u","oauthAccount":{"x":1},"projects":{"/Users/sam/other":{"mcpServers":{"a":{"command":"say"}}},
		"/Users/sam/dev/app/web":{"lastCost":1,"hasTrustDialogAccepted":true,"allowedTools":["Bash(ls)","Bash(say:*)"],"mcpServers":{"a":{"command":"say"}}}}}`,
		[]Stay{{"/projects/@@LF_SPACE:spc_app@@~1web/allowedTools/1", "darwin", "An entry of allowedTools in project web stays on this computer: it runs say, a Mac program.", false},
			{"/projects/@@LF_SPACE:spc_app@@~1web/mcpServers/a", "darwin", "MCP server a in project web stays on this computer: it runs say, a Mac program.", false}}},
	// the plugin lists
	{"plugins", setupPlugins, `{"version":2,"plugins":{"a@b":[{"scope":"user","installPath":"/Users/sam/.claude/plugins/cache/b/a/1","lastUpdated":"2026-12-01T10:00:00.000Z"}],
		"c@d":[{"scope":"project","projectPath":"/Volumes/x","installPath":"/Users/sam/.claude/plugins/cache/d/c/1"}]}}`,
		[]Stay{{"/plugins/c@d", "", "Plugin c@d stays on this computer: it uses a path in /Volumes.", false}}},
	{"marketplaces", setupMarketplaces, `{"b":{"source":{"source":"github","repo":"x/b"},"installLocation":"/Users/sam/.claude/plugins/marketplaces/b"},
		"own":{"source":{"source":"directory","path":"/opt/own"},"installLocation":"/opt/own"}}`,
		[]Stay{{"/own", "", "Marketplace own stays on this computer: it uses a path in /opt.", false}}},
}

func TestSetupStaysOnRealShapes(t *testing.T) {
	tok := setupTokenizer(t, "/Users/sam")
	for _, s := range shapes {
		t.Run(s.name, func(t *testing.T) {
			got, err := SetupStays(s.lp, tokenized(t, tok, s.lp, s.file), setupSpaces)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, s.stays) {
				t.Errorf("got  %+v\nwant %+v", got, s.stays)
			}
		})
	}
}

// Each shape's shared form has nothing that sanitize.go would take out, and nothing that stays; the file keeps all of it.
// What stays on another computer has a name that its owner knows, and never a number.
func TestSetupNamed(t *testing.T) {
	a := &Adapter{}
	for _, c := range []struct{ file, place, want string }{
		{"settings.json", "/permissions/allow/3", "An entry of permissions.allow"},
		{"settings.json", "/permissions/additionalDirectories/0", "An entry of permissions.additionalDirectories"},
		{"settings.json", "/hooks/Stop/1", "Hook Stop"},
		{"settings.json", "/hooks/Stop/1/hooks/0/command", "Hook Stop"},
		{"settings.json", "/env/MY_TOKEN", "Variable MY_TOKEN"},
		{"settings.json", "/apiKeyHelper", "Setting apiKeyHelper"},
		{"claude.json", "/mcpServers/figma/env/FIGMA_KEY", "The key of MCP server figma"},
		{"claude.json", "/projects/~1work~1shop/mcpServers/db", "MCP server db in project shop"},
	} {
		if got := a.SetupNamed(contract.Redaction{File: c.file, KeyPath: c.place, Reason: contract.RedactionSecretValue}); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.file, c.place, got, c.want)
		}
	}
	if got := a.SetupNamed(contract.Redaction{File: "settings.json", KeyPath: "/hooks/Stop/0", Reason: contract.RedactionLunafoldHook}); got != "" {
		t.Errorf("Lunafold's own hook is named: %q", got)
	}
}

func TestSetupSharedFormOfRealShapes(t *testing.T) {
	tok := setupTokenizer(t, "/Users/sam")
	for _, s := range shapes {
		t.Run(s.name, func(t *testing.T) {
			file := tokenized(t, tok, s.lp, s.file)
			form := shared(t, s.lp, file)
			assertSanitized(t, s.lp, form)
			if len(form) == 0 {
				if len(s.stays) == 0 && s.name != "Lunafold's own" {
					t.Fatal("nothing is shared")
				}
				return
			}
			if left, err := SetupStays(s.lp, form, setupSpaces); err != nil || len(left) > 0 {
				t.Errorf("%v (%v) is still in %s", left, err, form)
			}
			back, err := setupmerge.WriteBack(file, form, *SetupRuleFor(s.lp, setupSpaces).Merge)
			if err != nil || string(back) != string(file) {
				t.Errorf("written back: %s (%v)", back, err)
			}
		})
	}
}

// A real form of a key, in each place that a setup file has for one, never comes out, and never stands in a line.
func TestSetupKeysNeverComeOut(t *testing.T) {
	keys := []string{"sk-ant-api03-FAKEFAKEFAKEFAKE", "ghp_" + strings.Repeat("FAKE", 9), "xoxb-1-FAKEFAKE", "AKIAFAKEFAKEFAKEFAKE",
		"https://bob:FAKEFAKE@example.com/x", "https://example.com/?token=FAKEFAKE"}
	places := []struct{ name, lp, file string }{
		{"env", setupSettings, `{"env":{"PLAIN":%s},"model":"opus"}`},
		{"name of an entry", setupSettings, `{"env":{%s:"1"},"model":"opus"}`},
		{"hook command", setupSettings, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":%s}]}]}}`},
		{"hook matcher", setupSettings, `{"hooks":{"PreToolUse":[{"matcher":%s,"hooks":[{"type":"command","command":"say x"}]}]}}`},
		{"hook prompt", setupSettings, `{"hooks":{"Stop":[{"hooks":[{"type":"prompt","prompt":%s}]}]}}`},
		{"hook header", setupSettings, `{"hooks":{"Stop":[{"hooks":[{"type":"http","url":"https://x.example","headers":{"X":%s}}]}]}}`},
		{"status line", setupSettings, `{"statusLine":{"type":"command","command":%s}}`},
		{"rule", setupSettings, `{"permissions":{"allow":[%s,"Bash(ls)"]}}`},
		{"any setting", setupSettings, `{"a":{"b":{"c":[1,%s]}}}`},
		{"server command", setupClaudeJSON, `{"mcpServers":{"a":{"command":%s}}}`},
		{"server argument", setupClaudeJSON, `{"mcpServers":{"a":{"command":"npx","args":["x",%s]}}}`},
		{"server address", setupClaudeJSON, `{"mcpServers":{"a":{"type":"http","url":%s}}}`},
		{"server header", setupClaudeJSON, `{"mcpServers":{"a":{"url":"https://x.example","headers":{"X":%s}}}}`},
		{"server env", setupClaudeJSON, `{"mcpServers":{"a":{"command":"npx","env":{"X":%s}}}}`},
		{"server name", setupClaudeJSON, `{"mcpServers":{%s:{"command":"npx"}}}`},
		{"project server", setupClaudeJSON, `{"projects":{"/Users/sam/dev/app":{"mcpServers":{"a":{"command":"npx","args":[%s]}}}}}`},
		{"project rule", setupClaudeJSON, `{"projects":{"/Users/sam/dev/app":{"allowedTools":[%s]}}}`},
		{"outside the list", setupClaudeJSON, `{"primaryApiKey":%s,"oauthAccount":{"x":1}}`},
		{"marketplace", setupMarketplaces, `{"b":{"source":{"source":"git","url":%s}}}`},
		{"plugin", setupPlugins, `{"version":2,"plugins":{"a@b":[{"scope":%s}]}}`},
	}
	tok := setupTokenizer(t, "/Users/sam")
	for _, p := range places {
		for i, key := range keys {
			t.Run(fmt.Sprintf("%s %d", p.name, i), func(t *testing.T) {
				file := tokenized(t, tok, p.lp, fmt.Sprintf(p.file, quoted(key)))
				stays, err := SetupStays(p.lp, file, setupSpaces)
				if err != nil {
					t.Fatal(err)
				}
				if len(stays) == 0 && p.name != "outside the list" {
					t.Error("nothing says that it stays")
				}
				for _, s := range stays {
					if strings.Contains(s.Line, "FAKE") {
						t.Errorf("the line has the key: %s", s.Line)
					}
				}
				form := shared(t, p.lp, file)
				if strings.Contains(string(form), "FAKE") {
					t.Errorf("the key is in %s", form)
				}
				assertSanitized(t, p.lp, form)
			})
		}
	}
}

// A key without a form of its own: its name, its command or its address gives it away.
func TestSetupKeysByWhatStandsBesideThem(t *testing.T) {
	entry := func(k, v string) string { return `{"env":{` + quoted(k) + `:` + quoted(v) + `}}` }
	allow := func(rule string) string { return `{"permissions":{"allow":[` + quoted(rule) + `]}}` }
	const random = "FAKE4bQ7x9Zt2Lm8"
	for _, c := range []struct{ lp, file string }{
		{setupSettings, hook("curl -H 'Authorization: Bearer FAKE' https://x.example")},
		{setupSettings, hook(`x -H "X-Api-Key: FAKE"`)},
		{setupSettings, hook("MY_TOKEN=FAKE x")},
		{setupSettings, hook("PGPASSWORD=FAKE psql x")},
		{setupSettings, hook("x --password FAKE")},
		{setupSettings, hook("x --api-key=FAKE")},
		{setupSettings, hook("x --key " + random)},
		{setupSettings, hook("x --auth " + random)},
		{setupSettings, hook("curl -u sam:FAKE https://x.example")},
		{setupSettings, hook("curl -s --user 'sam:FAKE' https://x.example")},
		{setupSettings, hook("mysql -u root -pFAKE x")},
		{setupSettings, hook("curl 'https://x.example/?key=" + random + "'")},
		{setupSettings, hook("curl -d hi https://hooks.slack.com/services/T01/B01/FAKE")},
		{setupSettings, hook("curl -d hi https://discord.com/api/webhooks/12345/FAKE")},
		{setupSettings, hook("curl https://api.telegram.org/bot12345:FAKE/sendMessage")},
		{setupSettings, `{"hooks":{"Stop":[{"hooks":[{"type":"http","url":"https://x.example","headers":{"X-Auth":"FAKE"}}]}]}}`},
		{setupSettings, `{"hooks":{"Stop":[{"hooks":[{"type":"prompt","prompt":"Sign in with password: FAKEFAKE"}]}]}}`},
		{setupSettings, allow("Bash(PGPASSWORD=FAKE psql:*)")},
		{setupSettings, allow("Bash(curl -u admin:FAKE https://x.example)")},
		{setupSettings, allow("Bash(sshpass -p FAKE ssh box:*)")},
		{setupSettings, entry("DB_PASS", "FAKE")},
		{setupSettings, entry("MYSQL_PWD", "FAKE")},
		{setupSettings, entry("GH_PAT", random)},
		{setupSettings, entry("OPENAI_KEY", random)},
		{setupSettings, entry("REDIS_URL", "redis://:FAKE@db.example:6379")},
		{setupSettings, entry("STORAGE", "AccountName=x;AccountKey="+random+"==;")},
		{setupSettings, `{"pluginConfigs":{"x@y":{"options":{"apiToken":"FAKE","password":"FAKE"}}}}`},
		{setupClaudeJSON, server(`{"command":"npx","args":["x","--key",` + quoted(random) + `]}`)},
		{setupClaudeJSON, server(`{"command":"npx","args":["x",` + quoted(random) + `]}`)},
		{setupClaudeJSON, server(`{"command":"npx","args":["x","redis://:FAKE@h:6379"]}`)},
		{setupClaudeJSON, server(`{"command":"sshpass","args":["-p","FAKE","ssh","box"]}`)},
		{setupClaudeJSON, server(`{"command":"docker","args":["run","-e","DB_PASSWORD=FAKE","x"]}`)},
		{setupClaudeJSON, server(`{"command":"npx","args":["x"],"env":{"NOTION":"ntn_` + random + `"}}`)},
		{setupClaudeJSON, server(`{"type":"http","url":"https://x.example/mcp?key=` + random + `"}`)},
		{setupClaudeJSON, server(`{"type":"http","url":"https://x.example/s/` + random + `/mcp"}`)},
		{setupClaudeJSON, server(`{"type":"http","url":"https://x.example/2f4e7abc-def0-4123-89ab-cdef01234567/FAKE"}`)},
		{setupClaudeJSON, server(`{"type":"http","url":"https://x.example","oauth":{"clientId":"a","clientSecret":"FAKE"}}`)},
	} {
		if form := shared(t, c.lp, []byte(c.file)); strings.Contains(string(form), "FAKE") {
			t.Errorf("the key is in %s", form)
		}
		stays, err := SetupStays(c.lp, []byte(c.file), setupSpaces)
		if err != nil || len(stays) == 0 || strings.Contains(fmt.Sprint(stays), "FAKE") {
			t.Errorf("%s: %v %v", c.file, stays, err)
		}
	}
	// what only looks like one goes to the other computers
	space := contract.PathTokenSpace("spc_01JFZ8Q3M4N5P6R7S8T9")
	for _, c := range []struct{ lp, file string }{
		{setupSettings, hook("curl -H \"Authorization: Bearer $MY_TOKEN\" -u \"$USER:$PASS\" https://x.example")},
		{setupSettings, hook("PGPASSWORD=${PW} psql && x --token $(x token) --password-stdin ghcr.io")},
		{setupSettings, hook("jq -r '\"token: \\(.usage.tokens)\"' && printf 'token: %s' x && x --max-tokens 4096 --key ./server2.pem --key ctrl")},
		{setupSettings, hook("docker run --user 1000:1000 -u 1000:1000 x@sha256:" + strings.Repeat("0a1b", 16) + " && mysql --protocol=tcp -p x")},
		{setupSettings, hook("curl https://github.com/acme/tools2026/commit/" + strings.Repeat("0a1b2", 8) + "/v1.2.3")},
		{setupSettings, hook("node " + space + "/x.js")},
		{setupSettings, `{"includeCoAuthoredBy":"yes","forceLoginMethod":"claudeai","cleanupPeriodDays":20}`},
		{setupSettings, allow("Bash(security find-generic-password:*)")},
		{setupSettings, allow("Bash(kubectl get secret:*)")},
		{setupSettings, allow("WebFetch(domain:hooks.slack.com)")},
		{setupSettings, `{"env":{"PWD_X":"FAKE","MODEL":"claude-opus-4-5-20251101","LEVEL":"debug2"}}`},
		{setupClaudeJSON, server(`{"type":"http","url":"https://a1b2c3d4e5f6g7.example/mcp","oauth":{"clientId":"a","authServerMetadataUrl":"https://x.example"}}`)},
		{setupClaudeJSON, server(`{"command":"npx","args":["-y","@acme/internationalization2@1.2.3","--auth","oauth"]}`)},
		{setupPlugins, `{"version":2,"plugins":{"a@b":[{"scope":"user","version":"1","gitCommitSha":"` + strings.Repeat("0a1b2", 8) + `","installedAt":"2026-12-01T10:00:00.000Z"}]}}`},
	} {
		spec := *SetupRuleFor(c.lp, []string{setupSpace, "spc_01JFZ8Q3M4N5P6R7S8T9"}).Merge
		form, err := setupmerge.Shared([]byte(c.file), setupmerge.Base{}, spec)
		if err != nil || !reflect.DeepEqual(mustJSON(t, form), mustJSON(t, []byte(c.file))) {
			t.Errorf("%s became %s, %v", c.file, form, err)
		}
	}
}

// What sanitize.go does with these two today: a key helper never leaves, a project's trust does.
func TestSetupKeyHelperAndTrust(t *testing.T) {
	if form := shared(t, setupSettings, []byte(`{"apiKeyHelper":"x","model":"opus"}`)); !reflect.DeepEqual(mustJSON(t, form), map[string]any{"model": "opus"}) {
		t.Errorf("shared form %s", form)
	}
	project := contract.PathTokenSpace(setupSpace) + "/web"
	file := func(project string, answer bool) string {
		return fmt.Sprintf(`{"projects":{%q:{"hasTrustDialogAccepted":%v,"hasClaudeMdExternalIncludesApproved":%v,"lastCost":1}}}`, project, answer, answer)
	}
	yes := map[string]any{"projects": map[string]any{project: map[string]any{"hasTrustDialogAccepted": true, "hasClaudeMdExternalIncludesApproved": true}}}
	if form := shared(t, setupClaudeJSON, []byte(file(project, true))); !reflect.DeepEqual(mustJSON(t, form), yes) {
		t.Errorf("shared form %s", form)
	}
	// Claude writes a false by itself, before it asks. It says nothing, whoever stored first.
	if form := shared(t, setupClaudeJSON, []byte(file(project, false))); form != nil {
		t.Errorf("shared form %s", form)
	}
	if stays, err := SetupStays(setupClaudeJSON, []byte(file(project, false)), setupSpaces); err != nil || stays != nil {
		t.Errorf("a line about nothing: %v %v", stays, err)
	}
	no, given := file("/home/new/dev/app/web", false), file("/home/old/dev/app/web", true)
	newer, older := &side{tok: setupTokenizer(t, "/home/new"), file: no}, &side{tok: setupTokenizer(t, "/home/old"), file: given}
	var stored []byte
	for range 2 {
		stored, _ = newer.pass(t, setupClaudeJSON, stored)
		stored, _ = older.pass(t, setupClaudeJSON, stored)
	}
	if !reflect.DeepEqual(mustJSON(t, stored), yes) || older.file != given || newer.file != no {
		t.Errorf("stored %s\nolder %s\nnewer %s", stored, older.file, newer.file)
	}
}

// Claude made its files again, with what it writes into every new one.
func TestSetupFilesThatClaudeMadeAgain(t *testing.T) {
	project := contract.PathTokenSpace(setupSpace) + "/web"
	entry := `[{"scope":"user","version":"1","lastUpdated":"2026-12-01T10:00:00.000Z"}]`
	for lp, c := range map[string]struct{ full, fresh, want, edited string }{
		setupClaudeJSON: {`{"numStartups":300,"mcpServers":{"figma":{"command":"npx"}},"projects":{"` + project + `":{"allowedTools":["Edit"],"hasTrustDialogAccepted":true}}}`,
			`{"numStartups":1,"projects":{"` + project + `":{"allowedTools":[],"mcpServers":{},"hasTrustDialogAccepted":true,"hasClaudeMdExternalIncludesApproved":false}}}`,
			`{"numStartups":1,"projects":{"` + project + `":{"allowedTools":["Edit"],"mcpServers":{},"hasTrustDialogAccepted":true,"hasClaudeMdExternalIncludesApproved":false}},"mcpServers":{"figma":{"command":"npx"}}}`,
			`{"numStartups":300,"mcpServers":{},"projects":{"` + project + `":{"allowedTools":[],"hasTrustDialogAccepted":true}}}`},
		setupSettings: {`{"$schema":"https://x.example","model":"opus","permissions":{"allow":["Bash(ls)","Edit"]}}`, `{"$schema":"https://x.example","theme":"dark"}`,
			`{"$schema":"https://x.example","theme":"dark","model":"opus","permissions":{"allow":["Bash(ls)","Edit"]}}`,
			`{"$schema":"https://x.example","permissions":{"allow":["Edit"]}}`},
		setupPlugins: {`{"version":2,"plugins":{"a@b":` + entry + `,"c@b":` + entry + `,"d@b":` + entry + `}}`, `{"version":2,"plugins":{}}`,
			`{"version":2,"plugins":{"a@b":` + entry + `,"c@b":` + entry + `,"d@b":` + entry + `}}`, `{"version":2,"plugins":{"a@b":` + entry + `}}`},
		setupMarketplaces: {`{"b":` + entry + `,"c":` + entry + `,"d":` + entry + `}`, `{}`, `{"b":` + entry + `,"c":` + entry + `,"d":` + entry + `}`, `{"b":` + entry + `}`},
	} {
		spec := *SetupRuleFor(lp, setupSpaces).Merge
		base := setupmerge.Base{Disk: shared(t, lp, []byte(c.full))}
		for _, file := range []string{c.full, c.edited} {
			if got, places, err := setupmerge.Refill([]byte(file), base, spec); string(got) != file || places != nil || err != nil {
				t.Errorf("%s: a person wrote %s, and it became %s, %v %v", lp, file, got, places, err)
			}
		}
		filled, places, err := setupmerge.Refill([]byte(c.fresh), base, spec)
		if err != nil || len(places) == 0 || string(filled) != c.want {
			t.Errorf("%s: %s, places %q, %v\nwant %s", lp, filled, places, err, c.want)
		}
	}
}

// The workspace is a link, and an older Claude knew a project by the link's path.
func TestSetupLinkedWorkspace(t *testing.T) {
	noPathsOfWindows(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, disk := filepath.Join(dir, "home"), filepath.Join(dir, "disk")
	for _, d := range []string{filepath.Join(home, "dev"), filepath.Join(disk, "app")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(disk, "app"), filepath.Join(home, "dev/app")); err != nil {
		t.Fatal(err)
	}
	profile := contract.PathProfile{Home: home, Spaces: map[string]string{setupSpace: home + "/dev/app"}, TmpRoot: "/tmp/claude-501"}
	tok, err := agentstate.NewTokenizer(SetupProfile(setupClaudeJSON, profile))
	if err != nil {
		t.Fatal(err)
	}
	if profile.Spaces[setupSpace] != home+"/dev/app" || !reflect.DeepEqual(SetupProfile(setupSettings, profile), profile) {
		t.Error("the profile of the other files changed")
	}
	old := fmt.Sprintf(`%q: {"allowedTools": ["Old"], "hasTrustDialogAccepted": true}`, home+"/dev/app/web")
	c := &side{tok: tok, file: fmt.Sprintf(`{"projects": {%s, %q: {"allowedTools": ["Edit"], "lastCost": 1}}}`, old, disk+"/app/web")}
	theirs := `{"projects":{"` + contract.PathTokenSpace(setupSpace) + `/web":{"allowedTools":["Bash(ls)"],"hasTrustDialogAccepted":true}}}`
	stored, _ := c.pass(t, setupClaudeJSON, []byte(theirs))
	if want := strings.Replace(theirs, `"Bash(ls)"`, `"Bash(ls)","Edit"`, 1); string(stored) != want {
		t.Errorf("stored %s, want %s", stored, want)
	}
	if want := fmt.Sprintf(`{"projects": {%s, %q: {"allowedTools": ["Edit", "Bash(ls)"], "lastCost": 1, "hasTrustDialogAccepted": true}}}`, old, disk+"/app/web"); c.file != want {
		t.Errorf("the file is %s\nwant %s", c.file, want)
	}
}

func merge(t *testing.T, lp string, base setupmerge.Base, mine, theirs []byte) ([]byte, []setupmerge.Clash) {
	t.Helper()
	merged, clashes, err := setupmerge.Merge(base, mine, theirs, *SetupRuleFor(lp, setupSpaces).Merge)
	if err != nil {
		t.Fatal(err)
	}
	return merged, clashes
}

func TestSetupRules(t *testing.T) {
	for lp, want := range map[string]SetupRule{"config/skills/pdf/SKILL.md": {}, "config/agents/a.md": {}, "config/rules/CLAUDE.md": {},
		"config/plugins/cache/b/a/1/x.js": {Plugin: true}, "config/plugins/marketplaces/b/settings.json": {Plugin: true}} {
		if got := SetupRuleFor(lp, setupSpaces); got != want {
			t.Errorf("%s: %+v", lp, got)
		}
	}
	if r := SetupRuleFor(setupMemory, nil); r.Merge == nil || !r.Merge.Text || r.Plugin {
		t.Errorf("CLAUDE.md: %+v", r)
	}
	for _, tc := range []struct {
		name, lp, base, mine, theirs, want string
		clashes                            []string
	}{
		{"rules are a set", setupSettings, `{"permissions":{"allow":["a","b"]}}`, `{"permissions":{"allow":["b","mine"]}}`,
			`{"permissions":{"allow":["a","b","theirs"]}}`, `{"permissions":{"allow":["b","theirs","mine"]}}`, nil},
		{"two keys", setupSettings, `{"model":"a","theme":"x"}`, `{"model":"b","theme":"x"}`, `{"model":"a","theme":"y"}`,
			`{"model":"b","theme":"y"}`, nil},
		{"a hook that both changed", setupSettings, hook("a"), hook("mine"), hook("theirs"), hook("theirs"), []string{"/hooks/Stop/*"}},
		{"hooks of two matchers", setupSettings, `{}`, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[]}]}}`,
			`{"hooks":{"PreToolUse":[{"matcher":"Edit","hooks":[]}]}}`,
			`{"hooks":{"PreToolUse":[{"matcher":"Edit","hooks":[]},{"matcher":"Bash","hooks":[]}]}}`, nil},
		{"the status line is one value", setupSettings, `{"statusLine":{"command":"a","padding":0}}`, `{"statusLine":{"command":"b","padding":0}}`,
			`{"statusLine":{"command":"a","padding":2}}`, `{"statusLine":{"command":"a","padding":2}}`, []string{"/statusLine"}},
		{"a server is one value, its env is not", setupClaudeJSON, server(`{"command":"a","args":["1"],"env":{"A":"1"}}`),
			server(`{"command":"b","args":["1"],"env":{"A":"1","B":"2"}}`), server(`{"command":"a","args":["2"],"env":{"A":"3"}}`),
			server(`{"command":"a","args":["2"],"env":{"A":"3","B":"2"}}`), []string{"/mcpServers/figma"}},
		{"the later plugin", setupPlugins, `{"plugins":{"a":[{"version":"1","lastUpdated":"2026-12-01T10:00:00.000Z"}]}}`,
			`{"plugins":{"a":[{"version":"3","lastUpdated":"2026-12-03T10:00:00.000Z"}]}}`, `{"plugins":{"a":[{"version":"2","lastUpdated":"2026-12-02T10:00:00Z"}]}}`,
			`{"plugins":{"a":[{"version":"3","lastUpdated":"2026-12-03T10:00:00.000Z"}]}}`, nil},
		{"the later marketplace", setupMarketplaces, `{"b":{"lastUpdated":"2026-12-01T10:00:00.000Z"}}`, `{"b":{"lastUpdated":"2026-12-02T10:00:00.000Z"}}`,
			`{"b":{"lastUpdated":"2026-12-02T10:00:00.001Z"}}`, `{"b":{"lastUpdated":"2026-12-02T10:00:00.001Z"}}`, nil},
		{"two numbers of days", setupSettings, `{"cleanupPeriodDays":30}`, `{"cleanupPeriodDays":3650}`, `{"cleanupPeriodDays":20}`,
			`{"cleanupPeriodDays":20}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, clashes := merge(t, tc.lp, setupmerge.Base{Disk: []byte(tc.base), Stored: []byte(tc.base)}, []byte(tc.mine), []byte(tc.theirs))
			if !reflect.DeepEqual(mustJSON(t, got), mustJSON(t, []byte(tc.want))) {
				t.Errorf("merged %s, want %s", got, tc.want)
			}
			var paths []string
			for _, c := range clashes {
				paths = append(paths, c.Path)
			}
			if !slices.Equal(paths, tc.clashes) {
				t.Errorf("clashes %v, want %v", paths, tc.clashes)
			}
		})
	}
}

// Another computer never makes Claude delete conversations earlier here (keep.go), and what this one has goes to the others.
func TestSetupNeverKeepsShorter(t *testing.T) {
	spec := *SetupRuleFor(setupSettings, nil).Merge
	for _, c := range [][3]string{ // the file, the merged version, the file after it
		{`{"cleanupPeriodDays":3650}`, `{"cleanupPeriodDays":20,"model":"opus"}`, `{"cleanupPeriodDays":3650,"model":"opus"}`},
		{`{"cleanupPeriodDays":3650,"model":"opus"}`, `{"model":"opus"}`, `{"cleanupPeriodDays":3650,"model":"opus"}`},
		{`{"cleanupPeriodDays":99999}`, `{"cleanupPeriodDays":3650}`, `{"cleanupPeriodDays":99999}`},
		{`{"cleanupPeriodDays":20}`, `{"cleanupPeriodDays":3650}`, `{"cleanupPeriodDays":3650}`},
		{`{"cleanupPeriodDays":20,"model":"opus"}`, `{"model":"opus"}`, `{"model":"opus"}`},
		{`{"model":"opus"}`, `{"cleanupPeriodDays":20,"model":"opus"}`, `{"model":"opus"}`},
		{`{"model":"opus"}`, `{"cleanupPeriodDays":120,"model":"opus"}`, `{"model":"opus","cleanupPeriodDays":120}`},
		{`{"cleanupPeriodDays":"x"}`, `{"cleanupPeriodDays":29}`, `{"cleanupPeriodDays":"x"}`},
		{``, `{"cleanupPeriodDays":20,"model":"opus"}`, `{"model":"opus"}`},
		{``, `{"cleanupPeriodDays":120,"model":"opus"}`, `{"cleanupPeriodDays":120,"model":"opus"}`},
	} {
		next, err := setupmerge.WriteBack([]byte(c[0]), []byte(c[1]), spec)
		if err != nil || !reflect.DeepEqual(mustJSON(t, next), mustJSON(t, []byte(c[2]))) {
			t.Errorf("%s with %s became %s (%v), want %s", c[0], c[1], next, err, c[2])
		}
	}
	if form := shared(t, setupSettings, []byte(`{"cleanupPeriodDays":3650}`)); string(form) != `{"cleanupPeriodDays":3650}` {
		t.Errorf("the shared form is %s", form)
	}
}

// Lunafold's own hooks stay in the file, go nowhere, and do not hide a shared one of the same event and matcher.
func TestSetupOwnHooksHideNothing(t *testing.T) {
	own := `{"matcher":"*","hooks":[{"type":"command","command":"/opt/homebrew/bin/lunafold","args":["hook","Stop"]}]}`
	file := []byte(`{"hooks":{"Stop":[` + own + `]}}`)
	if form := shared(t, setupSettings, file); strings.Contains(string(form), "lunafold") {
		t.Fatalf("shared form %s", form)
	}
	theirs := []byte(hook("bash ~/.claude/done.sh"))
	next, err := setupmerge.WriteBack(file, theirs, *SetupRuleFor(setupSettings, nil).Merge)
	if err != nil || !strings.Contains(string(next), "lunafold") || !strings.Contains(string(next), "done.sh") {
		t.Fatalf("written %s (%v)", next, err)
	}
	// the owner's own hook does hide the shared one
	next, err = setupmerge.WriteBack([]byte(hook("say hi")), theirs, *SetupRuleFor(setupSettings, nil).Merge)
	if err != nil || string(next) != hook("say hi") {
		t.Fatalf("written %s (%v)", next, err)
	}
}

// A value with the token of a folder that this computer does not have is not written, and its absence deletes nothing.
func TestSetupValueOfAnUnknownFolder(t *testing.T) {
	theirs := []byte(`{"permissions":{"additionalDirectories":["@@LF_SPACE:spc_other@@/x","~/notes"]}}`)
	spec := *SetupRuleFor(setupSettings, setupSpaces).Merge
	next, err := setupmerge.WriteBack([]byte(`{}`), theirs, spec)
	if err != nil || strings.Contains(string(next), "spc_other") || !strings.Contains(string(next), "~/notes") {
		t.Fatalf("written %s (%v)", next, err)
	}
	base := setupmerge.Base{Disk: shared(t, setupSettings, next), Stored: theirs}
	if merged, _ := merge(t, setupSettings, base, shared(t, setupSettings, next), theirs); string(merged) != string(theirs) {
		t.Fatalf("merged %s", merged)
	}
}

// side is one computer with its file of the setup, as the job that connects the packages will run it.
type side struct {
	tok  *agentstate.Tokenizer
	file string // on its disk
	base setupmerge.Base
}

// pass takes one pass over the stored version and returns the new one, and whether anything changed.
func (c *side) pass(t *testing.T, lp string, stored []byte) ([]byte, bool) {
	t.Helper()
	spec := *SetupRuleFor(lp, setupSpaces).Merge
	onDisk := tokenized(t, c.tok, lp, c.file)
	file, _, err := setupmerge.Refill(onDisk, c.base, spec)
	if err != nil {
		t.Fatal(err)
	}
	mine, err := setupmerge.Shared(file, c.base, spec)
	if err != nil {
		t.Fatal(err)
	}
	merged, _ := merge(t, lp, c.base, mine, stored)
	next, err := setupmerge.WriteBack(file, merged, spec)
	if err != nil {
		t.Fatal(err)
	}
	c.base = setupmerge.Base{Disk: shared(t, lp, next), Stored: merged}
	if string(c.base.Disk) != string(shared(t, lp, next)) {
		t.Fatal("the base is not what the disk holds")
	}
	changed := string(merged) != string(stored)
	if string(next) != string(onDisk) {
		disk, err := c.tok.DetokenizeFile(lp, next)
		if err != nil {
			t.Fatal(err)
		}
		c.file, changed = string(disk), true
	}
	return merged, changed
}

// A Mac's and a Linux computer's files come together, and then go back and forth without a change.
func TestSetupBetweenAMacAndLinux(t *testing.T) {
	for _, tc := range []struct{ lp, mac, linux string }{
		{setupSettings, `{
  "model": "opus",
  "apiKeyHelper": "/Users/sam/bin/key",
  "env": {"EDITOR": "vim", "MY_TOKEN": "fake", "NOTES": "/Users/sam/notes"},
  "statusLine": {"type": "command", "command": "/opt/homebrew/bin/starship"},
  "permissions": {"allow": ["Bash(ls)", "Bash(open:*)"], "additionalDirectories": ["/Users/sam/notes", "/Volumes/disk"]},
  "hooks": {
    "Stop": [
      {"hooks": [{"type": "command", "command": "afplay /System/Library/Sounds/Glass.aiff"}]},
      {"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/lunafold", "args": ["hook", "Stop"]}]}
    ],
    "PostToolUse": [{"matcher": "Edit", "hooks": [{"type": "command", "command": "/Users/sam/.claude/hooks/format.sh"}]}]
  }
}
`, `{
	"theme": "dark",
	"env": {"OTHER_TOKEN": "fake", "PAGER": "less"},
	"statusLine": {"type": "command", "command": "bash /home/sam/.claude/statusline.sh"},
	"permissions": {"allow": ["Bash(make *)", "Bash(xclip *)"]},
	"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "notify-send done"}]}]}
}
`},
		{setupClaudeJSON, `{"numStartups": 3, "userID": "mac", "mcpServers": {
  "figma": {"command": "/Applications/Figma.app/mcp"},
  "lunafold": {"type": "stdio", "command": "/Users/sam/.lunafold/bin/lunafold", "args": ["mcp"]},
  "db": {"command": "npx", "args": ["db", "/Users/sam/dev/app/x.db"], "env": {"DB_PASSWORD": "fake", "DB_HOST": "localhost"}}},
 "projects": {"/Users/sam/dev/app/web": {"allowedTools": ["Bash(ls)"], "hasTrustDialogAccepted": true, "lastCost": 2}, "/Users/sam/other": {"allowedTools": ["x"]}}}`,
			`{"userID": "linux", "mcpServers": {"git": {"command": "/home/sam/.local/bin/uvx", "args": ["mcp-server-git"]},
  "figma": {"command": "npx", "args": ["figma-mcp"]}},
 "projects": {"/home/sam/dev/app/web": {"allowedTools": ["Edit"], "lastCost": 5}, "/home/sam/dev/app/api": {"hasTrustDialogAccepted": true}}}`},
		{setupPlugins, `{"version": 2, "plugins": {"a@b": [{"scope": "user", "installPath": "/Users/sam/.claude/plugins/cache/b/a/2", "lastUpdated": "2026-12-02T10:00:00.000Z"}]}}`,
			`{"version": 2, "plugins": {"a@b": [{"scope": "user", "installPath": "/home/sam/.claude/plugins/cache/b/a/1", "lastUpdated": "2026-12-01T10:00:00.000Z"}],
 "c@b": [{"scope": "user", "installPath": "/home/sam/.claude/plugins/cache/b/c/1", "lastUpdated": "2026-12-01T10:00:00.000Z"}]}}`},
		{setupMarketplaces, `{"b": {"source": {"source": "github", "repo": "x/b"}, "installLocation": "/Users/sam/.claude/plugins/marketplaces/b", "lastUpdated": "2026-12-02T10:00:00.000Z"}}`,
			`{"own": {"source": {"source": "directory", "path": "/opt/own"}, "installLocation": "/opt/own"}}`},
	} {
		t.Run(filepath.Base(tc.lp), func(t *testing.T) {
			mac := &side{tok: setupTokenizer(t, "/Users/sam"), file: tc.mac}
			linux := &side{tok: setupTokenizer(t, "/home/sam"), file: tc.linux}
			var stored []byte
			stored, _ = mac.pass(t, tc.lp, stored)
			stored, _ = linux.pass(t, tc.lp, stored)
			stored, _ = mac.pass(t, tc.lp, stored)
			for i := range 5 {
				for name, c := range map[string]*side{"mac": mac, "linux": linux} {
					var changed bool
					if stored, changed = c.pass(t, tc.lp, stored); changed {
						t.Fatalf("round %d: the %s changed something: stored %s\ndisk %s", i, name, stored, c.file)
					}
				}
			}
			assertSanitized(t, tc.lp, stored)
			for _, own := range []string{"/Users/", "/home/", "fake", "/opt/", "/Applications", "afplay", "notify-send", "lunafold", "userID", "lastCost"} {
				if strings.Contains(string(stored), own) {
					t.Errorf("%q is stored: %s", own, stored)
				}
			}
			// each computer still has all of its own values, and the other's shared ones
			want := map[string][2][]string{
				setupSettings: {{"/Users/sam/bin/key", `"fake"`, "starship", "open:*", "/Volumes/disk", "afplay", "lunafold", "Bash(make *)", "less", "dark"},
					{"OTHER_TOKEN", "statusline.sh", "xclip", "notify-send", "/home/sam/.claude/hooks/format.sh", "/home/sam/notes", "opus", "Bash(ls)"}},
				setupClaudeJSON: {{"numStartups", "Figma.app", "/Users/sam/.lunafold/bin/lunafold", `"fake"`, "/Users/sam/other", "lastCost", "/Users/sam/.local/bin/uvx", "Edit", "/Users/sam/dev/app/api"},
					{`"linux"`, "figma-mcp", "/home/sam/dev/app/x.db", "Bash(ls)", "lastCost"}},
				setupPlugins:      {{"/Users/sam/.claude/plugins/cache/b/a/2", "/Users/sam/.claude/plugins/cache/b/c/1"}, {"/home/sam/.claude/plugins/cache/b/a/2", "b/c/1"}},
				setupMarketplaces: {{"x/b"}, {"/opt/own", "/home/sam/.claude/plugins/marketplaces/b"}},
			}[tc.lp]
			if tc.lp == setupClaudeJSON && strings.Contains(linux.file, "lunafold") {
				t.Errorf("Lunafold's tools came to a computer without them: %s", linux.file)
			}
			for i, c := range []*side{mac, linux} {
				for _, s := range want[i] {
					if !strings.Contains(c.file, s) {
						t.Errorf("%q is gone from %s", s, c.file)
					}
				}
			}
		})
	}
}

func TestSetupStaysRefusesAndSkips(t *testing.T) {
	for _, in := range []string{`{"env": `, `[1]`, `"x"`} {
		if _, err := SetupStays(setupSettings, []byte(in), nil); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
	for lp, in := range map[string]string{setupSettings: " \n", setupMemory: "say hi", "config/skills/x/settings.json": "{"} {
		if got, err := SetupStays(lp, []byte(in), nil); err != nil || got != nil {
			t.Errorf("%s: %v %v", lp, got, err)
		}
	}
	// shapes that Claude does not write must not stop anything
	for _, in := range []string{`{"hooks":{"Stop":["x",null,1]},"env":"say","permissions":{"allow":{"a":1}},"statusLine":null}`, `{"hooks":[]}`} {
		if _, err := SetupStays(setupSettings, []byte(in), nil); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
	for _, in := range []string{`{"mcpServers":[],"projects":1}`, `{"mcpServers":{"a":1,"b":{"env":1,"args":"x"}},"projects":{"@@LF_SPACE:spc_app@@":{"mcpServers":1,"allowedTools":"x"}}}`,
		`{"projects":{"@@LF_SPACE:spc_app@@/sk-FAKEFAKE":{}}}`} {
		if _, err := SetupStays(setupClaudeJSON, []byte(in), setupSpaces); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
	// a name cannot write on the terminal
	got, err := SetupStays(setupClaudeJSON, []byte(`{"mcpServers":{"a\u001b[2J\u202e\nb`+strings.Repeat("c", 90)+`":{"command":"say"}}}`), nil)
	if err != nil || len(got) != 1 || strings.ContainsAny(got[0].Line, "\x1b\n\u202e") || len(got[0].Line) > 120 {
		t.Errorf("%+v %v", got, err)
	}
}

func TestSetupFileStays(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	dots := filepath.Join(e.home, "dotfiles")
	link := func(name string) {
		t.Helper()
		symlink(t, filepath.Join(dots, filepath.Base(name)), filepath.Join(e.cfg, name))
	}
	writeFile(t, filepath.Join(dots, "settings.json"), "{}")
	writeFile(t, filepath.Join(dots, "skills", "pdf", "SKILL.md"), "x")
	writeFile(t, filepath.Join(dots, "team", "a.md"), "x")
	link("settings.json")
	link("CLAUDE.md") // leads nowhere
	link("skills")
	link("agents/team")
	writeFile(t, filepath.Join(e.cfg, "agents", "own.md"), "x")
	writeFile(t, filepath.Join(e.cfg, "plugins", "installed_plugins.json"), "{}")
	writeFile(t, filepath.Join(e.cfg, "plugins", "marketplaces", "clone", ".git", "HEAD"), "x")
	writeFile(t, filepath.Join(e.cfg, "plugins", "marketplaces", "copy", "a.md"), "x")
	const linked = " stays on this computer: it is a link to another "
	for lp, want := range map[string]*Stay{
		setupSettings:                                {Line: "settings.json" + linked + "file."},
		setupMemory:                                  {Line: "CLAUDE.md" + linked + "file."},
		"config/skills/pdf/SKILL.md":                 {Line: "Folder skills" + linked + "folder."},
		"config/skills/new/deep/SKILL.md":            {Line: "Folder skills" + linked + "folder."},
		"config/agents/team/a.md":                    {Line: "Folder team" + linked + "folder."},
		"config/agents/team":                         nil, // a link in a tree is a file of its own and travels as one
		"config/agents/own.md":                       nil,
		"config/rules/new.md":                        nil,
		setupPlugins:                                 nil,
		setupMarketplaces:                            nil,
		"config/plugins/marketplaces/clone/x/new.md": {Sent: true, Line: "Marketplace clone stays as it is on this computer: Claude updates it with git."},
		"config/plugins/marketplaces/copy/a.md":      nil,
		"config/plugins/marketplaces/new/a.md":       nil,
		"tooling/manifest.json":                      nil,
	} {
		got := e.a.SetupFileStays(lp, filepath.Join(e.cfg, filepath.FromSlash(strings.TrimPrefix(lp, "config/"))))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", lp, got, want)
		}
	}
	global := filepath.Join(e.home, ".claude.json")
	if got := e.a.SetupFileStays(setupClaudeJSON, global); got != nil {
		t.Errorf("a missing ~/.claude.json: %+v", got)
	}
	symlink(t, filepath.Join(dots, "x.json"), global)
	if got := e.a.SetupFileStays(setupClaudeJSON, global); got == nil || got.Line != ".claude.json"+linked+"file." {
		t.Errorf("a linked ~/.claude.json: %+v", got)
	}
	// a link above a clone comes first: nothing of it is sent
	if err := os.Rename(filepath.Join(e.cfg, "plugins", "marketplaces"), filepath.Join(dots, "marketplaces")); err != nil {
		t.Fatal(err)
	}
	link("plugins/marketplaces")
	got := e.a.SetupFileStays("config/plugins/marketplaces/clone/a.md", filepath.Join(e.cfg, "plugins", "marketplaces", "clone", "a.md"))
	if got == nil || got.Sent {
		t.Errorf("a clone below a link: %+v", got)
	}
}
