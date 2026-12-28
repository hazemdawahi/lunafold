package daemon

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
)

// hidden are the values in all environments that a shellEnv returned that no output of a job may show: a command keeps the one
// that it began with.
type hidden struct {
	mu     sync.Mutex
	values []string
}

func (h *hidden) hide(env []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, v := range store.EnvSecrets(env) {
		if !slices.Contains(h.values, v) {
			h.values = append(h.values, v)
		}
	}
}

// secrets returns them. The outputs of all jobs ask for them, so nobody waits here for a shell that is being asked.
func (h *hidden) secrets() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.values)
}

// sameName reports whether two names of variables are one. For Windows Path and PATH are.
func sameName(a, b string) bool {
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

// ours reports whether a variable is Lunafold's own.
func ours(name string) bool {
	const prefix = "LUNAFOLD_"
	return len(name) >= len(prefix) && sameName(name[:len(prefix)], prefix)
}

// agentKeys never reach a kept command (jobs.md §4).
var agentKeys = []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"}

// forCommand takes out what is Lunafold's or the agent's, and what is only true of the shell that was asked.
func forCommand(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		same := func(n string) bool { return sameName(n, name) }
		return ours(name) || slices.ContainsFunc(agentKeys, same) || slices.ContainsFunc([]string{"PWD", "OLDPWD", "SHLVL", "_"}, same)
	})
}

// valueOf is the last value of a name.
func valueOf(env []string, name string) string {
	for _, kv := range slices.Backward(env) {
		if n, v, ok := strings.Cut(kv, "="); ok && sameName(n, name) {
			return v
		}
	}
	return ""
}

// inFront puts folders before the PATH of env.
func inFront(env, folders []string) []string { return around(env, folders, nil) }

// around puts folders before and behind the PATH of env.
func around(env, before, behind []string) []string {
	if len(before)+len(behind) == 0 {
		return env
	}
	name, path := "PATH", slices.Clone(before)
	for _, kv := range env {
		if n, _, _ := strings.Cut(kv, "="); sameName(n, name) {
			name = n
		}
	}
	if old := valueOf(env, name); old != "" {
		path = append(path, old)
	}
	path = append(path, behind...)
	env = slices.DeleteFunc(env, func(kv string) bool { n, _, _ := strings.Cut(kv, "="); return sameName(n, name) })
	return append(env, name+"="+strings.Join(path, string(os.PathListSeparator)))
}

// forPC gives a command on a Windows PC its Python (jobs.md §13.7). In front of Path stands .venv\Scripts of its folder and of
// its project, there or not: the first half of a command can make it. Behind everything stands the condabin of a conda that
// Path does not have and that conda's own list names.
func forPC(env []string, home, folder, project string) []string {
	var before, behind []string
	for _, dir := range []string{folder, project} {
		dir = filepath.Join(dir, ".venv", "Scripts")
		if strings.Contains(dir, string(os.PathListSeparator)) {
			dir = `"` + dir + `"`
		}
		if !slices.Contains(before, dir) {
			before = append(before, dir)
		}
	}
	is := func(elem ...string) bool {
		st, err := os.Stat(filepath.Join(elem...))
		return err == nil && !st.IsDir()
	}
	if !slices.ContainsFunc(filepath.SplitList(valueOf(env, "PATH")), func(dir string) bool { return is(dir, "conda.exe") || is(dir, "conda.bat") }) {
		if list, err := os.Open(filepath.Join(home, ".conda", "environments.txt")); err == nil {
			defer list.Close()
			for lines := bufio.NewScanner(list); lines.Scan() && behind == nil; {
				if base := strings.TrimSpace(lines.Text()); filepath.IsAbs(base) && is(base, "condabin", "conda.bat") {
					behind = []string{filepath.Join(base, "condabin")}
				}
			}
		}
	}
	return around(env, before, behind)
}
