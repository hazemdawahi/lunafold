package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// fakeTools puts fake npm, node and claude scripts on PATH; npm records its arguments in npm.log. On Windows it only
// answers what a computer asks: `root` and `ls`.
func fakeTools(t *testing.T, root string) (binDir, npmLog string) {
	t.Helper()
	binDir = t.TempDir()
	npmLog = filepath.Join(binDir, "npm.log")
	ls := `{"dependencies":{"typescript":{"version":"5.6.3"},"npm":{"version":"10.9.4"},"corepack":{"version":"0.30.0"},` +
		`"lunafold":{"version":"1.0.0"},"@anthropic-ai/claude-code":{"version":"2.1.400"},"linked-tool":{"version":"0.1.0"},` +
		`"@scope/tool":{"version":"1.2.3"}}}`
	writeProgram(t, binDir, "node", "echo v22.19.0\n", "echo v22.19.0\n")
	writeProgram(t, binDir, "claude", "echo '2.1.400 (Claude Code)'\n", "echo 2.1.400 (Claude Code)\n")
	writeProgram(t, binDir, "npm",
		"case \"$1\" in\nroot|ls) echo \"$*\" >> '"+filepath.Join(binDir, "npm-read.log")+"' ;;\nesac\n"+
			"case \"$1\" in\nroot) echo '"+root+"' ;;\nls) echo '"+ls+"'; exit 1 ;;\n"+
			"install) echo \"$*\" >> '"+npmLog+"'\n  env > '"+filepath.Join(binDir, "npm-env.txt")+"'\n  for last; do :; done\n  case \"$last\" in fails@*) echo 'npm ERR! 404' >&2; exit 1 ;; esac\n"+
			"  name=\"${last%@*}\"; mkdir -p \"$npm_config_prefix/lib/node_modules/$name\"\n"+
			"  echo \"{\\\"version\\\":\\\"${last##*@}\\\"}\" > \"$npm_config_prefix/lib/node_modules/$name/package.json\" ;;\nesac\n",
		">>\""+filepath.Join(binDir, "npm-read.log")+"\" echo %*\ngoto %~1\n:root\necho "+root+"\nexit /b 0\n:ls\necho "+ls+"\nexit /b 1\n")
	t.Setenv("PATH", pathWith(binDir))
	return binDir, npmLog
}

