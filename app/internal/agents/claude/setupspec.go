package claude

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/agents/toolentry"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/setupmerge"
)

// What Claude's setup is made of when it goes from computer to computer (contracts/state.md §13.7, D-870, D-871,
// D-874): the rules that the agent state sync merges by (agentstate.SetupMerger).

var _ agentstate.SetupMerger = (*Adapter)(nil)

const (
	setupSettings     = "config/settings.json"
	setupClaudeJSON   = "config/claude.json"
	setupMemory       = "config/CLAUDE.md"
	setupPlugins      = "config/plugins/installed_plugins.json"
	setupMarketplaces = "config/plugins/known_marketplaces.json"
	setupPluginCache  = "config/plugins/cache/"
	setupClones       = "config/plugins/marketplaces/"
)

// SetupRule says how one file of the config class goes from computer to computer.
type SetupRule struct {
	// Merge is how the file merges; nil: the whole file is one value, known by its content id.
	Merge *setupmerge.Spec
	// Plugin: a whole file that Claude's plugin manager wrote. Its delete does not travel, and of two changes the stored
	// one stays without a clash.
	Plugin bool
}

// SetupRuleFor is the rule of the config path lp. spaces are the ids of this computer's spaces: a project outside them
// is none of this computer's. The Spec wants tokenized files (state.md §15).
func SetupRuleFor(lp string, spaces []string) SetupRule {
	return setupRule(lp, newSetupFile(lp, spaces))
}

// setupRule is SetupRuleFor with f for the file, nil when it is none of the JSON files.
func setupRule(lp string, f *setupFile) SetupRule {
	if lp == setupMemory {
		return SetupRule{Merge: &setupmerge.Spec{Text: true}}
	}
	if f != nil {
		return SetupRule{Merge: &setupmerge.Spec{Sets: f.sets, Units: f.units, Routine: f.routine, Keeps: f.keeps,
			Own: func(p []string, v any) bool { return f.stays(p, v) != nil }, Secret: f.secret}}
	}
	return SetupRule{Plugin: strings.HasPrefix(lp, setupPluginCache) || strings.HasPrefix(lp, setupClones)}
}

// SetupMerge implements agentstate.SetupMerger.
func (a *Adapter) SetupMerge(lp string, spaces []contract.LocalSpace, own func(string) bool) *setupmerge.Spec {
	return setupRule(lp, a.ownSetupFile(lp, spaces, own)).Merge
}

// SetupPlugin implements agentstate.SetupMerger.
func (a *Adapter) SetupPlugin(lp string) bool { return SetupRuleFor(lp, nil).Plugin }

// SetupProfile implements agentstate.SetupMerger.
func (a *Adapter) SetupProfile(lp string, p contract.PathProfile) contract.PathProfile {
	return SetupProfile(lp, p)
}

// SetupHere implements agentstate.SetupMerger.
func (a *Adapter) SetupHere(lp, dp string) (stays, sent bool) {
	st := a.SetupFileStays(lp, dp)
	return st != nil, st != nil && st.Sent
}

// SetupWriter implements agentstate.SetupMerger: Claude Code writes its counters into ~/.claude.json all the time.
func (a *Adapter) SetupWriter(lp string) bool { return lp == setupClaudeJSON }

// rereadsSince is the first Claude Code that reads ~/.claude.json again before it writes it. One from before it puts back
// what it read at its start (docs/research/claude-state.md §1.3).
const rereadsSince = "2.1.259"

// ToolFile is the settings file that has the MCP servers of all projects, where Lunafold's tools go too (config.md §7).
func (a *Adapter) ToolFile() string { return a.globalConfig }

// ToolFileHeld is SetupHeld of that file.
func (a *Adapter) ToolFileHeld() bool { return a.SetupHeld(setupClaudeJSON) }

// SetupHeld implements agentstate.SetupMerger.
func (a *Adapter) SetupHeld(lp string) bool {
	return lp == setupClaudeJSON && slices.ContainsFunc(a.LiveSessions(), func(l LiveSession) bool {
		return l.Version != "" && CompareVersions(l.Version, rereadsSince) < 0
	})
}

// CleanSetup implements agentstate.SetupMerger. The Spec keeps every key on its computer already: for this computer's own
// form it is the second look, and in a stored one an older version may have left something. What the hub has of a kept folder
// stays in it.
func (a *Adapter) CleanSetup(lp string, form []byte, spaces []string) ([]byte, error) {
	if len(bytes.TrimSpace(form)) == 0 || newSetupFile(lp, nil) == nil {
		return form, nil
	}
	var clean []byte
	var err error
	if lp == setupClaudeJSON {
		roots := make([]string, len(spaces))
		for i, id := range spaces {
			roots[i] = contract.PathTokenSpace(id)
		}
		// a project outside this computer's spaces is another one's, and none of this look
		if root := parseObject(form); root != nil {
			for _, f := range root.get("projects").fields() {
				if !insideAny(f.key, roots) {
					roots = append(roots, f.key)
				}
			}
		}
		clean, _, err = SanitizeClaudeJSON(form, roots)
	} else if lp == setupSettings {
		clean, _, err = SanitizeSettings(form)
	} else {
		clean, err = sanitizePlugins(lp, form, nil)
	}
	if err != nil {
		return nil, err
	}
	was, err := parseJSON(form)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "%s: %v", lp, err)
	}
	now, err := parseJSON(clean)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "%s: %v", lp, err)
	}
	if reflect.DeepEqual(filled(plainJSON(was)), filled(plainJSON(now))) {
		return form, nil
	}
	return clean, nil
}

