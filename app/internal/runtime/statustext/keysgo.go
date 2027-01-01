package statustext

import (
	"path"
	"regexp"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// KeyThatGoes is a key or a password in a file that goes along all the same (WarnProjectFileSecret).
type KeyThatGoes struct{ path, file, project, key string }

// KeyGoes reads that warning; ok is false for any other. in puts a path of the folder as the person knows it.
func KeyGoes(w contract.Warning, in func(string) string) (k KeyThatGoes, ok bool) {
	if w.Code != contract.WarnProjectFileSecret {
		return k, false
	}
	k.path, _ = w.Details["path"].(string)
	k.key, _ = w.Details["keyPath"].(string)
	k.file, k.project = in(k.path), in(gitFolder(k.path))
	return k, true
}

// variable is the name of an environment variable as people write them.
var variable = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// keyName is the name of the key at a key path (state.md §10.3): of "/mcpServers/a/args/1" it is args.
func keyName(at string) string {
	split := "."
	if strings.HasPrefix(at, "/") {
		split = "/"
	}
	parts := strings.Split(at, split)
	for i := len(parts) - 1; i >= 0; i-- {
		if strings.Trim(parts[i], "0123456789") != "" {
			return strings.NewReplacer("~1", "/", "~0", "~").Replace(parts[i])
		}
	}
	return at
}

// inServer is the place of a key in an MCP server of Codex: what it takes instead stands beside command or url, and with one that goes with
// the other of them it does not start.
var inServer = regexp.MustCompile(`^/mcp_servers/[^/]+/(env|http_headers|bearer_token|experimental_bearer_token)(?:/([A-Za-z_][A-Za-z0-9_-]*))?$`)

// byName is what to write for the key name at a key path of Codex's settings. of is a name for the variable.
func byName(at, name, of string) string {
	m, way := inServer.FindStringSubmatch(at), ""
	switch {
	case m == nil || (m[1] == "env" || m[1] == "http_headers") != (m[2] != ""):
		return "Take the key out of the file, and give it by an environment variable."
	case m[1] == "env":
		way = `env_vars = ["` + name + `"] beside command`
	case m[1] == "http_headers":
		way = `env_http_headers = { ` + name + ` = "` + of + `" } beside url`
	default:
		way = `bearer_token_env_var = "` + of + `" beside url`
	}
	return "Write " + way + " instead, so that only the name goes."
}

// KeysGo is the line about them, with the first file and how many more there are; "" for none. The files are in sync, and the line says
// what keeps the key at home. The hub's page has one for each (warningWords.ts).
func KeysGo(found []KeyThatGoes) string {
	if len(found) == 0 {
		return ""
	}
	first, keys, files := found[0], int64(0), map[string]bool{}
	for _, k := range found {
		files[k.path] = true
		if k.path == first.path {
			keys++
		}
	}
	var line string
	name := keyName(first.key)
	switch {
	case strings.Contains("/"+first.path, "/.git/"):
		line = "Git's settings of " + first.project + " have a password in them"
		if name == "url" || name == "pushurl" {
			line = "A Git address of " + first.project + " has a password in it"
		}
		line += ", and it goes to all your machines. Use SSH or a credential helper instead, then change the password."
	default:
		of := "API_KEY"
		if variable.MatchString(name) {
			of = name
		}
		way := "Write ${" + of + "} there instead, so that only the name goes."
		if path.Ext(first.path) == ".toml" { // Codex puts in no variable, and takes it by its name
			way = byName(first.key, name, of)
		} else if envInBraces(first.path) {
			way = "Write {env:" + of + "} there instead, so that only the name goes."
		}
		line = first.file + " goes to all your machines with a key in it: " + Safe(name)
		if keys > 1 {
			line += " and " + Number(keys-1) + " more"
		}
		line += ". " + way + " Then make a new key, since older versions keep this one."
	}
	if more := int64(len(files)) - 1; more > 0 {
		line += " The same is true of " + Count(more, "more file.", "more files.")
	}
	return line
}
