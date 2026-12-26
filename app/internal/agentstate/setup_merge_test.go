package agentstate_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/kept"
)

// The setup goes from computer to computer (state.md §13.7, D-874 to D-876, D-880).

// fleet is a world whose hub tells what its devices can.
type fleet struct {
	*world
	rows []contract.Device
	asks int
	err  error
}

// fleetHub is a device's storage client with GET /v1/devices.
type fleetHub struct {
	*hubLog
	f *fleet
}

func (h *fleetHub) Devices(context.Context) ([]contract.Device, error) {
	h.f.asks++
	return slices.Clone(h.f.rows), h.f.err
}

func newFleet() *fleet { return &fleet{world: newWorld()} }

// row is the device id in the hub's list. One that is new there was heard now.
func (f *fleet) row(id string) *contract.Device {
	for i := range f.rows {
		if f.rows[i].DeviceID == id {
			return &f.rows[i]
		}
	}
	now := f.clock.Now().UnixMilli()
	f.rows = append(f.rows, contract.Device{DeviceID: id, Name: id, Kind: contract.DeviceLaptop, LastSeenAt: &now,
		Capabilities: []contract.Capability{}})
	return &f.rows[len(f.rows)-1]
}

// laptop is a computer that merges the setup of the others.
func (f *fleet) laptop(t *testing.T, id, name string, files map[string]string) *computer {
	t.Helper()
	r := f.row(id)
	r.Name, r.Capabilities = name, []contract.Capability{contract.CapabilitySetupSync}
	c := f.computer(t, id, name, files)
	c.deps.Storage = &fleetHub{c.hub, f}
	c.restart(t)
	return c
}

// older is a computer whose Lunafold is from before D-874.
func (f *fleet) olderLaptop(t *testing.T, id, name string, files map[string]string) *computer {
	t.Helper()
	f.row(id).Name = name
	return f.computer(t, id, name, files)
}

// meet is enough passes for everything to be where it belongs, also what waits configDeleteWaitMs.
func (f *fleet) meet(t *testing.T, cs ...*computer) {
	t.Helper()
	later(t)
	for _, step := range []time.Duration{debounce, debounce, debounce, goneWait, debounce, debounce} {
		f.clock.Advance(step)
		for _, c := range cs {
			c.run(t)
		}
	}
}

// read is the file rel of the config dir; "" when it is not there. "~/.claude.json" is Claude's other file.
func (d *device) read(t *testing.T, rel string) string {
	t.Helper()
	p := filepath.Join(d.cfg, filepath.FromSlash(rel))
	if rel == "~/.claude.json" {
		p = d.claudeJSONPath()
	}
	data, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func (d *device) write(t *testing.T, rel, content string) {
	t.Helper()
	p := filepath.Join(d.cfg, filepath.FromSlash(rel))
	if rel == "~/.claude.json" {
		p = d.claudeJSONPath()
	}
	writeFile(t, p, content)
}

// want fails when a file of the config dir is not as given on one of cs ("" for none).
func want(t *testing.T, when, rel, content string, cs ...*computer) {
	t.Helper()
	for _, c := range cs {
		if got := c.read(t, rel); got != content {
			t.Errorf("%s: %s on %s = %q, want %q", when, rel, c.name, got, content)
		}
	}
}

// sets are the copies that this computer kept, newest first.
func (d *device) sets(t *testing.T) []kept.Set {
	t.Helper()
	sets, err := kept.New(filepath.Join(d.home, ".lunafold", "kept"), d.w.clock).List()
	if err != nil {
		t.Fatal(err)
	}
	return sets
}

// keptTexts are the contents that it kept of the file rel.
func (d *device) keptTexts(t *testing.T, rel string) (out []string) {
	t.Helper()
	for _, set := range d.sets(t) {
		for _, it := range set.Items {
			if it.LogicalPath == "config/"+rel {
				data, err := os.ReadFile(filepath.Join(set.Dir, "config", filepath.FromSlash(rel)))
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, string(data))
			}
		}
	}
	return out
}

func (d *device) warned(code contract.WarningCode) *contract.Warning {
	for _, w := range d.s.Warnings() {
		if w.Code == code {
			return &w
		}
	}
	return nil
}

// value is a value of a JSON file by its keys.
func value(t *testing.T, text string, keys ...string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	for _, k := range keys {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

func has(v any, el any) bool {
	list, _ := v.([]any)
	return slices.Contains(list, el)
}

// idle fails when the computers commit something in a day in which nobody does anything, or write one of their files.
func (f *fleet) idle(t *testing.T, cs ...*computer) {
	t.Helper()
	stat := func() (out []string) {
		for _, c := range cs {
			_ = filepath.WalkDir(c.cfg, func(p string, e fs.DirEntry, err error) error {
				if info, ierr := os.Lstat(p); err == nil && ierr == nil && !e.IsDir() {
					out = append(out, p+" "+info.ModTime().String())
				}
				return nil
			})
		}
		return out
	}
	var devices []*device
	for _, c := range cs {
		devices = append(devices, c.device)
	}
	before := stat()
	f.quiet(t, devices...)
	if after := stat(); !slices.Equal(before, after) {
		t.Errorf("files were written on an idle day: before %v, after %v", before, after)
	}
}

const (
	deskID = "dev_desk"
	bookID = laptopID
)

// pair are two computers whose setup is the same.
func pair(t *testing.T, files map[string]string) (f *fleet, book, desk *computer) {
	t.Helper()
	f = newFleet()
	book = f.laptop(t, bookID, "MacBook", files)
	desk = f.laptop(t, deskID, "Desktop", nil)
	f.meet(t, book, desk)
	for rel, content := range files {
		want(t, "a new computer has what the first one has", rel, content, desk)
	}
	book.hub.take()
	desk.hub.take()
	return f, book, desk
}

func TestANewComputerGetsTheSetup(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "be brief\n", "settings.json": model("opus"),
		"skills/pdf/SKILL.md": "# pdf\n", "skills/pdf/run.sh": "ls\n", "hooks/check.sh": "true\n", "agents/a.md": "a\n"})
	if n := len(desk.sets(t)); n != 0 {
		t.Errorf("%d copies were kept of nothing", n)
	}
	if desk.warned("setup_conflict") != nil {
		t.Error("a first meeting raised a warning")
	}
	f.idle(t, book, desk)
}

