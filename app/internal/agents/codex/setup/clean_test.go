package setup

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// staying are the other keys at the top of Codex's published settings schema (codex-rs/core/config.schema.json at
// rust-v0.179.0). With travels they are all of them.
const staying = `
agents allow_login_shell allow_symlinked_codex_home analytics approval_policy approvals_reviewer apps
apps_mcp_product_sku audio auto_review background_terminal_max_timeout browser_use chatgpt_base_url
check_for_update_on_startup cli_auth_credentials_store cloud code_mode compact_prompt computer_use daybreak
default_permissions desktop developer_instructions disable_paste_burst experimental_compact_prompt_file
experimental_realtime_start_instructions experimental_realtime_webrtc_call_base_url
experimental_realtime_ws_backend_prompt experimental_realtime_ws_base_url experimental_realtime_ws_model
experimental_realtime_ws_startup_context experimental_thread_store experimental_use_unified_exec_tool features
feedback file_opener forced_chatgpt_workspace_id forced_login_method ghost_snapshot goals history hooks
include_apps_instructions include_collaboration_mode_instructions include_environment_context
include_environment_context_time include_permissions_instructions instructions log_dir marketplaces
mcp_enterprise_managed_auth mcp_oauth_callback_port mcp_oauth_callback_url mcp_oauth_credentials_store
mcp_optional_startup_grace_ms memories model_auto_compact_token_limit model_auto_compact_token_limit_scope
model_catalog_json model_context_window model_instructions_file model_post_turn_compact_threshold_percent
model_provider model_providers notice notify openai_base_url orchestrator oss_provider otel permissions
plugins profile profiles project_root_markers projects realtime responses responses_api_metadata rollout_trace
sandbox_mode sandbox_workspace_write service_tier shell_environment_policy skills sqlite_home
suppress_unstable_features_warning thread_unload_delay_secs tool_suggest tui web_search windows`

// clean is Sanitize of a config.toml, read again, with "pointer reason" of each thing taken out.
func clean(t *testing.T, text string) (map[string]any, []string) {
	t.Helper()
	out, items, err := Sanitize("config/config.toml", []byte(text))
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	again, _, err := Sanitize("config/config.toml", []byte(text))
	if err != nil || string(again) != string(out) {
		t.Errorf("the same input gave other bytes: %v", err)
	}
	back, err := parse(out)
	if err != nil {
		t.Fatalf("the result is no TOML: %v\n%s", err, out)
	}
	var named []string
	for _, i := range items {
		if i.File != "config.toml" {
			t.Errorf("%+v", i)
		}
		named = append(named, i.KeyPath+" "+string(i.Reason))
	}
	return back, named
}

func TestOnlyListedKeysTravel(t *testing.T) {
	stay := strings.Fields(staying)
	if n := len(stay) + len(travels); n != 106 {
		t.Errorf("%d keys, the schema has 106", n)
	}
	for _, key := range append(stay, "a_key_of_next_year", "approval_policy", "sandbox_mode", "permissions", "projects", "hooks",
		"model_providers", "profiles", "chatgpt_base_url", "notify", "otel", "cli_auth_credentials_store") {
		if slices.Contains(travels, key) {
			t.Errorf("%s is on both lists", key)
		}
		for _, value := range []string{`"x"`, `true`, `{ a = "x" }`} {
			got, named := clean(t, key+" = "+value+"\npersonality = \"calm\"\n")
			if want := map[string]any{"personality": "calm"}; !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %v", key, got)
			}
			same(t, key, named, []string{"/" + key + " dropped_key"})
		}
	}
	for _, key := range travels {
		if key == "mcp_servers" {
			continue
		}
		if got, named := clean(t, key+" = \"x\"\n"); got[key] != "x" || named != nil {
			t.Errorf("%s: %v, %v", key, got, named)
		}
	}
}

