package needs

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
)

// What an install reads of a package.json: its packages, how they resolve, and the scripts that it runs by itself.
var (
	installFields = []string{"name", "version", "bin", "directories", "workspaces", "packageManager", "devEngines", "engines", "os", "cpu", "libc",
		"dependencies", "devDependencies", "optionalDependencies", "peerDependencies", "bundleDependencies", "bundledDependencies",
		"dependenciesMeta", "peerDependenciesMeta", "overrides", "resolutions", "pnpm", "catalog", "catalogs", "trustedDependencies",
		"patchedDependencies", "allowScripts", "installConfig", "publishConfig"}
	installScripts = []string{"preinstall", "install", "postinstall", "prepublish", "preprepare", "prepare", "postprepare",
		"predependencies", "dependencies", "postdependencies", "pnpm:devPreinstall"}
	// The same of a pyproject.toml: its tables, and those of the tools that install or build.
	installTables = []string{"project", "dependency-groups", "build-system", "tool\x00uv", "tool\x00poetry", "tool\x00pdm", "tool\x00hatch",
		"tool\x00setuptools", "tool\x00flit", "tool\x00maturin", "tool\x00scikit-build"}
)

// Installs is the part of a file of the project that decides what an install makes: another part, such as a script of a
// package.json or the settings of a linter, makes nothing new. A file that cannot be read is whole.
func Installs(name string, b []byte) []byte {
	var out []byte
	switch base(name) {
	case "package.json":
		pkg, ok := readObject(b)
		if !ok {
			return b
		}
		add := func(what string, o object, keys []string) {
			for _, key := range keys {
				var v any
				if json.Unmarshal(o[key], &v) == nil {
					text, _ := json.Marshal(v) // in one order, without its spaces
					out = fmt.Appendf(out, "%s%q %s\n", what, key, text)
				}
			}
		}
		add("", pkg, installFields)
		add("script ", pkg.at("scripts"), installScripts)
	case "pyproject.toml":
		t, ok := ReadTOML(b)
		if !ok {
			return b
		}
		for _, key := range slices.Sorted(maps.Keys(t)) {
			if slices.ContainsFunc(installTables, func(in string) bool { return strings.HasPrefix(key+"\x00", in+"\x00") }) {
				out = fmt.Appendf(out, "%q %q\n", key, t[key])
			}
		}
	default:
		return b
	}
	return out
}

// Bare is a package.json with nothing but what names its packages, without a script: an install that reads it runs no code of
// the project. bins are the files that the package gives as programs. ok is false for one that cannot be read, or whose
// programs only its folder names.
func Bare(b []byte) (bare []byte, bins []string, ok bool) {
	pkg, ok := readObject(b)
	if !ok || pkg.at("directories")["bin"] != nil {
		return nil, nil, false
	}
	only := object{}
	for _, key := range installFields {
		if v, has := pkg[key]; has {
			only[key] = v
		}
	}
	if one := pkg.text("bin"); one != "" {
		bins = append(bins, one)
	}
	all := pkg.at("bin")
	for _, name := range slices.Sorted(maps.Keys(all)) {
		bins = append(bins, all.text(name))
	}
	bare, err := json.Marshal(only)
	return bare, bins, err == nil
}

// Scripts are those of a package.json that its install runs by itself, each with its line.
func Scripts(b []byte) (all [][2]string) {
	pkg, _ := readObject(b)
	scripts := pkg.at("scripts")
	for _, name := range installScripts {
		if line := scripts.text(name); line != "" {
			all = append(all, [2]string{name, line})
		}
	}
	return all
}

// Brings reports whether an install of the unit brings any package: one that names none makes no folder for them.
func (u Unit) Brings(project *os.Root) bool {
	for _, name := range u.Reads {
		b, err := ReadFile(project, name)
		switch {
		case path.Base(name) == "package.json" && err == nil:
			pkg, ok := readObject(b)
			if !ok {
				return true
			}
			for _, key := range []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"} {
				if len(pkg.at(key)) > 0 {
					return true
				}
			}
		case u.Manager == Uv && name == u.Lock:
			lock, ok := ReadTOML(b)
			for key := range lock {
				if parts := strings.Split(key, "\x00"); len(parts) == 4 && parts[0] == "package" && parts[2] == "source" && parts[3] != "virtual" {
					return true
				}
			}
			return err != nil || !ok
		}
	}
	return u.Language != Node
}
