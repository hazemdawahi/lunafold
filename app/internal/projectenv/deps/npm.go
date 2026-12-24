package deps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/tools"
)

// calm keeps a manager from asking a question, husky from changing .git/config, and yarn from running a yarn of the project.
var calm = []string{"CI=true", "HUSKY=0", "YARN_IGNORE_PATH=1"}

func npm(args ...string) []string {
	return append(append([]string{"npm"}, args...), contract.MachineNpmConfigArgs()...)
}

func (j *job) node(ctx context.Context) (Done, error) {
	env, args, err := j.nodeInstall()
	if err != nil {
		return Done{}, err
	}
	return j.folder(ctx, "node_modules", func() bool { return true }, j.below, func() ([]string, error) {
		if err := j.home(ctx); err != nil {
			return nil, err
		}
		env = append(env, "LUNAFOLD_CACHES="+filepath.Join(j.m.Data, "tools", "cache"), "LUNAFOLD_PRISMA="+j.prisma(ctx))
		if err := j.script(ctx); err != nil {
			return nil, err
		}
		if err := j.run(ctx, append(env, j.pnpmBuilds()...), args...); err != nil {
			return nil, err
		}
		if j.u.Manager == needs.Yarn || j.u.Manager == needs.Bun {
			if err := j.build(ctx, env); err != nil {
				return nil, err
			}
		}
		dirs, err := j.below()
		return j.ownScripts(dirs), err
	})
}

// scriptShell is what npm and pnpm start every install script with, and npm rebuild those of yarn and bun: with -c and the
// script, in the package's folder. It leaves out the project's own scripts, which are not below a node_modules, and those that
// the project's manager would not run. INIT_CWD is where a package looks for the project that it writes into (msw, husky), so
// it leads nowhere, but for the client that Prisma makes of the project's schema.
const scriptShell = `#!/bin/sh
case $PWD/ in
*/node_modules/@prisma/client/) INIT_CWD=$LUNAFOLD_PRISMA ;;
*/node_modules/* | "$LUNAFOLD_CACHES"/*) INIT_CWD=/ ;;
*) exit 0 ;;
esac
export INIT_CWD
case " $LUNAFOLD_NOT " in *" $npm_package_name "*) exit 0 ;; esac
case " $LUNAFOLD_ONLY " in
"  " | *" $npm_package_name "* | *" $npm_package_name@$npm_package_version "*) ;;
*) exit 0 ;;
esac
case " $LUNAFOLD_OPTIONAL " in *" $npm_package_name "*) /bin/sh "$@"; exit 0 ;; esac
exec /bin/sh "$@"
`

func (j *job) shell() string { return filepath.Join(j.m.Data, "tools", "script-shell") }

// script writes the script shell. Another install may read the one that is there.
func (j *job) script(ctx context.Context) error {
	return j.m.Do(ctx, machine.Command{Name: "packages", Dir: j.dir, Stdin: []byte(scriptShell), Limit: machine.ProjectAskLimitMs * time.Millisecond,
		Args: []string{"sh", "-c", `cat > "$1.$$" && chmod 755 "$1.$$" && mv "$1.$$" "$1"`, "sh", j.shell()}})
}

