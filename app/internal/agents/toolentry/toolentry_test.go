package toolentry

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const program = "/Users/sam/.lunafold/bin/lunafold"

// desk is a computer with both agents, and both are in the list.
type desk struct {
	t             *testing.T
	home, book    string
	claude, codex string // the settings files
	held          bool
}

func newDesk(t *testing.T) *desk {
	t.Helper()
	listed(t, "claude", "codex")
	home := t.TempDir()
	d := &desk{t: t, home: home, book: filepath.Join(home, ".lunafold", "state", "agent-tools.json"),
		claude: filepath.Join(home, ".claude.json"), codex: filepath.Join(home, ".codex", "config.toml")}
	for _, dir := range []string{filepath.Dir(d.book), filepath.Dir(d.codex)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func listed(t *testing.T, kinds ...string) {
	was := Asked
	Asked = kinds
	t.Cleanup(func() { Asked = was })
}

func (d *desk) agents() []Agent {
	return []Agent{{Kind: "claude", Name: "Claude Code", File: d.claude, There: true, Held: func() bool { return d.held }},
		{Kind: "codex", Name: "Codex", File: d.codex, There: true}}
}

func (d *desk) write(path, text string) {
	d.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		d.t.Fatal(err)
	}
}

// read is the file's text, or "none".
func (d *desk) read(path string) string {
	d.t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "none"
	} else if err != nil {
		d.t.Fatal(err)
	}
	return string(raw)
}

func (d *desk) install(want []string, note string) {
	d.t.Helper()
	in, notes := Install(d.book, program, d.agents())
	d.said("install", in, notes, want, note)
}

func (d *desk) uninstall(want []string, note string) {
	d.t.Helper()
	out, notes := Uninstall(d.book, d.agents())
	d.said("uninstall", out, notes, want, note)
}

func (d *desk) said(what string, names, notes, want []string, note string) {
	d.t.Helper()
	if !slices.Equal(names, want) {
		d.t.Fatalf("%s: %q, want %q (%q)", what, names, want, notes)
	}
	if note == "" && len(notes) > 0 || note != "" && (len(notes) != 1 || !strings.Contains(notes[0], note)) {
		d.t.Fatalf("%s says %q, want %q", what, notes, note)
	}
}

// entryOf is the entry in a settings file and everything beside it.
func entryOf(t *testing.T, file, text string) (entry any, rest map[string]any) {
	t.Helper()
	text = strings.TrimPrefix(text, "\ufeff")
	servers := jsonServers
	if filepath.Ext(file) == ".toml" {
		var err error
		if rest, err = tomlParse([]byte(text)); err != nil {
			t.Fatalf("%v in %s", err, text)
		}
		servers = tomlServers
	} else if err := json.Unmarshal([]byte(text), &rest); err != nil {
		t.Fatalf("%v in %s", err, text)
	}
	all, _ := rest[servers].(map[string]any)
	entry = all[server]
	delete(all, server)
	if len(all) == 0 {
		delete(rest, servers)
	}
	return entry, rest
}

const jsonBig = `{
  "numStartups": 12,
  "cut": "\ud83d",
  "ratio": 1.0,
  "mcpServers": {
    "figma": { "type": "http", "url": "https://mcp.figma.com" }
  },
  "projects": {
    "/w/app": {"mcpServers": {"lunafold": {"command": "mine"}}, "allowedTools": []}
  }
}
`

const tomlBig = `# my settings
model = "gpt-5.5"   # the good one

[mcp_servers.figma]
url = "https://mcp.figma.com"

[mcp_servers.figma.tools.get]
approval_mode = "approve"

[projects."/w/app"]
trust_level = "trusted"
notes = """
[mcp_servers.lunafold]
command = "a text, no table"
"""
# the end
`

