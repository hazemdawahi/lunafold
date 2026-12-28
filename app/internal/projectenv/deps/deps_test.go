package deps

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/tools"
)

const ignore = "node_modules\n.venv\n.yarn\n"

type project struct {
	*machinetest.World
	u needs.Unit
}

func start(t *testing.T, u needs.Unit, files map[string]string) *project {
	w := machinetest.New(t, t.TempDir())
	w.Managers()
	for name, v := range map[string]string{"pnpm": machine.ProjectPnpm, "yarn": machine.ProjectYarnClassic, "@yarnpkg/cli-dist": machine.ProjectYarn, "bun": machine.ProjectBun} {
		w.Package(name, v)
	}
	w.Package("pnpm", "12.0.0")
	if _, ok := files[".gitignore"]; !ok {
		files[".gitignore"] = ignore
	}
	w.Project(files)
	return &project{w, u}
}

// install installs, checks that git sees nothing of it, and gives the calls of the programs without the list of Pythons.
func (p *project) install() (Done, []string, error) {
	p.T.Helper()
	with, err := tools.For(context.Background(), p.Machine, p.Root, p.u)
	if err != nil {
		p.T.Fatal(err)
	}
	p.Calls()
	done, err := Install(context.Background(), p.Machine, p.Root, p.u, with)
	p.Clean()
	return done, p.Calls(), err
}

func npmTail() string { return " " + strings.Join(contract.MachineNpmConfigArgs(), " ") }

func node(m needs.Manager, lock string) needs.Unit {
	u := needs.Unit{Language: needs.Node, Manager: m, Lock: lock, Reads: []string{"package.json"}}
	if lock != "" {
		u.Reads = append(u.Reads, lock)
	}
	return u
}

func python(m needs.Manager, lock string, reads ...string) needs.Unit {
	if lock != "" {
		reads = append(reads, lock)
	}
	return needs.Unit{Language: needs.Python, Manager: m, Lock: lock, Reads: reads}
}

func asking(u needs.Unit, version string) needs.Unit {
	u.Asked = version
	return u
}

const berryLock = "# x\n\n__metadata:\n  version: 10\n"

