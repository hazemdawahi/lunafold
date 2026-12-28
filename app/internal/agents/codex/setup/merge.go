package setup

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Joins reports whether a server joins the file with its own copy: the two that Codex writes an "always allow" into.
func Joins(logicalPath string) bool { return logicalPath == configLP || logicalPath == rulesLP }

// Merge is a server's new copy of a file: synced is what the computer has, local what stands on the server, and base the
// synced text that local was last joined with, nil when none is known (D-752, state.md §14.6). What only the server has
// or changed stays, what the base has and synced has no more was taken back on the computer, and a no of either side
// counts. Without a base nobody knows whose a yes is, so none of the server's own stays. The same input gives the same
// bytes. A synced file that Codex could not read is an error: the server keeps its own.
func Merge(logicalPath string, synced, local, base []byte) ([]byte, error) {
	switch logicalPath {
	case configLP:
		return mergeConfig(synced, local, base)
	case rulesLP:
		return mergeRules(string(synced), string(local), base)
	}
	return synced, nil
}

// WithoutRules is the stored text of a joined file without what allows something, for a computer whose own copy is gone or
// cannot be read (state.md §13.7). What asks or refuses stays.
func WithoutRules(logicalPath string, stored []byte) ([]byte, error) {
	switch logicalPath {
	case configLP:
		all, err := parse(stored)
		if err != nil {
			return nil, err
		}
		for _, server := range table(all, "mcp_servers") {
			withoutApprovals(server)
		}
		return encode(all)
	case rulesLP:
		return mergeRules("", string(stored), nil)
	}
	return stored, nil
}

// table is the table at keys below v; nil, which reads as an empty one, when there is none.
func table(v any, keys ...string) map[string]any {
	t, _ := v.(map[string]any)
	for _, key := range keys {
		t, _ = t[key].(map[string]any)
	}
	return t
}

// approve is the approval mode in which a tool runs without a question.
const approve = "approve"

// withoutApprovals takes out of an MCP server what lets its tools run without a question.
func withoutApprovals(server any) {
	s := table(server)
	if s["default_tools_approval_mode"] == approve {
		delete(s, "default_tools_approval_mode")
	}
	for _, tool := range table(s, "tools") {
		if t := table(tool); t["approval_mode"] == approve {
			delete(t, "approval_mode")
		}
	}
}

// models are the keys that name a model of the maker in model_provider.
var models = []string{"model", "review_model"}

func otherMaker(config map[string]any) bool {
	maker, set := config["model_provider"]
	return set && maker != "openai"
}

func mergeConfig(synced, local, base []byte) ([]byte, error) {
	theirs, err := parse(synced)
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(table(theirs, "mcp_servers"), func(_ string, server any) bool { return isLunafold(server) })
	own, _ := parse(local) // one that nobody can read counts as none: Codex does not start with it either
	var was map[string]any
	if base != nil {
		was, _ = parse(base)
	}
	if was == nil {
		for _, server := range table(own, "mcp_servers") {
			withoutApprovals(server)
		}
	}
	if otherMaker(own) { // which does not have the computer's model
		for _, key := range models {
			delete(theirs, key)
			delete(was, key)
		}
	}
	out, servers := join(theirs, own, was), map[string]any{}
	maps.Copy(servers, table(theirs, "mcp_servers"))
	for name, server := range table(own, "mcp_servers") {
		before := table(was, "mcp_servers", name)
		if there := table(servers, name); there != nil {
			servers[name] = joinServer(there, table(server), before)
		} else if before == nil {
			servers[name] = server
		}
	}
	if out["mcp_servers"] = servers; len(servers) == 0 {
		delete(out, "mcp_servers")
	}
	return encode(out)
}

// join is the computer's table with what only the server has or changed. What both changed is the computer's.
func join(theirs, own, was map[string]any) map[string]any {
	out := map[string]any{}
	maps.Copy(out, theirs)
	for key, mine := range own {
		now, there := theirs[key]
		old, before := was[key]
		if t := table(mine); t != nil && (!there || table(now) != nil) {
			if t = join(table(now), t, table(old)); there || !before || len(t) > 0 {
				out[key] = t
			}
		} else if there == before && (!there || alike(now, old)) {
			out[key] = mine
		}
	}
	return out
}

// alike reports whether two values say the same.
func alike(a, b any) bool {
	x, xerr := json.Marshal(a)
	y, yerr := json.Marshal(b)
	return xerr == nil && yerr == nil && bytes.Equal(x, y)
}

