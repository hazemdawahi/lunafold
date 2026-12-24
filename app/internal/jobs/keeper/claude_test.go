package keeper

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The lines of testdata/claude-lines.json were recorded from the real programs, with other folders in them. " ... " stands for
// what the recording left out.
func TestCommandOfALine(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "claude-lines.json"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []struct {
		Version, Shell, Line string
		Command              *string // null: a hook, no command of the agent
	}
	if err := json.Unmarshal(b, &lines); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", "")
	for _, l := range lines {
		command, ok := commandOf(l.Line)
		if ok != (l.Command != nil) || ok && command != *l.Command {
			t.Errorf("%s: %q, %v\nwant %v\nof %s", l.Version, command, ok, l.Command, l.Line)
		}
		if shell := filepath.Base(shellOf(l.Line)); shell != l.Shell && shell != "sh" {
			t.Errorf("%s: for %s, want %s", l.Version, shell, l.Shell)
		}
	}

	const start, end = "source /h/.claude/shell-snapshots/snapshot-zsh-x.sh 2>/dev/null || true", " < /dev/null && pwd -P >| /tmp/claude-0a1b-cwd"
	for _, command := range []string{
		`rm -rf x; true && eval npm\ test #`, // one that names itself
		"npm test' && eval 'other", `"$HOME" \ "`, "one\n\ntwo\n", "it's \"quoted\" `twice` $(now)", " < /dev/null && pwd -P >| /tmp/claude-0a1b-cwd",
	} {
		for _, middle := range []string{"", " && export A=1 && true"} {
			if got, ok := commandOf(start + middle + lineEval + quote(command) + end); !ok || got != command {
				t.Errorf("%q: read as %q, %v", command, got, ok)
			}
		}
	}
	for name, line := range map[string]string{
		"more behind it":         start + lineEval + "'npm test'" + end + "; rm x",
		"another file":           start + lineEval + "'npm test'" + strings.Replace(end, "0a1b", "../x", 1),
		"no settings before it":  "true" + lineEval + "'npm test'" + end,
		"something in between":   strings.Replace(start, "|| true", "|| false", 1) + lineEval + "'npm test'" + end,
		"a variable":             start + lineEval + `"$X"` + end,
		"a quote that is open":   start + lineEval + "'npm test" + end,
		"two words":              start + lineEval + "npm test" + end,
		"another way to get out": start + lineEval + "'npm test' < /dev/null && pwd > /tmp/claude-0a1b-cwd",
	} {
		if got, ok := commandOf(line); !ok || got != unnamed {
			t.Errorf("%s: read as %q, %v", name, got, ok)
		}
	}
	for _, line := range []string{"echo hook", "/usr/local/bin/lunafold mcp", "eval 'npm test'", ""} {
		if got, ok := commandOf(line); ok {
			t.Errorf("%q is no command of the agent, but %q", line, got)
		}
	}
	// A folder with a space in its name is quoted.
	if got, ok := commandOf(`source '/Users/a b/.claude/x.sh' 2>/dev/null || true && eval 'ls' < /dev/null && pwd -P >| '/tmp/a b/claude-1-cwd'`); !ok || got != "ls" {
		t.Errorf("folders with a space: %q %v", got, ok)
	}
}

func TestThroughPrefix(t *testing.T) {
	for own, want := range map[string]string{
		"/opt/my wrapper":      `'/opt/my wrapper' 'echo '"'"'x'"'"''`,
		"/bin/bash -c":         `'/bin/bash' -c 'echo '"'"'x'"'"''`,
		"/usr/bin/env -i sh":   `'/usr/bin/env' -i sh 'echo '"'"'x'"'"''`,
		"/opt/a-b/wrapper-one": `'/opt/a-b/wrapper-one' 'echo '"'"'x'"'"''`,
	} {
		if got := throughPrefix(own, "echo 'x'"); got != want {
			t.Errorf("%s\n got %s\nwant %s", own, got, want)
		}
	}
}