func TestCommands(t *testing.T) {
	rebuild := "npm rebuild --prefix DIR --script-shell=SHELL --dangerously-allow-all-scripts=true" + npmTail()
	const venv, shell = "uv venv --no-project --allow-existing --seed --python PY .venv", " --config.script-shell=SHELL"
	const setuptools, hooks = "[build-system]\nbuild-backend = \"setuptools.build_meta\"\n", "[build-system]\nbuild-backend = \"hatchling.build\"\n[tool.hatch.build.hooks.custom]\n"
	for what, tc := range map[string]struct {
		u     needs.Unit
		files map[string]string
		calls []string
	}{
		"npm": {node(needs.Npm, "package-lock.json"), map[string]string{"package.json": "{}", "package-lock.json": "{}"},
			[]string{"npm ci --prefix DIR --script-shell=SHELL --no-audit --no-fund" + npmTail()}},
		"npm without a lock file": {node(needs.Npm, ""), map[string]string{"package.json": "{}"},
			[]string{"npm install --no-package-lock --prefix DIR --script-shell=SHELL --no-audit --no-fund" + npmTail()}},
		"pnpm": {node(needs.Pnpm, "pnpm-lock.yaml"), map[string]string{"package.json": "{}", "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"},
			[]string{"pnpm install --frozen-lockfile" + shell + " --ignore-workspace"}},
		"pnpm without a lock file, a workspace": {node(needs.Pnpm, ""), map[string]string{"package.json": "{}", "pnpm-workspace.yaml": "packages: [a]\n"},
			[]string{"pnpm install --no-lockfile" + shell}},
		"yarn 1": {node(needs.Yarn, "yarn.lock"), map[string]string{"package.json": "{}", "yarn.lock": "# yarn lockfile v1\n"},
			[]string{"yarn install --frozen-lockfile --ignore-scripts", rebuild}},
		"yarn 1 without a lock file": {node(needs.Yarn, ""), map[string]string{"package.json": "{}"},
			[]string{"yarn install --no-lockfile --ignore-scripts", rebuild}},
		"yarn 1, not built": {node(needs.Yarn, "yarn.lock"), map[string]string{"package.json": "{}", "yarn.lock": "# yarn lockfile v1\n", ".yarnrc": "--install.ignore-scripts true\n"},
			[]string{"yarn install --frozen-lockfile --ignore-scripts"}},
		"yarn 1, forbidden for npm": {node(needs.Yarn, ""), map[string]string{"package.json": "{}", ".npmrc": "ignore-scripts=true\n"},
			[]string{"yarn install --no-lockfile --ignore-scripts", rebuild}},
		"yarn 4": {node(needs.Yarn, "yarn.lock"), map[string]string{"package.json": "{}", "yarn.lock": berryLock},
			[]string{"yarn config get nodeLinker", "yarn install --immutable --mode=skip-build", "yarn config get enableScripts", rebuild}},
		"bun": {node(needs.Bun, "bun.lock"), map[string]string{"package.json": "{}", "bun.lock": "{}"},
			[]string{"bun install --frozen-lockfile --ignore-scripts", "bun pm default-trusted", rebuild}},
		"bun without a lock file, a list of its own": {node(needs.Bun, ""), map[string]string{"package.json": `{"trustedDependencies":[]}`},
			[]string{"bun install --no-save --ignore-scripts"}},
		"bun, not built": {node(needs.Bun, ""), map[string]string{"package.json": "{}", "bunfig.toml": "[install]\nignoreScripts = true\n"},
			[]string{"bun install --no-save --ignore-scripts"}},
		"bun, forbidden for npm": {node(needs.Bun, ""), map[string]string{"package.json": "{}", ".npmrc": "ignore-scripts=true\n"},
			[]string{"bun install --no-save --ignore-scripts"}},
		"uv": {python(needs.Uv, "uv.lock", "pyproject.toml"), map[string]string{"pyproject.toml": "[project]\n", "uv.lock": "source = { virtual = \".\" }\n"},
			[]string{venv, "uv sync --locked"}},
		"uv, built with hatchling": {python(needs.Uv, "uv.lock", "pyproject.toml"), map[string]string{"pyproject.toml": "[build-system]\nbuild-backend = \"hatchling.build\"\n",
			"uv.lock": "source = { editable = \".\" }\n"}, []string{venv, "uv sync --locked"}},
		"uv, built with a hook of the project": {python(needs.Uv, "uv.lock", "pyproject.toml"), map[string]string{"pyproject.toml": hooks, "uv.lock": "source = { editable = \".\" }\n",
			".gitignore": "*\n"}, []string{venv, "uv sync --locked --no-install-local"}},
		"uv, built with setuptools": {python(needs.Uv, "uv.lock", "pyproject.toml"), map[string]string{"pyproject.toml": setuptools, "uv.lock": "source = { editable = \".\" }\n"},
			[]string{venv, "uv sync --locked --no-install-local"}},
		"uv, built with setuptools, ignored": {python(needs.Uv, "uv.lock", "pyproject.toml"), map[string]string{".gitignore": ".venv\n*.egg-info/\nbuild/\n",
			"pyproject.toml": setuptools, "uv.lock": "source = { editable = \".\" }\n"}, []string{venv, "uv sync --locked"}},
		"uv, built with a setup.py, ignored": {python(needs.Uv, "uv.lock", "pyproject.toml"), map[string]string{".gitignore": ".venv\n*.egg-info/\nbuild/\n", "setup.py": "import os\n",
			"pyproject.toml": setuptools, "uv.lock": "source = { editable = \".\" }\n"}, []string{venv, "uv sync --locked --no-install-local"}},
		"uv, a package of the workspace with a hook": {python(needs.Uv, "uv.lock", "pyproject.toml"), map[string]string{"pyproject.toml": "[project]\n", "libs/a/pyproject.toml": hooks,
			"uv.lock": "source = { virtual = \".\" }\nsource = { editable = \"libs/a\" }\n"}, []string{venv, "uv sync --locked --no-install-local"}},
		"uv without a lock file": {python(needs.Uv, "", "pyproject.toml"), map[string]string{"pyproject.toml": "[project]\ndependencies = [\"idna\"]\n[dependency-groups]\ndev = [\"x\"]\n"},
			[]string{venv, "uv pip install --python .venv -r pyproject.toml --group dev"}},
		"uv without a lock file and a group": {python(needs.Uv, "", "pyproject.toml"), map[string]string{"pyproject.toml": "[project]\n[dependency-groups]\ndocs = [\n\"x\"]\n[tool.x]\ndev = 1\n"},
			[]string{venv, "uv pip install --python .venv -r pyproject.toml"}},
		"requirements": {python(needs.Pip, "", "requirements.txt", "requirements-dev.txt", "limits.txt", "more.txt"),
			map[string]string{"requirements.txt": "-r more.txt\n-c limits.txt\nidna\n", "requirements-dev.txt": "x\n", "limits.txt": "idna<9\n", "more.txt": "y\n"},
			[]string{venv, "uv pip install --python .venv -r requirements.txt -r requirements-dev.txt"}},
		"requirements, an older Python": {asking(python(needs.Pip, "", "requirements.txt"), "3.10"), map[string]string{"requirements.txt": "idna\n"},
			[]string{venv, "uv pip install --python .venv setuptools<" + machine.ProjectSetuptools, "uv pip install --python .venv -r requirements.txt"}},
		"uv, an older Python": {asking(python(needs.Uv, "uv.lock", "pyproject.toml"), "3.10"), map[string]string{"pyproject.toml": "[project]\n", "uv.lock": "source = { virtual = \".\" }\n"},
			[]string{venv, "uv sync --locked"}},
		"requirements, one of this project": {python(needs.Pip, "", "requirements.txt"), map[string]string{"requirements.txt": "idna\n./libs/a\n",
			"libs/a/pyproject.toml": "[build-system]\nbuild-backend = \"flit_core.buildapi\"\n"}, []string{venv, "uv pip install --python .venv -r requirements.txt"}},
		"poetry": {python(needs.Poetry, "poetry.lock", "pyproject.toml"), map[string]string{"pyproject.toml": "[tool.poetry]\n", "poetry.lock": "x"},
			[]string{venv, "poetry install"}},
		"poetry, with a build script": {python(needs.Poetry, "poetry.lock", "pyproject.toml"), map[string]string{"pyproject.toml": "[tool.poetry.build]\nscript = \"build.py\"\n", "poetry.lock": "x"},
			[]string{venv, "poetry install --no-root"}},
		"poetry, with a package of the project": {python(needs.Poetry, "poetry.lock", "pyproject.toml"), map[string]string{"libs/a/setup.py": "",
			"pyproject.toml": "[tool.poetry]\n[tool.poetry.dependencies]\na = { path = \"libs/a\", develop = true }\n", "poetry.lock": "x"}, []string{venv, "poetry install --no-directory"}},
		"pipenv": {python(needs.Pipenv, "Pipfile.lock", "Pipfile"), map[string]string{"Pipfile": "[packages]\nidna = \"*\"\n", "Pipfile.lock": "{}"},
			[]string{venv, "pipenv verify", "pipenv sync --dev"}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p := start(t, tc.u, tc.files)
			done, calls, err := p.install()
			if err != nil {
				t.Fatal(err)
			}
			for i := range calls {
				calls[i] = strings.NewReplacer(filepath.Join(p.Data, "tools/script-shell"), "SHELL", p.Root, "DIR").Replace(calls[i])
				if at := strings.Index(calls[i], p.Data); at >= 0 {
					rest := calls[i][at:]
					calls[i] = calls[i][:at] + "PY" + rest[strings.Index(rest, " "):]
				}
			}
			if !slices.Equal(calls, tc.calls) {
				t.Errorf("calls\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(tc.calls, "\n"))
			}
			folder := "node_modules"
			if tc.u.Language == needs.Python {
				folder = ".venv"
				if done.Bin != filepath.Join(p.Root, ".venv", "bin") {
					t.Errorf("bin %q", done.Bin)
				}
				if skips := strings.Contains(strings.Join(calls, " "), "--no-"+"install-local") || strings.HasSuffix(calls[1], "-root") || strings.HasSuffix(calls[1], "-directory"); skips != (len(done.Notes) == 1) {
					t.Errorf("notes %q", done.Notes)
				}
			}
			if done.State != machine.Made || !p.Has("project/"+folder+"/.lunafold") {
				t.Errorf("done %+v", done)
			}
			// The second time nothing is started but git, and the mark still says whose it is.
			if done, calls, err = p.install(); err != nil || done.State != machine.There || len(calls) > 0 {
				t.Errorf("again: %+v %v %v", done, calls, err)
			}
		})
	}
}

