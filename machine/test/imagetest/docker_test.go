// Package imagetest checks the machine image (contracts/machine.md §1) through Docker, with the real lunafold binary
// as its runner. machine/test/run.sh builds the image and the test tools and runs these tests:
//   - LUNAFOLD_TEST_IMAGE names the image; without it every test that needs the image is skipped;
//   - LUNAFOLD_TEST_TOOLS is a directory with linux builds, for the image's architecture, of machine/test/probe
//     (probe) and app/cmd/fake-acp-agent (fake-acp-agent), mounted read-only at /opt/lunafold-test; it also holds
//     lunafold-next, the runner of the own-server test's second release, and lunafold-computer, that test's lunafold
//     for the computer it runs on;
//   - LUNAFOLD_TEST_PREFIX starts every Docker name the tests create (default lunafold-c1-);
//   - LUNAFOLD_TEST_ROUTER_PORT is the router's port (default 18960; its inspector uses the next one);
//   - LUNAFOLD_TEST_SESSIONS=on tests sessions of our own (sessions_test.go); without it all is as people get it.
//   - LUNAFOLD_TEST_BIG_FILES=on wakes the separate way for very large files, and runs the tests about it.
//
// Tests that need a router share one real router under wrangler dev (main_test.go).
package imagetest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// Obviously fake secrets: the tests check that they never reach the agent, the logs or a file luna can read.
const (
	fakeMachineToken = "lfd_notarealtokennotarealtokennotarealtoken0000"
	fakeOAuth        = "sk-ant-oat01-imagetest-not-a-real-token-0000"
	fakeAPIKey       = "sk-ant-api03-imagetest-not-a-real-key-0000"
)

// Where the tools and the router's CA appear in the runner containers.
const (
	toolsMount = "/opt/lunafold-test"
	caMount    = "/opt/lunafold-test-ca.pem"
	probeTool  = toolsMount + "/probe"
)

func testImage(t *testing.T) string {
	t.Helper()
	img := os.Getenv("LUNAFOLD_TEST_IMAGE")
	if img == "" {
		t.Skip("LUNAFOLD_TEST_IMAGE is not set; machine/test/run.sh builds the image and sets it")
	}
	return img
}

// testTools is LUNAFOLD_TEST_TOOLS, checked to hold both tools.
func testTools(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("LUNAFOLD_TEST_TOOLS")
	if dir == "" {
		t.Fatal("LUNAFOLD_TEST_TOOLS is not set; machine/test/run.sh builds the tools and sets it")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"probe", "fake-acp-agent"} {
		if _, err := os.Stat(filepath.Join(dir, tool)); err != nil {
			t.Fatalf("LUNAFOLD_TEST_TOOLS: %v", err)
		}
	}
	return dir
}

func docker(args ...string) (string, error) {
	return dockerCtx(context.Background(), args...)
}

func dockerCtx(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

func mustDocker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := docker(args...)
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// exitCode is the exit status of a finished docker command (0 when err is nil).
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	return -1
}

var containers atomic.Int64

// testPrefix starts the names of the Docker objects the tests create: LUNAFOLD_TEST_PREFIX, default lunafold-c1-.
func testPrefix() string {
	if p := os.Getenv("LUNAFOLD_TEST_PREFIX"); p != "" {
		return p
	}
	return "lunafold-c1-"
}

// containerName returns a fresh name with the prefix of whoever runs the tests; the container is removed when the
// test ends.
func containerName(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("%stest-%d-%d", testPrefix(), os.Getpid(), containers.Add(1))
	t.Cleanup(func() { _, _ = docker("rm", "-f", "-v", name) })
	return name
}

// platform is the image's own os/arch, passed to docker run so an emulated run (the linux/amd64 image on an arm64
// host) prints no platform warning into the output the tests compare.
func platform(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(mustDocker(t, "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", testImage(t)))
}

