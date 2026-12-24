//go:build !windows

package needs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// tree makes a project of files by path; a path that ends in "/" is a folder.
func tree(t testing.TB, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, text := range files {
		full := filepath.Join(dir, p)
		if strings.HasSuffix(p, "/") {
			if err := os.MkdirAll(full, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// fromDisk gives the values of the environment files in dir, as the caller of Look will.
func fromDisk(t testing.TB, dir string) func(file, name string) (string, bool) {
	files := map[string][][2]string{}
	return func(file, name string) (string, bool) {
		if strings.HasPrefix(file, "/") || strings.Contains(file, "..") {
			t.Errorf("Look asked for %s", file)
		}
		all, ok := files[file]
		if !ok {
			b, _ := os.ReadFile(filepath.Join(dir, file))
			all = readEnv(b)
			files[file] = all
		}
		for _, v := range slices.Backward(all) {
			if v[0] == name {
				return v[1], true
			}
		}
		return "", false
	}
}

func lookIn(t testing.TB, dir string) Needs {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	n, err := Look(context.Background(), root, fromDisk(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	if n.Root != dir {
		t.Fatalf("Root is %s", n.Root)
	}
	return n
}

func lookAt(t testing.TB, files map[string]string) Needs {
	t.Helper()
	return lookIn(t, tree(t, files))
}

func same(t testing.TB, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

// unit is a unit in one line: folder, language, version asked, file, manager, its version, lock file.
func unit(u Unit) string {
	return fmt.Sprintf("%s %s %q %s %s@%s %s", path.Join(".", u.Folder), u.Language, u.Asked, u.AskedIn, u.Manager, u.ManagerVersion, u.Lock)
}

func units(n Needs) (all []string) {
	for _, u := range n.Units {
		all = append(all, unit(u))
	}
	return all
}

// service is a service in one line with its password, which only a test may show.
func service(s Service) string {
	return strings.TrimSpace(fmt.Sprintf("%s:%d %s/%s/%s asked=%s %v (%s)", s.Kind, s.Port, s.User, string(s.Password), s.Database, s.Asked, s.Extensions, s.From))
}

func databases(n Needs) (all []string) {
	for _, s := range n.Services {
		all = append(all, service(s))
	}
	return all
}

func others(n Needs) string {
	var b strings.Builder
	for _, f := range n.Other {
		fmt.Fprintf(&b, "%s: %s\n", f.In, f.What)
	}
	return b.String()
}

const pg = "postgresql://app:pw@localhost:5432/app"

// The odd projects, each with what must be found and a piece of what must be said ("" for silence).
func TestOddProjects(t *testing.T) {
	const pkg = `{"dependencies":{"a":"1"}}`
	for _, c := range []struct {
		name  string
		files map[string]string
		units []string
		says  string
	}{
		{"only a README", map[string]string{"README.md": "# Hello"}, nil, ""},
		{"empty", nil, nil, ""},
		{"no lock", map[string]string{"package.json": pkg}, []string{`. node ""  npm@ `}, ""},
		{"two locks", map[string]string{"package.json": pkg, "yarn.lock": "", "package-lock.json": "{}"}, []string{`. node ""  yarn@ yarn.lock`},
			"package-lock.json: The folder has several lock files, so Lunafold uses yarn"},
		{"a named manager without its lock", map[string]string{"package.json": `{"packageManager":"pnpm@10.4.1+sha512.ab12"}`, "yarn.lock": ""},
			[]string{`. node ""  pnpm@10.4.1 `}, "yarn.lock: package.json names pnpm"},
		{"a manager by a range", map[string]string{"package.json": `{"packageManager":"pnpm@latest"}`}, []string{`. node ""  pnpm@ `}, ""},
		{"an unknown manager", map[string]string{"package.json": `{"packageManager":"vlt@1.0.0"}`, "bun.lock": ""}, []string{`. node ""  bun@ bun.lock`},
			"package.json: It names a package manager"},
		{"devEngines", map[string]string{"package.json": `{"devEngines":{"runtime":[{"name":"deno","version":"2"},{"name":"node","version":"^22"}],"packageManager":{"name":"yarn","version":"4.6.0"}}}`},
			[]string{`. node "^22" package.json yarn@4.6.0 `}, ""},
		{"volta", map[string]string{"package.json": `{"volta":{"node":"20.9.0","npm":"10.1.0","yarn":"1.22.19"},"engines":{"node":">=18"}}`},
			[]string{`. node "20.9.0" package.json yarn@1.22.19 `}, ""},
		{"a broken package.json", map[string]string{"package.json": `{"dependencies":`, "packages/a/package.json": pkg}, nil, "package.json: Lunafold could not read this file"},
		{"fields of a wrong kind", map[string]string{"package.json": `{"engines":["node >= 0.8"],"packageManager":7,"devEngines":"x","volta":null}`}, []string{`. node ""  npm@ `}, ""},
		{"a byte order mark", map[string]string{"package.json": "\ufeff{\"engines\":{\"node\":\"16 || 18\"}}"}, []string{`. node "16 || 18" package.json npm@ `}, ""},
		{"a monorepo", map[string]string{"package.json": `{"workspaces":["apps/*","!apps/own"]}`, "package-lock.json": "{}", ".nvmrc": "v22.11.0\n",
			"apps/web/package.json": pkg, "apps/own/package.json": pkg, "apps/own/yarn.lock": ""},
			[]string{`. node "v22.11.0" .nvmrc npm@ package-lock.json`, `apps/own node "v22.11.0" .nvmrc yarn@ apps/own/yarn.lock`}, ""},
		{"a lock file left behind in a workspace", map[string]string{"package.json": `{"workspaces":{"packages":["apps/*"]}}`, "yarn.lock": "", "apps/web/package.json": pkg, "apps/web/package-lock.json": "{}"},
			[]string{`. node ""  yarn@ yarn.lock`}, "apps/web/package-lock.json: The folder belongs to the workspace above it"},
		{"a package that no workspace takes in", map[string]string{"package.json": `{}`, "pnpm-lock.yaml": "", "pnpm-workspace.yaml": "packages: ['apps/*']\n", "apps/web/package.json": pkg, "tools/package.json": pkg},
			[]string{`. node ""  pnpm@ pnpm-lock.yaml`}, "tools/package.json: It has no lock file and is in no workspace"},
		{"a workspace that cannot be read", map[string]string{"package.json": `{}`, "pnpm-lock.yaml": "", "pnpm-workspace.yaml": "packages: &a ['apps/*']\n", "x/package.json": pkg},
			[]string{`. node ""  pnpm@ pnpm-lock.yaml`}, ""},
		{"no lock, and scripts that call a manager", map[string]string{"package.json": `{"scripts":{"dev":"run-s db && pnpm next"},"engines":{"npm":">=10"}}`}, []string{`. node ""  pnpm@ `}, ""},
		{"no lock, and a workspace of pnpm", map[string]string{"package.json": `{}`, "pnpm-workspace.yaml": ""}, []string{`. node ""  pnpm@ `}, ""},
		{"no lock, and settings of bun", map[string]string{"package.json": `{}`, "bunfig.toml": ""}, []string{`. node ""  bun@ `}, ""},
		{"no lock, and engines", map[string]string{"package.json": `{"engines":{"npm":"please-use-yarn","yarn":">=1.22"}}`}, []string{`. node ""  yarn@ `}, ""},
		{"a folder of its own without a lock", map[string]string{"package.json": pkg, "tools/package.json": pkg, "esm/package.json": `{"type":"module"}`},
			[]string{`. node ""  npm@ `}, "tools/package.json: It has no lock file"},
		{"no unit at the top", map[string]string{"web/package.json": pkg, "api/requirements.txt": "flask"},
			[]string{`api python ""  pip@ `, `web node ""  npm@ `}, ""},
		{"node_modules in the sources", map[string]string{"package.json": pkg, "src/node_modules/x/package.json": pkg, "src/node_modules/yarn.lock": "", "node_modules/y/package.json": pkg},
			[]string{`. node ""  npm@ `}, ""},
		{"lts names", map[string]string{"package.json": pkg, ".nvmrc": "# ours\n\nlts/Jod # why\n"}, []string{`. node "lts/jod" .nvmrc npm@ `}, ""},
		{"a version nobody can read", map[string]string{"package.json": `{"engines":{"node":">=20"}}`, ".nvmrc": "system"}, []string{`. node ">=20" package.json npm@ `},
			".nvmrc: Lunafold could not read the version of node"},
		{"asdf", map[string]string{"package.json": pkg, "setup.py": "", ".tool-versions": "# x\nnodejs 22.1.0 20.0.0\npython 3.12.1\n"},
			[]string{`. node "22.1.0" .tool-versions npm@ `, `. python "3.12.1" .tool-versions pip@ `}, ""},
		{"mise", map[string]string{"package.json": pkg, "setup.py": "", ".mise.toml": "[tools]\nnode = ['22', '20']\npython = {version = \"3.12\"}\n"},
			[]string{`. node "22" .mise.toml npm@ `, `. python "3.12" .mise.toml pip@ `}, ""},
		{"Python 3.14", map[string]string{"pyproject.toml": "[project]\nname = 'a'\nrequires-python = \">=3.14\"\n"}, []string{`. python ">=3.14" pyproject.toml uv@ `}, ""},
		{"a pyproject for tools only", map[string]string{"pyproject.toml": "[tool.ruff]\nline-length = 100\n"}, nil, ""},
		{"a broken pyproject", map[string]string{"pyproject.toml": "[project\n", "a/setup.py": ""}, nil, "pyproject.toml: Lunafold could not read"},
		{"poetry", map[string]string{"pyproject.toml": "[tool.poetry]\nname='a'\n[tool.poetry.dependencies]\npython = '^3.11'\n",
			"poetry.lock": "# This file is automatically @generated by Poetry 2.1.3 and should not be changed by hand.\n"},
			[]string{`. python "^3.11" pyproject.toml poetry@2.1.3 poetry.lock`}, ""},
		{"poetry without a lock", map[string]string{"pyproject.toml": "[tool.poetry]\nname='a'\n"}, []string{`. python ""  poetry@ `}, ""},
		{"a project whose packages are poetry's", map[string]string{"pyproject.toml": "[project]\nname='a'\ndynamic=['version','dependencies']\n[tool.poetry.dependencies]\nrich='*'\n"},
			[]string{`. python ""  poetry@ `}, ""},
		{"pipenv", map[string]string{"Pipfile": "[packages]\nflask = \"*\"\n[requires]\npython_version = \"3.11\"\n", "Pipfile.lock": "{}", "uv.lock": ""},
			[]string{`. python "3.11" Pipfile uv@ uv.lock`}, "Pipfile.lock: The folder has several lock files, so Lunafold uses uv"},
		{"setup.py", map[string]string{"setup.py": "setup(name='a', python_requires = '>=3.8')", ".python-version": "\n"}, []string{`. python ">=3.8" setup.py pip@ `}, ""},
		{"a uv workspace", map[string]string{"pyproject.toml": "[tool.uv.workspace]\nmembers=['backend']\n", "uv.lock": "", "backend/pyproject.toml": "[project]\nname='b'\n"},
			[]string{`. python ""  uv@ uv.lock`}, ""},
		{"Go with a toolchain", map[string]string{"go.mod": "module a\n\ngo 1.27.0\n\ntoolchain go1.27.5\n", "go.sum": ""}, []string{`. go "1.27.5" go.mod go@ go.sum`}, ""},
		{"Go with an older toolchain", map[string]string{"go.mod": "module a\n\ngo 1.27.5\n\ntoolchain default\n"}, []string{`. go "1.27.5" go.mod go@ `}, ""},
		{"a go.work", map[string]string{"go.work": "go 1.26\n\nuse (\n\t./a\n\t../out\n)\n", "a/go.mod": "module a\n", "b/go.mod": "module b\n\ngo 1.21\n"},
			[]string{`. go "1.26" go.work go@ `, `b go "1.21" b/go.mod go@ `}, "go.work: It uses a module outside"},
		{"a broken go.work", map[string]string{"go.work": "use (", "a/go.mod": "module a\n"}, nil, "go.work: Lunafold could not read"},
		{"a broken go.mod", map[string]string{"go.mod": "modul a"}, nil, "go.mod: Lunafold could not read"},
		{"other languages", map[string]string{"Cargo.toml": "", "x/Gemfile": "", "environment.yml": "name: x\ndependencies:\n  - python\n", ".devcontainer/devcontainer.json": "{}"}, nil,
			"Cargo.toml: The project has a part in Rust"},
		{"PDM", map[string]string{"pyproject.toml": "[project]\nname='a'\n", "pdm.lock": ""}, []string{`. python ""  uv@ `}, "pdm.lock: The project has packages locked by PDM"},
		{"a uv.lock left behind in a workspace", map[string]string{"pyproject.toml": "[tool.uv.workspace]\nmembers=['pkgs/*']\nexclude=['pkgs/old']\n", "uv.lock": "", "pkgs/a/pyproject.toml": "[project]\nname='a'\n", "pkgs/a/uv.lock": "",
			"pkgs/old/pyproject.toml": "[project]\nname='o'\n", "pkgs/old/uv.lock": ""},
			[]string{`. python ""  uv@ uv.lock`, `pkgs/old python ""  uv@ pkgs/old/uv.lock`}, "pkgs/a/uv.lock: The folder belongs to the workspace above it"},
		{"Python without a list of packages", map[string]string{"train.py": "import torch"}, nil, "The project has Python files and no list of the packages"},
		{"a local Supabase", map[string]string{"package.json": pkg, "supabase/config.toml": ""}, []string{`. node ""  npm@ `}, "supabase/config.toml: The project uses a Supabase of its own"},
		{"a client of Postgres and no address", map[string]string{"go.mod": "module a\n\ngo 1.27.0\n\nrequire github.com/lib/pq v1.10.9\n"}, []string{`. go "1.27.0" go.mod go@ `},
			"go.mod: The project has a client of Postgres, github.com/lib/pq, and no file says"},
		{"projects in the folder", map[string]string{"package.json": pkg, "one/.git/HEAD": "ref: x", "one/package.json": pkg, "two/.git": "gitdir: /x/.git/worktrees/two", "two/package.json": pkg,
			"module/.git": "gitdir: ../.git/modules/module", "module/package.json": pkg, "module/yarn.lock": "", "empty/.git/hooks/x": "", "empty/package.json": pkg, "empty/yarn.lock": ""},
			[]string{`. node ""  npm@ `, `empty node ""  yarn@ empty/yarn.lock`, `module node ""  yarn@ module/yarn.lock`}, ": The folder has other projects in it, and Lunafold prepares each when a session starts there: one, two."},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := lookAt(t, c.files)
			same(t, "units", units(n), c.units)
			if said := others(n); c.says == "" && said != "" || !strings.Contains(said, c.says) {
				t.Errorf("said %q, want %q", said, c.says)
			}
			if len(n.Services) > 0 || len(n.Missing) > 0 || n.Setup {
				t.Errorf("found %v %v %v", n.Services, n.Missing, n.Setup)
			}
		})
	}
}

func TestReads(t *testing.T) {
	n := lookAt(t, map[string]string{
		"package.json": `{}`, "pnpm-lock.yaml": "", "pnpm-workspace.yaml": "packages:\n  - 'apps/**'\n", ".npmrc": "", "apps/b/package.json": "{}", "apps/a/package.json": "{}",
		"api/requirements.txt": "-r base.txt # x\nflask\n--requirement=../gone.txt\n-r ../../out.txt\n-c limits.txt\n", "api/base.txt": "-r requirements.txt\n", "api/dev-requirements.txt": "",
		"go.work": "go 1.27.5\n\nuse ./cmd\n", "cmd/go.mod": "module c\n", "cmd/go.sum": "", "go.work.sum": "",
	})
	want := map[string][]string{
		". node":     {".npmrc", "apps/a/package.json", "apps/b/package.json", "package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml"},
		"api python": {"api/requirements.txt", "api/dev-requirements.txt", "api/base.txt"},
		". go":       {"cmd/go.mod", "cmd/go.sum", "go.work", "go.work.sum"},
	}
	for _, u := range n.Units {
		key := path.Join(".", u.Folder) + " " + string(u.Language)
		same(t, key, u.Reads, want[key])
		delete(want, key)
	}
	if len(want) > 0 {
		t.Errorf("no unit for %v", want)
	}
}

func TestTheManagersVersion(t *testing.T) {
	for _, c := range []struct {
		files map[string]string
		want  [3]string // the version, its hash, the range
	}{
		{map[string]string{"package.json": `{"packageManager":"yarn@4.12.0+sha224.953c8233f7a92884"}`}, [3]string{"4.12.0", "sha224.953c8233f7a92884"}},
		{map[string]string{"package.json": `{"packageManager":"pnpm@9"}`}, [3]string{2: "9"}},
		{map[string]string{"package.json": `{"packageManager":"pnpm@^9.1"}`}, [3]string{2: "^9.1"}},
		{map[string]string{"package.json": `{"packageManager":"pnpm@9.1.0","engines":{"pnpm":">=9"}}`}, [3]string{"9.1.0"}},
		{map[string]string{"package.json": `{"engines":{"pnpm":">=8 <10","yarn":"1"}}`, "pnpm-lock.yaml": ""}, [3]string{2: ">=8 <10"}},
		{map[string]string{"package.json": `{"devEngines":{"packageManager":{"name":"bun","version":"^1.2"}}}`}, [3]string{2: "^1.2"}},
		{map[string]string{"package.json": `{"packageManager":"yarn@4.12.0+sha224.953c"}`, "yarn.lock": "", ".yarnrc.yml": "nodeLinker: node-modules\n\nyarnPath: .yarn/releases/yarn-3.6.4.cjs\n"}, [3]string{"3.6.4"}},
		{map[string]string{"package.json": `{}`, "yarn.lock": "", ".yarnrc": "# x\nyarn-path \"./.yarn/releases/yarn-1.22.10.js\"\n"}, [3]string{"1.22.10"}},
		{map[string]string{"package.json": `{"engines":{"yarn":"^1.22"}}`, "yarn.lock": "", ".yarnrc.yml": "yarnPath: bin/yarn.js\n"}, [3]string{2: "^1.22"}},
	} {
		u := lookAt(t, c.files).Units[0]
		same(t, fmt.Sprint(c.files), [3]string{u.ManagerVersion, u.ManagerHash, u.ManagerAsked}, c.want)
	}
}

// The Python that a project's image has is a hint, and no version that it asks for.
func TestTheImagesPython(t *testing.T) {
	for _, c := range []struct{ name, text, want string }{
		{"Dockerfile", "FROM node:22 AS web\nFROM --platform=$BUILDPLATFORM python:3.12-slim AS app\nFROM python:3.9\n", "3.12"},
		{"Dockerfile", "ARG PYTHON_VERSION=3.11.4\nFROM python:${PYTHON_VERSION}-slim\n", "3.11"},
		{"Dockerfile", "FROM python:${V:-3.10}\n", "3.10"},
		{"api.Dockerfile", "from ghcr.io/astral-sh/uv:python3.13-bookworm-slim\n", "3.13"},
		{"docker/Dockerfile", "FROM docker.io/library/python:3.12@sha256:ab\n", "3.12"},
		{"runtime.txt", "python-3.11.9\n", "3.11"},
		{"Dockerfile", "FROM python:latest\nFROM\n\\\n", ""},
		{"notes.txt", "FROM python:3.12\n", ""},
	} {
		n := lookAt(t, map[string]string{c.name: c.text, "api/requirements.txt": "flask", "api/Dockerfile": "FROM nginx\n"})
		if u := n.Units[0]; u.Hint != c.want || u.Asked != "" {
			t.Errorf("%s: asked %q, hint %q, want %q", c.text, u.Asked, u.Hint, c.want)
		}
	}
}

func TestWhatAWorkspaceTakesIn(t *testing.T) {
	for _, c := range []struct {
		patterns string
		in, out  string
	}{
		{"packages/*", "packages/a", "packages/a/b packages apps/a"},
		{"./packages/*/", "packages/a", "packages/a/b"},
		{"packages/**", "packages/a packages/a/b", "apps/a"},
		{"**", "a a/b", ""},
		{"apps/** !apps/old/**", "apps/a", "apps/old apps/old/x"},
		{"{apps,packages}/*-web", "apps/a-web packages/b-web", "apps/a docs/a-web"},
		{"a? a.b", "ab a.b", "a abc axb"},
		{"apps/[ab]", "apps/a anything", ""}, // not read, so it may take in everything
		{"", "", "a"},
	} {
		u := Unit{Members: strings.Fields(c.patterns)}
		for _, f := range strings.Fields(c.in) {
			if !u.Takes(f) {
				t.Errorf("%s does not take in %s", c.patterns, f)
			}
		}
		for _, f := range strings.Fields(c.out) {
			if u.Takes(f) {
				t.Errorf("%s takes in %s", c.patterns, f)
			}
		}
	}
}

func TestWhatPnpmBuilds(t *testing.T) {
	names, all := PnpmBuilds("allowBuilds:\n  esbuild: true\n  '@a/b@1.2.0 || 1.3.0': true\n  core-js: false\n  x@file:x.tgz: true\n  y: set this to true or false\n")
	if same(t, "allowed", names, []string{"esbuild", "@a/b@1.2.0", "@a/b@1.3.0", "x"}); all {
		t.Error("all")
	}
	if names, all = PnpmBuilds("dangerouslyAllowAllBuilds: true\n"); len(names) > 0 || !all {
		t.Errorf("%v %v", names, all)
	}
}

func TestTheWorkspaceAbove(t *testing.T) {
	dir := tree(t, map[string]string{
		"package.json": `{"workspaces":["apps/*"]}`, "apps/a/package.json": "{}", "apps/a/sub/package.json": `{"workspaces":["x"]}`, "apps/a/sub/y/": "", "other/": "",
		"py/pyproject.toml": "[tool.uv.workspace]\nmembers = ['a', 'b/*']\n", "py/a/pyproject.toml": "[project]\nname='a'\n", "py/a/c/": "", "py/b/d/": "",
	})
	for _, c := range []struct {
		folder  string
		manager Manager
		want    string
	}{
		{"apps/a", Yarn, "."}, {"apps/a/sub", Bun, ""}, {"apps/a/sub/y", Yarn, ""}, {"other", Bun, ""},
		{"py/a", Uv, "py"}, {"py/b/d", Uv, "py"}, {"py/a/c", Uv, ""}, {"py", Uv, ""},
	} {
		want := ""
		if c.want != "" {
			want = filepath.Join(dir, c.want)
		}
		if got := Above(filepath.Join(dir, c.folder), c.manager); got != want {
			t.Errorf("above %s for %s: %q, want %q", c.folder, c.manager, got, want)
		}
	}
}

func TestAtMostEightUnits(t *testing.T) {
	files := map[string]string{}
	for i := range 11 {
		files[fmt.Sprintf("p%02d/package.json", i)] = "{}"
	}
	files["p09/package.json"], files["p 11/package.json"] = "{}", "{}"
	n := lookAt(t, files)
	if len(n.Units) != machine.ProjectUnitsMax || n.Units[0].Folder != "p 11" {
		t.Errorf("%v", units(n))
	}
	if !strings.Contains(others(n), "p07, p08, p09, p10") {
		t.Errorf("said %q", others(n))
	}
}

// Nothing leads out of the project, nothing waits, and a file of 100 MB is not read.
func TestHostileFiles(t *testing.T) {
	out := tree(t, map[string]string{"package.json": `{"engines":{"node":"99"}}`, "deep/package.json": "{}"})
	inside := tree(t, map[string]string{"real.json": `{"engines":{"node":"22"}}`})
	if err := os.Symlink("real.json", filepath.Join(inside, "package.json")); err != nil {
		t.Fatal(err)
	}
	same(t, "a link that stays inside", units(lookIn(t, inside)), []string{`. node "22" package.json npm@ `})

	dir := tree(t, map[string]string{"in/package.json": "{}", "big/": "", "locked/": "", "folder/a/package.json/": "", ".lunafold/": "", "bad\nname/package.json": "{"})
	for _, err := range []error{
		os.Symlink("/etc", filepath.Join(dir, "etc")),
		os.Symlink(out, filepath.Join(dir, "outside")),
		os.Symlink(filepath.Join(out, "package.json"), filepath.Join(dir, "package.json")),
		os.Symlink("/etc/passwd", filepath.Join(dir, ".env")),
		os.Symlink("/etc/passwd", filepath.Join(dir, ".env.example")),
		os.Symlink(filepath.Join(out, "package.json"), filepath.Join(dir, ".lunafold", "setup.sh")),
		syscall.Mkfifo(filepath.Join(dir, "compose.yaml"), 0o600),
		syscall.Mkfifo(filepath.Join(dir, "go.mod"), 0o600),
		os.WriteFile(filepath.Join(dir, "big", "package.json"), nil, 0o600),
		os.Truncate(filepath.Join(dir, "big", "package.json"), 100<<20),
		os.Chmod(filepath.Join(dir, "locked"), 0),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	defer os.Chmod(filepath.Join(dir, "locked"), 0o700)
	n := lookIn(t, dir)
	if len(n.Units) > 0 { // in/ may be a part of the package.json above it, which cannot be read
		t.Errorf("units %v", units(n))
	}
	for _, in := range []string{"package.json", ".env.example", "compose.yaml", "go.mod", "big/package.json", ".../package.json"} {
		if !strings.Contains("\n"+others(n), "\n"+in+": Lunafold could not read this file") {
			t.Errorf("%s is not said: %q", in, others(n))
		}
	}
	if locked := os.Getuid() != 0; strings.Contains(others(n), "locked: The folder could not be read") != locked || n.Setup || len(n.Missing) > 0 { // root reads it
		t.Errorf("%+v", n)
	}
}

func TestSetup(t *testing.T) {
	if n := lookAt(t, map[string]string{".lunafold/setup.sh": "true"}); !n.Setup {
		t.Error("the setup.sh was not found")
	}
}

func TestTheEnd(t *testing.T) {
	root, err := os.OpenRoot(tree(t, map[string]string{"a/b/package.json": "{}"}))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Look(ctx, root, nil); err != context.Canceled {
		t.Errorf("a cancelled look: %v", err)
	}
	if _, err := Look(context.Background(), root, nil); err != nil {
		t.Errorf("without values: %v", err)
	}
}

func TestMissing(t *testing.T) {
	n := lookAt(t, map[string]string{
		".env.example":    "# A=1\nexport API_KEY=abc\nKEY=\"-----BEGIN\nNOT_A_NAME=1\n-----END\"\nEMPTY=\nIN_WEB=\nbad-name=1\nQUOTE='open\nSECRET_PART=x\n",
		"web/.env.sample": "API_KEY=\nSTRIPE=\n", "web/package.json": "{}", "web/.env.local": "IN_WEB=1\n", ".env": "EMPTY=\n"})
	same(t, "missing", n.Missing, []Missing{{"KEY", false}, {"STRIPE", false}, {"API_KEY", true}})
	n = lookAt(t, map[string]string{"app.env": "PORT=1\n", "web/.env-example": "A=\n", "api/env-example-one": "B=", "api/env-example-two": "C="})
	same(t, "missing", n.Missing, []Missing{{"A", false}})
	if said := others(n); !strings.Contains(said, "several examples of its environment, so Lunafold reads none of them: api/env-example-one, api/env-example-two.") {
		t.Errorf("said %q", said)
	}
	n = lookAt(t, map[string]string{".env": "A=1\n", ".env-example-one": "A=", ".env-example-two": "A="})
	if said := others(n); said != "" {
		t.Errorf("said %q", said)
	}
	n = lookAt(t, map[string]string{".env.example": strings.Repeat("X", 65) + "=1\n" + func() (s string) {
		for i := range 150 {
			s += fmt.Sprintf("N%d=\n", i)
		}
		return s
	}()})
	if len(n.Missing) != machine.ProjectNamesMax || n.Missing[0].Name != "N0" {
		t.Errorf("missing %d: %v", len(n.Missing), n.Missing[:3])
	}
}

// A look at 50,000 files takes less than 200 ms. It is no test, since other work on the machine counts too:
// go test -run '^$' -bench Look -benchtime 10x ./internal/projectenv/needs/
func BenchmarkLook(b *testing.B) {
	dir := b.TempDir()
	for i := range 100 {
		d := filepath.Join(dir, fmt.Sprintf("d%d", i%10), fmt.Sprintf("e%d", i))
		if err := os.MkdirAll(d, 0o755); err != nil {
			b.Fatal(err)
		}
		for j := range 500 {
			if err := os.WriteFile(filepath.Join(d, fmt.Sprintf("f%d.ts", j)), nil, 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}
	for b.Loop() {
		lookIn(b, dir)
	}
}

// No value of an environment file or an address is in anything that is shown, whatever the files hold.
func TestNoValueIsShown(t *testing.T) {
	const secret = "s3cr3tvalue"
	n := lookAt(t, map[string]string{
		".env": "DATABASE_URL=postgres://" + secret + ":" + secret + "@" + secret + ".example.com/" + secret + "\nREDIS_URL=redis://:" + secret + "@localhost:" + secret +
			"\nDB_HOST=" + secret + "\nMONGO_URL=mongodb://" + secret + "\nPGPORT=" + secret + "\nMYSQL_URL=mysql://" + secret + ":1@localhost/" + secret + "\nTEST_DATABASE_URL=postgres://${" + secret + "\n",
		".env.example": "A=" + secret + "\nB='" + secret, "docker-compose.yml": "services:\n  db:\n    image: postgres\n    ports: [\"" + secret + "\"]\n",
	})
	shown, err := json.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(shown) + fmt.Sprintf("%+v", n); strings.Contains(s, secret) {
		t.Errorf("a value is in %s", s)
	}
	if len(n.Other) < 6 {
		t.Errorf("said only %q", others(n))
	}
}