// nodeInstall is the command that installs without a change to the lock file. npm and pnpm run the install scripts in it.
func (j *job) nodeInstall() (env, args []string, err error) {
	lock := j.u.Lock != ""
	env = slices.Clone(calm)
	pick := func(with, without string, more ...string) []string {
		if lock {
			more = append([]string{with}, more...)
		} else {
			more = append([]string{without}, more...)
		}
		return append([]string{string(j.u.Manager), "install"}, more...)
	}
	switch j.u.Manager {
	case needs.Npm: // without --prefix it would work in a workspace that lies above the folder
		more := []string{"--prefix", j.dir, "--script-shell=" + j.shell(), "--no-audit", "--no-fund"}
		if lock {
			return env, npm(append([]string{"ci"}, more...)...), nil
		}
		return env, npm(append([]string{"install", "--no-package-lock"}, more...)...), nil
	case needs.Pnpm:
		if !lock && !j.before("12.0.0") {
			return nil, nil, errors.New("pnpm 12 and later cannot build a package without a pnpm-lock.yaml, so Lunafold leaves it")
		}
		// The version is the project's own already. pnpm 11 writes packages that it did not build, or that are very new, into
		// pnpm-workspace.yaml: so it builds all, and the script shell leaves some out.
		if j.before("11.0.0") {
			env = append(env, "npm_config_manage_package_manager_versions=false")
		} else {
			env = append(env, "pnpm_config_pm_on_fail=ignore", "pnpm_config_save=false", "pnpm_config_dangerously_allow_all_builds=true")
		}
		args = pick("--frozen-lockfile", "--no-lockfile", "--config.script-shell="+j.shell())
		if j.read(j.in("pnpm-workspace.yaml")) == "" {
			args = append(args, "--ignore-workspace") // of one that lies above the folder
		}
		return env, args, nil
	case needs.Bun:
		return env, pick("--frozen-lockfile", "--no-save", "--ignore-scripts"), nil
	case needs.Yarn:
		if j.before("2.0.0") {
			return env, pick("--frozen-lockfile", "--no-lockfile", "--ignore-scripts"), nil
		}
		if !lock {
			return nil, nil, errors.New("yarn 2 and later cannot install without a yarn.lock and not write one, so Lunafold leaves it")
		}
		// A cache in the project (.yarn/cache) stays as it is.
		env = append(env, "YARN_ENABLE_GLOBAL_CACHE=true", "YARN_ENABLE_TELEMETRY=0")
		quiet := "--mode=skip-build"
		if j.before("3.0.0") {
			quiet = "--skip-builds"
		}
		return env, []string{"yarn", "install", "--immutable", quiet}, nil
	}
	return nil, nil, fmt.Errorf("projectenv: unknown manager %q", j.u.Manager)
}

// before says whether the unit's manager is older than a version.
func (j *job) before(version string) bool {
	return semver.Compare("v"+j.version(string(j.u.Manager)), "v"+version) < 0
}

// home looks whether yarn and bun would install in this folder, and yarn 2 or later without a file that shows up in git.
func (j *job) home(ctx context.Context) error {
	classic := j.before("2.0.0")
	switch {
	case j.u.Manager == needs.Bun || j.u.Manager == needs.Yarn && classic && len(j.u.Members) == 0:
		if needs.Above(j.dir, j.u.Manager) != "" {
			return fmt.Errorf("%s would install the workspace that lies above this folder, so Lunafold leaves it", j.u.Manager)
		}
	case j.u.Manager == needs.Yarn && !classic:
		linker, err := j.m.Ask(ctx, j.command(calm, "yarn", "config", "get", "nodeLinker"))
		if err != nil {
			return err
		}
		if linker != "node-modules" {
			return fmt.Errorf("yarn's %q mode writes into the project's folder or a store of its own, so Lunafold leaves it", machine.Line(linker))
		}
		if last := tools.LastYarn(j.read(j.u.Lock)); last != "" && !j.before(last) && j.version("yarn") != last {
			return fmt.Errorf("yarn %s would renew the project's older yarn.lock and write into .yarnrc.yml, so Lunafold leaves it", j.version("yarn"))
		}
		if !j.ignores(ctx, ".yarn/install-state.gz") {
			return errors.New("yarn writes .yarn/install-state.gz, which git does not ignore here, so Lunafold leaves it")
		}
	}
	return nil
}

// pack is what Lunafold reads of a package.json.
type pack struct {
	Scripts             map[string]string
	TrustedDependencies *[]string
	DependenciesMeta    map[string]struct{ Built *bool }
	Prisma              struct{ Schema string }
}

func (j *job) own(folder string) (p pack) {
	_ = json.Unmarshal([]byte(j.read(j.in(folder+"/package.json"))), &p)
	return p
}

var errOutside = errors.New("a package of the workspace lies outside of the project, where the install would change things too, so Lunafold leaves it")

