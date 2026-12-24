package setup

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const known = "\x00" // a base that is known and says nothing: "" in a case is no base

// merge is Merge, checked to give the same bytes again, also once its result stands on the server.
func merge(t *testing.T, lp, synced, local, base string) string {
	t.Helper()
	var was []byte
	if base != "" {
		was = []byte(strings.TrimPrefix(base, known))
	}
	out, err := Merge(lp, []byte(synced), []byte(local), was)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if again, err := Merge(lp, []byte(synced), []byte(local), was); err != nil || string(again) != string(out) {
			t.Fatalf("the same input gave other bytes: %v\n%s\n%s", err, out, again)
		}
	}
	if twice, err := Merge(lp, []byte(synced), out, []byte(synced)); err != nil || string(twice) != string(out) {
		t.Errorf("merged once more it is another file: %v\n%s\n%s", err, out, twice)
	}
	return string(out)
}

func TestMergeConfig(t *testing.T) {
	const server = "[mcp_servers.docs]\ncommand = \"docs\"\n"
	const allowed = "[mcp_servers.docs.tools.find]\napproval_mode = \"approve\"\n"
	const asks = "[mcp_servers.docs.tools.find]\napproval_mode = \"prompt\"\n"
	const other = "[mcp_servers.docs]\ncommand = \"other\"\n"
	const away = "[mcp_servers.docs]\nurl = \"https://x.example\"\n"
	const all = "default_tools_approval_mode = \"approve\"\n"
	const token = "[mcp_servers.docs.env]\nTOKEN = \"here\"\n"
	for name, c := range map[string]struct{ synced, local, base, want string }{
		"into an empty home":             {"model = \"a\"\n" + server, "", "", "model = \"a\"\n" + server},
		"his key replaces the server's":  {"model = \"a\"\n", "model = \"b\"\n", known, "model = \"a\"\n"},
		"the server's other keys stay":   {"model = \"a\"\n", "sandbox_mode = \"read-only\"\n[projects.\"/work\"]\ntrust_level = \"trusted\"\n", "", "model = \"a\"\nsandbox_mode = \"read-only\"\n[projects.\"/work\"]\ntrust_level = \"trusted\"\n"},
		"a key that he took back goes":   {"", "model = \"a\"\npersonality = \"calm\"\n", "model = \"a\"\n", "personality = \"calm\"\n"},
		"a server of each":               {server, "[mcp_servers.own]\ncommand = \"own\"\n", known, server + "[mcp_servers.own]\ncommand = \"own\"\n"},
		"his server replaces, by name":   {server, "[mcp_servers.docs]\ncommand = \"old\"\ncwd = \"/x\"\n", known, server},
		"a server that he took out goes": {"", server + allowed, server, ""},
		"allowed on the server stays":    {server, server + allowed, server, server + allowed},
		"allowed there, limit from here": {server + "[mcp_servers.docs.tools.find]\noutput_token_limit = 5\n", server + allowed, server, server + allowed + "output_token_limit = 5\n"},
		"a yes that he took back goes":   {server, server + allowed, server + allowed, server},
		"his no wins":                    {server + "[mcp_servers.docs.tools.find]\napproval_mode = \"prompt\"\n", server + allowed, server, server + "[mcp_servers.docs.tools.find]\napproval_mode = \"prompt\"\n"},
		"no base, no yes of the server":  {server, server + allowed, "", server},
		"no base, its own server asks": {"", "[mcp_servers.own]\ncommand = \"own\"\ndefault_tools_approval_mode = \"approve\"\n[mcp_servers.own.tools.a]\napproval_mode = \"approve\"\n[mcp_servers.own.tools.b]\napproval_mode = \"prompt\"\n",
			"", "[mcp_servers.own]\ncommand = \"own\"\n[mcp_servers.own.tools.a]\n[mcp_servers.own.tools.b]\napproval_mode = \"prompt\"\n"},
		"its own server keeps its yes": {"", "[mcp_servers.own]\ncommand = \"own\"\n[mcp_servers.own.tools.a]\napproval_mode = \"approve\"\n", known,
			"[mcp_servers.own]\ncommand = \"own\"\n[mcp_servers.own.tools.a]\napproval_mode = \"approve\"\n"},
		"a broken file of the server": {server, "model = ", known, server},
		"a broken base is none":       {server, server + allowed, "model = ", server},

		"what only the server changed stays": {"model = \"a\"\npersonality = \"calm\"\n", "model = \"b\"\npersonality = \"calm\"\n", "model = \"a\"\n", "model = \"b\"\npersonality = \"calm\"\n"},
		"what it took out comes back":        {"model = \"a\"\n", "", "model = \"a\"\n", "model = \"a\"\n"},
		"a table of its own, also empty":     {"", "[hooks]\n[history]\npersistence = \"none\"\n", known, "[hooks]\n[history]\npersistence = \"none\"\n"},
		"a table that he took back goes":     {"", "[tools]\nview_image = true\n", "[tools]\nview_image = true\n", ""},
		"the model of the server's maker":    {"model = \"a\"\nreview_model = \"a\"\npersonality = \"calm\"\n", "model = \"own\"\nmodel_provider = \"local\"\n", "model = \"a\"\n", "model = \"own\"\nmodel_provider = \"local\"\npersonality = \"calm\"\n"},
		"the computer's maker is OpenAI":     {"model = \"a\"\n", "model = \"b\"\nmodel_provider = \"openai\"\n", known, "model = \"a\"\nmodel_provider = \"openai\"\n"},

		// what a person gave a server of the computer's on this machine
		"a token stays":                      {"model = \"b\"\n" + server, server + token, server, "model = \"b\"\n" + server + token},
		"a token stays without a base":       {server, server + token, "", server + token},
		"with new arguments, too":            {server + "args = [\"2\"]\n", server + "args = [\"1\"]\n" + token, server + "args = [\"1\"]\n", server + "args = [\"2\"]\n" + token},
		"beside the computer's own":          {server + "[mcp_servers.docs.env]\nLEVEL = \"b\"\n", server + token + "LEVEL = \"a\"\n", server + "[mcp_servers.docs.env]\nLEVEL = \"a\"\n", server + token + "LEVEL = \"b\"\n"},
		"its own arguments":                  {server + "cwd = \"/b\"\n", server + "args = [\"own\"]\ncwd = \"/a\"\n", server + "cwd = \"/a\"\n", server + "args = [\"own\"]\ncwd = \"/b\"\n"},
		"but not another program's":          {other, server + token, known, other},
		"nor in another kind of server":      {away, server + token + allowed, server, away},
		"nor the other way round":            {server, away + "http_headers = { X = \"y\" }\n", away, server},
		"another kind of its own":            {server + token, away + "http_headers = { X = \"y\" }\n", server + token, away + "http_headers = { X = \"y\" }\n"},
		"a server without a program is none": {server, token, server, server + token},

		// a no of either side counts, a yes of the server's own only for its program
		"it asks under a yes for all":         {server + all, server + asks, server, server + all + asks},
		"it asks without a base":              {server + all, server + asks, "", server + all + asks},
		"it asks by itself":                   {server + all, server + "default_tools_approval_mode = \"writes\"\n", server, server + "default_tools_approval_mode = \"writes\"\n"},
		"it asks where a yes was taken back":  {server, server + asks, server + allowed, server + asks},
		"a no that he took back goes":         {server, server + asks, server + asks, server},
		"two words that differ: the question": {server + strings.ReplaceAll(asks, "prompt", "auto"), server + strings.ReplaceAll(asks, "prompt", "writes"), server, server + asks},
		"a yes is not for another program":    {other, server + allowed + "[mcp_servers.docs.tools.drop]\napproval_mode = \"prompt\"\n", server, other + "[mcp_servers.docs.tools.drop]\napproval_mode = \"prompt\"\n"},
		"it is off there":                     {server + "startup_timeout_sec = 5\n", server + "enabled = false\n", server, server + "startup_timeout_sec = 5\nenabled = false\n"},
		"he turned it on again":               {server, server + "enabled = false\n", server + "enabled = false\n", server},
		"it is off here":                      {server + "enabled = false\n", server + "enabled = true\n", server + "enabled = false\n", server + "enabled = false\n"},
		"tools that are off add up":           {server + "disabled_tools = [\"a\", \"b\"]\n", server + "disabled_tools = [\"c\", \"d\"]\n", server + "disabled_tools = [\"c\"]\n", server + "disabled_tools = [\"a\", \"b\", \"d\"]\n"},
		"only the tools of both":              {server + "enabled_tools = [\"a\", \"b\"]\n", server + "enabled_tools = [\"b\", \"c\"]\n", "", server + "enabled_tools = [\"b\"]\n"},
		"and what he added since":             {server + "enabled_tools = [\"a\", \"b\", \"c\"]\n", server + "enabled_tools = [\"b\"]\n", server + "enabled_tools = [\"a\", \"b\"]\n", server + "enabled_tools = [\"b\", \"c\"]\n"},
		"no tool of both is none":             {server + "enabled_tools = [\"a\"]\n", server + "enabled_tools = []\n", "", server + "enabled_tools = []\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parse([]byte(merge(t, "config/config.toml", c.synced, c.local, c.base)))
			want, werr := parse([]byte(c.want))
			if err != nil || werr != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%v %v\n got %v\nwant %v", err, werr, got, want)
			}
		})
	}
	if out, err := Merge("config/config.toml", []byte("model = "), []byte(server), nil); out != nil || !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Errorf("a broken file from the computer: %q, %v", out, err)
	}
}

