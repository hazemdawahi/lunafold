//go:build !windows

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func testProcWrite(t *testing.T, path, text string, mode os.FileMode) string {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), mode)); err != nil {
		t.Fatal(err)
	}
	return path
}

// testProcDevice is an adapter whose node and codex are shell scripts: node writes down its arguments and its environment,
// codex says its version and how the sign-in is.
type testProcDevice struct {
	*Adapter
	dir string
}

const testProcCodexScript = `#!/bin/sh
echo "$@" >> "$HOME/asked"
case "$1" in
--version) echo "codex-cli $(cat "$HOME/version")" ;;
login) echo "API key configured - sk-proj-SECRET1234" >&2; echo "sk-proj-SECRET1234"; exit "$(cat "$HOME/signed")" ;;
esac
`

func testProcScripts(t *testing.T, o Options, env ...string) testProcDevice {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	testProcWrite(t, filepath.Join(bin, "node"), "#!/bin/sh\necho \"$@\"\nenv | sort\npwd\necho to the log >&2\ncat\n", 0o755)
	testProcWrite(t, filepath.Join(bin, "codex"), testProcCodexScript, 0o755)
	testProcWrite(t, filepath.Join(dir, "version"), "0.171.0", 0o600)
	testProcWrite(t, filepath.Join(dir, "signed"), "0", 0o600)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	o.Home, o.DataDir, o.LunafoldDir = dir, filepath.Join(dir, "data"), filepath.Join(dir, "lf")
	o.Environ = func() []string { return append([]string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=/elsewhere"}, env...) }
	a, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	testProcWrite(t, filepath.Join(a.adapterFolder(), "package.json"), `{"version":"`+contract.CodexAcpVersion+`"}`, 0o600)
	return testProcDevice{a, dir}
}

// run spawns, and returns what node got: its arguments, its environment and its folder.
func (d testProcDevice) run(t *testing.T, extra ...string) (args string, env map[string]string, pwd string) {
	t.Helper()
	cwd, logs := filepath.Join(d.dir, "dev", "my app"), filepath.Join(d.dir, "logs")
	if err := errors.Join(os.MkdirAll(cwd, 0o700), os.RemoveAll(logs)); err != nil {
		t.Fatal(err)
	}
	p, err := d.Spawn(t.Context(), contract.SpawnOptions{Cwd: cwd, LogDir: logs, LogName: "../agent-1.log", ExtraEnv: extra})
	if err != nil {
		t.Fatal(err)
	}
	_ = p.Stdin().Close()
	out, _ := io.ReadAll(p.Stdout())
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(logs, "agent-1.log")
	if raw, _ := os.ReadFile(log); string(raw) != "to the log\n" {
		t.Fatalf("log %q", raw)
	}
	if st, err := os.Stat(log); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	env = map[string]string{}
	for _, line := range lines[1 : len(lines)-1] {
		if k, v, _ := strings.Cut(line, "="); k != "PWD" && k != "SHLVL" && k != "_" && k != "OLDPWD" { // of the shell
			env[k] = v
		}
	}
	return lines[0], env, lines[len(lines)-1]
}

func testProcSame(t *testing.T, got, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	for k, v := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("%s=%q was passed on", k, v)
		}
	}
}

// testProcNever is what codex-acp must not get from the daemon's own environment (agents.md §8.2).
var testProcNever = []string{"APP_SERVER_LOGS=/tmp", "INITIAL_AGENT_MODE=agent-full-access", "MODEL_PROVIDER=x", "CODEX_CONFIG={}",
	`DEFAULT_AUTH_REQUEST={"methodId":"api-key"}`, "CODEX_API_KEY=sk-1", "CODEX_HOME=/other", "CODEX_PATH=/other/codex", "LUNAFOLD_DEVICE_TOKEN=lfd_1"}

