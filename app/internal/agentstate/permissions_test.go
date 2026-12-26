package agentstate_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A permission that the owner removes on a computer goes on the servers, too (state.md §14.6, D-906).

// permPair is a computer and a machine whose setup goes over with pass.
type permPair struct {
	lap, mac *device
}

func newPermPair(t *testing.T) *permPair {
	w := newWorld()
	return &permPair{lap: w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app"),
		mac: w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")}
}

// pass sends the computer's setup and lets the machine take it, as before a prompt.
func (p *permPair) pass(t *testing.T) {
	t.Helper()
	if err := p.lap.s.SyncConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.mac.s.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (d *device) settingsPath() string   { return filepath.Join(d.cfg, "settings.json") }
func (d *device) claudeJSONPath() string { return filepath.Join(d.home, ".claude.json") }

// permissions are the lists of d's settings.json.
func (d *device) permissions(t *testing.T) map[string][]string {
	t.Helper()
	var f struct {
		Permissions map[string][]string `json:"permissions"`
	}
	data, err := os.ReadFile(d.settingsPath())
	if err != nil || json.Unmarshal(data, &f) != nil {
		t.Fatalf("settings of %s: %s, %v", d.name, data, err)
	}
	return f.Permissions
}

// allowHere adds rule to d's own settings.json, as an answer in a terminal there does.
func (d *device) allowHere(t *testing.T, list, rule string) {
	t.Helper()
	data, err := os.ReadFile(d.settingsPath())
	var f map[string]any
	if err != nil || json.Unmarshal(data, &f) != nil {
		t.Fatalf("settings of %s: %s, %v", d.name, data, err)
	}
	perms, _ := f["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
		f["permissions"] = perms
	}
	rules, _ := perms[list].([]any)
	perms[list] = append(rules, rule)
	out, _ := json.Marshal(f)
	writeFile(t, d.settingsPath(), string(out))
}

func TestARemovedPermissionGoesOnTheServer(t *testing.T) {
	p := newPermPair(t)
	writeFile(t, p.lap.settingsPath(), `{"model":"opus","permissions":{"allow":["Bash(ls)","Bash(rm:*)"],"additionalDirectories":["/srv/a","/srv/b"]}}`)
	p.pass(t)
	p.mac.allowHere(t, "allow", "Bash(make)")
	p.mac.allowHere(t, "deny", "Read(./private/**)")

	writeFile(t, p.lap.settingsPath(), `{"model":"opus","permissions":{"allow":["Bash(ls)"],"additionalDirectories":["/srv/a"]}}`)
	p.pass(t)
	got := p.mac.permissions(t)
	if !slices.Equal(got["allow"], []string{"Bash(ls)", "Bash(make)"}) {
		t.Errorf("allow = %v", got["allow"])
	}
	if !slices.Equal(got["additionalDirectories"], []string{"/srv/a"}) {
		t.Errorf("additionalDirectories = %v", got["additionalDirectories"])
	}
	if !slices.Equal(got["deny"], []string{"Read(./private/**)"}) {
		t.Errorf("the server's own deny = %v", got["deny"])
	}

	// the whole object goes: what the server allowed itself stays
	writeFile(t, p.lap.settingsPath(), `{"model":"opus"}`)
	p.pass(t)
	if got := p.mac.permissions(t); !slices.Equal(got["allow"], []string{"Bash(make)"}) || len(got["additionalDirectories"]) != 0 {
		t.Errorf("without the computer's permissions: %v", got)
	}
}

// The last rule of a file with nothing else in it leaves a text without a value, which a computer else never sends
// (state.md §13.7).
func TestTheLastRemovedPermissionGoesOnTheServer(t *testing.T) {
	p := newPermPair(t)
	writeFile(t, p.lap.settingsPath(), `{"permissions":{"allow":["Bash(rm:*)"]}}`)
	p.pass(t)
	writeFile(t, p.lap.settingsPath(), `{"permissions":{"allow":[]}}`)
	p.pass(t)
	if got := p.mac.permissions(t); len(got["allow"]) != 0 {
		t.Fatalf("allow = %v", got["allow"])
	}
}

func TestARemovedProjectTakesItsPermissionsAlong(t *testing.T) {
	p := newPermPair(t)
	project := func(d *device, rel, body string) string {
		return `"` + inJSON(filepath.ToSlash(filepath.Join(d.space, rel))) + `":` + body
	}
	shop, blog := `{"allowedTools":["Bash(rm:*)"],"enabledMcpjsonServers":["db"],"hasTrustDialogAccepted":true}`, `{"allowedTools":["Bash(ls)"]}`
	writeFile(t, p.lap.claudeJSONPath(), `{"projects":{`+project(p.lap, "shop", shop)+`,`+project(p.lap, "blog", blog)+`}}`)
	p.pass(t)
	if data, err := os.ReadFile(p.mac.claudeJSONPath()); err != nil || !strings.Contains(string(data), "Bash(rm:*)") {
		t.Fatalf("the machine never had the rule: %s, %v", data, err)
	}
	writeFile(t, p.lap.claudeJSONPath(), `{"projects":{`+project(p.lap, "blog", blog)+`}}`)
	p.pass(t)
	var f struct {
		Projects map[string]map[string]any `json:"projects"`
	}
	data, err := os.ReadFile(p.mac.claudeJSONPath())
	if err != nil || json.Unmarshal(data, &f) != nil {
		t.Fatalf("%s, %v", data, err)
	}
	for _, key := range []string{"allowedTools", "enabledMcpjsonServers", "hasTrustDialogAccepted"} {
		if v, there := f.Projects[filepath.ToSlash(filepath.Join(p.mac.space, "shop"))][key]; there {
			t.Errorf("%s of the project that is gone = %v", key, v)
		}
	}
	if f.Projects[filepath.ToSlash(filepath.Join(p.mac.space, "blog"))]["allowedTools"] == nil {
		t.Errorf("the other project lost its rules: %s", data)
	}
}

// allowed is d's allow list.
func (d *device) allowed(t *testing.T) []string { return d.permissions(t)["allow"] }

func (d *device) basePath() string {
	return filepath.Join(d.state, "agentstate", "base", "settings.json")
}

func allowText(rules ...string) string {
	b, _ := json.Marshal(map[string]any{"permissions": map[string]any{"allow": rules}})
	return string(b)
}

// ownRule is a pair whose machine took the setup and then allowed Bash(make) itself.
func ownRule(t *testing.T, rules ...string) *permPair {
	p := newPermPair(t)
	writeFile(t, p.lap.settingsPath(), allowText(rules...))
	p.pass(t)
	p.mac.allowHere(t, "allow", "Bash(make)")
	return p
}

func TestTheServersOwnRuleStays(t *testing.T) {
	p := ownRule(t, "Bash(ls)")
	for i := range 5 {
		writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)", fmt.Sprintf("Bash(echo %d)", i)))
		if i == 2 {
			p.mac.restart(t)
		}
		p.pass(t)
		if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)", fmt.Sprintf("Bash(echo %d)", i), "Bash(make)"}) {
			t.Fatalf("after change %d: %v", i, got)
		}
	}
	if info, err := os.Stat(p.mac.basePath()); err != nil || !private(info) {
		t.Errorf("the base: %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(p.lap.state, "agentstate", "base")); !os.IsNotExist(err) {
		t.Errorf("a computer keeps a base: %v", err)
	}
}

