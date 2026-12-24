package runner

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// codexAcpEntry is the entry point of Codex's ACP adapter in its tree (agents.md §8.1).
var codexAcpEntry = filepath.Join("node_modules", "@agentclientprotocol", "codex-acp", "dist", "index.js")

// codexSoftware installs Codex and codex-acp on the data volume, says where they are, and asks Codex whether its sandbox
// works on this machine (agents.md §8.1, §8.10; machine.md §1.7). The runner does not call it yet.
type codexSoftware struct {
	data      string // the volume: codex/<version>/, codex-acp/<codexAcpVersion>/ and codex-home/
	manifests string // what the image brings (manifestDir): codex/, codex-acp/ and etc-codex/
	etc       string // Codex's own system folder, /etc/codex
	log       *slog.Logger
	trees     *claudeVersions // only its locked install, which knows no agent
}

func newCodexSoftware(data, manifests string, log *slog.Logger) *codexSoftware {
	c := &codexSoftware{data: data, manifests: manifests, etc: "/etc/codex", log: log}
	c.trees = &claudeVersions{manifests: manifests, installLocked: c.npm, timeout: contract.CodexInstallTimeoutMs * time.Millisecond, log: log}
	return c
}

// install puts codex-acp and Codex on the volume from the image's lockfiles, each as a tree that exists only whole: one that
// was cut is made again, a whole one stays, one of an earlier image goes. install_failed names what is missing; the caller
// tries again, as boot does.
func (c *codexSoftware) install(ctx context.Context) error {
	for _, p := range []struct {
		pkg, version string
		ready        func(dir string) error
	}{
		{"codex-acp", contract.CodexAcpVersion, func(dir string) error { return needFile(dir, codexAcpEntry, "check") }},
		{"codex", c.version(), codexReady},
	} {
		if !versionRE.MatchString(p.version) {
			return contract.Errorf(contract.CodeInstallFailed, "the image pins no version of %s", p.pkg)
		}
		root := filepath.Join(c.data, p.pkg)
		err := os.MkdirAll(root, 0o755)
		if err == nil {
			err = c.trees.locked(ctx, p.pkg, root, p.version, p.ready)
		}
		if err != nil {
			return contract.Errorf(contract.CodeInstallFailed, "%s %s could not be installed from npm", p.pkg, p.version)
		}
		pruneTrees(root, 0, p.version)
	}
	return nil
}

// npm installs the image's lockfile <manifests>/<pkg> into prefix. codex-acp goes without its optional packages, a second
// copy of Codex; Codex needs its own, for one of them holds the program.
func (c *codexSoftware) npm(ctx context.Context, pkg, prefix string) error {
	for _, f := range []string{"package.json", "package-lock.json"} {
		b, err := os.ReadFile(filepath.Join(c.manifests, pkg, f))
		if err == nil {
			err = os.WriteFile(filepath.Join(prefix, f), b, 0o644)
		}
		if err != nil {
			return err
		}
	}
	cache := npmCache(c.data, pkg)
	_ = os.RemoveAll(filepath.Join(cache, "_cacache", "tmp")) // where each npm that was cut left what it had, up to 164 MB
	if err := run("npm ci", npmCICmd(ctx, prefix, cache, pkg == "codex-acp")); err != nil {
		return err
	}
	_ = os.RemoveAll(cache) // the tree holds it all now
	return nil
}

// version is the Codex that the image pins, "" when it pins none.
func (c *codexSoftware) version() string {
	var p struct{ Dependencies map[string]string }
	b, err := os.ReadFile(filepath.Join(c.manifests, "codex", "package.json"))
	if err != nil || json.Unmarshal(b, &p) != nil {
		return ""
	}
	return p.Dependencies["@openai/codex"]
}

// codexFile is the file rel of the program's own folder in the tree dir: npm keeps it in a package for this processor.
func codexFile(dir, rel string) string {
	cpu, triple := "x64", "x86_64-unknown-linux-musl"
	if runtime.GOARCH == "arm64" {
		cpu, triple = "arm64", "aarch64-unknown-linux-musl"
	}
	return filepath.Join(dir, "node_modules", "@openai", "codex-linux-"+cpu, "vendor", triple, rel)
}

// codexReady fails unless the tree at dir is a whole Codex: the program, the one that runs the newer models' tool, and the
// sandbox. When npm skips the package they are in (a full disk, a failed download) it still exits 0.
func codexReady(dir string) error {
	for _, rel := range []string{"bin/codex", "bin/codex-code-mode-host", "codex-resources/bwrap"} {
		if err := needFile(codexFile(dir, ""), rel, "check"); err != nil {
			return err
		}
	}
	return nil
}

// executable is the program of Codex, "" until it is there whole. Never the package's codex.js, which can update itself.
func (c *codexSoftware) executable() string {
	dir := filepath.Join(c.data, "codex", c.version())
	if treeKey(dir) == "" || codexReady(dir) != nil {
		return ""
	}
	return codexFile(dir, "bin/codex")
}

// adapterPrefix is the npm prefix of codex-acp.
func (c *codexSoftware) adapterPrefix() string {
	return filepath.Join(c.data, "codex-acp", contract.CodexAcpVersion)
}

// settings writes requirements.toml in Codex's system folder: the image's, and on a machine with a key for Codex one line
// before it. Without that line Codex keeps the key in auth.json, and in config.toml the agent's own settings would win over
// it. Only for root on a cloud or own machine: on a computer that folder is its owner's.
func (c *codexSoftware) settings(key bool) error {
	b, err := os.ReadFile(filepath.Join(c.manifests, "etc-codex", "requirements.toml"))
	if err != nil {
		return err
	}
	if key {
		b = append([]byte("cli_auth_credentials_store = \"ephemeral\"\n"), b...)
	}
	if err := os.MkdirAll(c.etc, 0o755); err != nil { // the agent's user reads it: Codex does not start without
		return err
	}
	return config.WriteFileAtomic(filepath.Join(c.etc, "requirements.toml"), b, 0o644)
}

// sandbox asks Codex whether it can start the sandbox in which it runs each command, as owner, the agent's user: nil is yes.
// While it fails this machine offers no Codex session. Without its sandbox Codex does not ask reliably: a command fails, and
// the model decides whether it asks, gives up or says that the work is done (agents.md §8.10).
func (c *codexSoftware) sandbox(ctx context.Context, owner *contract.FileOwner) error {
	exe := c.executable()
	if exe == "" {
		return contract.NewError(contract.CodeInstallFailed, "Codex is not installed on this machine yet")
	}
	home := filepath.Join(c.data, "codex-home")
	err := os.MkdirAll(home, 0o700)
	if err == nil && owner != nil {
		err = os.Lchown(home, owner.UID, owner.GID)
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, contract.AgentSandboxCheckMs*time.Millisecond)
	defer cancel()
	// -P: settings of the agent's that allow everything would make Codex run the command without a sandbox, and say yes.
	cmd := exec.CommandContext(ctx, exe, "sandbox", "-P", ":read-only", "--", "/bin/true")
	cmd.Dir, cmd.Env = home, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + home}
	asUser(cmd, owner)
	cmd.WaitDelay = contract.AgentExitWaitMs * time.Millisecond
	out, err := cmd.CombinedOutput()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return contract.NewError(contract.CodeUnavailable, "Codex did not say in time whether its sandbox works on this machine")
	}
	c.log.Warn("codex cannot start its sandbox, so this machine offers no Codex session")
	c.log.Debug("codex sandbox", "error", err.Error(), "output", string(out))
	return contract.NewError(contract.CodeNotSupported, "Codex cannot start its sandbox on this machine")
}