// below finds the node_modules of a workspace's packages. It is an error when one of these is not in the unit's folder: the
// managers follow a link, and empty its node_modules.
func (j *job) below() (out []string, err error) {
	for _, p := range j.u.Members {
		if strings.Contains(p, "..") || path.IsAbs(p) || strings.Contains(p, "{") && strings.Contains(p, ".") {
			return nil, errOutside
		}
	}
	if len(j.u.Members) == 0 {
		return nil, nil
	}
	real, err := filepath.EvalSymlinks(j.dir)
	if err != nil {
		return nil, err
	}
	err = filepath.WalkDir(j.dir, func(at string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			return nil
		} else if err != nil || at == j.dir {
			return err
		}
		name, _ := filepath.Rel(j.dir, at)
		name = filepath.ToSlash(name)
		switch {
		case d.Name() == "node_modules":
			if folder := path.Dir(name); folder != "." && j.u.Takes(folder) {
				out = append(out, name)
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
		case d.Type()&fs.ModeSymlink != 0 && (j.u.Takes(name) || j.u.Takes(name+"/x")):
			to, err := filepath.EvalSymlinks(at)
			if st, serr := os.Stat(at); err != nil || serr != nil || !st.IsDir() {
				return nil
			}
			inside, err := filepath.Rel(real, to)
			if err != nil || !filepath.IsLocal(inside) {
				return errOutside
			}
			if _, err := os.Lstat(filepath.Join(to, "node_modules")); err == nil && inside != "." {
				out = append(out, filepath.ToSlash(inside)+"/node_modules")
			}
		case d.IsDir() && strings.HasPrefix(d.Name(), "."):
			return filepath.SkipDir
		}
		return nil
	})
	slices.Sort(out)
	return slices.Compact(out), err
}

var prismaOutput = regexp.MustCompile(`(?m)^\s*output\s*=\s*"([^"]+)"`)

// prisma is the folder where the package @prisma/client looks for the project's schema, to make its client from it: none
// when that client goes to a place that syncs.
func (j *job) prisma(ctx context.Context) string {
	for _, schema := range []string{"prisma/schema.prisma", "schema.prisma", j.own(".").Prisma.Schema} {
		if schema = path.Clean(schema); !filepath.IsLocal(schema) {
			continue
		}
		for _, m := range prismaOutput.FindAllStringSubmatch(j.read(j.in(schema)), -1) {
			to := path.Join(path.Dir(schema), m[1])
			if !strings.Contains("/"+to+"/", "/node_modules/") && (!filepath.IsLocal(to) || !j.ignores(ctx, to+"/x")) {
				return "/"
			}
		}
	}
	return j.dir
}

// only is the setting of the script shell for some packages; "(none)" is the name of none.
func only(names []string) string {
	if len(names) == 0 {
		return "LUNAFOLD_ONLY=(none)"
	}
	return "LUNAFOLD_ONLY=" + strings.Join(names, " ")
}

func (j *job) pnpmBuilds() []string {
	if j.u.Manager != needs.Pnpm || j.before("11.0.0") {
		return nil
	}
	names, all := needs.PnpmBuilds(j.read(j.in("pnpm-workspace.yaml")))
	if all {
		return nil
	}
	return []string{only(names)}
}

// build runs the install scripts of the packages that yarn or bun put there, as far as that manager would.
func (j *job) build(ctx context.Context, env []string) error {
	allowed, err := j.allowed(ctx)
	if err != nil || slices.Contains(allowed, only(nil)) {
		return err
	}
	env = append(env, allowed...)
	// npm 12 asks the project for a list that only npm knows, so it runs all, and the script shell leaves some out.
	args := npm("rebuild", "--prefix", j.dir, "--script-shell="+j.shell(), "--dangerously-allow-all-scripts=true")
	err = j.run(ctx, env, args...)
	var code interface{ ExitCode() int }
	if !errors.As(err, &code) || ctx.Err() != nil {
		return err
	}
	// Once more, where one that a package can do without stops nothing.
	out, asked := j.m.Ask(ctx, j.command(calm, npm("query", ".optional:not(:extraneous)", "--prefix", j.dir)...))
	var optional []struct{ Name string }
	if asked != nil || json.Unmarshal([]byte(out), &optional) != nil || len(optional) == 0 {
		return err
	}
	names := "LUNAFOLD_OPTIONAL="
	for _, p := range optional {
		names += p.Name + " "
	}
	return j.run(ctx, append(env, names), args...)
}

