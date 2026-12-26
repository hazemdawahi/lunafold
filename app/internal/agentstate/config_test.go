package agentstate_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

func TestConfigAndSharedClasses(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	writeFile(t, filepath.Join(lap.cfg, "settings.json"), `{"apiKeyHelper":"/bin/get-key","env":{"ANTHROPIC_API_KEY":"sk-ant-api03-FAKEFAKEFAKE","FOO":"bar"},"permissions":{"allow":["Bash(ls)"]},"statusLine":{"command":"`+inJSON(lap.home)+`/bin/status"}}`)
	writeFile(t, filepath.Join(lap.cfg, "CLAUDE.md"), "be brief\n")
	writeFile(t, filepath.Join(lap.cfg, "agent-memory", "notes.md"), "remember this\n")
	writeFile(t, filepath.Join(lap.cfg, "projects", lap.a.ProjectDirName(lap.space), "memory", "MEMORY.md"), "project memory\n")
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}

	settings, ok := w.stored(t, "config/settings.json")
	if !ok || strings.Contains(settings, "apiKeyHelper") || strings.Contains(settings, "ANTHROPIC_API_KEY") ||
		strings.Contains(settings, "FAKEFAKE") || !strings.Contains(settings, `"@@LF_HOME@@/bin/status"`) {
		t.Fatalf("stored settings = %q", settings)
	}
	var red contract.Redactions
	raw, _ := w.stored(t, "config/redactions.json")
	if err := json.Unmarshal([]byte(raw), &red); err != nil {
		t.Fatal(err)
	}
	var items []string
	for _, it := range red.Items {
		items = append(items, it.File+" "+it.KeyPath+" "+string(it.Reason))
	}
	if !slices.Contains(items, "settings.json /apiKeyHelper dropped_key") ||
		!slices.Contains(items, "settings.json /env/ANTHROPIC_API_KEY credential_var") || strings.Contains(raw, "FAKEFAKE") {
		t.Fatalf("redactions = %v", items)
	}
	for _, p := range []string{"config/CLAUDE.md", "agent-memory/notes.md", "memory/" + spaceID + "/_root/MEMORY.md"} {
		if _, ok := w.stored(t, p); !ok {
			t.Fatalf("%s not uploaded", p)
		}
	}
	head := w.storage.Head(ns)
	if err := lap.s.SyncConfig(ctx); err != nil || w.storage.Head(ns) != head {
		t.Fatalf("unchanged config committed again: %v (head %d→%d)", err, head, w.storage.Head(ns))
	}

	// the machine materializes and merges; it keeps its own permissions: what it was allowed after its first set-up
	if _, err := mac.s.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(mac.cfg, "settings.json"), `{"permissions":{"allow":["Bash(make)"]}}`)
	writeFile(t, filepath.Join(lap.cfg, "settings.json"), `{"model":"opus","permissions":{"allow":["Bash(ls)"]},"statusLine":{"command":"`+inJSON(lap.home)+`/bin/status"}}`)
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := mac.s.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	var ms struct {
		Permissions       struct{ Allow []string } `json:"permissions"`
		StatusLine        struct{ Command string } `json:"statusLine"`
		CleanupPeriodDays int64                    `json:"cleanupPeriodDays"`
	}
	b, err := os.ReadFile(filepath.Join(mac.cfg, "settings.json"))
	if err != nil || json.Unmarshal(b, &ms) != nil {
		t.Fatalf("machine settings: %s, %v", b, err)
	}
	if !slices.Contains(ms.Permissions.Allow, "Bash(ls)") || !slices.Contains(ms.Permissions.Allow, "Bash(make)") ||
		ms.StatusLine.Command != filepath.ToSlash(mac.home)+"/bin/status" || ms.CleanupPeriodDays < contract.HistoryRetentionDays {
		t.Fatalf("machine settings = %+v", ms)
	}
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if read(filepath.Join(mac.cfg, "CLAUDE.md")) != "be brief\n" || read(filepath.Join(mac.cfg, "agent-memory", "notes.md")) != "remember this\n" ||
		read(filepath.Join(mac.cfg, "projects", mac.a.ProjectDirName(mac.space), "memory", "MEMORY.md")) != "project memory\n" {
		t.Fatal("config or shared files not materialized on the machine")
	}

	// both edit the same memory file: the laptop commits first, the machine's edit becomes a conflict copy
	writeFile(t, filepath.Join(mac.cfg, "agent-memory", "notes.md"), "machine edit, longer\n")
	writeFile(t, filepath.Join(lap.cfg, "agent-memory", "notes.md"), "laptop edit\n")
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	copyPath := "agent-memory/notes (conflict from cloud 2026-12-01 100000).md"
	if got, ok := w.stored(t, copyPath); !ok || got != "machine edit, longer\n" {
		t.Fatalf("conflict copy = %q, %v (%v)", got, ok, w.storedUnder(t, "agent-memory/"))
	}
	if e, _ := w.storage.Entry(ns, copyPath); e.ConflictOf == nil || e.ConflictOf.Path != "agent-memory/notes.md" {
		t.Fatalf("conflictOf = %+v", e.ConflictOf)
	}
	if read(filepath.Join(mac.cfg, "agent-memory", "notes.md")) != "laptop edit\n" {
		t.Fatal("remote version not applied after the conflict copy")
	}

	// laptop deletes propagate for config and memory; the machine never uploads config
	later(t)
	if err := os.Remove(filepath.Join(lap.cfg, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(lap.cfg, "agent-memory", "notes.md")); err != nil {
		t.Fatal(err)
	}
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	w.clock.Advance(contract.ConfigDeleteWaitMs * time.Millisecond)
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"config/CLAUDE.md", "agent-memory/notes.md"} {
		if _, ok := w.stored(t, p); ok {
			t.Fatalf("%s not deleted", p)
		}
	}
	writeFile(t, filepath.Join(mac.cfg, "settings.json"), `{"permissions":{"allow":["Bash(rm)"]}}`)
	before, _ := w.stored(t, "config/settings.json")
	if _, err := mac.s.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(mac.cfg, "CLAUDE.md"), filepath.Join(mac.cfg, "agent-memory", "notes.md")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s not removed on the machine: %v", p, err)
		}
	}
	if after, _ := w.stored(t, "config/settings.json"); after != before {
		t.Fatal("the machine uploaded config")
	}
}

