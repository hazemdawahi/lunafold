package setup

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/hazemdawahi/lunafold/app/internal/agents/toolentry"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// travels are the keys of config.toml that go to a server (D-751). Every other one stays on the computer, also one that
// Codex has only later.
var travels = []string{
	"model", "review_model",
	"model_reasoning_effort", "plan_mode_reasoning_effort", "model_reasoning_summary", "hide_agent_reasoning", "show_raw_agent_reasoning",
	"model_verbosity", "personality",
	"project_doc_fallback_filenames", "project_doc_max_bytes", "tool_output_token_limit",
	"tools", "mcp_servers",
}

// serverKeys are the keys of one MCP server that go. Not http_headers_helper, a program that prints a login, and not
// required: a server that lost its secret, or runs only on a Mac, would then keep Codex from starting.
var serverKeys = []string{
	"command", "args", "cwd", "env", "env_vars", "url", "http_headers", "env_http_headers", "bearer_token_env_var",
	"auth", "oauth", "oauth_resource", "scopes", "name", "enabled", "enabled_tools", "disabled_tools", "omit_tools_from",
	"tools", "default_tools_approval_mode", "supports_parallel_tool_calls", "startup_readiness", "startup_timeout_sec",
	"startup_timeout_ms", "tool_timeout_sec", "tool_input_schema_max_bytes",
}

var (
	word     = regexp.MustCompile(`[\w-]+`)
	onlyName = regexp.MustCompile(`^(?:hf_|npm_|pypi-|sk-)[a-z_-]*$`)
	variable = regexp.MustCompile(`^[A-Za-z_]\w*$`)
)

// plain is text in which the words that only begin like a token, as the script npm_publish.sh does, begin like none.
func plain(text string) string {
	return word.ReplaceAllStringFunc(text, func(w string) string { return onlyName.ReplaceAllString(w, "name") })
}

// isKey reports a name, of a server or a tool, that is a key itself. The tool hf_jobs is none: no token is that short.
func isKey(name string) bool { return len(name) >= 20 && agentstate.DetectSecret(plain(name)) != "" }

// holds reports whether a command or a rule holds a key, also one that only the words beside it give away.
func holds(text string) bool { return holdsKey("", plain(text)) }

// Sanitize is what of a file of List goes to a server, and the names of what stays. A config.toml or a rules file that
// Codex could not read either is an error and never goes: with the first a server's Codex does not start, with the
// other it has no rule at all. Every other file goes as it is.
func Sanitize(logicalPath string, data []byte) ([]byte, []contract.Redaction, error) {
	tree, rest, ok := split(logicalPath)
	c := &cleaner{file: rest}
	switch {
	case !ok:
		return nil, nil, contract.Errorf(contract.CodeNotSupported, "not a file of the Codex setup: %s", logicalPath)
	case logicalPath == configLP:
		in, err := parse(data)
		if err != nil {
			return nil, nil, err
		}
		out, err := encode(c.config(in))
		return out, c.items, err
	case tree == "rules":
		c.file = "rules/" + rest
		out, err := c.rules(string(data))
		if err != nil {
			return nil, nil, err
		}
		return []byte(out), c.items, nil
	}
	return data, nil, nil
}

// cleaner takes out what must not leave the computer, and keeps the names of it. No key is in one of its items.
type cleaner struct {
	file  string
	items []contract.Redaction
}

func (c *cleaner) add(at string, reason contract.RedactionReason) {
	if item := (contract.Redaction{File: c.file, KeyPath: at, Reason: reason}); !slices.Contains(c.items, item) {
		c.items = append(c.items, item)
	}
}

// pointer is the JSON pointer of key below at.
func pointer(at, key string) string {
	if isKey(key) {
		key, _ = agentstate.RedactText(key)
	}
	return at + "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(key)
}

func (c *cleaner) config(in map[string]any) map[string]any {
	out := map[string]any{}
	foreign := otherMaker(in) // the model is another maker's, too
	for _, key := range slices.Sorted(maps.Keys(in)) {
		at := pointer("", key)
		switch servers, isTable := in[key].(map[string]any); {
		case !slices.Contains(travels, key), foreign && slices.Contains(models, key), key == "mcp_servers" && !isTable:
			c.add(at, contract.RedactionDroppedKey)
		case key == "mcp_servers":
			out[key] = c.table(servers, at, c.server)
		default:
			out[key] = c.value(in[key], at)
		}
	}
	return out
}