// agents.md §8.1, §8.2 on a computer: codex-acp runs in the session's folder with the owner's environment, Lunafold's
// settings and no key.
func TestSpawnOnAComputer(t *testing.T) {
	d := testProcScripts(t, Options{Role: contract.DeviceLaptop, Keys: func(context.Context) map[string]string { return map[string]string{"OPENAI_API_KEY": "sk-2"} }},
		append(testProcNever, "EDITOR=vim", "OPENAI_API_KEY=his own")...)
	testProcWrite(t, filepath.Join(d.dir, ".codex", "config.toml"), "project_doc_fallback_filenames = [\"TEAM.md\", \"CLAUDE.md\"]\n", 0o600)
	args, env, pwd := d.run(t, append(testProcNever, "EXTRA=1", "ANTHROPIC_API_KEY=x")...)
	cwd := filepath.Join(d.dir, "dev", "my app")
	if args != filepath.Join(d.dir, "lf", "agents", "codex-acp", contract.CodexAcpVersion, "node_modules/@agentclientprotocol/codex-acp/dist/index.js") || pwd != cwd {
		t.Fatalf("%q in %q", args, pwd)
	}
	testProcSame(t, env, map[string]string{"PATH": d.dir + "/bin:/usr/bin:/bin", "HOME": d.dir, "EDITOR": "vim", "OPENAI_API_KEY": "his own", "EXTRA": "1",
		"LUNAFOLD_ACP": "1", "NO_BROWSER": "1", "CODEX_PATH": d.dir + "/bin/codex",
		"CODEX_CONFIG": `{"check_for_update_on_startup":false,"features":{"goals":false},"project_doc_fallback_filenames":["TEAM.md","CLAUDE.md"],"projects":{"` + cwd + `":{"trust_level":"trusted"}}}`})

	d = testProcScripts(t, Options{Role: contract.DeviceLaptop, CodexHome: "/his/codex"})
	if _, env, _ := d.run(t); env["CODEX_HOME"] != "/his/codex" {
		t.Fatalf("the folder that the owner set: %q", env["CODEX_HOME"])
	}
}

// On a machine it gets little of the runner's environment, and the key that signs Codex in, which no command sees.
func TestSpawnOnAMachine(t *testing.T) {
	key := ""
	owner := &contract.FileOwner{UID: os.Getuid(), GID: os.Getgid()}
	d := testProcScripts(t, Options{Role: contract.DeviceMachine, Owner: owner, Keys: func(context.Context) map[string]string { return map[string]string{"OPENAI_API_KEY": key} }},
		append(testProcNever, "LC_ALL=C", "TERM=xterm", "FOO=bar", "OPENAI_API_KEY=sk-3", "AWS_SECRET_ACCESS_KEY=x")...)
	cwd := filepath.Join(d.dir, "dev", "my app")
	want := map[string]string{"PATH": d.dir + "/bin:/usr/bin:/bin:" + d.dir + "/data/npm-global/bin", "HOME": d.dir, "LC_ALL": "C", "TERM": "xterm",
		"CODEX_HOME": d.dir + "/data/codex-home", "NO_BROWSER": "1", "CODEX_PATH": d.dir + "/bin/codex",
		"CODEX_CONFIG": `{"check_for_update_on_startup":false,"features":{"goals":false},"project_doc_fallback_filenames":["CLAUDE.md"],"projects":{"` + cwd + `":{"trust_level":"trusted"}}}`}
	args, env, _ := d.run(t)
	if !strings.HasPrefix(args, filepath.Join(d.dir, "data", "codex-acp", contract.CodexAcpVersion)+"/") {
		t.Fatalf("%q", args)
	}
	testProcSame(t, env, want)

	key = "sk-4"
	want["CODEX_API_KEY"], want["DEFAULT_AUTH_REQUEST"] = key, `{"methodId":"api-key"}`
	want["CODEX_CONFIG"] = strings.TrimSuffix(want["CODEX_CONFIG"], "}") + `,"shell_environment_policy":{"ignore_default_excludes":false,"inherit":"core"}}`
	_, env, _ = d.run(t)
	testProcSame(t, env, want)
}

