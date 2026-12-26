// Package tools gets the Node, Python, Go and package manager that a project asks for, below <Data>/tools
// (contracts/environment.md §4). Each is fetched once for all projects, checked, and used as the agents' user.
package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// Tool is one that stands ready.
type Tool struct {
	Name    string // "node", "python", "go", "pnpm", "yarn", "bun", "poetry", "pipenv"; "uv" on a computer
	Version string // exact
	// Bin is the folder to put on the PATH, "" when the PATH has the tool already.
	Bin string
	// Env are variables that every later call needs, the agent's too, such as the place of a cache.
	Env   []string
	State machine.State // Made or There
	// Note is a sentence for the agent, such as a range that could not be read; often "".
	Note string
}

// For returns the tools of a unit of the project at root in the order of the PATH, the language's own last: Node; Python;
// Go; or a manager and Node; on a computer uv before a Python. What the project's scripts could change is not trusted: a tool's sum is checked when it is
// fetched, and only then. An error names the tool that is missing and leaves nothing half made.
func For(ctx context.Context, m machine.Machine, root string, u needs.Unit) ([]Tool, error) {
	ctx, stop := context.WithTimeoutCause(ctx, machine.ProjectToolLimitMs*time.Millisecond, errSlow)
	defer stop()
	if _, err := m.UserFolder("tools", 0o755); err != nil {
		return nil, err
	}
	dir, err := machine.Folder(root, u.Folder)
	if err != nil {
		return nil, err
	}
	var t Tool
	var before []Tool
	if m.Computer != nil && u.Language == needs.Python { // a server has the image's uv
		uv, err := uv(ctx, m)
		if err != nil {
			return nil, fmt.Errorf("uv: %w", err)
		}
		before, m = []Tool{uv}, m.With(uv.Bin)
	}
	switch u.Language {
	case needs.Node:
		t, err = node(ctx, m, u.Asked)
	case needs.Python:
		t, err = python(ctx, m, u.Asked, venvPython(root, u), u.Hint, machine.ProjectPython)
	case needs.Go:
		t, err = golang(ctx, m, dir, u.Asked)
	default:
		return nil, fmt.Errorf("projectenv: unknown language %q", u.Language)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", title(u.Language), err)
	}
	var with Tool
	switch u.Manager {
	case needs.Pnpm, needs.Yarn, needs.Bun:
		with, err = fromRegistry(ctx, m, root, u)
	case needs.Poetry, needs.Pipenv:
		with, err = fromPyPI(ctx, m, root, u)
	default:
		return append(before, t), nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", u.Manager, err)
	}
	return append(before, with, t), nil
}

var errSlow = fmt.Errorf("it did not come in %d minutes", machine.ProjectToolLimitMs/60_000)

func title(l needs.Language) string {
	return map[needs.Language]string{needs.Node: "Node", needs.Python: "Python", needs.Go: "Go"}[l]
}

func toolPath(m machine.Machine, parts ...string) string {
	return filepath.Join(append([]string{m.Data, "tools"}, parts...)...)
}

// cache is the place of a manager's store.
func cache(m machine.Machine, manager string) string { return toolPath(m, "cache", manager) }

// own is a variable that moves a manager's store there: none on a person's computer, whose own installs go on with the same one.
func own(m machine.Machine, kv string) []string {
	if m.Computer != nil {
		return nil
	}
	return []string{kv}
}

// exact is a version that may stand in an address and in a path.
var exact = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

func compare(a, b string) int { return semver.Compare("v"+a, "v"+b) }

// versions are those of a tool that stand ready, the newest first: program is a file that each has.
func versions(m machine.Machine, name, program string) []string {
	entries, _ := os.ReadDir(toolPath(m, name))
	var out []string
	for _, e := range entries {
		if exact.MatchString(e.Name()) && ready(toolPath(m, name, e.Name(), program)) {
			out = append(out, e.Name())
		}
	}
	slices.SortFunc(out, func(a, b string) int { return compare(b, a) })
	return out
}

// ready says whether a program is there.
func ready(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}
