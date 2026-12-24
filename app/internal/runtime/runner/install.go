package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

// The machine image carries no Anthropic software (DECISIONS.md D-110): the runner installs the ACP adapter and
// Claude Code from npm onto the data volume (machine.md §1.7), each as a tree <root>/<name> that exists only
// complete.

// installMarker, written last into a tree, names what it was installed from.
const installMarker = ".lunafold-install"

// manifestDir holds the image's lockfiles (machine.md §1.1): claude-code/ and acp/, each with package.json and
// package-lock.json.
const manifestDir = "/opt/lunafold"

// minClaudeBytes: a claude this small is npm's stub of the package, not the program (machine.md §1.7).
const minClaudeBytes = 1000000

// bootRetry are the waits between the start's install attempts while npm cannot be reached; the last repeats.
var bootRetry = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

// installTree makes <root>/<name> the complete tree for key and reports whether fill ran. It first takes the
// exclusive lock <root>/.lock, which every runner sharing the volume takes, waiting for it at most timeout. Under the
// lock the leftovers of interrupted installs and removals go, and a tree whose marker holds key and that ready
// accepts is kept. Otherwise the tree is removed, fill builds the new one in <root>/.<name>.partial within timeout,
// ready checks it, the marker is written last and the tree is renamed into place.
func installTree(ctx context.Context, root, name, key string, timeout time.Duration, fill func(ctx context.Context, dir string) error, ready func(dir string) error) (bool, error) {
	lctx, cancel := context.WithTimeout(ctx, timeout)
	unlock, err := lockDir(lctx, root)
	cancel()
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			err = &stepError{step: "waiting for another install", err: errors.New("timed out")}
		}
		return false, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return false, err // the runner is stopping: no install starts
	}
	if err := removeLeftovers(root); err != nil {
		return false, err
	}
	dir := filepath.Join(root, name)
	if treeKey(dir) == key && ready(dir) == nil {
		return false, nil
	}
	if err := removeTree(root, name); err != nil {
		return false, err
	}
	staging := filepath.Join(root, "."+name+".partial")
	if err := os.Mkdir(staging, 0o755); err != nil {
		return false, err
	}
	fctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err = os.Chmod(staging, 0o755)
	if err == nil {
		err = fill(fctx, staging)
	}
	if err == nil {
		err = ready(staging)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(staging, installMarker), []byte(key+"\n"), 0o644)
	}
	if err == nil {
		syncDisks() // on disk before it counts as complete
		err = os.Rename(staging, dir)
	}
	if err != nil {
		_ = os.RemoveAll(staging)
	}
	return true, err
}

// removeLeftovers deletes what interrupted installs and removals left in root (.<name>.partial); the caller holds
// root's lock, so no install is using them.
func removeLeftovers(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if n := e.Name(); strings.HasPrefix(n, ".") && strings.HasSuffix(n, ".partial") {
			if err := os.RemoveAll(filepath.Join(root, n)); err != nil {
				return err
			}
		}
	}
	return nil
}

// removeTree deletes <root>/<name>, renamed to its leftover name first, so a kill during the delete leaves no tree
// under its name; the caller holds root's lock and removed the leftovers.
func removeTree(root, name string) error {
	gone := filepath.Join(root, "."+name+".partial")
	if err := os.Rename(filepath.Join(root, name), gone); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.RemoveAll(gone)
}

// lockDir takes an exclusive flock on <root>/.lock (0600), tried every 100 ms until ctx ends. flock belongs to the
// open file, so it orders the goroutines of one runner as well as runners sharing the volume; the descriptor is
// close-on-exec, so no npm child keeps it.
func lockDir(ctx context.Context, root string) (unlock func(), err error) {
	f, err := os.OpenFile(filepath.Join(root, ".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := flock(f)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, &os.PathError{Op: "flock", Path: f.Name(), Err: err}
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// tryLock takes root's lock only when nobody holds it.
func tryLock(root string) (unlock func(), ok bool) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	unlock, err := lockDir(ctx, root)
	return unlock, err == nil
}

// treeKey is the key in dir's marker, "" while dir is no complete tree.
func treeKey(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, installMarker))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// lockfileKey keys a tree installed from manifest's lockfile, so a new lockfile installs again.
func lockfileKey(manifest string) (string, error) {
	b, err := os.ReadFile(filepath.Join(manifest, "package-lock.json"))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "lockfile sha256:" + hex.EncodeToString(sum[:]), nil
}

// pinnedClaudeVersion reads the Claude Code version the image's lockfile pins.
func pinnedClaudeVersion(manifests string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) {
		b, err := os.ReadFile(filepath.Join(manifests, "claude-code", "package-lock.json"))
		if err != nil {
			return "", err
		}
		var lock struct {
			Packages map[string]struct {
				Version string `json:"version"`
			} `json:"packages"`
		}
		if err := json.Unmarshal(b, &lock); err != nil {
			return "", err
		}
		return lock.Packages["node_modules/"+claudePackage].Version, nil
	}
}

