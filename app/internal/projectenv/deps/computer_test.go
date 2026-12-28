package deps

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/tools"
)

// here installs on a person's computer, in a copy of the project as the caller of Here makes it, and gives the calls with
// DIR for the copy.
func (p *project) here(ctx context.Context, may machine.Allowed) (Done, []string, error) {
	p.T.Helper()
	p.UvHere()
	p.Machine.Computer = &machine.Computer{}
	box, err := filepath.EvalSymlinks(p.T.TempDir())
	if err != nil {
		p.T.Fatal(err)
	}
	may.Copy = filepath.Join(box, "project")
	names := slices.Clone(p.u.Reads)
	if may.Whole {
		names = nil
		_ = filepath.WalkDir(p.Root, func(at string, d fs.DirEntry, err error) error {
			if name, _ := filepath.Rel(p.Root, at); err == nil && d.Type().IsRegular() && !strings.Contains(at, "node_modules") {
				names = append(names, name)
			}
			return err
		})
	}
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(p.Root, name))
		if err != nil {
			p.T.Fatal(err)
		}
		p.File(filepath.Join(may.Copy, name), 0o644, string(b))
	}
	if !may.Whole {
		if err := Alone(may.Copy, p.u); err != nil {
			p.T.Fatal(err)
		}
	}
	with, err := tools.For(ctx, p.Machine, may.Copy, p.u)
	if err != nil {
		p.T.Fatal(err)
	}
	p.Calls()
	done, err := Here(ctx, p.Machine, p.Root, p.u, with, may)
	calls := p.Calls()
	for i := range calls {
		calls[i] = strings.ReplaceAll(calls[i], may.Copy, "DIR")
		if at := strings.Index(calls[i], p.Data); at >= 0 {
			rest := calls[i][at:]
			calls[i] = calls[i][:at] + "PY" + rest[strings.Index(rest, " "):]
		}
	}
	if left, _ := filepath.Glob(filepath.Join(p.Root, ".lunafold-tmp-*")); len(left) > 0 {
		p.T.Errorf("left %q", left)
	}
	return done, calls, err
}

var (
	packageLock = map[string]string{"package.json": `{"scripts":{"postinstall":"x"}}`, "package-lock.json": "{}"}
	uvLock      = map[string]string{"pyproject.toml": "[project]\n", "uv.lock": "[[package]]\nname = \"x\"\nsource = { editable = \".\" }\n"}
)

