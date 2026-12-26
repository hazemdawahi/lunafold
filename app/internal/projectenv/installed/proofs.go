package installed

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// alone reports whether no other manager worked in node_modules after the one that wrote last.
func (u unit) alone(last string) bool {
	mine, _, ok := u.at("node_modules/" + last)
	for _, other := range lasts {
		if at, _, there := u.at("node_modules/" + other); other != last && there && !at.Before(mine) {
			return false
		}
	}
	return ok
}

// wroteLock reports whether the install that wrote last into node_modules wrote the lock file right before.
func (u unit) wroteLock(last string) bool {
	lock, lockHere, _ := u.at(path.Base(u.Lock))
	made, madeHere, _ := u.at("node_modules/" + last)
	return !lock.After(made) && !lockHere.After(madeHere) && made.Sub(lock) < contract.ComputerInstallQuietMs*time.Millisecond
}

func (u unit) lock() []byte { return u.read(path.Base(u.Lock)) }

type npmPackage struct {
	Version, Resolved, Integrity                                          string
	Optional, HasInstallScript                                            bool
	OS, CPU                                                               oneOrMore
	Dependencies, DevDependencies, OptionalDependencies, PeerDependencies map[string]string
}

type oneOrMore []string

func (l *oneOrMore) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*l = oneOrMore{one}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(l))
}

// takes reports whether the list lets a system in, as npm reads it: "!x" is all but x.
func (l oneOrMore) takes(name string) bool {
	not := 0
	for _, one := range l {
		if other, no := strings.CutPrefix(one, "!"); no && other == name {
			return false
		} else if no {
			not++
		}
	}
	return not == len(l) || slices.Contains(l, name) || slices.Equal(l, oneOrMore{"any"})
}

var (
	nodeSystems = map[string]string{"windows": "win32"}
	nodeCPUs    = map[string]string{"amd64": "x64", "386": "ia32"}
)

// here reports whether npm installs the package on this system.
func (p npmPackage) here() bool {
	return p.OS.takes(cmp.Or(nodeSystems[runtime.GOOS], runtime.GOOS)) && p.CPU.takes(cmp.Or(nodeCPUs[runtime.GOARCH], runtime.GOARCH))
}

func npmPackages(b []byte) map[string]npmPackage {
	var lock struct {
		Packages map[string]npmPackage `json:"packages"`
	}
	if json.Unmarshal(b, &lock) != nil {
		return nil
	}
	return lock.Packages
}

func (u unit) npm(context.Context) bool {
	asked, got := npmPackages(u.lock()), npmPackages(u.read("node_modules/.package-lock.json"))
	if asked == nil || got == nil || !u.alone(".package-lock.json") {
		return false
	}
	got[""] = asked[""] // the project itself, which only the lock file names
	// npm takes an optional package whose own install fails away again, and says nothing. Such a one is missing from the
	// install that wrote the lock file.
	failed := func(p npmPackage) bool {
		return p.Optional && (u.lax || p.HasInstallScript && u.wroteLock(".package-lock.json"))
	}
	for name, g := range got {
		a, ok := asked[name]
		if !ok || g.Version != a.Version || g.Resolved != a.Resolved || g.Integrity != a.Integrity {
			return false
		}
		// What else is not there must be for another system, or nothing that is there names it.
		for _, needed := range []map[string]string{a.Dependencies, a.DevDependencies, a.OptionalDependencies, a.PeerDependencies} {
			for dep := range needed {
				at := npmFinds(asked, name, dep)
				if _, there := got[at]; at != "" && !there && asked[at].here() && !failed(asked[at]) {
					return false
				}
			}
		}
	}
	for name, a := range asked {
		if _, there := got[name]; !there && !a.Optional {
			return false
		}
	}
	return true
}

// npmFinds is the package that a program in the folder at gets for a name, "" when the lock file has none.
func npmFinds(all map[string]npmPackage, at, name string) string {
	for ; ; at = path.Dir(at) {
		if at == "." {
			at = ""
		}
		if found := path.Join(at, "node_modules", name); path.Base(at) != "node_modules" {
			if _, ok := all[found]; ok {
				return found
			}
		}
		if at == "" {
			return ""
		}
	}
}

var (
	pnpmIncludedRe = regexp.MustCompile(`"?included"?:\s*\{?((?:\s*"?\w+"?:\s*(?:true|false)\b,?)+)`)
	pnpmKindRe     = regexp.MustCompile(`"?(dependencies|devDependencies|optionalDependencies)"?:\s*true\b`)
)

func (u unit) pnpm(context.Context) bool {
	lock := u.lock()
	if len(lock) == 0 || !bytes.Equal(lock, u.read("node_modules/.pnpm/lock.yaml")) || !u.alone(".modules.yaml") {
		return false
	}
	included := pnpmIncludedRe.FindSubmatch(u.read("node_modules/.modules.yaml"))
	return included != nil && len(pnpmKindRe.FindAll(included[1], -1)) == 3
}

func (u unit) yarn(context.Context) bool {
	var record struct {
		Flags   []string          `json:"flags"`
		Entries map[string]string `json:"lockfileEntries"`
	}
	if json.Unmarshal(u.read("node_modules/.yarn-integrity"), &record) != nil || record.Entries == nil || len(record.Flags) > 0 {
		return false
	}
	return u.alone(".yarn-integrity") && maps.Equal(record.Entries, yarnEntries(string(u.lock())))
}