// Each row of the table for whole files, with a third computer that sees the result.
func TestAWholeFileOfTwoComputers(t *testing.T) {
	t.Parallel()
	const rel = "agents/a.md"
	remove := func(t *testing.T, c *computer) { c.remove(t, rel) }
	put := func(text string) func(*testing.T, *computer) {
		return func(t *testing.T, c *computer) { later(t); c.write(t, rel, text) }
	}
	for name, c := range map[string]struct {
		book, desk func(*testing.T, *computer) // book's goes up first
		want       string
		kept       []string // on desk
		warns      bool
	}{
		"changed there":               {book: put("new\n"), want: "new\n", kept: []string{"old\n"}},
		"changed here":                {desk: put("mine\n"), want: "mine\n"},
		"both changed to the same":    {book: put("new\n"), desk: put("new\n"), want: "new\n"},
		"both changed":                {book: put("new\n"), desk: put("mine\n"), want: "new\n", kept: []string{"mine\n"}, warns: true},
		"deleted there":               {book: remove, want: "", kept: []string{"old\n"}},
		"deleted here":                {desk: remove, want: ""},
		"deleted there, changed here": {book: remove, desk: put("mine\n"), want: "mine\n"},
		"changed there, deleted here": {book: put("new\n"), desk: remove, want: "new\n"},
		"deleted on both":             {book: remove, desk: remove, want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, book, desk := pair(t, map[string]string{rel: "old\n", "CLAUDE.md": "x\n", "agents/other.md": "o\n"})
			third := f.laptop(t, laptop3ID, "Air", nil)
			f.meet(t, third)
			if c.book != nil {
				c.book(t, book)
				f.clock.Advance(debounce)
				book.run(t)
				f.clock.Advance(goneWait)
				book.run(t)
			}
			if c.desk != nil {
				c.desk(t, desk)
			}
			f.meet(t, desk, book, third)
			f.meet(t, desk, book, third)
			want(t, "at the end", rel, c.want, book, desk, third)
			if got := desk.keptTexts(t, rel); !slices.Equal(got, c.kept) {
				t.Errorf("kept %q, want %q", got, c.kept)
			}
			if w := desk.warned("setup_conflict"); (w != nil) != c.warns {
				t.Errorf("warning %v, want one: %v", w, c.warns)
			} else if w != nil && (w.Details["path"] != "config/"+rel || w.Details["deviceName"] != "MacBook" || strings.Contains(w.Message, "mine")) {
				t.Errorf("the warning is %+v", w)
			}
			f.idle(t, book, desk, third)
		})
	}
}

// A folder that a delete left empty goes with it, also one that only the Finder looked at.
func TestADeletedSkillLeavesNoFolder(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"skills/pdf/SKILL.md": "# pdf\n", "skills/pdf/lib/x.py": "x\n", "skills/web/SKILL.md": "# web\n"})
	desk.write(t, "skills/pdf/.DS_Store", "finder")
	book.remove(t, "skills/pdf")
	f.meet(t, book, desk)
	if _, err := os.Stat(filepath.Join(desk.cfg, "skills", "pdf")); !os.IsNotExist(err) {
		t.Errorf("the skill's folder is still there (%v)", err)
	}
	want(t, "the other skill", "skills/web/SKILL.md", "# web\n", book, desk)
	if got := desk.keptTexts(t, "skills/pdf/lib/x.py"); !slices.Equal(got, []string{"x\n"}) {
		t.Errorf("kept %q", got)
	}
}

// A skill is one thing: deleted there while a file of it changed here, it stays whole on both.
func TestADeletedSkillThatChangedStaysWhole(t *testing.T) {
	t.Parallel()
	files := map[string]string{"skills/pdf/SKILL.md": "# pdf\n", "skills/pdf/a.py": "a\n", "skills/pdf/b.py": "b\n", "CLAUDE.md": "x\n"}
	f, book, desk := pair(t, files)
	book.remove(t, "skills/pdf")
	desk.write(t, "skills/pdf/a.py", "better\n")
	f.meet(t, book, desk)
	f.meet(t, book, desk)
	files["skills/pdf/a.py"] = "better\n"
	for rel, content := range files {
		want(t, "after the delete met the change", rel, content, book, desk)
	}
	f.idle(t, book, desk)
}

// One file taken out of a skill goes on the other computer too, though another file of it changed there.
func TestOneFileOfASkillIsDeleted(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"skills/pdf/SKILL.md": "# pdf\n", "skills/pdf/a.py": "a\n", "skills/pdf/b.py": "b\n"})
	book.remove(t, "skills/pdf/b.py")
	f.meet(t, book, desk)
	want(t, "deleted there", "skills/pdf/b.py", "", book, desk)
	want(t, "the rest", "skills/pdf/SKILL.md", "# pdf\n", book, desk)
}

// The five files merge by their parts. What stays on one computer stays there, and the other never sees it.
func TestSettingsOfTwoComputersMerge(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"settings.json": model("opus"), "CLAUDE.md": "one\ntwo\nthree\n"})
	book.write(t, "settings.json", `{"model":"opus","env":{"MY_TOKEN":"sk-ant-api03-aaaaaaaaaaaaaaaaaaaaaaaa","LANG":"de"},"permissions":{"allow":["Bash(ls)"]},
		"hooks":{"Stop":[{"hooks":[{"type":"command","command":"osascript -e beep"}]}]}}`)
	desk.write(t, "settings.json", `{"model":"sonnet","permissions":{"allow":["Bash(pwd)"]}}`)
	book.write(t, "CLAUDE.md", "zero\none\ntwo\nthree\n")
	desk.write(t, "CLAUDE.md", "one\ntwo\nthree\nfour\n")
	f.meet(t, book, desk)
	f.meet(t, book, desk)
	want(t, "both edits", "CLAUDE.md", "zero\none\ntwo\nthree\nfour\n", book, desk)
	for _, c := range []*computer{book, desk} {
		text := c.read(t, "settings.json")
		if value(t, text, "model") != "sonnet" || value(t, text, "env", "LANG") != "de" ||
			!has(value(t, text, "permissions", "allow"), "Bash(ls)") || !has(value(t, text, "permissions", "allow"), "Bash(pwd)") {
			t.Errorf("settings of %s: %s", c.name, text)
		}
		mine := c == book
		if strings.Contains(text, "sk-ant-api03") != mine || strings.Contains(text, "osascript") != mine {
			t.Errorf("what stays on the MacBook, on %s: %s", c.name, text)
		}
	}
	if stored, _ := f.stored(t, "config/settings.json"); strings.Contains(stored, "sk-ant") || strings.Contains(stored, "osascript") {
		t.Errorf("stored: %s", stored)
	}
	f.idle(t, book, desk)
}

