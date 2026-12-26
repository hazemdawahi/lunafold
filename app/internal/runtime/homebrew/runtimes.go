package homebrew

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// The runtimes that a manager keeps in the home folder (environment.md §11.1).

type nodeFolder struct {
	path    string
	manager contract.RuntimeManager
	node    string // the program below the folder of a version
}

func nodeFolders(home string) []nodeFolder {
	fnm := []string{filepath.Join(home, ".local", "share", "fnm"), filepath.Join(home, "Library", "Application Support", "fnm")}
	if own := inHome("FNM_DIR", home); own != "" {
		fnm = []string{own}
	}
	nvm := inHome("NVM_DIR", home)
	if nvm == "" {
		nvm = filepath.Join(home, ".nvm")
	}
	all := []nodeFolder{{filepath.Join(nvm, "versions", "node"), contract.RuntimeNvm, "bin/node"}}
	for _, dir := range fnm {
		all = append(all, nodeFolder{filepath.Join(dir, "node-versions"), contract.RuntimeFnm, "installation/bin/node"})
	}
	return append(all, nodeFolder{filepath.Join(home, ".volta", "tools", "image", "node"), contract.RuntimeVolta, "bin/node"})
}

// inHome is the folder that the variable names, "" when it is not in the home folder.
func inHome(name, home string) string {
	dir := os.Getenv(name)
	if rel, err := filepath.Rel(home, dir); err != nil || !filepath.IsLocal(rel) || rel == "." {
		return ""
	}
	return filepath.Clean(dir)
}

func uvPythons(home string) string  { return filepath.Join(home, ".local", "share", "uv", "python") }
func bunIn(home string) string      { return filepath.Join(home, ".bun", "bin", "bun") }
func toolchains(home string) string { return filepath.Join(home, ".rustup", "toolchains") }
func rustcIn(toolchain string) string {
	return filepath.Join(toolchain, "bin", "rustc")
}

var (
	uvPythonRe = regexp.MustCompile(`^cpython-([0-9]+\.[0-9]+\.[0-9]+)-`)
	saysRe     = regexp.MustCompile(`^(?:rustc )?([0-9][0-9A-Za-z.+-]*)`)
)

// Runtimes are those in the home folder. Bun and Rust are asked for their version, when their file changed.
func Runtimes(ctx context.Context, home string) []contract.Runtime {
	all := []contract.Runtime{}
	add := func(name, version string, manager contract.RuntimeManager, path string) {
		if version != "" {
			all = append(all, contract.Runtime{Name: name, Version: version, Manager: manager, Bytes: size(ctx, path)})
		}
	}
	for _, in := range nodeFolders(home) {
		for _, version := range folders(in.path) {
			at := filepath.Join(in.path, version)
			if isFile(filepath.Join(at, filepath.FromSlash(in.node))) { // not one that is still coming
				add("node", strings.TrimPrefix(version, "v"), in.manager, at)
			}
		}
	}
	for _, name := range folders(uvPythons(home)) {
		if m := uvPythonRe.FindStringSubmatch(name); m != nil {
			add("python", m[1], contract.RuntimeUv, filepath.Join(uvPythons(home), name))
		}
	}
	add("bun", says(ctx, home, bunIn(home)), contract.RuntimeBun, bunIn(home))
	for _, name := range folders(toolchains(home)) {
		at := filepath.Join(toolchains(home), name)
		add("rust", says(ctx, home, rustcIn(at)), contract.RuntimeRustup, at)
	}
	m := contract.ToolingManifest{Runtimes: all}
	m.Clean()
	return m.Runtimes
}

type said struct {
	at      time.Time
	size    int64
	version string
}

var saidBy sync.Map // of said, by the program's path

// says is the version that a program names, "" when it names none.
func says(ctx context.Context, home, program string) string {
	st, err := os.Stat(program)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	if old, ok := saidBy.Load(program); ok && old.(said).at.Equal(st.ModTime()) && old.(said).size == st.Size() {
		return old.(said).version
	}
	limit, cancel := context.WithTimeout(ctx, contract.ToolListTimeoutMs*time.Millisecond)
	defer cancel()
	out, err := proc.Output(limit, contract.ProjectKillGraceMs*time.Millisecond, []string{"HOME=" + home, "PATH=/usr/bin:/bin"}, program, "--version")
	m := saysRe.FindSubmatch(out)
	if err != nil || m == nil {
		return ""
	}
	saidBy.Store(program, said{st.ModTime(), st.Size(), string(m[1])})
	return string(m[1])
}