// The first start of a version that keeps a base, and every base that does not count: the machine joins at once,
// although its record says that the file is there, and only what a computer allows is allowed (state.md §14.6).
func TestWithoutABaseOnlyTheComputersRulesAllow(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, base string){
		"none":      func(t *testing.T, base string) { _ = os.RemoveAll(filepath.Dir(base)) },
		"damaged":   func(t *testing.T, base string) { writeFile(t, base, `{"contentId":"`) },
		"empty":     func(t *testing.T, base string) { writeFile(t, base, "") },
		"no text":   func(t *testing.T, base string) { writeFile(t, base, `{}`) },
		"not a map": func(t *testing.T, base string) { writeFile(t, base, `["Bash(old)"]`) },
		"another version's": func(t *testing.T, base string) {
			writeFile(t, base, `{"contentId":"`+strings.Repeat("0", 64)+`","text":"{}"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := ownRule(t, "Bash(ls)")
			p.mac.allowHere(t, "deny", "Read(./private/**)")
			p.mac.allowHere(t, "ask", "Bash(git push)")
			p.mac.allowHere(t, "additionalDirectories", "/srv/old")
			spoil(t, p.mac.basePath())
			p.mac.restart(t)
			p.pass(t)
			got := p.mac.permissions(t)
			if !slices.Equal(got["allow"], []string{"Bash(ls)"}) || len(got["additionalDirectories"]) != 0 ||
				!slices.Equal(got["deny"], []string{"Read(./private/**)"}) || !slices.Equal(got["ask"], []string{"Bash(git push)"}) {
				t.Errorf("permissions = %v", got)
			}
			// from here on the machine knows its own again
			p.mac.allowHere(t, "allow", "Bash(make)")
			writeFile(t, p.lap.settingsPath(), allowText("Bash(date)"))
			p.pass(t)
			if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(date)", "Bash(make)"}) {
				t.Errorf("after the next change: %v", got)
			}
		})
	}
}

// stopped is the panic of a test that stops a machine in the middle of a pass.
type stopped struct{}

// A machine that stops at any step of a join never allows a rule that was taken back: neither one that the cut version
// took back, nor one that was new in it and is taken back by the next (state.md §14.6, D-907).
func TestAStopInTheMiddleOfAJoinAllowsNothingRemoved(t *testing.T) {
	serverRunsHere(t)
	stopAt, step := 0, 0
	var ops []string
	agentstate.TraceDisk(t, func(op, _ string) {
		if stopAt == 0 {
			return
		}
		if step++; step == stopAt {
			ops = append(ops, op)
			panic(stopped{})
		}
	})
	for n := 1; ; n++ {
		p := ownRule(t, "Bash(ls)", "Bash(rm:*)")
		writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)", "Bash(new)"))
		if err := p.lap.s.SyncConfig(context.Background()); err != nil {
			t.Fatal(err)
		}
		cut := func() (cut bool) {
			defer func() {
				stopAt = 0
				if r := recover(); r != nil {
					if _, ok := r.(stopped); !ok {
						panic(r)
					}
					cut = true
				}
			}()
			stopAt, step = n, 0
			if _, err := p.mac.s.Apply(context.Background()); err != nil {
				t.Fatal(err)
			}
			return false
		}()
		if !cut {
			break // the pass has no more steps
		}
		op := ops[len(ops)-1]
		p.mac.restart(t)
		writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)"))
		p.pass(t)
		got := p.mac.allowed(t)
		if !slices.Contains(got, "Bash(ls)") || slices.Contains(got, "Bash(rm:*)") || slices.Contains(got, "Bash(new)") {
			t.Errorf("stopped at step %d (%s): allow = %v", n, op, got)
		}
		if op == "dropbase" && !slices.Contains(got, "Bash(make)") {
			t.Errorf("stopped before the first write: the machine's own rule is gone: %v", got)
		}
	}
	if want := []string{"dropbase", "dropped", "syncdir", "save", "keepbase"}; len(ops) < len(want) || !slices.Equal(ops[:len(want)], want) {
		t.Errorf("the order of the writes: %v", ops)
	}
}

// What is stored counts, whichever computer it came from.
func TestTwoComputersInTurn(t *testing.T) {
	p := ownRule(t, "Bash(ls)", "Bash(rm:*)")
	for _, c := range []struct {
		device string
		rules  []string
	}{{"dev_second", []string{"Bash(ls)", "Bash(date)"}}, {laptopID, []string{"Bash(rm:*)"}}, {"dev_second", nil}} {
		text := []byte(allowText(c.rules...))
		commitShared(t, p.lap.w, c.device, "Mac", []contract.Change{putShared("config/settings.json", text)}, text)
		if _, err := p.mac.s.Apply(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := p.mac.allowed(t); !slices.Equal(got, append(slices.Clone(c.rules), "Bash(make)")) {
			t.Errorf("after %s stored %v: %v", c.device, c.rules, got)
		}
	}
}

// A long pass that brings the rest of the setup does not hold a removal back: Apply takes the joined files meanwhile.
func TestARemovedPermissionDoesNotWaitForALongPass(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := uploaded(t, w, map[string]string{"settings.json": allowText("Bash(ls)", "Bash(rm:*)")})
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	// the pass that hangs has a version of the settings in hand, too, which is no longer the stored one at its end
	files := skillFiles(300)
	files["settings.json"] = allowText("Bash(ls)", "Bash(rm:*)", "Bash(new)")
	lap.writeConfig(t, files)
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	gate, held := make(chan struct{}), make(chan struct{}, 8)
	blobs.onBatch = func(context.Context, int) error {
		held <- struct{}{}
		<-gate
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- mac.s.SyncConfig(ctx) }()
	<-held
	if got := mac.allowed(t); !slices.Contains(got, "Bash(rm:*)") {
		t.Fatalf("the machine never had the rule: %v", got)
	}
	writeFile(t, lap.settingsPath(), allowText("Bash(ls)"))
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := mac.s.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if got := mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("during the pass: %v", got)
	}
	close(gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("after the pass: %v", got)
	}
}

// passes runs n passes of both sides, a file's debounce apart. The computer goes on after an error, as its daemon does.
func (p *permPair) passes(t *testing.T, n int) {
	t.Helper()
	for range n {
		p.lap.w.clock.Advance(debounce)
		if err := p.lap.s.SyncConfig(context.Background()); err != nil {
			t.Logf("the computer: %v", err)
		}
		if _, err := p.mac.s.Apply(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

// His file has no rules also when it is gone, holds no value or is no JSON: Claude on his computer asks before everything
// then, and after two passes so does the server. What else is stored stays, and so does the server's own (state.md §13.7).
func TestAFileThatSaysNothingHasNoRules(t *testing.T) {
	const full, gone = `{"model":"opus","permissions":{"allow":["Bash(ls)","Bash(rm:*)"],"deny":["Read(./a)"],"additionalDirectories":["/srv/a"]}}`, "gone"
	for text, deny := range map[string][]string{ // the text, and what the server refuses then
		`{"model":"opus","permissions":{"allow":["Bash(ls)",]}}`: {"Read(./a)"},
		`{"model":"opus","permissions":{"allow":["Bash`:          {"Read(./a)"},
		"":                          {"Read(./a)"},
		`{}`:                        nil,
		`{"apiKeyHelper":"/bin/x"}`: nil, // a key that is never sent
		gone:                        nil,
	} {
		t.Run(text, func(t *testing.T) {
			p := newPermPair(t)
			write := func(text string) {
				if text != gone {
					writeFile(t, p.lap.settingsPath(), text)
				} else if err := os.Remove(p.lap.settingsPath()); err != nil {
					t.Fatal(err)
				}
			}
			write(full)
			p.pass(t)
			p.mac.allowHere(t, "allow", "Bash(make)")
			write(text)
			p.passes(t, 1)
			if got := p.mac.allowed(t); !slices.Contains(got, "Bash(rm:*)") {
				t.Errorf("after one pass, when an editor may be writing the file: %v", got)
			}
			p.passes(t, 1)
			if got := p.mac.permissions(t); !slices.Equal(got["allow"], []string{"Bash(make)"}) || len(got["additionalDirectories"]) != 0 ||
				!slices.Equal(got["deny"], deny) {
				t.Errorf("after two passes: %v", got)
			}
			if got, _ := p.lap.w.stored(t, "config/settings.json"); !strings.Contains(got, "opus") {
				t.Errorf("stored: %q", got)
			}
			head := p.lap.w.storage.Head(ns)
			p.passes(t, 2)
			p.lap.restart(t)
			p.passes(t, 2)
			if n := p.lap.w.storage.Head(ns) - head; n != 0 {
				t.Errorf("%d more commits", n)
			}
			write(full)
			p.passes(t, 1)
			if got := p.mac.permissions(t); !slices.Equal(got["allow"], []string{"Bash(ls)", "Bash(rm:*)", "Bash(make)"}) || !slices.Equal(got["deny"], []string{"Read(./a)"}) {
				t.Errorf("with the file as it was: %v", got)
			}
		})
	}
}

// A file that lost what allows because it was no JSON, and is then gone, loses the rest of its rules, too.
func TestABrokenFileThatIsRemoved(t *testing.T) {
	p := newPermPair(t)
	writeFile(t, p.lap.settingsPath(), `{"permissions":{"allow":["Bash(ls)"],"deny":["Read(./a)"]}}`)
	p.pass(t)
	writeFile(t, p.lap.settingsPath(), `{"permissions":`)
	p.passes(t, 2)
	if got := p.mac.permissions(t); len(got["allow"]) != 0 || !slices.Equal(got["deny"], []string{"Read(./a)"}) {
		t.Errorf("no JSON: %v", got)
	}
	if err := os.Remove(p.lap.settingsPath()); err != nil {
		t.Fatal(err)
	}
	p.passes(t, 2)
	if got := p.mac.permissions(t); len(got["allow"])+len(got["deny"]) != 0 {
		t.Errorf("gone: %v", got)
	}
}

func TestAByteOrderMarkCostsNothing(t *testing.T) {
	p := ownRule(t, "Bash(ls)", "Bash(rm:*)")
	writeFile(t, p.lap.settingsPath(), "\ufeff"+allowText("Bash(ls)"))
	p.pass(t)
	if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)", "Bash(make)"}) {
		t.Errorf("allow = %v", got)
	}
}

// A setup that is gone as a whole was wiped, not taken back: the servers keep it, also when Claude makes a new file and
// when a part of the setup comes back (state.md §13.7).
func TestAWipedFolderTakesNoRuleBack(t *testing.T) {
	for name, wipe := range map[string]func(t *testing.T, cfg string) error{
		"the folder": func(_ *testing.T, cfg string) error { return os.RemoveAll(cfg) },
		"the folder, and Claude makes it again": func(t *testing.T, cfg string) error {
			defer writeFile(t, filepath.Join(cfg, "settings.json"), "{}")
			return os.RemoveAll(cfg)
		},
		"all that is in it": func(t *testing.T, cfg string) error {
			return errors.Join(os.Remove(filepath.Join(cfg, "CLAUDE.md")), os.Remove(filepath.Join(cfg, "settings.json")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPermPair(t)
			p.lap.writeConfig(t, map[string]string{"CLAUDE.md": "be brief\n", "settings.json": allowText("Bash(ls)")})
			p.pass(t)
			if err := wipe(t, p.lap.cfg); err != nil {
				t.Fatal(err)
			}
			p.passes(t, 3)
			p.lap.writeConfig(t, map[string]string{"CLAUDE.md": "be brief\n"})
			p.passes(t, 3)
			if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
				t.Errorf("allow = %v", got)
			}
		})
	}
}

// A power cut can take a file from the disk that was written a moment before it: nobody removed that one (state.md §9).
func TestAFileThatTheDiskForgotTakesNoRuleBack(t *testing.T) {
	p := newPermPair(t)
	p.lap.writeConfig(t, map[string]string{"CLAUDE.md": "be brief\n", "settings.json": allowText("Bash(ls)")})
	p.pass(t)
	if err := os.Remove(p.lap.settingsPath()); err != nil {
		t.Fatal(err)
	}
	p.lap.editState(t, func(st map[string]any) { // no program can set back when a disk changed something, so the record is later
		st["files"].(map[string]any)["config/settings.json"].(map[string]any)["lc"] = time.Now().Add(time.Hour).UnixNano()
	})
	p.passes(t, 3)
	if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("allow = %v", got)
	}
}

// The last rule of claude.json goes like that of the settings, and the MCP servers in it stay.
func TestTheLastRuleOfAProjectGoesOnTheServer(t *testing.T) {
	for name, rest := range map[string]string{"an empty list": `{"projects":{"DIR":{"allowedTools":[]}}}`, "no project": `{"projects":{}}`, "no projects": `{"numStartups":3}`} {
		t.Run(name, func(t *testing.T) {
			p := newPermPair(t)
			writeFile(t, p.lap.claudeJSONPath(), strings.ReplaceAll(`{"mcpServers":{"github":{"command":"npx"}},"projects":{"DIR":{"allowedTools":["Bash(rm:*)"]}}}`, "DIR", inJSON(p.lap.space)))
			p.pass(t)
			tools := func() string {
				data, err := os.ReadFile(p.mac.claudeJSONPath())
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			if !strings.Contains(tools(), "Bash(rm:*)") {
				t.Fatalf("the server never had the rule: %s", tools())
			}
			writeFile(t, p.lap.claudeJSONPath(), strings.ReplaceAll(rest, "DIR", inJSON(p.lap.space)))
			p.passes(t, 2)
			if got := tools(); strings.Contains(got, "Bash(rm:*)") || !strings.Contains(got, "github") {
				t.Errorf("claude.json of the server: %s", got)
			}
		})
	}
}

// On a full disk a second copy has no room: here the folder takes no new file. The text is then written in place.
func TestAFullDiskKeepsNoRemovedRule(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into every folder")
	}
	p := ownRule(t, "Bash(ls)", "Bash(rm:*)")
	writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)"))
	if err := os.Chmod(p.mac.cfg, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p.mac.cfg, 0o700) })
	p.pass(t)
	if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)", "Bash(make)"}) {
		t.Errorf("allow = %v", got)
	}
}