// table is t with each value cleaned by clean, without those for which that is nil, and without a name that is a key.
func (c *cleaner) table(t map[string]any, at string, clean func(v any, at string) any) map[string]any {
	out := map[string]any{}
	for _, key := range slices.Sorted(maps.Keys(t)) {
		if isKey(key) {
			c.add(pointer(at, key), contract.RedactionSecretValue)
		} else if v := clean(t[key], pointer(at, key)); v != nil {
			out[key] = v
		}
	}
	return out
}

// list is table for a list.
func (c *cleaner) list(v any, at string, clean func(v any, at string) any) any {
	out := []any{}
	for i, el := range elements(v) {
		if el = clean(el, pointer(at, strconv.Itoa(i))); el != nil {
			out = append(out, el)
		}
	}
	return out
}

func elements(v any) []any {
	out, _ := v.([]any)
	if tables, ok := v.([]map[string]any); ok {
		for _, t := range tables {
			out = append(out, t)
		}
	}
	return out
}

// isLunafold reports Lunafold's own MCP server, which each computer has by itself: it never leaves one and never arrives
// (state.md §14.2), and nobody needs to hear of it.
func isLunafold(server any) bool {
	command, _ := table(server)["command"].(string)
	return toolentry.IsLunafold(command)
}

// server is one MCP server without its keys; nil when it stays on the computer. One with a key in its command, its
// arguments or its address does as a whole: without the key it would be another program.
func (c *cleaner) server(v any, at string) any {
	in, ok := v.(map[string]any)
	if !ok {
		c.add(at, contract.RedactionDroppedKey)
		return nil
	}
	if isLunafold(in) {
		return nil
	}
	if in, ok = c.address(in, at); !ok || holds(strings.Join(texts([]any{in["command"], in["args"], in["cwd"], in["url"]}), " ")) {
		c.add(at, contract.RedactionSecretValue)
		return nil
	}
	kept, noes := map[string]any{}, 0 // noes: how much of what can refuse a tool was taken out
	for _, key := range slices.Sorted(maps.Keys(in)) {
		at, before := pointer(at, key), len(c.items)
		v := in[key]
		entries, isTable := v.(map[string]any)
		switch {
		case !slices.Contains(serverKeys, key), !isTable && slices.Contains([]string{"env", "http_headers", "oauth", "env_http_headers"}, key):
			c.add(at, contract.RedactionDroppedKey)
			continue
		case key == "env", key == "http_headers", key == "oauth":
			v = c.variables(entries, at, key != "oauth")
		case key == "env_http_headers":
			v = c.table(entries, at, c.variable)
		case key == "env_vars":
			v = c.list(v, at, c.variable)
		case key == "bearer_token_env_var":
			v = c.variable(v, at)
		case key == "enabled_tools", key == "disabled_tools":
			v = c.list(v, at, c.name)
			noes += len(c.items) - before
		case key == "tools":
			v = c.value(v, at)
			noes += len(c.items) - before
		default:
			v = c.value(v, at)
		}
		if v != nil {
			kept[key] = v
		}
	}
	if noes > 0 {
		withoutApprovals(kept) // a tool that was refused must not run by a yes for all
	}
	return kept
}

// texts are the strings in v and in the lists in it.
func texts(v any) []string {
	if s, ok := v.(string); ok {
		return []string{s}
	}
	var out []string
	for _, el := range elements(v) {
		out = append(out, texts(el)...)
	}
	return out
}

// address is server without the login in its address: the whole user part, since a token can stand there without a
// password, and what its query calls a secret. It is false for an address in which nobody can say where the login ends.
func (c *cleaner) address(server map[string]any, at string) (map[string]any, bool) {
	s, _ := server["url"].(string)
	u, err := url.Parse(s)
	if err != nil {
		return server, false
	}
	if u.User != nil {
		u.User = nil
		s = u.String()
	}
	if s, _ = agentstate.StripURLCredentials(s); s != "" && s != server["url"] {
		c.add(pointer(at, "url"), contract.RedactionURLCredential)
		server = maps.Clone(server)
		server["url"] = s
	}
	return server, true
}

// variables is t without the entries whose name or value says that they are secret (state.md §14.1, step 2). all: also
// those that only both together give away (§13.7).
func (c *cleaner) variables(t map[string]any, at string, all bool) map[string]any {
	out := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(t)) {
		value, _ := t[name].(string)
		switch {
		case agentstate.IsCredentialVar(name):
			c.add(pointer(at, name), contract.RedactionCredentialVar)
		case agentstate.IsSecretName(name):
			c.add(pointer(at, name), contract.RedactionSecretName)
		case isKey(name), agentstate.DetectSecret(value) != "", all && holdsKey(name, value):
			c.add(pointer(at, name), contract.RedactionSecretValue)
		default:
			out[name] = t[name]
		}
	}
	return out
}