// filled is v without the objects and lists that hold nothing.
func filled(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, el := range v {
			if el = filled(el); el != nil {
				out[k] = el
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		if len(v) == 0 {
			return nil
		}
	}
	return v
}

// SetupProfile is the profile that the config path lp is tokenized and detokenized with. In ~/.claude.json each folder
// counts by its real path alone, since that is what Claude sees and calls a project (state.md §15.3). With a link's own
// path beside it one project could be there twice, and an entry would be written under a name that Claude does not read.
func SetupProfile(lp string, p contract.PathProfile) contract.PathProfile {
	if lp != setupClaudeJSON {
		return p
	}
	realPath := func(dir string) string {
		if r, err := filepath.EvalSymlinks(dir); err == nil && dir != "" {
			return r
		}
		return dir
	}
	p.Home, p.ClaudeConfigDir, p.Spaces = realPath(p.Home), realPath(p.ClaudeConfigDir), maps.Clone(p.Spaces)
	for id, dir := range p.Spaces {
		p.Spaces[id] = realPath(dir)
	}
	return p
}

// Stay is a value or a file of the setup that stays on this computer.
type Stay struct {
	Path string // JSON pointer in the file; "" for the whole file
	// System is the GOOS on which the value would work too ("darwin", "linux", "windows"); "" for none: a key, Lunafold's
	// own hook, a project of this computer. Claude in WSL2 counts as "windows" here.
	System string
	// Line says what stays and why in one short line, without a value: "MCP server figma stays on this computer: it runs
	// a program in /Applications."
	Line string
	// Sent: the file goes to the other computers all the same; only nothing is written over it here.
	Sent bool
}

// SetupStays lists what of the tokenized file at lp stays here, in the file's order. What nobody needs to hear is left
// out: Lunafold's own hooks, and what §14.2 never lets through.
func SetupStays(lp string, file []byte, spaces []string) ([]Stay, error) {
	f := newSetupFile(lp, spaces)
	var out []Stay
	err := f.eachStay(file, func(p []string, ptr string, v any, c *cause) {
		if c.why != "" {
			out = append(out, Stay{Path: ptr, System: c.system, Line: f.subject(p, v) + " stays on this computer: " + c.why + "."})
		}
	})
	return out, err
}

// SetupKeys implements agentstate.SetupMerger.
func (a *Adapter) SetupKeys(lp string, file []byte, spaces []contract.LocalSpace, own func(string) bool) ([]byte, []contract.Redaction, error) {
	if lp != setupSettings && lp != setupClaudeJSON {
		return file, nil, nil
	}
	f := a.ownSetupFile(lp, spaces, own)
	r := &redactor{file: path.Base(lp)}
	found := false
	err := f.eachStay(file, func(p []string, ptr string, _ any, c *cause) {
		found = found || c.key
		if last := p[len(p)-1]; c.key && !hasKey(last) && !f.owns(last) { // a name that is a key is told to nobody
			r.add(ptr, contract.RedactionSecretValue)
		}
	})
	if err != nil || !found {
		return file, nil, err
	}
	rest, err := setupmerge.Shared(file, setupmerge.Base{}, setupmerge.Spec{Sets: f.sets, Units: f.units, Own: f.secret})
	if err != nil {
		return nil, nil, contract.Errorf(contract.CodeInvalidRequest, "%s: %v", lp, err)
	}
	return rest, r.items, nil
}

// SetupNamed implements agentstate.SetupMerger.
func (a *Adapter) SetupNamed(r contract.Redaction) string {
	p := strings.Split(strings.TrimPrefix(r.KeyPath, "/"), "/")
	for i := range p {
		p[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(p[i])
	}
	if p[0] == "" || r.Reason == contract.RedactionLunafoldHook {
		return ""
	}
	f := &setupFile{lp: "config/" + r.File}
	if i := slices.Index(p, "mcpServers"); f.lp == setupClaudeJSON && i >= 0 && len(p) > i+2 {
		return "The key of " + f.subject(p[:i+2], nil)
	}
	if p[0] == "hooks" && len(p) > 3 {
		p = p[:3]
	}
	if _, err := strconv.Atoi(p[len(p)-1]); err == nil {
		p[len(p)-1] = "*" // an entry of a list has a place, and no name
	}
	return f.subject(p, nil)
}

// eachStay calls each for every place of the tokenized file that stays here, in the file's order.
func (f *setupFile) eachStay(file []byte, each func(p []string, ptr string, v any, c *cause)) error {
	if f == nil || len(bytes.TrimSpace(file)) == 0 {
		return nil
	}
	root, err := parseJSON(file)
	if err != nil || !root.isObj() {
		return contract.Errorf(contract.CodeInvalidRequest, "%s is not a JSON object", f.lp)
	}
	add := func(p []string, ptr string, v any) (stays bool) {
		c := f.stays(p, v)
		if c != nil {
			each(p, ptr, v, c)
		}
		return c != nil
	}
	var walk func(p []string, ptr string, o *jvalue, v map[string]any)
	walk = func(p []string, ptr string, o *jvalue, v map[string]any) {
		for _, fd := range o.obj {
			p, ptr, val := append(slices.Clone(p), fd.key), pointer(ptr, fd.key), v[fd.key]
			if add(p, ptr, val) {
				continue
			}
			switch val := val.(type) {
			case map[string]any:
				walk(p, ptr, fd.val, val)
			case []any:
				if matchesAny(f.sets, p) {
					for i, el := range val {
						add(append(slices.Clone(p), "*"), pointer(ptr, strconv.Itoa(i)), el)
					}
				}
			}
		}
	}
	walk(nil, "", root, plainJSON(root).(map[string]any))
	return nil
}

// SetupFileStays reports why nothing is written over the file at lp on this computer, or nil. dp is its path here. A
// linked file or tree is this computer's own and is not sent either, and so is a plugin of a kept folder. A marketplace
// folder with a .git of its own is a clone that Claude keeps up to date: its files are sent (Sent).
func (a *Adapter) SetupFileStays(lp, dp string) *Stay {
	rel, ok := strings.CutPrefix(lp, "config/")
	if !ok {
		return nil
	}
	if a.keptPluginFile(lp) {
		return &Stay{}
	}
	if lp == setupMemory || newSetupFile(lp, nil) != nil {
		if isLink(dp) {
			return &Stay{Line: filepath.Base(dp) + " stays on this computer: it is a link to another file."}
		}
	}
	// the folders above it, up to the top of its tree
	segs := strings.Split(rel, "/")
	var clone *Stay
	for i := len(segs) - 1; i > 0; i-- {
		dp = filepath.Dir(dp)
		if isLink(dp) {
			return &Stay{Line: "Folder " + shownName(segs[i-1]) + " stays on this computer: it is a link to another folder."}
		}
		if i == 3 && strings.HasPrefix(lp, setupClones) {
			if _, err := os.Lstat(filepath.Join(dp, ".git")); err == nil {
				clone = &Stay{Sent: true, Line: "Marketplace " + shownName(segs[2]) + " stays as it is on this computer: Claude updates it with git."}
			}
		}
	}
	return clone
}

func isLink(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.Mode()&fs.ModeSymlink != 0
}

// setupFile is one JSON file of the setup: its parts, and what of it stays here.
type setupFile struct {
	lp     string
	spaces []string // the tokens of this computer's spaces
	sets   map[string]func(any) string
	units  map[string]func(mine, theirs any) bool
	own    func(string) bool // a text has a value of this computer's .env files in it; nil: none is known
	// kept: the project, the plugin or the marketplace of this key is kept on one computer; nil: none is.
	kept func(key string) bool
}

// ownSetupFile is newSetupFile with what only this computer knows: the values of its .env files, and its kept folders.
func (a *Adapter) ownSetupFile(lp string, spaces []contract.LocalSpace, own func(string) bool) *setupFile {
	ids, looks := make([]string, len(spaces)), map[string]func(string, bool) contract.KeepState{}
	for i, sp := range spaces {
		ids[i] = sp.SpaceID
		looks[contract.PathTokenSpace(sp.SpaceID)] = sp.Look()
	}
	f := newSetupFile(lp, ids)
	if f != nil {
		f.own, f.kept = own, func(key string) bool {
			tok, rel, _ := strings.Cut(key, "/")
			look := looks[tok]
			return look != nil && look(rel, true) != contract.KeepNone
		}
	}
	if f != nil && lp != setupClaudeJSON {
		f.kept, _ = a.keptPlugins(spaces)
	}
	return f
}

func (f *setupFile) owns(s string) bool { return f.own != nil && f.own(s) }

func newSetupFile(lp string, spaces []string) *setupFile {
	f := &setupFile{lp: lp}
	for _, id := range spaces {
		f.spaces = append(f.spaces, contract.PathTokenSpace(id))
	}
	switch lp {
	case setupSettings:
		f.sets = map[string]func(any) string{"/hooks/*": hookGroupName,
			"/permissions/allow": nil, "/permissions/ask": nil, "/permissions/deny": nil, "/permissions/additionalDirectories": nil,
			"/enabledMcpjsonServers": nil, "/disabledMcpjsonServers": nil}
		f.units = map[string]func(any, any) bool{"/statusLine": nil,
			"/" + cleanupKey: func(_, _ any) bool { return false }} // the stored number, without a clash (keeps)
	case setupClaudeJSON:
		f.sets = map[string]func(any) string{"/projects/*/allowedTools": nil, "/projects/*/enabledMcpjsonServers": nil,
			"/projects/*/disabledMcpjsonServers": nil, "/projects/*/mcpContextUris": nil}
		f.units = map[string]func(any, any) bool{"/mcpServers/*": nil, "/projects/*/mcpServers/*": nil}
	case setupPlugins:
		f.units = map[string]func(any, any) bool{"/plugins/*": updatedLater}
	case setupMarketplaces:
		f.units = map[string]func(any, any) bool{"/*": updatedLater}
	default:
		return nil
	}
	return f
}

// hookGroupName names a hook group by its matcher; its event is the list's key. Lunafold's own groups have no name, so
// they hide none of the owner's.
func hookGroupName(g any) string {
	m, ok := g.(map[string]any)
	if !ok || runsLunafold(g) {
		return ""
	}
	if s, _ := m["matcher"].(string); s != "" {
		return s
	}
	return "*" // no matcher and an empty one mean every tool too
}

// runsLunafold is groupRunsLunafold for a plain value.
func runsLunafold(g any) bool {
	m, _ := g.(map[string]any)
	hs, _ := m["hooks"].([]any)
	return slices.ContainsFunc(hs, func(h any) bool {
		m, _ := h.(map[string]any)
		c, _ := m["command"].(string)
		return commandIsLunafold(c)
	})
}

// updatedLater reports whether mine was updated after theirs, by the latest lastUpdated in each.
func updatedLater(mine, theirs any) bool { return lastUpdated(mine).After(lastUpdated(theirs)) }

func lastUpdated(v any) time.Time {
	var last time.Time
	switch v := v.(type) {
	case []any: // a plugin has one entry for each scope
		for _, el := range v {
			if t := lastUpdated(el); t.After(last) {
				last = t
			}
		}
	case map[string]any:
		s, _ := v["lastUpdated"].(string)
		last, _ = time.Parse(time.RFC3339Nano, s) // the zero time when it is none
	}
	return last
}

// cause is why a value stays here. why is empty when nobody needs to hear it.
type cause struct {
	why    string
	system string
	key    bool // a key or a password: named before any other cause
}

var (
	silent   = &cause{}
	keyInIt  = cause{why: "it has a key or a password in it", key: true}
	ownValue = cause{why: "it has a value of a .env file in it", key: true}
	itsAKey  = &cause{why: "it looks like a key or a part of a sign-in", key: true}
	getsKeys = &cause{why: "it gets a key", key: true}
	forOne   = &cause{why: "it is meant for this computer only"}
)

// yesKeys are what a person said about a project. Claude writes a false there before it asks, so a false says nothing.
var yesKeys = []string{"hasTrustDialogAccepted", "hasClaudeMdExternalIncludesApproved", "hasClaudeMdExternalIncludesWarningShown"}

// routine: Claude writes a value at p into every new file (setupmerge.Spec.Routine).
func (f *setupFile) routine(p []string) bool {
	switch f.lp {
	case setupSettings:
		return len(p) == 1 && p[0] == "$schema"
	case setupPlugins:
		return len(p) == 1 && p[0] == "version"
	}
	return f.lp == setupClaudeJSON && len(p) == 3 && slices.Contains(yesKeys, p[2])
}

// keeps: with a smaller number of days than the file's, from another computer or from a deleted key, Claude would delete
// conversations here (setupmerge.Spec.Keeps).
func (f *setupFile) keeps(p []string, file, merged any) bool {
	return f.lp == setupSettings && len(p) == 1 && p[0] == cleanupKey && cleanupDays(merged) < cleanupDays(file)
}

// cleanupDays is after how many days Claude Code deletes conversations with v in its settings.
func cleanupDays(v any) float64 {
	n, _ := v.(json.Number)
	if days, err := n.Float64(); err == nil && days >= 1 {
		return days
	}
	return defaultKeepDays
}

// stays is why the value v at p stays here, or nil. It is asked from the top down. An object that is no whole unit
// stays only for its key; its parts are asked for themselves.
func (f *setupFile) stays(p []string, v any) *cause {
	if len(p) == 0 {
		return nil
	}
	obj, isObj := v.(map[string]any)
	last := p[len(p)-1]
	if f.lp == setupClaudeJSON {
		// what §14.2 lets through
		switch {
		case len(p) == 1 && (last != "mcpServers" && last != "projects" || !isObj),
			len(p) == 2 && p[0] == "projects" && (!isObj || !f.inSpace(last) || f.kept != nil && f.kept(last)),
			len(p) == 3 && p[0] == "projects" && !slices.Contains(projectKeys, last),
			v == false && f.routine(p):
			return silent
		}
	}
	if f.kept != nil && f.namesPlugin(p) && f.kept(last) {
		return silent
	}
	if f.lp == setupSettings && len(p) == 1 && slices.Contains(droppedSettingsKeys, last) {
		return getsKeys
	}
	if f.isEntry(p) {
		s, _ := v.(string)
		switch {
		case agentstate.IsCredentialVar(last), agentstate.IsSecretName(last), hasKey(last), keyByName(last, s, 1), isRandom(s):
			return itsAKey
		case f.lp == setupSettings && slices.Contains(droppedSettingsEnv, strings.ToUpper(last)):
			return forOne
		}
		var c causes
		if f.owns(last) {
			c = append(c, ownValue)
		}
		if commandVar.MatchString(last) {
			c.programs(f, s)
		}
		c.scan(f, "", v)
		return c.first()
	}
	var c causes
	c.text(f, last)
	switch {
	case last == "*" && matchesAny(f.sets, p[:len(p)-1]):
		if runsLunafold(v) {
			return silent
		}
		if s, ok := v.(string); ok {
			c = nil
			c.rule(f, s)
			return c.first()
		}
		c.scan(f, "", v)
	case !isObj:
		if _, isArr := v.([]any); !isArr || !matchesAny(f.sets, p) {
			c.scan(f, last, v)
		}
	case f.isServer(p):
		if command, _ := obj["command"].(string); toolentry.IsLunafold(command) {
			return silent
		}
		// its env and headers are asked entry by entry
		rest := maps.Clone(obj)
		for _, k := range []string{"env", "headers"} {
			if _, ok := rest[k].(map[string]any); ok {
				delete(rest, k)
			}
		}
		c.scan(f, "", rest)
	case f.isWhole(p, obj):
		c.scan(f, "", v)
	}
	return c.first()
}

// namesPlugin: the key at p is the name of a plugin or of a marketplace.
func (f *setupFile) namesPlugin(p []string) bool {
	switch f.lp {
	case setupMarketplaces:
		return len(p) == 1
	case setupPlugins:
		return len(p) == 2 && p[0] == "plugins"
	}
	return f.lp == setupSettings && len(p) == 2 && slices.Contains(settingsPlugins, p[0])
}

// secret: v stays here for a key or for a value of a .env file (setupmerge.Spec.Secret).
func (f *setupFile) secret(p []string, v any) bool {
	c := f.stays(p, v)
	return c != nil && c.key
}

// inSpace: the key of a project in one of this computer's spaces.
func (f *setupFile) inSpace(key string) bool {
	return slices.ContainsFunc(f.spaces, func(tok string) bool {
		rest, ok := strings.CutPrefix(key, tok)
		return ok && (rest == "" || rest[0] == '/')
	})
}

// isServer: p is an MCP server.
func (f *setupFile) isServer(p []string) bool {
	return f.lp == setupClaudeJSON && matchesAny(f.units, p)
}

// isEntry: p is one entry of the settings' env, or of an MCP server's env or headers.
func (f *setupFile) isEntry(p []string) bool {
	if f.lp == setupSettings {
		return len(p) == 2 && p[0] == "env"
	}
	n := len(p)
	return n > 2 && (p[n-2] == "env" || p[n-2] == "headers") && f.isServer(p[:n-2])
}

// isWhole: an object that would be broken without one of its parts: a unit, what starts a command, a marketplace.
func (f *setupFile) isWhole(p []string, obj map[string]any) bool {
	if _, ok := obj["command"].(string); ok {
		return true
	}
	return matchesAny(f.units, p) || len(p) == 2 && p[0] == "extraKnownMarketplaces"
}

// matchesAny: one of the patterns (setupmerge.Spec) matches p.
func matchesAny[T any](patterns map[string]T, p []string) bool {
	for pat := range patterns {
		if slices.EqualFunc(strings.Split(pat[1:], "/"), p, func(a, b string) bool { return a == "*" || a == b }) {
			return true
		}
	}
	return false
}

// causes collects why a unit stays here.
type causes []cause

func (cs causes) first() *cause {
	if len(cs) == 0 {
		return nil
	}
	c := cs[0]
	if i := slices.IndexFunc(cs, func(c cause) bool { return c.key }); i >= 0 {
		c = cs[i]
	}
	for _, other := range cs {
		if other.system != c.system {
			c.system = ""
		}
	}
	return &c
}

// scan looks at every string of v, which stands at key.
func (cs *causes) scan(f *setupFile, key string, v any) {
	switch v := v.(type) {
	case map[string]any:
		if cmd, ok := v["command"].(string); ok {
			if v["shell"] == "powershell" { // the shell of a hook
				*cs = append(*cs, cause{why: "it runs in PowerShell", system: "windows"})
			}
			if args := stringsOf(v["args"]); len(args) > 0 {
				words := append([]string{cmd}, args...)
				cs.run(f, words)
				cs.key(f, strings.Join(words, " "), 1)
			} else {
				cs.programs(f, cmd)
			}
		}
		for _, k := range slices.Sorted(maps.Keys(v)) {
			cs.text(f, k)
			if s, ok := v[k].(string); ok && (key == "env" || key == "headers") && (agentstate.IsSecretName(k) && !strings.Contains(s, "$") || isRandom(s)) {
				*cs = append(*cs, keyInIt)
			}
			cs.scan(f, k, v[k])
		}
	case []any:
		for _, el := range v {
			cs.scan(f, "", el)
		}
		words := stringsOf(v)
		cs.key(f, strings.Join(words, " "), 1) // a flag, and its key in the next argument
		if slices.ContainsFunc(words, isRandom) {
			*cs = append(*cs, keyInIt)
		}
	case string:
		if keyByName(key, v, 1) {
			*cs = append(*cs, keyInIt)
		}
		switch key {
		case "prompt": // words for the model: what looks like a path there is none, nor is a short word after "password:" one
			cs.key(f, v, 8)
		case "if":
			cs.rule(f, v)
		default:
			cs.text(f, v)
		}
	}
}

func stringsOf(v any) []string {
	arr, _ := v.([]any)
	var out []string
	for _, el := range arr {
		if s, ok := el.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// text finds a key and a path of this computer in s.
func (cs *causes) text(f *setupFile, s string) {
	cs.key(f, s, 1)
	cs.paths(f, s, false, "it uses a path in ")
}

func (cs *causes) key(f *setupFile, s string, least int) {
	if f.owns(s) {
		*cs = append(*cs, ownValue)
	}
	if holdsKey(s, least) {
		*cs = append(*cs, keyInIt)
	}
}

var ruleForm = regexp.MustCompile(`(?s)^([A-Za-z_]+)\((.*)\)$`)

// rule is text for an element of a set. In a permission rule of a file tool one slash starts a path in the project, and
// two start an absolute one.
func (cs *causes) rule(f *setupFile, s string) {
	m := ruleForm.FindStringSubmatch(s)
	if m == nil {
		cs.text(f, s)
		return
	}
	if m[1] == "Bash" || m[1] == "PowerShell" {
		cs.programs(f, strings.TrimRight(m[2], ":* "))
		cs.text(f, s)
		return
	}
	cs.key(f, s, 1)
	cs.paths(f, s, true, "it uses a path in ")
}

// Keys that have no form of their own: what stands beside them gives them away.
var (
	// sureName ends in a word that says key or password. maybeName ends in one that also says other things, so there the
	// value has to look like a key too. PWD alone is a folder.
	sureName  = regexp.MustCompile(`(?i:(?:token|secret|passw(?:or)?d|passphrase|credentials?|cookie|authorization|(?:api|access|private)[_-]?key)$|[_-](?:pass|pwd)$)|[a-z0-9](?:Pass|Pwd)$`)
	maybeName = regexp.MustCompile(`(?i:(?:key|auth|pass|pat|sig|signature)$)`)
	keyLike   = regexp.MustCompile(`^[A-Za-z0-9_+=~-]{8,}$`)
	// named is the start of NAME=value, "name": "value" and Name: Bearer value, flagged that of --name value.
	named     = regexp.MustCompile(`([A-Za-z][A-Za-z0-9_.-]*)[\\"']*\s*[=:]\s*[\\"']*(?:(?i:bearer|basic|token)\s+)?`)
	flagged   = regexp.MustCompile(`(?:^|\s)--?([A-Za-z][A-Za-z0-9_-]*)[\\"']*\s+[\\"']*(?:(?i:bearer|basic|token)\s+)?`)
	valueForm = regexp.MustCompile(`^[^\s\\"'&;,|)]*`)
	// programKey is a password whose option says so to one program only.
	programKey = regexp.MustCompile(`\bcurl\b[^\n;|]*?\s(?:-u\s*|-U\s*|--(?:proxy-)?user[\s=]+)["']?[^\s:"'$]+:[^\s"'$*]` +
		`|\bsshpass\s+-p\s*["']?[^\s"'$*]|\b(?:mysql(?:dump|admin)?|mariadb)\b[^\n;|]*?\s-p["']?[^\s"'$*]`)
	// keyAddress is an address that is a key itself, or that has a password without a user.
	keyAddress = regexp.MustCompile(`(?i)://(?::[^/\s@"'<>$]+@|hooks\.slack\.com/(?:services|workflows|triggers)/[a-z0-9]|(?:[a-z]+\.)?discord(?:app)?\.com/api/webhooks/[0-9]` +
		`|api\.telegram\.org/(?:file/)?bot[0-9]|[a-z0-9-]+\.webhook\.office\.com/[a-z0-9]|hooks\.zapier\.com/hooks/[a-z0-9])`)

	uuidForm = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}\b`)
	longWord = regexp.MustCompile(`[A-Za-z0-9]{12,}`)
	digest   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`) // a commit or a checksum
)

// hasKey: sanitize.go would change s (an older version stored what it left), or s holds a key without a form of its own.
func hasKey(s string) bool { return holdsKey(s, 1) }

// HoldsKey reports whether text holds a key, with a form of its own or without one. It stands at name, "" for none. The
// setup of another agent asks it, too.
func HoldsKey(name, text string) bool {
	words := strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" \t\r\n:=,;\"'", r) })
	return hasKey(text) || keyByName(name, text, 1) || slices.ContainsFunc(words, isRandom)
}