// joinServer is one MCP server out of the computer's and the server's own of that name. was is nil when nobody knows
// that they are one and the same: then only the same program gets what stands beside the server's own, such as a token.
func joinServer(theirs, own, was map[string]any) map[string]any {
	keys := []string{"command", "args", "url"} // the program, which is one value
	program := func(server map[string]any) (all []any) {
		for _, key := range keys {
			all = append(all, server[key])
		}
		return all
	}
	out := maps.Clone(theirs)
	if was != nil || alike(program(theirs), program(own)) {
		from := theirs
		if (own["command"] != nil || own["url"] != nil) && alike(program(theirs), program(was)) {
			from = own
		}
		out = join(theirs, own, was)
		for _, key := range keys {
			if out[key] = from[key]; from[key] == nil {
				delete(out, key)
			}
		}
		unmix(out)
	}

	same := alike(program(out), program(own))
	decide := func(key string, path ...string) {
		said := func(server map[string]any) string {
			word, _ := table(server, path...)[key].(string)
			return word
		}
		if m := mode(said(theirs), said(own), said(was), same); m == "" {
			delete(table(out, path...), key)
		} else {
			made(out, path...)[key] = m
		}
	}
	decide("default_tools_approval_mode")
	for tool := range table(own, "tools") {
		decide("approval_mode", "tools", tool)
	}
	maps.DeleteFunc(table(out, "tools"), func(_ string, tool any) bool { return len(table(tool)) == 0 })
	if len(table(out, "tools")) == 0 {
		delete(out, "tools")
	}

	if theirs["enabled"] == false || own["enabled"] == false && was["enabled"] != false {
		out["enabled"] = false
	}
	off := texts(theirs["disabled_tools"])
	for _, tool := range texts(own["disabled_tools"]) {
		if !slices.Contains(off, tool) && !slices.Contains(texts(was["disabled_tools"]), tool) {
			off = append(off, tool)
		}
	}
	if len(off) > 0 {
		out["disabled_tools"] = off
	}
	if theirs["enabled_tools"] != nil && own["enabled_tools"] != nil {
		on, old := []string{}, texts(was["enabled_tools"])
		for _, tool := range texts(theirs["enabled_tools"]) {
			if slices.Contains(texts(own["enabled_tools"]), tool) || was["enabled_tools"] != nil && !slices.Contains(old, tool) {
				on = append(on, tool)
			}
		}
		out["enabled_tools"] = on
	}
	return out
}

// made is the table at keys below t, a new one where there is none.
func made(t map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		if table(t, key) == nil {
			t[key] = map[string]any{}
		}
		t = table(t, key)
	}
	return t
}

// mode is the approval mode of a tool, "" for none. A yes of the server's own counts where the computer says nothing,
// and for the same program only. Of two other words the stricter one does, as in Codex (McpToolApproval::restrict_to).
func mode(theirs, own, was string, same bool) string {
	switch {
	case own == "" || own == was || own == theirs || own == approve && (theirs != "" || !same):
		return theirs
	case theirs == "" || theirs == approve || own == approve:
		return own
	}
	return "prompt" // auto and writes each ask for something that the other does not
}

// unmix takes out of an MCP server the keys that go with the other kind of program: with one of them Codex does not start.
func unmix(server map[string]any) {
	other := []string{"args", "cwd", "env", "env_vars"}
	if server["command"] != nil {
		other = []string{"url", "auth", "bearer_token", "bearer_token_env_var", "http_headers", "env_http_headers", "http_headers_helper", "oauth", "oauth_resource"}
	}
	for _, key := range other {
		delete(server, key)
	}
}

// mergeRules puts the server's own rules around the computer's: what allows before them, and what asks, forbids or
// narrows after them. Codex takes the last network rule for a host, the last list of a program's files, and the
// strictest of the others.
func mergeRules(synced, local string, base []byte) ([]byte, error) {
	if !whole(synced) {
		return nil, errOpen
	}
	known := map[string]bool{"": true}
	for _, r := range append(rulesOf(synced), rulesOf(string(base))...) {
		known[r.key] = true
	}
	var before, after strings.Builder
	for _, r := range rulesOf(local) {
		if known[r.key] || r.allows && base == nil {
			continue
		}
		known[r.key] = true
		if r.allows {
			before.WriteString(r.text + "\n")
		} else {
			after.WriteString(r.text + "\n")
		}
	}
	if after.Len() > 0 && synced != "" && !strings.HasSuffix(synced, "\n") {
		synced += "\n"
	}
	return []byte(before.String() + synced + after.String()), nil
}

// errOpen: Codex takes no rule at all, from no file, when one file has a call or a string that never ends.
var errOpen = contract.Errorf(contract.CodeInvalidRequest, "a rules file has a bracket or a string without an end")

// calls are what a rules file can say. host_executable names the files that count as a program: it allows nothing.
var calls = []string{"prefix_rule", "network_rule", "host_executable"}

// rule is one call of a rules file that means the same in another file, or a comment beside them, which has no key. Two
// with the same key are the same rule.
type rule struct {
	start, end int
	text, key  string
	said       string // its words and its comments, where a key can stand
	allows     bool
}