func TestTwoComputersChangeOneKey(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"settings.json": model("opus")})
	book.write(t, "settings.json", model("haiku"))
	f.clock.Advance(debounce)
	book.run(t)
	desk.write(t, "settings.json", model("sonnet"))
	f.meet(t, desk, book)
	for _, c := range []*computer{book, desk} {
		if got := value(t, c.read(t, "settings.json"), "model"); got != "haiku" {
			t.Errorf("model on %s = %v", c.name, got)
		}
	}
	w := desk.warned("setup_conflict")
	if w == nil || !slices.Equal(w.Details["places"].([]string), []string{"/model"}) {
		t.Errorf("the warning: %+v", w)
	}
	if got := desk.keptTexts(t, "settings.json"); !slices.Contains(got, model("sonnet")) {
		t.Errorf("kept %q", got)
	}
	if desk.w.clock.Advance(25 * time.Hour); desk.warned("setup_conflict") != nil {
		t.Error("the warning stays for ever")
	}
	f.idle(t, book, desk)
}

// A rule taken back on one computer is taken back on the other, also when both have it, and on the server.
func TestARuleTakenBackOnASecondComputer(t *testing.T) {
	t.Parallel()
	for name, who := range map[string]string{"by the first": "book", "by the second": "desk", "by the third": "air"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, book, desk := pair(t, map[string]string{"settings.json": allowText("Bash(ls)", "Bash(rm:*)")})
			air := f.laptop(t, laptop3ID, "Air", map[string]string{"settings.json": allowText("Bash(rm:*)")})
			mac := f.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
			f.meet(t, book, desk, air)
			apply := func() {
				t.Helper()
				if _, err := mac.s.Apply(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			if apply(); !slices.Contains(mac.allowed(t), "Bash(rm:*)") {
				t.Fatal("the server never had the rule")
			}
			desk.allowHere(t, "allow", "Bash(pwd)")
			by := map[string]*computer{"book": book, "desk": desk, "air": air}[who]
			f.meet(t, desk, book, air)
			later(t)
			writeFile(t, by.settingsPath(), strings.ReplaceAll(strings.ReplaceAll(by.read(t, "settings.json"), `,"Bash(rm:*)"`, ""), ` "Bash(rm:*)",`, ""))
			if slices.Contains(by.allowed(t), "Bash(rm:*)") { // the form it was written in is another one
				writeFile(t, by.settingsPath(), allowText("Bash(ls)", "Bash(pwd)"))
			}
			f.meet(t, book, desk, air)
			apply()
			for _, d := range []*device{book.device, desk.device, air.device, mac} {
				if got := d.allowed(t); slices.Contains(got, "Bash(rm:*)") || !slices.Contains(got, "Bash(ls)") || !slices.Contains(got, "Bash(pwd)") {
					t.Errorf("%s allows %v", d.name, got)
				}
			}
			f.idle(t, book, desk, air)
		})
	}
}

// The case that the review of the removed permissions left open: a second computer whose settings are the stored ones.
func TestStillASecondComputer(t *testing.T) {
	t.Parallel()
	f := newFleet()
	desk := f.laptop(t, deskID, "Desktop", map[string]string{"settings.json": allowText("Bash(rm:*)")})
	f.meet(t, desk)
	book := f.laptop(t, bookID, "MacBook", map[string]string{"settings.json": allowText("Bash(ls)", "Bash(rm:*)")})
	mac := f.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	f.meet(t, book, desk)
	later(t)
	writeFile(t, book.settingsPath(), allowText("Bash(ls)"))
	if err := book.s.SyncConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := mac.s.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("the server allows %v", got)
	}
	f.meet(t, desk, book)
	if got := desk.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("the desktop allows %v", got)
	}
}

// A file that a program made again, or that is gone, is no change. Rules that allow something do not come back with it.
func TestASettingsFileMadeAgain(t *testing.T) {
	t.Parallel()
	for name, reset := range map[string]string{"gone": "", "empty": "{}\n", "fresh": `{"$schema":"https://json.schemastore.org/claude-code-settings.json"}`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, book, desk := pair(t, map[string]string{"CLAUDE.md": "x\n", "settings.json": `{"model":"opus","effortLevel":"high","language":"de","permissions":{"allow":["Bash(ls)"],"deny":["Bash(rm:*)"]}}`})
			later(t)
			if reset == "" {
				if err := os.Remove(desk.settingsPath()); err != nil {
					t.Fatal(err)
				}
			} else {
				writeFile(t, desk.settingsPath(), reset)
			}
			f.meet(t, desk, book)
			for _, c := range []*computer{book, desk} {
				text := c.read(t, "settings.json")
				if value(t, text, "model") != "opus" || value(t, text, "language") != "de" || !has(value(t, text, "permissions", "deny"), "Bash(rm:*)") ||
					strings.Contains(text, "Bash(ls)") {
					t.Errorf("settings of %s: %s", c.name, text)
				}
			}
			f.idle(t, book, desk)
		})
	}
}

// The same for the other files: they come back as they were.
func TestAMissingFileIsFilledAgain(t *testing.T) {
	t.Parallel()
	const servers = `{"mcpServers":{"docs":{"command":"npx","args":["-y","docs-mcp"]}}}`
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "be brief\n", "agents/a.md": "a\n"})
	book.write(t, "~/.claude.json", servers)
	f.meet(t, book, desk)
	if value(t, desk.read(t, "~/.claude.json"), "mcpServers", "docs", "command") != "npx" {
		t.Fatalf("the server did not come: %s", desk.read(t, "~/.claude.json"))
	}
	desk.write(t, "~/.claude.json", `{"numStartups":1,"firstStartTime":"now"}`)
	desk.remove(t, "CLAUDE.md")
	f.meet(t, desk, book)
	want(t, "deleted by mistake", "CLAUDE.md", "be brief\n", book, desk)
	text := desk.read(t, "~/.claude.json")
	if value(t, text, "mcpServers", "docs", "command") != "npx" || value(t, text, "numStartups") != 1.0 {
		t.Errorf("Claude's file: %s", text)
	}
	if value(t, book.read(t, "~/.claude.json"), "mcpServers", "docs", "command") != "npx" {
		t.Error("the reset went to the other computer")
	}
	f.idle(t, book, desk)
}

// A whole folder that is gone, or put back from a backup, meets the stored setup for the first time.
func TestAConfigDirMadeAgain(t *testing.T) {
	t.Parallel()
	files := map[string]string{"CLAUDE.md": "be brief\n", "settings.json": allowText("Bash(ls)", "Bash(pwd)", "Bash(cat)"), "agents/a.md": "a\n", "skills/pdf/SKILL.md": "# pdf\n"}
	f, book, desk := pair(t, files)
	later(t)
	if err := os.RemoveAll(desk.cfg); err != nil {
		t.Fatal(err)
	}
	f.meet(t, desk, book)
	if _, err := os.Stat(desk.cfg); !os.IsNotExist(err) {
		t.Fatal("a config dir that is away was made again")
	}
	desk.write(t, "settings.json", "{}")
	f.meet(t, desk, book)
	for rel, content := range files {
		if rel != "settings.json" {
			want(t, "after Claude made its folder again", rel, content, book, desk)
		}
	}
	for _, c := range []*computer{book, desk} {
		if got := c.allowed(t); len(got) != 3 {
			t.Errorf("%s allows %v", c.name, got)
		}
	}
	f.idle(t, book, desk)
}