// When it cannot be written in place either, the file goes: a missing one allows nothing. The cause is returned, so the
// next pass writes the file.
func TestAFileThatCannotBeWrittenGoes(t *testing.T) {
	p := newPermPair(t)
	path, cause := p.mac.settingsPath(), errors.New("no space left")
	writeFile(t, path, allowText("Bash(rm:*)"))
	if err := os.Link(path, filepath.Join(p.mac.home, "second name")); err != nil { // not written in place
		t.Fatal(err)
	}
	if err := p.mac.s.DevRewrite(path, []byte("{}"), cause); !errors.Is(err, cause) {
		t.Errorf("DevRewrite = %v", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
}

// A base that cannot be removed, nor written, keeps no rule either.
func TestABaseThatCannotBeRemoved(t *testing.T) {
	serverRunsHere(t)
	if os.Getuid() == 0 {
		t.Skip("root writes into every folder")
	}
	p := ownRule(t, "Bash(ls)", "Bash(rm:*)")
	dir := filepath.Dir(p.mac.basePath())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)"))
	if err := p.lap.s.SyncConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.mac.s.Apply(context.Background()); err == nil {
		t.Error("the new base was written")
	}
	if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)", "Bash(make)"}) {
		t.Errorf("allow = %v", got)
	}
}