// What runs is what the project's own manager would run, without the project's own scripts and out of its sight.
func TestInstallScripts(t *testing.T) {
	pnpm12 := node(needs.Pnpm, "pnpm-lock.yaml")
	pnpm12.ManagerVersion = "12.0.0"
	const lock9 = "lockfileVersion: '9.0'\n"
	for what, tc := range map[string]struct {
		u          needs.Unit
		files      map[string]string
		more       string
		built      bool   // @s/esb
		prismaFrom string // what the package @prisma/client saw as the project
	}{
		"npm":                          {node(needs.Npm, ""), nil, "@prisma/client opt", true, "DIR"},
		"npm, a client that git shows": {node(needs.Npm, ""), map[string]string{"prisma/schema.prisma": "generator client {\n  output = \"../src/client\"\n}\n"}, "@prisma/client", true, "/"},
		"npm, a client that git ignores": {node(needs.Npm, ""), map[string]string{"prisma/schema.prisma": "generator client {\n  output = \"../src/client\"\n}\n", ".gitignore": ignore + "client\n"},
			"@prisma/client", true, "DIR"},
		"npm, a client in node_modules": {node(needs.Npm, ""), map[string]string{"package.json": `{"prisma":{"schema":"db/x.prisma"},"scripts":{"install":"x"}}`,
			"db/x.prisma": "generator client {\n  output = \"../node_modules/.prisma/client\"\n}\n"}, "@prisma/client", true, "DIR"},
		"yarn 1":               {node(needs.Yarn, ""), nil, "@prisma/client opt", true, "DIR"},
		"yarn 4, one not":      {node(needs.Yarn, "yarn.lock"), map[string]string{"package.json": `{"dependenciesMeta":{"@s/esb@1.0.0":{"built":false}}}`, "yarn.lock": berryLock}, "@prisma/client", false, "DIR"},
		"bun, of its own list": {node(needs.Bun, ""), nil, "@prisma/client opt", true, ""},
		"bun, of the project's list": {node(needs.Bun, ""), map[string]string{"package.json": `{"trustedDependencies":["@prisma/client"],"scripts":{"postinstall":"x"}}`},
			"@prisma/client opt", false, "DIR"},
		"pnpm 10": {node(needs.Pnpm, "pnpm-lock.yaml"), map[string]string{"pnpm-lock.yaml": lock9}, "", true, ""},
		"pnpm 12": {pnpm12, map[string]string{"pnpm-lock.yaml": lock9}, "", false, ""},
		"pnpm 12, a list": {pnpm12, map[string]string{"pnpm-lock.yaml": lock9, "pnpm-workspace.yaml": "allowBuilds:\n  '@s/esb': true\n"},
			"", true, ""},
		"pnpm 12, another version": {pnpm12, map[string]string{"pnpm-lock.yaml": lock9, "pnpm-workspace.yaml": "allowBuilds:\n  '@s/esb@2.0.0': true\n"}, "", false, ""},
		"pnpm 12, this version":    {pnpm12, map[string]string{"pnpm-lock.yaml": lock9, "pnpm-workspace.yaml": "allowBuilds:\n  '@s/esb@1.0.0': true\n"}, "", true, ""},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"package.json": `{"scripts":{"postinstall":"x"}}`}
			maps.Copy(files, tc.files)
			p := start(t, tc.u, files)
			p.File(filepath.Join(p.Dir, "more"), 0o644, tc.more)
			done, calls, err := p.install()
			if err != nil || done.State != machine.Made || len(done.Notes) != strings.Count(files["package.json"], `install":"x"`) {
				t.Fatalf("%+v %v %v", done, calls, err)
			}
			if p.Has("project/built") {
				t.Error("the project's own script ran")
			}
			want := map[bool]string{true: "/"}[tc.built]
			if got := p.Read("project/node_modules/@s/esb/built"); got != want {
				t.Errorf("@s/esb saw %q", got)
			}
			if got := strings.Replace(p.Read("project/node_modules/@prisma/client/built"), p.Root, "DIR", 1); got != tc.prismaFrom {
				t.Errorf("@prisma/client saw %q", got)
			}
		})
	}
}

