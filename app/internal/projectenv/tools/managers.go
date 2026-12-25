package tools

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

const npmRegistry = "https://registry.npmjs.org/"

// manifest is what the registry says of one version of a package.
type manifest struct {
	Version              string
	Bin                  map[string]string
	OptionalDependencies map[string]string
	Dist                 struct{ Tarball, Integrity string }
}

// fromRegistry gives pnpm, yarn or bun at the version of the project, else at one that fits its lock file.
func fromRegistry(ctx context.Context, m machine.Machine, root string, u needs.Unit) (Tool, error) {
	name, v := string(u.Manager), u.ManagerVersion
	if v == "" {
		var err error
		if v, err = fitting(ctx, m, root, u); err != nil {
			return Tool{}, err
		}
	}
	if !exact.MatchString(v) {
		return Tool{}, fmt.Errorf("the project's version %.40q is not an exact one", v)
	}
	t := Tool{Name: name, Version: v, Bin: toolPath(m, name, v, ".bin"), Env: storeEnv(m, u.Manager, v), State: machine.There}
	if ready(filepath.Join(t.Bin, name)) {
		return t, nil
	}
	unlock, err := m.Lock(ctx, "tool-"+name)
	if err != nil {
		return Tool{}, err
	}
	defer unlock()
	if ready(filepath.Join(t.Bin, name)) {
		return t, nil
	}
	t.State = machine.Made

	pkg := registryName(u.Manager, v)
	var hashed *sum
	if u.ManagerHash != "" {
		s, err := managerSum(u.ManagerHash)
		if err != nil {
			return Tool{}, err
		}
		hashed = &s
	}
	about, err := about(ctx, m, pkg, v)
	if err != nil {
		return Tool{}, err
	}
	// bun, and pnpm from 12 on, are a program for each system in a package of its own; the package itself only finds it.
	if own := ownPackage(u.Manager); about.OptionalDependencies[own] != "" {
		if hashed != nil {
			f, err := getPackage(ctx, m, name, about, *hashed)
			if err != nil {
				return Tool{}, err
			}
			_ = f.Close()
		}
		names := about.Bin
		if about, err = getOwn(ctx, m, own, about.OptionalDependencies[own]); err != nil {
			return Tool{}, err
		}
		about.Bin = map[string]string{}
		for n := range names {
			about.Bin[n] = map[needs.Manager]string{needs.Bun: "bin/bun", needs.Pnpm: "pnpm"}[u.Manager]
		}
		hashed = nil
	}
	var sums []sum
	if hashed != nil && pkg == name {
		sums, hashed = append(sums, *hashed), nil
	}
	f, err := getPackage(ctx, m, name, about, sums...)
	if err != nil {
		return Tool{}, err
	}
	defer f.Close()
	// The hash of a yarn from 2 on is the one of its only file, as corepack counts it.
	err = look(f, func(file string, r io.Reader) error {
		if hashed != nil && file == about.Bin["yarn"] {
			s := *hashed
			hashed = nil
			return s.holds(r)
		}
		return nil
	})
	if err != nil {
		return Tool{}, err
	}
	if hashed != nil {
		return Tool{}, errWrongSum
	}
	var bins []string
	for _, n := range slices.Sorted(maps.Keys(about.Bin)) {
		file, ok := inside("package/" + about.Bin[n])
		if !ok || !binName.MatchString(n) {
			return Tool{}, errors.New("the registry names a program that cannot be")
		}
		bins = append(bins, file, n)
	}
	if about.Bin[name] == "" {
		return Tool{}, errors.New("the registry names no program for it")
	}
	return t, place(ctx, m, f, name, v, bins...)
}

var binName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// registryName is the package that a version of a manager comes in.
func registryName(manager needs.Manager, version string) string {
	if manager == needs.Yarn && compare(version, "2.0.0") >= 0 {
		return "@yarnpkg/cli-dist"
	}
	return string(manager)
}

