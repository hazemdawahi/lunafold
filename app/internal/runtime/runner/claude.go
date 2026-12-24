package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// TestSlowInstallEnv is how long Prepare takes, in milliseconds, under LUNAFOLD_TEST_HOOKS=1 where it installs nothing:
// the end to end tests' stand-in for a slow `npm install`.
const TestSlowInstallEnv = "LUNAFOLD_TEST_SLOW_INSTALL_MS"

// claudePackage is the Claude Code npm package.
const claudePackage = "@anthropic-ai/claude-code"

// acpEntry is the adapter's entry point in its tree (agents.md §2.2).
var acpEntry = filepath.Join("node_modules", "@agentclientprotocol", "claude-agent-acp", "dist", "index.js")

var versionRE = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// firstSemver finds the first x.y.z in s ("2.1.347 (Claude Code)" → 2.1.347).
var firstSemver = regexp.MustCompile(`\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?`)

// claudeVersions installs the agent software on the data volume and aligns the agent's Claude Code with the
// primary laptop's version before an agent starts (machine.md §1.7, agents.md §3.8).
type claudeVersions struct {
	dir    string // /data/claude: <version>/ trees
	acpDir string // /data/acp: the adapter's <claudeAgentAcpVersion>/ tree
	// manifests holds the image's lockfiles (manifestDir).
	manifests string
	// primary is the primary laptop's Device.claudeCodeVersion ("" when it reports none; an error while unknown).
	primary func(ctx context.Context) (string, error)
	// image is the Claude Code version the image's lockfile pins.
	image func(ctx context.Context) (string, error)
	// installLocked installs the image's lockfile <manifests>/<pkg> into prefix; install npm-installs a Claude Code
	// version into prefix.
	installLocked func(ctx context.Context, pkg, prefix string) error
	install       func(ctx context.Context, version, prefix string) error
	timeout       time.Duration
	log           *slog.Logger
	// skip is set while LUNAFOLD_ACP_AGENT_COMMAND replaces the agent (machine.md §1.4).
	skip bool
	// rests: the server is being stopped, and no install begins until that is taken back; nil: never.
	rests func() bool

	mu       sync.Mutex
	exe      string // the agents' claude, "" until Prepare found one
	skew     bool
	imageVer string
}

// Prepare is the engine's step A4: the adapter, then the laptop's Claude Code version, else the pinned one with
// claude_version_skew; install_failed when no Claude Code can run. Once the laptop's version is known it prunes the
// Claude Code trees, keeping that version and the pinned one.
func (c *claudeVersions) Prepare(ctx context.Context) error {
	if c.skip {
		return slowInstall(ctx)
	}
	if err := c.adapter(ctx); err != nil {
		return err
	}
	want, err := c.primary(ctx)
	known := err == nil
	img := c.imageVersion(ctx)
	if want == "" || want == img {
		exe, err := c.pinned(ctx)
		if err != nil {
			return err
		}
		c.use(exe, false)
		if known {
			c.prune(img)
		}
		return nil
	}
	if !versionRE.MatchString(want) {
		c.log.Warn("primary laptop reports an invalid Claude Code version")
		return c.fallback(ctx, img, want)
	}
	prefix := filepath.Join(c.dir, want)
	// Any complete tree of that version serves, also one an earlier image installed from its lockfile.
	if treeKey(prefix) == "" || claudeReady(prefix) != nil {
		start := time.Now()
		ran, err := installTree(ctx, c.dir, want, "npm "+claudePackage+"@"+want, c.timeout, func(ctx context.Context, dir string) error {
			return c.install(ctx, want, dir)
		}, claudeReady)
		if err != nil {
			c.logFailure(ctx, claudePackage, want, err)
			return c.fallback(ctx, img, want)
		}
		if ran {
			c.log.Info("claude code installed", "version", want, "durationMs", time.Since(start).Milliseconds())
		}
	}
	c.use(claudeExe(prefix), false)
	c.prune(want, img)
	return nil
}