var jsonFiles = map[string]string{
	"none": "none", "empty": "", "blank": " \n", "nothing in it": "{}", "nothing in it, with an end": "{}\n",
	"another server": jsonBig, "no server": "{\n  \"mcpServers\": {},\n  \"a\": 1\n}", "tabs": "{\n\t\"a\": [\n\t\t1\n\t]\n}\n",
	"one line": `{"a":1,"mcpServers":{"x":{"url":"u"}}}`, "one line and no server": `{"b":{},"mcpServers":{},"projects":{"/x":{"mcpServers":{}}}}`,
	"windows": strings.ReplaceAll(jsonBig, "\n", "\r\n"), "windows without an end": strings.TrimSuffix(strings.ReplaceAll(jsonBig, "\n", "\r\n"), "\r\n"),
	"a mark": "\ufeff" + jsonBig,
}

var tomlFiles = map[string]string{
	"none": "none", "empty": "", "blank": "\n", "blank lines": "\n\n\n", "comments": "# a\n# b", "comments with an end": "# a\n",
	"another server": tomlBig, "without an end": strings.TrimSuffix(tomlBig, "\n"), "empty lines at the end": tomlBig + "\n\n",
	"a table of servers": "[mcp_servers]\n\n[mcp_servers.x]\ncommand = \"y\"\n", "an empty table of servers": "[mcp_servers]\n",
	"windows": strings.ReplaceAll(tomlBig, "\n", "\r\n"), "windows without an end": strings.TrimSuffix(strings.ReplaceAll(tomlBig, "\n", "\r\n"), "\r\n"),
	"a mark": "\ufeffmodel = \"x\"\r\n",
}

// The entry comes into every form of the file, a second time changes nothing, and uninstall gives the same bytes back.
func TestInAndOutAgain(t *testing.T) {
	for kind, files := range map[string]map[string]string{"claude": jsonFiles, "codex": tomlFiles} {
		for name, text := range files {
			t.Run(kind+"/"+name, func(t *testing.T) {
				d := newDesk(t)
				file, who := d.claude, "Claude Code"
				want := any(map[string]any{"type": "stdio", "command": program, "args": []any{"mcp"}})
				if kind == "codex" {
					file, who = d.codex, "Codex"
					want = map[string]any{"command": program, "args": []any{"mcp"}}
				}
				listed(t, kind)
				if text != "none" {
					d.write(file, text)
				}
				d.install([]string{who}, "")
				with := d.read(file)
				entry, rest := entryOf(t, file, with)
				if !reflect.DeepEqual(entry, want) {
					t.Fatalf("the entry is %v in\n%s", entry, with)
				}
				if strings.TrimSpace(text) != "" && text != "none" {
					if _, was := entryOf(t, file, text); !reflect.DeepEqual(rest, was) {
						t.Fatalf("beside it stands %v, and before %v", rest, was)
					}
				}
				if strings.Contains(text, "\r\n") && strings.Count(with, "\n") != strings.Count(with, "\r\n") {
					t.Fatalf("mixed line ends: %q", with)
				}
				d.install([]string{who}, "")
				if again := d.read(file); again != with {
					t.Fatalf("the second time wrote\n%s", again)
				}
				d.uninstall([]string{who}, "")
				if back := d.read(file); back != text {
					t.Fatalf("back is %q, and it was %q", back, text)
				}
				if d.read(d.book) != "none" {
					t.Fatalf("the book has %s", d.read(d.book))
				}
			})
		}
	}
}

// With an empty list no file is opened: one that nobody can read gives no line, and nothing is written down.
func TestAnAgentThatIsNotInTheList(t *testing.T) {
	d := newDesk(t)
	listed(t, "codex")
	d.write(d.claude, "{ broken")
	d.install([]string{"Codex"}, "")
	d.uninstall([]string{"Codex"}, "")
	listed(t)
	d.write(d.codex, "= broken")
	d.write(d.book, "broken")
	d.install(nil, "")
	if d.read(d.claude) != "{ broken" || d.read(d.codex) != "= broken" || d.read(d.book) != "broken" {
		t.Fatal("a file changed")
	}
}

// The list that ships. A name comes in when a person saw that agent ask (D-1016), and this line with it.
func TestTheListThatShips(t *testing.T) {
	if len(Asked) != 0 {
		t.Fatalf("the list has %q", Asked)
	}
}