// A settings.json that is a link on the server is no copy of its own: the file takes the link's place, and what the link
// names stays as it is, unread.
func TestALinkOnTheServerIsReplaced(t *testing.T) {
	serverRunsHere(t)
	p := ownRule(t, "Bash(ls)", "Bash(rm:*)")
	real := filepath.Join(p.mac.home, "dotfiles", "settings.json")
	writeFile(t, real, allowText("Bash(rm:*)", "Bash(there)"))
	if err := errors.Join(os.Remove(p.mac.settingsPath()), os.Symlink(real, p.mac.settingsPath())); err != nil {
		t.Fatal(err)
	}
	writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)"))
	p.pass(t)
	if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("allow = %v", got)
	}
	if info, err := os.Lstat(p.mac.settingsPath()); err != nil || !info.Mode().IsRegular() {
		t.Errorf("settings.json: %v, %v", info, err)
	}
	if data, _ := os.ReadFile(real); string(data) != allowText("Bash(rm:*)", "Bash(there)") {
		t.Errorf("the link's target: %s", data)
	}
	if got := p.mac.s.Warnings(); len(got) > 0 { // nothing was skipped
		t.Errorf("warnings: %+v", got)
	}
}

// A computer whose settings.json is a link into the synced folder: the server writes the link once, and the file that
// takes its place later has only the rules that are in it.
func TestAStoredLinkThatBecomesAFile(t *testing.T) {
	serverRunsHere(t)
	p := newPermPair(t)
	for _, d := range []*device{p.lap, p.mac} { // a file of the synced folder, which both have
		writeFile(t, filepath.Join(d.space, "dotfiles", "settings.json"), allowText("Bash(ls)", "Bash(rm:*)"))
	}
	if err := os.Symlink(filepath.Join(p.lap.space, "dotfiles", "settings.json"), p.lap.settingsPath()); err != nil {
		t.Fatal(err)
	}
	p.pass(t)
	link, err := os.Lstat(p.mac.settingsPath())
	if err != nil || link.Mode()&os.ModeSymlink == 0 || !slices.Contains(p.mac.allowed(t), "Bash(rm:*)") {
		t.Fatalf("the server's settings.json: %v, %v", link, err)
	}
	p.passes(t, 3)
	if again, err := os.Lstat(p.mac.settingsPath()); err != nil || !os.SameFile(link, again) {
		t.Errorf("the link was written again: %v", err)
	}
	if err := os.Remove(p.lap.settingsPath()); err != nil {
		t.Fatal(err)
	}
	writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)"))
	p.passes(t, 1)
	if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("allow = %v", got)
	}
}

