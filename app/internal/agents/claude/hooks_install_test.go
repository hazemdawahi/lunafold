package claude

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

const userSettings = `{
  "model": "opus",
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "/usr/local/bin/guard", "timeout": 5}]}
    ],
    "PostToolUse": [
      {"matcher": "*", "hooks": [{"type": "command", "command": "/opt/old/lunafold", "args": ["hook", "PostToolUse"]}]}
    ],
    "Stop": [
      {"hooks": [
        {"type": "command", "command": "say done"},
        {"type": "command", "command": "/opt/old/lunafold", "args": ["hook", "Stop"]}
      ]}
    ]
  },
  "statusLine": {"type": "command", "command": "status.sh"}
}
`

func lunafoldHandlers(t *testing.T, settings map[string]any) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	hooks, _ := settings["hooks"].(map[string]any)
	for ev, groups := range hooks {
		for _, g := range groups.([]any) {
			gm := g.(map[string]any)
			for _, h := range gm["hooks"].([]any) {
				hm := h.(map[string]any)
				if args, ok := hm["args"].([]any); ok && len(args) > 0 && args[0] == "hook" {
					m, _ := gm["matcher"].(string)
					out[ev] = append(out[ev], hm["command"].(string)+"|"+args[1].(string)+"|"+m)
				}
			}
		}
	}
	return out
}

func TestHookInstallKeepsOtherHooks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeFile(t, path, userSettings)
	clock := fakes.NewClock(testStart)
	self := abs("/Applications/Lunafold.app/Contents/MacOS/lunafold")
	h := NewHookInstaller(path, filepath.Join(dir, "managed.json"), clock, func() (string, error) { return self, nil })
	ctx := context.Background()
	if err := h.Install(ctx, "relative/lunafold"); err == nil {
		t.Fatal("relative executable accepted")
	}
	if err := h.Install(ctx, abs("/usr/bin/other")); err == nil {
		t.Fatal("executable not named lunafold accepted")
	}
	if err := h.Install(ctx, self); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	got := mustJSON(t, raw)
	if got["model"] != "opus" || got["statusLine"] == nil {
		t.Fatalf("other keys lost: %s", raw)
	}
	if strings.Index(string(raw), `"model"`) > strings.Index(string(raw), `"hooks"`) {
		t.Fatal("key order changed")
	}
	ours := lunafoldHandlers(t, got)
	if len(ours) != len(HookEvents(false)) {
		t.Fatalf("installed %v", ours)
	}
	for _, ev := range HookEvents(false) {
		if len(ours[ev]) != 1 || ours[ev][0] != self+"|"+ev+"|"+hookMatcher(ev) {
			t.Fatalf("%s: %v", ev, ours[ev])
		}
	}
	hooks := got["hooks"].(map[string]any)
	if pre := hooks["PreToolUse"].([]any); len(pre) != 2 || pre[0].(map[string]any)["matcher"] != "Bash" {
		t.Fatalf("user PreToolUse group changed: %v", pre)
	}
	stop := hooks["Stop"].([]any)
	if first := stop[0].(map[string]any)["hooks"].([]any); len(first) != 1 || first[0].(map[string]any)["command"] != "say done" {
		t.Fatalf("user Stop handler changed: %v", stop)
	}
	if _, ok := hooks["PostToolUse"]; ok {
		t.Fatal("old Lunafold event array left behind")
	}
	perm := hooks["PermissionRequest"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if perm["timeout"].(float64) != contract.HookPermissionTimeoutS {
		t.Fatalf("permission timeout %v", perm["timeout"])
	}
	end := hooks["SessionEnd"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if end["timeout"].(float64) != 1 {
		t.Fatalf("SessionEnd timeout %v", end["timeout"])
	}
	if _, ok := hooks["UserPromptSubmit"].([]any)[0].(map[string]any)["matcher"]; ok {
		t.Fatal("UserPromptSubmit got a matcher")
	}

	checks, err := h.Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range checks {
		if !c.OK {
			t.Fatalf("check %+v", c)
		}
	}

	// re-install after the binary moved: replaced, not duplicated; backups newest 3
	for i := 0; i < 4; i++ {
		clock.Advance(time.Second)
		if err := h.Install(ctx, abs("/usr/local/bin/lunafold")); err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Second)
		if err := h.Install(ctx, self); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ = os.ReadFile(path)
	ours = lunafoldHandlers(t, mustJSON(t, raw))
	for _, ev := range HookEvents(false) {
		if len(ours[ev]) != 1 || !strings.HasPrefix(ours[ev][0], self+"|") {
			t.Fatalf("%s after re-install: %v", ev, ours[ev])
		}
	}
	backups, _ := filepath.Glob(path + ".lunafold-backup-*")
	if len(backups) != backupsKept {
		t.Fatalf("backups %v", backups)
	}

	// pointing elsewhere is reported
	h2 := NewHookInstaller(path, "", clock, func() (string, error) { return abs("/somewhere/else/lunafold"), nil })
	checks, _ = h2.Check(ctx)
	if c := findCheck(checks, "claude_hooks_installed"); c == nil || c.OK {
		t.Fatalf("moved binary not reported: %+v", checks)
	}

	if err := h.Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	got = mustJSON(t, raw)
	if ours := lunafoldHandlers(t, got); len(ours) != 0 {
		t.Fatalf("left after uninstall: %v", ours)
	}
	hooks = got["hooks"].(map[string]any)
	if len(hooks) != 2 || hooks["PreToolUse"] == nil || hooks["Stop"] == nil {
		t.Fatalf("uninstall touched user hooks: %s", raw)
	}
	// uninstall again: nothing to do, no new backup
	before, _ := filepath.Glob(path + ".lunafold-backup-*")
	clock.Advance(time.Second)
	if err := h.Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	after, _ := filepath.Glob(path + ".lunafold-backup-*")
	if strings.Join(before, ",") != strings.Join(after, ",") {
		t.Fatal("no-op uninstall wrote a backup")
	}
}

// An install from before a matcher changed misses events, so the doctor names it and a new install puts it right
// (agents.md §4.2, D-367). That changes nothing of the setup that goes to the router, beside a hook of the owner's own
// too: Lunafold's hooks never go there.
func TestHookInstallReportsAnOldMatcher(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeFile(t, path, `{"model":"opus","hooks":{"Notification":[{"matcher":"idle_prompt","hooks":[{"type":"command","command":"say hi"}]}]}}`)
	self := abs("/usr/local/bin/lunafold")
	h := NewHookInstaller(path, "", nil, func() (string, error) { return self, nil })
	ctx := context.Background()
	if err := h.Install(ctx, self); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `"`+hookMatcher("Notification")+`"`) {
		t.Fatalf("installed %s", raw)
	}
	old := strings.Replace(string(raw), hookMatcher("Notification"), "permission_prompt", 1)
	writeFile(t, path, old)
	checks, _ := h.Check(ctx)
	if c := findCheck(checks, "claude_hooks_installed"); c == nil || c.OK || c.Fix == nil || !strings.HasSuffix(c.Message, " for Notification") {
		t.Fatalf("old matcher not reported: %+v", checks)
	}
	if err := h.Install(ctx, self); err != nil {
		t.Fatal(err)
	}
	checks, _ = h.Check(ctx)
	if c := findCheck(checks, "claude_hooks_installed"); c == nil || !c.OK {
		t.Fatalf("after a new install: %+v", checks)
	}
	updated, _ := os.ReadFile(path)
	before, _, err := SanitizeSettings([]byte(old))
	if err != nil {
		t.Fatal(err)
	}
	after, _, err := SanitizeSettings(updated)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) || !strings.Contains(string(after), "say hi") || strings.Contains(string(after), "lunafold") {
		t.Fatalf("the setup was\n%s\nand is\n%s", before, after)
	}
}