// An agent that is taken off the list still loses its entry.
func TestUninstallGoesByTheBook(t *testing.T) {
	d := newDesk(t)
	d.install([]string{"Claude Code", "Codex"}, "")
	listed(t)
	d.uninstall([]string{"Claude Code", "Codex"}, "")
	if d.read(d.claude) != "none" || d.read(d.codex) != "none" {
		t.Fatal("something is left")
	}
}

// Without the book the entry is found all the same, and what the person has of his own stays.
func TestUninstallWithoutTheBook(t *testing.T) {
	d := newDesk(t)
	d.write(d.claude, jsonBig)
	d.write(d.codex, tomlBig)
	d.install([]string{"Claude Code", "Codex"}, "")
	if err := os.Remove(d.book); err != nil {
		t.Fatal(err)
	}
	d.uninstall([]string{"Claude Code", "Codex"}, "")
	if d.read(d.claude) != jsonBig || d.read(d.codex) != tomlBig {
		t.Fatalf("left:\n%s\n%s", d.read(d.claude), d.read(d.codex))
	}
}

func TestAnAgentThatIsNotThere(t *testing.T) {
	d := newDesk(t)
	if err := os.Remove(filepath.Dir(d.codex)); err != nil {
		t.Fatal(err)
	}
	all := d.agents()
	all[0].There = false
	if in, notes := Install(d.book, program, all); len(in)+len(notes) > 0 {
		t.Fatalf("%q %q", in, notes)
	}
	if d.read(d.claude) != "none" || d.read(filepath.Dir(d.codex)) != "none" || d.read(d.book) != "none" {
		t.Fatal("something was made")
	}
	// It comes later, and gets its entry the next time.
	if err := os.Mkdir(filepath.Dir(d.codex), 0o700); err != nil {
		t.Fatal(err)
	}
	d.install([]string{"Claude Code", "Codex"}, "")
}

func TestAPersonsOwnEntry(t *testing.T) {
	d := newDesk(t)
	own, ownToml := `{"mcpServers":{"lunafold":{"command":"/opt/moon/folder","args":["lunafold"]}}}`, "[mcp_servers.lunafold]\nurl = \"https://lunafold.test/mcp\"\n"
	d.write(d.claude, own)
	d.write(d.codex, ownToml)
	in, notes := Install(d.book, program, d.agents())
	if len(in) > 0 || len(notes) != 2 || !strings.HasPrefix(notes[0], "Claude Code did not get Lunafold's tools: ") || !strings.Contains(notes[1], "an entry lunafold that is not Lunafold's") {
		t.Fatalf("%q %q", in, notes)
	}
	d.uninstall(nil, "")
	if d.read(d.claude) != own || d.read(d.codex) != ownToml {
		t.Fatal("his entry changed")
	}
}

// Ours, from another place: only the command is new, and what the person or the agent wrote beside it stays.
func TestAnEntryOfAnotherPlace(t *testing.T) {
	d := newDesk(t)
	d.write(d.claude, "{\n  \"mcpServers\": {\n    \"lunafold\": {\"command\": \"C:\\\\old\\\\Lunafold.EXE\", \"env\": {\"A\": \"b\"}, \"args\": [\"mcp\"]}\n  }\n}\n")
	toml := "[mcp_servers.lunafold] # mine\nenabled = false\ncommand = '/old/lunafold' # here\nargs = [\"mcp\"]\n\n[mcp_servers.lunafold.tools.jobs]\napproval_mode = \"approve\"\n\n# next\n[projects.x]\na = 1\n"
	d.write(d.codex, toml)
	d.install([]string{"Claude Code", "Codex"}, "")
	if got, want := d.read(d.claude), "{\n  \"mcpServers\": {\n    \"lunafold\": {\"command\": \""+program+"\", \"env\": {\"A\": \"b\"}, \"args\": [\"mcp\"]}\n  }\n}\n"; got != want {
		t.Fatalf("got\n%s", got)
	}
	if got, want := d.read(d.codex), strings.Replace(toml, "'/old/lunafold'", `"`+program+`"`, 1); got != want {
		t.Fatalf("got\n%s", got)
	}
	// All of it goes, with what Codex keeps for its tools: a server without a command would keep Codex from starting.
	d.uninstall([]string{"Claude Code", "Codex"}, "")
	if got := d.read(d.codex); got != "\n# next\n[projects.x]\na = 1\n" {
		t.Fatalf("left %q", got)
	}
}