func TestBuildManifestAndGenerate(t *testing.T) {
	root := filepath.Join(t.TempDir(), "lib", "node_modules")
	if err := os.MkdirAll(filepath.Join(root, "@scope", "tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlink(t, t.TempDir(), filepath.Join(root, "linked-tool"))
	binDir, _ := fakeTools(t, root)
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + pathWith(binDir)})
	e.a.opts.Executable = programIn(binDir, "claude")
	m, linked, err := e.a.BuildManifest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []NpmGlobal{{Name: "@scope/tool", Version: "1.2.3"}, {Name: "typescript", Version: "5.6.3"}}
	if !slices.Equal(m.NpmGlobals, want) || !slices.Equal(linked, []string{"linked-tool"}) || m.Node.Version != "22.19.0" ||
		m.ClaudeCodeVersion != "2.1.400" || m.GeneratedAt != testStart.UnixMilli() {
		t.Fatalf("manifest = %+v, linked %v", m, linked)
	}
	if calls, _ := os.ReadFile(filepath.Join(binDir, "npm-read.log")); strings.ReplaceAll(string(calls), "\r\n", "\n") != "root -g --no-update-notifier\nls -g --depth=0 --json --no-update-notifier\n" {
		t.Fatalf("npm calls %q, want no update check", calls)
	}

	if _, ok, _ := e.a.Generate(context.Background(), ManifestPath); ok {
		t.Fatal("generated without GenerateManifest")
	}
	e.a.opts.GenerateManifest = true
	first, ok, err := e.a.Generate(context.Background(), ManifestPath)
	if err != nil || !ok {
		t.Fatalf("Generate = %v, %v", ok, err)
	}
	if m.Git == nil && !slices.Equal(e.a.Unsaid(ManifestPath), []string{"git"}) {
		t.Errorf("it says nothing of %v, want only git's author", e.a.Unsaid(ManifestPath))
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

// What a new computer gets ready with stands in the list as soon as it is known, also between two lists of npm and on a
// computer whose npm gives none.
func TestTheManifestHasTheComputersTools(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + t.TempDir()})
	e.a.opts.GenerateManifest = true
	t.Setenv("PATH", t.TempDir())
	if _, ok, err := e.a.Generate(context.Background(), ManifestPath); ok || err == nil {
		t.Fatalf("a computer without npm and git has a list: %v, %v", ok, err)
	}
	e.clock.Advance(contract.FullRescanIntervalS * time.Second)
	read := func() (m contract.ToolingManifest, text string) {
		t.Helper()
		data, ok, err := e.a.Generate(context.Background(), ManifestPath)
		if err != nil || !ok {
			t.Fatalf("Generate = %v, %v", ok, err)
		}
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m, string(data)
	}
	jq := contract.HomebrewPackage{Name: "jq", Version: "1.8.1"}
	brew := &contract.HomebrewList{Formulae: []contract.HomebrewPackage{jq}, Casks: []contract.HomebrewPackage{}, Taps: []string{}}
	e.a.SetComputer(contract.ToolingManifest{Homebrew: brew})
	m, first := read()
	if m.Homebrew == nil || !slices.Equal(m.Homebrew.Formulae, brew.Formulae) || m.Installed != nil || !slices.Contains(e.a.Unsaid(ManifestPath), "npmGlobals") {
		t.Errorf("list %s, unsaid %v", first, e.a.Unsaid(ManifestPath))
	}
	if _, again := read(); again != first {
		t.Error("nothing changed, and the list has other bytes")
	}
	e.a.SetComputer(contract.ToolingManifest{Installed: []contract.InstalledLock{{Lock: "shop/uv.lock", Manager: contract.LockUv}}})
	if m, text := read(); m.Homebrew != nil || len(m.Installed) != 1 {
		t.Errorf("after an install and without Homebrew: %s", text)
	}

	// All that the shared example says of a computer reaches the other ones, its databases too.
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "agents", "ToolingManifest.computer.json"))
	if err != nil {
		t.Fatal(err)
	}
	var all contract.ToolingManifest
	if err := json.Unmarshal(raw, &all); err != nil || len(all.Databases) == 0 {
		t.Fatalf("the example has %d databases: %v", len(all.Databases), err)
	}
	e.a.SetComputer(all)
	m, text := read()
	m.GeneratedAt, m.ClaudeCodeVersion, m.Node, m.NpmGlobals = all.GeneratedAt, all.ClaudeCodeVersion, all.Node, all.NpmGlobals // of this computer
	if !reflect.DeepEqual(m, all) {
		t.Errorf("the list has\n%s\nand the computer gave\n%s", text, raw)
	}
}