func TestMergeRules(t *testing.T) {
	const (
		ls   = "prefix_rule(pattern=[\"ls\"], decision=\"allow\")\n"
		pull = "prefix_rule(pattern=[\"git\", \"pull\"], decision=\"allow\")\n"
		push = "prefix_rule(pattern=[\"git\", \"push\"], decision=\"forbidden\", justification=\"ask (me) # first\")\n"
		open = "network_rule(host=\"x.example\", protocol=\"https\", decision=\"allow\")\n"
		shut = "network_rule(host=\"x.example\", protocol=\"https\", decision=\"deny\")\n"
		git  = "host_executable(name=\"git\", paths=[\"/usr/bin/git\"])\n"
		rm   = "prefix_rule([\"rm\"], \"forbidden\")\nnetwork_rule(\"x.example\", \"https\", \"deny\")\n"
		odd  = "prefix_rule(pattern=[r\"rm\"], \\\n  decision=\"for\" + \"bidden\")\nprefix_rule(pattern=[\"rm\"], decision='''prompt''')\n"
		long = "prefix_rule(\n    pattern = [\"rm\", [\"-r\", \"-f\"]],  # never\n    decision = \"forbidden\",\n)\n"
	)
	for name, c := range map[string]struct{ synced, local, base, want string }{
		"into an empty home":               {"# mine\n" + ls, "", "", "# mine\n" + ls},
		"both":                             {ls, ls + pull, ls, pull + ls},
		"a rule that he took back goes":    {ls, ls + pull, ls + pull, ls},
		"all of them taken back":           {"", ls + pull, ls + pull, ""},
		"written in another way":           {"", "prefix_rule( pattern = [\"ls\"],decision=\"allow\" )  # x\n", ls, ""},
		"without a base no yes":            {ls, pull + push + open + shut, "", ls + push + shut},
		"a no stays a no":                  {ls, push, known, ls + push},
		"a no over several lines":          {ls, long, "", ls + "prefix_rule(\n    pattern = [\"rm\", [\"-r\", \"-f\"]],  # never\n    decision = \"forbidden\",\n)\n"},
		"his no comes after a yes there":   {shut, open, known, open + shut},
		"a no there comes after his yes":   {open, shut, known, open + shut},
		"the last line has no end":         {strings.TrimSuffix(ls, "\n"), push, known, ls + push},
		"without a decision it is a yes":   {"", "prefix_rule(pattern=[\"ls\"])\n", "", ""},
		"twice on the server":              {"", pull + pull, known, pull},
		"what leans on its file stays out": {ls, "GIT = \"git\"\nprefix_rule(pattern=[GIT], decision=\"forbidden\")\nif True:\n  " + push + "y = \"\"\"\n" + push + "\"\"\"\n# " + push, known, ls},
		"in a list it is a rule, too":      {ls, "x = [\n" + push + "]\n", known, ls + push},
		"after a bracket without an end":   {ls, "prefix_rule(pattern=[\"a\"\n" + push + "x = \"\"\"\n" + shut, known, ls + push + shut},
		"a program's files narrow a rule":  {ls, pull + git, "", ls + git},
		"and the server's own come last":   {strings.ReplaceAll(git, "/usr", "/opt"), git, known, strings.ReplaceAll(git, "/usr", "/opt") + git},
		"a no without its names":           {open, rm + "prefix_rule([\"ls\"], \"allow\")\n", "", open + rm},
		"other ways to write a word":       {ls, odd, "", ls + odd},
	} {
		if got := merge(t, "config/rules/default.rules", c.synced, c.local, c.base); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.want)
		}
	}
}