func TestWhatTravelsSaysTheSame(t *testing.T) {
	text := `# a comment
model = "gpt-5.6-codex"
model_reasoning_effort = "high"
project_doc_max_bytes = 65536
project_doc_fallback_filenames = ["CLAUDE.md", "with \"quotes\" and \\ and é"]
[tools]
web_search = { context_size = "high", allowed_domains = ["example.com"], location = { city = "Köln" } }
[mcp_servers.docs]
command = "npx"
args = ["-y", "docs-mcp", "--root", "/Users/me/dev", "--author-name=me/x", "git+ssh://git@example.com/x"]
cwd = "/Users/me/dev"
env_vars = ["DOCS_TOKEN", { name = "OTHER_TOKEN", source = "remote" }]
startup_timeout_sec = 30.0
tool_timeout_sec = 12.5
enabled_tools = []
[mcp_servers.docs.env]
LEVEL = "info"
[mcp_servers.docs.tools.search]
approval_mode = "approve"
[mcp_servers."with.dot"]
url = "https://example.com/mcp?team=a"
bearer_token_env_var = "DOT_TOKEN"
env_http_headers = { Authorization = "DOT_AUTH" }
http_headers = { X-Team = "a" }
`
	want, err := parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	got, named := clean(t, text)
	if !reflect.DeepEqual(got, want) || named != nil {
		t.Errorf("%v\n got %v\nwant %v", named, got, want)
	}
}

func TestTheModelOfAnotherMakerStays(t *testing.T) {
	got, named := clean(t, "model = \"m\"\nreview_model = \"r\"\npersonality = \"calm\"\nmodel_provider = \"mine\"\n[model_providers.mine]\nbase_url = \"https://x\"\n")
	if !reflect.DeepEqual(got, map[string]any{"personality": "calm"}) {
		t.Errorf("%v", got)
	}
	same(t, "taken out", named, []string{"/model dropped_key", "/model_provider dropped_key", "/model_providers dropped_key", "/review_model dropped_key"})
	if got, _ := clean(t, "model = \"m\"\nmodel_provider = \"openai\"\n"); got["model"] != "m" {
		t.Errorf("%v", got)
	}
}