func TestADeletedEntryDoesNotComeBack(t *testing.T) {
	d := newDesk(t)
	d.write(d.claude, jsonBig)
	d.write(d.codex, tomlBig)
	d.install([]string{"Claude Code", "Codex"}, "")
	d.write(d.claude, jsonBig) // the person took them out
	d.write(d.codex, tomlBig)
	for range 2 {
		d.install(nil, "")
		d.uninstall(nil, "") // the next setup knows it too
	}
	if d.read(d.claude) != jsonBig || d.read(d.codex) != tomlBig {
		t.Fatal("it came back")
	}
	if !strings.Contains(d.read(d.book), `"deleted": true`) {
		t.Fatalf("the book has %s", d.read(d.book))
	}
}

// It was taken out between the last setup and uninstall.
func TestDeletedBeforeUninstall(t *testing.T) {
	d := newDesk(t)
	d.write(d.codex, tomlBig)
	listed(t, "codex")
	d.install([]string{"Codex"}, "")
	d.write(d.codex, tomlBig)
	d.uninstall(nil, "")
	d.install(nil, "")
}

// A file that is gone as a whole is no entry that a person deleted: the agent was installed again.
func TestAnAgentThatWasInstalledAgain(t *testing.T) {
	d := newDesk(t)
	d.install([]string{"Claude Code", "Codex"}, "")
	for _, f := range []string{d.claude, d.codex} {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	d.install([]string{"Claude Code", "Codex"}, "")
}

func TestFilesThatStay(t *testing.T) {
	big := `{"a":"` + strings.Repeat("x", maxBytes) + `"}`
	for name, tc := range map[string]struct{ claude, codex, note string }{
		"a comment in JSON":          {"{\n  // mine\n  \"a\": 1\n}", "", "has an error in it"},
		"half of one":                {`{"a": 1`, "", "has an error in it"},
		"a key twice":                {`{"a": 1, "a": 2}`, "", "has an error in it"},
		"a list":                     {`[]`, "", "has an error in it"},
		"servers that are no map":    {`{"mcpServers": []}`, "", "has an error in it"},
		"too large":                  {big, "", "is larger than 5 MB"},
		"no TOML":                    {"", "model = ", "has an error in it"},
		"an empty table on one line": {"", "a = 1\nmcp_servers = {}\n[b]\nc = 1\n", "a form that Lunafold cannot change"},
		"a table on one line":        {"", "mcp_servers = { x = { command = \"y\" } }\n", "has an error in it, or a form that Lunafold cannot change"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			file, text := d.claude, tc.claude
			listed(t, "claude")
			if tc.codex != "" {
				file, text = d.codex, tc.codex
				listed(t, "codex")
			}
			d.write(file, text)
			d.install(nil, tc.note)
			d.uninstall(nil, "")
			if d.read(file) != text || d.read(d.book) != "none" {
				t.Fatal("it changed")
			}
		})
	}
}

// One that broke after the entry came in: uninstall says where it still is, and the next one finds it.
func TestUninstallFromABrokenFile(t *testing.T) {
	d := newDesk(t)
	listed(t, "codex")
	d.write(d.codex, tomlBig)
	d.install([]string{"Codex"}, "")
	whole := d.read(d.codex)
	d.write(d.codex, whole+"= broken")
	d.uninstall(nil, "Take out the entry lunafold by hand.")
	d.write(d.codex, whole)
	d.uninstall([]string{"Codex"}, "")
	if d.read(d.codex) != tomlBig {
		t.Fatal("something is left")
	}
}

