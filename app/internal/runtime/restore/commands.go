package restore

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Do is what a command does with a database.
type Do string

const (
	Up    Do = "up -d"
	Logs  Do = "logs"
	Stop  Do = "stop"
	Check Do = "config -q" // Compose reads the files, says what is wrong with them and starts nothing
)

// Compose are databases of a Compose file, for the command that their owner types.
type Compose struct {
	Home     string
	Files    []string // absolute, in Compose's order: the first one's folder is the project's
	Services []string
}

// found are the names that Compose finds by itself.
var found = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// Command can be copied and runs in any folder; "" when it cannot be shown as it is.
func (c Compose) Command(do Do) string {
	dir := filepath.Dir(c.Files[0])
	words := []string{"docker compose"}
	if len(c.Files) > 1 || !slices.Contains(found, filepath.Base(c.Files[0])) {
		for _, f := range c.Files {
			name, err := filepath.Rel(dir, f)
			if err != nil {
				return ""
			}
			words = append(words, "-f "+quoted(name))
		}
	}
	words = append(words, string(do))
	if do != Check {
		for _, s := range c.Services {
			words = append(words, quoted(s))
		}
	}
	return copyable("cd " + inHome(c.Home, dir) + " && " + strings.Join(words, " "))
}

// Supabase starts it in dir, the project's folder: with npx when it is one of the project's packages. install is the name of
// Homebrew's formula when the program is not here, "" else.
func Supabase(home, dir string, npx bool, install string) string {
	start := "supabase start"
	if npx {
		start, install = "npx "+start, ""
	}
	if install != "" {
		install = "brew install " + install + " && "
	}
	return copyable(install + "cd " + inHome(home, dir) + " && " + start)
}

const dockerCask = "docker-desktop"

// Docker opens Docker on this computer: app says that Docker Desktop is here, brew that Homebrew is and no Docker at all. ""
// when no command does.
func Docker(app, brew bool) string {
	switch {
	case app:
		return "open -a Docker"
	case brew:
		return "brew install --cask " + dockerCask + " && open -a Docker"
	}
	return ""
}

// inHome is a folder for a shell, with "~" for the home folder.
func inHome(home, dir string) string {
	if rel, err := filepath.Rel(home, dir); err == nil && filepath.IsLocal(rel) {
		if rel == "." {
			return "~"
		}
		return "~/" + quoted(filepath.ToSlash(rel))
	}
	return quoted(dir)
}

// A word with "=" in front is a program's path to zsh.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./@%+:,][A-Za-z0-9_./@%+=:,-]*$`)

// quoted is a word that no shell reads in another way, and that no program takes for an option.
func quoted(word string) string {
	if strings.HasPrefix(word, "-") {
		word = "./" + word
	}
	if plainWord.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