// holdsKey is hasKey, where a value after a sure name counts from least characters on.
func holdsKey(s string, least int) bool {
	_, inURL := agentstate.StripURLCredentials(s)
	if inURL || agentstate.DetectSecret(s) != "" || strings.Contains(s, redactedWord) || programKey.MatchString(s) || keyAddress.MatchString(s) {
		return true
	}
	for _, form := range []*regexp.Regexp{named, flagged} {
		for at := 0; ; { // from the value on, since it can hold the next name
			m := form.FindStringSubmatchIndex(s[at:])
			if m == nil {
				break
			}
			if keyByName(s[at+m[2]:at+m[3]], valueForm.FindString(s[at+m[1]:]), least) {
				return true
			}
			at += m[1]
		}
	}
	return slices.ContainsFunc(urlForm.FindAllString(pathTokenForm.ReplaceAllString(s, ""), -1), func(u string) bool {
		_, rest, _ := strings.Cut(u, "://")
		host, _, _ := strings.Cut(rest, "/") // the name of a host may look like anything
		user, _, ok := strings.Cut(host, "@")
		return random(rest[len(host):]) || ok && random(user)
	})
}

// keyByName: name says that value is a key or a password. One that starts with $ is the name of a variable, and one that
// starts with / or ~ is a path.
func keyByName(name, value string, least int) bool {
	if value == "" || strings.IndexByte("$<{([*?`-/~.%\\", value[0]) >= 0 || strings.HasPrefix(value, "@@LF_") {
		return false
	}
	return sureName.MatchString(name) && len(value) >= least ||
		maybeName.MatchString(name) && keyLike.MatchString(value) && strings.ContainsAny(value, "0123456789") && strings.ContainsFunc(value, unicode.IsLetter)
}

