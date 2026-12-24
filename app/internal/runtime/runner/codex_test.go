package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// machineFiles is machine/ of the repository: its codex/, codex-acp/ and etc-codex/ are what the image has in manifestDir.
var machineFiles = filepath.Join("..", "..", "..", "..", "machine")

// codexRig is a codexSoftware over an empty volume, with a stand-in npm first on PATH that lays the two packages out as npm
// does, and a stand-in codex in them. The files npm.do and codex.do in dir say how each behaves next.
type codexRig struct {
	*codexSoftware
	dir string
	out *bytes.Buffer // the runner's log, debug too
}

func newCodexRig(t *testing.T) *codexRig {
	t.Helper()
	dir := t.TempDir()
	out := &bytes.Buffer{}
	r := &codexRig{dir: dir, out: out, codexSoftware: newCodexSoftware(filepath.Join(dir, "data"), machineFiles,
		slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})))}
	r.etc = filepath.Join(dir, "etc")
	if err := os.Mkdir(r.data, 0o755); err != nil {
		t.Fatal(err)
	}
	program := codexFile("$prefix", "")
	scripts := map[string]string{
		"bin/npm": `#!/bin/sh
echo "$*" >> "DIR/npm.calls"
env >> "DIR/npm.env"
for a; do [ "$last" = --prefix ] && prefix=$a; last=$a; done
ls "$npm_config_cache/_cacache/tmp" 2> /dev/null >> "DIR/npm.tmp"
mkdir -p "$npm_config_cache/_cacache/tmp" && echo tarball > "$npm_config_cache/_cacache/blob"
case $prefix in */codex-acp/*)
  d="$prefix/node_modules/@agentclientprotocol/codex-acp/dist"
  mkdir -p "$d" && echo entry > "$d/index.js"
  exit ;;
esac
do=$(cat "DIR/npm.do" 2> /dev/null)
[ "$do" = skip ] && exit 0
mkdir -p "PROGRAM/bin" "PROGRAM/codex-resources"
cp "DIR/codex" "PROGRAM/bin/codex"
[ "$do" = hang ] && { echo part > "$npm_config_cache/_cacache/tmp/part"; echo half > "DIR/npm.half"; exec sleep 60; }
echo host > "PROGRAM/bin/codex-code-mode-host"
echo bwrap > "PROGRAM/codex-resources/bwrap"
`,
		"codex": `#!/bin/sh
echo "$*" > "DIR/codex.args"
env > "DIR/codex.env"
pwd > "DIR/codex.cwd"
case $(cat "DIR/codex.do" 2> /dev/null) in
no) echo "bwrap: No permissions to create a new namespace" >&2; exit 1 ;;
hang) sleep 60 & echo $! > "DIR/codex.child"; wait ;;
esac
`}
	for name, text := range scripts {
		writeTestFile(t, filepath.Join(dir, name), strings.NewReplacer("DIR", dir, "PROGRAM", program).Replace(text))
		if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	return r
}

// says sets how the stand-in who (npm, codex) behaves next.
func (r *codexRig) says(t *testing.T, who, do string) {
	writeTestFile(t, filepath.Join(r.dir, who+".do"), do)
}

// lines are the lines of a file that a stand-in wrote, none when there is no such file.
func (r *codexRig) lines(name string) []string {
	b, _ := os.ReadFile(filepath.Join(r.dir, name))
	return strings.FieldsFunc(string(b), func(c rune) bool { return c == '\n' })
}

func (r *codexRig) mustInstall(t *testing.T) {
	t.Helper()
	if err := r.install(context.Background()); err != nil {
		t.Fatalf("install: %v\n%s", err, r.out)
	}
}