func findCheck(cs []contract.DoctorCheck, id string) *contract.DoctorCheck {
	for i := range cs {
		if cs[i].ID == id {
			return &cs[i]
		}
	}
	return nil
}

func TestHookInstallRefusesInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	bad := `{"hooks": {` + "\n"
	writeFile(t, path, bad)
	h := NewHookInstaller(path, "", nil, nil)
	ctx := context.Background()
	if err := h.Install(ctx, abs("/usr/local/bin/lunafold")); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("err %v", err)
	}
	if err := h.Uninstall(ctx); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("uninstall err %v", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != bad {
		t.Fatal("invalid settings rewritten")
	}
	checks, _ := h.Check(ctx)
	if c := findCheck(checks, "claude_settings_json"); c == nil || c.OK || c.Severity != "error" || c.Fix == nil {
		t.Fatalf("checks %+v", checks)
	}
	writeFile(t, path, `{"hooks": []}`)
	if err := h.Install(ctx, abs("/usr/local/bin/lunafold")); err == nil {
		t.Fatal("hooks array accepted")
	}
}

func TestHookInstallNewFileAndDoctor(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg", "settings.json")
	managed := filepath.Join(dir, "managed-settings.json")
	h := NewHookInstaller(path, managed, nil, func() (string, error) { return abs("/usr/local/bin/lunafold"), nil })
	ctx := context.Background()
	checks, _ := h.Check(ctx)
	if c := findCheck(checks, "claude_hooks_installed"); c == nil || c.OK {
		t.Fatalf("missing hooks not reported: %+v", checks)
	}
	if err := h.Install(ctx, abs("/usr/local/bin/lunafold")); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("new settings file: %v %v", st, err)
	}
	if b, _ := filepath.Glob(path + ".lunafold-backup-*"); len(b) != 0 {
		t.Fatal("backup of a missing file")
	}
	raw, _ := os.ReadFile(path)
	writeFile(t, path, strings.Replace(string(raw), "{", `{"disableAllHooks": true,`, 1))
	writeFile(t, managed, `{"allowManagedHooksOnly": true}`)
	checks, _ = h.Check(ctx)
	for _, id := range []string{"claude_hooks_disabled", "claude_managed_hooks_only"} {
		if c := findCheck(checks, id); c == nil || c.OK || c.Severity != "error" {
			t.Fatalf("%s not reported: %+v", id, checks)
		}
	}
}
