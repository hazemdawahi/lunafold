package claude

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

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
	case "config/settings.json":
		return SanitizeSettings(data)
	case "config/claude.json":
		return SanitizeClaudeJSON(data, a.spaceRoots())
	case "config/plugins/installed_plugins.json", "config/plugins/known_marketplaces.json":
		root, err := parseJSON(data)
		if err != nil {
			return nil, nil, contract.Errorf(contract.CodeInvalidRequest, "%s: %v", logicalPath, err)
		}
		r := &redactor{} // these files have no redactions.json entries (state.json Redaction.file)
		r.scan(root, "")
		return root.encode(), nil, nil
	}
	return data, nil, nil
}

// SanitizeSettings applies state.md §14.1 steps 1–4 (tokenizing is the Tokenizer's job).
func SanitizeSettings(data []byte) ([]byte, []contract.Redaction, error) {
	root, err := parseJSON(data)
	if err != nil || !root.isObj() {
		return nil, nil, contract.Errorf(contract.CodeInvalidRequest, "settings.json is not a JSON object: %v", err)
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
		case settings && slices.Contains(droppedSettingsEnv, f.key):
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
	if filepath.Base(command) == "lunafold" {
		return true
	}
	if len(command) > 1 && (command[0] == '"' || command[0] == '\'') {
		if end := strings.IndexByte(command[1:], command[0]); end >= 0 {
			return filepath.Base(command[1:1+end]) == "lunafold"
		}
	}
	fields := strings.Fields(command)
	return len(fields) > 0 && filepath.Base(strings.Trim(fields[0], `"'`)) == "lunafold"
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
			if !f.val.isObj() || !insideAny(f.key, spaceRoots) {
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

// sanitizeServers copies MCP servers without secret env and header entries.
func (r *redactor) sanitizeServers(m *jvalue, ptr string) *jvalue {
	out := m.clone()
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

func insideAny(p string, roots []string) bool {
	p = filepath.Clean(p)
	for _, root := range roots {
		if p == root || strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	return false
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

// MergeConfig merges a synced (detokenized) config file into this device's copy on the machine:
// settings.json keeps the machine's permissions entries (D-37) and raises cleanupPeriodDays to at
// least historyRetentionDays; claude.json is merged into the machine's ~/.claude.json, leaving
// machine-owned keys untouched (state.md §14.1–§14.2). Other files are returned as synced.
func (a *Adapter) MergeConfig(logicalPath string, synced, local []byte, historyRetentionDays int64) ([]byte, error) {
	switch logicalPath {
	case "config/settings.json":
		return MergeSettings(synced, local, historyRetentionDays)
	case "config/claude.json":
		return MergeClaudeJSON(synced, local)
	}
	return synced, nil
}

// MergeSettings is MergeConfig for settings.json.
func MergeSettings(synced, local []byte, historyRetentionDays int64) ([]byte, error) {
	root, err := parseJSON(synced)
	if err != nil || !root.isObj() {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "synced settings.json: %v", err)
	}
	if loc, err := parseJSON(local); err == nil && loc.isObj() {
		if lp := loc.get("permissions"); lp.isObj() {
			perms := root.get("permissions")
			if !perms.isObj() {
				perms = jobj()
				root.set("permissions", perms)
			}
			for _, k := range []string{"allow", "deny", "ask", "additionalDirectories"} {
				la := lp.get(k)
				if !la.isArr() {
					continue
				}
				sa := perms.get(k)
				if !sa.isArr() {
					sa = jarr()
					perms.set(k, sa)
				}
				seen := map[string]bool{}
				for _, el := range sa.arr {
					seen[string(el.encode())] = true
				}
				for _, el := range la.arr {
					if key := string(el.encode()); !seen[key] {
						seen[key] = true
						sa.arr = append(sa.arr, el.clone())
					}
				}
			}
		}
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

// MergeClaudeJSON is MergeConfig for claude.json.
func MergeClaudeJSON(synced, local []byte) ([]byte, error) {
	src, err := parseJSON(synced)
	if err != nil || !src.isObj() {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "synced claude.json: %v", err)
	}
	dst, err := parseJSON(local)
	if err != nil || !dst.isObj() {
		dst = jobj()
	}
	if m := src.get("mcpServers"); m != nil {
		dst.set("mcpServers", m.clone())
	}
	if sp := src.get("projects"); sp.isObj() {
		dp := dst.get("projects")
		if !dp.isObj() {
			dp = jobj()
			dst.set("projects", dp)
		}
		for _, f := range sp.obj {
			proj := dp.get(f.key)
			if !proj.isObj() {
				proj = jobj()
				dp.set(f.key, proj)
			}
			for _, k := range projectKeys {
				if v := f.val.get(k); v != nil {
					proj.set(k, v.clone())
				} else {
					proj.del(k)
				}
			}
		}
	}
	return dst.encode(), nil
}