// A computer that starts over sends nothing that the others deleted, and loses nothing of its own.
func TestAReinstalledComputer(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "be brief\n", "agents/a.md": "a\n", "agents/gone.md": "g\n", "settings.json": model("opus")})
	desk.write(t, "agents/own.md", "own\n")
	desk.write(t, "agents/a.md", "a on the desktop\n")
	book.remove(t, "agents/gone.md")
	f.meet(t, book)
	f.row("dev_desk2").Capabilities = f.row(deskID).Capabilities
	revoked := f.clock.Now().UnixMilli()
	f.row(deskID).RevokedAt = &revoked
	desk.reinstall(t, "dev_desk2")
	f.meet(t, desk, book)
	want(t, "deleted by the first computer", "agents/gone.md", "", book)
	want(t, "it stays where it is", "agents/gone.md", "g\n", desk)
	want(t, "only on the desktop", "agents/own.md", "own\n", book, desk)
	want(t, "different on both", "agents/a.md", "a\n", book, desk)
	if got := desk.keptTexts(t, "agents/a.md"); !slices.Equal(got, []string{"a on the desktop\n"}) {
		t.Errorf("kept %q", got)
	}
	if desk.warned("setup_conflict") != nil {
		t.Error("a first meeting raised a warning")
	}
	for _, ch := range desk.hub.take() {
		if ch.Op == contract.OpDelete {
			t.Errorf("a first meeting deleted %s", ch.Path)
		}
	}
	f.idle(t, book, desk)
}

// state.json gone, the same device: nothing is lost and nothing deleted.
func TestAComputerWithoutItsState(t *testing.T) {
	t.Parallel()
	files := map[string]string{"CLAUDE.md": "be brief\n", "agents/a.md": "a\n", "settings.json": allowText("Bash(ls)")}
	f, book, desk := pair(t, files)
	if err := os.Remove(filepath.Join(desk.state, "agentstate", "state.json")); err != nil {
		t.Fatal(err)
	}
	desk.write(t, "CLAUDE.md", "be brief\nand kind\n")
	desk.restart(t)
	f.meet(t, desk, book)
	want(t, "an edit beside the lost state", "CLAUDE.md", "be brief\nand kind\n", book, desk)
	want(t, "the rest", "agents/a.md", "a\n", book, desk)
	f.idle(t, book, desk)
}

// An older computer at work holds the setup up. When it is updated, what waited comes by itself.
func TestAnOlderComputerHoldsTheSetupUp(t *testing.T) {
	t.Parallel()
	f := newFleet()
	old := f.olderLaptop(t, laptop2ID, "Old Mac", map[string]string{"agents/old.md": "o\n"})
	f.row(laptop2ID).Presence = contract.PresenceOnline
	old.run(t)
	book := f.laptop(t, bookID, "MacBook", map[string]string{"agents/a.md": "a\n", "settings.json": model("opus")})
	desk := f.laptop(t, deskID, "Desktop", nil)
	f.meet(t, book, desk, old)
	want(t, "held", "agents/a.md", "", desk)
	want(t, "held", "agents/old.md", "", desk)
	if _, stored := f.stored(t, "config/agents/a.md"); !stored {
		t.Error("the hold keeps the first computer from sending")
	}
	w := desk.warned(contract.WarnSetupHeld)
	if w == nil || w.Details["reason"] != "old_computer" || w.Details["deviceId"] != laptop2ID || w.Details["deviceName"] != "Old Mac" {
		t.Fatalf("the warning is %+v", w)
	}
	f.row(laptop2ID).Capabilities = []contract.Capability{contract.CapabilitySetupSync}
	f.clock.Advance(time.Hour)
	f.meet(t, book, desk)
	want(t, "after the update", "agents/a.md", "a\n", desk)
	want(t, "after the update", "agents/old.md", "o\n", book, desk)
	if desk.warned(contract.WarnSetupHeld) != nil {
		t.Error("the warning stays")
	}
}

// One that is off for longer than a day, or removed, holds nobody up; neither does an older router that tells nothing.
func TestWhoHoldsNobodyUp(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(f *fleet, d *contract.Device){
		"off for two days": func(f *fleet, d *contract.Device) {
			at := f.clock.Now().Add(-48 * time.Hour).UnixMilli()
			d.LastSeenAt = &at
		},
		"removed": func(f *fleet, d *contract.Device) { d.RevokedAt = d.LastSeenAt },
		"a server": func(f *fleet, d *contract.Device) {
			d.Kind, d.Presence = contract.DeviceMachine, contract.PresenceOnline
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFleet()
			edit(f, f.row(laptop2ID))
			book := f.laptop(t, bookID, "MacBook", map[string]string{"agents/a.md": "a\n"})
			desk := f.laptop(t, deskID, "Desktop", nil)
			f.meet(t, book, desk)
			want(t, name, "agents/a.md", "a\n", desk)
		})
	}
	f := newFleet()
	book := f.laptop(t, bookID, "MacBook", map[string]string{"agents/a.md": "a\n"})
	desk := f.laptop(t, deskID, "Desktop", nil)
	for i := range f.rows {
		f.rows[i].Capabilities = nil
	}
	f.meet(t, book, desk)
	want(t, "an older router", "agents/a.md", "", desk)
	if desk.warned(contract.WarnSetupHeld) != nil {
		t.Error("an older router is no older computer")
	}
	if _, stored := f.stored(t, claude.ManifestPath); !stored {
		t.Error("an older router got no tool list at the old path")
	}
}