// fitting is the version of a manager for a project that names no exact one: the pin of §9 when it is in the range that the
// project asks for, else one that is here, else the newest in the registry. When none is, the pin all the same.
func fitting(ctx context.Context, m machine.Machine, root string, u needs.Unit) (string, error) {
	name, pinned := string(u.Manager), pin(root, u)
	fits := func(v string) bool {
		fits, _ := needs.Fits(needs.Node, u.ManagerAsked, v)
		// yarn 1 and the later ones cannot read each other's lock file.
		return fits && (u.Lock == "" || registryName(u.Manager, v) == registryName(u.Manager, pinned))
	}
	if fits(pinned) {
		return pinned, nil
	}
	here := versions(m, name, ".bin/"+name)
	if i := slices.IndexFunc(here, fits); i >= 0 {
		return here[i], nil
	}
	pkgs := []string{registryName(u.Manager, pinned)}
	if other := registryName(u.Manager, "2.0.0"); u.Lock == "" && other != pkgs[0] {
		pkgs = append(pkgs, other)
	}
	for _, pkg := range pkgs {
		var list struct{ Versions map[string]struct{} }
		if err := getJSON(ctx, m, npmRegistry+pkg, &list); err != nil {
			return "", err
		}
		best := ""
		for v := range list.Versions {
			if fits(v) && registryName(u.Manager, v) == pkg && (best == "" || compare(v, best) > 0) {
				best = v
			}
		}
		if best != "" {
			return best, nil
		}
	}
	return pinned, nil
}

func about(ctx context.Context, m machine.Machine, pkg, version string) (manifest, error) {
	var a manifest
	err := getJSON(ctx, m, npmRegistry+pkg+"/"+version, &a)
	if err == nil && a.Version != version {
		err = errors.New("the registry gave another version than it was asked for")
	}
	return a, err
}

func getOwn(ctx context.Context, m machine.Machine, pkg, version string) (manifest, error) {
	if !exact.MatchString(version) {
		return manifest{}, errors.New("the registry gave no exact version")
	}
	return about(ctx, m, pkg, version)
}

func getPackage(ctx context.Context, m machine.Machine, name string, a manifest, sums ...sum) (*os.File, error) {
	s, err := integritySum(a.Dist.Integrity)
	if err != nil {
		return nil, err
	}
	return fetch(ctx, m, name, a.Dist.Tarball, append(sums, s)...)
}

// managerSum reads what packageManager has after its "+": "sha512.<hex>".
func managerSum(text string) (sum, error) {
	name, want, _ := strings.Cut(text, ".")
	raw, err := hex.DecodeString(want)
	if h := hashes[name]; h != 0 && err == nil && len(raw) == h.Size() {
		return sum{h, want}, nil
	}
	return sum{}, errors.New("the hash in packageManager could not be read")
}

// ownPackage is the package that has a manager as a program of this system.
func ownPackage(manager needs.Manager) string {
	switch manager {
	case needs.Pnpm:
		return "@pnpm/exe." + runtime.GOOS + "-" + nodeArch()
	case needs.Bun:
		arch := map[string]string{"arm64": "aarch64", "amd64": "x64"}[runtime.GOARCH]
		if cpu, err := os.ReadFile("/proc/cpuinfo"); arch == "x64" && err == nil && !strings.Contains(string(cpu), "avx2") {
			arch += "-baseline"
		}
		return "@oven/bun-" + runtime.GOOS + "-" + arch
	}
	return ""
}

var (
	lockFormat = regexp.MustCompile(`(?m)^lockfileVersion: *['"]?(\d+)`)
	yarnFormat = regexp.MustCompile(`(?m)^__metadata:\r?\n +version: (\d+)`)
)

// LastYarn is the last yarn that writes a yarn.lock as this one is, "" for a yarn.lock of yarn 1 or of the newest format.
func LastYarn(lock string) string {
	f := append(yarnFormat.FindStringSubmatch(lock), "", "")
	return map[string]string{"4": machine.ProjectYarnLock4, "5": machine.ProjectYarnLock5, "6": machine.ProjectYarnLock6,
		"8": machine.ProjectYarnLock8, "9": machine.ProjectYarnLock9}[f[1]]
}

// pin is the version for a project that names none.
func pin(root string, u needs.Unit) string {
	text := head(root, u.Lock)
	switch u.Manager {
	case needs.Pnpm:
		format := ""
		if f := lockFormat.FindStringSubmatch(text); f != nil {
			format = f[1]
		}
		return cmp.Or(map[string]string{"5": machine.ProjectPnpmLock5, "6": machine.ProjectPnpmLock6}[format], machine.ProjectPnpm)
	case needs.Yarn:
		if strings.Contains(text, "\n__metadata:") {
			return cmp.Or(LastYarn(text), machine.ProjectYarn)
		}
		return machine.ProjectYarnClassic
	case needs.Poetry:
		if u.Lock != "" {
			return machine.ProjectPoetryLock1
		}
		return machine.ProjectPoetry
	case needs.Pipenv:
		return machine.ProjectPipenv
	}
	return machine.ProjectBun
}

