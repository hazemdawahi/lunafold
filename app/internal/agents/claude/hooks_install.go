package claude

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// HookEvents are the Claude Code hook events Lunafold installs (D-24, agents.md §4.1); without sessions of our own
// (config.md §3) those that only tell a page something are not among them.
func HookEvents(backgroundOnly bool) []string {
	all := []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "Stop",
		"StopFailure", "Interrupt", "SessionEnd", "Notification", "MessageDisplay"}
	if backgroundOnly {
		return slices.DeleteFunc(all, forPages)
	}
	return all
}

// forPages reports whether event only tells a page what a terminal asks and shows.
func forPages(event string) bool {
	return event == "PermissionRequest" || event == "Notification" || event == "MessageDisplay"
}

const (
	backupInfix  = ".lunafold-backup-"
	backupsKept  = 3
	backupLayout = "20060102T150405Z"
)

// hookMatcher is the matcher of an event's group; "" for events without matchers.
func hookMatcher(event string) string {
	switch event {
	case "UserPromptSubmit", "Stop", "Interrupt", "MessageDisplay":
		return ""
	case "Notification":
		return "permission_prompt|elicitation_dialog|elicitation_url_dialog|elicitation_response|elicitation_complete"
	}
	return "*"
}

func hookTimeoutS(event string) int {
	switch event {
	case "PermissionRequest":
		return contract.HookPermissionTimeoutS
	case "SessionEnd", "MessageDisplay":
		// Claude Code waits for a MessageDisplay hook before it shows each batch of lines.
		return 1
	}
	return 10
}

// HookInstaller edits the user settings file <cfg>/settings.json without clobbering it (agents.md §4.2).
type HookInstaller struct {
	settingsPath string
	managedPath  string
	clock        contract.Clock
	// self is the running lunafold binary for the doctor check (default os.Executable).
	self func() (string, error)
	// backgroundOnly: no sessions of our own (config.md §3).
	backgroundOnly bool
	mu             sync.Mutex
}

var _ contract.HookInstaller = (*HookInstaller)(nil)

// NewHookInstaller returns an installer for settingsPath; managedPath is the managed settings file
// checked by the doctor ("" skips that check); self returns the current lunafold binary (nil:
// os.Executable).
func NewHookInstaller(settingsPath, managedPath string, clock contract.Clock, self func() (string, error)) *HookInstaller {
	if clock == nil {
		clock = contract.SystemClock
	}
	return &HookInstaller{settingsPath: settingsPath, managedPath: managedPath, clock: clock, self: self}
}

// SettingsPath is the settings file the installer edits.
func (h *HookInstaller) SettingsPath() string { return h.settingsPath }

// Install adds one Lunafold matcher group per event, replacing earlier Lunafold groups.
func (h *HookInstaller) Install(ctx context.Context, executable string) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if !filepath.IsAbs(executable) || !isLunafoldProgram(executable) {
		return contract.Errorf(contract.CodeInvalidRequest,
			"hooks install: %q is not the absolute path of a binary named lunafold", executable)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	root, orig, mode, err := h.load()
	if err != nil {
		return err
	}
	hooks := root.get("hooks")
	if hooks == nil {
		hooks = jobj()
		root.set("hooks", hooks)
	} else if !hooks.isObj() {
		return contract.Errorf(contract.CodeInvalidState, "%s: \"hooks\" is not an object", h.settingsPath)
	}
	keep, events := map[string]bool{}, HookEvents(h.backgroundOnly)
	for _, ev := range events {
		keep[ev] = true
		if v := hooks.get(ev); v != nil && !v.isArr() {
			return contract.Errorf(contract.CodeInvalidState, "%s: \"hooks.%s\" is not an array", h.settingsPath, ev)
		}
	}
	stripLunafold(hooks, keep)
	for _, ev := range events {
		arr := hooks.get(ev)
		if arr == nil {
			arr = jarr()
			hooks.set(ev, arr)
		}
		arr.arr = append(arr.arr, lunafoldGroup(executable, ev))
	}
	return h.write(root, orig, mode)
}

// Uninstall removes only Lunafold's handlers; event arrays left empty are removed.
func (h *HookInstaller) Uninstall(ctx context.Context) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	root, orig, mode, err := h.load()
	if err != nil {
		return err
	}
	hooks := root.get("hooks")
	if orig == nil || !hooks.isObj() || !stripLunafold(hooks, nil) {
		return nil
	}
	if len(hooks.obj) == 0 {
		root.del("hooks")
	}
	return h.write(root, orig, mode)
}

