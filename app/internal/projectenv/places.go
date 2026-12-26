package projectenv

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/tools"
)

// Key is the short name of the project at root in a folder that other projects share.
func Key(root string) string { return contract.SHA256Hex([]byte(root))[:16] }

// Places is what stands in front of an agent's PATH, and its variables, before the project of n is ready
// (contracts/environment.md §10.5): the .venv, then a place below run for each tool, which Link fills. A place that is not
// there yet costs nothing: the PATH goes on to the machine's own tool. data is the folder of the volume.
func Places(data, run string, n Needs) (path, env []string) {
	var pythons []string
	for _, u := range n.Units {
		if u.Language == needs.Python {
			pythons = append(pythons, u.Folder)
		}
	}
	if slices.Contains(pythons, "") {
		pythons = []string{""}
	}
	if len(pythons) == 1 {
		// A ":" in the name of a folder would put a part of it on the PATH, any folder of the project.
		if at := filepath.Join(n.Root, filepath.FromSlash(pythons[0]), ".venv", "bin"); !strings.Contains(at, string(filepath.ListSeparator)) {
			path = append(path, at)
		}
	}
	var managers, languages []string
	add := func(to *[]string, name, bin string) {
		if at := filepath.Join(links(run, n.Root), name, bin); !slices.Contains(*to, at) {
			*to = append(*to, at)
		}
	}
	for _, u := range n.Units {
		switch u.Manager {
		case needs.Pnpm, needs.Yarn, needs.Bun:
			add(&managers, string(u.Manager), ".bin")
		case needs.Poetry, needs.Pipenv:
			add(&managers, string(u.Manager), "bin")
		}
		add(&languages, string(u.Language), "bin")
		for _, kv := range tools.Env(machine.Machine{Data: data}, n.Root, u) {
			if !slices.Contains(env, kv) {
				env = append(env, kv)
			}
		}
	}
	return slices.Concat(path, managers, languages), env
}

func links(run, root string) string { return filepath.Join(run, "path", Key(root)) }

// Link puts the tools of r into the places of Places: a link to the folder that holds the tool's own bin, since a Python
// looks for its library beside it. A tool that is the machine's own gets none. run is a folder that the agents' user cannot
// write to.
func Link(run string, n Needs, r Result) error {
	dir := links(run, n.Root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var failed error
	for _, t := range r.Tools {
		at := filepath.Join(dir, t.Name)
		if t.Bin == "" {
			if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
				failed = cmp.Or(failed, err)
			}
			continue
		}
		to := filepath.Dir(t.Bin)
		if now, err := os.Readlink(at); err == nil && now == to {
			continue
		}
		_ = os.Remove(at + ".new")
		err := os.Symlink(to, at+".new")
		if err == nil {
			err = os.Rename(at+".new", at) // in one step: an agent may look a program up now
		}
		failed = cmp.Or(failed, err)
	}
	return failed
}

// Linked are the folders of the tools that Link gave the project at root, for a PATH: its managers', then its languages'.
// whole is false when nothing was linked for it yet, or when one leads nowhere any more.
func Linked(run, root string) (dirs []string, whole bool) {
	entries, err := os.ReadDir(links(run, root))
	whole = err == nil
	var languages []string
	for _, e := range entries {
		at, bin, to := filepath.Join(links(run, root), e.Name()), "bin", &dirs
		switch e.Name() {
		case string(needs.Node), string(needs.Python), string(needs.Go):
			to = &languages
		case string(needs.Pnpm), string(needs.Yarn), string(needs.Bun), "uv":
			bin = ".bin"
		}
		if _, err := os.Stat(filepath.Join(at, bin)); err != nil {
			whole = false
			continue
		}
		*to = append(*to, filepath.Join(at, bin))
	}
	return append(dirs, languages...), whole
}
