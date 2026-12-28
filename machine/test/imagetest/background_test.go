package imagetest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// machine.md §1.10: a server as people get it, without sessions of our own. No LUNAFOLD_ACP_AGENT_COMMAND here, which
// leaves the installs out by itself. The hub has a conversation: one that somebody typed on a computer, or in the run about
// sessions of our own one that ran on a server with them, and TestMaterializedFilesBelongToLuna shows that another such
// server gets it. This one gets the project alone, with the first command there: npm and claude, stand-ins that write down
// each call and fail, are never called, and it is ready, runs a job, stops and starts again without them.
func TestServerWithoutSessions(t *testing.T) {
	const words = "a line of a conversation"
	first := startRunner(t, runOpts{router: true})
	r := testRouter(t)
	waitLog(t, first, logReady, 90*time.Second)
	if sessionsOn {
		waitTurnDone(t, r, startSession(t, r, "fake:write background/first.md from a session\nfake:echo "+words))
		waitRouterFile(t, r, "background/first.md")
	} else {
		talks(t, r, words)
		writes(t, r, "background/first.md", "from a job")
	}
	mustDocker(t, "stop", "-t", "30", first)

	calls := filepath.Join(t.TempDir(), "stand-in")
	if err := os.WriteFile(calls, []byte(standIn), 0o755); err != nil {
		t.Fatal(err)
	}
	volume := dataVolume(t)
	started := time.Now()
	name := startRunner(t, runOpts{router: true, env: map[string]string{"LUNAFOLD_SESSIONS": "", "LUNAFOLD_ACP_AGENT_COMMAND": ""},
		dockerArgs: []string{"-v", volume + ":/data", "-v", calls + ":/usr/local/bin/npm:ro", "-v", calls + ":/usr/local/sbin/claude:ro"}})
	waitLog(t, name, logReady, 90*time.Second)
	t.Logf("ready %s after docker run", time.Since(started).Round(100*time.Millisecond))
	runsIn(t, r, "background", "true")
	file := "/work/" + r.DavName + "/background/first.md"
	poll(t, "the project's file on the server", 60*time.Second, func() (bool, error) {
		_, err := docker("exec", name, "test", "-f", file)
		return err == nil, nil
	})

	look := func(when string) {
		t.Helper()
		in := func(script string) string { return strings.TrimSpace(mustDocker(t, "exec", name, "sh", "-c", script)) }
		if out := in("grep -rl '" + words + "' /home/luna /data || true"); out != "" {
			t.Errorf("%s: the conversation is in\n%s", when, out)
		}
		noAgent(t, when, in, mustDocker(t, "logs", name))
	}
	look("ready")
	// What jobs and projects run as and in is there.
	if got := strings.TrimSpace(mustDocker(t, "exec", name, "stat", "-c", "%n %U %a", "/home/luna", "/data/npm-global", "/data/cache", file)); got !=
		"/home/luna luna 700\n/data/npm-global luna 755\n/data/cache root 700\n"+file+" luna 644" {
		t.Errorf("the folders of luna:\n%s", got)
	}

	runs(t, r, writing("background/job.md", "from a job"))
	waitRouterFile(t, r, "background/job.md")
	look("after a job")

	for _, command := range []string{"login", "logout"} {
		cmd := exec.Command("docker", "exec", name, "lunafold", "agent", command, "claude")
		var out, said strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &said
		err := cmd.Run()
		if exitCode(err) != 1 || out.String() != "" || strings.TrimPrefix(said.String(), "lunafold: ") != "This version runs no sessions of its own. Use your agent in its own window.\n" {
			t.Errorf("agent %s: status %d, %q and %q", command, exitCode(err), out.String(), said.String())
		}
	}

	stopped := time.Now()
	mustDocker(t, "stop", "-t", "30", name)
	if code := inspect(t, name, "{{.State.ExitCode}}"); code != "0" || time.Since(stopped) > 10*time.Second {
		t.Errorf("the stop took %s and ended with %s", time.Since(stopped).Round(time.Millisecond), code)
	}
	mustDocker(t, "start", name)
	waitLogCount(t, name, logReady, 2, 90*time.Second)
	look("started again")
}