// A laptop from before D-390 puts its old copy of every file and deletes what it does not know. Beside two new ones it
// costs nobody anything.
func TestAnOldLaptopBesideTwoNewOnes(t *testing.T) {
	t.Parallel()
	files := map[string]string{"CLAUDE.md": "be brief\n", "agents/a.md": "a\n", "settings.json": allowText("Bash(ls)", "Bash(pwd)")}
	f, book, desk := pair(t, files)
	old := f.olderLaptop(t, laptop2ID, "Old Mac", map[string]string{"CLAUDE.md": "an old text\n", "agents/a.md": "an old agent\n", "agents/old.md": "o\n"})
	f.row(laptop2ID).Presence = contract.PresenceOnline
	for range 5 {
		old.oldPass(t)
		f.meet(t, book, desk)
	}
	lists := map[string]int{}
	for _, ch := range append(book.hub.take(), desk.hub.take()...) {
		if lists[ch.Path]++; strings.HasPrefix(ch.Path, "config/devices/") && lists[ch.Path] > 2 {
			t.Errorf("%s went up %d times: the old one deletes it at each of its passes", ch.Path, lists[ch.Path])
		}
	}
	for rel, content := range files {
		want(t, "beside the old one", rel, content, book, desk)
	}
	if desk.warned(contract.WarnSetupHeld) == nil {
		t.Error("nothing says that the setup waits")
	}
	gone := func() {
		now := f.clock.Now().UnixMilli()
		f.row(laptop2ID).RevokedAt = &now
		f.clock.Advance(time.Hour)
		f.meet(t, book, desk)
		f.meet(t, book, desk)
	}
	gone()
	const both = "an old text\nbe brief\n"
	want(t, "a line that nobody merged before is not lost", "CLAUDE.md", both, book, desk)
	want(t, "of a file that is one value the older copy goes", "agents/a.md", "a\n", book, desk)
	want(t, "what only it had", "agents/old.md", "o\n", book, desk)
	for _, c := range []*computer{book, desk} {
		if got := c.allowed(t); len(got) != 2 {
			t.Errorf("%s allows %v", c.name, got)
		}
	}
	f.idle(t, book, desk)

	// It comes back with the same copies, and they were merged already.
	later(t)
	desk.write(t, "CLAUDE.md", "be brief\nand kind\n")
	f.meet(t, desk, book)
	f.row(laptop2ID).RevokedAt = nil
	for range 3 {
		old.oldPass(t)
		f.meet(t, book, desk)
	}
	want(t, "beside it again", "CLAUDE.md", "be brief\nand kind\n", book, desk)
	gone()
	want(t, "its copy says nothing new", "CLAUDE.md", "be brief\nand kind\n", book, desk)
	want(t, "its other copy", "agents/a.md", "a\n", book, desk)
	f.idle(t, book, desk)
}

// While an older laptop's old copy is stored, a file that somebody deletes goes on every computer, and one that went with
// its whole folder comes back.
func TestAFileThatIsGoneOverAnOldCopy(t *testing.T) {
	t.Parallel()
	for _, wiped := range []bool{false, true} {
		t.Run(map[bool]string{false: "deleted", true: "the folder was emptied"}[wiped], func(t *testing.T) {
			t.Parallel()
			f, book, desk := pair(t, map[string]string{"CLAUDE.md": "be brief\n", "agents/a.md": "a\n", "skills/s/SKILL.md": "# s\n"})
			old := f.olderLaptop(t, laptop2ID, "Old Mac", map[string]string{"CLAUDE.md": "be brief\n", "agents/a.md": "an old agent\n",
				"skills/s/SKILL.md": "# an old skill\n"})
			f.row(laptop2ID).Presence = contract.PresenceOnline
			old.oldPass(t)
			f.meet(t, book, desk)
			now := f.clock.Now().UnixMilli()
			f.row(laptop2ID).RevokedAt = &now
			f.clock.Advance(time.Hour)
			if wiped {
				emptied(t, book.cfg)
			} else {
				book.remove(t, "agents/a.md")
				book.remove(t, "skills/s")
			}
			f.meet(t, book) // the Desktop is asleep
			agent, skill := "", ""
			if wiped {
				agent, skill = "an old agent\n", "# an old skill\n"
			}
			want(t, "alone", "agents/a.md", agent, book)
			want(t, "alone", "skills/s/SKILL.md", skill, book)
			f.meet(t, desk, book)
			f.meet(t, desk, book)
			if wiped {
				agent, skill = "a\n", "# s\n"
			}
			want(t, "together", "agents/a.md", agent, book, desk)
			want(t, "together", "skills/s/SKILL.md", skill, book, desk)
			f.idle(t, book, desk)
		})
	}
}

// An older laptop deletes at the hub what it does not have, while this one is off. The owner deleted none of it: it goes up
// again, also when that was all that this one had sent, and when this one starts without its state.
func TestAnOlderLaptopThatHasNothing(t *testing.T) {
	t.Parallel()
	files := map[string]string{"CLAUDE.md": "be brief\n", "agents/a.md": "a\n"}
	for _, stateless := range []bool{false, true} {
		t.Run(map[bool]string{false: "a restart", true: "a start without its state"}[stateless], func(t *testing.T) {
			t.Parallel()
			f := newFleet()
			book := f.laptop(t, bookID, "MacBook", files)
			f.meet(t, book)
			f.olderLaptop(t, laptop2ID, "Old Mac", nil).oldPass(t)
			if left := f.storedUnder(t, "config/agents"); len(left) != 0 {
				t.Fatalf("the older laptop left %v", left)
			}
			now := f.clock.Now().UnixMilli()
			f.row(laptop2ID).RevokedAt = &now
			f.clock.Advance(time.Hour)
			if stateless {
				if err := os.RemoveAll(filepath.Join(book.state, "agentstate")); err != nil {
					t.Fatal(err)
				}
			}
			book.restart(t)
			f.meet(t, book)
			desk := f.laptop(t, deskID, "Desktop", nil)
			f.meet(t, desk, book)
			for rel, content := range files {
				want(t, "a new computer", rel, content, desk, book)
			}
			f.idle(t, book, desk)
		})
	}
}

// Claude Code before 2.1.259 writes back what it read at its start, and a program can do so within a minute.
func TestAnOldCopyComesBack(t *testing.T) {
	t.Parallel()
	const one = `{"numStartups":3,"mcpServers":{"docs":{"command":"npx","args":["-y","docs-mcp"]}}}`
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "x\n"})
	book.write(t, "~/.claude.json", one)
	f.meet(t, book, desk)
	before := desk.read(t, "~/.claude.json")
	book.write(t, "~/.claude.json", strings.Replace(one, `"docs":`, `"web":{"command":"npx","args":["-y","web-mcp"]},"docs":`, 1))
	later(t)
	f.passes(t, 2, debounce, book.device, desk.device)
	if value(t, desk.read(t, "~/.claude.json"), "mcpServers", "web") == nil {
		t.Fatal("the second server did not come")
	}
	desk.write(t, "~/.claude.json", strings.Replace(before, "{", `{"tipsHistory":{"a":1},`, 1))
	f.passes(t, 3, debounce, desk.device, book.device)
	for _, c := range []*computer{book, desk} {
		if text := c.read(t, "~/.claude.json"); value(t, text, "mcpServers", "web") == nil || value(t, text, "mcpServers", "docs") == nil {
			t.Errorf("%s: %s", c.name, text)
		}
	}
	// after that minute it is what he wants
	f.clock.Advance(2 * time.Minute)
	desk.write(t, "~/.claude.json", before)
	f.meet(t, desk, book)
	if value(t, book.read(t, "~/.claude.json"), "mcpServers", "web") != nil {
		t.Error("a server that was removed later did not go")
	}
}