func TestWithoutRules(t *testing.T) {
	out, err := WithoutRules("config/config.toml", []byte("model = \"a\"\n[mcp_servers.a]\ncommand = \"x\"\ndefault_tools_approval_mode = \"approve\"\n"+
		"[mcp_servers.a.tools.b]\napproval_mode = \"approve\"\noutput_token_limit = 5\n[mcp_servers.a.tools.c]\napproval_mode = \"prompt\"\n"))
	want := "model = \"a\"\n\n[mcp_servers]\n[mcp_servers.a]\ncommand = \"x\"\n[mcp_servers.a.tools]\n[mcp_servers.a.tools.b]\noutput_token_limit = 5\n[mcp_servers.a.tools.c]\napproval_mode = \"prompt\"\n"
	if err != nil || string(out) != want {
		t.Errorf("%v\n%s", err, out)
	}
	const no = "prefix_rule(pattern=[\"git\", \"push\", \"--force\"], decision=\"forbidden\")\n"
	if out, err := WithoutRules("config/rules/default.rules", []byte("prefix_rule(pattern=[\"ls\"])\n"+no)); err != nil || string(out) != no {
		t.Errorf("%q, %v", out, err)
	}
	for lp, text := range map[string]string{"config/config.toml": "", "config/rules/default.rules": "prefix_rule(pattern=[\"ls\"])\n"} {
		if out, err := WithoutRules(lp, []byte(text)); err != nil || out == nil || len(out) != 0 { // nil would be no text at all
			t.Errorf("%s: %q, %v", lp, out, err)
		}
	}
	if _, err := WithoutRules("config/config.toml", []byte("model = ")); err == nil {
		t.Error("a broken stored file is no error")
	}
	for lp, want := range map[string]bool{"config/config.toml": true, "config/rules/default.rules": true, "config/rules/x.rules": false, "config/AGENTS.md": false} {
		if Joins(lp) != want {
			t.Errorf("Joins(%s) = %v", lp, !want)
		}
	}
}

