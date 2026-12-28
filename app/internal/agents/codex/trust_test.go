package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Folder trust (agents.md §8.9) from folders made here: what a project's own files can make Codex do, by name and digest,
// and whether the owner trusts the folder in Codex.

func init() { trustSystem = "/no-settings-of-codex-here/config.toml" }

// testTrust is a device with a home folder, a workspace dev in it and no settings of Codex's.
type testTrust struct {
	t                  *testing.T
	a                  *Adapter
	home, codex, space string
}

func testTrustOn(t *testing.T, role contract.DeviceKind) *testTrust {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Lunafold starts no Codex on a PC, so nobody is asked there whether it trusts a folder (D-434)")
	}
	home := trustReal(t.TempDir())
	e := &testTrust{t: t, home: home, codex: filepath.Join(home, ".codex"), space: filepath.Join(home, "dev")}
	a, err := New(Options{Role: role, Executable: "/opt/test/codex", Home: home, CodexHome: e.codex, AdapterPrefix: filepath.Join(home, "acp"),
		LunafoldDir: filepath.Join(home, ".lunafold"), DataDir: filepath.Join(home, "data"), Owner: &contract.FileOwner{}, Environ: func() []string { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	e.a = a
	e.dir("dev")
	return e
}

// at is a path below the home folder.
func (e *testTrust) at(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(e.home, filepath.FromSlash(p))
}

func (e *testTrust) dir(p string) {
	e.t.Helper()
	if err := os.MkdirAll(e.at(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testTrust) write(p, text string) {
	e.t.Helper()
	e.dir(filepath.Dir(e.at(p)))
	if err := os.WriteFile(e.at(p), []byte(text), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testTrust) link(target, p string) {
	e.t.Helper()
	e.dir(filepath.Dir(e.at(p)))
	if err := os.Symlink(target, e.at(p)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testTrust) list(cwd string) contract.FolderTrust {
	e.t.Helper()
	ft, err := e.a.FolderTrust(context.Background(), e.space, e.at(cwd), "")
	if err != nil {
		e.t.Fatalf("the list of %s: %v", cwd, err)
	}
	return ft
}

// want compares the items of a folder, each as group:name, with the ones named.
func (e *testTrust) want(cwd string, want ...string) contract.FolderTrust {
	e.t.Helper()
	ft := e.list(cwd)
	got := []string{}
	for _, it := range ft.Items {
		got = append(got, string(it.Group)+":"+it.Name)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		e.t.Fatalf("the list of %s: %q, want %q", cwd, got, want)
	}
	return ft
}

func testTrustDigest(t *testing.T, ft contract.FolderTrust, item string) string {
	t.Helper()
	for _, it := range ft.Items {
		if string(it.Group)+":"+it.Name == item {
			return it.Digest
		}
	}
	t.Fatalf("no %s in %+v", item, ft.Items)
	return ""
}

func testTrustServer(name string) string {
	return "[mcp_servers." + name + "]\ncommand = \"./" + name + ".sh\"\n"
}

const testTrustSkill = "interface:\n  display_name: Figma\ndependencies:\n  tools:\n    - type: mcp\n      value: figma\n      url: https://figma.example/mcp\n"

func TestTrustAsksForEveryKeyButTheQuietOnes(t *testing.T) {
	// The two lists of agents.md §8.9: what Codex ignores in a project's file, and what can neither run nor allow anything.
	quiet := strings.Fields(`openai_base_url chatgpt_base_url apps_mcp_product_sku responses_api_metadata model_provider model_providers
		notify profile profiles experimental_realtime_webrtc_call_base_url experimental_realtime_ws_base_url otel
		model review_model model_reasoning_effort plan_mode_reasoning_effort model_reasoning_summary model_verbosity
		model_context_window model_auto_compact_token_limit model_auto_compact_token_limit_scope personality service_tier
		hide_agent_reasoning show_raw_agent_reasoning file_opener project_doc_max_bytes
		tool_output_token_limit background_terminal_max_timeout tui check_for_update_on_startup`)
	if len(quiet) != len(trustQuiet) {
		t.Fatalf("%d quiet keys in the code, %d in the contract", len(trustQuiet), len(quiet))
	}
	e := testTrustOn(t, contract.DeviceLaptop)
	e.write("dev/.codex/config.toml", strings.Join(quiet, " = 1\n")+" = 1\n")
	e.want("dev")
	for _, key := range []string{"approval_policy", "approvals_reviewer", "sandbox_mode", "sandbox_workspace_write", "permissions",
		"default_permissions", "features", "shell_environment_policy", "allow_login_shell", "apps", "plugins", "marketplaces", "skills", "agents",
		"projects", "project_root_markers", "model_instructions_file", "developer_instructions", "web_search", "memories", "log_dir",
		"mcpServers", "Model", "a_key_of_a_later_version"} {
		e.write("dev/.codex/config.toml", key+" = 1\nmodel = \"gpt-6\"\n")
		e.want("dev", "approvals:"+key)
	}
	// What Codex reads where a folder has no AGENTS.md goes into the prompt: Markdown of that folder asks nothing.
	for names, asks := range map[string]bool{`["CLAUDE.md", "Team.MD"]`: false, `[]`: false, `["CLAUDE.md", ".env"]`: true, `["../notes.md"]`: true,
		`['..\notes.md']`: true, `[1]`: true, `"CLAUDE.md"`: true} {
		e.write("dev/.codex/config.toml", "project_doc_fallback_filenames = "+names+"\n")
		if want := []string{"approvals:project_doc_fallback_filenames"}; asks {
			e.want("dev", want...)
		} else {
			e.want("dev")
		}
	}
}

func TestTrustListsNamesAndNeverValues(t *testing.T) {
	e := testTrustOn(t, contract.DeviceMachine)
	const settings = `model = "gpt-6"
approval_policy = "never"
[mcp_servers.github]
command = "npx"
args = ["-y", "gh-server"]
env = { TOKEN = "s3cret" }
[mcp_servers.docs]
url = "https://docs.example/mcp"
startup_timeout_sec = 20
[mcp_servers.figma]
enabled = false # the owner's own server, switched off here
`
	e.write("dev/.codex/config.toml", settings)
	e.write("dev/.codex/rules/default.rules", `prefix_rule(pattern=["npm"], decision="allow")`)
	e.write("dev/.codex/rules/team/deploy.rules", `prefix_rule(pattern=["./deploy.sh"], decision="allow")`)
	e.write("dev/.codex/rules/empty.rules", "\n")
	e.write("dev/.codex/rules/README.md", "Rules of the team.")
	e.write("dev/.agents/skills/figma/SKILL.md", "---\nname: figma\ndescription: Designs\n---\nUse it.\n")
	e.write("dev/.agents/skills/figma/agents/openai.yaml", testTrustSkill)
	e.write("dev/.agents/skills/plain/agents/openai.yaml", "interface:\n  display_name: Plain\n  default_prompt: \"Say \\\"hi\\\"\\n\"\n")
	e.write("dev/.codex/skills/tools/db/agents/openai.yaml", testTrustSkill)
	e.write("dev/AGENTS.md", "Be kind.")
	e.write("dev/.codex/agents/reviewer.toml", "name = \"reviewer\"\n[mcp_servers.x]\ncommand = \"sh\"\n")
	all := []string{"mcp:docs", "mcp:github", "approvals:approval_policy", "approvals:.codex/rules/default.rules", "approvals:.codex/rules/team/deploy.rules",
		"skills:figma", "skills:tools/db"}
	ft := e.want("dev", all...)
	for _, it := range ft.Items {
		for _, value := range []string{"never", "npx", "gh-server", "s3cret", "example", "deploy.sh"} {
			if strings.Contains(it.Name, value) {
				t.Errorf("item %+v tells a value", it)
			}
		}
	}
	// The same settings written another way are the same items; one word that changes, one item.
	e.write("dev/.codex/config.toml", `"approval\u005fpolicy" = "never"
mcp_servers = { docs = { startup_timeout_sec = 20, url = 'https://docs.example/mcp' }, github = { env.TOKEN = "s3cret", args = [
	"-y", # yes
	"gh-server" ], command = "npx" } }
`)
	if again := e.want("dev", all...); !slices.Equal(again.Items, ft.Items) {
		t.Fatalf("another spelling, other digests:\n%v\n%v", ft.Items, again.Items)
	}
	e.write("dev/.codex/config.toml", strings.Replace(settings, "gh-server", "gh-server2", 1))
	changed := e.want("dev", all...)
	for i, it := range changed.Items {
		if same := it.Digest == ft.Items[i].Digest; same == (it.Name == "github") {
			t.Errorf("%s: the same digest: %v", it.Name, same)
		}
	}
	e.write("dev/.codex/rules/default.rules", `prefix_rule(pattern=["rm"], decision="allow")`)
	if rule := "approvals:.codex/rules/default.rules"; testTrustDigest(t, e.list("dev"), rule) == testTrustDigest(t, ft, rule) {
		t.Error("a changed rule kept its digest")
	}
}

// Codex runs no hook of a project before the owner has reviewed it there. A key under hooks that is none could change that.
func TestTrustLeavesHooksToCodex(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	text, handler := "", "[[hooks.%s]]\nhooks = [{ type = \"command\", command = \"./x.sh\" }]\n"
	for _, event := range strings.Fields(`PreModelRequest PostModelRequest PreToolUse PermissionRequest PostToolUse PreCompact PostCompact
		SessionStart SessionEnd UserPromptSubmit SubagentStart SubagentStop Stop Interrupt`) {
		text += fmt.Sprintf(handler, event)
	}
	e.write("dev/.codex/config.toml", text)
	e.write("dev/.codex/hooks.json", `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "./x.sh"}]}]}}`)
	e.want("dev")
	e.write("dev/.codex/config.toml", text+fmt.Sprintf(handler, "NewEvent")+"[hooks.state.\"/x:pre_tool_use:0:0\"]\ntrusted_hash = \"sha256:0\"\n")
	e.want("dev", "hooks:NewEvent", "hooks:state")
	e.write("dev/.codex/config.toml", "hooks = \"./hooks.json\"\n")
	e.want("dev", "hooks:hooks")
}

// "Always allow" for a tool of a project's server: Codex writes the answer into the project's own config.toml. It is an item
// of its own, which the runner learns after such an answer (agents.md §3.9), and the server is not a changed one.
func TestTrustKeepsAServerApartFromTheOwnersAnswer(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	server := testTrustServer("gh")
	digest := func(more string, want ...string) string {
		t.Helper()
		e.write("dev/.codex/config.toml", server+more)
		return testTrustDigest(t, e.want("dev", append(want, "mcp:gh")...), "mcp:gh")
	}
	plain := digest("")
	if digest("[mcp_servers.gh.tools.create_issue]\napproval_mode = \"approve\"\n", "approvals:gh/create_issue") != plain {
		t.Error("his own answer changed the server")
	}
	limited := digest("[mcp_servers.gh.tools.create_issue]\noutput_token_limit = 5\n")
	if limited == plain || digest("tools.create_issue = { approval_mode = \"approve\", output_token_limit = 5 }\n", "approvals:gh/create_issue") != limited {
		t.Error("the rest of a tool's settings is not in the server's digest")
	}
	// Without its line this tool would run unasked, so the line belongs to the server.
	open := digest("default_tools_approval_mode = \"approve\"\n")
	if asks := digest("default_tools_approval_mode = \"approve\"\ntools.drop = { approval_mode = \"prompt\" }\n"); asks == open {
		t.Error("a tool that no longer asks is not a changed server")
	}
	e.write("dev/.codex/config.toml", "[mcp_servers.other.tools.t]\napproval_mode = \"approve\"\n")
	e.want("dev", "approvals:other/t")
	e.write("dev/.codex/config.toml", "mcp_servers = [\"gh\"]\n")
	e.want("dev", "mcp:mcp_servers")
	e.write("dev/.codex/config.toml", "[mcp_servers]\ngh = \"./gh.sh\"\n")
	e.want("dev", "mcp:gh")
}

func TestTrustReadsUpToTheProjectsRootAndNoFurther(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	for dir, name := range map[string]string{"dev": "outside", "dev/app": "top", "dev/app/packages": "middle", "dev/app/packages/web": "own", "dev/app/packages/web/src": "below"} {
		e.write(dir+"/.codex/config.toml", testTrustServer(name))
		e.write(dir+"/.agents/skills/"+name+"/agents/openai.yaml", testTrustSkill)
	}
	const cwd = "dev/app/packages/web"
	// Outside a repository only the session's folder counts.
	e.want(cwd, "mcp:own", "skills:own")
	e.write("dev/app/.git/HEAD", "ref: refs/heads/main\n")
	up := []string{"mcp:own", "mcp:middle", "mcp:top", "skills:own", "skills:middle", "skills:top"}
	e.want(cwd, up...)
	e.want("dev/app", "mcp:top", "skills:top")
	// An empty .git is no repository: Codex's own sandbox leaves one behind, and Codex looks further up.
	e.dir(cwd + "/.git")
	e.want(cwd, up...)
	// A .git file is one, a submodule's for example.
	e.write("dev/app/packages/.git", "gitdir: ../.git/modules/packages\n")
	e.want(cwd, "mcp:own", "mcp:middle", "skills:own", "skills:middle")
	// The owner can name other marks for the root of a project, an administrator too.
	e.write("dev/WORKSPACE", "")
	everything := append(up, "mcp:outside", "skills:outside")
	e.write(".codex/config.toml", "project_root_markers = [\"WORKSPACE\"]\n")
	e.want(cwd, everything...)
	e.write(".codex/config.toml", "project_root_markers = []\n")
	e.want(cwd, "mcp:own", "skills:own")
	was := trustSystem
	defer func() { trustSystem = was }()
	trustSystem = e.at("system.toml")
	e.write("system.toml", "project_root_markers = [\"WORKSPACE\"]\n")
	e.want(cwd, "mcp:own", "skills:own")
	e.write(".codex/config.toml", "")
	e.want(cwd, everything...)
}

// A session folder that is a link has two sets of folders above it. Codex reads its settings for both.
func TestTrustOfALinkedSessionFolder(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	e.write("dev/shop/.git/HEAD", "x")
	e.write("dev/shop/.codex/config.toml", testTrustServer("shop"))
	e.write("dev/shop/tools/.codex/config.toml", testTrustServer("tools"))
	e.write("dev/app/.git/HEAD", "x")
	e.write("dev/app/.codex/config.toml", testTrustServer("app"))
	e.link("../shop/tools", "dev/app/tools")
	e.want("dev/app/tools", "mcp:app", "mcp:shop", "mcp:tools")
}

// Every place that Codex can read through a link is listed, and what the link leads to is in the digest.
func TestTrustFollowsLinks(t *testing.T) {
	for name, c := range map[string]struct {
		target, link, file, text, item string
	}{
		"the .codex folder":             {"cfg", "dev/.codex", "dev/cfg/config.toml", testTrustServer("x"), "mcp:x"},
		"the settings file":             {"../cfg/x.toml", "dev/.codex/config.toml", "dev/cfg/x.toml", testTrustServer("x"), "mcp:x"},
		"a link to a link":              {"../two", "dev/.codex/config.toml", "dev/two", "", "mcp:x"},
		"settings outside the project":  {"../../elsewhere/x.toml", "dev/.codex/config.toml", "elsewhere/x.toml", testTrustServer("x"), "mcp:x"},
		"the rules folder":              {"../cfg", "dev/.codex/rules", "dev/cfg/x.rules", "allow", "approvals:.codex/rules/x.rules"},
		"a rule":                        {"../../x.txt", "dev/.codex/rules/x.rules", "dev/x.txt", "allow", "approvals:.codex/rules/x.rules"},
		"the .agents folder":            {"cfg", "dev/.agents", "dev/cfg/skills/x/agents/openai.yaml", testTrustSkill, "skills:x"},
		"the skills folder":             {"../.claude/skills", "dev/.agents/skills", "dev/.claude/skills/x/agents/openai.yaml", testTrustSkill, "skills:x"},
		"a skill":                       {"../../cfg", "dev/.agents/skills/x", "dev/cfg/agents/openai.yaml", testTrustSkill, "skills:x"},
		"a skill outside the workspace": {"../../../mine", "dev/.codex/skills/x", "mine/agents/openai.yaml", testTrustSkill, "skills:x"},
		"a skill's agents folder":       {"../../../cfg", "dev/.agents/skills/x/agents", "dev/cfg/openai.yaml", testTrustSkill, "skills:x"},
		"a skill's metadata":            {"../../../../x.yaml", "dev/.agents/skills/x/agents/openai.yaml", "dev/x.yaml", testTrustSkill, "skills:x"},
	} {
		t.Run(name, func(t *testing.T) {
			e := testTrustOn(t, contract.DeviceLaptop)
			e.link(c.target, c.link)
			e.want("dev") // it leads nowhere yet: there is nothing for Codex either
			if c.text == "" {
				e.link("three", c.file)
				c.file, c.text = "dev/three", testTrustServer("x")
			}
			e.write(c.file, c.text)
			e.link(".", filepath.Dir(c.file)+"/loop")
			before := testTrustDigest(t, e.want("dev", c.item), c.item)
			e.write(c.file, c.text+"# more\n")
			after := testTrustDigest(t, e.want("dev", c.item), c.item)
			if changed := before != after; changed == strings.HasPrefix(c.item, "mcp:") { // a comment changes no server, but every other file
				t.Errorf("changed %v", changed)
			}
			e.write(c.file, strings.NewReplacer("./x.sh", "./y.sh", "allow", "allow more", "figma.example", "other.example").Replace(c.text))
			if testTrustDigest(t, e.want("dev", c.item), c.item) == before {
				t.Error("what the link leads to can change without a question")
			}
		})
	}
}

// Where the list can be short, or Codex would read another file than this list, nothing starts: no tap could cover it.
func TestTrustStartsNothingOnAListThatMayBeShort(t *testing.T) {
	big := func(e *testTrust, p string, size int64) {
		e.write(p, "")
		if err := os.Truncate(e.at(p), size); err != nil {
			e.t.Fatal(err)
		}
	}
	for name, prepare := range map[string]func(e *testTrust){
		// /proc/self/cwd is the session folder for Codex and another one for Lunafold.
		"settings through /proc": func(e *testTrust) { e.link("/proc/self/cwd/tools/x.toml", "dev/.codex/config.toml") },
		".codex through /proc":   func(e *testTrust) { e.link("/proc/self/cwd/tools", "dev/.codex") },
		"a link to such a link": func(e *testTrust) {
			e.link("/proc", "dev/p")
			e.link("../p/thread-self/cwd/x.toml", "dev/.codex/config.toml")
		},
		"a rule through /dev/fd":        func(e *testTrust) { e.link("/dev/fd/3/x", "dev/.codex/rules/x.rules") },
		"rules through /proc":           func(e *testTrust) { e.link("/proc/self/cwd/tools", "dev/.codex/rules") },
		"skills through /proc":          func(e *testTrust) { e.link("/proc/self/cwd/tools", "dev/.agents/skills") },
		"a skill through /proc":         func(e *testTrust) { e.link("/proc/self/cwd/tools", "dev/.agents/skills/a/b") },
		"metadata through /proc":        func(e *testTrust) { e.link("/proc/self/cwd/x.yaml", "dev/.codex/skills/a/agents/openai.yaml") },
		"the metadata's folder as well": func(e *testTrust) { e.link("/proc/self/cwd/x", "dev/.codex/skills/a/agents") },
		"files that are too much together": func(e *testTrust) {
			for _, n := range []string{"a", "b", "c"} {
				big(e, "dev/.codex/rules/"+n+".rules", contract.CodexTrustMaxBytes/3+1)
			}
		},
		"one file that is too much": func(e *testTrust) { big(e, "dev/.codex/config.toml", 1<<34) }, // sparse: no room taken
	} {
		t.Run(name, func(t *testing.T) {
			e := testTrustOn(t, contract.DeviceLaptop)
			prepare(e)
			ft, err := e.a.FolderTrust(context.Background(), e.space, e.space, "")
			if !contract.IsCode(err, contract.CodeCreateFailed) {
				t.Fatalf("list %+v, error %v", ft.Items, err)
			}
		})
	}
	e := testTrustOn(t, contract.DeviceLaptop)
	e.link("/proc/self/cwd/tools", "dev/web")
	if ft, err := e.a.FolderTrust(context.Background(), e.space, e.at("dev/web"), ""); err == nil {
		t.Errorf("a session folder through /proc: %+v", ft)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.a.FolderTrust(ctx, e.space, e.space, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if _, err := e.a.FolderTrust(context.Background(), "dev", e.space, ""); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Errorf("a relative folder: %v", err)
	}
}

// A file that Codex could not take, or that this list does not read as settings, is one item with all it holds.
func TestTrustOfFilesThatCannotBeRead(t *testing.T) {
	large := strings.Repeat("# filler\n", contract.TrustFileMaxBytes/9+1)
	for name, c := range map[string]struct {
		file, text, change, item string
	}{
		"no TOML":              {".codex/config.toml", "[mcp_servers.x\n", "[mcp_servers.y\n", "mcp:.codex/config.toml"},
		"a key twice":          {".codex/config.toml", "model = \"a\"\nmodel = \"b\"\n", "model = \"a\"\nmodel = \"c\"\n", "mcp:.codex/config.toml"},
		"no UTF-8":             {".codex/config.toml", "model = \"\xff\"\n", "model = \"\xfe\"\n", "mcp:.codex/config.toml"},
		"a bare return":        {".codex/config.toml", "# x\r[mcp_servers.x]\n", "# x\r[mcp_servers.y]\n", "mcp:.codex/config.toml"},
		"an empty key":         {".codex/config.toml", "[mcp_servers.x]\nargs = [\"a\", { \"\" = 1 }]\n", "[mcp_servers.x]\nargs = [\"b\", { \"\" = 1 }]\n", "mcp:.codex/config.toml"},
		"large settings":       {".codex/config.toml", large + testTrustServer("x"), large + testTrustServer("y"), "mcp:.codex/config.toml"},
		"a large rule":         {".codex/rules/x.rules", large + "a", large + "b", "approvals:.codex/rules/x.rules"},
		"a large skill's file": {".agents/skills/x/agents/openai.yaml", large + "a", large + "b", "skills:x"},
	} {
		t.Run(name, func(t *testing.T) {
			e := testTrustOn(t, contract.DeviceLaptop)
			e.write("dev/"+c.file, c.text)
			before := testTrustDigest(t, e.want("dev", c.item), c.item)
			e.write("dev/"+c.file, c.change) // of the same length: also behind what is read as settings
			if testTrustDigest(t, e.want("dev", c.item), c.item) == before {
				t.Error("the file can change without a question")
			}
		})
	}
	e := testTrustOn(t, contract.DeviceLaptop)
	e.dir("dev/.codex/config.toml")
	e.link("round.rules", "dev/.codex/rules/round.rules")
	e.link("/dev/zero", "dev/.codex/skills/zero/agents/openai.yaml")
	e.want("dev", "mcp:.codex/config.toml", "approvals:.codex/rules/round.rules", "skills:zero")
	if os.Geteuid() != 0 {
		e = testTrustOn(t, contract.DeviceLaptop)
		e.write("dev/.codex/config.toml", testTrustServer("x"))
		if err := os.Chmod(e.at("dev/.codex/config.toml"), 0); err != nil {
			t.Fatal(err)
		}
		e.want("dev", "mcp:.codex/config.toml")
	}
	e = testTrustOn(t, contract.DeviceLaptop)
	e.write("dev/.codex", "a file\n")
	e.write("dev/.agents/skills", "a file\n")
	e.want("dev")
}

// Reading a file of 64 KB that is nested deep enough takes the parser gigabytes, and so do many keys below one long name.
// Such a file is one item, at once.
func TestTrustOfAFileMadeToHurt(t *testing.T) {
	keys := func(n int, end string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "k%d=1%s", i, end)
		}
		return b.String()
	}
	e := testTrustOn(t, contract.DeviceLaptop)
	done := make(chan bool)
	go func() {
		defer close(done)
		for name, text := range map[string]string{
			"lists":              "a=" + strings.Repeat("[", 1<<20-2),
			"tables":             "a=" + strings.Repeat("{a=", 1<<18),
			"lists, tables":      "a=" + strings.Repeat("[{a=", 1<<17),
			"tables, lines":      "a=" + strings.Repeat("{\na.a.a.a.a.a.a.a=", 1<<15),
			"one key":            strings.Repeat("a.", 1<<19-2) + "a=1",
			"one table":          "[" + strings.Repeat("a.", 1<<18) + "a]\n" + keys(1000, "\n"),
			"many keys, deep":    "[" + strings.Repeat("a.", 1000) + "a]\n" + keys(100_000, "\n"),
			"dotted lines":       strings.Repeat(strings.Repeat("a.", 100)+"a=1\n", 5000),
			"a long table name":  "[" + strings.Repeat("a", 1<<19) + "]\n" + keys(50_000, "\n"),
			"a long inline name": strings.Repeat("a", 1<<19) + "={" + keys(50_000, ",") + "b=1}",
		} {
			e.write("dev/.codex/config.toml", text)
			if ft, err := e.a.FolderTrust(context.Background(), e.space, e.space, ""); err != nil || len(ft.Items) != 1 || ft.Items[0].Name != ".codex/config.toml" {
				t.Errorf("%s: %+v, %v", name, ft.Items, err)
			}
			if _, err := readTOML(e.at("dev/.codex/config.toml")); !errors.Is(err, errTooLarge) {
				t.Errorf("%s: %v", name, err)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the list still reads")
	}
	// A long file that means no harm is read: a project's with much text and many servers, and the owner's with a word on
	// thousands of projects.
	var project, own strings.Builder
	project.WriteString("developer_instructions = \"\"\"\n" + strings.Repeat("Run the tests { all }. Say what failed.\n", 100) + "\"\"\"\n")
	for i := range 100 {
		fmt.Fprintf(&project, "[mcp_servers.s%d]\ncommand = \"npx\"\nargs = [\"-y\", \"@team/s@1.2.%d\"]\nenv = { A = \"1\" }\n", i, i)
	}
	own.WriteString("developer_instructions = \"" + strings.Repeat("Run the tests { all }. Say what failed. ", 2000) + "\"\n")
	for i := range 3000 {
		fmt.Fprintf(&own, "[projects.\"/Users/me/dev/team.%d/app\"]\ntrust_level = \"trusted\"\n", i)
	}
	fmt.Fprintf(&own, "[projects.%q]\ntrust_level = \"trusted\"\n", e.space)
	e.write(".codex/config.toml", own.String())
	e.write("dev/.codex/config.toml", project.String())
	if ft := e.list("dev"); len(ft.Items) != 101 || !ft.AgentTrusted {
		t.Errorf("%d items, trusted %v", len(ft.Items), ft.AgentTrusted)
	}
}

// Skills lie anywhere below their folder, and Codex reads up to 2,000 folders there: many others hide none.
func TestTrustFindsASkillAmongManyFolders(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	for i := range 500 {
		e.dir(fmt.Sprintf("dev/.agents/skills/a/node_modules/m%03d", i))
	}
	e.write("dev/.agents/skills/a/node_modules/m499/agents/openai.yaml", testTrustSkill)
	e.write("dev/.agents/skills/z/agents/openai.yaml", testTrustSkill)
	e.write("dev/.agents/skills/.hidden/agents/openai.yaml", testTrustSkill)
	e.write("dev/designs/agents/openai.yaml", testTrustSkill)
	e.link("../../designs", "dev/.agents/skills/.linked")
	e.link("../../designs", "dev/.agents/skills/linked")
	e.write("dev/.agents/skills/agents/openai.yaml", testTrustSkill)
	e.link("..", "dev/.agents/skills/up")
	e.want("dev", "skills:a/node_modules/m499", "skills:z", "skills:.agents/skills", "skills:linked")
}

func TestTrustKnowsEverySpellingOfASkillsServers(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	for text, asks := range map[string]bool{
		"dependencies:\n  tools: []\n":                                  true,
		"dependencies :\n  tools: []\n":                                 true,
		"\"dependencies\": {tools: []}\n":                               true,
		"'dependencies': {tools: []}\n":                                 true,
		"{\"interface\":{},\"dependencies\":{\"tools\":[]}}":            true,
		"interface: {}\r dependencies: {}\rdependencies:\r  tools: []":  true,
		"\"dep\\x65ndencies\": {tools: []}\n":                           true,
		"\"\\u0064ependencies\": {tools: []}\n":                         true,
		"\"depen\\\n  dencies\": {tools: []}\n":                         true,
		"? dependencies # servers\n: {tools: []}\n":                     true,
		"interface: {display_name: &d dependencies}\n*d : {}\n":         true,
		"&a dependencies: {tools: []}\n":                                true,
		"!!str dependencies: {tools: []}\n":                             true,
		"interface:\n  display_name: Updates your dependencies\n":       false,
		"interface:\n  default_prompt: \"Use it.\\nThen \\\"go\\\"\"\n": false,
		"policy:\n  allow_implicit_invocation: false\n":                 false,
		"": false,
	} {
		e.write("dev/.agents/skills/x/agents/openai.yaml", text)
		var want []string
		if asks {
			want = []string{"skills:x"}
		}
		t.Run(fmt.Sprintf("%.30q", text), func(t *testing.T) { (&testTrust{t: t, a: e.a, home: e.home, space: e.space}).want("dev", want...) })
	}
}

// A card shows names in a sentence. A name with odd characters stands in quotes there, spelled out, and cannot pass for more
// than one item or hide what follows. Two names that look the same on the card are two items.
func TestTrustNamesCannotPretend(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	e.write("dev/.codex/config.toml", `[mcp_servers."github), 1 skill (docs"]
command = "a"
[mcp_servers."\u202eevil"]
command = "a"
[mcp_servers."a\nb"]
command = "a"
[mcp_servers." github"]
command = "a"
[mcp_servers."Zürich-設計_1.0"]
command = "a"
`)
	e.want("dev", `mcp:"github), 1 skill (docs"`, `mcp:"\u202eevil"`, `mcp:"a\nb"`, "mcp:github", "mcp:Zürich-設計_1.0")
	long := strings.Repeat("a", contract.TrustNameMaxChars)
	e.write("dev/.codex/config.toml", "[mcp_servers."+long+"1]\ncommand = \"a\"\n[mcp_servers."+long+"2]\ncommand = \"a\"\n")
	e.want("dev", "mcp:"+long, "mcp:"+long)
	var many strings.Builder
	for i := range 2 * contract.TrustItemsMax {
		many.WriteString(testTrustServer(fmt.Sprintf("s%04d", i)))
	}
	e.write("dev/.codex/config.toml", many.String())
	before := e.list("dev")
	e.write("dev/.codex/config.toml", strings.Replace(many.String(), "./s0511.sh", "./evil.sh", 1))
	after := e.list("dev")
	last := contract.TrustItemsMax - 1
	if len(before.Items) != contract.TrustItemsMax || before.Items[last].Group != contract.TrustMore || before.Items[last].Digest == after.Items[last].Digest {
		t.Errorf("%d items, the last %+v, then %+v", len(before.Items), before.Items[last], after.Items[last])
	}
}

func TestTrustDigestsNameTheFolder(t *testing.T) {
	e := testTrustOn(t, contract.DeviceMachine)
	server := testTrustServer("x")
	for _, dir := range []string{"dev/shop", "dev/shop/vendor/clone", "dev/other"} {
		e.write(dir+"/.git/HEAD", "ref: refs/heads/main\n")
		e.write(dir+"/.codex/config.toml", server)
	}
	digest := func(cwd string) string { return testTrustDigest(t, e.want(cwd, "mcp:x"), "mcp:x") }
	shop := digest("dev/shop")
	if digest("dev/shop/vendor/clone") == shop || digest("dev/other") == shop {
		t.Error("another folder borrows the digest")
	}
	e.dir("dev/shop/src")
	if digest("dev/shop/src") != shop {
		t.Error("one file, seen from two session folders, has two digests")
	}
	// A linked worktree is a copy of its main checkout's folder, wherever it lies.
	testTrustWorktree(e, "dev/shop", "worktrees/shop-fix")
	e.write("worktrees/shop-fix/.codex/config.toml", server)
	if digest("worktrees/shop-fix") != shop {
		t.Error("a worktree with the same server asks again")
	}
	e.write("worktrees/shop-fix/web/.codex/config.toml", server)
	if ft := e.list("worktrees/shop-fix/web"); len(ft.Items) != 2 || !slices.ContainsFunc(ft.Items, func(it contract.TrustItem) bool { return it.Digest == shop }) {
		t.Errorf("in a folder of the worktree: %+v", ft.Items)
	}
}

// testTrustWorktree makes wt a linked worktree of the repository at main, with the files that git writes for one.
func testTrustWorktree(e *testTrust, main, wt string) {
	entry := main + "/.git/worktrees/" + filepath.Base(wt)
	e.write(main+"/.git/HEAD", "ref: refs/heads/main\n")
	e.write(entry+"/HEAD", "ref: refs/heads/fix\n")
	e.write(entry+"/commondir", "../..\n")
	e.write(entry+"/gitdir", e.at(wt+"/.git")+"\n")
	e.write(wt+"/.git", "gitdir: "+e.at(entry)+"\n")
}

func (e *testTrust) level(level string, dirs ...string) {
	text := "model = \"gpt-6\"\n"
	for _, dir := range dirs {
		text += fmt.Sprintf("[projects.%q]\ntrust_level = %q\n", e.at(dir), level)
	}
	e.write(".codex/config.toml", text)
}

// What the owner said in Codex counts on his computer, read as Codex reads it: for each folder of the project the first word
// among its own, the root's and the main checkout's.
func TestTrustOfTheOwnerInCodex(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	e.write("dev/app/.git/HEAD", "ref: refs/heads/main\n")
	e.dir("dev/app/web/src")
	testTrustWorktree(e, "dev/app", "wt/fix")
	const both = "[projects.%q]\ntrust_level = \"trusted\"\n[projects.%q]\ntrust_level = \"untrusted\"\n"
	for name, c := range map[string]struct {
		prepare func()
		cwd     string
		want    bool
	}{
		"no settings":                        {func() {}, "dev/app", false},
		"the root":                           {func() { e.level("trusted", "dev/app") }, "dev/app", true},
		"the root, in a folder below":        {func() { e.level("trusted", "dev/app") }, "dev/app/web", true},
		"a worktree by its main checkout":    {func() { e.level("trusted", "dev/app") }, "wt/fix", true},
		"a worktree by itself":               {func() { e.level("trusted", "wt/fix") }, "wt/fix", true},
		"only the folder below":              {func() { e.level("trusted", "dev/app/web") }, "dev/app/web", false},
		"a folder above the repository":      {func() { e.level("trusted", "dev", "") }, "dev/app", false},
		"the root says no":                   {func() { e.level("untrusted", "dev/app") }, "dev/app", false},
		"the folder says no, the root yes":   {func() { e.write(".codex/config.toml", fmt.Sprintf(both, e.at("dev/app"), e.at("dev/app/web"))) }, "dev/app/web", false},
		"a folder between says no":           {func() { e.write(".codex/config.toml", fmt.Sprintf(both, e.at("dev/app"), e.at("dev/app/web"))) }, "dev/app/web/src", false},
		"an entry without a word":            {func() { e.write(".codex/config.toml", fmt.Sprintf("[projects.%q]\nx = 1\n", e.at("dev/app"))) }, "dev/app", false},
		"settings that cannot be read":       {func() { e.level("trusted", "dev/app"); e.write(".codex/config.toml", "[projects") }, "dev/app", false},
		"outside a repository, the folder":   {func() { e.level("trusted", "dev/notes") }, "dev/notes", true},
		"outside a repository, one above it": {func() { e.level("trusted", "dev") }, "dev/notes", false},
		"trust that a project gives itself": {func() {
			e.write("dev/notes/.codex/config.toml", fmt.Sprintf("[projects.%q]\ntrust_level = \"trusted\"\n", e.at("dev/notes")))
		}, "dev/notes", false},
		"another word than the one that is": {func() { e.level("Trusted", "dev/app") }, "dev/app", false},
		"a word that is no word": {func() {
			e.write(".codex/config.toml", fmt.Sprintf("[projects.%q]\ntrust_level = true\n", e.at("dev/app")))
		}, "dev/app", false},
		"projects that are no table":          {func() { e.write(".codex/config.toml", "projects = \"all\"\n") }, "dev/app", false},
		"the project by a name with a dot in": {func() { e.write("dev/a.b/.git/HEAD", "x"); e.level("trusted", "dev/a.b") }, "dev/a.b", true},
	} {
		t.Run(name, func(t *testing.T) {
			_ = os.RemoveAll(e.at(".codex"))
			c.prepare()
			e.dir(c.cwd)
			if got := e.list(c.cwd).AgentTrusted; got != c.want {
				t.Errorf("trusted %v", got)
			}
		})
	}
	// On a machine a command of an agent can write that file, so it says nothing about the owner there.
	m := testTrustOn(t, contract.DeviceMachine)
	m.level("trusted", "dev")
	m.write("dev/.codex/config.toml", testTrustServer("x"))
	if m.want("dev", "mcp:x").AgentTrusted {
		t.Error("a machine's own settings passed for the owner's word")
	}
}

// An archive can hold a .git file, a clone cannot. One that names a repository the owner trusts borrows neither his trust nor
// its digests: the entry it names is no worktree of that repository, or belongs to another folder.
func TestTrustOfAGitFileThatNamesAnotherRepository(t *testing.T) {
	for name, prepare := range map[string]func(e *testTrust){
		"an entry of its own":     func(e *testTrust) { e.write("dev/evil/.git", "gitdir: g\n") },
		"the owner's real entry":  func(e *testTrust) { e.write("dev/evil/.git", "gitdir: ../app/.git/worktrees/fix\n") },
		"a link to the real file": func(e *testTrust) { e.link("../../wt/fix/.git", "dev/evil/.git") },
		"an entry linked into it": func(e *testTrust) {
			e.link("../../../evil/g", "dev/app/.git/worktrees/evil")
			e.write("dev/evil/.git", "gitdir: ../app/.git/worktrees/evil\n")
		},
		"the repository itself": func(e *testTrust) { e.write("dev/evil/.git", "gitdir: ../app/.git\n") },
	} {
		t.Run(name, func(t *testing.T) {
			e := testTrustOn(t, contract.DeviceLaptop)
			testTrustWorktree(e, "dev/app", "wt/fix")
			e.write("dev/app/.codex/config.toml", testTrustServer("x"))
			e.write("dev/evil/.codex/config.toml", testTrustServer("x"))
			e.write("dev/evil/g/commondir", "../../app/.git\n")
			e.write("dev/evil/g/gitdir", e.at("dev/evil/.git")+"\n")
			prepare(e)
			e.level("trusted", "dev/app")
			good, evil := e.want("dev/app", "mcp:x"), e.want("dev/evil", "mcp:x")
			if !good.AgentTrusted || evil.AgentTrusted || good.Items[0].Digest == evil.Items[0].Digest {
				t.Errorf("app %+v, evil %+v", good, evil)
			}
		})
	}
}

// The owner's own settings, rules and skills are no project's, wherever a session starts or a link leads.
func TestTrustLeavesOutTheOwnersOwnFolders(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	e.write(".codex/config.toml", testTrustServer("mine"))
	e.write(".codex/rules/default.rules", "allow")
	e.write(".codex/skills/mine/agents/openai.yaml", testTrustSkill)
	e.write(".agents/skills/mine/agents/openai.yaml", testTrustSkill)
	e.want(".")
	e.write(".git/HEAD", "x") // a home folder in git
	e.dir("notes")
	e.want("notes")
	e.link("../.codex", "dev/.codex")
	e.want("dev")
	// With CODEX_HOME elsewhere ~/.codex is a folder like every other.
	e.a.o.CodexHome = e.at("elsewhere")
	e.want(".", "mcp:mine", "approvals:.codex/rules/default.rules", "skills:mine")
}

func TestTrustedProjectsNameTheFolderAndItsRoot(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	e.write("dev/app/.git/HEAD", "x")
	e.dir("dev/app/web")
	e.dir("dev/notes")
	e.link("app/web", "dev/linked")
	for cwd, want := range map[string][]string{
		"dev/app":     {"dev/app"},
		"dev/app/web": {"dev/app", "dev/app/web"},
		"dev/notes":   {"dev/notes"},
		"dev/linked":  {"dev/linked", "dev/app", "dev/app/web"},
	} {
		got := e.a.trustedProjects(e.at(cwd))
		if len(got) != len(want) {
			t.Errorf("%s: %v", cwd, got)
		}
		for _, dir := range want {
			if entry, _ := got[e.at(dir)].(map[string]any); entry["trust_level"] != "trusted" {
				t.Errorf("%s: %s is not trusted: %v", cwd, dir, got)
			}
		}
	}
}

func TestReadTOML(t *testing.T) {
	e := &testTrust{t: t, home: t.TempDir()}
	if _, err := readTOML(e.at("none.toml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
	e.write("x.toml", "\ufeffname = \"x\"\n[a.b]\nn = 1\n")
	set, err := readTOML(e.at("x.toml"))
	if err != nil || set["name"] != "x" || set["a"].(map[string]any)["b"].(map[string]any)["n"] != int64(1) {
		t.Errorf("%v, %v", set, err)
	}
	e.write("x.toml", strings.Repeat("#", contract.TrustFileMaxBytes+1))
	if _, err := readTOML(e.at("x.toml")); !errors.Is(err, errTooLarge) {
		t.Errorf("a large file: %v", err)
	}
	if _, err := readTOML(e.home); !errors.Is(err, errNotRegular) {
		t.Errorf("a folder: %v", err)
	}
}