func TestLeftToTheAgent(t *testing.T) {
	const own = "the project's own build"
	for what, tc := range map[string]struct {
		u     needs.Unit
		files map[string]string
		set   map[string]string
		want  string
	}{
		"yarn 4 without a lock file":  {func() needs.Unit { u := node(needs.Yarn, ""); u.ManagerVersion = machine.ProjectYarn; return u }(), map[string]string{"package.json": "{}"}, nil, "yarn.lock"},
		"pnpm 12 without a lock file": {func() needs.Unit { u := node(needs.Pnpm, ""); u.ManagerVersion = "12.0.0"; return u }(), map[string]string{"package.json": "{}"}, nil, "pnpm-lock.yaml"},
		"Plug'n'Play":                 {node(needs.Yarn, "yarn.lock"), map[string]string{"package.json": "{}", "yarn.lock": berryLock}, map[string]string{"yarn-nodeLinker": "pnp"}, `"pnp" mode`},
		"a state that git sees": {node(needs.Yarn, "yarn.lock"), map[string]string{"package.json": "{}", "yarn.lock": berryLock, ".gitignore": "node_modules\n"}, nil,
			"install-state.gz"},
		"a yarn.lock of an older yarn": {func() needs.Unit {
			u := node(needs.Yarn, "yarn.lock")
			u.ManagerVersion = machine.ProjectYarn
			return u
		}(),
			map[string]string{"package.json": "{}", "yarn.lock": "# x\n\n__metadata:\n  version: 8\n"}, nil, "older yarn.lock"},
		"poetry without a lock file": {python(needs.Poetry, "", "pyproject.toml"), map[string]string{"pyproject.toml": ""}, nil, "without its lock file"},
		"pipenv without a lock file": {python(needs.Pipenv, "", "Pipfile"), map[string]string{"Pipfile": ""}, nil, "without its lock file"},
		"a stale Pipfile.lock":       {python(needs.Pipenv, "Pipfile.lock", "Pipfile"), map[string]string{"Pipfile": "", "Pipfile.lock": "{}"}, map[string]string{"stale": ""}, "Pipfile.lock is out-of-date"},
		"a setup.py":                 {python(needs.Pip, "", "setup.py"), map[string]string{"setup.py": ""}, nil, own},
		"an editable requirement":    {python(needs.Pip, "", "requirements.txt"), map[string]string{"requirements.txt": "idna\n-e .\n"}, nil, own},
		"a requirement by its path":  {python(needs.Pip, "", "requirements.txt"), map[string]string{"requirements.txt": "a @ file:libs/a\n", "libs/a/setup.py": ""}, nil, own},
		"dynamic dependencies":       {python(needs.Uv, "", "pyproject.toml"), map[string]string{"pyproject.toml": "[project]\ndynamic = [\"dependencies\"]\n"}, nil, own},
		"a source of the project": {python(needs.Uv, "", "pyproject.toml"), map[string]string{"libs/a/setup.py": "",
			"pyproject.toml": "[project]\ndependencies = [\"a\"]\n[tool.uv.sources]\na = { path = \"libs/a\" }\n"}, nil, own},
		"a package in a Pipfile": {python(needs.Pipenv, "Pipfile.lock", "Pipfile"), map[string]string{"Pipfile": "[packages]\na = {path = \".\", editable = true}\n", "Pipfile.lock": "{}"}, nil, own},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p := start(t, tc.u, tc.files)
			for name, text := range tc.set {
				p.File(filepath.Join(p.Dir, name), 0o644, text)
			}
			_, _, err := p.install()
			if err == nil || !strings.Contains(machine.Words(err), tc.want) {
				t.Errorf("err %v", err)
			}
			if p.Has("project/node_modules") || p.Has("project/.venv") {
				t.Error("a folder is left")
			}
		})
	}
}

// What lies outside of the project stays as it is: the managers follow a link into a folder, and look for a workspace above.
func TestNothingOutsideChanges(t *testing.T) {
	workspace := `{"workspaces":["packages/*"]}`
	for what, tc := range map[string]struct {
		u       needs.Unit
		members string
		link    string // packages/a leads there
		above   map[string]string
		want    string // "" is a good end
	}{
		"a link out of the project":    {node(needs.Npm, ""), "packages/*", "../../outside", nil, "outside of the project"},
		"a link in the project":        {node(needs.Npm, ""), "packages/*", "../other", nil, ""},
		"a link that is no member":     {node(needs.Npm, ""), "libs/*", "../../outside", nil, ""},
		"a pattern out of the project": {node(needs.Pnpm, ""), "../outside", "", nil, "outside of the project"},
		"npm below a workspace":        {node(needs.Npm, ""), "", "", map[string]string{"package.json": `{"workspaces":["project"]}`}, ""},
		"yarn 1 below a workspace":     {node(needs.Yarn, ""), "", "", map[string]string{"package.json": `{"workspaces":["project"]}`}, "the workspace that lies above"},
		"bun below a workspace":        {node(needs.Bun, ""), "", "", map[string]string{"package.json": `{"workspaces":["project"]}`}, "the workspace that lies above"},
		"uv below a workspace": {python(needs.Uv, "", "pyproject.toml"), "", "", map[string]string{"pyproject.toml": "[tool.uv.workspace]\nmembers = [\"project\"]\n"},
			"the workspace that lies above"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p := start(t, tc.u, map[string]string{"package.json": workspace, "pyproject.toml": "[project]\n", "packages/b/package.json": "{}", "other/package.json": "{}"})
			if tc.members != "" {
				p.u.Members = []string{tc.members}
			}
			for name, text := range tc.above {
				p.File(filepath.Join(p.Dir, name), 0o644, text)
			}
			p.File(filepath.Join(p.Dir, "outside/node_modules/x"), 0o644, "x")
			if tc.link != "" {
				if err := os.Symlink(tc.link, filepath.Join(p.Root, "packages/a")); err != nil {
					t.Fatal(err)
				}
				p.Project(nil)
			}
			_, _, err := p.install()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || p.Has("project/node_modules") || p.Has("project/.venv")) {
				t.Errorf("err %v", err)
			}
			if p.Read("outside/node_modules/x") != "x" || p.Has("node_modules") || p.Has("outside/node_modules/.lunafold") {
				t.Error("something outside changed")
			}
		})
	}
}

