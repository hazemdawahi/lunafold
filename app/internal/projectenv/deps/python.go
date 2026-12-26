package deps

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"golang.org/x/mod/semver"
)

func (j *job) python(ctx context.Context) (Done, error) {
	bin := filepath.Join(j.dir, ".venv", "bin")
	whole := func() bool { // its Python is a link into <Data>/tools
		_, err := os.Stat(filepath.Join(bin, "python"))
		return err == nil
	}
	none := func() ([]string, error) { return nil, nil }
	done, err := j.folder(ctx, ".venv", whole, none, func() ([]string, error) { return j.venv(ctx) })
	if whole() { // also the one from before, when a new one could not be made
		done.Bin = bin
	}
	return done, err
}

var errBuilds = errors.New("the install would run the project's own build, which may write into the project's folder, so Lunafold leaves it")

func (j *job) venv(ctx context.Context) (notes []string, err error) {
	if j.u.Lock == "" && (j.u.Manager == needs.Poetry || j.u.Manager == needs.Pipenv) {
		return nil, errors.New(string(j.u.Manager) + " cannot install without its lock file and not write one, so Lunafold leaves it")
	}
	if j.u.Manager == needs.Uv && needs.Above(j.dir, needs.Uv) != "" {
		return nil, errors.New("uv would install the workspace that lies above this folder, so Lunafold leaves it")
	}
	itself, others := true, true // whether they build without a trace
	for _, folder := range j.locals() {
		if j.project != "" || j.clean(ctx, folder) {
			continue
		} else if folder == "." {
			itself = false
		} else {
			others = false
		}
	}
	if skips := j.u.Manager == needs.Poetry || j.u.Manager == needs.Uv && j.u.Lock != ""; !skips && !(itself && others) {
		return nil, errBuilds
	}
	if !itself || !others {
		notes = []string{"The packages that lie in the project itself are not installed, because their build runs code of the project or writes files that git " +
			"does not ignore. When it needs them: uv pip install -e ."}
	}
	exe, env := j.exe()
	args := []string{"uv", "venv", "--no-project", "--allow-existing", "--seed", "--python", exe, ".venv"}
	if j.project != "" {
		args = append(args, "--relocatable")
	}
	// With pip in it, a pip install in a README works here too.
	if err := j.run(ctx, env, args...); err != nil {
		return nil, err
	}
	// Up to Python 3.11, python -m venv gives a setuptools as well, and packages of that time use its pkg_resources without a word.
	if j.u.Manager != needs.Uv && semver.Compare("v"+j.version("python"), "v3.12") < 0 {
		if err := j.run(ctx, env, "uv", "pip", "install", "--python", ".venv", "setuptools<"+machine.ProjectSetuptools); err != nil {
			return nil, err
		}
	}
	switch j.u.Manager {
	case needs.Uv:
		if j.u.Lock == "" {
			args := []string{"uv", "pip", "install", "--python", ".venv", "-r", "pyproject.toml"}
			if j.table("pyproject.toml").Has("dependency-groups", "dev") {
				args = append(args, "--group", "dev")
			}
			return nil, j.run(ctx, env, args...)
		}
		args := []string{"uv", "sync", "--locked"}
		if notes != nil {
			args = append(args, "--no-install-local")
		}
		return notes, j.run(ctx, env, args...)
	case needs.Pip:
		args := []string{"uv", "pip", "install", "--python", ".venv"}
		included := map[string]bool{} // by a file before it, perhaps as a list of limits only
		for _, name := range j.u.Reads {
			for _, m := range includes.FindAllStringSubmatch(j.read(name), -1) {
				included[path.Join(path.Dir(name), m[1])] = true
			}
			if included[name] {
				continue
			}
			rel, err := filepath.Rel(filepath.FromSlash(cmp.Or(j.u.Folder, ".")), filepath.FromSlash(name))
			if err != nil {
				return nil, err
			}
			args = append(args, "-r", rel)
		}
		return nil, j.run(ctx, env, args...)
	case needs.Poetry:
		args := []string{"poetry", "install"}
		if !itself {
			args = append(args, "--no-root")
		}
		if !others {
			args = append(args, "--no-directory")
		}
		return notes, j.run(ctx, append(env, "POETRY_VIRTUALENVS_IN_PROJECT=true", "POETRY_NO_INTERACTION=1"), args...)
	case needs.Pipenv:
		env = append(env, "PIPENV_VENV_IN_PROJECT=1", "PIPENV_YES=1", "PIPENV_NOSPIN=1")
		if err := j.run(ctx, env, "pipenv", "verify"); err != nil { // sync takes a stale lock file without a word
			return nil, err
		}
		return nil, j.run(ctx, env, "pipenv", "sync", "--dev")
	}
	return nil, errors.New("projectenv: unknown manager " + string(j.u.Manager))
}

// exe is the unit's Python, and what every call of uv gets that works with a .venv of it.
func (j *job) exe() (exe string, env []string) {
	for _, t := range j.with {
		if t.Name == "python" {
			exe = filepath.Join(t.Bin, "python3")
		}
	}
	return exe, []string{"UV_PYTHON=" + exe, "UV_PYTHON_PREFERENCE=only-managed", "UV_NO_PROGRESS=1"}
}

var (
	includes = regexp.MustCompile(`(?m)^\s*(?:-r|-c|--requirement|--constraint)[\s=]*([^\s#]+)`)
	// The local packages of a uv.lock.
	lockLocal    = regexp.MustCompile(`(?m)^source = \{ (?:editable|directory) = "([^"]*)" \}`)
	cleanBackend = regexp.MustCompile(`^(?:hatchling|uv_build|flit_core|poetry\.core|pdm\.backend)\b`)
	// What makes a build run code of the project or write beside it, as a path of pyproject.toml.
	ownBuild = regexp.MustCompile(`^(?:build-system\.backend-path|tool\.(?:hatch\.(?:build\.(?:targets\.[^.]+\.)?|metadata\.)hooks|pdm\.(?:version|build)|poetry\.build|setuptools\.cmdclass))(?:\.|$)`)
	archive  = regexp.MustCompile(`\.(?:whl|zip|tar\.[a-z0-9]+|tgz)$`)
)

