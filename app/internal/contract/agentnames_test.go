package contract

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// agentNamesList says how many lines of each source file name an agent. A count may only go down.
const agentNamesList = "testdata/agent-names.txt"

var (
	// notGuarded are tests and their fakes, texts about the product, and what other people wrote.
	notGuarded    = regexp.MustCompile(`(^|/)(test|tests|testdata|fakes|e2e|examples|vendor|site|docs|fake-acp-agent)/|_test\.go$|\.(test|spec)\.tsx?$|^\.github/`)
	guardedSource = regexp.MustCompile(`\.(go|ts|tsx|js|mjs|sh|html|ya?ml)$|(^|/)(Dockerfile|Makefile)$`)
	slashComment  = regexp.MustCompile(`(^|\s)//.*|^\s*/?\*.*`)
	hashComment   = regexp.MustCompile(`(^|\s)#.*`)
)

// namesAgent reports whether a line of the file at p names an agent outside a comment. A file or folder named after a kind
// is that agent's own place.
func namesAgent(p, line string) bool {
	switch path.Ext(p) {
	case ".go", ".ts", ".tsx", ".js", ".mjs":
		line = slashComment.ReplaceAllString(line, "")
	case ".sh", ".yml", ".yaml", "":
		line = hashComment.ReplaceAllString(line, "")
	}
	line, p = strings.ToLower(line), strings.ToLower(p)
	return slices.ContainsFunc(shippedProfiles(), func(a AgentProfile) bool {
		return !strings.Contains(p, a.Kind) && (strings.Contains(line, a.Kind) || a.Kind == "claude" && strings.Contains(line, "anthropic"))
	})
}

// D-473: new code takes an agent's name from its profile. This fails when a source file gains a line that names one.
func TestAgentNames(t *testing.T) {
	root := filepath.Join(contractsDir, "..")
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files, which lists the source files: %v", err)
	}
	allowed := map[string]int{}
	old, err := os.ReadFile(agentNamesList)
	if err != nil && !updating() {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(old)) {
		var n int
		var p string
		if _, err := fmt.Sscan(line, &n, &p); err == nil {
			allowed[p] = n
		}
	}
	list := []string{"# Lines that name an agent, per source file (TestAgentNames, DECISIONS.md D-473). A count may only go down."}
	files := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	slices.Sort(files)
	for _, p := range files {
		if notGuarded.MatchString(p) || !guardedSource.MatchString(p) {
			continue
		}
		f, err := os.Open(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			continue // deleted, and not committed yet
		}
		var lines []string
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 16<<20)
		for n := 1; sc.Scan(); n++ {
			if namesAgent(p, sc.Text()) {
				lines = append(lines, fmt.Sprintf("%s:%d: %.160s", p, n, strings.TrimSpace(sc.Text())))
			}
		}
		f.Close()
		if err := sc.Err(); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		if len(lines) > 0 {
			list = append(list, fmt.Sprint(len(lines), " ", p))
		}
		if len(lines) > allowed[p] && !updating() {
			t.Errorf("%s names an agent on more lines (%d) than %s allows (%d):\n%s\nTake the name from the profile (AgentName, agentName), or put one agent's code in a file or folder named after its kind. If the line is right as it is, %s",
				p, len(lines), agentNamesList, allowed[p], strings.Join(lines[:min(len(lines), 12)], "\n"), updateHint)
		}
	}
	if updating() {
		if err := os.WriteFile(agentNamesList, []byte(strings.Join(list, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNamesAgent(t *testing.T) {
	for _, c := range []struct {
		path, line string
		want       bool
	}{
		{"router/src/x.ts", `if (agent !== "claude") throw e;`, true},
		{"router/src/x.ts", `throw e; // as Claude does`, false},
		{"router/src/x.ts", ` * Claude's own rule`, false},
		{"router/src/x.ts", `const docs = "https://code.claude.com";`, true},
		{"router/src/x.ts", `const name = agentName(kind);`, false},
		{"app/internal/runtime/engine/x.go", `env := "ANTHROPIC_API_KEY"`, true},
		{"app/internal/runtime/engine/x.go", `if kind == "opencode" {`, true},
		{"app/internal/runtime/runner/claude.go", `exec("claude")`, false},
		{"app/internal/agents/claude/x.go", `case "codex":`, true},
		{"machine/Dockerfile", `# Claude Code's files`, false},
		{"machine/Dockerfile", `RUN mkdir /etc/claude-code`, true},
	} {
		if got := namesAgent(c.path, c.line); got != c.want {
			t.Errorf("%s: %s: %v", c.path, c.line, got)
		}
	}
}
