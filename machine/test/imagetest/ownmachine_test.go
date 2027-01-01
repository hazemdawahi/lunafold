package imagetest

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// forwarder relays TCP from the internal network to the router on the host (T_HOST, PORT).
const forwarder = `const net = require("net");
net.createServer((c) => {
  const u = net.connect(Number(process.env.PORT), process.env.T_HOST);
  c.pipe(u); u.pipe(c);
  c.on("error", () => u.destroy()); u.on("error", () => c.destroy());
}).listen(Number(process.env.PORT), "0.0.0.0");`

// installWrapper adds the test-only settings to machine.env right before install.sh starts the container: the runner
// trusts the test router's CA, and with sessions of our own ($lunafold_test_sessions) it runs the fake ACP agent
// (machine.md §1.4: then it skips the agent software install and the tool setup) and finds the stand-in claude at the end
// of its PATH ($lunafold_test_path). install.sh itself accepts none of them. And no root: this computer is no server, so
// the pieces of deploy/host stay in the image.
const installWrapper = `docker() {
  case " $* " in
    *" compose "*" up "*)
      printf '%s\n' 'LUNAFOLD_TEST_HOOKS=1' 'LUNAFOLD_TEST_CA_FILE=/data/test/ca.pem' >> "$dir/machine.env"
      if [ "$lunafold_test_sessions" = true ]; then
        printf '%s\n' 'LUNAFOLD_SESSIONS=on' 'LUNAFOLD_AWAKE=all' 'LUNAFOLD_ACP_AGENT_COMMAND='"'"'["/data/test/fake-acp-agent"]'"'" "PATH=$lunafold_test_path" >> "$dir/machine.env"
      fi ;;
  esac
  command docker "$@"
}
sudo() { return 1; }
`