// yarnEntries are the patterns of a yarn.lock of yarn 1, each with the address and the sum of its package.
func yarnEntries(lock string) map[string]string {
	all := map[string]string{}
	var now []string
	for line := range strings.Lines(lock) {
		line = strings.TrimRight(line, "\r\n")
		if names, ok := strings.CutSuffix(line, ":"); ok && names != "" && names[0] != ' ' && names[0] != '#' {
			now = strings.Split(names, ", ")
			for i, name := range now {
				now[i] = unquoted(name)
				all[now[i]] = ""
			}
		} else if at, ok := strings.CutPrefix(line, "  resolved "); ok {
			for _, name := range now {
				all[name] = unquoted(at)
			}
		}
	}
	return all
}

func unquoted(s string) string {
	var text string
	if strings.HasPrefix(s, `"`) && json.Unmarshal([]byte(s), &text) == nil {
		return text
	}
	return s
}

// newest is when the newest package of the .venv came.
func (u unit) newest() (last time.Time) {
	site := u.sitePackages()
	if site == "" {
		return last
	}
	f, err := u.project.Open(filepath.FromSlash(u.in(site)))
	if err != nil {
		return last
	}
	defer f.Close()
	names, _ := f.Readdirnames(-1)
	for _, name := range names {
		if _, here, ok := u.at(path.Join(site, name)); ok && strings.HasSuffix(name, ".dist-info") && here.After(last) {
			last = here
		}
	}
	return last
}

// uvSync asks uv itself, which keeps nothing about the lock file. It compares the versions of the packages with it, and no
// sums. So the lock file must be as old as the packages, and uv's own store must have each archive by the sum of the lock
// file: then an install into an empty folder would download none.
func (u unit) uvSync(ctx context.Context) bool {
	_, lock, ok := u.at(path.Base(u.Lock))
	if u.uv == "" || !ok || lock.After(u.newest()) || !u.uvCheck(ctx) {
		return false
	}
	how := []string{"--dry-run", "--python", filepath.Join(u.project.Name(), filepath.FromSlash(u.in(".venv/bin/python")))}
	registries, _ := needs.ReadTOML(u.lock())
	for key, address := range registries { // it finds the archives of those that it is told, and none is asked
		if strings.HasSuffix(key, "\x00source\x00registry") && address != "https://pypi.org/simple" {
			how = append(how, "--index="+address)
		}
	}
	slices.Sort(how[3:])
	said, err := u.askUv(ctx, "UV_PROJECT_ENVIRONMENT="+filepath.Join(u.project.Name(), filepath.FromSlash(u.in(".venv/lunafold-none"))), slices.Compact(how)...)
	installs := false
	for line := range strings.Lines(said) {
		if what, would := strings.CutPrefix(line, "Would "); would {
			if !uvWouldRe.MatchString(what) {
				return false
			}
			installs = installs || !strings.Contains(what, "environment")
		}
	}
	return err == nil && installs
}

// uvWouldRe is all that a dry run of uv may say of an install that downloads nothing.
var uvWouldRe = regexp.MustCompile(`^(?:(?:use|create|replace) (?:existing )?(?:project |virtual )?environment|install \d+ package|make no changes)`)

// uvCheck reports whether the .venv has the packages of the uv.lock, by their versions.
func (u unit) uvCheck(ctx context.Context) bool {
	_, err := u.askUv(ctx, "", "--check", "--inexact")
	return err == nil
}

// askUv asks for a sync that changes nothing, and gives what uv says to a person.
func (u unit) askUv(ctx context.Context, env string, how ...string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, contract.ToolListTimeoutMs*time.Millisecond)
	defer cancel()
	args := append([]string{"-c", `exec "$@" 2>&1`, "sh", u.uv, "sync", "--directory", filepath.Join(u.project.Name(), filepath.FromSlash(u.Folder)),
		"--frozen", "--offline", "--no-install-local", "--no-python-downloads", "--no-config"}, how...)
	// No PATH: on a Mac without Apple's tools the system's python3 only opens a window.
	out, err := proc.Output(ctx, machine.ProjectKillGraceMs*time.Millisecond, []string{"HOME=" + home, "PATH=/var/empty", env}, "/bin/sh", args...)
	return string(out), err
}

var (
	noScriptsRe = regexp.MustCompile(`(?m)^[ \t]*"?ignore-scripts"?[ \t]*(?:=[ \t]*"?(\w*)"?[ \t]*)?\r?$`)
	pendingRe   = regexp.MustCompile(`(?m)"?pendingBuilds"?:\s*(?:\[\s*[^\]\s]|-)`)
)

// noScripts reports whether the owner switched the install scripts off here: by his settings of npm, or in pnpm's own
// record of what it did not build. An option of one npm command leaves no trace.
func (u unit) noScripts() bool {
	switch u.Manager {
	case needs.Pnpm:
		return pendingRe.Match(u.read("node_modules/.modules.yaml"))
	case needs.Npm:
		settings := [][]byte{u.read(".npmrc")}
		if home, err := os.UserHomeDir(); err == nil {
			b, _ := os.ReadFile(filepath.Join(home, ".npmrc"))
			settings = append(settings, b)
		}
		for _, b := range settings {
			if m := noScriptsRe.FindSubmatch(b); m != nil {
				return string(m[1]) != "false"
			}
		}
	}
	return false
}