// tree is every file below a folder with its content and time.
func tree(t *testing.T, dir string) string {
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		b.WriteString(path + " " + st.Mode().String() + " " + st.ModTime().String())
		if st.Mode().IsRegular() {
			c, _ := os.ReadFile(path)
			b.Write(c)
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestAFolderOfSomebodyElseStays(t *testing.T) {
	npm := node(needs.Npm, "package-lock.json")
	files := func() map[string]string { return map[string]string{"package.json": "{}", "package-lock.json": "{}"} }
	for what, tc := range map[string]struct {
		u      needs.Unit
		folder string
		before bool // Lunafold's own was there first
		put    func(p *project)
	}{
		"node_modules": {npm, "node_modules", false, func(p *project) { p.File(filepath.Join(p.Root, "node_modules/x/index.js"), 0o644, "x") }},
		"an empty one": {npm, "node_modules", false, func(p *project) { _ = os.Mkdir(filepath.Join(p.Root, "node_modules"), 0o755) }},
		"a link": {npm, "node_modules", false, func(p *project) {
			p.File(filepath.Join(p.Dir, "elsewhere/x"), 0o644, "x")
			_ = os.Symlink("../elsewhere", filepath.Join(p.Root, "node_modules"))
		}},
		"one after Lunafold's": {npm, "node_modules", true, func(p *project) {
			_ = os.RemoveAll(filepath.Join(p.Root, "node_modules"))
			p.File(filepath.Join(p.Root, "node_modules/x/index.js"), 0o644, "x")
		}},
		"one with another mark": {npm, "node_modules", true, func(p *project) { p.File(filepath.Join(p.Root, "node_modules/.lunafold"), 0o644, "other") }},
		".venv":                 {python(needs.Pip, "", "requirements.txt"), ".venv", false, func(p *project) { p.File(filepath.Join(p.Root, ".venv/pyvenv.cfg"), 0o644, "x") }},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			f := files()
			f["requirements.txt"] = "idna"
			p := start(t, tc.u, f)
			if tc.before {
				if _, _, err := p.install(); err != nil {
					t.Fatal(err)
				}
			}
			tc.put(p)
			before := tree(t, filepath.Join(p.Root, tc.folder))
			for _, lock := range []string{"{}", `{"another":1}`} {
				p.Project(map[string]string{"package-lock.json": lock, "requirements.txt": lock})
				done, calls, err := p.install()
				if err != nil || done.State != machine.There || len(calls) > 0 {
					t.Errorf("%+v %v %v", done, calls, err)
				}
			}
			if after := tree(t, filepath.Join(p.Root, tc.folder)); after != before {
				t.Errorf("before\n%s\nafter\n%s", before, after)
			}
		})
	}
}

func TestAChangedLockFile(t *testing.T) {
	p := start(t, node(needs.Npm, "package-lock.json"), map[string]string{"package.json": "{}", "package-lock.json": "{}"})
	if _, _, err := p.install(); err != nil {
		t.Fatal(err)
	}
	p.File(filepath.Join(p.Root, "node_modules/old/x"), 0o644, "x")
	time.Sleep(2100 * time.Millisecond) // a manager writes its lock file up to 2 seconds later than the packages
	p.Project(map[string]string{"package-lock.json": `{"another":1}`})
	for _, busy := range []func() bool{nil, func() bool { return true }} {
		p.Machine.Busy = busy
		done, calls, err := p.install()
		if err != nil || done.State != machine.There || len(calls) > 0 || len(done.Notes) != 1 || !done.Old || !p.Has("project/node_modules/old") {
			t.Errorf("busy: %+v %v %v", done, calls, err)
		}
	}
	p.Machine.Busy = func() bool { return false }
	// It cannot be made: the old one comes back as it was, and it is tried again the next time.
	before := tree(t, filepath.Join(p.Root, "node_modules/old"))
	p.File(filepath.Join(p.Dir, "hook"), 0o644, "echo 'npm error no'; exit 1")
	for range 2 {
		done, calls, err := p.install()
		if err == nil || len(calls) != 1 || len(done.Notes) != 1 || done.Notes[0] != "node_modules is still the one from before." {
			t.Errorf("%+v %v %v", done, calls, err)
		}
		if p.Read("project/node_modules/@s/esb/built") != "/" || tree(t, filepath.Join(p.Root, "node_modules/old")) != before || p.Has("project/.lunafold-tmp-node_modules") {
			t.Error("the old one is not as it was")
		}
	}
	// With the old lock file it is right again.
	p.Project(map[string]string{"package-lock.json": "{}"})
	if done, calls, err := p.install(); err != nil || done.State != machine.There || len(calls) > 0 {
		t.Errorf("%+v %v %v", done, calls, err)
	}
	p.Project(map[string]string{"package-lock.json": `{"another":1}`})
	if err := os.Remove(filepath.Join(p.Dir, "hook")); err != nil {
		t.Fatal(err)
	}
	done, _, err := p.install()
	if err != nil || done.State != machine.Made || p.Has("project/node_modules/old") || p.Has("project/.lunafold-tmp-node_modules") || p.Read("project/node_modules/@s/esb/built") != "/" {
		t.Errorf("%+v %v", done, err)
	}
}