// What a person types between the commit and the write is his, and no clash with his own older words.
func TestAnEditDuringTheCommit(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "one\ntwo\nthree\nfour\nfive\n"})
	book.write(t, "CLAUDE.md", "ONE\ntwo\nthree\nfour\nfive\n")
	f.clock.Advance(debounce)
	book.run(t)
	desk.write(t, "CLAUDE.md", "one\ntwo\nthree\nfour\nfive!\n")
	desk.hub.onCommit = func(contract.CommitRequest) error {
		desk.hub.onCommit = nil
		desk.write(t, "CLAUDE.md", "one\ntwo\nthree\nfour\nfive!!\n")
		return nil
	}
	f.meet(t, desk, book)
	want(t, "all three edits", "CLAUDE.md", "ONE\ntwo\nthree\nfour\nfive!!\n", book, desk)
	if w := desk.warned("setup_conflict"); w != nil {
		t.Errorf("a person met his own words: %+v", w)
	}
}

// A commit that lost is merged again from what won, and one edit costs at most two commits.
func TestALostCommitIsMergedAgain(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "one\ntwo\nthree\n"})
	desk.write(t, "CLAUDE.md", "one\ntwo\nthree\nfour\n")
	book.write(t, "CLAUDE.md", "zero\none\ntwo\nthree\n")
	n := 0
	desk.hub.onCommit = func(contract.CommitRequest) error {
		if n++; n == 1 {
			f.clock.Advance(debounce)
			book.run(t) // it is a moment earlier
		}
		return nil
	}
	f.clock.Advance(debounce)
	desk.run(t)
	want(t, "in the same pass", "CLAUDE.md", "zero\none\ntwo\nthree\nfour\n", desk)
	f.meet(t, book, desk)
	want(t, "after it", "CLAUDE.md", "zero\none\ntwo\nthree\nfour\n", book, desk)
	desk.hub.onCommit = nil
	desk.hub.take()
	book.hub.take()
	desk.write(t, "CLAUDE.md", "zero\none\ntwo\nthree\nfour\nfive\n")
	f.meet(t, desk, book)
	if got := len(desk.hub.commits) + len(book.hub.commits); got > 2 {
		t.Errorf("one edit cost %d commits", got)
	}
	want(t, "an edit", "CLAUDE.md", "zero\none\ntwo\nthree\nfour\nfive\n", book, desk)
}

// A file or folder that is a link is this computer's own: not sent and not written over.
func TestALinkedFileStays(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "x\n", "agents/a.md": "a\n"})
	real := filepath.Join(desk.home, "dotfiles")
	writeFile(t, filepath.Join(real, "CLAUDE.md"), "mine\n")
	writeFile(t, filepath.Join(real, "rules", "r.md"), "my rule\n")
	desk.remove(t, "CLAUDE.md")
	for name, to := range map[string]string{"CLAUDE.md": filepath.Join(real, "CLAUDE.md"), "rules": filepath.Join(real, "rules")} {
		agentstate.MakeSymlink(t, to, filepath.Join(desk.cfg, name))
	}
	book.write(t, "CLAUDE.md", "x\ny\n")
	book.write(t, "rules/b.md", "b\n")
	book.write(t, "agents/b.md", "b\n")
	f.meet(t, book, desk)
	want(t, "behind the link", "CLAUDE.md", "mine\n", desk)
	want(t, "the first computer's", "CLAUDE.md", "x\ny\n", book)
	want(t, "no link", "agents/b.md", "b\n", desk)
	if _, err := os.Stat(filepath.Join(real, "rules", "b.md")); !os.IsNotExist(err) {
		t.Error("a file was written behind the link")
	}
	want(t, "not sent", "rules/r.md", "", book)
	f.idle(t, book, desk)
}

// The files of plugins go to the others, their deletes do not, and nothing of them is kept.
func TestPluginFiles(t *testing.T) {
	t.Parallel()
	const v1, v2 = "plugins/cache/m/p/1.0.0/a.js", "plugins/cache/m/p/2.0.0/a.js"
	list := func(dir, version, at string) string {
		return `{"version":2,"plugins":{"p@m":[{"scope":"user","installPath":"` + inJSON(dir) + `/plugins/cache/m/p/` + version + `","version":"` + version + `","lastUpdated":"` + at + `"}]}}`
	}
	f := newFleet()
	book := f.laptop(t, bookID, "MacBook", nil)
	desk := f.laptop(t, deskID, "Desktop", nil)
	book.write(t, v1, "one\n")
	book.write(t, "plugins/installed_plugins.json", list(book.cfg, "1.0.0", "2026-01-01T00:00:00.000Z"))
	f.meet(t, book, desk)
	want(t, "a plugin", v1, "one\n", desk)
	if text := desk.read(t, "plugins/installed_plugins.json"); !strings.Contains(text, filepath.ToSlash(desk.cfg)+"/plugins/cache/m/p/1.0.0") {
		t.Fatalf("the list of the desktop: %s", text)
	}
	later(t)
	book.write(t, v2, "two\n")
	book.write(t, "plugins/installed_plugins.json", list(book.cfg, "2.0.0", "2026-02-01T00:00:00.000Z"))
	book.remove(t, "plugins/cache/m/p/1.0.0")
	f.meet(t, book, desk)
	want(t, "the new version", v2, "two\n", desk)
	want(t, "the old one stays until Claude removes it", v1, "one\n", desk)
	if text := desk.read(t, "plugins/installed_plugins.json"); !strings.Contains(text, "2.0.0") {
		t.Errorf("the list of the desktop: %s", text)
	}
	book.write(t, v2, "from npm\n")
	f.clock.Advance(debounce)
	book.run(t)
	desk.write(t, v2, "from git\n")
	f.meet(t, desk, book)
	want(t, "both have another copy", v2, "from npm\n", book, desk)
	if len(desk.keptTexts(t, v2)) != 0 || desk.warned("setup_conflict") != nil {
		t.Error("a plugin's file was kept, or somebody heard of it")
	}
}