// machine.md §1.7: both packages come from the image's lockfiles, codex-acp without its second copy of Codex, Codex with the
// package that holds its program. Whole trees stay, those of earlier images go, and npm gets none of the runner's secrets.
func TestCodexInstall(t *testing.T) {
	r := newCodexRig(t)
	t.Setenv("OPENAI_API_KEY", "sk-proj-FAKE-for-tests")
	t.Setenv("LUNAFOLD_MACHINE_TOKEN", "lfd_FAKE-for-tests")
	for _, old := range []string{"codex/0.178.0", "codex-acp/2.15.0"} {
		writeTestFile(t, filepath.Join(r.data, old, installMarker), "lockfile sha256:an earlier image's\n")
	}
	if exe := r.executable(); exe != "" {
		t.Fatalf("a program before the install: %s", exe)
	}
	r.mustInstall(t)
	v := r.version()
	shared := "ci --omit=dev --no-audit --no-fund --no-update-notifier --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc --ignore-scripts"
	calls := []string{
		shared + " --omit=optional --prefix " + filepath.Join(r.data, "codex-acp", "."+contract.CodexAcpVersion+".partial"),
		shared + " --prefix " + filepath.Join(r.data, "codex", "."+v+".partial")}
	if got := r.lines("npm.calls"); !slices.Equal(got, calls) {
		t.Errorf("npm ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(calls, "\n"))
	}
	if env := strings.Join(r.lines("npm.env"), "\n"); strings.Contains(env, "FAKE") {
		t.Errorf("npm got a secret:\n%s", env)
	}
	if exe, tree := r.executable(), filepath.Join(r.data, "codex", v); !strings.HasPrefix(exe, tree) || !strings.HasSuffix(exe, "/bin/codex") {
		t.Errorf("executable %q, want bin/codex in %s", exe, tree)
	}
	if !isFile(filepath.Join(r.adapterPrefix(), codexAcpEntry)) {
		t.Errorf("no adapter in %s", r.adapterPrefix())
	}
	for pkg, version := range map[string]string{"codex": v, "codex-acp": contract.CodexAcpVersion} {
		if got := entryNames(t, filepath.Join(r.data, pkg)); !slices.Equal(got, []string{".lock", version}) {
			t.Errorf("%s holds %v, want only version %s", pkg, got, version)
		}
		if _, err := os.Stat(npmCache(r.data, pkg)); !os.IsNotExist(err) {
			t.Errorf("%s: npm's cache stayed: %v", pkg, err)
		}
	}
	r.mustInstall(t)
	if got := r.lines("npm.calls"); len(got) != 2 {
		t.Errorf("whole trees were installed again: %d calls of npm", len(got))
	}
}

// An install that is cut leaves no tree, whether npm was stopped or the power went, and the next one makes it whole.
func TestCodexCutInstallIsMadeAgain(t *testing.T) {
	r := newCodexRig(t)
	r.says(t, "npm", "hang")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.install(ctx) }()
	eventually(t, "half an install", func() bool { return len(r.lines("npm.half")) == 1 })
	if exe := r.executable(); exe != "" {
		t.Errorf("half an install counts as one: %s", exe)
	}
	cancel()
	if err := <-done; !contract.IsCode(err, contract.CodeInstallFailed) {
		t.Fatalf("the install that was stopped: %v", err)
	}
	root := filepath.Join(r.data, "codex")
	if got := entryNames(t, root); !slices.Equal(got, []string{".lock"}) {
		t.Errorf("a stopped install left %v", got)
	}

	// what a power cut leaves: a tree without its marker, and the one that npm was filling
	for _, dir := range []string{r.version(), "." + r.version() + ".partial"} {
		for _, rel := range []string{"bin/codex", "bin/codex-code-mode-host", "codex-resources/bwrap"} {
			writeTestFile(t, codexFile(filepath.Join(root, dir), rel), "cut")
		}
	}
	if exe := r.executable(); exe != "" {
		t.Errorf("a tree without its marker counts as whole: %s", exe)
	}
	r.says(t, "npm", "")
	r.mustInstall(t)
	if b, _ := os.ReadFile(r.executable()); !strings.HasPrefix(string(b), "#!/bin/sh") {
		t.Errorf("the cut program stayed: %q", b)
	}
	if left := r.lines("npm.tmp"); len(left) != 0 {
		t.Errorf("the next npm still found what the cut one had downloaded: %v", left)
	}
	if got := entryNames(t, root); !slices.Equal(got, []string{".lock", r.version()}) {
		t.Errorf("after the next install %v", got)
	}
}