// The other agent gets its entry when one file cannot be changed.
func TestOneFailsAlone(t *testing.T) {
	d := newDesk(t)
	d.write(d.claude, "{")
	d.install([]string{"Codex"}, "Claude Code did not get Lunafold's tools")
}

// A Claude from before 2.1.259 that runs would put its own copy back.
func TestAnOlderClaudeThatIsOpen(t *testing.T) {
	d := newDesk(t)
	listed(t, "claude")
	d.write(d.claude, jsonBig)
	d.held = true
	d.install(nil, "an older Claude Code is open")
	if d.read(d.claude) != jsonBig {
		t.Fatal("it was written")
	}
	d.held = false
	d.install([]string{"Claude Code"}, "")
	d.held = true
	d.install([]string{"Claude Code"}, "") // nothing to write, nothing to say
	d.uninstall([]string{"Claude Code"}, "can bring Lunafold's tools back")
	if d.read(d.claude) != jsonBig {
		t.Fatal("something is left")
	}
}

// Another program writes the file between the read and the rename: its words stay, and the entry goes beside them.
func TestAFileThatChangesMeanwhile(t *testing.T) {
	d := newDesk(t)
	d.write(d.claude, `{"n":0}`)
	n := 0
	edit := func(text []byte, _ bool) ([]byte, error) {
		if n++; n < 3 {
			d.write(d.claude, `{"n":`+string(rune('0'+n))+`}`)
		}
		next, _, err := jsonPut(text, program)
		return next, err
	}
	if err := change(d.claude, edit); err != nil {
		t.Fatal(err)
	}
	if got := d.read(d.claude); n != 3 || !strings.HasPrefix(got, `{"n":2,"mcpServers":`) {
		t.Fatalf("after %d: %s", n, got)
	}
	always := func(text []byte, _ bool) ([]byte, error) {
		n++
		d.write(d.claude, strings.Repeat(" ", n)+"{}")
		return []byte("mine"), nil
	}
	if err := change(d.claude, always); err == nil || !strings.Contains(err.Error(), "is being written by another program") {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(d.home, ".*tmp-*")); len(left) > 0 {
		t.Fatalf("left %q", left)
	}
}

func TestTheModeAndTheLinkStay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no modes, and a link needs a right")
	}
	d := newDesk(t)
	real := filepath.Join(d.home, "dotfiles.toml")
	d.write(real, tomlBig)
	if err := os.Chmod(real, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../dotfiles.toml", d.codex); err != nil {
		t.Fatal(err)
	}
	listed(t, "codex")
	d.install([]string{"Codex"}, "")
	st, err := os.Lstat(d.codex)
	if err != nil || st.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("the link is %v, %v", st, err)
	}
	if st, err = os.Stat(real); err != nil || st.Mode().Perm() != 0o640 || !bytes.Contains([]byte(d.read(real)), []byte(program)) {
		t.Fatalf("the file is %v, %v", st, err)
	}
	if err := os.Remove(real); err != nil {
		t.Fatal(err)
	}
	d.uninstall(nil, "is a link that leads nowhere")
}

func TestABookThatNobodyCanRead(t *testing.T) {
	d := newDesk(t)
	d.write(d.book, "{")
	d.install(nil, "No agent got Lunafold's tools")
	if d.read(d.claude) != "none" || d.read(d.book) != "{" {
		t.Fatal("something was written")
	}
}

func TestIsLunafold(t *testing.T) {
	for command, want := range map[string]bool{
		program: true, `C:\Users\Sam\.lunafold\bin\lunafold.exe`: true, `C:\x\LunaFold.EXE`: true, "{{HOME}}/.lunafold/bin/Lunafold": true, "lunafold": true,
		"/x/lunafold-helper": false, "/lunafold/bin/node": false, "/x/lunafold.cmd": false, "/x/lunafold mcp": false, "": false, "/x/lunafold/": false,
	} {
		if IsLunafold(command) != want {
			t.Errorf("%q: want %v", command, want)
		}
	}
}