// D-355, state.md §14.5: Claude's own login on a device (its file, and its account in ~/.claude.json) goes nowhere, and
// no config pass of a machine touches it: not one that brings the laptop's files, nor one that takes a file away.
func TestConfigSyncLeavesALoginAlone(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	login := func(d *device, whose string) (string, string) {
		p := filepath.Join(d.cfg, ".credentials.json")
		writeFile(t, p, `{"claudeAiOauth":"login-of-the-`+whose+`"}`)
		writeFile(t, filepath.Join(d.home, ".claude.json"), `{"oauthAccount":{"emailAddress":"account-of-the-`+whose+`"}}`)
		return p, `{"claudeAiOauth":"login-of-the-` + whose + `"}`
	}
	login(lap, "laptop")
	p, want := login(mac, "machine")
	before, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(lap.cfg, "CLAUDE.md"), "be brief\n")
	writeFile(t, filepath.Join(lap.cfg, "settings.json"), `{"model":"opus"}`)
	pass := func() {
		t.Helper()
		if err := lap.s.SyncConfig(ctx); err != nil {
			t.Fatal(err)
		}
		if err := mac.s.SyncConfig(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := mac.s.Apply(ctx); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(p)
		if got, rerr := os.ReadFile(p); err != nil || rerr != nil || string(got) != want || !os.SameFile(st, before) || !st.ModTime().Equal(before.ModTime()) || st.Mode() != before.Mode() {
			t.Fatalf("the machine's login: %q %v %v", got, err, rerr)
		}
		if got, err := os.ReadFile(filepath.Join(mac.home, ".claude.json")); err != nil || !strings.Contains(string(got), "account-of-the-machine") {
			t.Fatalf("the machine's account: %s %v", got, err)
		}
		for _, name := range w.storedUnder(t, "") {
			if content, _ := w.stored(t, name); strings.Contains(name, "credentials") || strings.Contains(content, "login-of-the") || strings.Contains(content, "account-of-the") {
				t.Fatalf("%s holds a login: %s", name, content)
			}
		}
	}
	pass()
	if _, err := os.Stat(filepath.Join(mac.cfg, "CLAUDE.md")); err != nil {
		t.Fatalf("the pass brought nothing: %v", err)
	}
	later(t)
	if err := os.Remove(filepath.Join(lap.cfg, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	pass()
	w.clock.Advance(goneWait) // the laptop deletes what has been gone this long (state.md §13.7)
	pass()
	if _, err := os.Stat(filepath.Join(mac.cfg, "CLAUDE.md")); !os.IsNotExist(err) {
		t.Fatalf("the pass took nothing away: %v", err)
	}
}

// olderRules is the adapter of a build from before a key was dropped: files go up as they are.
type olderRules struct{ *claude.Adapter }

func (olderRules) Sanitize(_ string, data []byte) ([]byte, []contract.Redaction, error) {
	return data, nil, nil
}

// state.md §14.1, D-358: what a newer build drops from settings.json leaves the stored copy and the machine's file with
// the laptop's first pass after its update, although nobody touched the file; the next pass commits nothing.
func TestANewBuildCleansTheStoredSettings(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) {
		d.Adapter = olderRules{d.Adapter.(*claude.Adapter)}
	})
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	writeFile(t, filepath.Join(lap.cfg, "settings.json"), `{"model":"opus","env":{"ANTHROPIC_BASE_URL":"https://gateway.example"}}`)
	pass := func() (stored, onMachine string) {
		t.Helper()
		if err := lap.s.SyncConfig(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := mac.s.Apply(ctx); err != nil {
			t.Fatal(err)
		}
		stored, _ = w.stored(t, "config/settings.json")
		data, err := os.ReadFile(filepath.Join(mac.cfg, "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		return stored, string(data)
	}
	if stored, onMachine := pass(); !strings.Contains(stored, "gateway") || !strings.Contains(onMachine, "gateway") {
		t.Fatalf("an older build's copy: %s, on the machine %s", stored, onMachine)
	}
	lap.deps.Adapter = lap.a
	lap.restart(t)
	if stored, onMachine := pass(); strings.Contains(stored+onMachine, "gateway") || !strings.Contains(stored, "opus") || !strings.Contains(onMachine, "opus") {
		t.Fatalf("after the update: %s, on the machine %s", stored, onMachine)
	}
	head := w.storage.Head(ns)
	if pass(); w.storage.Head(ns) != head {
		t.Fatalf("the clean copy was committed again: head %d → %d", head, w.storage.Head(ns))
	}
}

// genAdapter is the Claude adapter with a fixed generated tool manifest.
type genAdapter struct{ *claude.Adapter }

func (genAdapter) Generate(_ context.Context, lp string) ([]byte, bool, error) {
	return []byte(`{"generatedAt":1,"npmGlobals":[]}`), lp == claude.ManifestPath, nil
}

func TestGeneratedConfigFilesAreUploaded(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	s, err := agentstate.NewSync(contract.AgentDeps{Storage: w.storage.As(laptopID, "MacBook"), Clock: w.clock,
		Leases: lap.leases, Events: w.events, Tokenizer: lap.tok, Adapter: genAdapter{lap.a}, Role: contract.DeviceLaptop,
		StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if got, ok := w.stored(t, claude.ManifestPath); !ok || got != `{"generatedAt":1,"npmGlobals":[]}` {
		t.Fatalf("manifest = %q, %v", got, ok)
	}
	head := w.storage.Head(ns)
	if err := s.SyncConfig(ctx); err != nil || w.storage.Head(ns) != head {
		t.Fatalf("unchanged manifest committed again: %v", err)
	}
}

// saysAdapter is the Claude adapter of a computer that says this list, and nothing of the fields in unsaid.
type saysAdapter struct {
	*claude.Adapter
	list   string
	unsaid []string
}

func (a saysAdapter) Generate(_ context.Context, lp string) ([]byte, bool, error) {
	return []byte(a.list), lp == claude.ManifestPath, nil
}

func (a saysAdapter) Unsaid(string) []string { return a.unsaid }

// What a computer cannot say stays as another one stored it: one without npm takes no tool away from a server that is added
// later, and one without a name in git not the author of its commits.
func TestAComputerKeepsWhatItCannotSay(t *testing.T) {
	t.Parallel()
	w := newWorld()
	var all []*device
	for i, c := range []struct {
		list   string
		unsaid []string
		stored string
	}{
		{list: `{"generatedAt":1,"node":{"version":"0.0.0"},"npmGlobals":[]}`, unsaid: []string{"npmGlobals", "node", "git"},
			stored: `{"generatedAt":1,"node":{"version":"0.0.0"},"npmGlobals":[]}`},
		{list: `{"generatedAt":2,"node":{"version":"22.19.0"},"npmGlobals":[{"name":"typescript"}]}`, unsaid: []string{"git"},
			stored: `{"generatedAt":2,"node":{"version":"22.19.0"},"npmGlobals":[{"name":"typescript"}]}`},
		{list: `{"generatedAt":3,"git":{"name":"Ada & Co"},"node":{"version":"0.0.0"},"npmGlobals":[]}`, unsaid: []string{"npmGlobals", "node"},
			stored: `{"generatedAt":3,"git":{"name":"Ada & Co"},"node":{"version":"22.19.0"},"npmGlobals":[{"name":"typescript"}]}`},
		{list: `{"generatedAt":4,"node":{"version":"24.1.0"},"npmGlobals":[]}`, unsaid: []string{"git"},
			stored: `{"generatedAt":4,"git":{"name":"Ada & Co"},"node":{"version":"24.1.0"},"npmGlobals":[]}`},
	} {
		d := w.device(t, contract.DeviceLaptop, fmt.Sprintf("dev_%026d", i+1), fmt.Sprintf("Computer %d", i+1), "dev/app",
			func(d *contract.AgentDeps) { d.Adapter = saysAdapter{d.Adapter.(*claude.Adapter), c.list, c.unsaid} })
		all = append(all, d)
		w.round(t, all...)
		if got, _ := w.stored(t, claude.ManifestPath); got != c.stored {
			t.Fatalf("after computer %d: %s, want %s", i+1, got, c.stored)
		}
	}
	w.quiet(t, all...)
}

func TestConfigFailsClosedOnUnparsableSettings(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	writeFile(t, filepath.Join(lap.cfg, "settings.json"), `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-FAKE"`)
	err := lap.s.SyncConfig(context.Background())
	if err == nil {
		t.Fatal("unparsable settings.json was accepted")
	}
	if _, ok := w.stored(t, "config/settings.json"); ok {
		t.Fatal("unsanitized settings.json uploaded")
	}
	if st := lap.s.Status(); st[0].LastError == nil {
		t.Fatal("error not reported in status")
	}
}

// later returns when the clock of the disk has moved on since the last pass. That clock goes in steps, of up to 10 ms on Linux, and a
// file that is gone while its folder has no later time was lost by the disk (state.md §9). Nobody deletes a file so soon after a pass.
func later(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	d, err := lfsync.OpenConfinedDir(dir, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	at := func() int64 {
		if err := os.Chtimes(dir, time.Now(), time.Now()); err != nil {
			t.Fatal(err)
		}
		info, err := d.Lstat("")
		if err != nil {
			t.Fatal(err)
		}
		return lfsync.Ctime(info)
	}
	for was := at(); at() == was; {
	}
}