// git's own words for the name and the address come through as they are, also on a computer without npm; half an author is none.
func TestTheManifestNamesGitsAuthor(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git here")
	}
	bin := filepath.Dir(git) // git for Windows starts from its own folder only, which has no npm
	if runtime.GOOS != "windows" {
		bin = t.TempDir()
		if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	home := t.TempDir()
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + bin, "HOME=" + home, "USERPROFILE=" + home, "GIT_CONFIG_NOSYSTEM=1"})
	set := func(args ...string) {
		t.Helper()
		c := exec.Command(git, append([]string{"config", "--file"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	config, more := filepath.Join(home, ".gitconfig"), filepath.Join(home, "more")
	if _, _, err := e.a.BuildManifest(context.Background()); err == nil {
		t.Fatal("a computer without npm and without an author has nothing to say, and says it")
	}
	set(config, "user.name", `Ada "the \ first" Löve; # one`)
	if _, _, err := e.a.BuildManifest(context.Background()); err == nil {
		t.Fatal("a name without an address went out")
	}
	set(config, "include.path", more)
	set(more, "user.email", "ada@example.com")
	m, _, err := e.a.BuildManifest(context.Background())
	if err != nil || m.Git == nil || *m.Git != (contract.GitAuthor{Name: `Ada "the \ first" Löve; # one`, Email: "ada@example.com"}) {
		t.Fatalf("author %+v, %v", m.Git, err)
	}
	e.a.opts.GenerateManifest = true
	data, _, err := e.a.Generate(context.Background(), ManifestPath)
	if want := `"node":{"version":"0.0.0"},"npmGlobals":[]`; err != nil || !strings.Contains(string(data), want) ||
		!slices.Equal(e.a.Unsaid(ManifestPath), []string{"npmGlobals", "node"}) {
		t.Errorf("list %s without %q, %v; it says nothing of %v", data, want, err, e.a.Unsaid(ManifestPath))
	}
	set(more, "user.email", "two\nlines")
	if m, _, _ := e.a.BuildManifest(context.Background()); m.Git != nil {
		t.Errorf("author %+v", m.Git)
	}
}

func TestDoctorChecks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "lib", "node_modules")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	symlink(t, t.TempDir(), filepath.Join(root, "linked-tool"))
	binDir, _ := fakeTools(t, root)
	e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + pathWith(binDir)})
	e.a.opts.Executable = programIn(binDir, "claude")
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
	writeProgram(t, binDir, "node", "echo v20.11.1\n", "echo v20.11.1\n")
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
	onlyOnAServer(t)
	binDir, npmLog := fakeTools(t, t.TempDir())
	runnerPath := binDir + ":/usr/bin:/bin"
	e := newEnv(t, contract.DeviceMachine, []string{"PATH=" + runnerPath, "HOME=/root", "LANG=C.UTF-8",
		"ANTHROPIC_API_KEY=sk-ant-api03-fake", "CLAUDE_CODE_OAUTH_TOKEN=fake-oauth", "LUNAFOLD_RUNNER=1", "FLY_APP_NAME=fake",
		"HTTPS_PROXY=http://proxy.test:3128", "no_proxy=localhost", "NODE_EXTRA_CA_CERTS=/etc/ssl/proxy-ca.pem", "HTTP_PROXY=",
		"npm_config_registry=https://evil.test/"})
	e.a.opts.ToolDataDir = filepath.Join(e.home, "data")
	prefix := filepath.Join(e.a.opts.ToolDataDir, "npm-global")
	writeFile(t, filepath.Join(prefix, "lib", "node_modules", "typescript", "package.json"), `{"version":"5.6.3"}`)
	m := ToolManifest{NpmGlobals: []NpmGlobal{{Name: "typescript", Version: "5.6.3"}, {Name: "@scope/tool", Version: "1.2.3"},
		{Name: "fails", Version: "1.0.0"}, {Name: "-rf", Version: "1.0.0"}, {Name: "evil", Version: "1.0.0 --global-style"},
		{Name: "own-deploy", Version: "0.3.0", Source: contract.ToolOther}, {Name: "asked", Version: "1.0.0", Source: contract.ToolPublic}}}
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
	if !slices.Equal(failed, []string{"fails", "-rf", "evil", "own-deploy"}) {
		t.Fatalf("failed installs = %v", failed)
	}
	log, _ := os.ReadFile(npmLog)
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	prefixArgs := "install -g --ignore-scripts --registry=https://registry.npmjs.org/ --no-update-notifier --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc "
	if len(lines) != 3 || lines[0] != prefixArgs+"@scope/tool@1.2.3" || lines[1] != prefixArgs+"fails@1.0.0" || lines[2] != prefixArgs+"asked@1.0.0" {
		t.Fatalf("npm calls = %q", lines)
	}
	// the agent user's environment: PATH with the npm globals, the agent's HOME, LANG and the root
	// runner's proxy and CA variables that are set, for npm and machine-setup.sh alike; no credential
	// and nothing else of the root runner's
	setupEnv := map[string]string{"PATH": runnerPath + ":" + filepath.Join(prefix, "bin"), "HOME": "/home/luna",
		"LANG": "C.UTF-8", "npm_config_prefix": "", "npm_config_cache": "", "HTTPS_PROXY": "http://proxy.test:3128", "no_proxy": "localhost",
		"NODE_EXTRA_CA_CERTS": "/etc/ssl/proxy-ca.pem", "HTTP_PROXY": "", "npm_config_registry": ""}
	npmEnv := map[string]string{"PATH": setupEnv["PATH"], "HOME": "/home/luna", "LANG": "C.UTF-8",
		"npm_config_prefix": prefix, "npm_config_cache": "/home/luna/.npm", "HTTPS_PROXY": "http://proxy.test:3128",
		"no_proxy": "localhost", "NODE_EXTRA_CA_CERTS": "/etc/ssl/proxy-ca.pem", "npm_config_registry": ""}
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

	ranTimes := func() int {
		ran, _ := os.ReadFile(filepath.Join(e.a.opts.ToolDataDir, "ran.txt"))
		return strings.Count(string(ran), "ran\n")
	}

	// a restart (the runner calls SetupTools once per start): the root filesystem starts from the
	// image again (what the script installed outside the volume is gone), the volume stays, here with
	// the success marker an older runner left on it; the script runs again, and the globals on the
	// volume are not installed again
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

