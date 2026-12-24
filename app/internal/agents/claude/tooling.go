package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Tool setup (agents.md §5, SHOULD): the laptop records its npm globals in tooling/manifest.json;
// the machine installs the missing ones as luna without install scripts and runs the owner's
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
}

// NodeVersion is the manifest's node entry.
type NodeVersion struct {
	Version string `json:"version"`
}

// NpmGlobal is one global npm package.
type NpmGlobal struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// BuildManifest lists this laptop's tools (`npm ls -g --depth=0 --json`). Linked packages (a
// symlink under `npm root -g`) are left out and returned by name for `lunafold doctor`.
func (a *Adapter) BuildManifest(ctx context.Context) (ToolManifest, []string, error) {
	m := ToolManifest{GeneratedAt: a.now(), NpmGlobals: []NpmGlobal{}}
	vctx, cancel := context.WithTimeout(ctx, toolListTimeout)
	if v, err := a.CLIVersion(vctx, ""); err == nil {
		m.ClaudeCodeVersion = v
	}
	cancel()
	if out, err := a.toolOutput(ctx, "node", "--version"); err == nil {
		m.Node.Version = strings.TrimPrefix(strings.TrimSpace(out), "v")
	}
	rootOut, err := a.toolOutput(ctx, "npm", "root", "-g", "--no-update-notifier")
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
	var linked []string
	for name, d := range ls.Dependencies {
		if excludedGlobals[name] || d.Version == "" {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			linked = append(linked, name)
			continue
		}
		m.NpmGlobals = append(m.NpmGlobals, NpmGlobal{Name: name, Version: d.Version})
	}
	sort.Slice(m.NpmGlobals, func(i, j int) bool { return m.NpmGlobals[i].Name < m.NpmGlobals[j].Name })
	sort.Strings(linked)
	return m, linked, nil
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
		return cached, true, nil
	}
	m, _, err := a.BuildManifest(ctx)
	if cerr := ctxErr(ctx); err != nil && cerr != nil {
		return nil, false, cerr // the caller stopped it
	}
	a.mu.Lock()
	a.manifestAt = a.opts.Clock.Now()
	a.mu.Unlock()
	if err != nil {
		return nil, false, err
	}
	var old ToolManifest
	if cached != nil && json.Unmarshal(cached, &old) == nil {
		if old.GeneratedAt = m.GeneratedAt; sameManifest(old, m) {
			return cached, true, nil
		}
	}
	data, err := contract.Marshal(m)
	if err != nil {
		return nil, false, contract.Errorf(contract.CodeInternal, "manifest: %v", err)
	}
	a.mu.Lock()
	a.manifest = data
	a.mu.Unlock()
	return data, true, nil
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
	cmd := exec.CommandContext(tctx, name, args...)
	cmd.Env = a.opts.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = machineSetupKillGrace
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	if tctx.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("no answer within %v", toolListTimeout)
	}
	return out.String(), err
}

// SetupTools runs the machine's tool setup after a config sync: missing npm globals from the
// manifest (warning tool_install_failed {name} per failure) and machine-setup.sh (warning
// machine_setup_failed). It never fails the caller.
func (a *Adapter) SetupTools(ctx context.Context) []contract.Warning {
	var ws []contract.Warning
	if data, err := os.ReadFile(filepath.Join(a.opts.LunafoldDir, "tooling", "manifest.json")); err == nil {
		var m ToolManifest
		if err := json.Unmarshal(data, &m); err == nil {
			ws = append(ws, a.installGlobals(ctx, m)...)
		}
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
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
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

// killGroup waits up to grace for the process group pgid, sent SIGTERM, to end, then SIGKILLs what
// is left. Its ID cannot be reused while the group has a member.
func killGroup(pgid int, grace time.Duration) {
	if !groupEnds(pgid, grace) {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		groupEnds(pgid, grace)
	}
}

// groupEnds waits up to max for the process group pgid, whose first process has been waited for, to
// end. In a server's container this process is the first one of the system, so what a group leaves
// behind is its child and counts until it is waited for.
func groupEnds(pgid int, max time.Duration) bool {
	for deadline := time.Now().Add(max); ; time.Sleep(20 * time.Millisecond) {
		_, _ = syscall.Wait4(-pgid, nil, syscall.WNOHANG, nil)
		if syscall.Kill(-pgid, 0) != nil {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
	}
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

// asAgentUser runs cmd as the agent user (luna) when the runner is root; cmd.SysProcAttr is set.
func (a *Adapter) asAgentUser(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if os.Getuid() == 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(a.opts.AgentUID), Gid: uint32(a.opts.AgentGID)}
	}
}

func lastLine(out []byte, err error) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}
