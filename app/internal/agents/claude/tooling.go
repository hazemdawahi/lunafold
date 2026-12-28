package claude

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// Tool setup (agents.md §5, SHOULD): each laptop records its npm globals in a list of its own (state.md §13.7);
// the machine installs the missing ones of all as luna without install scripts and runs the owner's
// machine-setup.sh at every start.

// ManifestPath is the logical path of the tool manifest.
const ManifestPath = "tooling/manifest.json"

// machineSetupTimeout is the machine-setup.sh limit (agents.md §5: "timeout 15 min").
const machineSetupTimeout = 15 * time.Minute

var excludedGlobals = map[string]bool{"npm": true, "corepack": true, "lunafold": true, "@anthropic-ai/claude-code": true}

var (
	npmNameRe    = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*$`)
	npmVersionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+[0-9A-Za-z.+-]*$`)
)

// ToolManifest is tooling/manifest.json.
type ToolManifest struct {
	GeneratedAt       int64       `json:"generatedAt"`
	ClaudeCodeVersion string      `json:"claudeCodeVersion"`
	Node              NodeVersion `json:"node"`
	NpmGlobals        []NpmGlobal `json:"npmGlobals"`
	// Git is the author of commits on this computer, nil when its name or its address is not set.
	Git *contract.GitAuthor `json:"git,omitempty"`
	// What a new computer gets ready with (SetComputer).
	Homebrew  *contract.HomebrewList    `json:"homebrew,omitempty"`
	Runtimes  []contract.Runtime        `json:"runtimes,omitempty"`
	Installed []contract.InstalledLock  `json:"installed,omitempty"`
	Databases []contract.ListedDatabase `json:"databases,omitempty"`
}

// noNode is the version of a computer without Node.
const noNode = "0.0.0"

// NodeVersion is the manifest's node entry.
type NodeVersion struct {
	Version string `json:"version"`
}

// NpmGlobal is one global npm package.
type NpmGlobal struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// Source: whether npm's public registry has it as it is here (agents.md §5.1); empty while nobody knows.
	Source contract.ToolSource `json:"source,omitempty"`
}

// BuildManifest lists this laptop's tools (`npm ls -g --depth=0 --json`). Linked packages (a
// symlink under `npm root -g`) are left out and returned by name for `lunafold doctor`. git's author does not depend on npm: a
// computer without it still tells whose commits these are, and its NpmGlobals is nil: it does not know (Unsaid).
func (a *Adapter) BuildManifest(ctx context.Context) (ToolManifest, []string, error) {
	m := ToolManifest{GeneratedAt: a.now()}
	vctx, cancel := context.WithTimeout(ctx, toolListTimeout)
	if v, err := a.CLIVersion(vctx, ""); err == nil {
		m.ClaudeCodeVersion = v
	}
	cancel()
	if out, err := a.toolOutput(ctx, "node", "--version"); err == nil {
		m.Node.Version = strings.TrimPrefix(strings.TrimSpace(out), "v")
	}
	m.Node.Version = cmp.Or(m.Node.Version, noNode)
	m.Git = a.gitAuthor(ctx)
	rootOut, err := a.toolOutput(ctx, "npm", "root", "-g", "--no-update-notifier")
	if errors.Is(err, exec.ErrNotFound) && m.Git != nil {
		return m, nil, nil
	}
	if err != nil {
		return m, nil, contract.Errorf(contract.CodeUnavailable, "npm root -g: %v", err)
	}
	root := strings.TrimSpace(rootOut)
	out, lsErr := a.toolOutput(ctx, "npm", "ls", "-g", "--depth=0", "--json", "--no-update-notifier")
	var ls struct {
		Dependencies map[string]struct {
			Version string `json:"version"`
		} `json:"dependencies"`
	}
	if err := json.Unmarshal([]byte(out), &ls); err != nil { // npm ls exits non-zero on warnings but still prints JSON
		return m, nil, contract.Errorf(contract.CodeUnavailable, "npm ls -g: %v %v", lsErr, err)
	}
	m.NpmGlobals = []NpmGlobal{}
	var linked []string
	for name, d := range ls.Dependencies {
		if excludedGlobals[name] || d.Version == "" {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			linked = append(linked, name)
			continue
		}
		g := NpmGlobal{Name: name, Version: d.Version}
		if a.opts.ToolSource != nil {
			g.Source = a.opts.ToolSource(ctx, name, d.Version)
		}
		m.NpmGlobals = append(m.NpmGlobals, g)
	}
	sort.Slice(m.NpmGlobals, func(i, j int) bool { return m.NpmGlobals[i].Name < m.NpmGlobals[j].Name })
	sort.Strings(linked)
	return m, linked, nil
}

