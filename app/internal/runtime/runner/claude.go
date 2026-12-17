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
)

// claudePackage is the Claude Code npm package.
const claudePackage = "@anthropic-ai/claude-code"

var versionRE = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// firstSemver finds the first x.y.z in s ("2.1.347 (Claude Code)" → 2.1.347).
var firstSemver = regexp.MustCompile(`\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?`)

// claudeVersions aligns the agent's Claude Code with the primary laptop's version before an agent
// starts (machine.md §1.7, agents.md §3.8).
type claudeVersions struct {
	dir string // /data/claude
	// primary is the primary laptop's Device.claudeCodeVersion ("" when unknown).
	primary func(ctx context.Context) (string, error)
	// image is the image's own Claude Code version.
	image func(ctx context.Context) (string, error)
	// install runs the npm install of version into prefix.
	install func(ctx context.Context, version, prefix string) error
	timeout time.Duration
	log     *slog.Logger
	// skip is set while LUNAFOLD_ACP_AGENT_COMMAND replaces the agent (machine.md §1.4).
	skip bool

	mu       sync.Mutex
	exe      string // "" = the image's claude
	skew     bool
	imageVer string
}

// Prepare is the engine's step A4: it never fails while the image's version can serve.
func (c *claudeVersions) Prepare(ctx context.Context) error {
	if c.skip {
		return nil
	}
	want, err := c.primary(ctx)
	if err != nil || want == "" {
		return nil
	}
	img := c.imageVersion(ctx)
	if !versionRE.MatchString(want) {
		c.log.Warn("primary laptop reports an invalid Claude Code version")
		return c.fallback(img, want)
	}
	if want == img {
		c.use("", false)
		return nil
	}
	prefix := filepath.Join(c.dir, want)
	bin := filepath.Join(prefix, "node_modules", ".bin", "claude")
	if isFile(bin) {
		c.use(bin, false)
		return nil
	}
	ictx, cancel := context.WithTimeout(ctx, c.timeout)
	start := time.Now()
	err = c.install(ictx, want, prefix)
	cancel()
	if err == nil && isFile(bin) {
		c.log.Info("claude code installed", "version", want, "durationMs", time.Since(start).Milliseconds())
		c.use(bin, false)
		c.prune(want)
		return nil
	}
	_ = os.RemoveAll(prefix)
	c.log.Warn("claude code install failed", "version", want)
	return c.fallback(img, want)
}

// fallback keeps the image's version when it is new enough (claude_version_skew), else install_failed.
func (c *claudeVersions) fallback(img, want string) error {
	if img != "" && semverAtLeast(img, contract.ClaudeCodeMinVersion) {
		c.use("", true)
		return nil
	}
	return contract.Errorf(contract.CodeInstallFailed, "Claude Code %s could not be installed and the image's version is older than %s", want, contract.ClaudeCodeMinVersion)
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

// executable is CLAUDE_CODE_EXECUTABLE for new agents ("" = the image's claude).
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

// prune keeps the newest claudeVersionsKept versions (and always keep).
func (c *claudeVersions) prune(keep string) {
	entries, err := os.ReadDir(c.dir)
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
		if i >= contract.ClaudeVersionsKept && v != keep {
			_ = os.RemoveAll(filepath.Join(c.dir, v))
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

// npmInstall runs npmInstallCmd; npm ≥ 12 needs --allow-scripts for the package's install script.
func npmInstall(dataDir string) func(ctx context.Context, version, prefix string) error {
	return func(ctx context.Context, version, prefix string) error {
		if !versionRE.MatchString(version) {
			return errors.New("invalid version")
		}
		return npmInstallCmd(ctx, version, prefix, dataDir, npmMajor(ctx) >= 12).Run()
	}
}

// npmInstallCmd is the machine.md §1.7 install, run as root: npm config files luna controls are
// not read, root's own npm cache, and no secret or LUNAFOLD_* variable in its environment.
func npmInstallCmd(ctx context.Context, version, prefix, dataDir string, allowScripts bool) *exec.Cmd {
	args := append([]string{"install", "--prefix", prefix, "--registry=https://registry.npmjs.org/"}, contract.MachineNpmConfigArgs()...)
	args = append(args, claudePackage+"@"+version)
	if allowScripts {
		args = append(args, "--allow-scripts="+claudePackage)
	}
	cmd := exec.CommandContext(ctx, "npm", args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=/root", "npm_config_cache=" + filepath.Join(dataDir, "cache", "npm")}
	return cmd
}

// rootEnv is the environment of tools the runner runs as root: never the device token or the
// agent credential.
func rootEnv() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=/root", "DISABLE_AUTOUPDATER=1"}
}

func npmMajor(ctx context.Context) int {
	cmd := exec.CommandContext(ctx, "npm", "--version")
	cmd.Env = rootEnv()
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	major, _, _ := strings.Cut(strings.TrimSpace(string(out)), ".")
	n, _ := strconv.Atoi(major)
	return n
}

// imageClaudeVersion runs the image's `claude --version`.
func imageClaudeVersion(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "--version")
	cmd.Env = rootEnv()
	out, err := cmd.Output()
	return string(out), err
}