// On a computer the manager's own command runs, always from the lock file, and with the person's own stores.
func TestCommandsOnAComputer(t *testing.T) {
	const npm, venv = " --prefix DIR --no-audit --no-fund --no-update-notifier", "uv venv --no-project --relocatable --python PY .venv"
	const pnpm = " --config.extend-node-path=false --config.strict-dep-builds=false"
	pnpmLock := map[string]string{"package.json": "{}", "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"}
	whole := machine.Allowed{Whole: true}
	for what, tc := range map[string]struct {
		u     needs.Unit
		files map[string]string
		may   machine.Allowed
		calls []string
	}{
		"npm":                  {node(needs.Npm, "package-lock.json"), packageLock, machine.Allowed{}, []string{"npm ci" + npm}},
		"npm, no scripts":      {node(needs.Npm, "package-lock.json"), packageLock, machine.Allowed{Whole: true, NoScripts: true}, []string{"npm ci" + npm + " --ignore-scripts"}},
		"npm, no lock file":    {node(needs.Npm, ""), map[string]string{"package.json": "{}"}, whole, []string{"npm install --no-package-lock" + npm}},
		"pnpm":                 {node(needs.Pnpm, "pnpm-lock.yaml"), pnpmLock, machine.Allowed{}, []string{"pnpm install --frozen-lockfile" + pnpm + " --ignore-workspace"}},
		"pnpm of a workspace":  {node(needs.Pnpm, "pnpm-lock.yaml"), with(pnpmLock, "pnpm-workspace.yaml", "packages: []\n"), whole, []string{"pnpm install --frozen-lockfile" + pnpm}},
		"yarn 1":               {node(needs.Yarn, "yarn.lock"), map[string]string{"package.json": "{}", "yarn.lock": "# yarn lockfile v1\n"}, machine.Allowed{}, []string{"yarn install --frozen-lockfile --non-interactive"}},
		"yarn 4":               {node(needs.Yarn, "yarn.lock"), map[string]string{"package.json": "{}", "yarn.lock": berryLock}, whole, []string{"yarn config get nodeLinker", "yarn install --immutable"}},
		"bun":                  {node(needs.Bun, "bun.lock"), map[string]string{"package.json": "{}", "bun.lock": "{}"}, whole, []string{"bun install --frozen-lockfile"}},
		"uv":                   {python(needs.Uv, "uv.lock", "pyproject.toml"), uvLock, machine.Allowed{}, []string{venv, "uv sync --frozen --no-install-local --no-build"}},
		"uv, with the project": {python(needs.Uv, "uv.lock", "pyproject.toml"), uvLock, machine.Allowed{Whole: true, At: time.UnixMilli(1e12)}, []string{venv, "uv sync --frozen"}},
		"pip": {python(needs.Pip, "", "requirements.txt"), map[string]string{"requirements.txt": "x\n"}, whole,
			[]string{"uv venv --no-project --allow-existing --seed --python PY .venv --relocatable", "uv pip install --python .venv -r requirements.txt"}},
		"poetry": {python(needs.Poetry, "poetry.lock", "pyproject.toml"), map[string]string{"pyproject.toml": "[tool.poetry]\nname = \"x\"\n", "poetry.lock": "# Poetry 2.1.0\n"}, whole,
			[]string{"uv venv --no-project --allow-existing --seed --python PY .venv --relocatable", "poetry install"}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p := start(t, tc.u, maps.Clone(tc.files))
			run := p.Machine.Run
			var envs []string
			p.Machine.Run = func(ctx context.Context, c machine.Command) error {
				envs = append(envs, c.Env...)
				return run(ctx, c)
			}
			done, calls, err := p.here(context.Background(), tc.may)
			if err != nil || done.State != machine.Made {
				t.Fatalf("%+v %v", done, err)
			}
			if !slices.Equal(calls, tc.calls) {
				t.Errorf("calls\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(tc.calls, "\n"))
			}
			for _, kv := range envs {
				if strings.Contains(kv, "tools/cache") {
					t.Errorf("a store of its own: %s", kv)
				}
			}
			if limit := slices.Contains(envs, "UV_EXCLUDE_NEWER=2001-09-09T01:46:40Z"); limit != !tc.may.At.IsZero() {
				t.Errorf("tools of a build that are newer than the install before: %q", envs)
			}
			if folder := map[bool]string{true: "node_modules/odd", false: ".venv/lib/idna"}[tc.u.Language == needs.Node]; !p.Has("project/" + folder) {
				t.Errorf("no %s in the project", folder)
			}
			p.Clean()
		})
	}
}

func with(files map[string]string, name, text string) map[string]string {
	files = maps.Clone(files)
	files[name] = text
	return files
}