// isRandom: s is one word, and nobody chose it.
func isRandom(s string) bool { return keyLike.MatchString(s) && random(s) }

// random: s has a word in which letters and digits take turns. A commit and a checksum are no keys.
func random(s string) bool {
	return uuidForm.MatchString(s) || slices.ContainsFunc(longWord.FindAllString(s, -1), func(w string) bool {
		turns := 0
		for i := 1; i < len(w); i++ {
			if (w[i] <= '9') != (w[i-1] <= '9') {
				turns++
			}
		}
		return turns >= 3 && !digest.MatchString(w)
	})
}

var (
	pathTokenForm = regexp.MustCompile(`@@LF_[^@]*@@`)
	urlForm       = regexp.MustCompile("[A-Za-z][A-Za-z0-9+.-]*://[^\\s\"'<>;|)`]*")
	drivePath     = regexp.MustCompile(`(?:^|[\s"'=,;(])[A-Za-z]:(?:\\|/[^/])`)
	windowsMount  = regexp.MustCompile(`^/mnt/[A-Za-z](?:/|$)`)
	homeOnMac     = regexp.MustCompile(`(?:@@LF_HOME@@|~|\$HOME|\$\{HOME\})["']?/+(Library|Applications)(?:[^A-Za-z0-9_.-]|$)`)
	// absPath: a path starts at the start of a word. The quote in "$DIR"/x ends one, and x is below DIR.
	absPath = regexp.MustCompile("(?:^|[\\s=:;,(|&<>\\[{`!]-?|(?:^|\\s)-[A-Za-z])[\"'\\\\]*(/+[^\\s\"'=:;,()|&<>\\[\\]{}`]*)")
)