// A project's tools stand first on the agent's PATH (environment.md §10.5), and codex-acp runs with the machine's own Node.
func TestSpawnWithAProjectsPath(t *testing.T) {
	d := testProcScripts(t, Options{Role: contract.DeviceMachine, Owner: &contract.FileOwner{UID: os.Getuid(), GID: os.Getgid()}})
	tools := filepath.Join(d.dir, "run", "node", "bin")
	testProcWrite(t, filepath.Join(tools, "node"), "#!/bin/sh\nexit 1\n", 0o755)
	_, env, _ := d.run(t, "PATH="+tools+":"+d.dir+"/bin:/usr/bin:/bin")
	if want := tools + ":" + d.dir + "/bin:/usr/bin:/bin:"; !strings.HasPrefix(env["PATH"], want) {
		t.Fatalf("PATH %q", env["PATH"])
	}
}

// agents.md §8.2: the folders up to the repository's root are trusted, as the gate looked through all of them. The names of
// the nearest project settings count before the owner's.
func TestSpawnSettings(t *testing.T) {
	d := testProcScripts(t, Options{Role: contract.DeviceLaptop})
	repo := filepath.Join(d.dir, "dev", "repo")
	sub := filepath.Join(repo, "a", "b")
	testProcWrite(t, filepath.Join(repo, ".git"), "gitdir: elsewhere", 0o600)
	testProcWrite(t, filepath.Join(sub, "x"), "", 0o600)
	his := "project_doc_fallback_filenames = [\"HIS.md\"]\ndeveloper_instructions = \"" + strings.Repeat("his words ", 10_000) + "\"\n"
	for i := range 1000 { // the owner's own file may be larger than one that a project brings along
		his += fmt.Sprintf("[projects.\"/his/%d\"]\ntrust_level = \"trusted\"\n", i)
	}
	testProcWrite(t, filepath.Join(d.dir, ".codex", "config.toml"), his, 0o600)
	names := func(want ...string) {
		t.Helper()
		var set struct {
			Names    []string `json:"project_doc_fallback_filenames"`
			Projects map[string]struct {
				Trust string `json:"trust_level"`
			}
		}
		if err := json.Unmarshal([]byte(d.settings(sub, false)), &set); err != nil {
			t.Fatal(err)
		}
		if strings.Join(set.Names, " ") != strings.Join(want, " ") {
			t.Fatalf("names %q, want %q", set.Names, want)
		}
		if len(set.Projects) != 2 || set.Projects[sub].Trust != "trusted" || set.Projects[repo].Trust != "trusted" {
			t.Fatalf("trusted %v", set.Projects)
		}
	}
	names("HIS.md", "CLAUDE.md")
	testProcWrite(t, filepath.Join(repo, ".codex", "config.toml"), "project_doc_fallback_filenames = [\"ROOT.md\"]\n", 0o600)
	names("ROOT.md", "CLAUDE.md")
	testProcWrite(t, filepath.Join(sub, ".codex", "config.toml"), "this is no TOML", 0o600)
	names("ROOT.md", "CLAUDE.md")
	testProcWrite(t, filepath.Join(repo, "a", ".codex", "config.toml"), "project_doc_fallback_filenames = []\n", 0o600)
	names("CLAUDE.md")
	testProcWrite(t, filepath.Join(d.dir, "dev", ".codex", "config.toml"), "project_doc_fallback_filenames = [\"ABOVE.md\"]\n", 0o600)
	names("CLAUDE.md")
}