// An install of the packages alone sees nothing of the project but what names them.
func TestAloneIsWithoutTheProject(t *testing.T) {
	u := node(needs.Npm, "package-lock.json")
	u.Members, u.Reads = []string{"packages/*"}, append(u.Reads, "packages/a/package.json", "packages/b/package.json")
	files := with(packageLock, "packages/a/package.json", `{"name":"a","bin":{"one":"./dist/one.js","out":"../../../x"},"scripts":{"prepare":"x"},"dependencies":{"b":"1"},"msw":{"x":1}}`)
	files["packages/b/package.json"], files["packages/a/other.js"] = `{"name":"b","bin":"b.js"}`, "x"
	p := start(t, u, files)
	p.File(filepath.Join(p.Dir, "with-workspace"), 0o644, "")
	copied := ""
	p.File(filepath.Join(p.Dir, "hook"), 0o644, `find . -type f ! -path '*/node_modules/*' ! -path './.git/*' | sort > "$W/seen"; cat packages/a/package.json package.json >> "$W/seen"`)
	done, _, err := p.here(context.Background(), machine.Allowed{})
	if err != nil || done.State != machine.Made {
		t.Fatalf("%+v %v", done, err)
	}
	copied = p.Read("seen")
	if want := "./package-lock.json\n./package.json\n./packages/a/dist/one.js\n./packages/a/package.json\n./packages/b/b.js\n./packages/b/package.json\n" +
		`{"bin":{"one":"./dist/one.js","out":"../../../x"},"dependencies":{"b":"1"},"name":"a"}{}`; copied != want {
		t.Errorf("the install saw\n%s\nwant\n%s", copied, want)
	}
	for name, want := range map[string]bool{"node_modules/@s/esb/built": true, "packages/a/node_modules/deep": true, "node_modules/.gitignore": true, "built": false, "packages/a/dist": false} {
		if p.Has("project/"+name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
	if to, _ := os.Readlink(filepath.Join(p.Root, "node_modules/a")); to != "../packages/a" {
		t.Errorf("the link of the workspace leads to %q", to)
	}
	want := []Own{{"postinstall", "x", true}, {"packages/a: prepare", "x", true}}
	if got := OwnPart(p.Root, u); !slices.Equal(got, want) {
		t.Errorf("the own part is %v", got)
	}
	p.File(filepath.Join(p.Root, "packages/b/package.json"), 0o644, `{"directories":{"bin":"x"}}`)
	if err := Alone(p.Root, u); err == nil {
		t.Error("programs that only a folder names")
	}
}

// With the project's own files its scripts run too, and what they make beside the packages comes along.
func TestWholeBringsWhatItsScriptsMade(t *testing.T) {
	files := with(packageLock, "src/a.js", "1")
	files[".made/a.js"] = "1"
	p := start(t, node(needs.Npm, "package-lock.json"), files)
	p.File(filepath.Join(p.Dir, "hook"), 0o644, "echo 2 > src/a.js; echo x > src/b.js; echo x > .made/b.js; mkdir -p dist/x; echo x > dist/x/y; echo new > here.txt; echo x > .git/config")
	p.File(filepath.Join(p.Root, "here.txt"), 0o644, "mine")
	if done, _, err := p.here(context.Background(), machine.Allowed{Whole: true}); err != nil || done.State != machine.Made {
		t.Fatalf("%+v %v", done, err)
	}
	for name, want := range map[string]string{"src/a.js": "1", "src/b.js": "x", ".made/b.js": "x", "dist/x/y": "x", "here.txt": "mine"} {
		if got := p.Read("project/" + name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
	if !p.Has("project/built") || p.Has("project/.git/config") && p.Read("project/.git/config") == "x" {
		t.Error("the project's own script made nothing, or git of the copy came along")
	}
	p.File(filepath.Join(p.Dir, "own-fails"), 0o644, "")
	if err := os.RemoveAll(filepath.Join(p.Root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.here(context.Background(), machine.Allowed{Whole: true}); machine.Words(err) != "the own script is broken" || p.Has("project/node_modules") {
		t.Errorf("an own script that fails: %v", err)
	}
	if done, _, err := p.here(context.Background(), machine.Allowed{}); err != nil || done.State != machine.Made {
		t.Errorf("without it: %+v %v", done, err)
	}
}

// What is there stays, but for a folder with nothing but what tools keep in it, and unless the owner asked for new packages.
func TestAComputerLeavesWhatIsThere(t *testing.T) {
	u := node(needs.Npm, "package-lock.json")
	u.Members, u.Reads = []string{"packages/*"}, append(u.Reads, "packages/a/package.json")
	p := start(t, u, with(packageLock, "packages/a/package.json", "{}"))
	p.File(filepath.Join(p.Dir, "with-workspace"), 0o644, "")
	mine := func(names ...string) {
		t.Helper()
		for _, dir := range []string{"node_modules", "packages/a/node_modules"} {
			if err := os.RemoveAll(filepath.Join(p.Root, dir)); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range names {
			p.File(filepath.Join(p.Root, name), 0o644, "mine")
		}
	}
	mine("node_modules/mine/index.js")
	if done, _, err := p.here(context.Background(), machine.Allowed{}); err != nil || done.State != machine.There || p.Has("project/node_modules/odd") || p.Has("project/packages/a/node_modules") {
		t.Errorf("a folder of the person: %+v %v", done, err)
	}
	if done, _, err := p.here(context.Background(), machine.Allowed{Whole: true, Replace: yes}); err != nil || done.State != machine.Made || p.Has("project/node_modules/mine") || !p.Has("project/node_modules/odd") {
		t.Errorf("the owner asked for new ones: %+v %v", done, err)
	}
	mine("node_modules/.cache/x", "packages/a/node_modules/.cache/x", "packages/a/node_modules/.gitignore")
	if done, _, err := p.here(context.Background(), machine.Allowed{}); err != nil || done.State != machine.Made || p.Read("project/node_modules/.cache/x") != "mine" ||
		p.Read("project/packages/a/node_modules/.cache/x") != "mine" || !p.Has("project/node_modules/odd") || !p.Has("project/packages/a/node_modules/deep") {
		t.Errorf("a folder with nothing but a tool's cache: %+v %v", done, err)
	}
	mine("packages/a/node_modules/mine/index.js")
	if _, _, err := p.here(context.Background(), machine.Allowed{}); !errors.Is(err, ErrInTheWay) || p.Has("project/node_modules") || p.Read("project/packages/a/node_modules/mine/index.js") != "mine" {
		t.Errorf("a folder in the way: %v", err)
	}
	mine()
	other := p.T.TempDir()
	if err := os.Symlink(other, filepath.Join(p.Root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if done, _, err := p.here(context.Background(), machine.Allowed{}); err != nil || done.State != machine.There {
		t.Errorf("a link: %+v %v", done, err)
	}
	if done, _, err := p.here(context.Background(), machine.Allowed{Whole: true, Replace: yes}); err != nil || done.State != machine.Made || !isDir(filepath.Join(p.Root, "node_modules")) || !isDir(other) {
		t.Errorf("in place of a link: %+v %v", done, err)
	}
	p.File(filepath.Join(p.Root, ".lunafold-tmp-node_modules-old/x"), 0o644, "x") // here looks that it is gone
	mine()
	if _, _, err := p.here(context.Background(), machine.Allowed{}); err != nil {
		t.Error(err)
	}
}

func isDir(name string) bool { st, err := os.Lstat(name); return err == nil && st.IsDir() }

// Whatever ends an install, the project has nothing of it.
func TestAComputerThatStops(t *testing.T) {
	p := start(t, node(needs.Npm, "package-lock.json"), maps.Clone(packageLock))
	p.File(filepath.Join(p.Dir, "hook"), 0o644, "echo > \"$W/half\"; sleep 60")
	ctx, end := context.WithCancelCause(context.Background())
	defer end(nil)
	why := errors.New("the owner switched it off")
	go func() {
		for !p.Has("half") && ctx.Err() == nil {
			time.Sleep(10 * time.Millisecond)
		}
		end(why)
	}()
	if _, _, err := p.here(ctx, machine.Allowed{}); !errors.Is(err, why) || p.Has("project/node_modules") {
		t.Errorf("%v, node_modules %v", err, p.Has("project/node_modules"))
	}
}

func TestAComputerWithoutRoom(t *testing.T) {
	p := start(t, node(needs.Npm, "package-lock.json"), maps.Clone(packageLock))
	p.Machine.Free = func(string) (int64, int64, error) { return 15e9, 100e9, nil }
	const bytes = 4_000_000_000
	var full *machine.NoRoom
	if _, _, err := p.here(context.Background(), machine.Allowed{Bytes: bytes}); !errors.As(err, &full) || full.Need != bytes/100*contract.ComputerInstallRoomPercent {
		t.Errorf("%v", err)
	}
	if _, _, err := p.here(context.Background(), machine.Allowed{Bytes: 1e6}); err != nil {
		t.Error(err)
	}
}

// A .venv that was made in the copy works in the project.
func TestAVenvThatMoves(t *testing.T) {
	p := start(t, python(needs.Poetry, "poetry.lock", "pyproject.toml"), map[string]string{"pyproject.toml": "[tool.poetry]\nname = \"x\"\n", "poetry.lock": "# Poetry 2.1.0\n"})
	const site = ".venv/lib/python3.12/site-packages"
	p.File(filepath.Join(p.Dir, "hook"), 0o644, `here=$PWD; mkdir -p `+site+`/x-1.dist-info .venv/bin
printf '#!%s/.venv/bin/python\nimport x\n' "$here" > .venv/bin/plain
printf "#!/bin/sh\n'''exec' \"%s/.venv/bin/python\" \"\$0\" \"\$@\"\n' '''\nimport x\n" "$here" > .venv/bin/long
printf '#!/usr/bin/env python\n' > .venv/bin/other
echo "$here/src" > `+site+`/x.pth
printf '{"url":"file://%s"}' "$here" > `+site+`/x-1.dist-info/direct_url.json`)
	if _, _, err := p.here(context.Background(), machine.Allowed{Whole: true}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"bin/plain": relocatable + "import x", "bin/other": "#!/usr/bin/env python",
		"bin/long": "#!/bin/sh\n'''exec' \"" + p.Root + "/.venv/bin/python\" \"$0\" \"$@\"\n' '''\nimport x",
		strings.TrimPrefix(site, ".venv/") + "/x.pth": p.Root + "/src", strings.TrimPrefix(site, ".venv/") + "/x-1.dist-info/direct_url.json": `{"url":"file://` + p.Root + `"}`} {
		if got := p.Read("project/.venv/" + name); got != want {
			t.Errorf("%s is\n%s\nwant\n%s", name, got, want)
		}
	}
}

// The client that Prisma makes of the project's schema is a part of the project.
func TestPrismaIsTheProjectsOwn(t *testing.T) {
	p := start(t, node(needs.Npm, "package-lock.json"), map[string]string{"package.json": "{}", "package-lock.json": "{}", "prisma/schema.prisma": "x"})
	if got := OwnPart(p.Root, p.u); got != nil {
		t.Errorf("without its package: %v", got)
	}
	p.File(filepath.Join(p.Root, "node_modules/@prisma/client/package.json"), 0o644, `{"name":"@prisma/client","scripts":{"postinstall":"node x"}}`)
	if got := OwnPart(p.Root, p.u); !slices.Equal(got, []Own{{"@prisma/client", "prisma generate", true}}) {
		t.Errorf("without its client: %v", got)
	}
	p.File(filepath.Join(p.Root, "node_modules/.prisma/client/schema.prisma"), 0o644, "x")
	if got := OwnPart(p.Root, p.u); got != nil {
		t.Errorf("a client that is made: %v", got)
	}
	husky := start(t, node(needs.Npm, ""), map[string]string{"package.json": `{"scripts":{"prepare":"husky"}}`})
	if got := OwnPart(husky.Root, husky.u); !slices.Equal(got, []Own{{"prepare", "husky", false}}) {
		t.Errorf("a hook of git: %v", got)
	}
}

func yes() bool { return true }