// everywhere are the folders that each system has, with the same things in them.
var everywhere = []string{"/bin", "/sbin", "/usr/bin", "/usr/sbin", "/etc", "/tmp", "/dev"}

// knownFolders are the folders that a line may name, with the system they belong to.
var knownFolders = []struct{ path, system string }{{"/Applications", "darwin"}, {"/System", "darwin"}, {"/Library", "darwin"},
	{"/opt/homebrew", "darwin"}, {"/home/linuxbrew", "linux"}, {"/snap", "linux"}, {"/opt", ""}, {"/usr/local", ""},
	{"/Users", ""}, {"/home", ""}, {"/Volumes", ""}, {"/var", ""}}

// paths finds the paths of s that other computers do not have. rule: one slash starts none. does is the start of the
// reason.
func (cs *causes) paths(f *setupFile, s string, rule bool, does string) {
	for _, tok := range pathTokenForm.FindAllString(s, -1) {
		switch tok {
		case contract.PathTokenHome, contract.PathTokenClaudeConfig, contract.PathTokenTmp, contract.PathTokenEscape:
		default: // a folder that this computer does not have
			if !slices.Contains(f.spaces, tok) {
				*cs = append(*cs, *silent)
			}
		}
	}
	if m := homeOnMac.FindStringSubmatch(s); m != nil {
		*cs = append(*cs, cause{why: does + "~/" + m[1], system: "darwin"})
	}
	if drivePath.MatchString(s) {
		*cs = append(*cs, cause{why: does + "a Windows drive", system: "windows"})
	}
	s = urlForm.ReplaceAllStringFunc(s, func(u string) string {
		_, rest, _ := strings.Cut(u, "://")
		if strings.HasPrefix(rest, "/") { // file:///opt/x
			return " /" + strings.TrimLeft(rest, "/")
		}
		return " "
	})
	for _, m := range absPath.FindAllStringSubmatch(s, -1) {
		p := strings.TrimLeft(m[1], "/")
		if rule != (len(m[1])-len(p) > 1) || strings.HasPrefix(p, "@@LF_") {
			continue
		}
		p = path.Clean("/" + p)
		if first, _, _ := strings.Cut(p[1:], "/"); strings.Trim(first, "*") == "" || slices.ContainsFunc(everywhere, func(d string) bool { return below(p, d) }) {
			continue
		}
		c := cause{why: does + "a folder that only this computer has"}
		if windowsMount.MatchString(p) {
			c = cause{why: does + "a Windows drive", system: "windows"}
		}
		for _, d := range knownFolders {
			if below(p, d.path) {
				c = cause{why: does + d.path, system: d.system}
				break
			}
		}
		*cs = append(*cs, c)
	}
}

