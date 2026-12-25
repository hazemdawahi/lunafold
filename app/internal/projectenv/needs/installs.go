package needs

import (
	"encoding/json"
	"fmt"
	"maps"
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
