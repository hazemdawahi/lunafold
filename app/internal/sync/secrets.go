package sync

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Secret detection of state.md §14.3, used for settings_contains_secret and
// project_file_contains_secret (state.md §10.3). Findings carry names and key paths, never values.
var (
	secretNameRe  = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|passw(or)?d|credential|private[_-]?key|auth|cookie|session[_-]?key|access[_-]?key)`)
	secretValueRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])(?:sk-ant-|oat01-|oat02-|AKIA[0-9A-Z]{16}|ASIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{30,}|github_pat_|xox[abprs]-|-----BEGIN [A-Z ]*PRIVATE KEY-----|FlyV1 |fm2_|lfd_|lfa_|lfp-|AIza[0-9A-Za-z_-]{35}|sk-proj-|sk-|sk_live_|rk_live_|glpat-|npm_|pypi-|hf_|ya29\.|GOCSPX-|xoxe-|SG\.|dop_v1_)`)
	jwtRe         = regexp.MustCompile(`^eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.`)
	userinfoRe    = regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)
	urlRe         = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"']+`)
)

// secretValue reports whether a string value looks like a credential (value patterns, JWTs, URL
// userinfo, secret-named query parameters).
func secretValue(v string) bool {
	if secretValueRe.MatchString(v) || jwtRe.MatchString(v) || userinfoRe.MatchString(v) {
		return true
	}
	for _, raw := range urlRe.FindAllString(v, -1) {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		for name := range u.Query() {
			if secretNameRe.MatchString(name) {
				return true
			}
		}
	}
	return false
}

// secretEntry reports whether a name/value pair is secret-looking (name or value, §14.3).
func secretEntry(name, value string) bool {
	return (value != "" && secretNameRe.MatchString(name)) || secretValue(value)
}

func jsonPointer(parent, key string) string {
	key = strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
	return parent + "/" + key
}

// settingsSecretKeys returns the JSON pointers of secret-looking `env` entries of a Claude settings
// file; an unparsable file yields nil (it is then not a settings file Claude reads either).
func settingsSecretKeys(data []byte) []string {
	var doc struct {
		Env map[string]any `json:"env"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil
	}
	var out []string
	for name, v := range doc.Env {
		s, _ := v.(string)
		if secretEntry(name, s) {
			out = append(out, jsonPointer("/env", name))
		}
	}
	sort.Strings(out)
	return out
}

// jsonSecretKeys walks a JSON document (.mcp.json) and returns the pointers of secret-looking
// members and strings.
func jsonSecretKeys(data []byte) []string {
	var doc any
	if json.Unmarshal(data, &doc) != nil {
		return nil
	}
	var out []string
	var walk func(ptr, name string, v any)
	walk = func(ptr, name string, v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, c := range t {
				walk(jsonPointer(ptr, k), k, c)
			}
		case []any:
			for i, c := range t {
				walk(jsonPointer(ptr, strconv.Itoa(i)), "", c)
			}
		case string:
			if secretEntry(name, t) {
				out = append(out, ptr)
			}
		}
	}
	walk("", "", doc)
	sort.Strings(out)
	return out
}

// gitConfigSecretKeys scans a .git/config: URL userinfo, extraHeader / Authorization values,
// secret-named keys and query parameters. Key paths are section[.subsection].key.
func gitConfigSecretKeys(data []byte) []string {
	var out []string
	section := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			end := strings.LastIndexByte(line, ']')
			if end < 0 {
				continue
			}
			sec := strings.TrimSpace(line[1:end])
			if i := strings.IndexByte(sec, ' '); i >= 0 {
				sec = strings.ToLower(sec[:i]) + "." + strings.Trim(strings.TrimSpace(sec[i+1:]), `"`)
			} else {
				sec = strings.ToLower(sec)
			}
			section = sec
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.Trim(strings.TrimSpace(value), `"`)
		hit := secretEntry(key, value) ||
			(key == "extraheader" && value != "") ||
			strings.Contains(strings.ToLower(value), "authorization:")
		if hit {
			out = append(out, section+"."+key)
		}
	}
	return out
}

// isClaudeSettings reports a project-level Claude settings file (state.md §10.3).
func isClaudeSettings(p string) bool {
	b := baseOf(p)
	return (b == "settings.json" || b == "settings.local.json") && baseOf(parentOf(p)) == ".claude"
}

// projectSecretScanner returns the scanner for files scanned for project_file_contains_secret.
func projectSecretScanner(p string) func([]byte) []string {
	switch {
	case baseOf(p) == ".mcp.json":
		return jsonSecretKeys
	case p == ".git/config" || strings.HasSuffix(p, "/.git/config"):
		return gitConfigSecretKeys
	}
	return nil
}