// variable is v when it is the name of a variable, or an entry of env_vars with one. A key can stand there by mistake.
func (c *cleaner) variable(v any, at string) any {
	name, ok := v.(string)
	if t := table(v); t != nil {
		name, ok = t["name"].(string)
	}
	if !ok || !variable.MatchString(name) || holds(name) {
		c.add(at, contract.RedactionSecretValue)
		return nil
	}
	return v
}

func (c *cleaner) name(v any, at string) any {
	if s, _ := v.(string); isKey(s) {
		c.add(at, contract.RedactionSecretValue)
		return nil
	}
	return v
}

// value cleans every string in v (state.md §14.2).
func (c *cleaner) value(v any, at string) any {
	switch v := v.(type) {
	case string:
		return c.text(v, at)
	case map[string]any:
		return c.table(v, at, c.value)
	case []any, []map[string]any:
		return c.list(v, at, c.value)
	}
	return v
}

func (c *cleaner) text(s, at string) string {
	s, cut := agentstate.StripURLCredentials(s)
	if cut {
		c.add(at, contract.RedactionURLCredential)
	}
	if agentstate.DetectSecret(plain(s)) != "" {
		s, _ = agentstate.RedactText(s)
		c.add(at, contract.RedactionSecretValue)
	}
	return s
}

// rules is a rules file without the comments and the rules that hold a key. Such a rule stays here as a whole: without
// the key it is one for a command that nobody types, and with its examples wrong Codex takes no rule at all. When one
// stays that asks or refuses, the yeses of the file stay, too: one of them could allow what it was there for.
func (c *cleaner) rules(text string) (string, error) {
	if !whole(text) {
		return "", errOpen
	}
	all := rulesOf(text)
	refused := slices.ContainsFunc(all, func(r rule) bool { return r.key != "" && !r.allows && holds(r.said) })
	var out, rest strings.Builder // rest is what is no rule by itself: names, conditions, functions
	at := 0
	for _, r := range all {
		out.WriteString(text[at:r.start])
		rest.WriteString(text[at:r.start])
		if at = r.end; holds(r.said) || refused && r.allows {
			c.add("", contract.RedactionSecretValue)
		} else {
			out.WriteString(r.text)
		}
	}
	rest.WriteString(text[at:])
	if holds(rest.String()) {
		return "", contract.Errorf(contract.CodeInvalidRequest, "a rules file has a key outside of a plain rule")
	}
	return out.String() + text[at:], nil
}

// parse reads a config.toml. Its errors hold a line number at most: the text of the parser's own can hold a value. A
// file with an empty key is one: beside it the parser drops values that Codex reads.
func parse(raw []byte) (out map[string]any, err error) {
	defer func() {
		if recover() != nil {
			out, err = nil, contract.Errorf(contract.CodeInvalidRequest, "config.toml cannot be read")
		}
	}()
	if len(raw) > contract.TrustFileMaxBytes || heavy(raw) {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "config.toml is too large")
	}
	out = map[string]any{}
	read, err := toml.Decode(string(raw), &out)
	if err != nil {
		where := ""
		if bad := (toml.ParseError{}); errors.As(err, &bad) {
			where = fmt.Sprintf(" (line %d)", bad.Position.Line)
		}
		return nil, contract.Errorf(contract.CodeInvalidRequest, "config.toml is no TOML%s", where)
	}
	if slices.ContainsFunc(read.Keys(), func(key toml.Key) bool { return slices.Contains(key, "") }) {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "config.toml has an empty key")
	}
	return out, nil
}

// heavy reports a file that can make the parser take more than trustParseMaxBytes of memory. It is trustHeavy of the
// package codex, which will import this one.
func heavy(raw []byte) bool {
	count := func(text []byte, mark string) int { return bytes.Count(text, []byte(mark)) }
	long, line := 0, 0 // the longest line, and the most dots in one
	for l := range bytes.Lines(raw) {
		long, line = max(long, len(l)), max(line, count(l, "."))
	}
	dots, braces, lists := count(raw, "."), count(raw, "{"), count(raw, "[")
	parts := min(dots+braces, 2*line+braces*(line+1))
	text := min(len(raw), (braces+2)*long)
	return (dots+braces+lists+count(raw, "="))*(30*parts+text)+3000*lists > contract.TrustParseMaxBytes
}

// encode writes a config.toml, its keys in order: the same settings are the same bytes.
func encode(v map[string]any) ([]byte, error) {
	var out bytes.Buffer
	enc := toml.NewEncoder(&out)
	enc.Indent = ""
	if err := enc.Encode(v); err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "config.toml cannot be written")
	}
	return append([]byte{}, out.Bytes()...), nil // not nil: a file without a setting is known, too
}