var (
	// What uv, poetry and pip say of a package that nobody built for a Python, and that does not build with it now.
	notBuilt = regexp.MustCompile(`(?i)failed to build|failed to download and build|failed building wheel|could not build wheels|build of a dependency failed|subprocess.exited|` +
		`metadata-generation-failed|no matching distribution|could not find a version|no solution found|doesn't have a source distribution or wheel|unable to find installation candidates`)
	// Two that no Python helps: they are never built before, and a library of the system is missing.
	noLibrary = regexp.MustCompile(`pg_config executable not found|MYSQLCLIENT_CFLAGS|mysql_config not found`)
)

// TooNew says that packages did not install in a way that an older Python may cure.
func TooNew(err error) bool {
	var e *machine.ExitError
	return errors.As(err, &e) && notBuilt.MatchString(e.Tail) && !noLibrary.MatchString(e.Tail)
}

// table is a TOML file of the unit, nil when it cannot be read.
func (j *job) table(name string) needs.Table {
	t, _ := needs.ReadTOML([]byte(j.read(j.in(name))))
	return t
}

// locals are the folders of the packages that the install builds from files of this machine, below the unit's; "." is its own.
func (j *job) locals() (all []string) {
	add := func(p string) {
		if p != "" && !archive.MatchString(p) {
			all = append(all, path.Clean(p))
		}
	}
	file := "pyproject.toml"
	switch {
	case j.u.Manager == needs.Pip:
		for _, name := range j.u.Reads {
			if path.Base(name) == "setup.py" {
				add(".")
				continue
			}
			for line := range strings.Lines(j.read(name)) {
				add(localRequirement(line))
			}
		}
		return all
	case j.u.Manager == needs.Uv && j.u.Lock != "":
		for _, m := range lockLocal.FindAllStringSubmatch(j.read(j.u.Lock), -1) {
			add(m[1])
		}
		return all
	case j.u.Manager == needs.Pipenv:
		file = "Pipfile"
	}
	t := j.table(file)
	switch {
	case j.u.Manager == needs.Poetry && t.Get("tool", "poetry", "package-mode") != "false":
		add(".")
	case j.u.Manager == needs.Uv && slices.ContainsFunc(t.List("project", "dynamic"), func(s string) bool { return strings.HasSuffix(s, "dependencies") }):
		add(".")
	}
	for k, v := range t {
		parts := strings.Split(k, "\x00")
		listed := strings.HasPrefix(k, "tool\x00uv\x00sources\x00") || file == "Pipfile" || strings.HasPrefix(k, "tool\x00poetry\x00") && strings.Contains(k, "dependencies\x00")
		switch last := parts[len(parts)-1]; {
		case listed && (last == "path" || last == "file"):
			add(localRequirement("x @ file:" + v))
		case listed && last == "workspace" && v == "true":
			add(parts[len(parts)-2]) // somewhere in the workspace: it counts as one that is not clean
		case parts[0] == "dependency-groups" || strings.HasPrefix(k, "project\x00") && strings.HasSuffix(parts[1], "dependencies"):
			add(localRequirement(v))
		}
	}
	return all
}

// localRequirement is the path that a requirement names, "" when it names none: "-e .", "libs/x", "x @ file:./libs/x".
func localRequirement(line string) string {
	line, _, _ = strings.Cut(" "+line, " #")
	line = strings.TrimSpace(line)
	for _, option := range []string{"--editable", "-e"} {
		if rest, ok := strings.CutPrefix(line, option); ok {
			line = strings.TrimLeft(rest, " =")
		}
	}
	name, at, named := strings.Cut(line, "@")
	if strings.Contains(line, "://") && !strings.Contains(line, "file:") || strings.HasPrefix(line, "-") {
		return ""
	}
	if named && !strings.Contains(name, "/") {
		line = strings.TrimSpace(at)
	}
	line, file := strings.CutPrefix(line, "file:")
	line, _, _ = strings.Cut(strings.TrimPrefix(line, "//"), ";")
	line, _, _ = strings.Cut(line, "[")
	if line = strings.TrimSpace(line); !file && line != "." && line != ".." && !strings.Contains(line, "/") {
		return ""
	}
	return line
}

// clean says whether a package of the project builds without running code of the project, and without a file that git shows.
func (j *job) clean(ctx context.Context, folder string) bool {
	if j.read(j.in(folder+"/pyproject.toml")) == "" {
		return false
	}
	t := j.table(folder + "/pyproject.toml")
	for k := range t {
		if ownBuild.MatchString(strings.ReplaceAll(k, "\x00", ".")) {
			return false
		}
	}
	backend := t.Get("build-system", "build-backend")
	if backend == "" && t.Has("tool", "poetry") {
		backend = "poetry.core"
	}
	switch {
	case t.Get("tool", "hatch", "version", "source") == "code":
		return false
	case cleanBackend.MatchString(backend):
		return true
	case t != nil && (backend == "" || strings.HasPrefix(backend, "setuptools.")): // it writes beside the sources
		return j.read(j.in(folder+"/setup.py")) == "" && !strings.Contains(j.read(j.in(folder+"/setup.cfg")), "cmdclass") &&
			j.ignores(ctx, folder+"/lunafold.egg-info/x", folder+"/src/lunafold.egg-info/x", folder+"/build/x")
	}
	return false
}