func slowInstall(ctx context.Context) error {
	ms, err := strconv.Atoi(os.Getenv(TestSlowInstallEnv))
	if err != nil || os.Getenv(control.TestHooksEnv) != "1" {
		return nil
	}
	select {
	case <-time.After(time.Duration(ms) * time.Millisecond):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// fallback runs the pinned version with claude_version_skew when it is new enough, else install_failed.
func (c *claudeVersions) fallback(ctx context.Context, img, want string) error {
	if img == "" || !semverAtLeast(img, contract.ClaudeCodeMinVersion) {
		return contract.Errorf(contract.CodeInstallFailed, "Claude Code %s could not be installed and the image's pinned version %q is older than %s", want, img, contract.ClaudeCodeMinVersion)
	}
	exe, err := c.pinned(ctx)
	if err != nil {
		return contract.Errorf(contract.CodeInstallFailed, "neither Claude Code %s nor the image's pinned %s could be installed from npm", want, img)
	}
	c.use(exe, true)
	return nil
}

// adapter installs the ACP adapter from the image's lockfile, or finds it installed.
func (c *claudeVersions) adapter(ctx context.Context) error {
	ready := func(dir string) error { return needFile(dir, acpEntry, "check") }
	if err := c.locked(ctx, "acp", c.acpDir, contract.ClaudeAgentAcpVersion, ready); err != nil {
		return contract.Errorf(contract.CodeInstallFailed, "the Claude ACP adapter %s could not be installed from npm", contract.ClaudeAgentAcpVersion)
	}
	return nil
}

// pinned installs the Claude Code version the image's lockfile pins, or finds it installed, and returns its claude.
func (c *claudeVersions) pinned(ctx context.Context) (string, error) {
	img := c.imageVersion(ctx)
	if !versionRE.MatchString(img) {
		return "", contract.NewError(contract.CodeInstallFailed, "the image pins no Claude Code version")
	}
	if err := c.locked(ctx, "claude-code", c.dir, img, claudeReady); err != nil {
		return "", contract.Errorf(contract.CodeInstallFailed, "Claude Code %s could not be installed from npm", img)
	}
	return claudeExe(filepath.Join(c.dir, img)), nil
}

// locked installs the image's lockfile <manifests>/<pkg> as <root>/<name>, kept while its marker names the same
// lockfile and ready accepts it.
func (c *claudeVersions) locked(ctx context.Context, pkg, root, name string, ready func(dir string) error) error {
	key, err := lockfileKey(filepath.Join(c.manifests, pkg))
	if err == nil {
		start := time.Now()
		var ran bool
		ran, err = installTree(ctx, root, name, key, c.timeout, func(ctx context.Context, dir string) error {
			return c.installLocked(ctx, pkg, dir)
		}, ready)
		if err == nil && ran {
			c.log.Info("installed from the image's lockfile", "package", pkg, "version", name, "durationMs", time.Since(start).Milliseconds())
		}
	}
	if err != nil {
		c.logFailure(ctx, pkg, name, err)
	}
	return err
}

// needFile fails step when dir lacks the file rel.
func needFile(dir, rel, step string) error {
	if !isFile(filepath.Join(dir, rel)) {
		return &stepError{step: step, err: errors.New("no " + filepath.Base(rel))}
	}
	return nil
}

// claudeReady fails unless the tree at dir holds a claude that is the program: when npm skips the package's native
// platform package (a full disk, a failed download, an unsupported architecture) it still exits 0 and leaves the
// package's stub of about 1 KB.
func claudeReady(dir string) error {
	st, err := os.Stat(claudeExe(dir))
	switch {
	case err != nil || !st.Mode().IsRegular():
		return &stepError{step: "check", err: errors.New("no claude executable")}
	case st.Size() <= minClaudeBytes:
		return &stepError{step: "check", err: errors.New("claude is the package's stub, not the native binary: npm skipped the platform package (disk full, download failed or architecture not supported)")}
	}
	return nil
}

// claudeExe is the claude of the tree at prefix.
func claudeExe(prefix string) string { return filepath.Join(prefix, "node_modules", ".bin", "claude") }

// pinnedExecutable is where the pinned claude lives once installed: the machine adapter's own (auth status), ""
// under the test agent or without a pinned version.
func (c *claudeVersions) pinnedExecutable(ctx context.Context) string {
	if c.skip {
		return ""
	}
	if img := c.imageVersion(ctx); versionRE.MatchString(img) {
		return claudeExe(filepath.Join(c.dir, img))
	}
	return ""
}

// installed is the pinned claude once its tree is complete, "" before.
func (c *claudeVersions) installed(ctx context.Context) string {
	img := c.imageVersion(ctx)
	dir := filepath.Join(c.dir, img)
	key, err := lockfileKey(filepath.Join(c.manifests, "claude-code"))
	if c.skip || err != nil || !versionRE.MatchString(img) || treeKey(dir) != key || claudeReady(dir) != nil {
		return ""
	}
	return claudeExe(dir)
}

func (c *claudeVersions) use(exe string, skew bool) {
	c.mu.Lock()
	c.exe, c.skew = exe, skew
	c.mu.Unlock()
}

func (c *claudeVersions) imageVersion(ctx context.Context) string {
	c.mu.Lock()
	v := c.imageVer
	c.mu.Unlock()
	if v != "" {
		return v
	}
	out, err := c.image(ctx)
	if err != nil {
		return ""
	}
	v = firstSemver.FindString(out)
	c.mu.Lock()
	c.imageVer = v
	c.mu.Unlock()
	return v
}

// executable is CLAUDE_CODE_EXECUTABLE for new agents ("" = the adapter's own).
func (c *claudeVersions) executable() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exe
}

func (c *claudeVersions) warnings() []contract.WarningCode {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.skew {
		return []contract.WarningCode{contract.WarnClaudeVersionSkew}
	}
	return nil
}

// prune keeps the newest claudeVersionsKept versions and always the ones in keep (the laptop's, the pinned one).
func (c *claudeVersions) prune(keep ...string) {
	pruneTrees(c.dir, contract.ClaudeVersionsKept, keep...)
}

// pruneTrees removes the version trees in root beyond the newest kept, except the ones in keep, and what interrupted
// installs left. It needs root's lock and skips the pruning while an install holds it.
func pruneTrees(root string, kept int, keep ...string) {
	unlock, ok := tryLock(root)
	if !ok {
		return
	}
	defer unlock()
	if removeLeftovers(root) != nil {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	var vs []string
	for _, e := range entries {
		if e.IsDir() && versionRE.MatchString(e.Name()) {
			vs = append(vs, e.Name())
		}
	}
	slices.SortFunc(vs, func(a, b string) int { return semver.Compare("v"+b, "v"+a) })
	for i, v := range vs {
		if i >= kept && !slices.Contains(keep, v) {
			_ = removeTree(root, v)
		}
	}
}

func semverAtLeast(have, min string) bool {
	h := firstSemver.FindString(have)
	return h != "" && semver.Compare("v"+h, "v"+min) >= 0
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// npmInstall runs npmInstallCmd with Claude Code's npm cache, emptied once it succeeded; npm ≥ 12 needs
// --allow-scripts for the package's install script.
func npmInstall(dataDir string) func(ctx context.Context, version, prefix string) error {
	return func(ctx context.Context, version, prefix string) error {
		if !versionRE.MatchString(version) {
			return errors.New("invalid version")
		}
		cache := npmCache(dataDir, "claude-code")
		if err := run("npm install", npmInstallCmd(ctx, version, prefix, cache, npmMajor(ctx) >= 12)); err != nil {
			return err
		}
		_ = os.RemoveAll(cache)
		return nil
	}
}

// npmInstallCmd is the machine.md §1.7 install, run as root: npm config files luna controls are
// not read, root's own npm cache, and no secret or LUNAFOLD_* variable in its environment.
func npmInstallCmd(ctx context.Context, version, prefix, cache string, allowScripts bool) *exec.Cmd {
	args := append([]string{"install", "--prefix", prefix, "--registry=https://registry.npmjs.org/"}, contract.MachineNpmConfigArgs()...)
	args = append(args, claudePackage+"@"+version)
	if allowScripts {
		args = append(args, "--allow-scripts="+claudePackage)
	}
	cmd := exec.CommandContext(ctx, "npm", args...)
	cmd.Env = npmEnv(cache)
	return cmd
}

// npmEnv is the environment of root's npm: no secret, no LUNAFOLD_* variable, root's npm cache on the volume, and
// the runner's proxy and CA variables when set (contract.NpmPassthrough).
func npmEnv(cache string) []string {
	return append([]string{"PATH=" + os.Getenv("PATH"), "HOME=/root", "npm_config_cache=" + cache},
		contract.NpmPassthroughEnv(os.Environ())...)
}

// rootEnv is the environment of tools the runner runs as root: never the device token or the
// agent credential.
func rootEnv() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=/root", "DISABLE_AUTOUPDATER=1"}
}

// npmVersionCmd is root's `npm --version`, with the flags and the environment of root's other npm calls.
func npmVersionCmd(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "npm", append([]string{"--version"}, contract.MachineNpmConfigArgs()...)...)
	cmd.Env = append(rootEnv(), contract.NpmPassthroughEnv(os.Environ())...)
	return cmd
}

func npmMajor(ctx context.Context) int {
	out, err := npmVersionCmd(ctx).Output()
	if err != nil {
		return 0
	}
	major, _, _ := strings.Cut(strings.TrimSpace(string(out)), ".")
	n, _ := strconv.Atoi(major)
	return n
}
