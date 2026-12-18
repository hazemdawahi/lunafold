package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// fakeTools puts fake npm, node and claude scripts on PATH; npm records its arguments in npm.log.
func fakeTools(t *testing.T, root string) (binDir, npmLog string) {
	t.Helper()
	binDir = t.TempDir()
	npmLog = filepath.Join(binDir, "npm.log")
	ls := `{"dependencies":{"typescript":{"version":"5.6.3"},"npm":{"version":"10.9.4"},"corepack":{"version":"0.30.0"},` +
		`"lunafold":{"version":"1.0.0"},"@anthropic-ai/claude-code":{"version":"2.1.400"},"linked-tool":{"version":"0.1.0"},` +
		`"@scope/tool":{"version":"1.2.3"}}}`
	scripts := map[string]string{
		"node":   "#!/bin/sh\necho v22.19.0\n",
		"claude": "#!/bin/sh\necho '2.1.400 (Claude Code)'\n",
		"npm": "#!/bin/sh\ncase \"$1\" in\nroot) echo '" + root + "' ;;\nls) echo '" + ls + "'; exit 1 ;;\n" +
			"install) echo \"$*\" >> '" + npmLog + "'\n  env > '" + filepath.Join(binDir, "npm-env.txt") + "'\n  for last; do :; done\n  case \"$last\" in fails@*) echo 'npm ERR! 404' >&2; exit 1 ;; esac\n" +
			"  name=\"${last%@*}\"; mkdir -p \"$npm_config_prefix/lib/node_modules/$name\"\n" +
			"  echo \"{\\\"version\\\":\\\"${last##*@}\\\"}\" > \"$npm_config_prefix/lib/node_modules/$name/package.json\" ;;\nesac\n",
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+":/usr/bin:/bin")
	return binDir, npmLog
}

func TestBuildManifestAndGenerate(t *testing.T) {
	root := filepath.Join(t.TempDir(), "lib", "node_modules")
	if err := os.MkdirAll(filepath.Join(root, "@scope", "tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "linked-tool")); err != nil {
		t.Fatal(err)
	}
	binDir, _ := fakeTools(t, root)
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + binDir + ":/usr/bin:/bin"})
	e.a.opts.Executable = filepath.Join(binDir, "claude")
	m, linked, err := e.a.BuildManifest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []NpmGlobal{{Name: "@scope/tool", Version: "1.2.3"}, {Name: "typescript", Version: "5.6.3"}}
	if !slices.Equal(m.NpmGlobals, want) || !slices.Equal(linked, []string{"linked-tool"}) || m.Node.Version != "22.19.0" ||
		m.ClaudeCodeVersion != "2.1.400" || m.GeneratedAt != testStart.UnixMilli() {
		t.Fatalf("manifest = %+v, linked %v", m, linked)
	}

	if _, ok, _ := e.a.Generate(context.Background(), ManifestPath); ok {
		t.Fatal("generated without GenerateManifest")
	}
	e.a.opts.GenerateManifest = true
	first, ok, err := e.a.Generate(context.Background(), ManifestPath)
	if err != nil || !ok {
		t.Fatalf("Generate = %v, %v", ok, err)
	}
	e.clock.Advance(contract.FullRescanIntervalS * time.Second)
	again, _, _ := e.a.Generate(context.Background(), ManifestPath)
	if string(again) != string(first) {
		t.Fatal("an unchanged manifest changed bytes (only generatedAt would differ)")
	}
	if _, ok, _ := e.a.Generate(context.Background(), "config/other.json"); ok {
		t.Fatal("generated an unknown path")
	}
}