// sh runs a bash script as user in a throwaway container, without the runner.
func sh(t *testing.T, user, script string) (string, error) {
	t.Helper()
	return docker("run", "--rm", "--name", containerName(t), "--platform", platform(t), "--user", user, "--entrypoint", "/bin/bash",
		testImage(t), "-euo", "pipefail", "-c", script)
}

type runOpts struct {
	// router connects the runner to the test router, whose owner let it in (letIn; rewrite mode unless env says
	// otherwise); without it the router URL does not resolve and the token is fake.
	router     bool
	hub        *routerfixture.Router // the same with a hub of the test's own, which lets the runner in with a code
	env        map[string]string     // added to the runner environment; "" removes a variable
	dockerArgs []string
	script     string // when set, /bin/sh -c script runs instead of the image entrypoint
	image      string // another image than the test's
}

// claudeStandIn writes a stand-in for the claude CLI, which the image does not carry (DECISIONS.md D-110): with the
// fake ACP agent nothing installs Claude Code, yet the runner asks claude for its version and auth status (agents.md
// §3.6), and `lunafold agent login` runs its sign-in (§3.10). It answers only those (`claude auth` is
// e2e/src/fake-claude-auth.sh), so the real Claude Code never runs.
func claudeStandIn(t *testing.T) string {
	t.Helper()
	auth, err := os.ReadFile(filepath.Join(machineDir, "..", "e2e", "src", "fake-claude-auth.sh"))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\n# Lunafold image tests: stand-in for the claude CLI (never the real one).\n" + string(auth) + `
case "$1" in
  --version|-v) echo "` + pinnedNpm(t, "claude-code", "@anthropic-ai/claude-code") + ` (Claude Code)"; exit 0 ;;
  auth) shift; fake_claude_auth "$@"; exit ;;
