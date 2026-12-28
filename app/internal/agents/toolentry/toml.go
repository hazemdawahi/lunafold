package toolentry

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"

	"github.com/BurntSushi/toml"
)

// The settings of Codex: the table [mcp_servers.lunafold] in ~/.codex/config.toml. No library writes TOML with the comments and
// the order of the file, so the lines of the table are put in and taken out as text. Then the new text is read again: when
// it does not say what the old one says with the entry, or without it, the file stays as it is.

const tomlServers = "mcp_servers"

var tomlPath = []string{tomlServers, server}

func tomlParse(text []byte) (all map[string]any, err error) {
	all, _, err = tomlDecode(text)
	return all, err
}

func tomlDecode(text []byte) (all map[string]any, keys []toml.Key, err error) {
	defer func() {
		if recover() != nil {
			all, keys, err = nil, nil, errForm
		}
	}()
	all = map[string]any{}
	read, err := toml.Decode(string(text), &all)
	return all, read.Keys(), err
}

func tomlCommand(text []byte) (command string, there bool, err error) {
	all, err := tomlParse(text)
	if err != nil {
		return "", false, err
	}
	servers, ok := all[tomlServers].(map[string]any)
	if _, is := all[tomlServers]; is && !ok {
		return "", false, errForm
	}
	entry, there := servers[server]
	one, _ := entry.(map[string]any)
	command, _ = one["command"].(string)
	return command, there, nil
}

// lineEnd is the line end of text's first line.
func lineEnd(text []byte) string {
	if i := bytes.IndexByte(text, '\n'); i > 0 && text[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// commandLine is a line of a table that says its command.
var commandLine = regexp.MustCompile(`(?m)^([ \t]*command[ \t]*=[ \t]*)("(?:[^"\\\n]|\\.)*"|'[^'\n]*')`)

func tomlPut(text []byte, command string) (next []byte, made string, err error) {
	want, err := tomlParse(text)
	if err != nil {
		return nil, "", err
	}
	word, err := json.Marshal(command) // a string of JSON is one of TOML too
	if err != nil {
		return nil, "", err
	}
	servers, _ := want[tomlServers].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
		want[tomlServers] = servers
	}
	if one, there := servers[server].(map[string]any); there {
		one["command"] = command
		for _, p := range ours(text) {
			if at := commandLine.FindSubmatchIndex(text[p.start:p.end]); len(p.path) == 2 && at != nil {
				next = slices.Concat(text[:p.start+at[4]], word, text[p.start+at[5]:])
			}
		}
		return next, "", says(next, want)
	}
	if closed(text) {
		return nil, "", errForm
	}
	servers[server] = map[string]any{"command": command, "args": []any{"mcp"}}
	nl := lineEnd(text)
	lines := "[mcp_servers.lunafold]" + nl + "command = " + string(word) + nl + `args = ["mcp"]`
	switch {
	case len(text) == 0:
		lines += nl
	case text[len(text)-1] == '\n':
		lines = nl + lines + nl
	default: // the last line has no end, and the new last one gets none either
		lines = nl + nl + lines
	}
	next = append(bytes.Clone(text), lines...)
	return next, "", says(next, want)
}

func tomlTake(text []byte, _ string) ([]byte, error) {
	want, err := tomlParse(text)
	if err != nil {
		return nil, err
	}
	servers, _ := want[tomlServers].(map[string]any)
	delete(servers, server)
	next := bytes.Clone(text)
	nl := []byte(lineEnd(text))
	for _, p := range slices.Backward(ours(text)) {
		before := next[:p.start]
		if above := bytes.TrimSuffix(before, nl); bytes.HasSuffix(above, []byte("\n")) {
			before = above // the empty line that tomlPut wrote above the table
		}
		if p.end == len(text) && text[p.end-1] != '\n' {
			before = bytes.TrimSuffix(before, nl)
		}
		next = slices.Concat(before, next[p.end:])
	}
	return next, says(next, want)
}

// says is an error when text does not say what want does. An empty table of servers is as good as none.
func says(text []byte, want map[string]any) error {
	is, err := tomlParse(text)
	if err != nil {
		return err
	}
	for _, all := range []map[string]any{is, want} {
		if servers, ok := all[tomlServers].(map[string]any); ok && len(servers) == 0 {
			delete(all, tomlServers)
		}
	}
	if !reflect.DeepEqual(is, want) {
		return errForm
	}
	return nil
}

// part is a table of a TOML file: its header and the lines below it, up to the last one that is neither empty nor a comment.
type part struct {
	path       []string
	start, end int
}

func tomlParts(text []byte) (parts []part) {
	at := 0
	for line := range bytes.Lines(text) {
		start := at
		at += len(line)
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		if path := header(line); path != nil {
			parts = append(parts, part{path, start, at})
		} else if n := len(parts); n > 0 {
			parts[n-1].end = at
		}
	}
	return parts
}

// ours are the table of the entry and those below it, where Codex keeps what the person said of a tool.
func ours(text []byte) []part {
	return slices.DeleteFunc(tomlParts(text), func(p part) bool {
		return len(p.path) < 2 || !slices.Equal(p.path[:2], tomlPath) || !begins(text, p)
	})
}

// begins reports whether p is a table: a line of a longer text looks like one too, and what stands before that is no TOML.
func begins(text []byte, p part) bool {
	_, err := tomlParse(text[:p.start])
	return err == nil
}

// closed reports that the servers stand above the first table, as in mcp_servers = { x = {} }. TOML allows no table for one more
// of them then: Codex could not read its settings, and the parser here does not say so.
func closed(text []byte) bool {
	parts := tomlParts(text)
	first := slices.IndexFunc(parts, func(p part) bool { return begins(text, p) })
	if first >= 0 {
		text = text[:parts[first].start]
	}
	all, _ := tomlParse(text)
	return all[tomlServers] != nil
}

// header is the path in a line that begins a table, or nil. A line of a text or a list that looks like one is found out by
// says.
func header(line []byte) []string {
	if line[0] != '[' {
		return nil
	}
	_, keys, err := tomlDecode(line)
	if err != nil || len(keys) == 0 {
		return nil
	}
	return keys[len(keys)-1]
}