// The own-machine path end to end (machine.md §6): deploy/install.sh, run as setup streams it over SSH, writes
// machine.env and compose.yaml and starts the image with docker compose; the runner enrolls with the code, connects,
// turns healthy and serves a session with the fake ACP agent, or a job. The compose project's network is internal: the container
// reaches only the router, through a forwarder that answers to host.docker.internal there, so no agent tool install
// could reach the network. Needs Docker Desktop (the router listens on the host's loopback) and an image store that
// resolves <name>:<tag>@<image id> (containerd).
func TestOwnMachineInstall(t *testing.T) {
	img := testImage(t)
	if !routerfixture.DockerDesktop() {
		t.Skip("needs Docker Desktop: the router listens on the host's loopback, which containers reach only as host.docker.internal there")
	}
	ref := img + "@" + inspectImage(t, img, "{{.Id}}")
	if _, err := docker("image", "inspect", ref); err != nil {
		t.Skipf("this Docker image store does not resolve %s", ref)
	}
	tools := testTools(t)
	r := testRouter(t)
	root, err := routerfixture.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join(root, "deploy", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(r.ContainerURL)
	if err != nil {
		t.Fatal(err)
	}
	name := testPrefix() + "own"
	volume, network, fwd := name+"-data", name+"_default", name+"-fwd"
	dir := t.TempDir()
	t.Cleanup(func() {
		_, _ = docker("compose", "--project-directory", dir, "-f", filepath.Join(dir, "compose.yaml"), "down", "--volumes", "--timeout", "30")
		_, _ = docker("rm", "-f", fwd)
		_, _ = docker("network", "rm", network)
		_, _ = docker("volume", "rm", "-f", volume, name+"-home", name+"-users", name+"-work")
	})

	// Docker Desktop's address of the host, read before the forwarder joins the internal network, where the name
	// host.docker.internal means the forwarder. The IPv4 one: a bridge network has no way to the IPv6 one it may name first.
	hostIP := strings.Fields(mustDocker(t, "run", "--rm", "--name", containerName(t), "--platform", platform(t), "--entrypoint", "getent", img, "ahostsv4", "host.docker.internal"))[0]
	mustDocker(t, "network", "create", "--internal", "--label", "com.docker.compose.network=default", "--label", "com.docker.compose.project="+name, network)
	mustDocker(t, "run", "-d", "--name", fwd, "--platform", platform(t), "-e", "T_HOST="+hostIP, "-e", "PORT="+u.Port(), "--entrypoint", "node", img, "-e", forwarder)
	mustDocker(t, "network", "connect", "--alias", "host.docker.internal", network, fwd)

	// The test-only files go into the volume compose mounts at /data: the router's CA, the fake ACP agent and the
	// stand-in claude, on the image's PATH extended by /data/test/bin.
	mustDocker(t, "volume", "create", "--label", "com.docker.compose.project="+name, "--label", "com.docker.compose.volume="+volume, volume)
	mustDocker(t, "run", "--rm", "--name", containerName(t), "--platform", platform(t), "--network", "none", "-v", volume+":/data",
		"-v", tools+":/tools:ro", "-v", r.CAFile+":/ca.pem:ro", "-v", claudeStandIn(t)+":/claude:ro", "--entrypoint", "/bin/sh", img, "-c",
		"install -d -m 0755 /data/test /data/test/bin && install -m 0644 /ca.pem /data/test/ca.pem && install -m 0755 /tools/fake-acp-agent /data/test/fake-acp-agent && install -m 0755 /claude /data/test/bin/claude")
	testPath := ""
	for _, kv := range strings.Split(inspectImage(t, img, "{{range .Config.Env}}{{println .}}{{end}}"), "\n") {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			testPath = v + ":/data/test/bin"
		}
	}

	var code struct {
		Code string `json:"code"`
	}
	if err := r.Call("enrollmentCode", nil, &code); err != nil {
		t.Fatal(err)
	}
	stream := "LUNAFOLD_INSTALL_DEFER=1\nlunafold_test_path='" + testPath + "'\nlunafold_test_sessions=" + fmt.Sprint(sessionsOn) + "\n" + string(script) + installWrapper +
		"printf '%s\\n' 'LUNAFOLD_ROUTER_URL=" + r.ContainerURL + "' 'LUNAFOLD_ENROLL_CODE=" + code.Code + "' 'ANTHROPIC_API_KEY=" + fakeAPIKey +
		"' 'LUNAFOLD_PATH_MODE=rewrite' | lunafold_install --image '" + ref + "' --env-stdin --no-pull --dir '" + dir + "' --name " + name + " --volume " + volume + "\n"
	// The user's own environment: the docker CLI finds its context and the compose plugin through HOME; install.sh
	// writes only into --dir.
	install := exec.Command("sh", "-s")
	install.Stdin = strings.NewReader(stream)
	out, err := install.CombinedOutput()
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	for what, secret := range map[string]string{"the enrollment code": code.Code, "the API key": fakeAPIKey} {
		if strings.Contains(string(out), secret) {
			t.Errorf("install.sh printed %s", what)
		}
	}

	if got := inspect(t, name, `{{index .Config.Labels "com.docker.compose.project"}} {{.HostConfig.RestartPolicy.Name}} {{range $n, $_ := .NetworkSettings.Networks}}{{$n}}{{end}}`); got != name+" unless-stopped "+network {
		t.Errorf("container: %q, want compose project %s, restart unless-stopped, only network %s", got, name, network)
	}
	started, err := time.Parse(time.RFC3339Nano, inspect(t, name, "{{.State.StartedAt}}"))
	if err != nil {
		t.Fatal(err)
	}
	ready := waitLog(t, name, logReady, 90*time.Second)
	if at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(ready["time"])); err == nil {
		t.Logf("cold start: container start to runner ready (enrolled, connected, welcomed, set up) %s", at.Sub(started).Round(time.Millisecond))
	}
	var m struct {
		State     string `json:"state"`
		DeviceID  string `json:"deviceId"`
		AlwaysOn  bool   `json:"alwaysOn"`
		Provider  string `json:"provider"`
		LastError any    `json:"lastError"`
	}
	// The runner writes to its log that it is ready, and tells the router right after.
	poll(t, "the router to call the machine ready", 30*time.Second, func() (bool, error) {
		err := r.Call("machine", nil, &m)
		return m.State == "ready", err
	})
	if m.Provider != "own" || !m.AlwaysOn || m.DeviceID == "" {
		t.Errorf("router's machine view %+v, want own, always on, with a device", m)
	}
	poll(t, "the container's health", 60*time.Second, func() (bool, error) {
		return inspect(t, name, "{{.State.Health.Status}}") == "healthy", nil
	})
	t.Logf("healthy %s after the container started", time.Since(started).Round(time.Second))
	// What the image tells an agent of a server is still there after the runner looked for a card (machine.md §7.12).
	note, err := os.ReadFile(filepath.Join(machineDir, "claude-note.md"))
	if err != nil {
		t.Fatal(err)
	}
	if got := mustDocker(t, "exec", name, "cat", "/etc/claude-code/CLAUDE.md"); got != string(note) {
		t.Errorf("the note of the image says now:\n%s", got)
	}

	asked := time.Now()
	if sessionsOn {
		sid := startSession(t, r, "fake:write own-machine/hello.md hello from the own machine\nfake:echo done")
		if s := waitTurnDone(t, r, sid); s.Where != "cloud" || s.RunnerDeviceID == nil || *s.RunnerDeviceID != m.DeviceID {
			t.Errorf("session %+v, want it run on the own machine %s", s, m.DeviceID)
		}
	} else {
		runs(t, r, writing("own-machine/hello.md", "hello from the own machine"))
	}
	t.Logf("first work on the own machine done %s after it was asked", time.Since(asked).Round(time.Millisecond))
	waitRouterFile(t, r, "own-machine/hello.md")
	space := "/work/" + r.DavName
	if got := strings.TrimSpace(mustDocker(t, "exec", name, "stat", "-c", "%U %s", space+"/own-machine/hello.md")); got != "luna 26" {
		t.Errorf("the agent's file on the machine: %q, want luna's, 26 bytes", got)
	}

	// Enrolled once: the token is in the volume, root's; machine.env keeps the (now used) code, as install.sh wrote it.
	if got := strings.TrimSpace(mustDocker(t, "exec", name, "stat", "-c", "%U %a", "/data/state/device-token")); got != "root 600" {
		t.Errorf("device token file %q, want root 600", got)
	}
	env, err := os.ReadFile(filepath.Join(dir, "machine.env"))
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range []string{"LUNAFOLD_PROVIDER=own", "LUNAFOLD_IDLE_EXIT=0", "LUNAFOLD_ROUTER_URL=" + r.ContainerURL} {
		if !strings.Contains(string(env), kv+"\n") {
			t.Errorf("machine.env lacks %s", kv)
		}
	}

	// Nothing was installed for the agent, and nothing could have been: the container reaches no registry.
	if got := mustDocker(t, "exec", name, "sh", "-c", "find /data/npm-global /data/claude /data/acp -mindepth 1; test ! -e /data/logs/machine-setup.log || echo /data/logs/machine-setup.log"); strings.TrimSpace(got) != "" {
		t.Errorf("installs on the machine:\n%s", got)
	}
	if out, err := docker("exec", name, "curl", "-sS", "-m", "5", "-o", "/dev/null", "https://registry.npmjs.org/"); err == nil {
		t.Errorf("the own machine reached the npm registry %s", out)
	}
	logs := mustDocker(t, "logs", name)
	for _, warn := range []string{"tool_install_failed", "machine_setup_failed", "claude_version_skew"} {
		if strings.Contains(logs, warn) {
			t.Errorf("runner logged %s", warn)
		}
	}
}

func inspectImage(t *testing.T, img, format string) string {
	t.Helper()
	return strings.TrimSpace(mustDocker(t, "image", "inspect", "--format", format, img))
}