// Each computer has lists of its own, and reads the tools of the others. A device that reads only one list gets all in it.
func TestEachComputerHasItsLists(t *testing.T) {
	t.Parallel()
	f := newFleet()
	f.row(machineID).Kind = contract.DeviceMachine
	book := f.laptop(t, bookID, "MacBook", map[string]string{"CLAUDE.md": "x\n", "agents/node_modules/x.js": "x\n"})
	desk := f.laptop(t, deskID, "Desktop", nil)
	desk.tools = `{"name":"typescript","version":"5.7.0"},{"name":"bun","version":"1.2.0"}`
	f.meet(t, book, desk)
	for id, c := range map[string]*computer{deskID: book, bookID: desk} {
		data, err := os.ReadFile(filepath.Join(c.home, ".lunafold", contract.ToolListsDir, id+".json"))
		if err != nil || !strings.Contains(string(data), "typescript") {
			t.Errorf("%s has %q of the other computer (%v)", c.name, data, err)
		}
		for _, name := range []string{"manifest.json", "skipped.json", "redactions.json"} {
			if _, ok := f.stored(t, "config/devices/"+c.id+"/"+name); !ok {
				t.Errorf("%s stored no %s", c.name, name)
			}
		}
	}
	for _, lp := range []string{"config/skipped.json", "config/redactions.json"} {
		if _, ok := f.stored(t, lp); ok {
			t.Errorf("%s is still written", lp)
		}
	}
	all, _ := f.stored(t, claude.ManifestPath)
	if !strings.Contains(all, `"bun"`) || !strings.Contains(all, "5.7.0") || strings.Contains(all, "5.6.3") {
		t.Errorf("the one list of all: %s", all)
	}
	f.idle(t, book, desk)
}

// A router that does not take the new paths gets the lists at the old ones.
func TestARouterWithoutListsOfEachComputer(t *testing.T) {
	t.Parallel()
	f := newFleet()
	book := f.laptop(t, bookID, "MacBook", map[string]string{"CLAUDE.md": "x\n"})
	book.hub.onCommit = func(req contract.CommitRequest) error {
		for _, ch := range req.Changes {
			if strings.HasPrefix(ch.Path, "config/devices/") {
				return contract.NewError(contract.CodeInvalidAgentPath, ch.Path)
			}
		}
		return nil
	}
	for range 6 {
		f.clock.Advance(time.Minute)
		book.run(t)
	}
	for _, lp := range []string{claude.ManifestPath, "config/skipped.json", "config/redactions.json", "config/CLAUDE.md"} {
		if _, ok := f.stored(t, lp); !ok {
			t.Errorf("%s is not stored", lp)
		}
	}
	book.hub.take()
	f.quiet(t, book.device)
}

// The update from a version that only sent: nothing is sent, nothing lost, and what the others have comes.
func TestTheUpdateSendsNothing(t *testing.T) {
	t.Parallel()
	f := newFleet()
	files := map[string]string{"CLAUDE.md": "be brief\n", "agents/a.md": "a\n", "settings.json": allowText("Bash(ls)")}
	book := f.olderLaptop(t, bookID, "MacBook", files)
	desk := f.olderLaptop(t, deskID, "Desktop", map[string]string{"CLAUDE.md": "be brief\n", "agents/b.md": "b\n", "settings.json": allowText("Bash(pwd)")})
	f.settle(t, book.device, desk.device)
	for _, c := range []*computer{book, desk} {
		f.row(c.id).Capabilities = []contract.Capability{contract.CapabilitySetupSync}
		c.deps.Storage = &fleetHub{c.hub, f}
		c.restart(t)
		c.hub.take()
	}
	f.meet(t, book)
	for _, ch := range book.hub.take() {
		if !strings.HasPrefix(ch.Path, "config/devices/") {
			t.Errorf("the update sent %s", ch.Path)
		}
	}
	f.meet(t, desk, book)
	want(t, "from the other computer", "agents/a.md", "a\n", book, desk)
	want(t, "from the other computer", "agents/b.md", "b\n", book, desk)
	for _, c := range []*computer{book, desk} {
		if got := c.allowed(t); !slices.Contains(got, "Bash(ls)") || !slices.Contains(got, "Bash(pwd)") {
			t.Errorf("%s allows %v", c.name, got)
		}
	}
	f.idle(t, book, desk)
}

// Two names that a disk takes for one: only one of them comes, and nothing goes back and forth.
func TestADiskThatFoldsNames(t *testing.T) {
	t.Parallel()
	f := newFleet()
	book := f.laptop(t, bookID, "MacBook", map[string]string{"agents/a.md": "a\n"})
	f.meet(t, book)
	auto := true
	for lp, text := range map[string]string{"config/agents/A.md": "A\n", "config/skills/PDF/SKILL.md": "upper\n", "config/skills/pdf/SKILL.md": "lower\n", "config/skills/pdf/x.md": "x\n"} {
		sha := f.storage.AddBlob([]byte(text))
		ch := contract.PutFile(lp, contract.BaseAbsent(), []contract.Chunk{{SHA256: sha, Size: int64(len(text))}}, contract.CRC32Hex(crc(text)), 1, false)
		if _, err := f.storage.As("dev_linux", "Linux").Commit(context.Background(), ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(f.clock.Now()),
			Changes: []contract.Change{ch}, Options: &contract.CommitOptions{AutoParents: &auto}}); err != nil {
			t.Fatal(err)
		}
	}
	f.meet(t, book)
	folds := false
	if a, err := os.Stat(strings.ToUpper(filepath.Join(book.cfg, "agents", "a.md"))); err == nil {
		b, _ := os.Stat(filepath.Join(book.cfg, "agents", "a.md"))
		folds = os.SameFile(a, b)
	}
	if folds {
		want(t, "its own", "agents/a.md", "a\n", book)
		want(t, "the first of the two", "skills/pdf/SKILL.md", "upper\n", book)
	} else {
		want(t, "both", "agents/A.md", "A\n", book)
		want(t, "both", "skills/pdf/x.md", "x\n", book)
	}
	f.idle(t, book)
}

// A computer that lost its power right after a commit knows what it sent: a rule that is taken back before the next start
// does not come back from its own version.
func TestAPowerCutAfterTheCommit(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"settings.json": allowText("Bash(ls)")})
	desk.write(t, "settings.json", allowText("Bash(ls)", "Bash(rm:*)"))
	state := filepath.Join(desk.state, "agentstate", "state.json")
	before, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	desk.hub.committed = func() { panic("power") }
	func() {
		defer func() { _ = recover() }()
		f.clock.Advance(debounce)
		desk.run(t)
	}()
	desk.hub.committed = nil
	if after, _ := os.ReadFile(state); string(after) != string(before) {
		t.Fatal("the state was saved after the power cut")
	}
	desk.write(t, "settings.json", allowText("Bash(ls)"))
	desk.restart(t)
	f.meet(t, desk, book)
	for _, c := range []*computer{book, desk} {
		if got := c.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
			t.Errorf("%s allows %v", c.name, got)
		}
	}
}