// rulesOf are the rules of a rules file: calls at the start of a line that hold only written-out values. One that uses
// a name of its file would make the other file one that Codex cannot read.
func rulesOf(text string) []rule {
	var out []rule
	var call []token
	depth, notes := 0, "" // notes are the comments inside a call
	end := func() {
		if r, ok := ruleOf(text, call); ok {
			r.said += notes
			out = append(out, r)
		}
		call, notes = nil, ""
	}
	for _, t := range scan(text) {
		switch t.kind {
		case 'w':
			if depth > 0 && text[t.start-1] == '\n' && slices.Contains(calls, text[t.start:t.end]) {
				depth = 0 // Codex runs a call in a list, too, and one after a bracket without an end must not be lost
				end()
			}
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '\\':
			continue
		case '#':
			said := text[t.start:t.end]
			if depth > 0 {
				notes += " " + said
				continue
			}
			end()
			out = append(out, rule{start: t.start, end: t.end, text: said, said: said})
			continue
		case '\n':
			if depth <= 0 {
				depth = 0
				end()
			}
			continue
		}
		call = append(call, t)
	}
	end()
	return out
}

func ruleOf(text string, call []token) (rule, bool) {
	word := func(t token) string { return text[t.start:t.end] }
	if len(call) < 3 || call[1].kind != '(' || call[0].start > 0 && text[call[0].start-1] != '\n' || !slices.Contains(calls, word(call[0])) {
		return rule{}, false
	}
	name, r := word(call[0]), rule{start: call[0].start, end: call[len(call)-1].end}
	place := map[string]int{"prefix_rule": 1, "network_rule": 2}[name] // of the decision, when it is not named
	var key []string
	depth, at := 0, r.start
	argument, label, decision := 0, "", ""
	for i := 0; i < len(call); i++ {
		t, next := call[i], token{}
		if i+1 < len(call) {
			next = call[i+1]
		}
		switch t.kind {
		case '(', '[':
			depth++
		case ')', ']':
			if depth--; depth == 0 && i != len(call)-1 {
				return rule{}, false
			}
		case ',':
			if depth == 1 {
				argument, label = argument+1, ""
			}
		case '=', '+':
		case 'w':
			if next.kind == '=' {
				label = word(t)
			} else if i > 0 && !slices.Contains([]string{"True", "False", "None"}, word(t)) {
				return rule{}, false
			}
		case '"':
			said := text[t.from:t.to]
			if place == 0 && depth == 2 && !strings.HasPrefix(said, "/") { // the path of a Windows PC is an error elsewhere
				r.text += text[at:t.start]
				if at = t.end; next.kind == ',' {
					at = next.end
					i++
				}
				continue
			}
			if depth == 1 && (label == "decision" || label == "" && place > 0 && argument == place) {
				decision += said
			}
			r.said += said + " "
		default:
			return rule{}, false
		}
		key = append(key, word(t))
	}
	r.text += text[at:r.end]
	r.key, r.allows = strings.Join(key, " "), place > 0 && (decision == "" || decision == "allow")
	return r, depth == 0
}

// token is a piece of a rules file, which is written in Starlark. Its kind is '"' for a string, whose characters are
// from:to, '#' for a comment, 'w' for a word or a number, '\\' for the end of a line that goes on in the next one, 0 for
// what cannot be read, as a string without an end, and else the character itself.
type token struct {
	kind                 byte
	start, end, from, to int
}

// scan takes a rules file apart. Spaces are left out.
func scan(s string) []token {
	var out []token
	for i := 0; i < len(s); {
		t := token{kind: s[i], start: i}
		quote := i
		if s[i] == 'r' {
			quote++ // r"C:\x"
		}
		switch {
		case s[i] == ' ' || s[i] == '\t' || s[i] == '\r':
			i++
			continue
		case s[i] == '#':
			i = lineEnd(s, i)
		case s[i] == '\\':
			if n := len(s[i+1:]) - len(strings.TrimPrefix(strings.TrimPrefix(s[i+1:], "\r"), "\n")); n > 0 {
				i += n
			} else {
				t.kind = 0
			}
			i++
		case quote < len(s) && (s[quote] == '"' || s[quote] == '\''):
			mark := s[quote : quote+1]
			if long := strings.Repeat(mark, 3); strings.HasPrefix(s[quote:], long) {
				mark = long
			}
			t.kind, t.from = 0, quote+len(mark)
			for i = t.from; i < len(s) && (len(mark) == 3 || s[i] != '\n'); i++ {
				if s[i] == '\\' {
					i++
				} else if strings.HasPrefix(s[i:], mark) {
					t.kind, t.to = '"', i
					i += len(mark)
					break
				}
			}
			if t.kind == 0 { // the lines after it can hold rules still
				i = lineEnd(s, quote)
			}
		case wordByte(s[i]):
			t.kind = 'w'
			for i < len(s) && wordByte(s[i]) {
				i++
			}
		default:
			i++
		}
		t.end = i
		out = append(out, t)
	}
	return out
}

// lineEnd is where the line ends that i stands in.
func lineEnd(s string, i int) int {
	if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
		return i + n
	}
	return len(s)
}

// whole reports whether every bracket and string of a rules file has an end, and its last line is no half one.
func whole(text string) bool {
	depth, last := 0, byte('\n')
	for _, t := range scan(text) {
		switch last = t.kind; t.kind {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case 0:
			return false
		}
		if depth < 0 {
			return false
		}
	}
	return depth == 0 && last != '\\'
}

func wordByte(c byte) bool {
	return c == '_' || c >= 0x80 || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