var forbidden = regexp.MustCompile(`(?m)^\s*"?(?:--install\.)?ignore-scripts"?[\s=]+"?true\b`)

// allowed says for the script shell what yarn and bun would run.
func (j *job) allowed(ctx context.Context) ([]string, error) {
	own := j.own(".")
	if j.u.Manager == needs.Bun {
		settings, _ := needs.ReadTOML([]byte(j.read(j.in("bunfig.toml"))))
		if settings.Get("install", "ignoreScripts") == "true" || forbidden.MatchString(j.read(j.in(".npmrc"))) {
			return []string{only(nil)}, nil
		}
		if own.TrustedDependencies != nil {
			return []string{only(*own.TrustedDependencies)}, nil
		}
		out, err := j.m.Ask(ctx, j.command(calm, "bun", "pm", "default-trusted"))
		var trusted []string
		for line := range strings.Lines(out) {
			if name, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); ok {
				trusted = append(trusted, name)
			}
		}
		return []string{only(trusted)}, err
	}
	if j.before("2.0.0") {
		if forbidden.MatchString(j.read(j.in(".yarnrc"))) { // yarn takes no notice of this setting in an .npmrc, and bun does
			return []string{only(nil)}, nil
		}
		return nil, nil
	}
	enabled, err := j.m.Ask(ctx, j.command(calm, "yarn", "config", "get", "enableScripts"))
	var yes, no []string
	for name, meta := range own.DependenciesMeta {
		if at := strings.LastIndex(name, "@"); at > 0 {
			name = name[:at]
		}
		if meta.Built != nil && *meta.Built {
			yes = append(yes, name)
		} else if meta.Built != nil {
			no = append(no, name)
		}
	}
	if enabled == "true" {
		return []string{"LUNAFOLD_NOT=" + strings.Join(no, " ")}, err
	}
	return []string{only(yes)}, err
}

var husky = regexp.MustCompile(`^(?:is-ci \|\| )?husky( install)?( \|\| .*)?$`)

// ownScripts names the project's own install scripts, which did not run.
func (j *job) ownScripts(dirs []string) (notes []string) {
	folders := []string{"."}
	for _, d := range dirs {
		folders = append(folders, filepath.Dir(d))
	}
	// npm and yarn link a workspace's packages in the one node_modules.
	links, _ := filepath.Glob(filepath.Join(globEscape.Replace(j.dir), "node_modules", "*"))
	scoped, _ := filepath.Glob(filepath.Join(globEscape.Replace(j.dir), "node_modules", "@*", "*"))
	for _, l := range append(links, scoped...) {
		if to, err := os.Readlink(l); err == nil && !filepath.IsAbs(to) {
			if name, err := filepath.Rel(j.dir, filepath.Join(filepath.Dir(l), to)); err == nil && filepath.IsLocal(name) &&
				!strings.Contains("/"+filepath.ToSlash(name)+"/", "/node_modules/") {
				folders = append(folders, name)
			}
		}
	}
	slices.Sort(folders)
	for _, folder := range slices.Compact(folders) {
		all := j.own(filepath.ToSlash(folder)).Scripts
		var has []string
		for _, n := range []string{"preinstall", "install", "postinstall", "prepare"} {
			if all[n] != "" && !husky.MatchString(strings.TrimSpace(all[n])) {
				has = append(has, string(j.u.Manager)+" run "+n)
			}
		}
		if len(has) > 0 {
			where := "the project's folder"
			if name := j.shown(folder); name != "." {
				where = name
			}
			notes = append(notes, fmt.Sprintf("The project's own install scripts did not run. When it needs them, in %s: %s.", where, strings.Join(has, ", ")))
		}
	}
	return notes
}

var globEscape = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)