func lunafoldGroup(executable, event string) *jvalue {
	handler := jobj()
	handler.set("type", jstr("command"))
	handler.set("command", jstr(executable))
	handler.set("args", jarr(jstr("hook"), jstr(event)))
	handler.set("timeout", jnum(strconv.Itoa(hookTimeoutS(event))))
	g := jobj()
	if m := hookMatcher(event); m != "" {
		g.set("matcher", jstr(m))
	}
	g.set("hooks", jarr(handler))
	return g
}

// isLunafoldHandler: args[0] == "hook" and the command is the lunafold program.
func isLunafoldHandler(h *jvalue) bool {
	cmd, args := h.get("command"), h.get("args")
	if cmd == nil || cmd.kind != 's' || !isLunafoldProgram(cmd.str) || !args.isArr() || len(args.arr) == 0 {
		return false
	}
	first := args.arr[0]
	return first.kind == 's' && first.str == "hook"
}

// stripLunafold removes Lunafold handlers (and groups left without handlers) from every event;
// arrays it emptied are dropped unless keep names the event. It reports whether anything changed.
func stripLunafold(hooks *jvalue, keep map[string]bool) bool {
	changed := false
	kept := hooks.obj[:0]
	for _, f := range hooks.obj {
		if !f.val.isArr() {
			kept = append(kept, f)
			continue
		}
		removed := false
		groups := f.val.arr[:0]
		for _, g := range f.val.arr {
			hs := g.get("hooks")
			if !hs.isArr() {
				groups = append(groups, g)
				continue
			}
			var handlers []*jvalue
			for _, hd := range hs.arr {
				if isLunafoldHandler(hd) {
					removed = true
					continue
				}
				handlers = append(handlers, hd)
			}
			if len(handlers) == 0 && len(hs.arr) > 0 {
				continue
			}
			hs.arr = handlers
			groups = append(groups, g)
		}
		f.val.arr = groups
		if removed {
			changed = true
			if len(groups) == 0 && !keep[f.key] {
				continue
			}
		}
		kept = append(kept, f)
	}
	hooks.obj = kept
	return changed
}

// load reads the settings file; a missing or blank file is an empty object, invalid JSON is refused.
func (h *HookInstaller) load() (*jvalue, []byte, fs.FileMode, error) {
	data, err := ownfile.Read(h.settingsPath)
	if errors.Is(err, fs.ErrNotExist) {
		return jobj(), nil, 0o600, nil
	}
	if err != nil {
		return nil, nil, 0, contract.Errorf(contract.CodeInternal, "read %s: %v", h.settingsPath, err)
	}
	mode := fs.FileMode(0o600)
	if info, err := os.Stat(h.settingsPath); err == nil {
		mode = info.Mode().Perm()
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return jobj(), data, mode, nil
	}
	root, err := parseJSON(data)
	if err == nil && !root.isObj() {
		err = errors.New("not a JSON object")
	}
	if err != nil {
		return nil, nil, 0, contract.Errorf(contract.CodeInvalidState,
			"%s is not valid JSON (%v); fix it, then run \"lunafold hooks install\"", h.settingsPath, err)
	}
	return root, data, mode, nil
}

func (h *HookInstaller) write(root *jvalue, orig []byte, mode fs.FileMode) error {
	out := root.encode()
	if orig != nil && bytes.Equal(out, orig) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(h.settingsPath), 0o700); err != nil {
		return contract.Errorf(contract.CodeInternal, "create %s: %v", filepath.Dir(h.settingsPath), err)
	}
	if orig != nil {
		if err := h.backup(orig); err != nil {
			return err
		}
	}
	if err := writeFileAtomic(h.settingsPath, out, mode); err != nil {
		return contract.Errorf(contract.CodeInternal, "write %s: %v", h.settingsPath, err)
	}
	return nil
}

// backup keeps settings.json.lunafold-backup-<UTC stamp>, newest backupsKept. A backup made in
// the same second is kept (it holds the older content).
func (h *HookInstaller) backup(orig []byte) error {
	name := h.settingsPath + backupInfix + h.clock.Now().UTC().Format(backupLayout)
	if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		if err := writeFileAtomic(name, orig, 0o600); err != nil {
			return contract.Errorf(contract.CodeInternal, "back up %s: %v", h.settingsPath, err)
		}
	}
	dir, base := filepath.Split(h.settingsPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var backups []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), filepath.Base(base)+backupInfix) && e.Type().IsRegular() {
			backups = append(backups, e.Name())
		}
	}
	sort.Strings(backups)
	for len(backups) > backupsKept {
		_ = os.Remove(filepath.Join(dir, backups[0]))
		backups = backups[1:]
	}
	return nil
}