// agents.md §8.1: a Codex is whole with its program, the one that runs the newer models' tool, and the sandbox.
func TestCodexTreeIsWholeWithThreeFiles(t *testing.T) {
	r := newCodexRig(t)
	r.mustInstall(t)
	for i, rel := range []string{"bin/codex", "bin/codex-code-mode-host", "codex-resources/bwrap"} {
		if err := os.Remove(codexFile(filepath.Join(r.data, "codex", r.version()), rel)); err != nil {
			t.Fatal(err)
		}
		if exe := r.executable(); exe != "" {
			t.Errorf("whole without %s", rel)
		}
		r.mustInstall(t)
		if calls := len(r.lines("npm.calls")); r.executable() == "" || calls != 3+i {
			t.Errorf("without %s: %d calls of npm, want %d; program %q", rel, calls, 3+i, r.executable())
		}
	}

	// npm exits 0 when it skips the package with the program
	if err := os.RemoveAll(filepath.Join(r.data, "codex")); err != nil {
		t.Fatal(err)
	}
	r.says(t, "npm", "skip")
	if err := r.install(context.Background()); !contract.IsCode(err, contract.CodeInstallFailed) || r.executable() != "" {
		t.Errorf("npm skipped the program: %v, %q", err, r.executable())
	}
	for _, line := range strings.Split(r.out.String(), "\n") {
		if strings.Contains(line, "level=WARN") && (!strings.Contains(line, `reason="check: no codex"`) || strings.Contains(line, r.data)) {
			t.Errorf("warn line: %s", line)
		}
	}
}

// agents.md §8.10: the probe asks Codex itself, in its own home and with nothing of the runner's environment. Only exit 0 is
// a yes. Settings that allow everything must not turn a no into a yes, so the probe names what it wants.
func TestCodexSandbox(t *testing.T) {
	r := newCodexRig(t)
	ctx := context.Background()
	if err := r.sandbox(ctx, nil); !contract.IsCode(err, contract.CodeInstallFailed) {
		t.Errorf("no program: %v, want install_failed", err)
	}
	r.mustInstall(t)
	t.Setenv("OPENAI_API_KEY", "sk-proj-FAKE-for-tests")
	if err := r.sandbox(ctx, nil); err != nil {
		t.Errorf("exit 0: %v", err)
	}
	home := filepath.Join(r.data, "codex-home")
	if got := r.lines("codex.args"); !slices.Equal(got, []string{"sandbox -P :read-only -- /bin/true"}) {
		t.Errorf("codex ran with %q", got)
	}
	for _, kv := range r.lines("codex.env") {
		// PWD, SHLVL and _ are the stand-in's own shell's
		switch k, v, _ := strings.Cut(kv, "="); k {
		case "HOME", "CODEX_HOME":
			if v != home {
				t.Errorf("%s, want %s", kv, home)
			}
		case "PATH", "PWD", "SHLVL", "_", "OLDPWD":
		default:
			t.Errorf("the probe got %s", kv)
		}
	}
	if st, err := os.Stat(home); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("codex-home: %v %v, want 0700", st, err)
	}

	r.says(t, "codex", "no")
	if err := r.sandbox(ctx, nil); !contract.IsCode(err, contract.CodeNotSupported) {
		t.Errorf("exit 1: %v, want not_supported", err)
	}
	if out := r.out.String(); !strings.Contains(out, "level=WARN msg=\"codex cannot start its sandbox") || strings.Count(out, "bwrap: No permissions") != 1 {
		t.Errorf("the log of a no: %s", out)
	}

	r.says(t, "codex", "hang")
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- r.sandbox(cctx, nil) }()
	eventually(t, "the program's child", func() bool { return len(r.lines("codex.child")) == 1 })
	cancel()
	if err := <-done; !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("no answer: %v, want unavailable", err)
	}
	child := r.lines("codex.child")[0]
	eventually(t, "the end of the program's child", func() bool {
		state, _ := exec.Command("ps", "-o", "stat=", "-p", child).Output() // Z: ended, and still listed where no init looks
		return strings.HasPrefix(string(state), "Z") || exec.Command("kill", "-0", child).Run() != nil
	})
}

