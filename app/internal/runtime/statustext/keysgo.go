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
		instead := "${" + of + "}"
		switch path.Ext(first.path) {
		case ".toml": // Codex puts in no variable, and takes it by its name
			instead = `env_vars = ["` + of + `"]`
		case ".jsonc", ".json":
			if strings.HasPrefix(path.Base(first.path), "opencode") {
				instead = "{env:" + of + "}"
			}
		}
		line = first.file + " goes to all your machines with a key in it: " + Safe(name)
		if keys > 1 {
			line += " and " + Number(keys-1) + " more"
		}
		line += ". Write " + instead + " there instead, so that only the name goes. Then make a new key, since older versions keep this one."
	}
	if more := int64(len(files)) - 1; more > 0 {
		line += " The same is true of " + Count(more, "more file.", "more files.")
	}
	return line
}
