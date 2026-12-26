package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// uvEnv is what every call of uv here gets: its places on the volume, and no Python but its own ones.
func uvEnv(m machine.Machine) []string {
	return append(pythonEnv(m), "UV_PYTHON_PREFERENCE=only-managed", "UV_NO_PROGRESS=1")
}

func pythonEnv(m machine.Machine) []string {
	return append([]string{"UV_PYTHON_INSTALL_DIR=" + toolPath(m, "python")}, own(m, "UV_CACHE_DIR="+cache(m, "uv"))...)
}

var released = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

var venvVersion = regexp.MustCompile(`(?m)^version(?:_info)?\s*=\s*(3\.\d+)`)

// venvPython is the Python of a unit's .venv, "" when it has none: "3.12".
func venvPython(root string, u needs.Unit) string {
	if m := venvVersion.FindStringSubmatch(head(root, path.Join(u.Folder, ".venv/pyvenv.cfg"))); m != nil {
		return m[1]
	}
	return ""
}

// python gives a Python of uv that fits asked: of the first version in prefer that has one, else one that is here, else the
// newest. For a unit those are the one of its .venv, so that what is there stays, the one of its Dockerfile, and
// ProjectPython: what other projects have here does not change which one a project gets.
func python(ctx context.Context, m machine.Machine, asked string, prefer ...string) (t Tool, err error) {
	t = Tool{Name: "python", State: machine.There, Env: pythonEnv(m)}
	if _, read := needs.Fits(needs.Python, asked, ""); !read {
		asked = ""
		defer func() { t.Note = "The project's Python version could not be read, so Lunafold took " + t.Version + "." }()
	}
	have, err := pickPython(ctx, m, &t, asked, prefer...)
	if have || err != nil {
		return t, err
	}
	unlock, err := m.Lock(ctx, "tool-python")
	if err != nil {
		return Tool{}, err
	}
	defer unlock()
	if have, err = pickPython(ctx, m, &t, asked, prefer...); have || err != nil {
		return t, err
	}
	err = m.Do(ctx, machine.Command{Name: "tools", Dir: toolPath(m), Args: []string{"uv", "python", "install", "--no-bin", "--no-config", t.Version},
		Env: uvEnv(m), Limit: machine.ProjectToolLimitMs * time.Millisecond, Room: machine.ProjectToolRoomBytes})
	if err != nil {
		return Tool{}, errors.New(machine.Words(err))
	}
	t.State = machine.Made
	version := t.Version
	if have, err = pickPython(ctx, m, &t, version); err == nil && !have {
		err = fmt.Errorf("uv says that it installed %s, and it is not there", version)
	}
	return t, err
}

// Older is with, with the next older Python that the project allows, down to ProjectPythonOldest: for packages that do not
// build with the one that it has. nil says that there is none.
func Older(ctx context.Context, m machine.Machine, u needs.Unit, with []Tool) []Tool {
	last, minor, oldest := len(with)-1, 0, 0
	if m.Computer != nil {
		m = m.With(with[0].Bin) // uv (For)
	}
	_, _ = fmt.Sscanf(with[last].Version, "3.%d", &minor)
	_, _ = fmt.Sscanf(machine.ProjectPythonOldest, "3.%d", &oldest)
	if _, read := needs.Fits(needs.Python, u.Asked, ""); !read {
		u.Asked = ""
	}
	for minor--; minor >= oldest; minor-- {
		only := fmt.Sprintf("==3.%d.*", minor)
		t, err := python(ctx, m, strings.ReplaceAll(u.Asked, "||", ","+only+"||")+","+only)
		if fits, _ := needs.Fits(needs.Python, only, t.Version); err == nil && fits {
			return append(slices.Clone(with[:last]), t)
		}
	}
	return nil
}

// pickPython sets the version for asked, and Bin when it is here already.
func pickPython(ctx context.Context, m machine.Machine, t *Tool, asked string, prefer ...string) (here bool, err error) {
	out, err := m.Ask(ctx, machine.Command{Name: "tools", Dir: toolPath(m), Env: uvEnv(m),
		Args: []string{"uv", "python", "list", "--all-versions", "--no-config", "--output-format", "json"}})
	if err != nil {
		return false, errors.New(machine.Words(err))
	}
	var list []struct{ Key, Version, Variant, Implementation string }
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return false, fmt.Errorf("uv's list of versions could not be read: %w", err)
	}
	best, bestRank := "", -1
	for _, p := range list {
		if p.Implementation != "cpython" || p.Variant != "default" || !released.MatchString(p.Version) {
			continue
		}
		if fits, _ := needs.Fits(needs.Python, asked, p.Version); !fits {
			continue
		}
		rank, bin := 0, toolPath(m, "python", filepath.Base(p.Key), "bin")
		if ready(filepath.Join(bin, "python3")) {
			rank = 1
		}
		if i := slices.IndexFunc(prefer, func(v string) bool { return strings.HasPrefix(p.Version, v+".") }); i >= 0 {
			rank += 2 * (len(prefer) - i)
		}
		if rank > bestRank || rank == bestRank && compare(p.Version, best) > 0 {
			best, bestRank, t.Bin = p.Version, rank, ""
			if rank%2 == 1 {
				t.Bin = bin
			}
		}
	}
	if best == "" && released.MatchString(asked) { // uv has not every patch, and another one of the same minor version does as well
		return pickPython(ctx, m, t, asked[:strings.LastIndexByte(asked, '.')], prefer...)
	}
	if best == "" {
		return false, fmt.Errorf("uv has no Python %s for this system", machine.Line(asked))
	}
	t.Version = best
	return t.Bin != "", nil
}
