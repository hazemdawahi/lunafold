package sync

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Secret detection of state.md §14.3, used for settings_contains_secret and
// project_file_contains_secret (state.md §10.3). Findings carry names and key paths, never values.
var (
	secretNameRe  = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|passw(or)?d|credential|private[_-]?key|auth|cookie|session[_-]?key|access[_-]?key)`)
	secretValueRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])(?:sk-ant-|oat01-|oat02-|AKIA[0-9A-Z]{16}|ASIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{30,}|github_pat_|xox[abprs]-|-----BEGIN [A-Z ]*PRIVATE KEY-----|FlyV1 |fm2_|lfd_|lfa_|lfp-|AIza[0-9A-Za-z_-]{35}|sk-proj-|sk_live_|rk_live_|glpat-|ya29\.|GOCSPX-|xoxe-|SG\.|dop_v1_)`)
	// The prefixes that ordinary names have too (npm_publish, sk-deploy): wordKey asks for more than the prefix.
	wordKeyRe  = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])(?:sk-|npm_|pypi-|hf_)([A-Za-z0-9_+/=.~-]{20,})`)
	jwtRe      = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.`)
	userinfoRe = regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)
	urlRe      = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"']+`)
)

// secretValue reports whether a string value looks like a credential (value patterns, JWTs, URL
// userinfo, secret-named query parameters).
func secretValue(v string) bool {
	if secretValueRe.MatchString(v) || wordKey(v) || jwtRe.MatchString(v) || userinfoRe.MatchString(v) {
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

// wordKey reports a key behind a prefix that ordinary names have too: 20 characters at least, with a digit or a capital letter
// among them, as every random one has.
func wordKey(v string) bool {
	return slices.ContainsFunc(wordKeyRe.FindAllStringSubmatch(v, -1), func(m []string) bool {
		return strings.ContainsFunc(m[1], func(r rune) bool { return r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' })
	})
}

// secretEntry reports whether a name/value pair is secret-looking (name or value, §14.3).
func secretEntry(name, value string) bool {
	return (value != "" && secretNameRe.MatchString(name)) || secretValue(value)
}

var plainName = regexp.MustCompile(`^[a-z0-9_-]+$`)

func jsonPointer(parent, key string) string {
	key = strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
	return parent + "/" + key
}

// settingsSecretKeys returns the JSON pointers of the secrets in a Claude settings file (state.md §10.3):
// secret-looking `env` entries, and texts that look like one anywhere, such as a key in an approved
// command. whole is false when data does not parse and nobody can tell what the file holds: it could not
// be read, it has a typo, or a program is saving it in place (empty at first, then cut off).
func settingsSecretKeys(data []byte) (keys []string, whole bool) {
	var doc struct {
		Env map[string]any `json:"env"`
	}
	data = withoutBOM(data)
	if json.Unmarshal(data, &doc) != nil {
		return nil, false
	}
	return jsonSecrets(data, func(ptr string, v json.Token) bool {
		name := ""
		if at := strings.Split(ptr, "/"); len(at) > 2 && strings.EqualFold(at[1], "env") {
			name = at[2]
		}
		text, _ := v.(string)
		if n, ok := v.(json.Number); ok {
			text = n.String()
		}
		count := strings.HasSuffix(strings.ToLower(name), "tokens") && strings.Trim(text, "0123456789") == "" // MAX_THINKING_TOKENS
		return !count && secretEntry(name, text)
	}), true
}

// jsonSecretKeys walks a JSON document (.mcp.json) and returns the pointers of secret-looking
// members and strings.
func jsonSecretKeys(data []byte) []string {
	data = withoutBOM(data)
	if !json.Valid(data) {
		return nil
	}
	return jsonSecrets(data, func(ptr string, v json.Token) bool {
		s, ok := v.(string)
		if variableNames.MatchString(ptr) {
			return secretValue(s)
		}
		return ok && secretEntry(ptr[strings.LastIndexByte(ptr, '/')+1:], s)
	})
}

// withoutBOM is a text file without the byte order mark that some editors put first.
func withoutBOM(data []byte) []byte { return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) }

// jsonSecrets returns the pointers of the values in data that secret reports. data parses. Its tokens
// are read, so a member that is there twice is seen twice.
func jsonSecrets(data []byte, secret func(ptr string, v json.Token) bool) []string {
	var out []string
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var walk func(ptr string)
	walk = func(ptr string) {
		t, _ := d.Token()
		open, nested := t.(json.Delim)
		if !nested {
			if secret(ptr, t) {
				out = append(out, ptr)
			}
			return
		}
		for i := 0; d.More(); i++ {
			key := strconv.Itoa(i)
			if open == '{' {
				k, _ := d.Token()
				if key, _ = k.(string); secretValue(key) {
					key = "address" // no key path has it
				}
			}
			walk(jsonPointer(ptr, key))
		}
		_, _ = d.Token() // the bracket that closes it
	}
	walk("")
	sort.Strings(out)
	return slices.Compact(out)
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
			if secretValue(sec) { // [url "https://name:password@host/"]: the address is the name of the section, and stays out of the key path
				section, _, _ = strings.Cut(sec, ".")
				out = append(out, section+".url")
			}
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.Trim(strings.TrimSpace(value), `"`)
		hit := secretEntry(key, value) ||
			(key == "extraheader" && value != "") ||
			strings.Contains(strings.ToLower(value), "authorization:")
		if hit {
			if !plainName.MatchString(key) { // a line of a list: what stands before the "=" is no name
				key = "line"
			}
			out = append(out, section+"."+key)
		}
	}
	return out
}

// isClaudeSettings reports a project-level Claude settings file, or a copy that still has its name: a
// conflict copy, the file a program saves through, a backup (state.md §10.3).
func isClaudeSettings(p string) bool {
	b := baseOf(p)
	return strings.Contains(b, "settings") && strings.Contains(b, ".json") && strings.HasPrefix(baseOf(parentOf(p)), ".claude")
}

// references are the places where an agent puts in a variable or a file: the settings hold its name, not the secret. A value that
// stands in for a variable that is not set, as in ${NAME:-value}, is part of the file.
var references = regexp.MustCompile(`(?i:bearer +)?(?:\{(?:env|file):[^}"]*\}|\$\{(?:env:)?[^}":]*(?::-)?\}|\$[A-Z_][A-Z0-9_]*)`)

// agentSecretKeys is jsonSecretKeys for the project settings of agents, which put in what a reference names; some have comments.
func agentSecretKeys(data []byte) []string {
	return jsonSecretKeys(references.ReplaceAll(contract.PlainJSON(data), nil))
}

// variableNames are the places of Codex's settings that hold the name of a variable, whatever that is called.
var variableNames = regexp.MustCompile(`_env_var$|/env_http_headers/[^/]*$`)

// tomlSecretKeys is agentSecretKeys for .codex/config.toml. What does not parse is read by its lines.
func tomlSecretKeys(data []byte) (keys []string) {
	defer func() {
		if recover() != nil { // of the parser, over a file that anybody wrote
			keys = gitConfigSecretKeys(data)
		}
	}()
	var all map[string]any
	if _, err := toml.Decode(string(withoutBOM(data)), &all); err != nil {
		return gitConfigSecretKeys(data)
	}
	text, err := json.Marshal(all)
	if err != nil {
		return gitConfigSecretKeys(data)
	}
	return agentSecretKeys(text)
}

// agentSettings are the settings files in a project that the agents' profiles name, each with the scanner of its form. Claude's
// have a rule of their own (isClaudeSettings).
var agentSettings = func() map[string]func([]byte) []string {
	out := map[string]func([]byte) []string{}
	for _, p := range contract.AgentProfiles() {
		if p.Trust != nil {
			for _, f := range p.Trust.Files {
				for _, name := range f.Paths {
					if len(f.Keys) > 0 {
						out[name] = agentSecretKeys
					}
				}
			}
		}
		for _, name := range p.ProjectFiles.ForceInclude {
			if strings.HasSuffix(name, ".toml") {
				out[name] = tomlSecretKeys
			}
		}
	}
	return out
}()

// projectSecretScanner returns the scanner for files scanned for project_file_contains_secret: the agents' settings, and a
// git configuration, also a submodule's in .git/modules and a worktree's own.
func projectSecretScanner(p string) func([]byte) []string {
	b := conflictEnding.ReplaceAllString(baseOf(p), "")
	for _, name := range []string{b, baseOf(parentOf(p)) + "/" + b} {
		if scan := agentSettings[name]; scan != nil {
			return scan
		}
	}
	_, inner, _ := gitDirOf(p)
	switch {
	case b == ".mcp.json":
		return agentSecretKeys
	case inner != "" && (b == "config" || b == "config.worktree") && !strings.Contains("/"+inner, "/refs/"):
		return gitConfigSecretKeys
	}
	return nil
}