// npmCache is root's npm cache for one package's installs, <data>/cache/npm/<claude-code|acp>: used only under that
// package's install lock and emptied after each install that succeeded, so it does not grow with every version.
func npmCache(dataDir, pkg string) string { return filepath.Join(dataDir, "cache", "npm", pkg) }

// npmCICmd is the lockfile install of machine.md §1.7 into prefix, the image build's former command without npm's
// update check (setup's on the laptop has the same flags), run as root like npmInstallCmd; omitOptional for the
// adapter, whose optional packages are the Agent SDK's own claude binaries.
func npmCICmd(ctx context.Context, prefix, cache string, omitOptional bool) *exec.Cmd {
	args := append([]string{"ci", "--omit=dev", "--no-audit", "--no-fund"}, contract.MachineNpmConfigArgs()...)
	args = append(args, "--ignore-scripts")
	if omitOptional {
		args = append(args, "--omit=optional")
	}
	cmd := exec.CommandContext(ctx, "npm", append(args, "--prefix", prefix)...)
	cmd.Env = npmEnv(cache)
	return cmd
}

// npmLocked installs the image's lockfile <manifests>/<pkg> (claude-code or acp) into prefix: npm ci, then for Claude
// Code only its own install.cjs, which links this architecture's native binary over bin/claude.exe.
func npmLocked(dataDir, manifests string) func(ctx context.Context, pkg, prefix string) error {
	return func(ctx context.Context, pkg, prefix string) error {
		for _, f := range []string{"package.json", "package-lock.json"} {
			b, err := os.ReadFile(filepath.Join(manifests, pkg, f))
			if err == nil {
				err = os.WriteFile(filepath.Join(prefix, f), b, 0o644)
			}
			if err != nil {
				return err
			}
		}
		cache := npmCache(dataDir, pkg)
		if err := run("npm ci", npmCICmd(ctx, prefix, cache, pkg == "acp")); err != nil {
			return err
		}
		if pkg == "claude-code" {
			cmd := exec.CommandContext(ctx, "node", "install.cjs")
			cmd.Dir, cmd.Env = filepath.Join(prefix, "node_modules", "@anthropic-ai", "claude-code"), rootEnv()
			if err := run("install.cjs", cmd); err != nil {
				return err
			}
		}
		_ = os.RemoveAll(cache) // the tree holds it all now
		return nil
	}
}

// stepError is a failed install step. Its text names no path (info logs, SEC-24); the output goes to debug only.
type stepError struct {
	step   string
	err    error
	output string
}

func (e *stepError) Error() string { return e.step + ": " + e.err.Error() }
func (e *stepError) Unwrap() error { return e.err }

// run runs cmd, keeping the end of its output for the debug log when it fails.
func run(step string, cmd *exec.Cmd) error {
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if len(out) > 2000 {
		out = out[len(out)-2000:]
	}
	return &stepError{step: step, err: err, output: string(out)}
}

// logFailure logs a failed install: why at warn, without paths; the error and npm's output at debug. An install
// that ended because ctx ended (the runner stops) is no failure: info "install stopped".
func (c *claudeVersions) logFailure(ctx context.Context, pkg, version string, err error) {
	var se *stepError
	if errors.As(err, &se) {
		c.log.Debug("install output", "package", pkg, "version", version, "output", se.output)
	}
	c.log.Debug("install failed", "package", pkg, "version", version, "error", err.Error())
	if ctx.Err() != nil {
		c.log.Info("install stopped", "package", pkg, "version", version)
		return
	}
	reason := logsafe.Err(err)
	switch {
	case se != nil:
		cause := se.err.Error()
		var pe *os.PathError
		if errors.As(se.err, &pe) {
			cause = logsafe.Err(se.err)
		}
		reason = se.step + ": " + cause
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timed out"
	}
	c.log.Warn("install failed", "package", pkg, "version", version, "reason", reason)
}

// boot installs the adapter and the pinned Claude Code when the runner starts (machine.md §1.5), so the first
// session finds them; trees already on the volume cost a look. tried is called after the first attempt, whatever
// its result. While an install fails it tries again after delays (the last repeats) until both are in place, then
// removes other adapter versions and calls done, or until ctx ends. Claude Code trees are pruned by Prepare, which
// knows the laptop's version.
func (c *claudeVersions) boot(ctx context.Context, delays []time.Duration, tried, done func()) {
	start := time.Now()
	for attempt := 0; ; attempt++ {
		err := c.adapter(ctx)
		if err == nil {
			_, err = c.pinned(ctx)
		}
		if attempt == 0 {
			tried()
		}
		if err == nil {
			pruneTrees(c.acpDir, 0, contract.ClaudeAgentAcpVersion)
			done()
			c.log.Info("agent software ready", "durationMs", time.Since(start).Milliseconds())
			return
		}
		if ctx.Err() != nil {
			return
		}
		wait := delays[min(attempt, len(delays)-1)]
		c.log.Warn("agent software not installed; trying again", "code", string(contract.CodeOf(err)), "retryInMs", wait.Milliseconds())
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		for c.rests != nil && c.rests() { // the server goes off, or a stop is taken back in a moment
			select {
			case <-ctx.Done():
				return
			case <-time.After(delays[0]):
			}
		}
	}
}