// TestNoSecretComesOut puts a made-up secret in every place that can hold one: known is one with a form that Lunafold
// knows, plain one that only its name gives away.
func TestNoSecretComesOut(t *testing.T) {
	n := 0
	var planted []string
	secret := func(form string) string {
		n++
		planted = append(planted, fmt.Sprintf("made-up-%d-", n))
		return fmt.Sprintf(form, planted[n-1]+"0123456789abcdefghijklmnop")
	}
	known := func() string { return secret("sk-" + "proj-%s") }
	plain := func() string { return secret("%s") }
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	line("# %s", known())
	line("model = %q", known())
	line("model_verbosity = %q", "x "+known()+" y")
	line("project_doc_fallback_filenames = [%q]", known())
	line("experimental_bearer_token = %q", plain())
	line("%q = 1", known())
	line("tools = { web_search = { allowed_domains = [%q], %q = 1 }, list = [{ a = %q }] }", known(), known(), known())
	line("model_providers.x.experimental_bearer_token = %q", plain())
	line("otel.exporter.otlp-http.headers.x-api-key = %q", plain())
	line("shell_environment_policy.set.TOKEN = %q", plain())
	line("mcp_servers.%q = { command = \"x\" }", known())
	line("mcp_servers.odd = %q", known())
	for i, program := range []string{"command = " + quoted(known()), "command = " + quoted("run --token "+plain()), "command = \"x\"\ncwd = " + quoted("/x/"+known()),
		args(known()), args("--api-key", plain()), args("--token=" + plain()), args("-H", "Authorization: Bearer "+plain()), args("-H", "Authorization:Bearer "+plain()),
		args("postgres://me:" + plain() + "@db/x"), args("https://x.example/?api_key=" + plain())} {
		line("[mcp_servers.p%d]\n%s", i, program)
	}
	line("[mcp_servers.a]\ncommand = \"x\"")
	line("env = { API_KEY = %q, LEVEL = %q, OPENAI_API_KEY = %q, AWS_PROFILE = %q, DB = %q, %q = \"1\" }", plain(), known(), plain(), plain(),
		"postgres://me:"+plain()+"@db/x", known())
	line("env_vars = [%q, { name = %q }]", known(), known())
	line("bearer_token = %q", plain())
	line("bearer_token_env_var = %q", known())
	line("http_headers_helper = %q", "/bin/print "+plain())
	line("http_headers = { Authorization = %q, X-Api-Key = %q, X-Team = %q }", "Bearer "+plain(), plain(), known())
	line("env_http_headers = { X-Team = %q }", known())
	line("oauth = { client_id = \"me\", client_secret = %q }", plain())
	line("scopes = [%q]", known())
	line("tools.%q.approval_mode = \"approve\"", known())
	line("new_key = %q", plain())
	for i, address := range []string{"https://" + plain() + "@x.example/mcp", "https://me:" + plain() + "@x.example/mcp",
		"https://x.example/mcp?access_token=" + plain() + "&team=a", "https://x.example/mcp?q=" + known(), "https://" + plain() + "%zz@x.example/"} {
		line("[mcp_servers.u%d]\nurl = %q", i, address)
	}
	out, items, err := Sanitize("config/config.toml", []byte(b.String()))
	if err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	named, _ := json.Marshal(items)
	for _, s := range planted {
		if strings.Contains(string(out)+string(named), s) {
			t.Errorf("%s came out", s)
		}
	}
	back, err := parse(out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	a := table(back, "mcp_servers", "a")
	if a["oauth"].(map[string]any)["client_id"] != "me" || table(back, "mcp_servers", "u2")["url"] != "https://x.example/mcp?team=a" ||
		table(back, "mcp_servers", "u0")["url"] != "https://x.example/mcp" {
		t.Errorf("too much is gone:\n%s", out)
	}
	if strings.Contains(string(out), "mcp_servers.p") || strings.Contains(string(out), "mcp_servers.u4") {
		t.Errorf("a program that lost its key goes:\n%s", out)
	}
}

func quoted(s string) string { return fmt.Sprintf("%q", s) }

// args are the lines of a server that starts x with these arguments.
func args(words ...string) string {
	raw, _ := json.Marshal(words)
	return "command = \"x\"\nargs = " + string(raw)
}

// TestKeysThatOnlyTheirPlaceGivesAway: none of them has a form that Lunafold knows. One place at a time.
func TestKeysThatOnlyTheirPlaceGivesAway(t *testing.T) {
	const key = "Zq7pX2mK9vT4wR8nB3cL6yH1" // made up
	for _, lines := range []string{
		args("--header=Authorization: Bearer " + key), args("--header", "X-Api-Key:"+key), args("-e", "DB_PASS="+key), args("-u", "me:"+key),
		args("--auth", key), args("-c", "export TOKEN="+key+"; run"), args(key), args("redis://:" + key + "@h:6379"), args("https://" + key + "@h/r"),
		args("git+https://" + key + "@h/r"), args("--url=https://h/?api_key=" + key), args("https://h/s/" + key + "/sse"), args(`{"token":"` + key + `"}`),
		`env = { DB_PASS = "` + key + `" }`, `env = { DOCS_KEY = "` + key + `" }`, `env = { REDIS_URL = "redis://:` + key + `@h:6379" }`, `env = { ID = "` + key + `" }`,
		`env = { GIT_URL = "https://` + key + `@h/r" }`, `env = { HEADERS = "Authorization: Bearer ` + key + `" }`, `http_headers = { X-Key = "` + key + `" }`,
		`env_vars = ["` + key + `", "TOKEN=` + key + `", { name = "` + key + `" }]`, `bearer_token_env_var = "` + key + `"`, `env_http_headers = { X = "Bearer ` + key + `" }`,
		`url = "https://h/mcp?key=` + key + `"`, `url = "https://h/s/` + key + `/mcp"`, `url = "https://h/mcp#access_token=` + key + `"`,
		`env = ["` + key + `"]`, `http_headers = "` + key + `"`, // no table, as in the file of another tool
	} {
		out, items, err := Sanitize("config/config.toml", []byte("[mcp_servers.a]\n"+lines+"\n"))
		if named, _ := json.Marshal(items); err != nil || len(items) == 0 || strings.Contains(string(out)+string(named), key) {
			t.Errorf("%s\n%v %s\n%s", lines, err, named, out)
		}
	}
	for _, lines := range []string{
		args("run", "-i", "-e", "GITHUB_TOKEN", "ghcr.io/x/y@sha256:"+strings.Repeat("0a1b", 16)), args("mcp-remote", "https://x.example/mcp", "--header", "Authorization:${AUTH}"),
		args("-y", "hf_mcp_server", "npm_publish", "--session-token-ttl", "60"), args("git+https://x.example/y@" + strings.Repeat("0a1b", 10)),
		`env = { DOCS_KEY = "$DOCS_KEY", MODE = "auth" }`, `env_vars = ["DOCS_TOKEN", "HF_TOKEN"]`, `oauth = { client_id = "` + key + `" }`, // an id is no secret
	} {
		want, err := parse([]byte("[mcp_servers.a]\n" + lines + "\n"))
		if got, named := clean(t, "[mcp_servers.a]\n"+lines+"\n"); err != nil || !reflect.DeepEqual(got, want) || named != nil {
			t.Errorf("%s\n%v %v\n%v", lines, err, named, got)
		}
	}
}

// TestANameLikeATokenStays: the tool hf_jobs is one of Hugging Face's own server, and a no to it has to arrive.
func TestANameLikeATokenStays(t *testing.T) {
	const server = "[mcp_servers.hf_hub]\nurl = \"https://x.example/mcp\"\ndefault_tools_approval_mode = \"approve\"\n"
	text := server + "disabled_tools = [\"hf_jobs\", \"npm_publish\"]\n[mcp_servers.hf_hub.tools.hf_hub_query_and_download]\napproval_mode = \"prompt\"\n[mcp_servers.hf_hub.tools.sk-2]\napproval_mode = \"prompt\"\n"
	want, err := parse([]byte(text))
	if got, named := clean(t, text); err != nil || !reflect.DeepEqual(got, want) || named != nil {
		t.Errorf("%v, %v\n%v", err, named, got)
	}
	key := "hf_" + strings.Repeat("aB3", 12)
	for _, no := range []string{"disabled_tools = [\"" + key + "\"]\n", "[mcp_servers.hf_hub.tools." + key + "]\napproval_mode = \"prompt\"\n"} {
		got, named := clean(t, server+"tools.a.approval_mode = \"approve\"\n"+no)
		if s := table(got, "mcp_servers", "hf_hub"); s == nil || strings.Contains(fmt.Sprint(s), "approve") || strings.Contains(fmt.Sprint(s, named), key) || len(named) != 1 {
			t.Errorf("a no was taken out, and the yeses stand: %v, %v", s, named)
		}
	}
}

func TestNamesOfVariablesStayInArguments(t *testing.T) {
	text := "[mcp_servers.a]\nargs = [\"--header\", \"Authorization: Bearer ${DOCS_TOKEN}\", \"--token\", \"${DOCS_TOKEN}\", \"--auth\", \"--port\", \"80\"]\n"
	want, _ := parse([]byte(text))
	if got, named := clean(t, text); !reflect.DeepEqual(got, want) || named != nil {
		t.Errorf("%v, %v", got, named)
	}
}

func TestNoTOMLNeverGoes(t *testing.T) {
	key := "sk-" + "proj-made-up"
	for name, text := range map[string]string{
		"no TOML": "model = \"a\"\nkey = " + key + "\n", "a key twice": "model = \"" + key + "\"\nmodel = \"b\"\n", "JSON": `{"model": "` + key + `"}`,
		"an empty key": "tools = [\"" + key + "\", { \"\" = 1 }]\n", "too large": "#" + strings.Repeat("x", contract.TrustFileMaxBytes),
		"too deep": "tools = " + strings.Repeat("[", 60000) + strings.Repeat("]", 60000), "not UTF-8": "model = \"\xff\xfe\"\n",
	} {
		out, items, err := Sanitize("config/config.toml", []byte(text))
		if out != nil || items != nil || !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("%s: %d bytes, %v, %v", name, len(out), items, err)
		} else if strings.Contains(err.Error(), key) {
			t.Errorf("%s: the error holds the file's text: %v", name, err)
		}
	}
}