// Check returns the hook doctor checks of agents.md §4.6.
func (h *HookInstaller) Check(ctx context.Context) ([]contract.DoctorCheck, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	install := "Run \"lunafold hooks install\"."
	var checks []contract.DoctorCheck
	data, err := ownfile.Read(h.settingsPath)
	var root *jvalue
	switch {
	case errors.Is(err, fs.ErrNotExist):
		root = jobj()
		checks = append(checks, check("claude_settings_json", true, "info", h.settingsPath+" does not exist yet", nil))
	case err != nil:
		checks = append(checks, check("claude_settings_json", false, "error", "cannot read "+h.settingsPath+": "+err.Error(), nil))
	default:
		root, err = parseJSON(data)
		if len(bytes.TrimSpace(data)) == 0 {
			root, err = jobj(), nil
		}
		if err == nil && !root.isObj() {
			err = errors.New("not a JSON object")
		}
		if err != nil {
			root = nil
			fix := "Fix the JSON in " + h.settingsPath + ", then run \"lunafold hooks install\"."
			checks = append(checks, check("claude_settings_json", false, "error", h.settingsPath+" is not valid JSON: "+err.Error(), &fix))
		} else {
			checks = append(checks, check("claude_settings_json", true, "info", h.settingsPath+" parses", nil))
		}
	}
	if root != nil {
		checks = append(checks, h.installedCheck(root, install))
		if v := root.get("disableAllHooks"); v != nil && v.kind == 'b' && v.b {
			fix := "Remove \"disableAllHooks\" from " + h.settingsPath + "."
			checks = append(checks, check("claude_hooks_disabled", false, "error",
				"disableAllHooks is set, so Lunafold's terminal hooks do not run", &fix))
		} else {
			checks = append(checks, check("claude_hooks_disabled", true, "info", "hooks are enabled", nil))
		}
	}
	if h.managedPath != "" {
		if data, err := os.ReadFile(h.managedPath); err == nil {
			if m, err := parseJSON(data); err == nil {
				if v := m.get("allowManagedHooksOnly"); v != nil && v.kind == 'b' && v.b {
					fix := "Ask the administrator of this computer to allow user hooks (allowManagedHooksOnly in " + h.managedPath + ")."
					checks = append(checks, check("claude_managed_hooks_only", false, "error",
						"managed settings allow only managed hooks, so Lunafold's terminal hooks do not run", &fix))
				}
			}
		}
	}
	return checks, nil
}

func (h *HookInstaller) installedCheck(root *jvalue, fix string) contract.DoctorCheck {
	self := ""
	selfFn := h.self
	if selfFn == nil {
		selfFn = os.Executable
	}
	if p, err := selfFn(); err == nil {
		self = realpathOr(p)
	}
	hooks := root.get("hooks")
	var missing, elsewhere, old []string
	for _, ev := range HookEvents(h.backgroundOnly) {
		found, here, current := false, false, false
		if arr := hooks.get(ev); arr.isArr() {
			for _, g := range arr.arr {
				matcher := ""
				if m := g.get("matcher"); m != nil {
					matcher = m.str
				}
				if hs := g.get("hooks"); hs.isArr() {
					for _, hd := range hs.arr {
						if isLunafoldHandler(hd) && len(hd.get("args").arr) > 1 && hd.get("args").arr[1].str == ev {
							found = true
							here = here || self == "" || realpathOr(hd.get("command").str) == self
							current = current || matcher == hookMatcher(ev)
						}
					}
				}
			}
		}
		switch {
		case !found:
			missing = append(missing, ev)
		case !here:
			elsewhere = append(elsewhere, ev)
		case !current:
			old = append(old, ev)
		}
	}
	switch {
	case len(missing) > 0:
		return check("claude_hooks_installed", false, "error", "Lunafold hooks missing for "+strings.Join(missing, ", "), &fix)
	case len(elsewhere) > 0:
		return check("claude_hooks_installed", false, "error",
			"Lunafold hooks point at another lunafold binary for "+strings.Join(elsewhere, ", "), &fix)
	case len(old) > 0:
		return check("claude_hooks_installed", false, "error",
			"Lunafold hooks have the matcher of another version for "+strings.Join(old, ", "), &fix)
	}
	return check("claude_hooks_installed", true, "info", "Lunafold hooks are installed", nil)
}

func check(id string, ok bool, severity, msg string, fix *string) contract.DoctorCheck {
	return contract.DoctorCheck{ID: id, OK: ok, Severity: severity, Message: msg, Fix: fix}
}

func realpathOr(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// writeFileAtomic writes a temp file in the same directory, fsyncs it and renames it over path.
func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := ownfile.Replace(tmp, path); err != nil {
		return err
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