// setupEnv is a machine adapter with a data dir and machine-setup.sh holding script.
func setupEnv(t *testing.T, script string) *testEnv {
	t.Helper()
	onlyOnAServer(t)
	binDir, _ := fakeTools(t, t.TempDir())
	e := newEnv(t, contract.DeviceMachine, []string{"PATH=" + pathWith(binDir)})
	e.a.opts.ToolDataDir = filepath.Join(e.home, "data")
	writeFile(t, filepath.Join(e.a.opts.LunafoldDir, "machine-setup.sh"), script)
	return e
}

// agents.md §5: each run of machine-setup.sh starts its part of the log with a line naming the start
// time and the script's SHA-256, and a log over logMaxBytes becomes machine-setup.log.1 (replacing
// the one before) when the script next starts, so the log stays bounded with a run at every start.
func TestMachineSetupLog(t *testing.T) {
	script := "echo run output\n"
	e := setupEnv(t, script)
	sum := sha256.Sum256([]byte(script))
	run := "=== machine-setup.sh start 2026-12-01T10:00:00Z sha256:" + hex.EncodeToString(sum[:]) + "\nrun output\n"
	logPath := filepath.Join(e.a.opts.ToolDataDir, "logs", "machine-setup.log")
	defer func(max int64) { machineSetupLogMax = max }(machineSetupLogMax)
	machineSetupLogMax = int64(len(run))
	for i, want := range []struct{ log, old string }{{run, ""}, {run + run, ""}, {run, run + run}, {run + run, run + run}, {run, run + run}} {
		if ws := e.a.SetupTools(context.Background()); len(ws) != 0 {
			t.Fatalf("run %d: %+v", i+1, ws)
		}
		log, _ := os.ReadFile(logPath)
		old, _ := os.ReadFile(logPath + ".1")
		if string(log) != want.log || string(old) != want.old {
			t.Fatalf("run %d: machine-setup.log %q, .1 %q; want %q, %q", i+1, log, old, want.log, want.old)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(logPath)); len(entries) != 2 {
		t.Fatalf("log files %v, want machine-setup.log and .1", entries)
	}
}

// A run whose output ends without a newline: the next run's header still starts a line of its own.
func TestMachineSetupLogHeaderStartsALine(t *testing.T) {
	script := "printf 'no newline'\n"
	e := setupEnv(t, script)
	sum := sha256.Sum256([]byte(script))
	header := "=== machine-setup.sh start 2026-12-01T10:00:00Z sha256:" + hex.EncodeToString(sum[:]) + "\n"
	for i := 0; i < 2; i++ {
		if ws := e.a.SetupTools(context.Background()); len(ws) != 0 {
			t.Fatalf("run %d: %+v", i+1, ws)
		}
	}
	log, _ := os.ReadFile(filepath.Join(e.a.opts.ToolDataDir, "logs", "machine-setup.log"))
	if want := header + "no newline\n" + header + "no newline"; string(log) != want {
		t.Fatalf("machine-setup.log %q, want %q", log, want)
	}
}

// An npm that never answers, and leaves a program behind that keeps its output open, is stopped after
// toolListTimeoutMs with all that it started. The last list stays, and the next try comes after fullRescanIntervalS
// (agents.md §5, D-602).
func TestAnNpmThatNeverAnswersIsStopped(t *testing.T) {
	old, limit := toolListTimeout, 3*time.Second // so long can a shell take to start on a busy machine
	toolListTimeout = limit
	t.Cleanup(func() { toolListTimeout = old })
	for _, known := range []bool{false, true} {
		binDir, _ := fakeTools(t, t.TempDir())
		e := newEnv(t, contract.DeviceLaptop, []string{"PATH=" + pathWith(binDir)})
		e.a.opts.Executable = programIn(binDir, "claude")
		e.a.opts.GenerateManifest = true
		ctx := context.Background()
		var list []byte
		if known {
			toolListTimeout = 20 * time.Second // this npm answers
			var ok bool
			var err error
			if list, ok, err = e.a.Generate(ctx, ManifestPath); err != nil || !ok {
				t.Fatalf("Generate = %v, %v", ok, err)
			}
			toolListTimeout = limit
			e.clock.Advance(contract.FullRescanIntervalS * time.Second)
		}
		calls := filepath.Join(binDir, "calls.log")
		writeProgram(t, binDir, "npm", "echo call >> '"+calls+"'\nsleep 600 &\necho $! >> '"+calls+"'\nwait\n",
			">>\""+calls+"\" echo call\nping -n 600 127.0.0.1\n")
		start := time.Now()
		if _, ok, err := e.a.Generate(ctx, ManifestPath); ok || !contract.IsCode(err, contract.CodeUnavailable) || !strings.Contains(err.Error(), "no answer") {
			t.Errorf("known %v: Generate beside an npm that hangs = %v, %v", known, ok, err)
		}
		if took := time.Since(start); took > limit+10*time.Second {
			t.Errorf("it took %v", took)
		}
		got, _ := os.ReadFile(calls)
		words := strings.Fields(string(got))
		if len(words) == 0 || slices.Contains(words[1:], "call") {
			t.Fatalf("npm calls %q, want one", got)
		}
		for _, w := range words[1:] { // proc.TestOutput looks at this for a Windows PC
			pid, _ := strconv.Atoi(w)
			for end := time.Now().Add(5 * time.Second); proc.Alive(pid); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("what npm started still runs")
				}
			}
		}
		again, ok, err := e.a.Generate(ctx, ManifestPath) // soon: npm is not asked
		if ok != known || (err == nil) != known || string(again) != string(list) {
			t.Errorf("known %v: the next answer is %q, %v, %v", known, again, ok, err)
		}
		if now, _ := os.ReadFile(calls); string(now) != string(got) {
			t.Error("npm was asked again at once")
		}
		e.clock.Advance(contract.FullRescanIntervalS * time.Second)
		_, _, _ = e.a.Generate(ctx, ManifestPath)
		if now, _ := os.ReadFile(calls); string(now) == string(got) {
			t.Error("npm is never asked again")
		}
	}
}
