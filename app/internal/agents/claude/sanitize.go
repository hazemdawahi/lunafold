package claude

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/agents/toolentry"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Sanitization of the config class (state.md §14). Every function fails closed: an unparsable file
// is an error, never uploaded as is.

const (
	redactedWord   = "[redacted]"
	settingsFile   = "settings.json"
	claudeJSONFile = "claude.json"
)

var droppedSettingsKeys = []string{"apiKeyHelper", "awsAuthRefresh", "awsCredentialExport", "customHeadersHelper", "otelHeadersHelper"}

// droppedSettingsEnv are env entries of settings.json that never sync: the first two would trim or stop the transcripts
// (CR-32); the others belong to an LLM gateway, whose credential stays on the laptop, and with the address alone a
// machine's Claude would send its own login there (D-358).
var droppedSettingsEnv = []string{"CLAUDE_CODE_TRANSCRIPT_LOCAL_GC", "CLAUDE_CODE_SKIP_PROMPT_HISTORY", "ANTHROPIC_BASE_URL", "ANTHROPIC_CUSTOM_HEADERS"}

// projectKeys are the allowlisted per-project keys of ~/.claude.json (state.md §14.2).
var projectKeys = []string{"allowedTools", "mcpServers", "enabledMcpjsonServers", "disabledMcpjsonServers",
	"mcpContextUris", "hasTrustDialogAccepted", "hasClaudeMdExternalIncludesApproved",
	"hasClaudeMdExternalIncludesWarningShown"}

// permissionAllows are the lists of a settings file's permissions that allow something, projectAllows those of a project in
// claude.json. Without a base they are the laptop's alone (state.md §14.6).
var (
	permissionAllows = []string{"allow", "additionalDirectories"}
	projectAllows    = []string{"allowedTools", "enabledMcpjsonServers"}
)

type redactor struct {
	file  string
	items []contract.Redaction
}

func (r *redactor) add(keyPath string, reason contract.RedactionReason) {
	r.items = append(r.items, contract.Redaction{File: r.file, KeyPath: keyPath, Reason: reason})
}

// Sanitize removes secrets from config-class files before upload (state.md §14).
func (a *Adapter) Sanitize(logicalPath string, data []byte) ([]byte, []contract.Redaction, error) {
	switch logicalPath {
	case setupSettings:
		return sanitizeSettings(data, a.keptPluginsNow())
	case "config/claude.json":
		return sanitizeClaudeJSON(data, a.spaceRoots(), a.keptProject)
	case setupPlugins, setupMarketplaces:
		clean, err := sanitizePlugins(logicalPath, data, a.keptPluginsNow())
		return clean, nil, err
	}
	return data, nil, nil
}

// SanitizeSettings applies state.md §14.1 steps 1–4 (tokenizing is the Tokenizer's job).
func SanitizeSettings(data []byte) ([]byte, []contract.Redaction, error) {
	return sanitizeSettings(data, nil)
}

// sanitizeSettings leaves out the plugins and marketplaces that kept takes, without a word about them.
func sanitizeSettings(data []byte, kept func(name string) bool) ([]byte, []contract.Redaction, error) {
	root, err := parseJSON(data)
	if err != nil || !root.isObj() {
		return nil, nil, contract.Errorf(contract.CodeInvalidRequest, "settings.json is not a JSON object: %v", err)
	}
	for _, key := range settingsPlugins {
		root.get(key).without(kept)
	}
	r := &redactor{file: settingsFile}
	for _, k := range droppedSettingsKeys {
		if root.del(k) {
			r.add(pointer("", k), contract.RedactionDroppedKey)
		}
	}
	if env := root.get("env"); env.isObj() {
		env.obj = r.filterEnv(env.obj, "/env", true)
	}
	if hooks := root.get("hooks"); hooks.isObj() {
		kept := hooks.obj[:0]
		for _, ev := range hooks.obj {
			if !ev.val.isArr() {
				kept = append(kept, ev)
				continue
			}
			var groups []*jvalue
			for i, g := range ev.val.arr {
				if groupRunsLunafold(g) {
					r.add(pointer("/hooks", ev.key, strconv.Itoa(i)), contract.RedactionLunafoldHook)
					continue
				}
				groups = append(groups, g)
			}
			if len(groups) > 0 {
				ev.val.arr = groups
				kept = append(kept, ev)
			}
		}
		hooks.obj = kept
	}
	r.scan(root, "")
	return root.encode(), r.items, nil
}