func below(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// The programs that only one system has, by base name (state.md §13.7).
var (
	macPrograms     = []string{"osascript", "afplay", "say", "pbcopy", "pbpaste", "open", "terminal-notifier", "launchctl", "defaults", "caffeinate"}
	desktopPrograms = []string{"notify-send", "xdg-open", "xclip", "wl-copy", "paplay"}
	windowsProgram  = regexp.MustCompile(`(?i)^(?:cmd|powershell|.*\.(?:exe|cmd|bat|ps1))$`)
)

var (
	commandVar = regexp.MustCompile(`(?i)(?:EDITOR|VISUAL|BROWSER|PAGER|COMMAND|CMD)$`)
	assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)
	shellFlag  = regexp.MustCompile(`^-[a-z]*c$`)
	duration   = regexp.MustCompile(`^[0-9.]+[smhd]?$`)
	shells     = []string{"sh", "bash", "zsh", "dash", "ksh", "fish"}
	// beforeCommand are words that a program comes after.
	beforeCommand = []string{"{", "}", "!", "if", "then", "elif", "else", "while", "until", "do", "time", "env", "sudo", "nohup",
		"exec", "command", "builtin", "nice", "timeout", "xargs", "setsid"}
)

// run looks at one command: the program that it starts, and what a shell or eval gets to run.
func (cs *causes) run(f *setupFile, words []string) {
	wrapped := false
	for len(words) > 0 {
		w := words[0]
		if slices.Contains(beforeCommand, path.Base(w)) {
			wrapped = true
		} else if !assignment.MatchString(w) && !(wrapped && (strings.HasPrefix(w, "-") || duration.MatchString(w))) {
			break
		}
		words = words[1:]
	}
	if len(words) == 0 {
		return
	}
	name := path.Base(strings.ReplaceAll(words[0], `\`, "/"))
	switch {
	case slices.Contains(macPrograms, name):
		*cs = append(*cs, cause{why: "it runs " + name + ", a Mac program", system: "darwin"})
	case slices.Contains(desktopPrograms, name):
		*cs = append(*cs, cause{why: "it runs " + name + ", a program of a Linux desktop", system: "linux"})
	case name == "wslview", windowsProgram.MatchString(name):
		*cs = append(*cs, cause{why: "it runs a Windows program", system: "windows"})
	case name == "eval":
		cs.programs(f, strings.Join(words[1:], " "))
	case slices.Contains(shells, name):
		if i := slices.IndexFunc(words, shellFlag.MatchString); i > 0 && i+1 < len(words) {
			cs.programs(f, words[i+1])
		}
	}
	cs.paths(f, words[0], false, "it runs a program in ")
}

// programs looks at each command of a shell line: a chain, a pipe, a group, $(...) and `...`.
func (cs *causes) programs(f *setupFile, line string) {
	var words []string
	var word strings.Builder
	inWord, target := false, false // target: the next word is the file of a < or >
	endWord := func() {
		if inWord && !target {
			words = append(words, word.String())
		}
		target = target && !inWord
		inWord = false
		word.Reset()
	}
	endCommand := func() {
		endWord()
		cs.run(f, words)
		words, target = nil, false
	}
	// inner looks at the command that starts at i, in $( or `, and returns the index of its last character.
	inner := func(i int) int {
		inWord = true
		start, end := i+1, len(line)
		if line[i] == '`' {
			if n := strings.IndexByte(line[start:], '`'); n >= 0 {
				end = start + n
			}
		} else {
			start++
			for depth, j := 1, start; j < len(line); j++ {
				if line[j] == '(' {
					depth++
				} else if line[j] == ')' {
					if depth--; depth == 0 {
						end = j
						break
					}
				}
			}
		}
		if start < end {
			cs.programs(f, line[start:end])
		}
		return end
	}
	quote := byte(0)
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote == '\'' && c != quote:
			word.WriteByte(c)
		case quote != 0 && c == quote:
			quote = 0
		case c == '\\' && i+1 < len(line):
			i++
			if line[i] != '\n' {
				word.WriteByte(line[i])
				inWord = true
			}
		case c == '`', c == '$' && strings.HasPrefix(line[i:], "$("):
			i = inner(i)
		case quote != 0:
			word.WriteByte(c)
		case c == '"' || c == '\'':
			quote, inWord = c, true
		case c == '#' && !inWord:
			for i+1 < len(line) && line[i+1] != '\n' {
				i++
			}
		case c == '<' || c == '>':
			if duration.MatchString(word.String()) { // 2>
				word.Reset()
				inWord = false
			}
			endWord()
			for i+1 < len(line) && strings.IndexByte("<>&|", line[i+1]) >= 0 {
				i++
			}
			target = true
		case c == '&' && strings.HasPrefix(line[i:], "&>"):
			endWord()
		case strings.IndexByte(";|&()\n", c) >= 0:
			endCommand()
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	endCommand()
}

// subject names the value v at p: its kind and its name, never what is in it.
func (f *setupFile) subject(p []string, v any) string {
	named := func(kind, name string) string { return strings.TrimSpace(kind + " " + shownName(name)) }
	last := p[len(p)-1]
	switch f.lp {
	case setupPlugins:
		return named("Plugin", last)
	case setupMarketplaces:
		return named("Marketplace", last)
	case setupClaudeJSON:
		in := ""
		if p[0] == "projects" {
			in = " in project " + shownName(path.Base(p[1]))
			if slices.Contains(f.spaces, p[1]) {
				in = " in a project"
			}
			p = p[2:]
		}
		switch {
		case len(p) == 0:
			return "A project"
		case p[0] == "mcpServers" && len(p) == 2:
			return named("MCP server", last) + in
		case p[0] == "mcpServers" && len(p) == 4 && p[2] == "headers":
			return named("Header", last) + " of " + named("MCP server", p[1]) + in
		case p[0] == "mcpServers" && len(p) == 4:
			return named("Variable", last) + " of " + named("MCP server", p[1]) + in
		}
		if last == "*" {
			return "An entry of " + p[0] + in
		}
		return named("Setting", p[0]) + in
	}
	switch {
	case p[0] == "statusLine":
		return "The status line"
	case p[0] == "env" && len(p) == 2:
		return named("Variable", last)
	case p[0] == "hooks" && len(p) == 3:
		if name := hookGroupName(v); name != "*" && shownName(name) != "" {
			return named("Hook", p[1]) + " for " + shownName(name)
		}
		return named("Hook", p[1])
	case p[0] == "extraKnownMarketplaces" && len(p) == 2:
		return named("Marketplace", last)
	case last == "*":
		return "An entry of " + strings.Join(p[:len(p)-1], ".")
	}
	return named("Setting", last)
}

// shownName is name as a line can show it: no control or direction marks, not long, and nothing that has a key in it.
func shownName(name string) string {
	const most = 40
	if hasKey(name) {
		return ""
	}
	r := []rune(strings.Map(func(c rune) rune {
		if !unicode.IsPrint(c) {
			return -1
		}
		return c
	}, name))
	if len(r) > most {
		r = append(r[:most-3], []rune("...")...)
	}
	return string(r)
}

// plainJSON is v as encoding/json makes it with UseNumber.
func plainJSON(v *jvalue) any {
	switch v.kind {
	case 'o':
		m := make(map[string]any, len(v.obj))
		for _, f := range v.obj {
			m[f.key] = plainJSON(f.val)
		}
		return m
	case 'a':
		arr := make([]any, len(v.arr))
		for i, el := range v.arr {
			arr[i] = plainJSON(el)
		}
		return arr
	case 's':
		return v.str
	case 'n':
		return v.num
	case 'b':
		return v.b
	}
	return nil
}