func TestDoctorChecks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "lib", "node_modules")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "linked-tool")); err != nil {
		t.Fatal(err)
	}
	binDir, _ := fakeTools(t, root)
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + binDir + ":/usr/bin:/bin"})
	e.a.opts.Executable = filepath.Join(binDir, "claude")
	e.a.opts.AdapterPrefix = filepath.Join(e.home, "acp")
	e.a.opts.GenerateManifest = true
	writeFile(t, filepath.Join(e.a.opts.AdapterPrefix, "node_modules", "@agentclientprotocol", "claude-agent-acp", "package.json"),
		`{"version":"`+contract.ClaudeAgentAcpVersion+`"}`)
	byID := map[string]contract.DoctorCheck{}
	for _, c := range e.a.DoctorChecks(context.Background()) {
		byID[c.ID] = c
	}
	for _, id := range []string{"claude_version", "claude_agent_acp", "node_version", "npm_globals_left_out", "claude_hooks_installed"} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("no %s check: %+v", id, byID)
		}
	}
	if !byID["claude_version"].OK || !byID["claude_agent_acp"].OK || !byID["node_version"].OK ||
		!strings.Contains(byID["npm_globals_left_out"].Message, "linked-tool") {
		t.Fatalf("checks = %+v", byID)
	}
	if err := os.WriteFile(filepath.Join(binDir, "node"), []byte("#!/bin/sh\necho v20.11.1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.a.opts.AdapterPrefix = filepath.Join(e.home, "missing")
	for _, c := range e.a.DoctorChecks(context.Background()) {
		if (c.ID == "node_version" || c.ID == "claude_agent_acp") && (c.OK || c.Severity != "error" || c.Fix == nil) {
			t.Fatalf("%s should fail with a fix: %+v", c.ID, c)
		}
		// Setup installs the adapter (D-111), so the fix is its adapter step alone.
		if c.ID == "claude_agent_acp" && *c.Fix != `Run "lunafold setup --adapter": it installs only the adapter, with npm from registry.npmjs.org, without the rest of setup.` {
			t.Fatalf("claude_agent_acp fix = %q", *c.Fix)
		}
	}
}

func TestSetupToolsOnTheMachine(t *testing.T) {
	binDir, npmLog := fakeTools(t, t.TempDir())
	runnerPath := binDir + ":/usr/bin:/bin"
	e := newEnv(t, contract.DeviceMachine, []string{"PATH=" + runnerPath, "HOME=/root", "LANG=C.UTF-8",
		"ANTHROPIC_API_KEY=sk-ant-api03-fake", "CLAUDE_CODE_OAUTH_TOKEN=fake-oauth", "LUNAFOLD_RUNNER=1", "FLY_APP_NAME=fake"})
	e.a.opts.ToolDataDir = filepath.Join(e.home, "data")
	prefix := filepath.Join(e.a.opts.ToolDataDir, "npm-global")
	writeFile(t, filepath.Join(prefix, "lib", "node_modules", "typescript", "package.json"), `{"version":"5.6.3"}`)
	m := ToolManifest{NpmGlobals: []NpmGlobal{{Name: "typescript", Version: "5.6.3"}, {Name: "@scope/tool", Version: "1.2.3"},
		{Name: "fails", Version: "1.0.0"}, {Name: "-rf", Version: "1.0.0"}, {Name: "evil", Version: "1.0.0 --global-style"}}}
	raw, _ := json.Marshal(m)
	writeFile(t, filepath.Join(e.a.opts.LunafoldDir, "tooling", "manifest.json"), string(raw))
	writeFile(t, filepath.Join(e.a.opts.LunafoldDir, "machine-setup.sh"), "echo ran >> ran.txt\nenv > setup-env.txt\n")

	ws := e.a.SetupTools(context.Background())
	var failed []string
	for _, w := range ws {
		if w.Code != contract.WarnToolInstallFailed {
			t.Fatalf("unexpected warning %+v", w)
		}
		failed = append(failed, w.Details["name"].(string))
	}
	if !slices.Equal(failed, []string{"fails", "-rf", "evil"}) {
		t.Fatalf("failed installs = %v", failed)
	}
	log, _ := os.ReadFile(npmLog)
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	prefixArgs := "install -g --ignore-scripts --registry=https://registry.npmjs.org/ --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc "
	if len(lines) != 2 || lines[0] != prefixArgs+"@scope/tool@1.2.3" || lines[1] != prefixArgs+"fails@1.0.0" {
		t.Fatalf("npm calls = %q", lines)
	}
	// the agent user's environment: PATH with the npm globals, the agent's HOME, LANG; no credential
	// and nothing else of the root runner's
	setupEnv := map[string]string{"PATH": runnerPath + ":" + filepath.Join(prefix, "bin"), "HOME": "/home/luna",
		"LANG": "C.UTF-8", "npm_config_prefix": "", "npm_config_cache": ""}
	npmEnv := map[string]string{"PATH": setupEnv["PATH"], "HOME": "/home/luna", "LANG": "C.UTF-8",
		"npm_config_prefix": prefix, "npm_config_cache": "/home/luna/.npm"}
	for file, want := range map[string]map[string]string{filepath.Join(binDir, "npm-env.txt"): npmEnv,
		filepath.Join(e.a.opts.ToolDataDir, "setup-env.txt"): setupEnv} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		got := envMap(strings.Split(strings.TrimSpace(string(data)), "\n"))
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: %s = %q, want %q", filepath.Base(file), k, got[k], v)
			}
		}
		for k := range got {
			if k == "ANTHROPIC_API_KEY" || k == "CLAUDE_CODE_OAUTH_TOKEN" || strings.HasPrefix(k, "LUNAFOLD_") || strings.HasPrefix(k, "FLY_") {
				t.Errorf("%s: the root runner's %s was passed", filepath.Base(file), k)
			}
		}
	}
	ran, err := os.ReadFile(filepath.Join(e.a.opts.ToolDataDir, "ran.txt"))
	if err != nil || string(ran) != "ran\n" {
		t.Fatalf("machine-setup.sh did not run in the data dir: %q, %v", ran, err)
	}
	if _, err := os.Stat(filepath.Join(e.a.opts.ToolDataDir, "logs", "machine-setup.log")); err != nil {
		t.Fatal(err)
	}

	// within one start, once per content: a second pass installs only what is still missing and skips
	// the script
	ranTimes := func() int {
		ran, _ := os.ReadFile(filepath.Join(e.a.opts.ToolDataDir, "ran.txt"))
		return strings.Count(string(ran), "ran\n")
	}
	e.a.SetupTools(context.Background())
	if n := ranTimes(); n != 1 {
		t.Fatalf("machine-setup.sh ran %d times in one start for the same content", n)
	}
	if log, _ := os.ReadFile(npmLog); strings.Count(string(log), "@scope/tool") != 1 {
		t.Fatal("an installed global was installed again")
	}

	// a restart: the root filesystem starts from the image again (what the script installed outside
	// the volume is gone), the volume stays, here with the success marker an older runner left on it;
	// the script runs again, once, and the globals on the volume are not installed again
	script, err := os.ReadFile(filepath.Join(e.a.opts.LunafoldDir, "machine-setup.sh"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(script)
	writeFile(t, filepath.Join(e.a.opts.ToolDataDir, "state", "machine-setup."+hex.EncodeToString(sum[:])+".done"), "")
	restarted, err := New(e.a.opts)
	if err != nil {
		t.Fatal(err)
	}
	restarted.SetupTools(context.Background())
	restarted.SetupTools(context.Background())
	if n := ranTimes(); n != 2 {
		t.Fatalf("machine-setup.sh ran %d times in two starts, want 2", n)
	}
	if log, _ := os.ReadFile(npmLog); strings.Count(string(log), "@scope/tool") != 1 {
		t.Fatal("an installed global was installed again after a restart")
	}

	writeFile(t, filepath.Join(e.a.opts.LunafoldDir, "machine-setup.sh"), "exit 3\n")
	ws = restarted.SetupTools(context.Background())
	if len(ws) == 0 || ws[len(ws)-1].Code != contract.WarnMachineSetupFailed {
		t.Fatalf("failing script warnings = %+v", ws)
	}
}