esac
echo "lunafold image test: the claude stand-in refuses: $*" >&2
exit 3
`
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// startRunner starts the image's entrypoint (the real runner) detached, with a Fly-like environment, as people get it. With
// sessions of our own (sessionsOn) it also holds both agent credentials, so the tests can check what reaches the agent.
// The agent command is then the probe, which reports and runs the fake ACP agent: with LUNAFOLD_ACP_AGENT_COMMAND set the
// runner skips the agent software install and the tool setup (machine.md §1.4), so no test installs anything, and the
// stand-in claude is /usr/local/bin/claude. Without these sessions nothing of an agent is there, so that nothing hides a
// server that fetches one.
func startRunner(t *testing.T, o runOpts) string {
	t.Helper()
	img := cmp.Or(o.image, testImage(t))
	tools := testTools(t)
	name := containerName(t)
	env := map[string]string{
		"LUNAFOLD_ROUTER_URL":    "https://router.invalid",
		"LUNAFOLD_MACHINE_TOKEN": fakeMachineToken,
		"LUNAFOLD_PROVIDER":      "fly",
		"LUNAFOLD_IDLE_EXIT":     "0",
		"LUNAFOLD_DATA":          "/data",
		"LUNAFOLD_LOG_LEVEL":     "info",
		"FLY_APP_NAME":           "lunafold-test00",
		"FLY_MACHINE_ID":         "148e00000test0",
	}
	if sessionsOn {
		env["LUNAFOLD_SESSIONS"] = "on"
		env["CLAUDE_CODE_OAUTH_TOKEN"], env["ANTHROPIC_API_KEY"] = fakeOAuth, fakeAPIKey
		env["LUNAFOLD_ACP_AGENT_COMMAND"] = `["` + probeTool + `","--exec","` + toolsMount + `/fake-acp-agent"]`
	}
	if allAwake {
		env["LUNAFOLD_TEST_HOOKS"], env["LUNAFOLD_AWAKE"] = "1", "all"
	}
	args := []string{"create", "--name", name, "--platform", platform(t), "-v", tools + ":" + toolsMount + ":ro"}
	r := o.hub
	if o.router {
		r = testRouter(t)
	}
	if r != nil {
		url, extra := r.ForContainers()
		delete(env, "LUNAFOLD_MACHINE_TOKEN")
		env["LUNAFOLD_ROUTER_URL"] = url
		env["LUNAFOLD_PATH_MODE"] = "rewrite"
		if o.hub != nil {
			var code struct{ Code string }
			if err := r.Call("enrollmentCode", nil, &code); err != nil {
				t.Fatal(err)
			}
			env["LUNAFOLD_ENROLL_CODE"] = code.Code
		}
		env["LUNAFOLD_TEST_HOOKS"] = "1"
		if bigFilesOn {
			env["LUNAFOLD_BIG_FILES"] = "on"
		}
		env["LUNAFOLD_TEST_CA_FILE"] = caMount
		args = append(append(args, "-v", r.CAFile+":"+caMount+":ro"), extra...)
	}
	for k, v := range o.env {
		if v == "" {
			delete(env, k)
		} else {
			env[k] = v
		}
	}
	if _, ok := env["LUNAFOLD_ACP_AGENT_COMMAND"]; ok {
		args = append(args, "-v", claudeStandIn(t)+":/usr/local/bin/claude:ro")
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+env[k])
	}
	args = append(args, o.dockerArgs...)
	if o.script != "" {
		args = append(args, "--entrypoint", "/bin/sh", img, "-c", o.script)
	} else {
		args = append(args, img)
	}
	mustDocker(t, args...)
	if o.router {
		letIn(t, r, name)
	}
	mustDocker(t, "start", name)
	return name
}

type logLine map[string]any

// waitLog polls the container's JSON log lines until one has msg.
func waitLog(t *testing.T, name, msg string, timeout time.Duration) logLine {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		out, _ := docker("logs", name)
		for _, line := range strings.Split(out, "\n") {
			var l logLine
			if json.Unmarshal([]byte(line), &l) == nil && l["msg"] == msg {
				return l
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %q log line from %s within %s; logs:\n%s", msg, name, timeout, out)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// probeReport mirrors machine/test/probe/probe.go.
type probeReport struct {
	UID           int               `json:"uid"`
	GID           int               `json:"gid"`
	Groups        []int             `json:"groups"`
	Cwd           string            `json:"cwd"`
	Home          string            `json:"home"`
	Path          string            `json:"path"`
	TmpDir        string            `json:"tmpDir"`
	EnvNames      []string          `json:"envNames"`
	DeviceToken   string            `json:"deviceToken"`
	HealthFile    string            `json:"healthFile"`
	StateDir      string            `json:"stateDir"`
	LogsDir       string            `json:"logsDir"`
	ParentEnviron string            `json:"parentEnviron"`
	InitEnviron   string            `json:"initEnviron"`
	FlyAPI        string            `json:"flyApi"`
	Writable      map[string]string `json:"writable"`
}

// agentReport waits for the report the probe writes into the agent's log (/data/logs/agents, root's) when the runner
// starts it as the agent of a session.
func agentReport(t *testing.T, name string) probeReport {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		out, _ := docker("exec", name, "sh", "-c", "cat /data/logs/agents/*.log 2>/dev/null")
		for _, line := range strings.Split(out, "\n") {
			var r probeReport
			if json.Unmarshal([]byte(line), &r) == nil && len(r.Writable) > 0 {
				return r
			}
		}
		if time.Now().After(deadline) {
			logs, _ := docker("logs", name)
			t.Fatalf("no probe report in %s's agent logs:\n%s\nrunner logs:\n%s", name, out, logs)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func parseProbe(t *testing.T, s string) probeReport {
	t.Helper()
	var r probeReport
	if err := json.Unmarshal([]byte(strings.TrimSpace(s)), &r); err != nil {
		t.Fatalf("probe report: %v\n%s", err, s)
	}
	return r
}

// waitExit waits for the container to exit and returns its exit code and how long that took.
func waitExit(t *testing.T, name string, timeout time.Duration) (int, time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	start := time.Now()
	out, err := dockerCtx(ctx, "wait", name)
	if err != nil {
		logs, _ := docker("logs", name)
		t.Fatalf("docker wait %s: %v %s\nlogs:\n%s", name, err, out, logs)
	}
	var code int
	if _, err := fmt.Sscan(strings.TrimSpace(out), &code); err != nil {
		t.Fatalf("docker wait output %q: %v", out, err)
	}
	return code, time.Since(start)
}

func inspect(t *testing.T, name, format string) string {
	t.Helper()
	return strings.TrimSpace(mustDocker(t, "inspect", "-f", format, name))
}

// poll calls probe every half second until it returns true or timeout passes; what names the wait in the failure.
func poll(t *testing.T, what string, timeout time.Duration, probe func() (bool, error)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		ok, err := probe()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %s", what, timeout)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

type sessionSummary struct {
	SessionID      string  `json:"sessionId"`
	State          string  `json:"state"`
	Where          string  `json:"where"`
	PausedReason   *string `json:"pausedReason"`
	ErrorReason    *string `json:"errorReason"`
	RunnerDeviceID *string `json:"runnerDeviceId"`
}

// startSession starts a session in Cloud mode from the phone (files-api.md §10.3) and returns its id once the router
// created it on the machine.
func startSession(t *testing.T, r *routerfixture.Router, prompt string) string {
	t.Helper()
	return waitCreated(t, r, requestSession(t, r, prompt))
}

type sessionRequest struct {
	RequestID    string  `json:"requestId"`
	State        string  `json:"state"`
	PausedReason *string `json:"pausedReason"`
	SessionID    *string `json:"sessionId"`
	Error        *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// requestSession asks for a session in Cloud mode from the phone and returns the id of the request.
func requestSession(t *testing.T, r *routerfixture.Router, prompt string) string {
	t.Helper()
	if err := r.Call("setMode", map[string]any{"mode": "cloud"}, nil); err != nil {
		t.Fatal(err)
	}
	var req sessionRequest
	if err := r.Call("createSession", map[string]any{"prompt": prompt}, &req); err != nil {
		t.Fatal(err)
	}
	return req.RequestID
}

// waitCreated waits until the router created the session of a request on the machine, and returns the session's id.
func waitCreated(t *testing.T, r *routerfixture.Router, id string) string {
	t.Helper()
	var req sessionRequest
	poll(t, "the session request "+id, 90*time.Second, func() (bool, error) {
		if err := r.Call("sessionRequest", map[string]any{"requestId": id}, &req); err != nil {
			return false, err
		}
		switch req.State {
		case "created":
			return true, nil
		case "failed", "cancelled":
			return false, fmt.Errorf("state %s, error %+v", req.State, req.Error)
		}
		return false, nil
	})
	return *req.SessionID
}

// waitTurnDone waits until the session's first turn has ended on the machine (event turn.ended, state idle) and
// returns the session.
func waitTurnDone(t *testing.T, r *routerfixture.Router, sessionID string) sessionSummary {
	t.Helper()
	var s sessionSummary
	poll(t, "session "+sessionID+": turn ended", 90*time.Second, func() (bool, error) {
		var events []struct {
			Type string `json:"type"`
		}
		if err := r.Call("events", map[string]any{"sessionId": sessionID}, &events); err != nil {
			return false, err
		}
		if err := r.Call("session", map[string]any{"sessionId": sessionID}, &s); err != nil {
			return false, err
		}
		if s.State == "error" || s.State == "paused" {
			return false, fmt.Errorf("%+v", s)
		}
		ended := slices.ContainsFunc(events, func(e struct {
			Type string `json:"type"`
		}) bool {
			return e.Type == "turn.ended"
		})
		return ended && s.State == "idle", nil
	})
	return s
}

// waitRouterFile waits until the router's index of the space holds path (the machine synced it up).
func waitRouterFile(t *testing.T, r *routerfixture.Router, path string) {
	t.Helper()
	poll(t, path+" in the router's index", 90*time.Second, func() (bool, error) {
		var files []string
		if err := r.Call("files", nil, &files); err != nil {
			return false, err
		}
		return slices.Contains(files, path), nil
	})
}