// filterEnv drops credential variables and secret-looking names or values (state.md §14.1 step 2).
func (r *redactor) filterEnv(fields []jfield, ptr string, settings bool) []jfield {
	var kept []jfield
	for _, f := range fields {
		var reason contract.RedactionReason
		switch {
		case agentstate.IsCredentialVar(f.key):
			reason = contract.RedactionCredentialVar
		case settings && slices.Contains(droppedSettingsEnv, strings.ToUpper(f.key)):
			reason = contract.RedactionDroppedKey
		case agentstate.IsSecretName(f.key):
			reason = contract.RedactionSecretName
		case f.val.kind == 's' && agentstate.DetectSecret(f.val.str) != "":
			reason = contract.RedactionSecretValue
		}
		if reason != "" {
			r.add(pointer(ptr, f.key), reason)
			continue
		}
		kept = append(kept, f)
	}
	return kept
}

// commandIsLunafold: a hook command is the lunafold binary: the whole command (hooks install
// writes its absolute path, which may contain spaces, with the arguments in args), a quoted first
// word, or the first word.
func commandIsLunafold(command string) bool {
	command = strings.TrimSpace(command)
	if isLunafoldProgram(command) {
		return true
	}
	if len(command) > 1 && (command[0] == '"' || command[0] == '\'') {
		if end := strings.IndexByte(command[1:], command[0]); end >= 0 {
			return isLunafoldProgram(command[1 : 1+end])
		}
	}
	fields := strings.Fields(command)
	return len(fields) > 0 && isLunafoldProgram(strings.Trim(fields[0], `"'`))
}

// groupRunsLunafold: a matcher group with a handler whose command is the lunafold binary.
func groupRunsLunafold(g *jvalue) bool {
	hs := g.get("hooks")
	if !hs.isArr() {
		return false
	}
	for _, h := range hs.arr {
		if c := h.get("command"); c != nil && c.kind == 's' && commandIsLunafold(c.str) {
			return true
		}
	}
	return false
}

// scan checks every string value: URL credentials are stripped and secret-looking words become
// "[redacted]" (state.md §14.2, SEC-2).
func (r *redactor) scan(v *jvalue, ptr string) {
	switch v.kind {
	case 'o':
		for _, f := range v.obj {
			r.scan(f.val, pointer(ptr, f.key))
		}
	case 'a':
		for i, el := range v.arr {
			r.scan(el, pointer(ptr, strconv.Itoa(i)))
		}
	case 's':
		if s, ok := agentstate.StripURLCredentials(v.str); ok {
			v.str = s
			if r.file != "" {
				r.add(ptr, contract.RedactionURLCredential)
			}
		}
		if s, ok := redactWords(v.str); ok {
			v.str = s
			if r.file != "" {
				r.add(ptr, contract.RedactionSecretValue)
			}
		}
	}
}

// redactWords replaces whitespace-separated words that a detector matches.
func redactWords(s string) (string, bool) {
	if agentstate.DetectSecret(s) == "" {
		return s, false
	}
	var b strings.Builder
	changed := false
	start := -1
	flush := func(end int) {
		if start < 0 {
			return
		}
		w := s[start:end]
		if agentstate.DetectSecret(w) != "" {
			b.WriteString(redactedWord)
			changed = true
		} else {
			b.WriteString(w)
		}
		start = -1
	}
	for i, c := range s {
		if unicode.IsSpace(c) {
			flush(i)
			b.WriteRune(c)
		} else if start < 0 {
			start = i
		}
	}
	flush(len(s))
	if !changed {
		// a detector that spans whitespace (a PEM block): replace the whole value
		return redactedWord, true
	}
	return b.String(), true
}

// SanitizeClaudeJSON builds the allowlisted subset of ~/.claude.json (state.md §14.2): user MCP
// servers and the allowlisted keys of projects inside a space (spaceRoots).
func SanitizeClaudeJSON(data []byte, spaceRoots []string) ([]byte, []contract.Redaction, error) {
	return sanitizeClaudeJSON(data, spaceRoots, func(string) bool { return false })
}

// sanitizeClaudeJSON leaves out the projects that kept takes, without a word about them.
func sanitizeClaudeJSON(data []byte, spaceRoots []string, kept func(dir string) bool) ([]byte, []contract.Redaction, error) {
	root, err := parseJSON(data)
	if err != nil || !root.isObj() {
		return nil, nil, contract.Errorf(contract.CodeInvalidRequest, "~/.claude.json is not a JSON object: %v", err)
	}
	r := &redactor{file: claudeJSONFile}
	out := jobj()
	if m := root.get("mcpServers"); m.isObj() {
		out.set("mcpServers", r.sanitizeServers(m, "/mcpServers"))
	}
	projects := jobj()
	if p := root.get("projects"); p.isObj() {
		for _, f := range p.obj {
			if !f.val.isObj() || !insideAny(f.key, spaceRoots) || kept(f.key) {
				continue
			}
			dst := jobj()
			for _, k := range projectKeys {
				v := f.val.get(k)
				if v == nil {
					continue
				}
				if k == "mcpServers" && v.isObj() {
					v = r.sanitizeServers(v, pointer("/projects", f.key, "mcpServers"))
				} else {
					v = v.clone()
				}
				dst.set(k, v)
			}
			projects.set(f.key, dst)
		}
	}
	out.set("projects", projects)
	// Only secret-looking dropped keys are reported: redactions.json lists what the cloud machine
	// may need as a secret, not every cache and counter.
	for _, f := range root.obj {
		if f.key != "mcpServers" && f.key != "projects" && agentstate.IsSecretName(f.key) {
			r.add(pointer("", f.key), contract.RedactionDroppedKey)
		}
	}
	r.scan(out, "")
	return out.encode(), r.items, nil
}

