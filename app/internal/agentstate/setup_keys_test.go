package agentstate_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// No key of the setup leaves its computer, and the rest of the setup goes on (state.md §13.7, D-874).

const (
	envValue = "Zq7-value-of-a-dotenv-4411"
	quoted   = `pa"ss\wo-rd-9921-X`
)

// without fails when the hub has one of values, in a file, in the row of one or in a warning.
func (f *fleet) without(t *testing.T, values []string, cs ...*computer) {
	t.Helper()
	look := func(where, text string) {
		for _, v := range values {
			if strings.Contains(text, v) || strings.Contains(text, strings.Trim(asJSON(t, v), `"`)) {
				t.Errorf("%s has the value %q", where, v)
			}
		}
	}
	page, err := f.storage.Index(context.Background(), ns, contract.IndexOptions{Limit: contract.PageMax})
	must(t, err)
	for _, e := range page.Entries {
		look("the row of "+e.Path, asJSON(t, e))
		for _, c := range e.Chunks {
			if data, ok := f.storage.Blob(c.SHA256); ok {
				look(e.Path, string(data))
			}
		}
	}
	for _, c := range cs {
		look("a warning of "+c.name, asJSON(t, c.s.Warnings()))
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	must(t, err)
	return string(data)
}

// A value of a .env file, also one with a quote in it, stays where it stands. What is beside it goes, comes and is taken back
// as ever.
func TestAnOwnValueStaysAtItsPlace(t *testing.T) {
	t.Parallel()
	f := newFleet()
	q := asJSON(t, quoted)
	settings := `{"model":"opus","env":{"FOO":"` + envValue + `","BAR":` + q + `,"DEBUG":"1"},"permissions":{"allow":["Bash(rm:*)","Bash(ls:*)","Bash(link --project ` + envValue + `)"]}}`
	servers := `{"mcpServers":{"a":{"command":"srv","args":["--label",` + q + `]},"b":{"type":"http","url":"https://mcp.example.com/x","headers":{"X-Team":"` + envValue + `"}},"c":{"command":"plain"}}}`
	book := f.laptop(t, bookID, "MacBook", map[string]string{"settings.json": settings})
	book.write(t, "~/.claude.json", servers)
	book.secrets(t, envValue, quoted, ownSecret)
	desk := f.laptop(t, deskID, "Desktop", nil)
	f.meet(t, book, desk)
	values := []string{envValue, quoted}
	f.without(t, values, book, desk)
	want(t, "of this computer", "settings.json", settings, book)
	want(t, "of this computer", "~/.claude.json", servers, book)
	holds(t, "what is beside it", "settings.json", []string{`"opus"`, `"DEBUG"`, "Bash(ls:*)", "Bash(rm:*)"}, desk)
	holds(t, "what is beside it", "~/.claude.json", []string{`"c"`}, desk)

	later(t)
	text := strings.Replace(desk.read(t, "settings.json"), "opus", "sonnet", 1)
	for _, rule := range []string{`"Bash(rm:*)",`, `"Bash(rm:*)"`} {
		text = strings.Replace(text, rule, "", 1)
	}
	desk.write(t, "settings.json", text)
	f.meet(t, desk, book)
	got := book.read(t, "settings.json")
	if strings.Contains(got, "rm:*") {
		t.Errorf("a permission that was taken back is still allowed: %s", got)
	}
	holds(t, "after a change of the other one", "settings.json", []string{`"sonnet"`, envValue, strings.Trim(q, `"`), "Bash(link --project " + envValue + ")"}, book)
	f.without(t, values, book, desk)
	f.idle(t, book, desk)
}

// In CLAUDE.md a placeholder stands for a key, here and in what the other one writes beside it.
func TestAMemoryWithAKey(t *testing.T) {
	t.Parallel()
	f := newFleet()
	book := f.laptop(t, bookID, "MacBook", map[string]string{"CLAUDE.md": "be brief\nthe deploy key is " + plantedKey + "\nthe project is " + envValue + "\n"})
	book.secrets(t, envValue, ownSecret)
	desk := f.laptop(t, deskID, "Desktop", nil)
	f.meet(t, book, desk)
	values := []string{envValue, plantedKey}
	f.without(t, values, book, desk)
	holds(t, "a memory with a key", "CLAUDE.md", []string{"be brief\nthe deploy key is @@LF_SECRET:", "the project is @@LF_SECRET:"}, desk)
	later(t)
	desk.write(t, "CLAUDE.md", strings.Replace(desk.read(t, "CLAUDE.md"), "be brief", "be brief and kind", 1)+"written on the desktop\n")
	f.meet(t, desk, book)
	want(t, "with this computer's own values", "CLAUDE.md",
		"be brief and kind\nthe deploy key is "+plantedKey+"\nthe project is "+envValue+"\nwritten on the desktop\n", book)
	f.without(t, values, book, desk)
	f.idle(t, book, desk)
}

// A script or a skill with a key in it stays whole on its computer, the computer says so, and the version from before stays
// with the others. In a plugin, which anybody can get, only a value of a .env file counts.
func TestAFileWithAKeyStaysHere(t *testing.T) {
	t.Parallel()
	f := newFleet()
	const plugin = "plugins/cache/m/p/1.0.0/"
	book := f.laptop(t, bookID, "MacBook", map[string]string{"CLAUDE.md": "x\n", "hooks/env.sh": "export TOKEN=" + plantedKey + "\n",
		"skills/deploy/SKILL.md": "# deploy\n", "skills/deploy/run.sh": "API=" + envValue + " ./deploy\n", "commands/c.md": "call it\n",
		plugin + "docs.md": "such as " + plantedKey + "\n", plugin + "mine.js": "const api = '" + envValue + "'\n"})
	book.secrets(t, envValue, ownSecret)
	desk := f.laptop(t, deskID, "Desktop", nil)
	f.meet(t, book, desk)
	later(t)
	book.write(t, "commands/c.md", "call it with "+plantedKey+"\n")
	f.meet(t, book, desk)
	f.without(t, []string{envValue}, book, desk)
	want(t, "before it got a key", "commands/c.md", "call it\n", desk)
	want(t, "beside the script", "skills/deploy/SKILL.md", "# deploy\n", desk)
	want(t, "a plugin's example", plugin+"docs.md", "such as "+plantedKey+"\n", desk)
	left := []string{"config/commands/c.md", "config/hooks/env.sh", "config/" + plugin + "mine.js", "config/skills/deploy/run.sh"}
	for _, lp := range left {
		want(t, "a file with a key", strings.TrimPrefix(lp, "config/"), map[bool]string{true: "call it\n"}[lp == left[0]], desk)
	}
	w := book.warned("config_files_skipped")
	if w == nil {
		t.Fatal("nothing says that files stay")
	}
	paths := asJSON(t, w.Details["paths"])
	for _, lp := range left {
		if !strings.Contains(paths, lp) {
			t.Errorf("the warning names %s, not %s", paths, lp)
		}
	}
	list, _ := f.stored(t, "config/devices/"+bookID+"/skipped.json")
	if n := strings.Count(list, `"has_key"`); n != len(left) {
		t.Errorf("the list of what stays: %s", list)
	}
	f.idle(t, book, desk)

	later(t)
	book.write(t, "commands/c.md", "call it twice\n")
	f.meet(t, book, desk)
	want(t, "without a key again", "commands/c.md", "call it twice\n", book, desk)
	if slices.Contains(strings.Split(asJSON(t, book.warned("config_files_skipped")), `"`), left[0]) {
		t.Error("the warning still names the file")
	}
}

// What stays on a computer is named on the others, so that a person with a new one knows what to set there (state.md §13.8).
func TestWhatStaysIsNamedOnTheOthers(t *testing.T) {
	t.Parallel()
	f := newFleet()
	server := `{"mcpServers":{"issues":{"command":"srv","env":{"ISSUES_TOKEN":"` + plantedKey + `"}}}}`
	book := f.laptop(t, bookID, "MacBook", map[string]string{"settings.json": `{"model":"opus","env":{"CI_TOKEN":"` + envValue + `"}}`,
		"hooks/env.sh": "export TOKEN=" + plantedKey + "\n", "hooks/ok.sh": "echo ok\n"})
	book.write(t, "~/.claude.json", server)
	book.secrets(t, envValue, ownSecret)
	mini := f.laptop(t, deskID, "Mac mini", nil)
	stays := func(when string, want ...restore.Cannot) {
		t.Helper()
		if got := mini.s.Restore().Cannot; !slices.Equal(got, want) {
			t.Errorf("%s: %+v", when, got)
		}
	}
	f.meet(t, book, mini)
	token := restore.Cannot{What: "Variable CI_TOKEN", Why: "it stays on MacBook"}
	key := restore.Cannot{What: "The key of MCP server issues", Why: "it stays on MacBook"}
	file := restore.Cannot{What: "hooks/env.sh", Why: "it has a key in it, and stays on MacBook"}
	stays("on a new computer", key, token, file)
	if c := book.s.Restore().Cannot; len(c) != 0 {
		t.Errorf("its own keys: %+v", c)
	}

	// What the owner sets here is missed no more.
	later(t)
	mini.write(t, "~/.claude.json", strings.Replace(mini.read(t, "~/.claude.json"), `"env":{}`, `"env":{"ISSUES_TOKEN":"`+plantedKey+`"}`, 1))
	mini.write(t, "hooks/env.sh", "export TOKEN=mine\n")
	f.meet(t, mini, book)
	stays("with a key of its own", token)

	// Many are counted.
	later(t)
	book.write(t, "settings.json", `{"model":"opus","env":{"A_TOKEN":"`+envValue+`","B_TOKEN":"`+envValue+`","CI_TOKEN":"`+envValue+`"}}`)
	f.meet(t, book, mini)
	stays("three", restore.Cannot{What: "3 keys of the setup", Why: "they stay on MacBook"})
	f.without(t, []string{envValue}, book, mini)
	f.idle(t, book, mini)
}

// While a computer from before D-874 is at work, a computer sends its setup the way it did then: without its keys too.
func TestKeysStayBesideAnOlderComputer(t *testing.T) {
	t.Parallel()
	f := newFleet()
	old := f.olderLaptop(t, laptop2ID, "Old Mac", nil)
	f.row(laptop2ID).Presence = contract.PresenceOnline
	book := f.laptop(t, bookID, "MacBook", map[string]string{
		"settings.json": `{"model":"opus","env":{"SERVICE_API_KEY":"` + envValue + `"},"permissions":{"allow":["Bash(ls:*)","Bash(login ` + envValue + `)","Bash(curl -u me:` + plantedKey + `)"]}}`,
		"CLAUDE.md":     "the key is " + plantedKey + "\n"})
	book.write(t, "~/.claude.json", `{"mcpServers":{"a":{"command":"srv","args":["--api-key","`+plantedKey+`"],"env":{"FOO":"`+envValue+`"}},"b":{"command":"plain"}}}`)
	book.secrets(t, envValue, ownSecret)
	f.meet(t, book, old)
	if book.warned(contract.WarnSetupHeld) == nil {
		t.Fatal("the older computer does not hold the setup up")
	}
	f.without(t, []string{envValue, plantedKey}, book, old)
	for lp, text := range map[string]string{"config/settings.json": "Bash(ls:*)", "config/claude.json": "plain"} {
		if got, _ := f.stored(t, lp); !strings.Contains(got, text) {
			t.Errorf("%s = %q, it has no %s", lp, got, text)
		}
	}
}