// A runner that keeps no base joined other versions in between, and the text that is stored now is the one that the base
// names: what that runner brought is not the machine's own.
func TestTheSameTextAgainAfterAnOlderRunner(t *testing.T) {
	p := newPermPair(t)
	writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)"))
	p.pass(t)
	base, err := os.ReadFile(p.mac.basePath())
	if err != nil {
		t.Fatal(err)
	}
	for _, rules := range [][]string{{"Bash(ls)", "Bash(rm:*)"}, {"Bash(ls)"}} {
		writeFile(t, p.lap.settingsPath(), allowText(rules...))
		p.pass(t)
		writeFile(t, p.mac.settingsPath(), allowText("Bash(ls)", "Bash(rm:*)")) // the union of before
		writeFile(t, p.mac.basePath(), string(base))
	}
	p.mac.restart(t)
	p.passes(t, 1)
	if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("allow = %v", got)
	}
}

// A reply runs without a new prompt while the background pass brings a big setup, group by group: a removal gets in
// between two groups.
func TestARemovalGetsInBetweenTwoGroups(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := uploaded(t, w, map[string]string{"settings.json": allowText("Bash(ls)", "Bash(rm:*)")})
	one := int64(1)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app", func(d *contract.AgentDeps) { d.Overrides.UploadConcurrency = &one })
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	lap.writeConfig(t, skillFiles(3*contract.BlobBatchMaxCount))
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	groups, late := 0, 0
	blobs.onBatch = func(context.Context, int) error { // the pass has given its lock away here, and nothing else runs
		if groups++; groups == 1 {
			writeFile(t, lap.settingsPath(), allowText("Bash(ls)"))
			if err := lap.s.SyncConfig(ctx); err != nil {
				t.Error(err)
			}
			mac.s.OnHead(ns, w.storage.Head(ns))
		} else if groups > 2 && slices.Contains(mac.allowed(t), "Bash(rm:*)") {
			late++ // the first read after the removal brings the settings themselves
		}
		return nil
	}
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if groups < 4 || late > 0 || slices.Contains(mac.allowed(t), "Bash(rm:*)") {
		t.Errorf("%d of %d reads came with the rule still there; allow = %v", late, groups, mac.allowed(t))
	}
}

