package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
)

func TestRunnerWho(t *testing.T) {
	notOnAPC(t, runsOnAServer)
	r, data := newRig(t, false), t.TempDir()
	who := func(env ...string) (int, string, string) {
		e, out, errOut := r.env("", "runner", "who")
		e.Environ = append(append(e.Environ, runner.EnvData+"="+data), env...)
		code := Run(context.Background(), e)
		return code, out.String(), errOut.String()
	}
	if code, out, errOut := who(); code != 1 || out+errOut != "" {
		t.Fatalf("nothing yet: %d %q %q", code, out, errOut)
	}
	if err := os.MkdirAll(filepath.Join(data, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "state", "who"), []byte(`{"state":"asks","word":"K7QM","device":"dev_1","codeHash":"ab","expiresAt":5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := who(); code != 0 || out != "state=asks\nword=K7QM\ndevice=dev_1\nonline=no\n" || errOut != "" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	// The container has another code than the one that this answer is about.
	if code, out, errOut := who(runner.EnvEnrollCode + "=lfe_FAKE-code"); code != 0 || out != "state=connecting\nword=\ndevice=dev_1\nonline=no\n" || errOut != "" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	// Online is a runner that is connected now, by its fresh health.json.
	for health, want := range map[string]string{`"ts":%d,"routerConnected":true`: "yes", `"ts":%d,"routerConnected":false`: "no", `"ts":1,"routerConnected":true`: "no"} {
		if strings.Contains(health, "%d") {
			health = fmt.Sprintf(health, time.Now().UnixMilli())
		}
		if err := os.WriteFile(filepath.Join(data, "state", "health.json"), []byte("{"+health+"}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, out, _ := who(); !strings.HasSuffix(out, "\nonline="+want+"\n") {
			t.Fatalf("%s: %q", health, out)
		}
	}
}

func TestAddIsACommand(t *testing.T) {
	r := newRig(t, false)
	if code, out, errOut := r.run(t, "", "add", "--hub"); code != 1 || !strings.Contains(out, "not_set_up") || errOut != "" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if code, out, errOut := r.run(t, "", "add", "--code"); code != 2 || out != "" || strings.Count(errOut, "\n") != 1 {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	code, _, errOut := r.run(t, "", "help", "--all")
	_, add, ok := strings.Cut(errOut, "lunafold add <[user@]host>") // the --code of `lunafold yes` is another one
	add, _, _ = strings.Cut(add, "\n")
	if code != 0 || !ok || strings.Contains(add, "--code") {
		t.Fatalf("%d %q", code, errOut)
	}
}

// machine.md §6.7: within an add the sign-in goes through the add's connection, all three calls of it. A socket that ssh
// would take for something else, or that could end its quotes, is not used.
func TestAgentLoginUsesTheConnectionOfAnAdd(t *testing.T) {
	notOnAPC(t, "the ssh of Windows shares no connection")
	for socket, want := range map[string]string{"": "", "/home/sam/.lunafold/ssh/m1": "/home/sam/.lunafold/ssh/m1", "/home/s%m/x": "/home/s%%m/x",
		"ssh/m1": "", `/home/a"b`: "", "none": ""} {
		r := newRig(t, false)
		s := newFakeServer(t)
		r.runInput = s.ssh
		s.install("", "ANTHROPIC_API_KEY="+serverKey+"\n")
		e, out, errOut := r.env("fake-code\n", "agent", "login", "claude", "--on", "sam@box")
		e.Environ = append(e.Environ, envSSHSocket+"="+socket)
		if code := Run(context.Background(), e); code != 0 || len(s.argv) != 3 {
			t.Fatalf("%q: %d %q %q, ssh %q", socket, code, out.String(), errOut.String(), s.argv)
		}
		for _, argv := range s.argv {
			i := slices.IndexFunc(argv, func(a string) bool { return strings.HasPrefix(a, "ControlPath=") })
			if got := slices.Contains(argv, "ControlMaster=no"); got != (want != "") || (i >= 0) != got || got && argv[i] != `ControlPath="`+want+`"` {
				t.Fatalf("%q: ssh %q", socket, argv)
			}
		}
	}
}

// D-626: a context or DOCKER_HOST leads this user's docker to another machine. The sign-in is for the server that the owner
// named, in every login shell.
func TestAgentLoginAsksTheServersOwnDocker(t *testing.T) {
	const host = " -H unix:///var/run/docker.sock"
	for _, c := range []struct{ at, files, want string }{
		{at: "tcp://192.0.2.1:2375", want: "docker" + host}, {at: "ssh://sam@other", files: "no-docker", want: "sudo -n docker" + host},
		{at: "ssh://sam@other", files: "no-docker sudo-password", want: "sudo docker" + host}, {at: "unix:///run/user/1000/docker.sock", want: "docker"},
	} {
		r := newRig(t, false)
		s := newFakeServer(t)
		r.runInput = s.ssh
		s.install("", "")
		s.put("context", c.at)
		for _, f := range strings.Fields(c.files) {
			s.put(f, "")
		}
		code, out, errOut := r.run(t, "fake-code\n", "agent", "login", "claude", "--on", "sam@box")
		if want := []string{c.want + " exec -it lunafold-machine lunafold agent login claude --as box"}; code != 0 || !slices.Equal(s.calls(), want) {
			t.Fatalf("%s %s: %d %q %q, docker %q", c.at, c.files, code, out, errOut, s.calls())
		}
	}
}

// A server that another user of it set up: his files are not read, the container is enough, and no settings change. A folder
// that the owner names has to be there, and so has a container that runs.
func TestAgentLoginFindsAnotherUsersServer(t *testing.T) {
	const all = "true /data /home/luna /Users ."
	for _, c := range []struct {
		there, files, dir string
		docker            string // "": there is no server for this user
	}{
		{there: all, docker: "docker"}, {there: all, files: "no-docker", docker: "sudo -n docker"},
		{there: all, files: "no-docker sudo-password"}, {there: all, dir: "/srv/lunafold"}, {there: "false /data /home/luna /Users ."}, {},
	} {
		r := newRig(t, false)
		s := newFakeServer(t)
		r.runInput = s.ssh
		s.put("inspect", c.there)
		for _, f := range strings.Fields(c.files) {
			s.put(f, "")
		}
		args := []string{"agent", "login", "claude", "--on", "sam@box", "--if-needed"}
		if c.dir != "" {
			args = append(args, "--dir", c.dir)
		}
		code, out, errOut := r.run(t, "fake-code\n", args...)
		signIns := slices.DeleteFunc(s.calls(), func(call string) bool { return strings.Contains(call, "docker inspect ") })
		if c.docker == "" {
			if code != 1 || len(signIns) != 0 || !strings.Contains(errOut, "there is no Lunafold server in ") {
				t.Fatalf("%+v: %d %q %q, docker %q", c, code, out, errOut, signIns)
			}
			continue
		}
		want := []string{c.docker + " exec -it lunafold-machine lunafold agent login claude --as box --if-needed"}
		if code != 0 || !slices.Equal(signIns, want) || s.read(".lunafold/machine.env") != "" {
			t.Fatalf("%+v: %d %q %q, docker %q", c, code, out, errOut, signIns)
		}
	}
}
