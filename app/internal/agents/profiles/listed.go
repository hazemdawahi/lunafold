package profiles

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/agents/agentlist"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// InstallListed puts the pinned copy of an agent of the list at dir/<kind> and returns the start of its command line, to
// which the agent's Args are added (agent-profiles.md §11.2). system is contract.AgentSystem of this device. The npm package
// comes from its lockfile with the optional packages of this system, an archive by its SHA-256, and no install script runs.
// Node.js and npm are looked for only in the folders of the PATH that count. A complete copy of the same pin is kept, and
// one of another pin stays until the new one is complete. Before a copy is replaced, this waits for whoever holds it
// (HoldListed).
func (s *Scanner) InstallListed(ctx context.Context, a contract.ListedAgent, dir, system string) (argv []string, err error) {
	return installed(ctx, a.Name, func() ([]string, error) {
		return installListed(ctx, s.safePath(), a, dir, system, agentlist.Lockfile)
	})
}

func installListed(ctx context.Context, paths string, a contract.ListedAgent, dir, system string, lockfileOf func(kind string) ([]byte, error)) ([]string, error) {
	if !listedKind.MatchString(a.Kind) {
		return nil, errNoKind
	}
	tree := filepath.Join(dir, a.Kind)
	var key, entry string
	var argv []string
	var fill func(next string) error
	if a.Npm != nil {
		node, err := nodeFor(ctx, paths, a.Npm.Node)
		if err != nil {
			return nil, err
		}
		lockfile, err := lockfileOf(a.Kind)
		if err != nil {
			return nil, fmt.Errorf("its lockfile: %w", cause(err))
		}
		lock, err := readNpmLock(lockfile)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(lockfile)
		key, entry = "npm sha256:"+hex.EncodeToString(sum[:])+" "+node.os+"-"+node.cpu, path.Join("node_modules", a.Npm.Package, a.Npm.Entry)
		argv = []string{node.path}
		fill = func(next string) error {
			// The root's entry in a lockfile is what its package.json says.
			if err := npmCI(ctx, paths, lock.root, lockfile, next, "--include=optional"); err != nil {
				return err
			}
			// npm goes on without an optional package that it could not get, and for many agents that one is the program.
			if part := lock.missing(next, node); part != "" {
				return fmt.Errorf("npm could not get its part %s", part)
			}
			return nil
		}
	} else {
		pin, ok := a.Archives[system]
		if !ok {
			return nil, failure{contract.ProblemNoBuild, "there is none for " + system}
		}
		key, entry = "archive sha256:"+pin.SHA256, pin.Entry
		d := download{url: pin.URL, sha256: pin.SHA256, entry: pin.Entry, links: true, windows: strings.HasPrefix(system, "windows-"), limits: agentLimits()}
		fill = func(next string) error { return fetch(ctx, d, next) }
	}
	if err := keepOrReplace(ctx, tree, key+"\n", entry, fill); err != nil {
		return nil, err
	}
	return append(argv, filepath.Join(tree, filepath.FromSlash(entry))), nil
}

// HoldListed keeps the copy of kind at dir as it is until release: no install replaces it and RemoveListed does
// not take it away. Whoever starts an agent from its copy holds it from before the start to after the end. The end of
// this process releases it too.
func HoldListed(ctx context.Context, dir, kind string) (release func(), err error) {
	if !listedKind.MatchString(kind) {
		return nil, contract.NewError(contract.CodeInstallFailed, errNoKind.Error())
	}
	release, err = lockAs(ctx, useFile(dir, kind), true)
	if err == nil {
		if _, err = os.Stat(filepath.Join(dir, kind, installMarker)); err == nil {
			return release, nil
		}
		release()
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, contract.NewError(contract.CodeInstallFailed, contract.AgentName(kind)+" is not installed.")
	}
	return nil, contract.Errorf(contract.CodeInstallFailed, "%s is not installed: %v", contract.AgentName(kind), cause(err))
}

// RemoveListed takes the copy of kind at dir away, with what an install that was killed left of it. It waits for an install
// of it and for whoever holds it, until ctx ends. It leaves alone what the agent keeps in the person's home folder.
func RemoveListed(ctx context.Context, dir, kind string) error {
	if err := removeListed(ctx, dir, kind); err != nil {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			err = errors.New("it is still in use")
		case ctx.Err() != nil:
			err = errors.New("it was stopped")
		}
		return contract.Errorf(contract.CodeInternal, "%s could not be removed: %v", contract.AgentName(kind), cause(err))
	}
	return nil
}