// gitAuthor is who commits on this computer, nil when git does not say it whole.
func (a *Adapter) gitAuthor(ctx context.Context) *contract.GitAuthor {
	// Without the command line tools, a Mac's own git opens a window that offers to install them.
	if at, err := exec.LookPath("git"); err != nil || runtime.GOOS == "darwin" && at == "/usr/bin/git" && exec.CommandContext(ctx, "/usr/bin/xcode-select", "-p").Run() != nil {
		return nil
	}
	get := func(key string) string {
		out, err := a.toolOutput(ctx, "git", "config", "--global", "--includes", "--get", key)
		if err != nil {
			return ""
		}
		return strings.TrimSuffix(out, "\n")
	}
	author := contract.GitAuthor{Name: get("user.name"), Email: get("user.email")}
	if !author.Valid() {
		return nil
	}
	return &author
}

// Generate is the content of a generated config-class file (agentstate.Generator): the laptop's
// tool manifest, rebuilt at most every FullRescanIntervalS and kept byte-identical while only
// generatedAt would change. After a try that failed the last list stays, and the next try comes after that time too.
func (a *Adapter) Generate(ctx context.Context, logicalPath string) ([]byte, bool, error) {
	if logicalPath != ManifestPath || !a.opts.GenerateManifest || a.opts.Role != contract.DeviceLaptop {
		return nil, false, nil
	}
	a.mu.Lock()
	cached, at := a.manifest, a.manifestAt
	a.mu.Unlock()
	if !at.IsZero() && a.opts.Clock.Now().Sub(at) < contract.FullRescanIntervalS*time.Second {
		if cached == nil {
			return nil, false, contract.NewError(contract.CodeUnavailable, "npm gave no list of its global packages")
		}
		return a.withComputer(cached)
	}
	m, _, err := a.BuildManifest(ctx)
	if cerr := ctxErr(ctx); err != nil && cerr != nil {
		return nil, false, cerr // the caller stopped it
	}
	a.mu.Lock()
	a.manifestAt = a.opts.Clock.Now()
	if err != nil && cached == nil && a.computer != nil {
		m.NpmGlobals, err = nil, nil // without npm, the rest of the list still goes up
	}
	a.mu.Unlock()
	if err != nil {
		return nil, false, err
	}
	var unsaid []string
	if m.NpmGlobals == nil {
		m.NpmGlobals, unsaid = []NpmGlobal{}, append(unsaid, "npmGlobals")
	}
	if m.Node.Version == noNode {
		unsaid = append(unsaid, "node")
	}
	if m.Git == nil {
		unsaid = append(unsaid, "git")
	}
	a.mu.Lock()
	a.unsaid = unsaid
	a.mu.Unlock()
	var old ToolManifest
	if cached != nil && json.Unmarshal(cached, &old) == nil {
		if old.GeneratedAt = m.GeneratedAt; sameManifest(old, m) {
			return a.withComputer(cached)
		}
	}
	data, err := contract.Marshal(m)
	if err != nil {
		return nil, false, contract.Errorf(contract.CodeInternal, "manifest: %v", err)
	}
	a.mu.Lock()
	a.manifest = data
	a.mu.Unlock()
	return a.withComputer(data)
}

// SetComputer gives the list what the owner's next computer gets ready with, beside the npm tools (environment.md §11.1).
func (a *Adapter) SetComputer(m contract.ToolingManifest) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.computer = &m
}

// withComputer is the list with what SetComputer gave last.
func (a *Adapter) withComputer(list []byte) ([]byte, bool, error) {
	a.mu.Lock()
	c := a.computer
	a.mu.Unlock()
	if c == nil {
		return list, true, nil
	}
	var m ToolManifest
	if err := json.Unmarshal(list, &m); err != nil {
		return nil, false, contract.Errorf(contract.CodeInternal, "manifest: %v", err)
	}
	m.Homebrew, m.Runtimes, m.Installed, m.Databases = c.Homebrew, c.Runtimes, c.Installed, c.Databases
	data, err := contract.Marshal(m)
	if err != nil {
		return nil, false, contract.Errorf(contract.CodeInternal, "manifest: %v", err)
	}
	return data, true, nil
}

// Unsaid names the fields of the last manifest that say nothing of this computer, which has no npm, no Node or no name in git:
// what another one said of them stays stored (agents.md §5).
func (a *Adapter) Unsaid(string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.unsaid
}

func sameManifest(a, b ToolManifest) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// toolListTimeout is toolListTimeoutMs (a test shortens it).
var toolListTimeout = contract.ToolListTimeoutMs * time.Millisecond

// toolOutput runs a tool with the adapter's environment and returns its stdout. One that takes longer than
// toolListTimeoutMs is stopped with all that it started: a program that keeps its output open is not waited for.
func (a *Adapter) toolOutput(ctx context.Context, name string, args ...string) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, toolListTimeout)
	defer cancel()
	out, err := proc.Output(tctx, machineSetupKillGrace, a.opts.Environ(), name, args...)
	if tctx.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("no answer within %v", toolListTimeout)
	}
	return string(out), err
}