// An older computer that comes back to work after the merge was on: this one goes on sending its own changes of the merged
// files, by their parts, and takes nothing.
func TestAnOlderComputerComesBack(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"settings.json": allowText("Bash(ls)", "Bash(rm:*)"), "CLAUDE.md": "one\ntwo\n"})
	f.row(laptop2ID).Presence = contract.PresenceOnline
	f.clock.Advance(time.Hour)
	f.meet(t, book, desk)
	book.write(t, "settings.json", allowText("Bash(ls)"))
	book.write(t, "CLAUDE.md", "one\ntwo\nthree\n")
	f.meet(t, book, desk)
	if stored, _ := f.stored(t, "config/settings.json"); strings.Contains(stored, "Bash(rm:*)") {
		t.Errorf("a rule that was taken back is stored: %s", stored)
	}
	want(t, "held", "CLAUDE.md", "one\ntwo\n", desk)
	f.row(laptop2ID).Presence = contract.PresenceOffline
	at := f.clock.Now().Add(-48 * time.Hour).UnixMilli()
	f.row(laptop2ID).LastSeenAt = &at
	f.clock.Advance(time.Hour)
	f.meet(t, book, desk)
	want(t, "after the hold", "CLAUDE.md", "one\ntwo\nthree\n", book, desk)
	if got := desk.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("the desktop allows %v", got)
	}
	f.idle(t, book, desk)
}

// lunafold back --undo puts the newest copies back, and the next pass sends them as changes of this computer.
func TestAnUndoGoesToTheOthers(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"agents/a.md": "a\n", "agents/b.md": "b\n", "agents/c.md": "c\n"})
	later(t)
	book.write(t, "agents/a.md", "worse\n")
	book.remove(t, "agents/b.md")
	f.clock.Advance(debounce)
	book.run(t)
	f.clock.Advance(goneWait)
	book.run(t)
	f.meet(t, desk, book)
	want(t, "before", "agents/b.md", "", desk)
	store := kept.New(filepath.Join(desk.home, ".lunafold", "kept"), f.clock)
	sets := desk.sets(t)
	if len(sets) != 1 || sets[0].From != "MacBook" {
		t.Fatalf("kept %+v", sets)
	}
	if err := store.Undo(sets[0]); err != nil {
		t.Fatal(err)
	}
	f.meet(t, desk, book)
	want(t, "after the undo", "agents/a.md", "a\n", book, desk)
	want(t, "after the undo", "agents/b.md", "b\n", book, desk)
	f.idle(t, book, desk)
}

// A setup with thousands of plugin files is on a new computer in less than a minute.
func TestABigSetupComesQuickly(t *testing.T) {
	const files = 8300
	f := newFleet()
	auto := true
	hub := f.storage.As(bookID, "MacBook")
	var changes []contract.Change
	for i := range files {
		text := fmt.Sprintf("file %d of a plugin\n%s", i, strings.Repeat("x", i%4000))
		sha := f.storage.AddBlob([]byte(text))
		changes = append(changes, contract.PutFile(fmt.Sprintf("config/plugins/cache/m/p%d/1.0.0/f%d.md", i%90, i), contract.BaseAbsent(),
			[]contract.Chunk{{SHA256: sha, Size: int64(len(text))}}, contract.CRC32Hex(crc(text)), 1, false))
	}
	for part := range slices.Chunk(changes, contract.CommitMaxChanges) {
		if _, err := hub.Commit(context.Background(), ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(f.clock.Now()), Changes: part,
			Options: &contract.CommitOptions{AutoParents: &auto}}); err != nil {
			t.Fatal(err)
		}
	}
	desk := f.laptop(t, deskID, "Desktop", nil)
	// how long this machine's disk takes for one file: a slow or busy one has no part in what is tested
	start := time.Now()
	for i := range 40 {
		file, err := os.Create(filepath.Join(desk.home, fmt.Sprint("probe", i)))
		if err == nil {
			_, err = file.WriteString("x")
		}
		if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
			t.Fatal(err)
		}
	}
	each := time.Since(start) / 40
	start = time.Now()
	desk.run(t)
	took := time.Since(start)
	n := 0
	_ = filepath.WalkDir(desk.cfg, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			n++
		}
		return err
	})
	t.Logf("%d files in %v; the disk takes %v for one", n, took, each)
	if n != files {
		t.Errorf("%d of %d files came", n, files)
	}
	if limit := max(time.Minute, 2*files*each); took > limit { // it can be slower than a moment ago
		t.Errorf("%d files took %v, longer than %v", n, took, limit)
	}
	start = time.Now()
	f.passes(t, 1, debounce, desk.device)
	t.Logf("a pass with nothing to do: %v", time.Since(start))
}

// While a Claude Code runs that would write its older copy back, ~/.claude.json is not written. What changed here goes out.
func TestAnOlderClaudeRuns(t *testing.T) {
	t.Parallel()
	server := func(names ...string) string {
		var out []string
		for _, n := range names {
			out = append(out, `"`+n+`":{"command":"npx","args":["-y","`+n+`-mcp"]}`)
		}
		return `{"mcpServers":{` + strings.Join(out, ",") + `}}`
	}
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "x\n"})
	book.write(t, "~/.claude.json", server("docs"))
	f.meet(t, book, desk)
	desk.write(t, fmt.Sprintf("sessions/%d.json", os.Getpid()), fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":"/x","version":"2.1.200"}`, os.Getpid(), sid))
	book.write(t, "~/.claude.json", server("docs", "web"))
	f.meet(t, book, desk)
	desk.write(t, "~/.claude.json", server("docs", "db"))
	f.meet(t, desk, book)
	if text := desk.read(t, "~/.claude.json"); text != server("docs", "db") {
		t.Errorf("the file was written while Claude runs: %s", text)
	}
	if text := book.read(t, "~/.claude.json"); value(t, text, "mcpServers", "db") == nil || value(t, text, "mcpServers", "web") == nil {
		t.Errorf("the first computer has %s", text)
	}
	desk.remove(t, fmt.Sprintf("sessions/%d.json", os.Getpid()))
	f.meet(t, desk, book)
	if text := desk.read(t, "~/.claude.json"); value(t, text, "mcpServers", "db") == nil || value(t, text, "mcpServers", "web") == nil {
		t.Errorf("after Claude ended: %s", text)
	}
	f.idle(t, book, desk)
}

// A hub that cannot be asked now keeps the setup waiting. One that does not tell this device is an older one.
func TestAHubThatDoesNotTell(t *testing.T) {
	t.Parallel()
	f := newFleet()
	book := f.laptop(t, bookID, "MacBook", map[string]string{"agents/a.md": "a\n"})
	f.err = contract.NewError(contract.CodeUnavailable, "no network")
	f.clock.Advance(debounce)
	book.s.OnHead(ns, f.storage.Head(ns))
	if err := book.s.RunOnce(context.Background()); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("the pass says %v", err)
	}
	if got := f.storedUnder(t, "config/"); len(got) != 0 {
		t.Errorf("stored before anybody knew who is there: %v", got)
	}
	f.err = contract.NewError(contract.CodeForbidden, "not for devices")
	f.clock.Advance(time.Hour)
	f.meet(t, book)
	if _, ok := f.stored(t, "config/agents/a.md"); !ok {
		t.Error("an older router gets nothing")
	}
}