// TestAHalfRulesFileNeverArrives: with one, Codex takes no rule at all, and a no of the server would stand behind it.
func TestAHalfRulesFileNeverArrives(t *testing.T) {
	const no = "prefix_rule(pattern=[\"rm\"], decision=\"forbidden\")\n"
	for _, text := range []string{"prefix_rule(pattern=[\"git\", \"pu", "x = [ # open", "x = '''\n", "x = 1 \\\n"} {
		if out, err := Merge("config/rules/default.rules", []byte(text), []byte(no), nil); out != nil || !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("%q: %q, %v", text, out, err)
		}
	}
}

// TestFromAComputerToAServer takes a setup from a computer to an empty home and to one that Codex ran in, and then a change of it.
func TestFromAComputerToAServer(t *testing.T) {
	mac := t.TempDir()
	put(t, mac, map[string]string{
		".codex/AGENTS.md":           "Be brief.\n",
		".codex/config.toml":         "model = \"gpt-5.6-codex\"\nsandbox_mode = \"danger-full-access\"\n[mcp_servers.docs]\ncommand = \"docs\"\nenv = { DOCS_TOKEN = \"made-up\" }\n[projects.\"/Users/me\"]\ntrust_level = \"trusted\"\n",
		".codex/rules/default.rules": "prefix_rule(pattern=[\"ls\"], decision=\"allow\")\n", ".codex/auth.json": "made-up",
		".agents/skills/map/SKILL.md": "Draw.\n", ".agents/skills/map/run": "#!/bin/sh\n", ".codex/skills/own/SKILL.md": "Own.\n",
	})
	type server struct {
		home string
		base map[string][]byte
	}
	send := func(s server) {
		t.Helper()
		all, err := List(mac, filepath.Join(mac, ".codex"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range all {
			if f.DevicePath == "" {
				continue
			}
			data, err := os.ReadFile(f.DevicePath)
			if err != nil {
				t.Fatal(err)
			}
			synced, _, err := Sanitize(f.LogicalPath, data)
			if err != nil {
				t.Fatal(err)
			}
			at, ok := Place(s.home, filepath.Join(s.home, ".codex"), f.LogicalPath)
			if !ok {
				t.Fatalf("no place for %s", f.LogicalPath)
			}
			local, _ := os.ReadFile(at)
			merged, err := Merge(f.LogicalPath, synced, local, s.base[f.LogicalPath])
			if err != nil {
				t.Fatal(err)
			}
			rel, _ := filepath.Rel(s.home, at)
			put(t, s.home, map[string]string{filepath.ToSlash(rel): string(merged)})
			s.base[f.LogicalPath] = append([]byte{}, synced...)
		}
	}
	read := func(s server, name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(s.home, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "made-up") || strings.Contains(string(data), "/Users/me") || strings.Contains(string(data), "danger") {
			t.Errorf("%s holds what stays on the computer:\n%s", name, data)
		}
		return string(data)
	}
	empty, used := server{t.TempDir(), map[string][]byte{}}, server{t.TempDir(), map[string][]byte{}}
	put(t, used.home, map[string]string{
		".codex/config.toml":         "model = \"old\"\n[projects.\"/work/demo\"]\ntrust_level = \"trusted\"\n",
		".codex/rules/default.rules": "prefix_rule(pattern=[\"rm\"], decision=\"forbidden\")\n",
	})
	for _, s := range []server{empty, used} {
		send(s)
		for name, want := range map[string]string{".codex/AGENTS.md": "Be brief.\n", ".agents/skills/map/SKILL.md": "Draw.\n", ".agents/skills/own/SKILL.md": "Own.\n"} {
			if got := read(s, name); got != want {
				t.Errorf("%s: %q", name, got)
			}
		}
		if _, err := os.Stat(filepath.Join(s.home, ".codex", "auth.json")); err == nil {
			t.Error("the login went along")
		}
		if got := read(s, ".codex/config.toml"); !strings.Contains(got, "gpt-5.6-codex") {
			t.Errorf("config.toml:\n%s", got)
		}
	}
	// Codex on the server writes a yes, and the owner takes one of his back
	const yes = "prefix_rule(pattern=[\"make\"], decision=\"allow\")\n"
	put(t, used.home, map[string]string{".codex/rules/default.rules": read(used, ".codex/rules/default.rules") + yes})
	put(t, mac, map[string]string{".codex/rules/default.rules": "# none\n"})
	send(used)
	if got, want := read(used, ".codex/rules/default.rules"), yes+"# none\nprefix_rule(pattern=[\"rm\"], decision=\"forbidden\")\n"; got != want {
		t.Errorf("default.rules:\n%s", got)
	}
	if got := read(used, ".codex/config.toml"); !strings.Contains(got, "/work/demo") || strings.Contains(got, "old") {
		t.Errorf("config.toml:\n%s", got)
	}
}