// toolListOf is the computer whose tool list the logical path is.
func toolListOf(lp string) (deviceID string, ok bool) {
	rest, ok := strings.CutPrefix(lp, "config/devices/")
	id, name, _ := strings.Cut(rest, "/")
	return id, ok && id != "" && name == "manifest.json"
}

// AllTools implements agentstate.SetupMerger: the tools of all lists, each at its highest version, in one list. A list
// that is no list counts as an empty one.
func (a *Adapter) AllTools(lists [][]byte) ([]byte, error) {
	data, err := contract.Marshal(allTools(lists, a.now()))
	if err != nil {
		return nil, contract.Errorf(contract.CodeInternal, "manifest: %v", err)
	}
	return data, nil
}

func allTools(lists [][]byte, now int64) ToolManifest {
	all := ToolManifest{GeneratedAt: now, NpmGlobals: []NpmGlobal{}}
	best := map[string]NpmGlobal{}
	var named int64 // when the list was made that names git's author: the newest one counts
	for _, data := range lists {
		var m ToolManifest
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if CompareVersions(m.ClaudeCodeVersion, all.ClaudeCodeVersion) > 0 {
			all.ClaudeCodeVersion = m.ClaudeCodeVersion
		}
		if CompareVersions(m.Node.Version, all.Node.Version) > 0 {
			all.Node = m.Node
		}
		if m.Git != nil && m.Git.Valid() && (all.Git == nil || m.GeneratedAt > named) {
			all.Git, named = m.Git, m.GeneratedAt
		}
		for _, g := range m.NpmGlobals {
			if old, ok := best[g.Name]; !ok || semver.Compare("v"+g.Version, "v"+old.Version) > 0 {
				best[g.Name] = g
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(best)) {
		all.NpmGlobals = append(all.NpmGlobals, best[name])
	}
	return all
}

// toolLists is what the machine installs: the lists of all computers together, or the one list of a hub that keeps one
// (state.md §13.7).
func (a *Adapter) toolLists() (m ToolManifest, ok bool) {
	var lists [][]byte
	dir := filepath.Join(a.opts.LunafoldDir, filepath.FromSlash(contract.ToolListsDir))
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if data, err := os.ReadFile(filepath.Join(dir, f.Name())); err == nil && strings.HasSuffix(f.Name(), ".json") {
			lists = append(lists, data)
		}
	}
	if len(lists) > 0 {
		return allTools(lists, a.now()), true
	}
	data, err := os.ReadFile(filepath.Join(a.opts.LunafoldDir, "tooling", "manifest.json"))
	return m, err == nil && json.Unmarshal(data, &m) == nil
}

// SetupTools runs the machine's tool setup after a config sync: missing npm globals from the
// lists of the computers (warning tool_install_failed {name} per failure) and machine-setup.sh (warning
// machine_setup_failed). It never fails the caller.
func (a *Adapter) SetupTools(ctx context.Context) []contract.Warning {
	var ws []contract.Warning
	if m, ok := a.toolLists(); ok {
		ws = append(ws, a.installGlobals(ctx, m)...)
	}
	if w := a.runMachineSetup(ctx); w != nil {
		ws = append(ws, *w)
	}
	return ws
}

func (a *Adapter) npmPrefix() string { return filepath.Join(a.opts.ToolDataDir, "npm-global") }

// npmPath is path with the machine's npm globals appended.
func (a *Adapter) npmPath(path string) string {
	bin := filepath.Join(a.npmPrefix(), "bin")
	if path == "" {
		return bin
	}
	return path + ":" + bin
}

// toolEnv is the environment of tool setup as the agent user, npm and machine-setup.sh alike: none
// of the root runner's variables but PATH, LANG and its proxy and CA variables when set
// (contract.NpmPassthrough), no credential (agents.md §2.2, §5, machine.md §1.2); npm also gets the
// prefix and a cache in the agent's home.
func (a *Adapter) toolEnv(npm bool) []string {
	runner := a.opts.Environ()
	env := []string{"PATH=" + a.npmPath(lookupEnv(runner, "PATH")), "HOME=" + a.opts.AgentHome}
	if npm {
		env = append(env, "npm_config_prefix="+a.npmPrefix(), "npm_config_cache="+filepath.Join(a.opts.AgentHome, ".npm"))
	}
	env = append(env, contract.NpmPassthroughEnv(runner)...)
	if lang := lookupEnv(runner, "LANG"); lang != "" {
		env = append(env, "LANG="+lang)
	}
	return env
}

func (a *Adapter) installGlobals(ctx context.Context, m ToolManifest) []contract.Warning {
	var ws []contract.Warning
	fail := func(name, msg string) {
		ws = append(ws, contract.Warning{Code: contract.WarnToolInstallFailed, Message: msg,
			Details: map[string]any{"name": name}})
	}
	for _, g := range m.NpmGlobals {
		if !npmNameRe.MatchString(g.Name) || !npmVersionRe.MatchString(g.Version) || excludedGlobals[g.Name] {
			fail(g.Name, "The tool manifest names an invalid npm package.")
			continue
		}
		if g.Source == contract.ToolOther { // by its name npm's registry would give what somebody else published
			fail(g.Name, g.Name+"@"+g.Version+" did not come from npm's public registry, so it is not installed here.")
			continue
		}
		if installedVersion(a.npmPrefix(), g.Name) == g.Version {
			continue
		}
		args := append([]string{"install", "-g", "--ignore-scripts", "--registry=https://registry.npmjs.org/"},
			contract.MachineNpmConfigArgs()...)
		cmd := exec.CommandContext(ctx, "npm", append(args, g.Name+"@"+g.Version)...)
		cmd.Env = a.toolEnv(true)
		a.asAgentUser(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			fail(g.Name, "Installing "+g.Name+"@"+g.Version+" failed: "+lastLine(out, err))
		}
	}
	return ws
}

func installedVersion(prefix, name string) string {
	data, err := os.ReadFile(filepath.Join(prefix, "lib", "node_modules", filepath.FromSlash(name), "package.json"))
	if err != nil {
		return ""
	}
	var p struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(data, &p)
	return p.Version
}

// machineSetupLogMax: a machine-setup.log larger than this (logMaxBytes) becomes machine-setup.log.1,
// replacing the one before, when the script next starts.
var machineSetupLogMax int64 = contract.LogMaxBytes

// machineSetupKillGrace is how long the script's process group, and an agent's (agents.md §2.3),
// has between SIGTERM and SIGKILL.
var machineSetupKillGrace = 2 * time.Second

// runMachineSetup runs <LunafoldDir>/machine-setup.sh as the agent user in the data dir, in a
// process group of its own, logging to <data>/logs/machine-setup.log. The runner calls SetupTools
// once per start, so the script runs at every start: what it installed outside the data volume (the
// agent's home, anything else on the root filesystem) is gone after a restart, so no marker on the
// volume may skip it (agents.md §5).
func (a *Adapter) runMachineSetup(ctx context.Context) *contract.Warning {
	script := filepath.Join(a.opts.LunafoldDir, "machine-setup.sh")
	data, err := os.ReadFile(script)
	if err != nil {
		return nil
	}
	failed := func(msg string) *contract.Warning {
		return &contract.Warning{Code: contract.WarnMachineSetupFailed, Message: msg}
	}
	logDir := filepath.Join(a.opts.ToolDataDir, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return failed("machine-setup.sh could not start: " + err.Error())
	}
	logPath := filepath.Join(logDir, "machine-setup.log")
	if st, err := os.Stat(logPath); err == nil && st.Size() > machineSetupLogMax {
		_ = os.Rename(logPath, logPath+".1")
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return failed("machine-setup.sh could not start: " + err.Error())
	}
	defer logf.Close()
	if endsMidLine(logf) {
		fmt.Fprintln(logf) // the run before ended its output without a newline
	}
	fmt.Fprintf(logf, "=== machine-setup.sh start %s sha256:%x\n", a.opts.Clock.Now().UTC().Format(time.RFC3339), sha256.Sum256(data))
	shell := "/bin/bash"
	if _, err := os.Stat(shell); err != nil {
		shell = "/bin/sh"
	}
	rctx, cancel := context.WithTimeout(ctx, machineSetupTimeout)
	defer cancel()
	cmd := exec.CommandContext(rctx, shell, script)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = a.opts.ToolDataDir, a.toolEnv(false), logf, logf
	a.asAgentUser(cmd)
	// On the limit or the runner's stop the whole group gets SIGTERM, not only the shell SIGKILL, and
	// what is left of it SIGKILL after the grace (the shell itself through WaitDelay).
	ownGroup(cmd)
	cmd.WaitDelay = machineSetupKillGrace
	err = cmd.Run()
	if rctx.Err() != nil && cmd.Process != nil {
		killGroup(cmd.Process.Pid, machineSetupKillGrace)
	}
	if err != nil {
		return failed("machine-setup.sh failed: " + err.Error())
	}
	return nil
}

// endsMidLine reports whether f is not empty and does not end with a newline.
func endsMidLine(f *os.File) bool {
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return false
	}
	b := make([]byte, 1)
	_, err = f.ReadAt(b, st.Size()-1)
	return err == nil && b[0] != '\n'
}

func lastLine(out []byte, err error) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}
