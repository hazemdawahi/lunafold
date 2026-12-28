package keeper

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// What only Claude Code has: the form of the line that it gives its shell, its credentials, the name of the file that a
// command writes into, and how it calls the owner's own prefix.

// credentials are the agent's own keys. They end with the agent: neither the keeper nor the command gets them.
var credentials = []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"}

// unnamed is the command of a line whose form is not known. Nothing is compared with it.
const unnamed = "a command"

// Around the word that eval gets there stand (jobs.md §3 step 2):
//
//	source <file> 2>/dev/null || true[ && <anything>] && eval <word>[ < /dev/null] && pwd -P >| <folder>/claude-<hex>-cwd
const (
	lineStart  = "source "
	lineTrue   = " 2>/dev/null || true"
	lineEval   = " && eval "
	lineNoIn   = " < /dev/null"
	lineFolder = " && pwd -P >| "
)

var folderFile = regexp.MustCompile(`^claude-[0-9a-f]+-cwd$`)

// commandOf is the command as the agent wrote it, from the line that its shell gets. ok is false for a line that is no command
// of the agent: a hook, a tool server, a status line. The first eval counts, since a command could hold a second one.
func commandOf(line string) (command string, ok bool) {
	head, rest, ok := strings.Cut(line, lineEval)
	if !ok {
		return "", false
	}
	head, sources := strings.CutPrefix(head, lineStart)
	_, head, isFile := word(head)
	head, isTrue := strings.CutPrefix(head, lineTrue)
	command, rest, isWord := word(rest)
	rest, inFolder := strings.CutPrefix(strings.TrimPrefix(rest, lineNoIn), lineFolder)
	file, rest, isPath := word(rest)
	if !sources || !isFile || !isTrue || head != "" && !strings.HasPrefix(head, " && ") || !isWord || !inFolder || !isPath ||
		rest != "" || !folderFile.MatchString(filepath.Base(file)) {
		return unnamed, true
	}
	return command, true
}

// word reads the word at the beginning of s as a shell does: without its quotes, and what comes behind it. ok is false for one
// that only a shell itself can read, with a variable in it for example.
func word(s string) (text, rest string, ok bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case ' ', '\t', '\n', ';', '&', '|', '<', '>', '(', ')':
			return b.String(), s[i:], i > 0
		case '\'':
			end := strings.IndexByte(s[i+1:], c)
			if end < 0 {
				return "", "", false
			}
			b.WriteString(s[i+1 : i+1+end])
			i += end + 1
		case '"':
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '$' || s[i] == '`' {
					return "", "", false
				}
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`", s[i+1]) >= 0 {
					i++
				}
				b.WriteByte(s[i])
			}
			if i == len(s) {
				return "", "", false
			}
		case '\\':
			if i++; i == len(s) || s[i] == '\n' {
				return "", "", false
			}
			b.WriteByte(s[i])
		case '$', '`', '*', '?', '[', '{', '~':
			return "", "", false
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), "", s != ""
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

// shellOf is the shell that a line is for: each command begins with the file of the owner's shell settings, whose name has it.
// Hooks and tool servers are for bash.
func shellOf(line string) string {
	name := "bash"
	if file, ok := strings.CutPrefix(line, lineStart); ok {
		if file, _, _ = word(file); strings.HasPrefix(filepath.Base(file), "snapshot-zsh-") {
			name = "zsh"
		}
	}
	own := os.Getenv("SHELL")
	if programName(own) != name {
		own = name
	}
	for _, shell := range []string{own, name} {
		if path, err := exec.LookPath(shell); err == nil {
			return path
		}
	}
	return "/bin/sh"
}

// programName is the name of a program's file: on Windows bash is bash.exe.
func programName(path string) string { return strings.TrimSuffix(filepath.Base(path), ".exe") }

// throughPrefix is a line as the owner's own CLAUDE_CODE_SHELL_PREFIX gets it: Claude Code takes what follows the last space
// with a dash behind it for that program's arguments.
func throughPrefix(own, line string) string {
	if i := strings.LastIndex(own, " -"); i > 0 {
		return quote(own[:i]) + own[i:] + " " + quote(line)
	}
	return quote(own) + " " + quote(line)
}

// taskID is the agent's own id of a command, from the name of the file that the command writes into; "" when it is not known.
func taskID(file string) string {
	id, ok := strings.CutSuffix(filepath.Base(file), ".output")
	if !ok {
		return ""
	}
	return id
}