func removeListed(ctx context.Context, dir, kind string) error {
	if !listedKind.MatchString(kind) {
		return errNoKind
	}
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	unlock, err := lock(ctx, filepath.Join(dir, "."+kind+".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	free, err := lockAs(ctx, useFile(dir, kind), false)
	if err != nil {
		return err
	}
	defer free()
	tree, next, old := filepath.Join(dir, kind), filepath.Join(dir, "."+kind+".partial"), filepath.Join(dir, "."+kind+".old")
	if err := errors.Join(os.RemoveAll(next), discard(old)); err != nil {
		return err
	}
	// All of it or nothing: Windows moves no folder with a program that runs.
	if err := rename(ctx, tree, old); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return discard(old)
}

// listedKind is an AgentKind (common.json): it becomes the name of a folder that is deleted.
var listedKind = regexp.MustCompile(`^[a-z][a-z0-9]{1,31}$`)

var errNoKind = errors.New("this is no agent of the list")

// useFile is locked shared by each holder of the copy, and alone by who replaces it.
func useFile(dir, kind string) string { return filepath.Join(dir, "."+kind+".use") }

// npmLock is what an install needs to know of a package-lock.json.
type npmLock struct {
	root     json.RawMessage // what the package.json beside it says
	packages map[string]npmLockEntry
}

type npmLockEntry struct {
	Dependencies, OptionalDependencies map[string]string
	OS, CPU, Libc                      []string
	InBundle                           bool
	Engines                            json.RawMessage // {"node": ">=20"}, but a list in some old packages
}

// needsNode is the oldest Node.js that a package says it runs on, "0" when it says nothing.
func (e npmLockEntry) needsNode() string {
	var engines struct{ Node string }
	_ = json.Unmarshal(e.Engines, &engines)
	if min := strings.TrimPrefix(engines.Node, ">="); semver.IsValid("v" + min) {
		return min
	}
	return "0"
}

func readNpmLock(file []byte) (l npmLock, err error) {
	var raw struct{ Packages map[string]json.RawMessage }
	err = json.Unmarshal(file, &raw)
	l.root, l.packages = raw.Packages[""], map[string]npmLockEntry{}
	for at, b := range raw.Packages {
		var e npmLockEntry
		err = errors.Join(err, json.Unmarshal(b, &e))
		l.packages[at] = e
	}
	if err != nil || l.root == nil {
		return l, errors.New("its lockfile cannot be read")
	}
	return l, nil
}

// missing is a package that node's system needs and that is not in tree, "" for none. npm leaves out a package for another
// system, with all that only this one needs.
func (l npmLock) missing(tree string, node nodeJS) string {
	seen := map[string]bool{"": true}
	for todo := []string{""}; len(todo) > 0; {
		at := todo[0]
		todo = todo[1:]
		for _, deps := range []map[string]string{l.packages[at].Dependencies, l.packages[at].OptionalDependencies} {
			for name := range deps {
				found := l.find(at, name)
				if e := l.packages[found]; seen[found] || !fits(e.OS, node.os) || !fits(e.CPU, node.cpu) || node.os == "linux" && !fits(e.Libc, "glibc") {
					continue
				} else if _, err := os.Stat(filepath.Join(tree, found, "package.json")); err != nil && !e.InBundle {
					return name
				}
				seen[found] = true
				todo = append(todo, found)
			}
		}
	}
	return ""
}

// find is where the package at a place of the tree finds another one, as Node.js does: in its own node_modules, then in
// those above. It is "" when the lockfile has none.
func (l npmLock) find(at, name string) string {
	for {
		found := path.Join(at, "node_modules", name)
		if _, ok := l.packages[found]; ok || at == "" {
			return map[bool]string{true: found}[ok]
		}
		at = at[:max(0, strings.LastIndex(at, "/node_modules/"))]
	}
}

// fits reports whether a list of package.json's os, cpu or libc allows v: a name with ! is one that it does not run on.
func fits(list []string, v string) bool {
	allows := slices.ContainsFunc(list, func(s string) bool { return !strings.HasPrefix(s, "!") })
	return !slices.Contains(list, "!"+v) && (!allows || slices.Contains(list, v) || slices.Contains(list, "any"))
}

// nodeJS is a Node.js and the system it was built for, which can be another than this program's: npm goes by it.
type nodeJS struct{ path, os, cpu string }

// programIn finds a program in the folders of paths, as exec.LookPath does in those of this process.
func programIn(paths, name string) (string, error) {
	for _, dir := range filepath.SplitList(paths) {
		if file, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return file, nil
		}
	}
	return "", failure{contract.ProblemNodeMissing, "there is no " + name}
}

// nodeFor finds the Node.js that runs a package, and refuses one that is too old or too new for it.
func nodeFor(ctx context.Context, paths string, need *contract.ListedNode) (nodeJS, error) {
	wants := "Node.js"
	if need != nil {
		wants += " " + need.Min + " or later"
		if need.Before != "" {
			wants += ", before " + need.Before
		}
	}
	file, err := programIn(paths, "node")
	if err != nil {
		return nodeJS{}, failure{contract.ProblemNodeMissing, fmt.Sprintf("it needs %s, and there is none", wants)}
	}
	ctx, cancel := context.WithTimeout(ctx, contract.AgentProbeTimeoutMs*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, file, "-p", "[process.version, process.platform, process.arch].join(' ')")
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "NODE_OPTIONS=") }) // they can load code
	cmd.WaitDelay = contract.AgentExitWaitMs * time.Millisecond
	inOwnGroup(cmd)
	out, err := cmd.Output()
	is := strings.Fields(string(out))
	if err != nil || len(is) != 3 || !semver.IsValid(is[0]) {
		return nodeJS{}, failure{contract.ProblemNodeMissing, fmt.Sprintf("it needs %s, and this one does not say its version", wants)}
	}
	if need != nil && (semver.Compare(is[0], "v"+need.Min) < 0 || need.Before != "" && semver.Compare(is[0], "v"+need.Before) >= 0) {
		return nodeJS{}, failure{contract.ProblemNodeMissing, fmt.Sprintf("it needs %s, and this one is %s", wants, is[0][1:])}
	}
	return nodeJS{file, is[1], is[2]}, nil
}