func TestSpawnRefuses(t *testing.T) {
	d := testProcScripts(t, Options{Role: contract.DeviceLaptop})
	good := contract.SpawnOptions{Cwd: d.dir, LogDir: filepath.Join(d.dir, "logs")}
	refuse := func(what string, opts contract.SpawnOptions) *contract.Error {
		t.Helper()
		p, err := d.Spawn(t.Context(), opts)
		if p != nil || !contract.IsCode(err, contract.CodeAgentStartFailed) {
			t.Fatalf("%s: %v %v", what, p, err)
		}
		var e *contract.Error
		errors.As(err, &e)
		return e
	}
	refuse("no folder", contract.SpawnOptions{Cwd: filepath.Join(d.dir, "gone"), LogDir: good.LogDir})
	refuse("a file for a folder", contract.SpawnOptions{Cwd: filepath.Join(d.dir, "version"), LogDir: good.LogDir})
	refuse("no log folder", contract.SpawnOptions{Cwd: d.dir})
	testProcWrite(t, filepath.Join(d.dir, "version"), "0.170.9", 0o600)
	if e := refuse("too old", good); e.Details["cliVersion"] != "0.170.9" {
		t.Fatalf("details %v", e.Details)
	}
	// The version is asked again when the program is another one, and not before.
	testProcWrite(t, filepath.Join(d.dir, "version"), "0.180.0-alpha.2", 0o600)
	refuse("the program is the same", good)
	if err := os.Remove(filepath.Join(d.dir, "bin", "codex")); err != nil {
		t.Fatal(err)
	}
	refuse("no codex", good)
	moved := testProcWrite(t, filepath.Join(d.dir, "opt", "0.180", "codex"), testProcCodexScript, 0o755)
	if err := os.Symlink(moved, filepath.Join(d.dir, "bin", "codex")); err != nil {
		t.Fatal(err)
	}
	if _, env, _ := d.run(t); env["CODEX_PATH"] != moved {
		t.Fatalf("CODEX_PATH %q", env["CODEX_PATH"])
	}
	testProcWrite(t, filepath.Join(d.adapterFolder(), "package.json"), `{"version":"2.16.0"}`, 0o600)
	refuse("another codex-acp", good)
	testProcWrite(t, filepath.Join(d.adapterFolder(), "package.json"), `{"version":"`+contract.CodexAcpVersion+`"}`, 0o600)
	t.Setenv("PATH", "/nowhere")
	refuse("no node", good)
}

// On a machine the runner is root: codex-acp, and codex for its own questions, run as the agent's user, and what the runner
// makes in Codex's folder is his.
func TestSpawnAsTheAgentsUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can start a program as another user")
	}
	if a, err := New(Options{Role: contract.DeviceMachine, Home: t.TempDir()}); a != nil || !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Fatalf("a runner that would start Codex as root: %v", err)
	}
	owner := &contract.FileOwner{UID: 1000, GID: 1000}
	d := testProcScripts(t, Options{Role: contract.DeviceMachine, Owner: owner})
	testProcWrite(t, filepath.Join(d.dir, "bin", "node"), "#!/bin/sh\nid -u\n", 0o755)
	testProcWrite(t, filepath.Join(d.dir, "bin", "codex"), "#!/bin/sh\nid -u > \"$HOME/user\"\necho codex-cli 0.171.0\n", 0o755)
	if err := os.Chmod(filepath.Dir(d.dir), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = filepath.WalkDir(d.dir, func(path string, _ os.DirEntry, _ error) error { return os.Chown(path, owner.UID, owner.GID) })
	p, err := d.Spawn(t.Context(), contract.SpawnOptions{Cwd: d.dir, LogDir: filepath.Join(t.TempDir(), "logs")})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(p.Stdout())
	asked, _ := os.ReadFile(filepath.Join(d.dir, "user"))
	if err := p.Wait(); err != nil || string(out) != "1000\n" || string(asked) != "1000\n" {
		t.Fatalf("codex-acp ran as %q, codex as %q: %v", out, asked, err)
	}
	if err := d.WhileClosed(testProcSid, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", lockFolder, lockFirst} {
		st, err := os.Stat(filepath.Join(d.CodexHome(), name))
		if err != nil || st.Sys().(*syscall.Stat_t).Uid != 1000 {
			t.Fatalf("%q: %+v %v", name, st, err)
		}
	}
}
