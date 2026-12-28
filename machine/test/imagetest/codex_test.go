package imagetest

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// codexFakeKey is no key: these containers have no network, so nobody gets to see it either.
const codexFakeKey = "sk-proj-imagetest-not-a-real-key-0000"

// Codex on a server (contracts/agents.md §8.1, §8.10; machine.md §1.7): both installs from the lockfiles, the program as
// luna, its sandbox only with what install.sh gives the container, and a key that is in no file. The runner's own code does
// it: its test binary runs TestCodexInItsContainer (app/internal/runtime/runner/codex_test.go) as root in the image. What
// the image does not bring yet comes from the repository. Needs the npm registry; nobody signs in and no model is asked.
func TestCodexOnAServer(t *testing.T) {
	needSessions(t)
	img, p := testImage(t), platform(t)
	bin := filepath.Join(t.TempDir(), "runner.test")
	build := exec.Command("go", "test", "-c", "-o", bin, "./internal/runtime/runner")
	build.Dir = filepath.Join(repoDir, "app")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+strings.TrimPrefix(p, "linux/"))
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("the runner's test binary: %v\n%s", err, out)
	}
	volume := testPrefix() + "codex-" + strconv.Itoa(os.Getpid())
	mustDocker(t, "volume", "create", volume)
	t.Cleanup(func() { _, _ = docker("volume", "rm", "-f", volume) })
	start := func(opts ...string) string {
		t.Helper()
		name := containerName(t)
		args := []string{"run", "-d", "--name", name, "--platform", p, "-v", volume + ":/data", "-v", bin + ":/opt/runner.test:ro"}
		for _, dir := range []string{"codex", "codex-acp", "etc-codex"} {
			from, err := filepath.Abs(filepath.Join(machineDir, dir))
			if err != nil {
				t.Fatal(err)
			}
			args = append(args, "-v", from+":/opt/lunafold/"+dir+":ro")
		}
		mustDocker(t, append(append(args, opts...), "--entrypoint", "sleep", img, "infinity")...)
		return name
	}
	runner := func(name, want string) {
		t.Helper()
		began := time.Now()
		out, err := docker("exec", "-e", "LUNAFOLD_TEST_CODEX="+want, name, "/opt/runner.test", "-test.run", "^TestCodexInItsContainer$", "-test.v")
		if err != nil || !strings.Contains(out, "--- PASS: TestCodexInItsContainer") {
			t.Fatalf("%s: %v\n%s", want, err, out)
		}
		t.Logf("%s after %s:\n%s", want, time.Since(began).Round(time.Second), out)
	}

	runner(start(), "no") // Docker's own filter: the installs work, the sandbox does not

	name := start(append(sandboxOptions(t), "--network", "none")...)
	runner(name, "ok key")
	luna := func(script string) string {
		t.Helper()
		return mustDocker(t, "exec", "-u", "1000:1000", "-w", "/home/luna", "-e", "HOME=/home/luna", "-e", "CODEX_HOME=/data/codex-home", name,
			"sh", "-c", script)
	}
	if got, want := luna("/data/codex-now --version"), "codex-cli "+pinnedNpm(t, "codex", "@openai/codex")+"\n"; got != want {
		t.Errorf("codex --version as luna: %q, want %q", got, want)
	}
	if got := luna(`mkdir project && cd project
/data/codex-now sandbox -P :workspace -- /bin/sh -c 'echo x > inside; echo x > ../outside' > /dev/null 2>&1
ls inside ../outside 2> /dev/null || true`); got != "inside\n" {
		t.Errorf("a command in the sandbox wrote %q, want only inside", got)
	}

	files := "grep -rlF " + codexFakeKey + " /data /home/luna /etc /tmp 2> /dev/null || true"
	codexSession(t, name)
	if got := mustDocker(t, "exec", name, "sh", "-c", files); got != "" {
		t.Errorf("the key is in %q", got)
	}
	runner(name, "ok") // and without the line in requirements.toml it would be
	codexSession(t, name)
	if got := mustDocker(t, "exec", name, "sh", "-c", files); got != "/data/codex-home/auth.json\n" {
		t.Errorf("without the setting the key is in %q, want auth.json: this test no longer shows anything", got)
	}
}

// codexSession starts codex-acp as luna with the key, as agents.md §8.2 says, opens a session and lets it end.
func codexSession(t *testing.T, name string) {
	t.Helper()
	cmd := exec.Command("docker", "exec", "-i", "-u", "1000:1000", "-w", "/home/luna/project", "-e", "HOME=/home/luna", "-e", "CODEX_HOME=/data/codex-home",
		"-e", "CODEX_PATH=/data/codex-now", "-e", "NO_BROWSER=1", "-e", "CODEX_API_KEY="+codexFakeKey, "-e", `DEFAULT_AUTH_REQUEST={"methodId":"api-key"}`,
		name, "node", "/data/codex-acp-now")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer time.AfterFunc(2*time.Minute, func() { _ = cmd.Process.Kill() }).Stop()
	var answer struct {
		ID     int `json:"id"`
		Result struct {
			SessionID string `json:"sessionId"`
		} `json:"result"`
	}
	lines := bufio.NewReader(out)
	for i, call := range []string{`"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}`,
		`"session/new","params":{"cwd":"/home/luna/project","mcpServers":[]}`} {
		_, _ = io.WriteString(in, `{"jsonrpc":"2.0","id":`+strconv.Itoa(i+1)+`,"method":`+call+"}\n")
		for answer.ID != i+1 {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				t.Fatalf("codex-acp ended before it opened a session: %v", err)
			}
			_ = json.Unmarshal(line, &answer)
		}
	}
	if answer.Result.SessionID == "" {
		t.Error("codex-acp opened no session with the key")
	}
	_ = in.Close()
	_, _ = io.Copy(io.Discard, lines)
	_ = cmd.Wait()
}

// sandboxOptions are what a container needs for Codex's sandbox: the filter and, on a host whose Docker uses AppArmor, the
// profile, which only root can load. It gets a name of its own, so it takes no server's place.
func sandboxOptions(t *testing.T) []string {
	t.Helper()
	filter, err := filepath.Abs(filepath.Join(repoDir, "deploy", "lunafold-seccomp.json"))
	if err != nil {
		t.Fatal(err)
	}
	opts := []string{"--security-opt", "seccomp=" + filter}
	if !strings.Contains(mustDocker(t, "info", "--format", "{{.SecurityOptions}}"), "name=apparmor") {
		return opts
	}
	text, err := os.ReadFile(filepath.Join(repoDir, "deploy", "lunafold-apparmor"))
	if err != nil {
		t.Fatal(err)
	}
	name := testPrefix() + "codex"
	file := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(file, []byte(strings.ReplaceAll(string(text), "lunafold-machine", name)), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sudo", "-n", "apparmor_parser", "-r", "-K", file).CombinedOutput(); err != nil {
		t.Skipf("this host's Docker uses AppArmor, and the test may not load a profile: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("sudo", "-n", "apparmor_parser", "-R", file).Run() })
	return append(opts, "--security-opt", "apparmor="+name)
}
