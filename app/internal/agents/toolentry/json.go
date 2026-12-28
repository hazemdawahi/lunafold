package toolentry

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/setupmerge"
)

// The settings of Claude Code: mcpServers.lunafold in ~/.claude.json.

const jsonServers = "mcpServers"

var errForm = errors.New("not the settings of an agent")

// jsonServersOf are the MCP servers in text; nil: it has no object for them.
func jsonServersOf(text []byte) (servers map[string]json.RawMessage, err error) {
	if len(bytes.TrimSpace(text)) == 0 {
		return nil, nil
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(text, &root); err != nil {
		return nil, err
	}
	raw, there := root[jsonServers]
	if !there {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &servers); err != nil || servers == nil {
		return nil, errForm
	}
	return servers, nil
}

func jsonCommand(text []byte) (command string, there bool, err error) {
	servers, err := jsonServersOf(text)
	raw, there := servers[server]
	if err != nil || !there {
		return "", false, err
	}
	var one map[string]any
	_ = json.Unmarshal(raw, &one) // one that is no object is not Lunafold's
	command, _ = one["command"].(string)
	return command, true, nil
}

// jsonSpec lets setupmerge change nothing but the entry: every other value is one that stays as it is in the file. only: of
// the entry nothing but this key.
func jsonSpec(only string) setupmerge.Spec {
	at := []string{jsonServers, server, only}
	return setupmerge.Spec{
		Units: map[string]func(any, any) bool{"/" + jsonServers + "/" + server: nil},
		Own: func(p []string, _ any) bool {
			for i := range min(len(p), len(at)) {
				if at[i] != "" && p[i] != at[i] {
					return true
				}
			}
			return false
		}}
}

func jsonPut(text []byte, command string) (next []byte, made string, err error) {
	servers, err := jsonServersOf(text)
	if err != nil {
		return nil, "", err
	}
	only := ""
	if _, there := servers[server]; there {
		only = "command"
	} else if servers == nil {
		made = madeServers
	}
	type entry struct {
		Type    string   `json:"type"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	var with bytes.Buffer
	enc := json.NewEncoder(&with)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err = enc.Encode(map[string]map[string]entry{jsonServers: {server: {"stdio", command, []string{"mcp"}}}}); err != nil {
		return nil, "", err
	}
	if len(bytes.TrimSpace(text)) == 0 {
		return append(bytes.TrimSpace(with.Bytes()), text...), madeText, nil
	}
	next, err = setupmerge.WriteBack(text, with.Bytes(), jsonSpec(only))
	return next, made, err
}

func jsonTake(text []byte, made string) ([]byte, error) {
	servers, err := jsonServersOf(text)
	if err != nil {
		return nil, err
	}
	if made == "" && len(servers) == 1 { // the empty object was there before the entry, and WriteBack takes an empty one out
		from, to, err := jsonServersAt(text)
		if err != nil {
			return nil, err
		}
		return slices.Concat(text[:from], []byte("{}"), text[to:]), nil
	}
	next, err := setupmerge.WriteBack(text, []byte("{}"), jsonSpec(""))
	if rest, empty := bytes.CutPrefix(next, []byte("{}")); empty && (made == madeText || made == madeFile) {
		next = rest
	}
	return next, err
}

// jsonServersAt is where the object of the MCP servers stands in text.
func jsonServersAt(text []byte) (from, to int, err error) {
	dec := json.NewDecoder(bytes.NewReader(text))
	if _, err := dec.Token(); err != nil {
		return 0, 0, err
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return 0, 0, err
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return 0, 0, err
		}
		if key == jsonServers {
			to = int(dec.InputOffset())
			return to - len(raw), to, nil
		}
	}
	return 0, 0, errForm
}