// A computer that sends a big plugin sends a removal beside it.
func TestARemovalDoesNotWaitForAnUpload(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap, blobs := w.batchDevice(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	writeFile(t, lap.settingsPath(), allowText("Bash(ls)", "Bash(rm:*)"))
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	gate, held, first := make(chan struct{}), make(chan struct{}), blobs.puts+1
	blobs.onPut = func(_ context.Context, n int) error {
		if n == first { // the plugin's
			close(held)
			<-gate
		}
		return nil
	}
	lap.writeConfig(t, map[string]string{"skills/big/data.txt": "a plugin"})
	done := make(chan error, 1)
	go func() { done <- lap.s.SyncConfig(ctx) }()
	<-held
	writeFile(t, lap.settingsPath(), allowText("Bash(ls)"))
	still := func() bool {
		got, _ := w.stored(t, "config/settings.json")
		return strings.Contains(got, "Bash(rm:*)")
	}
	for end := time.Now().Add(20 * time.Second); still() && time.Now().Before(end); time.Sleep(time.Millisecond) {
		w.clock.Advance(debounce)
	}
	if still() {
		t.Error("the removal waits for the upload")
	}
	if _, ok := w.stored(t, "config/skills/big/data.txt"); ok {
		t.Error("the upload did not hang")
	}
	close(gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, ok := w.stored(t, "config/skills/big/data.txt"); !ok {
		t.Error("the plugin was not sent")
	}
}

// Files that cannot be sent hold back no removal, and a removal that cannot be sent is not tried at every pass.
func TestARemovalDoesNotWaitForAnotherFile(t *testing.T) {
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"settings.json": allowText("Bash(ls)", "Bash(rm:*)")})
	w.round(t, mac.device)
	fails, code := "config/CLAUDE.md", contract.CodeInsufficientStorage
	mac.hub.onCommit = func(req contract.CommitRequest) error {
		if slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Path == fails }) {
			return contract.NewError(code, "the router does not take it")
		}
		return nil
	}
	hour := func() {
		t.Helper()
		for range 120 {
			w.clock.Advance(30 * time.Second)
			if err := mac.s.RunOnce(context.Background()); !contract.IsCode(err, code) {
				t.Fatalf("RunOnce = %v, want the failure", err)
			}
		}
	}
	mac.writeConfig(t, map[string]string{"CLAUDE.md": "be brief\n"})
	hour()
	mac.writeConfig(t, map[string]string{"settings.json": allowText("Bash(ls)")})
	w.clock.Advance(debounce)
	_ = mac.s.RunOnce(context.Background())
	if got, _ := w.stored(t, "config/settings.json"); strings.Contains(got, "Bash(rm:*)") {
		t.Errorf("stored: %q", got)
	}
	// Without room nothing else goes up either; after any other refusal the other files do.
	for _, code = range []contract.ErrorCode{contract.CodeInsufficientStorage, contract.CodeInternal} {
		fails = ""
		mac.writeConfig(t, map[string]string{"settings.json": allowText("Bash(ls)", "Bash("+string(code)+")")})
		w.clock.Advance(time.Hour)
		if err := mac.s.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		fails = "config/settings.json"
		mac.writeConfig(t, map[string]string{"settings.json": allowText()})
		w.clock.Advance(time.Hour)
		mac.hub.commits = nil
		hour()
		if n := len(mac.hub.commits); n < 5 || n > 13 {
			t.Errorf("%s: %d commits in an hour in which the settings fail", code, n)
		}
	}
	w.checkStored(t, map[string]string{"CLAUDE.md": "be brief\n"})
}

// "Move" right after the edit, and the computer sleeps from there on: what it sends before it gives the session away has
// the removal in it.
func TestAMoveTakesARemovalAlong(t *testing.T) {
	p := newPermPair(t)
	writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)", "Bash(rm:*)"))
	p.lap.w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	p.lap.leases.Grant(sid, 1)
	p.lap.writeTranscript(t, prompt(t, "u1", p.lap.space, 1, "build it"), reply(t, "a1", "msg_1", p.lap.space, 2, text("building")))
	p.pass(t)
	writeFile(t, p.lap.settingsPath(), allowText("Bash(ls)"))
	res, err := p.lap.s.FlushSession(context.Background(), sid, 1)
	if err != nil || res.AgentSeq != p.lap.w.storage.Head(ns) {
		t.Fatalf("FlushSession = %+v, %v, head %d", res, err, p.lap.w.storage.Head(ns))
	}
	if _, err := p.mac.s.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := p.mac.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("allow = %v", got)
	}
}