// agents.md §8.10: with a key Codex keeps no sign-in in a file, and no settings of the agent's change that. Codex never
// updates itself on a server and loads no plugins, and no rule here stops it where it has no sandbox.
func TestCodexSettings(t *testing.T) {
	r := newCodexRig(t)
	image, err := os.ReadFile(filepath.Join(machineFiles, "etc-codex", "requirements.toml"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(r.etc, "requirements.toml")
	for _, key := range []bool{false, true, true, false} {
		if err := r.settings(key); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"check_for_update_on_startup": false, "features": map[string]any{"daemon_updates": false}}
		if key {
			want["cli_auth_credentials_store"] = "ephemeral"
		}
		sameTOML(t, path, want)
		if b, _ := os.ReadFile(path); !key && !bytes.Equal(b, image) {
			t.Errorf("without a key the file is not the image's:\n%s", b)
		}
	}
	for p, mode := range map[string]os.FileMode{path: 0o644, r.etc: 0o755} {
		if st, err := os.Stat(p); err != nil || st.Mode().Perm() != mode {
			t.Errorf("%s: %v %v, want %o: the agent's user reads it", p, st, err, mode)
		}
	}
	sameTOML(t, filepath.Join(machineFiles, "etc-codex", "config.toml"), map[string]any{"features": map[string]any{"plugins": false}})
}

func sameTOML(t *testing.T, path string, want map[string]any) {
	t.Helper()
	got := map[string]any{}
	if _, err := toml.DecodeFile(path, &got); err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(got)
	if b, _ := json.Marshal(want); !bytes.Equal(a, b) {
		t.Errorf("%s says %s, want %s", filepath.Base(path), a, b)
	}
}

// The two lockfiles pin what config.md §9 says, for both kinds of server, from npm's own registry, each package by its hash,
// and none of them wants to run a script.
func TestCodexLockfiles(t *testing.T) {
	type pkg struct {
		Version, Resolved, Integrity string
		OS, CPU                      []string
		HasInstallScript             bool
	}
	read := func(dir string) map[string]pkg {
		var lock struct{ Packages map[string]pkg }
		b, err := os.ReadFile(filepath.Join(machineFiles, dir, "package-lock.json"))
		if err == nil {
			err = json.Unmarshal(b, &lock)
		}
		if err != nil {
			t.Fatal(err)
		}
		delete(lock.Packages, "") // the project itself
		for name, p := range lock.Packages {
			if !strings.HasPrefix(p.Resolved, "https://registry.npmjs.org/") || !strings.HasPrefix(p.Integrity, "sha512-") || p.HasInstallScript {
				t.Errorf("%s: %s: %+v", dir, name, p)
			}
		}
		return lock.Packages
	}
	codex, version := read("codex"), newCodexRig(t).version()
	if !versionRE.MatchString(version) || !semverAtLeast(version, contract.CodexMinVersion) || codex["node_modules/@openai/codex"].Version != version {
		t.Errorf("codex %q, want at least %s and what the lockfile has: %q", version, contract.CodexMinVersion, codex["node_modules/@openai/codex"].Version)
	}
	for _, cpu := range []string{"x64", "arm64"} {
		p := codex["node_modules/@openai/codex-linux-"+cpu]
		if p.Version != version+"-linux-"+cpu || !slices.Equal(p.OS, []string{"linux"}) || !slices.Equal(p.CPU, []string{cpu}) {
			t.Errorf("the program for linux %s: %+v", cpu, p)
		}
	}
	if got := read("codex-acp")["node_modules/@agentclientprotocol/codex-acp"].Version; got != contract.CodexAcpVersion {
		t.Errorf("codex-acp %s, config.md §9 says %s", got, contract.CodexAcpVersion)
	}
}

// The image test (machine/test/imagetest/codex_test.go) runs this in the machine's container, as root: the real install from
// the image's lockfiles, the settings, and the real probe as the agent's user. LUNAFOLD_TEST_CODEX is what the probe must
// say there, ok or no, and "key" behind it is a machine with a key for Codex.
func TestCodexInItsContainer(t *testing.T) {
	want, key, _ := strings.Cut(os.Getenv("LUNAFOLD_TEST_CODEX"), " ")
	if want == "" {
		t.Skip("the image test sets LUNAFOLD_TEST_CODEX, in the machine's container")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*contract.CodexInstallTimeoutMs*time.Millisecond)
	defer cancel()
	var log bytes.Buffer
	c := newCodexSoftware("/data", manifestDir, slog.New(slog.NewTextHandler(io.MultiWriter(os.Stderr, &log), &slog.HandlerOptions{Level: slog.LevelDebug})))
	if err := c.install(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.settings(key == "key"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err := c.sandbox(ctx, &contract.FileOwner{UID: LunaUID, GID: LunaGID})
	// a no has to come from the sandbox, not from a program that did not get so far
	if (want == "ok") != (err == nil) || want == "no" && !(contract.IsCode(err, contract.CodeNotSupported) && strings.Contains(log.String(), "bwrap: ")) {
		t.Errorf("the probe says %v, want %s", err, want)
	}
	t.Logf("the probe took %s", time.Since(start).Round(time.Millisecond))
	// for the image test's own steps
	for name, target := range map[string]string{"codex": c.executable(), "codex-acp": filepath.Join(c.adapterPrefix(), codexAcpEntry)} {
		link := filepath.Join("/data", name+"-now")
		_ = os.Remove(link)
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
}