// head is the begin of a file of the project, "" when it is not there.
func head(root, name string) string {
	r, err := os.OpenRoot(root)
	if err != nil {
		return ""
	}
	defer r.Close()
	f, err := machine.Open(r, name)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 4<<10))
	return string(b)
}

// storeEnv says where a manager keeps what it fetched. pnpm refuses a node_modules that came from another store, so the agent
// needs it too.
func storeEnv(m machine.Machine, manager needs.Manager, version string) []string {
	at := cache(m, string(manager))
	switch manager {
	case needs.Pnpm:
		if compare(version, "11.0.0") >= 0 {
			return []string{"pnpm_config_store_dir=" + at}
		}
		return []string{"npm_config_store_dir=" + at}
	case needs.Yarn:
		if compare(version, "2.0.0") >= 0 {
			return []string{"YARN_GLOBAL_FOLDER=" + at}
		}
		return []string{"YARN_CACHE_FOLDER=" + at}
	}
	return []string{"BUN_INSTALL_CACHE_DIR=" + at}
}

// Env are the variables that the agent needs for a unit's tools before they are there: those that For gives with them. Which
// pnpm it will be is not known then, so both spellings of its store are among them.
func Env(m machine.Machine, root string, u needs.Unit) []string {
	var env []string
	switch u.Language {
	case needs.Node:
		env = nodeEnv(m)
	case needs.Python:
		env = pythonEnv(m)
	case needs.Go:
		env = goEnv(m)
	}
	switch u.Manager {
	case needs.Pnpm:
		return slices.Concat(storeEnv(m, u.Manager, "10.0.0"), storeEnv(m, u.Manager, "11.0.0"), env)
	case needs.Yarn:
		return append(storeEnv(m, u.Manager, cmp.Or(u.ManagerVersion, pin(root, u))), env...)
	case needs.Bun:
		return append(storeEnv(m, u.Manager, ""), env...)
	case needs.Poetry, needs.Pipenv:
		return append(pypiEnv(m, u.Manager), env...)
	}
	return env
}

func pypiEnv(m machine.Machine, manager needs.Manager) []string {
	return []string{strings.ToUpper(string(manager)) + "_CACHE_DIR=" + cache(m, string(manager))}
}

// The folder has no mark while uv works in it: poetry and pipenv cannot be moved once they are there. poetry reads its own
// `packaging` with the project's Python, which may be older than the one that a new `packaging` needs. A version that wants a
// new one gets it.
const uvTool = `set -e
at=$1; shift
rm -rf "$at"
mkdir -p "$at"
uv --no-config tool install --python "$1" "$2" --with "packaging<$3" || uv --no-config tool install --python "$1" "$2"
echo made > "$at/.made"`

// fromPyPI gives poetry, at the version that wrote the lock file, or pipenv, in a Python environment of its own.
func fromPyPI(ctx context.Context, m machine.Machine, root string, u needs.Unit) (Tool, error) {
	name := string(u.Manager)
	v := cmp.Or(u.ManagerVersion, pin(root, u))
	if !exact.MatchString(v) {
		return Tool{}, fmt.Errorf("the project's version %.40q is not an exact one", v)
	}
	at := toolPath(m, name, v)
	t := Tool{Name: name, Version: v, Bin: filepath.Join(at, "bin"), State: machine.There,
		Env: pypiEnv(m, u.Manager)}
	have := func() bool {
		_, err := os.Lstat(filepath.Join(at, ".made"))
		return err == nil && ready(filepath.Join(t.Bin, name))
	}
	if have() {
		return t, nil
	}
	unlock, err := m.Lock(ctx, "tool-"+name)
	if err != nil {
		return Tool{}, err
	}
	defer unlock()
	if have() {
		return t, nil
	}
	t.State = machine.Made
	c := machine.Command{Name: "tools", Dir: toolPath(m), Args: []string{"sh", "-c", uvTool, "sh", at, machine.ProjectPython, name + "==" + v, machine.ProjectPackaging},
		Env:   append(uvEnv(m), "UV_TOOL_DIR="+at, "UV_TOOL_BIN_DIR="+t.Bin),
		Limit: machine.ProjectToolLimitMs * time.Millisecond, Room: machine.ProjectToolRoomBytes}
	if err := m.Do(ctx, c); err != nil {
		words := errors.New(machine.Words(err))
		c.Args = []string{"rm", "-rf", at}
		return Tool{}, errors.Join(words, m.Clean(ctx, c))
	}
	return t, nil
}
