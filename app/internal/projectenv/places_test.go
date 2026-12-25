//go:build !windows

package projectenv

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// An agent that started before the tools were there finds them, and gets all variables that Make names.
func TestThePlacesLeadToTheTools(t *testing.T) {
	w, n := mixed(t, t.TempDir())
	write(w)
	run := filepath.Join(w.Dir, "run")
	path, env := Places(w.Data, run, n)
	at := filepath.Join(run, "path", Key(w.Root))
	want := []string{filepath.Join(w.Root, "api/.venv/bin"), at + "/pnpm/.bin", at + "/node/bin", at + "/python/bin", at + "/go/bin"}
	if !slices.Equal(path, want) {
		t.Fatalf("places\n%s", strings.Join(path, "\n"))
	}
	r, err := Make(context.Background(), w.Machine, n, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range r.Env {
		if !slices.Contains(env, kv) {
			t.Errorf("%s is not among\n%s", kv, strings.Join(env, "\n"))
		}
	}
	for range 2 {
		if err := Link(run, n, r); err != nil {
			t.Fatal(err)
		}
	}
	find := func(name string) string {
		c := exec.Command("/bin/sh", "-c", "command -v "+name)
		c.Env = []string{"PATH=" + strings.Join(path, ":") + ":/usr/bin:/bin"}
		out, _ := c.Output()
		return strings.TrimSpace(string(out))
	}
	for name, in := range map[string]string{"node": "/node/bin/node", "pnpm": "/pnpm/.bin/pnpm", "go": "/go/bin/go"} {
		if got := find(name); got != at+in {
			t.Errorf("%s is %q", name, got)
		}
	}
	if got := find("python3"); got != want[0]+"/python3" && got != at+"/python/bin/python3" {
		t.Errorf("python3 is %q", got)
	}
	// Another version takes the place of the first; the machine's own takes none.
	r.Tools = slices.Clone(r.Tools)
	i := slices.IndexFunc(r.Tools, func(t Tool) bool { return t.Name == "node" })
	r.Tools[i].Bin = "/data/tools/node/20.0.0/bin"
	if err := Link(run, n, r); err != nil {
		t.Fatal(err)
	}
	if to, _ := os.Readlink(at + "/node"); to != "/data/tools/node/20.0.0" {
		t.Errorf("node leads to %q", to)
	}
	r.Tools[i].Bin = ""
	if err := Link(run, n, r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(at + "/node"); err == nil {
		t.Error("the machine's own node has a link")
	}
}

func TestPlacesOfEachManager(t *testing.T) {
	for m, want := range map[needs.Manager]string{needs.Npm: "npm_config_cache", needs.Pnpm: "npm_config_store_dir pnpm_config_store_dir npm_config_cache",
		needs.Yarn: "YARN_CACHE_FOLDER npm_config_cache", needs.Bun: "BUN_INSTALL_CACHE_DIR npm_config_cache", needs.Poetry: "POETRY_CACHE_DIR UV_PYTHON_INSTALL_DIR UV_CACHE_DIR",
		needs.Pipenv: "PIPENV_CACHE_DIR UV_PYTHON_INSTALL_DIR UV_CACHE_DIR", needs.GoMod: "GOMODCACHE"} {
		l := map[needs.Manager]needs.Language{needs.Poetry: needs.Python, needs.Pipenv: needs.Python, needs.GoMod: needs.Go}[m]
		if l == "" {
			l = needs.Node
		}
		_, env := Places("/data", "/run/lunafold", Needs{Root: t.TempDir(), Units: []needs.Unit{{Language: l, Manager: m}}})
		var names []string
		for _, kv := range env {
			name, _, _ := strings.Cut(kv, "=")
			names = append(names, name)
		}
		if got := strings.Join(names, " "); got != want {
			t.Errorf("%s: %s", m, got)
		}
	}
	if path, env := Places("/data", "/run/lunafold", Needs{Root: "/work/a"}); path != nil || env != nil {
		t.Errorf("a project without anything: %v %v", path, env)
	}
}