// A line of a file that no install reads makes nothing new, also when nothing runs.
func TestALineThatNoInstallReads(t *testing.T) {
	for what, tc := range map[string]struct {
		u            needs.Unit
		file         string
		first        string
		other, wants string
	}{
		"package.json": {node(needs.Npm, ""), "package.json", `{"scripts":{"dev":"vite"},"dependencies":{"a":"1","b":"2"}}`,
			`{ "scripts": {"dev": "vite --host"}, "jest": {}, "dependencies": {"b":"2", "a":"1"} }`,
			`{"scripts":{"dev":"vite","postinstall":"x"},"dependencies":{"a":"1","b":"2"}}`},
		"pyproject.toml": {python(needs.Uv, "", "pyproject.toml"), "pyproject.toml", "[project]\nname = \"a\"\ndependencies = [\"idna\"]\n",
			"[tool.ruff]\nline-length = 120\n[project]\nname = 'a' # the same\ndependencies = [\n  \"idna\",\n]\n",
			"[project]\nname = \"a\"\ndependencies = [\"idna\"]\n[dependency-groups]\ndev = [\"pytest\"]\n"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p := start(t, tc.u, map[string]string{tc.file: tc.first})
			p.Machine.Busy = func() bool { return false }
			if done, _, err := p.install(); err != nil || done.State != machine.Made {
				t.Fatalf("%+v %v", done, err)
			}
			time.Sleep(2100 * time.Millisecond) // a manager can write its files up to 2 seconds later than the packages
			for _, one := range []struct {
				text string
				want machine.State
			}{{tc.other, machine.There}, {tc.wants, machine.Made}, {tc.wants[:len(tc.wants)-3], machine.Made}} { // the last one is no file that can be read
				p.Project(map[string]string{tc.file: one.text})
				if done, _, err := p.install(); err != nil || done.State != one.want {
					t.Errorf("%s: %+v %v", one.text, done, err)
				}
			}
		})
	}
}

// The agent stopped waiting and installed the packages itself. Then Lunafold's own install fails: what the agent works with
// stays, and is made again once nothing runs.
func TestAnInstallThatFailsUnderAnAgent(t *testing.T) {
	p := start(t, node(needs.Npm, "package-lock.json"), map[string]string{"package.json": "{}", "package-lock.json": "{}"})
	hook := filepath.Join(p.Dir, "hook")
	p.File(hook, 0o644, `mkdir -p "$W/project/node_modules/mine"; echo 'npm error no'; exit 1`)
	works := true
	p.Machine.Busy = func() bool { return works }
	for range 2 {
		if _, _, err := p.install(); !p.Has("project/node_modules/mine") {
			t.Fatalf("the agent's packages are gone after %v", err)
		}
	}
	works = false
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if done, _, err := p.install(); err != nil || done.State != machine.Made || p.Has("project/node_modules/mine") {
		t.Errorf("%+v %v", done, err)
	}
}

// An agent that adds a package brings the folder up to date itself. The next change of the files is not from it.
func TestAPackageThatTheAgentAdded(t *testing.T) {
	for what, tc := range map[string]struct {
		u    needs.Unit
		file string
		end  string // what its manager writes last
	}{
		"npm":    {node(needs.Npm, "package-lock.json"), "package-lock.json", "node_modules/.package-lock.json"},
		"pnpm":   {node(needs.Pnpm, ""), "package.json", "node_modules/.modules.yaml"},
		"Python": {python(needs.Pip, "", "requirements.txt"), "requirements.txt", ".venv/lib/python3.13/site-packages/x-1.dist-info/METADATA"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p := start(t, tc.u, map[string]string{"package.json": "{}", "package-lock.json": "{}", "requirements.txt": "idna\n"})
			if _, _, err := p.install(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond)
			p.File(filepath.Join(p.Root, tc.end), 0o644, "of the agent")
			p.Project(map[string]string{tc.file: `{"dependencies":{"added":"1"}}`})
			p.Machine.Busy = func() bool { return true }
			for range 2 {
				if done, calls, err := p.install(); err != nil || done.State != machine.There || len(calls)+len(done.Notes) > 0 {
					t.Errorf("%+v %v %v", done, calls, err)
				}
			}
			time.Sleep(2100 * time.Millisecond)
			p.Project(map[string]string{tc.file: `{"dependencies":{"from-another-computer":"1"}}`})
			if done, calls, err := p.install(); err != nil || done.State != machine.There || len(calls) > 0 || len(done.Notes) != 1 {
				t.Errorf("%+v %v %v", done, calls, err)
			}
			p.Machine.Busy = func() bool { return false }
			if done, _, err := p.install(); err != nil || done.State != machine.Made {
				t.Errorf("%+v %v", done, err)
			}
		})
	}
}

