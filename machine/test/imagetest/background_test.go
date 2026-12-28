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
// leaves the installs out by itself. The hub has a conversation that ran on a server with sessions, and TestMaterializedFilesBelongToLuna
// shows that another such server gets it. This one gets the project alone: npm and claude, stand-ins that write down each
// call and fail, are never called, and it is ready, stops and starts again without them.
func TestServerWithoutSessions(t *testing.T) {
	const words = "a line of a conversation"
	first := startRunner(t, runOpts{router: true})
	r := testRouter(t)
	waitLog(t, first, logReady, 90*time.Second)
	waitTurnDone(t, r, startSession(t, r, "fake:write background/first.md from a session\nfake:echo "+words))
	waitRouterFile(t, r, "background/first.md")
	mustDocker(t, "stop", "-t", "30", first)

	standIn := filepath.Join(t.TempDir(), "stand-in")
	if err := os.WriteFile(standIn, []byte("#!/bin/sh\necho \"${0##*/} $*\" >> /tmp/lunafold-calls\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	volume := dataVolume(t)
	started := time.Now()
	name := startRunner(t, runOpts{router: true, env: map[string]string{"LUNAFOLD_SESSIONS": "", "LUNAFOLD_ACP_AGENT_COMMAND": ""},
		dockerArgs: []string{"-v", volume + ":/data", "-v", standIn + ":/usr/local/bin/npm:ro", "-v", standIn + ":/usr/local/sbin/claude:ro"}})
	waitLog(t, name, logReady, 90*time.Second)
	t.Logf("ready %s after docker run", time.Since(started).Round(100*time.Millisecond))
	if got := strings.TrimSpace(mustDocker(t, "exec", name, "sh", "-c", "head -c 30 $(command -v npm) $(command -v claude) | grep -c '^#!/bin/sh'")); got != "2" {
		t.Fatalf("the stand-ins are not first on PATH: %s", got)
	}
	file := "/work/" + r.DavName + "/background/first.md"
	poll(t, "the project's file on the server", 60*time.Second, func() (bool, error) {
		_, err := docker("exec", name, "test", "-f", file)
		return err == nil, nil
	})

	look := func(when string) {
		t.Helper()
		if out, err := docker("exec", name, "cat", "/tmp/lunafold-calls"); err == nil {
			t.Errorf("%s: the server called\n%s", when, out)
		}
		if out := strings.TrimSpace(mustDocker(t, "exec", name, "sh", "-c", "grep -rl '"+words+"' /home/luna /data || true")); out != "" {
			t.Errorf("%s: the conversation is in\n%s", when, out)
		}
		if out := mustDocker(t, "exec", name, "sh", "-c", "find /data/claude /data/acp /data/agents /data/agent-records /data/npm-global -mindepth 1; "+
			"find /home/luna/.claude /home/luna/.claude.json /usr/local/bin/claude ! -type d 2> /dev/null || true"); strings.TrimSpace(out) != "" {
			t.Errorf("%s: of an agent there is\n%s", when, out)
		}
	}
	look("ready")
	// What jobs and projects run as and in is there.
	if got := strings.TrimSpace(mustDocker(t, "exec", name, "stat", "-c", "%n %U %a", "/home/luna", "/data/npm-global", "/data/cache", file)); got !=
		"/home/luna luna 700\n/data/npm-global luna 755\n/data/cache root 700\n"+file+" luna 644" {
		t.Errorf("the folders of luna:\n%s", got)
	}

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