// sanitizeServers copies MCP servers without secret env and header entries, and without Lunafold's own (state.md §14.2):
// each computer has that one by itself, so nobody needs to hear of it.
func (r *redactor) sanitizeServers(m *jvalue, ptr string) *jvalue {
	out := m.clone()
	out.obj = slices.DeleteFunc(out.obj, func(srv jfield) bool {
		c := srv.val.get("command")
		return c != nil && c.kind == 's' && toolentry.IsLunafold(c.str)
	})
	for _, srv := range out.obj {
		if !srv.val.isObj() {
			continue
		}
		for _, k := range []string{"env", "headers"} {
			if e := srv.val.get(k); e.isObj() {
				e.obj = r.filterEnv(e.obj, pointer(ptr, srv.key, k), false)
			}
		}
	}
	return out
}

// insideAny: p is one of roots or in one; on Windows a path is the same in any case.
func insideAny(p string, roots []string) bool {
	for _, root := range roots {
		if rel, err := filepath.Rel(root, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// keptProject: dir is in a folder of a space that is kept on one computer.
func (a *Adapter) keptProject(dir string) bool {
	a.mu.Lock()
	p := agentstate.ProfileOf(a.spaces)
	a.mu.Unlock()
	if p.Kept == nil {
		return false
	}
	id, rel, ok := agentstate.LinkedOf(p.Spaces, dir)
	return ok && p.Outside(id, rel)
}

// spaceRoots are the configured roots of the last SharedAndConfigMap spaces and their realpaths.
func (a *Adapter) spaceRoots() []string {
	a.mu.Lock()
	spaces := append([]contract.LocalSpace(nil), a.spaces...)
	a.mu.Unlock()
	var roots []string
	for _, s := range spaces {
		if s.Path == "" {
			continue
		}
		roots = append(roots, filepath.Clean(s.Path))
		if real, err := filepath.EvalSymlinks(s.Path); err == nil && real != filepath.Clean(s.Path) {
			roots = append(roots, real)
		}
	}
	return roots
}

// JoinsConfig: settings.json and claude.json have lists that are joined with the machine's own (state.md §14.6).
func (a *Adapter) JoinsConfig(logicalPath string) bool {
	return logicalPath == "config/settings.json" || logicalPath == "config/claude.json"
}

// MergeConfig merges a synced (detokenized) config file into this device's copy on the machine:
// settings.json joins the machine's permissions entries (D-906) and raises cleanupPeriodDays to at
// least historyRetentionDays; claude.json is merged into the machine's ~/.claude.json, leaving
// machine-owned keys untouched (state.md §14.1, §14.2). base is the synced text that local was last
// joined with, nil when none is known (§14.6). Other files are returned as synced.
func (a *Adapter) MergeConfig(logicalPath string, synced, local, base []byte, historyRetentionDays int64) ([]byte, error) {
	switch logicalPath {
	case "config/settings.json":
		return MergeSettings(synced, local, base, historyRetentionDays)
	case "config/claude.json":
		return MergeClaudeJSON(synced, local, base)
	}
	return synced, nil
}

// WithoutRules is a stored config file without its rules, for a laptop whose own copy has none any more (state.md §13.7):
// all of them, or only those that allow when that copy cannot be read (broken). Everything else stays as stored.
func (a *Adapter) WithoutRules(logicalPath string, stored []byte, broken bool) ([]byte, error) {
	root, err := parseJSON(stored)
	if err != nil || !root.isObj() {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "stored %s: %v", logicalPath, err)
	}
	drop := func(v *jvalue, keys ...string) {
		for _, k := range keys {
			if v.isObj() {
				v.del(k)
			}
		}
	}
	switch projects := root.get("projects"); {
	case logicalPath == "config/claude.json" && projects.isObj():
		for _, p := range projects.obj {
			drop(p.val, projectAllows...)
			if !broken {
				drop(p.val, "disabledMcpjsonServers")
			}
		}
	case logicalPath == "config/settings.json" && broken:
		drop(root.get("permissions"), permissionAllows...)
	case logicalPath == "config/settings.json":
		drop(root, "permissions")
	}
	return root.encode(), nil
}

// ruleKey is what two entries of a list are compared by: their text, with Bash(ls:*), the older way to write a trailing
// wildcard, as Bash(ls *). Both permit the same (code.claude.com/docs/en/permissions).
func ruleKey(el *jvalue) string {
	if s, old := strings.CutSuffix(el.str, ":*)"); old && strings.HasPrefix(s, "Bash(") {
		return string(jstr(s + " *)").encode())
	}
	return string(el.encode())
}

// joinList joins one list three ways (state.md §14.6): the stored entries, then the machine's own ones that the base
// does not have. An entry that only the base still has was taken back on a laptop. Without a base (known is false) a
// list that allows is the stored one alone. What is no list counts as empty; no entry comes twice.
func joinList(stored, own, base *jvalue, known, allows bool) *jvalue {
	out, seen := jarr(), map[string]bool{}
	add := func(list *jvalue) {
		for _, el := range list.entries() {
			if key := ruleKey(el); !seen[key] {
				seen[key] = true
				out.arr = append(out.arr, el.clone())
			}
		}
	}
	add(stored)
	for _, el := range base.entries() {
		seen[ruleKey(el)] = true
	}
	if known || !allows {
		add(own)
	}
	if len(out.arr) == 0 && !stored.isArr() {
		return stored.clone()
	}
	return out
}

// parseObject is data as a JSON object, or nil.
func parseObject(data []byte) *jvalue {
	if v, err := parseJSON(data); err == nil && v.isObj() {
		return v
	}
	return nil
}

// MergeSettings is MergeConfig for settings.json.
func MergeSettings(synced, local, base []byte, historyRetentionDays int64) ([]byte, error) {
	root, err := parseJSON(synced)
	if err != nil || !root.isObj() {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "synced settings.json: %v", err)
	}
	was := parseObject(base)
	perms, own, old := root.get("permissions"), parseObject(local).get("permissions"), was.get("permissions")
	for _, k := range []string{"allow", "deny", "ask", "additionalDirectories"} {
		list := joinList(perms.get(k), own.get(k), old.get(k), was != nil, slices.Contains(permissionAllows, k))
		if list == nil {
			continue
		}
		if !perms.isObj() {
			perms = jobj()
			root.set("permissions", perms)
		}
		perms.set(k, list)
	}
	if historyRetentionDays > 0 {
		cur := root.get("cleanupPeriodDays")
		days, err := int64(0), error(nil)
		if cur != nil && cur.kind == 'n' {
			days, err = cur.num.Int64()
		}
		if cur == nil || cur.kind != 'n' || err != nil || days < historyRetentionDays {
			root.set("cleanupPeriodDays", jnum(strconv.FormatInt(historyRetentionDays, 10)))
		}
	}
	return root.encode(), nil
}

// MergeClaudeJSON is MergeConfig for claude.json. A project that is gone from the stored file and that the base has was
// taken out on a laptop: only the machine's own rules stay in it. Without a base nothing tells whose a project is that
// only the machine has: it loses what allows, and keeps the rest (its MCP servers and its trust may be its own).
func MergeClaudeJSON(synced, local, base []byte) ([]byte, error) {
	src, err := parseJSON(synced)
	if err != nil || !src.isObj() {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "synced claude.json: %v", err)
	}
	dst, was := parseObject(local), parseObject(base)
	if dst == nil {
		dst = jobj()
	}
	if m := src.get("mcpServers"); m != nil {
		dst.set("mcpServers", m.clone())
	}
	sp, dp, old := src.get("projects"), dst.get("projects"), was.get("projects")
	if !dp.isObj() {
		dp = jobj()
	}
	merge := func(proj *jvalue, key string) {
		stored, before := sp.get(key), old.get(key)
		for _, k := range projectKeys {
			v := stored.get(k).clone()
			if allows := slices.Contains(projectAllows, k); allows || k == "disabledMcpjsonServers" {
				v = joinList(v, proj.get(k), before.get(k), was != nil, allows)
			}
			if v != nil {
				proj.set(k, v)
			} else {
				proj.del(k)
			}
		}
	}
	for _, f := range dp.obj {
		switch {
		case !f.val.isObj() || sp.get(f.key) != nil:
		case was == nil:
			for _, k := range projectAllows {
				f.val.del(k)
			}
		case old.get(f.key) != nil:
			merge(f.val, f.key)
		}
	}
	if sp.isObj() {
		dst.set("projects", dp)
		for _, f := range sp.obj {
			proj := dp.get(f.key)
			if !proj.isObj() {
				proj = jobj()
				dp.set(f.key, proj)
			}
			merge(proj, f.key)
		}
	}
	return dst.encode(), nil
}