func TestSanitizeRules(t *testing.T) {
	const (
		key = "Zq7pX2mK9vT4wR8nB3cL6yH1" // made up
		ls  = "prefix_rule(pattern=[\"ls\"], decision=\"allow\")\n"
		rm  = "prefix_rule(pattern=[\"rm\"], decision=\"forbidden\")\n"
	)
	allow := func(words ...string) string {
		raw, _ := json.Marshal(words)
		return "prefix_rule(pattern=" + string(raw) + ", decision=\"allow\")"
	}
	for text, want := range map[string]string{
		// nothing in them is a key
		ls + "x = 'é'  # mine\r\n" + allow("gh", "auth", "token"):                     ls + "x = 'é'  # mine\r\n" + allow("gh", "auth", "token"),
		rm + strings.ReplaceAll(ls, "ls", "./npm_publish.sh"):                         rm + strings.ReplaceAll(ls, "ls", "./npm_publish.sh"),
		"prefix_rule([\"sk-deploy\"], \"forbidden\", not_match=[[\"hf_upload.py\"]])": "prefix_rule([\"sk-deploy\"], \"forbidden\", not_match=[[\"hf_upload.py\"]])",
		"": "",
		// a comment and a yes with one stay here by themselves
		"# sk-" + "proj-" + key + "\n" + rm + ls + "# token: " + key:       "\n" + rm + ls,
		rm + ls + allow("curl", "-H", "Authorization: Bearer "+key) + "\n": rm + ls + "\n",
		rm + allow("bash", "-lc", "PGPASSWORD="+key+" psql") + "\n" + ls:   rm + "\n" + ls,
		allow("x", "--token", key) + "\n" + allow("x", "--token="+key):     "\n",
		allow("mysql", "-p"+key) + "\n" + allow("https://me:"+key+"@h"):    "\n",
		"prefix_rule(\n  pattern=[\"x\"],  # " + key + "\n)\n" + ls:        "\n" + ls,
		// a no with one takes the yeses with it
		ls + rm + strings.Replace(allow("x", "--token", key), "allow", "forbidden", 1) + "\n":                   "\n" + rm + "\n",
		"network_rule(host=\"https://x.example/?token=made-up\", protocol=\"https\", decision=\"deny\")\n" + ls: "\n\n",
		// what no server can read stays here, and the line of it does not
		"host_executable(name=\"git\", paths=[\"C:\\\\Git\\\\git.exe\", r\"C:\\Git\\git.exe\", \"/usr/bin/git\"])\n": "host_executable(name=\"git\", paths=[  \"/usr/bin/git\"])\n",
		"host_executable(name=\"git\", paths=[r'C:\\git.exe'])\n":                                                    "host_executable(name=\"git\", paths=[])\n",
	} {
		out, items, err := Sanitize("config/rules/x.rules", []byte(text))
		if err != nil || string(out) != want {
			t.Errorf("%v\n got %q\nwant %q", err, out, want)
		}
		var named []contract.Redaction
		if strings.Contains(text, key) || strings.Contains(text, "made-up") {
			named = []contract.Redaction{{File: "rules/x.rules", Reason: contract.RedactionSecretValue}}
		}
		if !reflect.DeepEqual(items, named) {
			t.Errorf("%q: %+v", text, items)
		}
	}
	for _, text := range []string{
		ls + "prefix_rule(pattern=[\"a\"", ls + "x = \"\"\"\n" + ls, "prefix_rule(pattern=[\"ls], decision=\"allow\")\n" + ls, ls + ")\n", ls + "x = 1 \\\n", ls + "x = 1 \\",
		"TOKEN = \"" + key + "\"\nprefix_rule(pattern=[\"x\", TOKEN])\n", "if True:\n  " + allow("x", "--token", key), allow("a") + "; " + allow("x", "--token", key),
	} {
		if out, items, err := Sanitize("config/rules/default.rules", []byte(text)); out != nil || items != nil || !contract.IsCode(err, contract.CodeInvalidRequest) || strings.Contains(err.Error(), key) {
			t.Errorf("%q goes: %q, %v, %v", text, out, items, err)
		}
	}
}

func TestOtherFilesGoAsTheyAre(t *testing.T) {
	text := "\xff not text\x00"
	for _, lp := range []string{"config/AGENTS.md", "config/prompts/a.md", "config/skills/a/run", "config/skills/a/config.toml"} {
		if out, items, err := Sanitize(lp, []byte(text)); string(out) != text || items != nil || err != nil {
			t.Errorf("%s: %q, %v, %v", lp, out, items, err)
		}
	}
	for _, lp := range []string{"config/settings.json", "config/auth.json", "config/redactions.json", "config/rules/../auth.json", "config/rules/README.md", "config/rules/default.rules~"} {
		if out, _, err := Sanitize(lp, []byte("{}")); out != nil || !contract.IsCode(err, contract.CodeNotSupported) {
			t.Errorf("%s: %q, %v", lp, out, err)
		}
	}
}