// One folder has one record, whichever folder around it is the project of a session.
func TestTwoProjectsAroundOneFolder(t *testing.T) {
	p := start(t, node(needs.Npm, ""), map[string]string{"web/package.json": "{}"})
	p.u.Folder, p.u.Reads = "web", []string{"web/package.json"}
	if done, _, err := p.install(); err != nil || done.State != machine.Made {
		t.Fatalf("%+v %v", done, err)
	}
	outer, u := p.Root, p.u
	p.Root, p.u = filepath.Join(p.Root, "web"), node(needs.Npm, "")
	if done, calls, err := p.install(); err != nil || done.State != machine.There || len(calls) > 0 {
		t.Errorf("%+v %v %v", done, calls, err)
	}
	p.Project(map[string]string{"web/package.json": `{"dependencies":{"another":"1"}}`})
	p.File(filepath.Join(p.Root, "package.json"), 0o644, `{"dependencies":{"another":"1"}}`)
	p.File(filepath.Join(p.Dir, "hook"), 0o644, `echo x >> "$W/ran"; sleep 0.5`)
	var wg sync.WaitGroup
	for _, one := range []project{{p.World, p.u}, {&machinetest.World{T: t, Dir: p.Dir, Data: p.Data, Root: outer, Bin: p.Bin, Machine: p.Machine}, u}} {
		with, err := tools.For(context.Background(), one.Machine, one.Root, one.u)
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			if _, err := Install(context.Background(), one.Machine, one.Root, one.u, with); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if p.Read("ran") != "x" || !p.Has("project/web/node_modules/.lunafold") {
		t.Errorf("ran %q", p.Read("ran"))
	}
}

func TestAnInstallThatFails(t *testing.T) {
	p := start(t, node(needs.Npm, "package-lock.json"), map[string]string{"package.json": "{}", "package-lock.json": "{}"})
	hook := filepath.Join(p.Dir, "hook")
	p.File(hook, 0o644, "echo 'npm error code E404'; echo 'npm error 404 Not Found - GET https://me:pw@r.test/x'; echo 'npm error A complete log of this run'; exit 1")
	_, _, err := p.install()
	if err == nil || machine.Words(err) != "404 Not Found - GET https://r.test/x" {
		t.Errorf("err %v", machine.Words(err))
	}
	records, _ := filepath.Glob(filepath.Join(p.Data, "state/project/packages-*.json"))
	if p.Has("project/node_modules") || len(records) > 0 {
		t.Errorf("left: %v", records)
	}
	// The disk fills up while it runs: it is ended, and its folder is taken away on the full disk too.
	free := int64(90e9)
	p.Machine.Free = func(string) (int64, int64, error) {
		if p.Has("project/node_modules/odd") {
			free = 1e9
		}
		return free, 100e9, nil
	}
	p.File(hook, 0o644, "sleep 60")
	begin := time.Now()
	if _, _, err = p.install(); err == nil || !strings.Contains(err.Error(), "not enough room") || time.Since(begin) > 30*time.Second {
		t.Errorf("err %v", err)
	}
	if p.Has("project/node_modules") {
		t.Error("node_modules is left")
	}
}

// npm goes on without an optional package that cannot be built, and rebuild does not.
func TestAPackageThatCannotBeBuilt(t *testing.T) {
	for _, m := range []needs.Manager{needs.Npm, needs.Yarn} {
		p := start(t, node(m, ""), map[string]string{"package.json": "{}"})
		p.File(filepath.Join(p.Dir, "more"), 0o644, "bad opt")
		if _, _, err := p.install(); err == nil || machine.Words(err) != "gyp ERR! not ok" || p.Has("project/node_modules") {
			t.Errorf("%s: %v", m, err)
		}
		p.File(filepath.Join(p.Dir, "more"), 0o644, "opt")
		if done, _, err := p.install(); err != nil || done.State != machine.Made || p.Read("project/node_modules/@s/esb/built") != "/" {
			t.Errorf("%s: %+v %v", m, done, err)
		}
	}
}

func TestABrokenConnection(t *testing.T) {
	p := start(t, node(needs.Npm, ""), map[string]string{"package.json": "{}"})
	p.File(filepath.Join(p.Dir, "hook"), 0o644, `echo x >> "$W/ran"; if [ "$(wc -l < "$W/ran")" -lt 2 ]; then echo "npm ERR! code ECONNRESET"; echo "npm ERR! network aborted"; exit 1; fi`)
	if done, _, err := p.install(); err != nil || done.State != machine.Made || p.Read("ran") != "x\nx" {
		t.Errorf("%+v %v, runs %q", done, err, p.Read("ran"))
	}
	p.File(filepath.Join(p.Dir, "hook"), 0o644, `echo x >> "$W/ran"; echo "npm ERR! code ECONNRESET"; echo "npm ERR! network aborted"; exit 1`)
	p.Project(map[string]string{"package.json": `{"name":"new"}`})
	if _, _, err := p.install(); err == nil || machine.Words(err) != "network aborted" || p.Read("ran") != "x\nx\nx\nx" {
		t.Errorf("%v, runs %q", err, p.Read("ran"))
	}
}

func TestAWorkspace(t *testing.T) {
	for _, m := range []needs.Manager{needs.Npm, needs.Pnpm} {
		files := map[string]string{"package.json": `{"workspaces":["packages/*"],"scripts":{"prepare":"is-ci || husky"}}`, "packages/a/package.json": `{"scripts":{"postinstall":"touch ran"}}`,
			"other/package.json": "{}", "other/yarn.lock": ""}
		p := start(t, node(m, ""), files)
		p.u.Members = []string{"packages/*"}
		p.File(filepath.Join(p.Dir, "with-workspace"), 0o644, "")
		p.File(filepath.Join(p.Root, "other/node_modules/x"), 0o644, "another project's")
		done, _, err := p.install()
		if err != nil || done.State != machine.Made || !p.Has("project/packages/a/node_modules/.lunafold") || p.Has("project/packages/a/built") {
			t.Fatalf("%s: %+v %v", m, done, err)
		}
		if want := "in packages/a: " + string(m) + " run postinstall."; len(done.Notes) != 1 || !strings.HasSuffix(done.Notes[0], want) {
			t.Errorf("%s: notes %q", m, done.Notes)
		}
		// It cannot be made again: every folder of it comes back.
		p.File(filepath.Join(p.Root, "packages/a/node_modules/old"), 0o644, "x")
		p.File(filepath.Join(p.Dir, "hook"), 0o644, "echo no; mkdir -p packages/a/node_modules; echo x > packages/a/node_modules/new; exit 1")
		time.Sleep(2100 * time.Millisecond)
		p.Project(map[string]string{"package.json": `{"workspaces":["packages/*"]}`})
		if done, _, err := p.install(); err == nil || len(done.Notes) != 1 || p.Has("project/packages/a/node_modules/new") || !p.Has("project/packages/a/node_modules/old") ||
			!p.Has("project/node_modules/.lunafold") || p.Has("project/packages/a/.lunafold-tmp-node_modules") {
			t.Errorf("%s: %+v %v", m, done, err)
		}
		if err := os.Remove(filepath.Join(p.Dir, "hook")); err != nil {
			t.Fatal(err)
		}
		if done, _, err := p.install(); err != nil || done.State != machine.Made || p.Has("project/packages/a/node_modules/old") || p.Has("project/packages/a/.lunafold-tmp-node_modules") {
			t.Errorf("%s: %+v %v", m, done, err)
		}
		// Somebody puts another one into a package: the whole workspace is theirs once it would be made again.
		if err := os.RemoveAll(filepath.Join(p.Root, "packages/a/node_modules")); err != nil {
			t.Fatal(err)
		}
		p.File(filepath.Join(p.Root, "packages/a/node_modules/mine"), 0o644, "x")
		p.Project(map[string]string{"package.json": `{"workspaces":["packages/*"],"x":1}`})
		if done, calls, err := p.install(); err != nil || done.State != machine.There || len(calls) > 0 || len(done.Notes) != 1 || !p.Has("project/packages/a/node_modules/mine") {
			t.Errorf("%s: %+v %v %v", m, done, calls, err)
		}
	}
}

func TestAProjectThatIgnoresNothing(t *testing.T) {
	p := start(t, node(needs.Npm, ""), map[string]string{"package.json": "{}", ".gitignore": ""})
	if _, _, err := p.install(); err != nil {
		t.Fatal(err)
	}
	p.u = python(needs.Pip, "", "requirements.txt")
	p.Project(map[string]string{"requirements.txt": "idna\n"})
	if _, _, err := p.install(); err != nil {
		t.Fatal(err)
	}
}

func TestGoModules(t *testing.T) {
	u := needs.Unit{Language: needs.Go, Manager: needs.GoMod, Reads: []string{"go.mod"}}
	p := start(t, u, map[string]string{"go.mod": "module x\n", "go.sum": "a\n"})
	for i, want := range []machine.State{machine.Made, machine.There} {
		done, calls, err := p.install()
		if err != nil || done.State != want || len(calls) != 1-i {
			t.Errorf("%d: %+v %v %v", i, done, calls, err)
		}
	}
	// A workspace is read from a copy that names the same folders.
	p.Project(map[string]string{"go.work": "go 1.24.0\n\nuse (\n\t.\n\t./a\n)\n\nreplace x.test/b => ./b\n", "a/go.mod": "module a\n"})
	p.u.Reads = []string{"go.work"}
	if done, _, err := p.install(); err != nil || done.State != machine.Made {
		t.Fatalf("%+v %v", done, err)
	}
	seen := p.Read("go.work.seen")
	for _, want := range []string{"\t" + p.Root + "\n", "\t" + p.Root + "/a\n", "=> " + p.Root + "/b"} {
		if !strings.Contains(seen+"\n", want) {
			t.Errorf("no %q in\n%s", want, seen)
		}
	}
	p.File(filepath.Join(p.Dir, "hook"), 0o644, "echo 'go: no'; exit 1")
	p.Project(map[string]string{"go.work": "go 1.24.0\n\nuse .\n"})
	if _, _, err := p.install(); err == nil || machine.Words(err) != "go: no" {
		t.Errorf("err %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(p.Data, "tools/cache/go-*")); len(left) > 0 {
		t.Errorf("left %v", left)
	}
	p.Project(map[string]string{"vendor/modules.txt": "# x\n"})
	if done, calls, err := p.install(); err != nil || done.State != machine.There || len(calls) > 0 {
		t.Errorf("vendored: %+v %v %v", done, calls, err)
	}
}

func TestSetup(t *testing.T) {
	w := machinetest.New(t, t.TempDir())
	run := func() (Done, error) {
		return Setup(context.Background(), w.Machine, w.Root, []string{"/first"}, []string{"A=b"})
	}
	script := func(end string) {
		w.Project(map[string]string{setupFile: "echo \"$PWD $PATH $A\" >> '" + w.Dir + "/ran'\n" + end + "\n"})
	}
	script("exit 0")
	for _, want := range []machine.State{machine.Made, machine.There} {
		if done, err := run(); err != nil || done.State != want {
			t.Errorf("%+v %v", done, err)
		}
	}
	root, _ := filepath.EvalSymlinks(w.Root)
	if got := w.Read("ran"); got != root+" /first:"+w.Bin+":/usr/bin:/bin b" && got != w.Root+" /first:"+w.Bin+":/usr/bin:/bin b" {
		t.Errorf("ran %q", got)
	}
	script("echo 'no: postgres://a:b@localhost/x'; exit 1")
	for i := range machine.ProjectSetupTriesMax + 2 {
		_, err := run()
		want := "no: postgres://localhost/x"
		if i >= machine.ProjectSetupTriesMax {
			want = ".lunafold/setup.sh failed 3 times and runs again when it changes"
		}
		if err == nil || machine.Words(err) != want {
			t.Errorf("%d: %v", i, err)
		}
	}
	if n := strings.Count(w.Read("ran"), "\n") + 1; n != 1+machine.ProjectSetupTriesMax {
		t.Errorf("ran %d times", n)
	}
	// One that did not end by itself does not count.
	script("touch '" + w.Dir + "/began'; sleep 60")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for !w.Has("began") && ctx.Err() == nil {
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
	}()
	for range machine.ProjectSetupTriesMax + 1 {
		if _, err := Setup(ctx, w.Machine, w.Root, nil, nil); err == nil || strings.Contains(err.Error(), "failed") {
			t.Errorf("err %v", err)
		}
	}
	script("true")
	if done, err := run(); err != nil || done.State != machine.Made {
		t.Errorf("%+v %v", done, err)
	}
}
